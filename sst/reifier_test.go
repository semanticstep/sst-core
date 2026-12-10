// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNamedGraphCreateIRIReifier(t *testing.T) {
	stage := OpenStage(DefaultTriplexMode)
	t.Cleanup(stage.Close)
	graph := stage.CreateNamedGraph(IRI("https://example.com/reifier"))
	subject := graph.CreateIRINode("subject")
	predicate := graph.CreateIRINode("predicate")
	object := String("object")

	reifier := graph.CreateIRIReifier("relationship1", subject, predicate, object)

	require.NotNil(t, reifier)
	assert.True(t, reifier.IsIRINode())
	assert.Equal(t, "relationship1", reifier.Fragment())
	assert.True(t, reifier.CheckTriple(rdfType, rdfStatement))
	assert.True(t, reifier.CheckTriple(rdfSubject, subject))
	assert.True(t, reifier.CheckTriple(rdfPredicate, predicate))
	assert.True(t, reifier.CheckTriple(rdfObject, object))
	assert.True(t, reifier.IsReifier())
	reified := reifier.ReifiedTriples()
	require.Len(t, reified, 1)
	assert.Equal(t, subject, reified[0].Subject())
	assert.Equal(t, predicate, reified[0].Predicate())
	assert.Equal(t, object, reified[0].Object())
	assert.False(t, subject.CheckTriple(predicate, object), "creating a reifier must not assert the triple")
}

func TestNamedGraphCreateIRIReifierWithGeneratedFragment(t *testing.T) {
	stage := OpenStage(DefaultTriplexMode)
	t.Cleanup(stage.Close)
	graph := stage.CreateNamedGraph(IRI("https://example.com/generated-reifier"))
	subject := graph.CreateIRINode("subject")
	predicate := graph.CreateIRINode("predicate")

	reifier := graph.CreateIRIReifier("", subject, predicate, String("object"))

	require.NotNil(t, reifier)
	assert.True(t, reifier.IsIRINode())
	assert.NotEmpty(t, reifier.Fragment())
}

func TestNamedGraphCreateBlankReifier(t *testing.T) {
	stage := OpenStage(DefaultTriplexMode)
	t.Cleanup(stage.Close)
	graph := stage.CreateNamedGraph(IRI("https://example.com/blank-reifier"))
	subject := graph.CreateIRINode("subject")
	predicate := graph.CreateIRINode("predicate")
	object := graph.CreateIRINode("object")

	reifier := graph.CreateBlankReifier(subject, predicate, object)

	require.NotNil(t, reifier)
	assert.True(t, reifier.IsBlankNode())
	assert.True(t, reifier.CheckTriple(rdfType, rdfStatement))
	assert.True(t, reifier.CheckTriple(rdfSubject, subject))
	assert.True(t, reifier.CheckTriple(rdfPredicate, predicate))
	assert.True(t, reifier.CheckTriple(rdfObject, object))
	assert.Equal(t, []IBNode{reifier}, stage.FindReifiers(subject, predicate, object))
}

func TestStageFindReifiers(t *testing.T) {
	stage := OpenStage(DefaultTriplexMode)
	t.Cleanup(stage.Close)
	graph := stage.CreateNamedGraph(IRI("https://example.com/reifiers"))
	subject := graph.CreateIRINode("subject")
	predicate := graph.CreateIRINode("predicate")
	object := graph.CreateIRINode("object")
	otherObject := graph.CreateIRINode("other-object")

	first := graph.CreateIRIReifier("first", subject, predicate, object)
	second := graph.CreateBlankReifier(subject, predicate, object)
	graph.CreateIRIReifier("other", subject, predicate, otherObject)

	reifiers := stage.FindReifiers(subject, predicate, object)

	require.Len(t, reifiers, 2)
	assert.ElementsMatch(t, []IBNode{first, second}, reifiers)
	assert.Empty(t, stage.FindReifiers(subject, predicate, String("missing")))
}

func TestStageFindReifiersUsesRDFStructure(t *testing.T) {
	stage := OpenStage(DefaultTriplexMode)
	t.Cleanup(stage.Close)
	graph := stage.CreateNamedGraph(IRI("https://example.com/structural-reifier"))
	subject := graph.CreateIRINode("subject")
	predicate := graph.CreateIRINode("predicate")
	object := graph.CreateIRINode("object")
	reifier := graph.CreateIRINode("reifier")
	reifier.AddStatement(rdfSubject, subject)
	reifier.AddStatement(rdfPredicate, predicate)
	reifier.AddStatement(rdfObject, object)

	assert.False(t, reifier.IsReifier())
	assert.Empty(t, reifier.ReifiedTriples())
	assert.Empty(t, stage.FindReifiers(subject, predicate, object))

	reifier.AddStatement(rdfType, rdfStatement)
	assert.True(t, reifier.IsReifier())
	assert.Equal(t, []IBNode{reifier}, stage.FindReifiers(subject, predicate, object))
}

func TestIBNodeIncompleteStatementIsNotReifier(t *testing.T) {
	stage := OpenStage(DefaultTriplexMode)
	t.Cleanup(stage.Close)
	graph := stage.CreateNamedGraph(IRI("https://example.com/incomplete-reifier"))
	reifier := graph.CreateIRINode("reifier", rdfStatement)
	reifier.AddStatement(rdfSubject, graph.CreateIRINode("subject"))

	assert.False(t, reifier.IsReifier())
	assert.Empty(t, reifier.ReifiedTriples())
}

func TestIBNodeAmbiguousStatementIsNotReifier(t *testing.T) {
	stage := OpenStage(DefaultTriplexMode)
	t.Cleanup(stage.Close)
	graph := stage.CreateNamedGraph(IRI("https://example.com/ambiguous-reifier"))
	subject := graph.CreateIRINode("subject")
	predicate := graph.CreateIRINode("predicate")
	reifier := graph.CreateIRIReifier("reifier", subject, predicate, String("first"))
	reifier.AddStatement(rdfObject, String("second"))

	assert.False(t, reifier.IsReifier())
	assert.Empty(t, reifier.ReifiedTriples())
}
