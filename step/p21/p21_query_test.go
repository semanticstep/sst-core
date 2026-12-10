// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package p21

import (
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/vocabularies/lci"
	"github.com/semanticstep/sst-core/vocabularies/owl"
	"github.com/semanticstep/sst-core/vocabularies/rdf"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestStageVocabularyNodeFindsReferencedAndLocalVocabularies(t *testing.T) {
	graph := sst.OpenStage(sst.DefaultTriplexMode).CreateNamedGraph(sst.IRI("urn:uuid:" + uuid.NewString()))
	require.Nil(t, stageVocabularyNode(graph, &lci.ArrangedPartOf), "an unused term has no node")

	child, parent := graph.CreateIRINode("child"), graph.CreateIRINode("parent")
	child.AddStatement(&lci.ArrangedPartOf, parent)
	require.True(t, stageVocabularyNode(graph, &lci.ArrangedPartOf).Is(&lci.ArrangedPartOf))

	stage := sst.OpenStage(sst.DefaultTriplexMode)
	vocabulary := stage.CreateNamedGraph(sst.IRI(lci.ArrangedPartOf.Vocabulary.BaseIRI))
	local := vocabulary.CreateIRINode(lci.ArrangedPartOf.Name)
	data := stage.CreateNamedGraph(sst.IRI("urn:uuid:" + uuid.NewString()))
	require.Equal(t, local, stageVocabularyNode(data, &lci.ArrangedPartOf), "a vocabulary loaded as a local graph is found too")
}

func TestForTriplesMatchesThroughTheIndexes(t *testing.T) {
	graph := sst.OpenStage(sst.DefaultTriplexMode).CreateNamedGraph(sst.IRI("urn:uuid:" + uuid.NewString()))
	property, other := graph.CreateIRINode("property"), graph.CreateIRINode("other")
	property.AddStatement(&rdf.Type, &owl.ObjectProperty)
	other.AddStatement(property, sst.String("value"))
	typeNode := stageVocabularyNode(graph, &rdf.Type)

	var typed []sst.IBNode
	forTriples(graph, typeNode, stageVocabularyNode(graph, &owl.ObjectProperty), func(subject sst.IBNode, _ sst.Term) bool {
		typed = append(typed, subject)
		return true
	})
	require.Equal(t, []sst.IBNode{property}, typed)

	// The graph's metadata, rdf:type owl:Ontology, matches too and must not stop the walk.
	var typedAny []sst.IBNode
	forTriples(graph, typeNode, nil, func(subject sst.IBNode, _ sst.Term) bool {
		typedAny = append(typedAny, subject)
		return true
	})
	require.Contains(t, typedAny, property)
	if root := graph.GetIRINodeByFragment(""); root != nil {
		root.Delete()
	}
	typedAny = typedAny[:0]
	forTriples(graph, typeNode, nil, func(subject sst.IBNode, _ sst.Term) bool {
		typedAny = append(typedAny, subject)
		return true
	})
	require.Equal(t, []sst.IBNode{property}, typedAny, "metadata without a root node names the graph by IRI")

	var uses int
	forTriples(graph, property, nil, func(sst.IBNode, sst.Term) bool { uses++; return false })
	require.Equal(t, 1, uses, "returning false stops the walk")

	property.Delete()
	require.Panics(t, func() { forTriples(graph, property, nil, func(sst.IBNode, sst.Term) bool { return true }) })
}

func TestNodeNameNamesBlankNodesByID(t *testing.T) {
	graph := sst.OpenStage(sst.DefaultTriplexMode).CreateNamedGraph(sst.IRI("urn:uuid:" + uuid.NewString()))
	blank := graph.CreateBlankNode()
	require.Equal(t, "_:"+blank.ID().String(), nodeName(blank))
	iri := graph.CreateIRINode("node")
	require.Equal(t, iri.IRI().String(), nodeName(iri))
}
