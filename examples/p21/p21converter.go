// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

// P21Converter is an example SST application that converts a STEP Part 21 file
// to Turtle and writes a validation report beside the input.
package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/step/p21"
	"github.com/semanticstep/sst-core/tools/validate"
	_ "github.com/semanticstep/sst-core/vocabularies/dict"
)

func main() {
	if err := run(os.Args[1:]); err != nil && !errors.Is(err, flag.ErrHelp) {
		log.Fatal(err)
	}
}

func run(args []string) error {
	flags := flag.NewFlagSet("p21", flag.ContinueOnError)
	inputPath := flags.String("in", "", "input STEP Part 21 file")
	outputPath := flags.String("out", "", "converted Turtle output file (default: beside input)")
	reportPath := flags.String("report", "", "validation report file (default: <name>_error.txt beside input)")
	batchDir := flags.String("batch-dir", "", "recursively convert STEP files; write outputs beside each input, replacing existing outputs")
	counter := flags.Int("counter", 0, "batch output number, e.g. 2 writes <name>_2.ttl and <name>_error_2.txt without replacing existing files (0: unnumbered)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *counter < 0 || (*counter > 0 && *batchDir == "") {
		return errors.New("-counter must be non-negative and requires -batch-dir when nonzero")
	}
	if *batchDir != "" {
		if *inputPath != "" || *outputPath != "" || *reportPath != "" || flags.NArg() > 0 {
			return errors.New("-batch-dir cannot be combined with -in, -out, -report, or a positional input")
		}
		return convertBatch(*batchDir, *counter)
	}
	if *inputPath == "" && flags.NArg() == 1 {
		*inputPath = flags.Arg(0)
	} else if flags.NArg() > 0 {
		return errors.New("provide one input file, either positionally or with -in")
	}
	if *inputPath == "" {
		return errors.New("missing input; use -in input.stp or -batch-dir directory")
	}
	if *outputPath == "" {
		*outputPath = defaultOutputPath(*inputPath)
	}
	if *reportPath == "" {
		*reportPath = defaultReportPath(*inputPath)
	}

	return convertFile(*inputPath, *outputPath, *reportPath)
}

func convertBatch(directory string, counter int) error {
	info, err := os.Stat(directory)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("batch input %q is not a directory", directory)
	}
	var failures []error
	count := 0
	err = filepath.WalkDir(directory, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		switch strings.ToLower(filepath.Ext(path)) {
		case ".stp", ".step", ".p21":
			count++
			output, report := defaultOutputPath(path), defaultReportPath(path)
			if counter > 0 {
				base := filepath.Join(filepath.Dir(path), inputBaseName(path))
				output = fmt.Sprintf("%s_%d.ttl", base, counter)
				report = fmt.Sprintf("%s_error_%d.txt", base, counter)
				// Check both before writing either so a previous pair stays intact.
				for _, destination := range []string{output, report} {
					_, err := os.Lstat(destination)
					if err == nil {
						failures = append(failures, fmt.Errorf("%s: output %q already exists; choose another -counter", path, destination))
						return nil
					}
					if !errors.Is(err, fs.ErrNotExist) {
						failures = append(failures, err)
						return nil
					}
				}
			}
			if err := convertFile(path, output, report); err != nil {
				failures = append(failures, fmt.Errorf("%s: %w", path, err))
			}
		}
		return nil
	})
	if err != nil {
		failures = append(failures, err)
	} else if count == 0 {
		failures = append(failures, fmt.Errorf("no STEP files found in %q", directory))
	}
	return errors.Join(failures...)
}

func convertFile(inputPath, outputPath, reportPath string) error {
	input, err := os.Open(inputPath)
	if err != nil {
		return err
	}
	defer input.Close()

	reporter := log.New(os.Stderr, "\ninput: "+inputPath+"\n", 0)
	convertedGraph, err := p21.Import(bufio.NewReader(input), reporter)
	if err != nil {
		return err
	}
	defer convertedGraph.Stage().Close()
	if err := writeTurtle(outputPath, convertedGraph); err != nil {
		return err
	}

	report, err := validate.Validate(convertedGraph.Stage())
	if err != nil {
		return err
	}
	if err := os.WriteFile(reportPath, []byte(report.FormatHumanReadable()), 0o644); err != nil {
		return err
	}
	fmt.Printf("converted: %s\nvalidation: %s (passed: %t)\n", outputPath, reportPath, report.Passed)
	return nil
}

func defaultOutputPath(inputPath string) string {
	return filepath.Join(filepath.Dir(inputPath), inputBaseName(inputPath)+".ttl")
}

func defaultReportPath(inputPath string) string {
	return filepath.Join(filepath.Dir(inputPath), inputBaseName(inputPath)+"_error.txt")
}

func inputBaseName(inputPath string) string {
	base := filepath.Base(inputPath)
	ext := filepath.Ext(base)
	if ext != "" {
		base = base[:len(base)-len(ext)]
	}
	return base
}

func writeTurtle(path string, graph sst.NamedGraph) error {
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer func() {
		_ = file.Close()
	}()

	return graph.RdfWrite(file, sst.RdfFormatTurtle)
}
