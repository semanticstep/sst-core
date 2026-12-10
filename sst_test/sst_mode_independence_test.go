// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst_test

import (
	"bufio"
	"bytes"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	_ "github.com/semanticstep/sst-core/vocabularies/dict"
	"github.com/semanticstep/sst-core/vocabularies/lci"
	"github.com/semanticstep/sst-core/vocabularies/rdfs"
	"github.com/stretchr/testify/require"
)

func makeModeIndependentSstGraph(t *testing.T, mode sst.TriplexMode, withCollection bool) sst.NamedGraph {
	t.Helper()
	stage := sst.OpenStage(mode)
	t.Cleanup(stage.Close)
	graph := stage.CreateNamedGraph(sst.IRI("urn:uuid:943391ce-a949-4673-93ba-8016016f5a85"))
	a := graph.CreateIRINode("A", lci.Person)
	b := graph.CreateIRINode("B", lci.Person)
	predicate := graph.CreateIRINode("P", lci.Person)
	shared := graph.CreateBlankNode(lci.Person)
	nested := graph.CreateBlankNode(lci.Person)
	shared.AddStatement(rdfs.Label, sst.String("shared"))
	shared.AddStatement(lci.Contains, nested)
	nested.AddStatement(rdfs.Label, sst.String("nested"))
	a.AddStatement(lci.Contains, shared)
	b.AddStatement(lci.Contains, shared)
	a.AddStatement(predicate, b)
	if withCollection {
		a.AddStatement(lci.Contains, graph.CreateCollection(b, sst.String("member"), nested))
	}
	a.AddStatement(rdfs.Comment, sst.NewLiteralCollection(sst.IntegerOf(1), sst.IntegerOf(2)))
	return graph
}

func TestSstBytesIndependentOfTriplexMode(t *testing.T) {
	modes := []sst.TriplexMode{
		sst.DefaultTriplexMode,
		sst.SubjectObjectTriplexMode,
		sst.SubjectTriplexMode,
	}
	var expected []byte
	for _, mode := range modes {
		graph := makeModeIndependentSstGraph(t, mode, false)
		var written bytes.Buffer
		require.NoError(t, graph.SstWrite(&written))
		if expected == nil {
			expected = written.Bytes()
		} else {
			require.Equal(t, expected, written.Bytes(), "newly created graph, mode %d", mode)
		}
	}
	collectionGraph := makeModeIndependentSstGraph(t, sst.DefaultTriplexMode, true)
	var collectionBytes bytes.Buffer
	require.NoError(t, collectionGraph.SstWrite(&collectionBytes))
	for _, original := range [][]byte{expected, collectionBytes.Bytes()} {
		for _, mode := range modes {
			loaded, err := sst.SstRead(bufio.NewReader(bytes.NewReader(original)), mode)
			require.NoError(t, err)
			var rewritten bytes.Buffer
			require.NoError(t, loaded.SstWrite(&rewritten))
			loaded.Stage().Close()
			require.Equal(t, original, rewritten.Bytes(), "read and rewritten graph, mode %d", mode)
		}
	}
}
