// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

// Package batch implements non-interactive SST CLI commands.
package batch

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/step/ap242xmlimport"
	"github.com/semanticstep/sst-core/step/p21"
	svgtosst "github.com/semanticstep/sst-core/tools/svg_to_sst"
	"github.com/spf13/cobra"
)

// NewImportCommand creates the non-interactive file import command.
func NewImportCommand() *cobra.Command {
	var outputPath string

	command := &cobra.Command{
		Use:   "import <input>",
		Short: "Import a STEP, AP242 XML, or SVG file and write Turtle",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return importToTurtle(args[0], outputPath)
		},
		SilenceUsage: true,
	}
	command.Flags().StringVarP(
		&outputPath,
		"output",
		"o",
		"",
		"Turtle output file (default: input path with .ttl extension)",
	)

	return command
}

func importToTurtle(inputPath, outputPath string) error {
	outputPath, usedDefault := turtleOutputPath(inputPath, outputPath)
	if samePath(inputPath, outputPath) {
		return errors.New("input and output paths must be different")
	}
	if _, err := os.Lstat(outputPath); err == nil {
		if usedDefault {
			return fmt.Errorf(
				"output file %q already exists; use -o <output.ttl> to choose another file",
				outputPath,
			)
		}
		return fmt.Errorf("output file %q already exists", outputPath)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("check output file %q: %w", outputPath, err)
	}

	graph, err := importGraph(inputPath)
	if err != nil {
		return err
	}
	if graph == nil || graph.Stage() == nil {
		return errors.New("import produced no NamedGraph")
	}
	defer graph.Stage().Close()

	if err := writeTurtleFile(outputPath, graph); err != nil {
		return fmt.Errorf("write Turtle output %q: %w", outputPath, err)
	}
	return nil
}

func turtleOutputPath(inputPath, outputPath string) (string, bool) {
	if strings.TrimSpace(outputPath) != "" {
		return outputPath, false
	}

	extension := filepath.Ext(inputPath)
	return strings.TrimSuffix(inputPath, extension) + ".ttl", true
}

func importGraph(inputPath string) (sst.NamedGraph, error) {
	input, err := os.Open(inputPath)
	if err != nil {
		return nil, fmt.Errorf("open input file %q: %w", inputPath, err)
	}
	defer input.Close()

	var graph sst.NamedGraph
	switch strings.ToLower(filepath.Ext(inputPath)) {
	case ".stp", ".step", ".p21":
		graph, err = p21.Import(bufio.NewReader(input), log.New(io.Discard, "", 0))
	case ".xml":
		err = withoutLegacyImportOutput(func() error {
			graph, err = ap242xmlimport.FromXMLReader(bufio.NewReader(input))
			return err
		})
	case ".svg":
		err = withoutLegacyImportOutput(func() error {
			graph, err = svgtosst.ConvertSvgToGraph(bufio.NewReader(input), "")
			return err
		})
	default:
		return nil, fmt.Errorf(
			"unsupported input extension %q; supported extensions: .stp, .step, .p21, .xml, .svg",
			filepath.Ext(inputPath),
		)
	}
	if err != nil {
		return nil, fmt.Errorf("import %q: %w", inputPath, err)
	}
	return graph, nil
}

// withoutLegacyImportOutput suppresses diagnostic output emitted directly by
// the existing AP242 XML and SVG importers. Batch commands must remain quiet.
func withoutLegacyImportOutput(run func() error) error {
	nullDevice, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer nullDevice.Close()

	originalStdout := os.Stdout
	originalLogOutput := log.Default().Writer()
	originalXMLLogOutput := ap242xmlimport.Logger().Writer()
	os.Stdout = nullDevice
	log.SetOutput(nullDevice)
	ap242xmlimport.Logger().SetOutput(nullDevice)
	defer func() {
		os.Stdout = originalStdout
		log.SetOutput(originalLogOutput)
		ap242xmlimport.Logger().SetOutput(originalXMLLogOutput)
	}()

	return run()
}

func writeTurtleFile(outputPath string, graph sst.NamedGraph) error {
	outputDirectory := filepath.Dir(outputPath)
	temporary, err := os.CreateTemp(outputDirectory, ".sst-import-*.ttl")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	keepTemporary := false
	defer func() {
		if !keepTemporary {
			_ = os.Remove(temporaryPath)
		}
	}()

	if err := graph.RdfWrite(temporary, sst.RdfFormatTurtle); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if _, err := os.Lstat(outputPath); err == nil {
		return fmt.Errorf("output file %q already exists", outputPath)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Rename(temporaryPath, outputPath); err != nil {
		return err
	}
	keepTemporary = true
	return nil
}

func samePath(first, second string) bool {
	firstAbsolute, firstErr := filepath.Abs(first)
	secondAbsolute, secondErr := filepath.Abs(second)
	if firstErr != nil || secondErr != nil {
		return filepath.Clean(first) == filepath.Clean(second)
	}
	return strings.EqualFold(filepath.Clean(firstAbsolute), filepath.Clean(secondAbsolute))
}
