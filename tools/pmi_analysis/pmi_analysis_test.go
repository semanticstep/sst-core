package main

import (
	"bufio"
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/step/p21"
	"github.com/semanticstep/sst-core/vocabularies/lci"
	"github.com/semanticstep/sst-core/vocabularies/rdfs"
	"github.com/semanticstep/sst-core/vocabularies/rep"
	"github.com/semanticstep/sst-core/vocabularies/sso"
	"github.com/stretchr/testify/require"
)

func TestPMITreeFollowsShapeRelationshipHierarchy(t *testing.T) {
	for _, kind := range []string{"direct", "compiled", "local", "unrelated", "cycle"} {
		t.Run(kind, func(t *testing.T) {
			stage := sst.OpenStage(sst.DefaultTriplexMode)
			t.Cleanup(stage.Close)
			graph := stage.CreateNamedGraph(sst.IRI("urn:uuid:12345678-1234-1234-1234-123456789abc"))
			parent := graph.CreateIRINode("parent", rep.ShapeRepresentation)
			child := graph.CreateIRINode("child", rep.ShapeRepresentation)
			switch kind {
			case "direct":
				parent.AddStatement(rep.ShapeRepresentationRelationship, child)
			case "compiled":
				parent.AddStatement(rep.ShapeRepresentationRelationshipWithPlacementTransformation, child)
			case "local":
				base := graph.CreateIRINode("base")
				base.AddStatement(rdfs.SubPropertyOf, rep.ShapeRepresentationRelationshipWithPlacementTransformation)
				property := graph.CreateIRINode("property")
				property.AddStatement(rdfs.SubPropertyOf, base)
				parent.AddStatement(property, child)
			case "unrelated":
				parent.AddStatement(rep.Item, child)
			case "cycle":
				a := graph.CreateIRINode("a")
				b := graph.CreateIRINode("b")
				a.AddStatement(rdfs.SubPropertyOf, b)
				b.AddStatement(rdfs.SubPropertyOf, a)
				parent.AddStatement(a, child)
			}
			references := buildPMIReferenceTree(child, map[sst.IBNode]bool{child: true}, map[rdfEdge]bool{})
			if kind == "unrelated" || kind == "cycle" {
				require.Empty(t, references)
				return
			}
			require.Len(t, references, 1)
			require.Equal(t, parent, references[0].subject)
			require.Equal(t, child, references[0].object)
		})
	}
}

func TestPMITreeRecognizesAS1ReifiedShapeRelationships(t *testing.T) {
	file, err := os.Open("../../step/p21/testdata/as1-ec-214.stp")
	require.NoError(t, err)
	defer file.Close()
	graph, err := p21.Import(bufio.NewReader(file), nil)
	require.NoError(t, err)
	t.Cleanup(graph.Stage().Close)

	var count int
	require.NoError(t, graph.ForIRINodes(func(node sst.IBNode) error {
		for _, triple := range node.ReifiedTriples() {
			predicate, ok := triple.Predicate().(sst.IBNode)
			if !ok || !predicate.Is(rep.ShapeRepresentationRelationshipWithPlacementTransformation) {
				continue
			}
			subject := triple.Subject().(sst.IBNode)
			object := triple.Object().(sst.IBNode)
			references := buildPMIReferenceTree(object, map[sst.IBNode]bool{object: true}, map[rdfEdge]bool{})
			found := false
			for _, reference := range references {
				if reference.rdfEdge == (rdfEdge{subject, predicate, object}) {
					found = true
					break
				}
			}
			require.True(t, found, "PMI traversal must include the asserted shape relationship")
			count++
		}
		return nil
	}))
	require.Equal(t, 13, count)
}

func TestPMIDisplayTextFormatsComment(t *testing.T) {
	stage := sst.OpenStage(sst.DefaultTriplexMode)
	graph := stage.CreateNamedGraph(sst.IRI("urn:uuid:12345678-1234-1234-1234-123456789abc"))
	node := graph.CreateIRINode("item", rep.DescriptiveRepresentationItem)
	node.AddStatement(rdfs.Comment, sst.String(`FCF\w⌖\w⌀0.05\wA\wB`))

	require.Equal(t, "FCF | ⌖ | ⌀0.05 | A | B", pmiDisplayText(node))
}

func TestNodeSummaryDoesNotAddOrdinaryComment(t *testing.T) {
	stage := sst.OpenStage(sst.DefaultTriplexMode)
	graph := stage.CreateNamedGraph(sst.IRI("urn:uuid:12345678-1234-1234-1234-123456789abc"))
	node := graph.CreateIRINode("item", rep.DescriptiveRepresentationItem)
	node.AddStatement(rdfs.Comment, sst.String("ordinary comment"))

	require.Empty(t, pmiDisplayText(node))
}

func TestNodeDisplayValuesIncludesCommentAndDatumIdentification(t *testing.T) {
	stage := sst.OpenStage(sst.DefaultTriplexMode)
	graph := stage.CreateNamedGraph(sst.IRI("urn:uuid:12345678-1234-1234-1234-123456789abc"))
	node := graph.CreateIRINode("datum", sso.Datum)
	node.AddStatement(rdfs.Comment, sst.String("Geometric tolerance for feature"))
	node.AddStatement(sso.DatumIdentification, sst.String("A"))

	require.ElementsMatch(t, []string{
		`rdfs:comment "Geometric tolerance for feature"`,
		`→ sso:datumIdentification "A"`,
	}, nodeDisplayValues(node))
}

func TestPMITreeReachesDescriptiveRepresentationItem(t *testing.T) {
	stage := sst.OpenStage(sst.DefaultTriplexMode)
	graph := stage.CreateNamedGraph(sst.IRI("urn:uuid:12345678-1234-1234-1234-123456789abc"))
	callout := graph.CreateIRINode("callout", rep.DraughtingCallout)
	association := graph.CreateIRINode("association", rep.CharacterizedItemWithinRepresentation)
	property := graph.CreateIRINode("pmi-property", lci.PropertyDefinition)
	representation := graph.CreateIRINode("representation", rep.Representation)
	description := graph.CreateIRINode("description", rep.DescriptiveRepresentationItem)
	association.AddStatement(rep.CharacterizedItemWithinRepresentation_item, callout)
	association.AddStatement(property, representation)
	representation.AddStatement(rep.Item, description)
	description.AddStatement(rdfs.Comment, sst.String(`FCF\w⌓\w0.1CZ\wA\x\nTXT\w3x`))

	references := buildPMIReferenceTree(callout, map[sst.IBNode]bool{callout: true}, map[rdfEdge]bool{})
	var output bytes.Buffer
	printReferenceTree(&output, "", callout, references)

	require.Contains(t, output.String(), `⇒ :pmi-property`)
	require.Contains(t, output.String(), `PMI "FCF | ⌓ | 0.1CZ | A"`)
	require.Contains(t, output.String(), `PMI "TXT | 3x"`)
	require.NotContains(t, output.String(), `\x`)
	require.NotContains(t, output.String(), `\n`)
}

func TestPMITreePreservesDatumSystemOrder(t *testing.T) {
	stage := sst.OpenStage(sst.DefaultTriplexMode)
	graph := stage.CreateNamedGraph(sst.IRI("urn:uuid:12345678-1234-1234-1234-123456789abc"))
	datumSystem := graph.CreateIRINode("datum-system", sso.DatumSystem)
	a := graph.CreateIRINode("z-a", sso.DatumReferenceCompartment)
	b := graph.CreateIRINode("x-b", sso.DatumReferenceCompartment)
	c := graph.CreateIRINode("a-c", sso.DatumReferenceCompartment)
	datumSystem.AddStatement(sso.DatumSystemConstituents, graph.CreateCollection(a, b, c))

	references := buildPMIReferenceTree(datumSystem, map[sst.IBNode]bool{datumSystem: true}, map[rdfEdge]bool{})
	var output bytes.Buffer
	printReferenceTree(&output, "", datumSystem, references)
	text := output.String()

	require.Less(t, strings.Index(text, "z-a"), strings.Index(text, "x-b"))
	require.Less(t, strings.Index(text, "x-b"), strings.Index(text, "a-c"))
}
