// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

// Command filterextraction runs FilterExtraction on a Turtle file and writes every
// resulting NamedGraph as a separate Turtle file.
package main

import (
	"bufio"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/tools/filterextraction"
	_ "github.com/semanticstep/sst-core/vocabularies/dict"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: go run ./examples/filterextraction INPUT.ttl")
		os.Exit(2)
	}
	inputPath := os.Args[1]
	outputDir := strings.TrimSuffix(inputPath, filepath.Ext(inputPath)) + "-filtered-new"
	entries, err := os.ReadDir(outputDir)
	if err != nil && !os.IsNotExist(err) {
		log.Fatal(err)
	}
	if len(entries) != 0 {
		log.Fatalf("output directory %s is not empty; move its contents before rerunning", outputDir)
	}

	input, err := os.Open(inputPath)
	if err != nil {
		log.Fatal(err)
	}
	stage, readErr := sst.RdfRead(
		bufio.NewReader(input),
		sst.RdfFormatTurtle,
		sst.StrictHandler,
		sst.DefaultTriplexMode,
	)
	closeErr := input.Close()
	if readErr != nil {
		log.Fatal(readErr)
	}
	if closeErr != nil {
		log.Fatal(closeErr)
	}
	defer stage.Close()

	graphs := stage.NamedGraphs()
	if len(graphs) == 0 {
		log.Fatal("no NamedGraph found")
	}
	root := graphs[0]

	predicateUsages, err := filterextraction.CollectNodeAsPredicateUsages(root)
	if err != nil {
		log.Fatal(err)
	}
	groups, err := filterextraction.SearchRootNodes(root)
	if err != nil {
		log.Fatal(err)
	}
	if err := filterextraction.ExtractImportedGraphs(root, groups, predicateUsages); err != nil {
		log.Fatal(err)
	}

	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		log.Fatal(err)
	}
	graphs = stage.NamedGraphs()
	for _, graph := range graphs {
		if err := writeGraph(outputDir, graph); err != nil {
			log.Fatal(err)
		}
	}

	log.Printf("extracted %d groups into %d NamedGraphs in %s", len(groups), len(graphs), outputDir)
}

func writeGraph(outputDir string, graph sst.NamedGraph) error {
	filename := strings.TrimPrefix(graph.IRI().String(), "urn:uuid:") + ".ttl"
	outputPath := filepath.Join(outputDir, filename)
	file, err := os.Create(outputPath)
	if err != nil {
		return fmt.Errorf("create output file %s: %w", outputPath, err)
	}
	writeErr := graph.RdfWrite(file, sst.RdfFormatTurtle)
	closeErr := file.Close()
	if writeErr != nil {
		return fmt.Errorf("write NamedGraph %s: %w", graph.IRI(), writeErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close output file %s: %w", outputPath, closeErr)
	}
	return nil
}
