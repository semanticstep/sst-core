// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

// Command shaclexample validates the two Turtle graphs below using SST's native validator.
package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/tools/validate"
	_ "github.com/semanticstep/sst-core/vocabularies/dict"
)

// Alice has two names. Remove the Alicia Triple to make the data conform.
// Remove both name Triples to trigger minCount instead of maxCount.
const dataTurtle = `@prefix data: <urn:example:shacl:data#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .

<urn:example:shacl:data> a owl:Ontology .
data:Alice a data:Person .
data:Alice data:name "Alice" .
data:Alice data:name "Alicia" .
`

// Only Alice is targeted. NameShape requires exactly one name, of any Term kind.
const shapesTurtle = `@prefix data: <urn:example:shacl:data#> .
@prefix shapes: <urn:example:shacl:shapes#> .
@prefix sh: <http://www.w3.org/ns/shacl#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .

<urn:example:shacl:shapes> a owl:Ontology .
shapes:PersonShape a sh:NodeShape .
shapes:PersonShape sh:targetNode data:Alice .
shapes:PersonShape sh:property shapes:NameShape .

shapes:NameShape a sh:PropertyShape .
shapes:NameShape sh:path data:name .
shapes:NameShape sh:minCount 1 .
shapes:NameShape sh:maxCount 1 .
`

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	// Read the complete Data graph into its own Stage.
	dataStage, err := sst.RdfRead(bufio.NewReader(strings.NewReader(dataTurtle)),
		sst.RdfFormatTurtle, sst.StrictHandler, sst.DefaultTriplexMode)
	if dataStage != nil {
		defer dataStage.Close()
	}
	if err != nil {
		return err
	}
	data := dataStage.NamedGraph(sst.IRI("urn:example:shacl:data"))

	// Read the complete Shapes graph into a second Stage.
	shapesStage, err := sst.RdfRead(bufio.NewReader(strings.NewReader(shapesTurtle)),
		sst.RdfFormatTurtle, sst.StrictHandler, sst.DefaultTriplexMode)
	if shapesStage != nil {
		defer shapesStage.Close()
	}
	if err != nil {
		return err
	}
	shapes := shapesStage.NamedGraph(sst.IRI("urn:example:shacl:shapes"))

	// Validate SST graphs directly; the returned report owns a third Stage.
	result, err := validate.ValidateSHACLNative(context.Background(), data, shapes)
	if err != nil {
		return err
	}
	defer result.Report.Stage().Close()

	fmt.Println("Data graph (Turtle):")
	fmt.Print(dataTurtle, "\n")
	fmt.Println("Shapes graph (Turtle):")
	fmt.Print(shapesTurtle, "\n")
	root := result.Report.GetIRINodeByFragment("report")
	rows := root.GetObjects(sst.IRI("http://www.w3.org/ns/shacl#result"))
	fmt.Printf("Conforms: %t\nResults: %d\n\n", result.Conforms, len(rows))
	fmt.Println("Validation report (Turtle):")
	return result.Report.RdfWrite(os.Stdout, sst.RdfFormatTurtle)
}
