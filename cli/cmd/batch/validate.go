// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package batch

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/tools/validate"
	"github.com/spf13/cobra"
)

// NewValidateCommand creates the non-interactive RDF validation command.
func NewValidateCommand() *cobra.Command {
	command := &cobra.Command{
		Use:   "validate <input.ttl|input.trig>",
		Short: "Validate a Turtle or TriG file",
		Args:  cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			return validateRDFFile(command.OutOrStdout(), args[0])
		},
		SilenceUsage: true,
	}
	return command
}

func validateRDFFile(output io.Writer, inputPath string) error {
	format, err := inputRDFFormat(inputPath)
	if err != nil {
		return err
	}

	input, err := os.Open(inputPath)
	if err != nil {
		return fmt.Errorf("open input file %q: %w", inputPath, err)
	}
	defer input.Close()

	stage, err := sst.RdfRead(bufio.NewReader(input), format, sst.StrictHandler, sst.DefaultTriplexMode)
	if err != nil {
		return fmt.Errorf("read RDF file %q: %w", inputPath, err)
	}
	defer stage.Close()

	report, err := validate.Validate(stage)
	if err != nil {
		return fmt.Errorf("validate RDF file %q: %w", inputPath, err)
	}
	if _, err := io.WriteString(output, report.FormatHumanReadable()); err != nil {
		return fmt.Errorf("write validation report: %w", err)
	}
	return nil
}

func inputRDFFormat(inputPath string) (sst.RdfFormat, error) {
	switch strings.ToLower(filepath.Ext(inputPath)) {
	case ".ttl", ".turtle":
		return sst.RdfFormatTurtle, nil
	case ".trig":
		return sst.RdfFormatTriG, nil
	default:
		return 0, fmt.Errorf(
			"unsupported RDF extension %q; supported extensions: .ttl, .turtle, .trig",
			filepath.Ext(inputPath),
		)
	}
}
