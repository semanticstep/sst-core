// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package filterextraction

import (
	"bufio"
	"fmt"
	"io"
	"log"
	"os"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/step/p21"
	"github.com/semanticstep/sst-core/vocabularies/rdfs"
	"github.com/semanticstep/sst-core/vocabularies/rep"
	"github.com/semanticstep/sst-core/vocabularies/sso"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Each part's shape holds an axis only; its solid sits in the assembly's context, related to the
// part's shape one way round for part A and the other for part B.
func TestExtractImportedGraphs_KeepsRelatedSolidWithItsPart(t *testing.T) {
	file, err := os.Open("testdata/related-solids-214.stp")
	require.NoError(t, err)
	defer file.Close()
	graph, err := p21.Import(bufio.NewReader(file), log.New(io.Discard, "", 0))
	require.NoError(t, err)
	stage := graph.Stage()
	defer stage.Close()

	usages, err := CollectNodeAsPredicateUsages(graph)
	require.NoError(t, err)
	groups, err := SearchRootNodes(graph)
	require.NoError(t, err)
	require.NoError(t, ExtractImportedGraphs(graph, groups, usages))

	assemblyShape := definingGeometry(t, stage, "ASM")
	for _, id := range []string{"A", "B"} {
		shape := definingGeometry(t, stage, id)
		solid := nodeLabelled(t, stage, "solid "+id)
		holders := subjectsOf(t, solid, rep.Item)
		require.Len(t, holders, 1, "part %s", id)
		for _, node := range []sst.IBNode{holders[0], solid} {
			assert.Equal(t, shape.OwningGraph().IRI(), node.OwningGraph().IRI(), "part %s: %s", id, node.TypeOf().IRI())
		}
		assert.NotEqual(t, assemblyShape.OwningGraph().IRI(), solid.OwningGraph().IRI(), "part %s", id)
		design := subjectsOf(t, shape, sso.DefiningGeometry)
		require.Len(t, design, 1, "part %s", id)
		assert.Contains(t, importClosure(design[0].OwningGraph()), solid.OwningGraph(), "part %s", id)
	}
	assert.Empty(t, unreachableReferences(stage))
}

func TestAttachRelatedRepresentations(t *testing.T) {
	const prefixes = `
@prefix : <urn:uuid:41414141-4141-4141-8141-414141414141#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix rep: <http://ontology.semanticstep.net/rep#> .
@prefix sso: <http://ontology.semanticstep.net/sso#> .
<urn:uuid:41414141-4141-4141-8141-414141414141> a owl:Ontology .
:shared a rep:GeometricRepresentationContext .
:own a rep:GeometricRepresentationContext .
:other a rep:GeometricRepresentationContext .
:part a sso:Part_PartDesign ; sso:definingGeometry :shape .
:shape a rep:ShapeRepresentation ; rep:contextOfItems :own .
`
	tests := []struct {
		name, input string
		attached    []string
		copied      map[string][]string
	}{{
		name: "chain into a shared context",
		input: `:solid a rep:AdvancedBrepShapeRepresentation ; rep:contextOfItems :shared ;
  rep:shapeRepresentationRelationship :shape .
:extra a rep:ShapeRepresentation ; rep:contextOfItems :shared ;
  rep:shapeRepresentationRelationship :solid .`,
		attached: []string{"solid", "extra"},
	}, {
		name: "chain through the shape's own context",
		input: `:axis a rep:ShapeRepresentation ; rep:contextOfItems :own ;
  rep:shapeRepresentationRelationship :shape .
:solid a rep:AdvancedBrepShapeRepresentation ; rep:contextOfItems :shared ;
  rep:shapeRepresentationRelationship :axis .`,
		attached: []string{"axis", "solid"},
	}, {
		name: "only the shape's own context",
		input: `:solid a rep:AdvancedBrepShapeRepresentation ; rep:contextOfItems :own ;
  rep:shapeRepresentationRelationship :shape .`,
	}, {
		name: "reached from two designs' shapes",
		input: `:solid a rep:AdvancedBrepShapeRepresentation ; rep:contextOfItems :shared ;
  rep:shapeRepresentationRelationship :shape, :otherShape .
:otherPart a sso:Part_PartDesign ; sso:definingGeometry :otherShape .
:otherShape a rep:ShapeRepresentation ; rep:contextOfItems :other .`,
		copied: map[string][]string{"solid": {"shape", "otherShape"}},
	}, {
		name: "shared through a chain",
		input: `:solid a rep:AdvancedBrepShapeRepresentation ; rep:contextOfItems :shared ;
  rep:shapeRepresentationRelationship :extra .
:extra a rep:ShapeRepresentation ; rep:contextOfItems :shared ;
  rep:shapeRepresentationRelationship :shape, :otherShape .
:otherPart a sso:Part_PartDesign ; sso:definingGeometry :otherShape .
:otherShape a rep:ShapeRepresentation ; rep:contextOfItems :other .`,
	}, {
		name: "shared within the shapes' own context",
		input: `:solid a rep:AdvancedBrepShapeRepresentation ; rep:contextOfItems :own ;
  rep:shapeRepresentationRelationship :shape, :otherShape .
:otherPart a sso:Part_PartDesign ; sso:definingGeometry :otherShape .
:otherShape a rep:ShapeRepresentation ; rep:contextOfItems :own .`,
	}, {
		name: "placement relationship",
		input: `:solid a rep:AdvancedBrepShapeRepresentation ; rep:contextOfItems :shared ;
  rep:shapeRepresentationRelationshipWithPlacementTransformation :shape .`,
	}}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, root := readTurtle(t, prefixes+test.input)
			attached, copiedFor, err := attachRelatedRepresentations(root)
			require.NoError(t, err)
			shape := mustNode(t, root, "shape")
			want := map[sst.IBNode]sst.IBNode{}
			for _, fragment := range test.attached {
				want[mustNode(t, root, fragment)] = shape
			}
			assert.Equal(t, len(want), len(attached))
			for node, anchor := range want {
				assert.Same(t, anchor, attached[node], node.Fragment())
			}
			assert.Equal(t, len(test.copied), len(copiedFor))
			for fragment, shapes := range test.copied {
				got := copiedFor[mustNode(t, root, fragment)]
				assert.Len(t, got, len(shapes), fragment)
				for _, shape := range shapes {
					assert.True(t, got[mustNode(t, root, shape)], "%s copied for %s", fragment, shape)
				}
			}
		})
	}
}

func definingGeometry(t *testing.T, stage sst.Stage, id string) sst.IBNode {
	t.Helper()
	var shapes []sst.IBNode
	for _, graph := range stage.NamedGraphs() {
		require.NoError(t, graph.ForIRINodes(func(node sst.IBNode) error {
			for _, value := range node.GetObjects(sso.ID) {
				if fmt.Sprint(value) != id {
					continue
				}
				for _, shape := range node.GetObjects(sso.DefiningGeometry) {
					shapes = append(shapes, shape.(sst.IBNode))
				}
			}
			return nil
		}))
	}
	require.Len(t, shapes, 1, "shape of %s", id)
	return shapes[0]
}

func nodeLabelled(t *testing.T, stage sst.Stage, label string) sst.IBNode {
	t.Helper()
	var found []sst.IBNode
	for _, graph := range stage.NamedGraphs() {
		require.NoError(t, graph.ForIRINodes(func(node sst.IBNode) error {
			for _, value := range node.GetObjects(rdfs.Label) {
				if fmt.Sprint(value) == label {
					found = append(found, node)
				}
			}
			return nil
		}))
	}
	require.Len(t, found, 1, label)
	return found[0]
}

func subjectsOf(t *testing.T, object sst.IBNode, predicate sst.Elementer) []sst.IBNode {
	t.Helper()
	var subjects []sst.IBNode
	require.NoError(t, object.ForAll(func(_ int, subject, p sst.IBNode, o sst.Term) error {
		if subject != object && o == sst.Term(object) && p.Is(predicate) {
			subjects = append(subjects, subject)
		}
		return nil
	}))
	return subjects
}

func importClosure(graph sst.NamedGraph) []sst.NamedGraph {
	seen := map[sst.NamedGraph]bool{}
	var closure []sst.NamedGraph
	pending := []sst.NamedGraph{graph}
	for len(pending) != 0 {
		next := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if !seen[next] {
			seen[next] = true
			closure = append(closure, next)
			pending = append(pending, next.DirectImports()...)
		}
	}
	return closure
}

// One solid, in a context part C's shape shares, is related to the shapes of parts A, B and C.
func TestExtractImportedGraphs_CopiesSharedSolidForEachPart(t *testing.T) {
	file, err := os.Open("testdata/shared-solid-214.stp")
	require.NoError(t, err)
	defer file.Close()
	graph, err := p21.Import(bufio.NewReader(file), log.New(io.Discard, "", 0))
	require.NoError(t, err)
	stage := graph.Stage()
	defer stage.Close()

	usages, err := CollectNodeAsPredicateUsages(graph)
	require.NoError(t, err)
	groups, err := SearchRootNodes(graph)
	require.NoError(t, err)
	require.NoError(t, ExtractImportedGraphs(graph, groups, usages))

	graphs := map[sst.IRI]bool{}
	for _, id := range []string{"A", "B", "C"} {
		shape := definingGeometry(t, stage, id)
		solids := subjectsOf(t, shape, rep.ShapeRepresentationRelationship)
		require.Len(t, solids, 1, "part %s is related to one solid", id)
		assert.Equal(t, shape.OwningGraph().IRI(), solids[0].OwningGraph().IRI(), "part %s", id)
		for _, item := range solids[0].GetObjects(rep.Item) {
			brep := item.(sst.IBNode)
			assert.Equal(t, shape.OwningGraph().IRI(), brep.OwningGraph().IRI(), "part %s", id)
			assert.Equal(t, "shared solid", fmt.Sprint(brep.GetObjects(rdfs.Label)[0]), "part %s", id)
		}
		design := subjectsOf(t, shape, sso.DefiningGeometry)
		require.Len(t, design, 1, "part %s", id)
		assert.Contains(t, importClosure(design[0].OwningGraph()), shape.OwningGraph(), "part %s", id)
		graphs[shape.OwningGraph().IRI()] = true
	}
	assert.Len(t, graphs, 3)
	assert.Empty(t, unreachableReferences(stage))
}
