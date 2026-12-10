// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAddStatementsKeepsWindowWithSpareTriplexes(t *testing.T) {
	st := OpenStage(DefaultTriplexMode)
	defer st.Close()
	graph := st.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000060"))
	subject := graph.CreateIRINode("subject").(*ibNode)
	first := graph.CreateIRINode("first")
	second := graph.CreateIRINode("second")
	a, b, c := graph.CreateIRINode("a"), graph.CreateIRINode("b"), graph.CreateIRINode("c")

	require.NoError(t, subject.AddStatements(first, []Term{a}))
	start, end := subject.triplexStart, subject.triplexEnd

	require.NoError(t, subject.AddStatements(second, []Term{b}))
	require.NoError(t, subject.AddStatements(first, []Term{c, a, c}))
	require.Equal(t, start, subject.triplexStart, "window moved although it had spare Triplexes")
	require.Equal(t, end, subject.triplexEnd)
	require.Equal(t, []Term{a, c}, subject.GetObjects(first))
	require.Equal(t, []Term{b}, subject.GetObjects(second))
}

func TestAddStatementsAppendsAfterLastUsedTriplex(t *testing.T) {
	st := OpenStage(DefaultTriplexMode)
	defer st.Close()
	graph := st.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000061"))
	subject := graph.CreateIRINode("subject").(*ibNode)
	predicate := graph.CreateIRINode("predicate")
	var objects []Term
	for _, name := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"} {
		objects = append(objects, graph.CreateIRINode(name))
	}

	require.NoError(t, subject.AddStatements(predicate, objects[:3]))
	require.NoError(t, subject.AddStatements(predicate, objects[3:7]))
	require.NoError(t, subject.AddStatements(predicate, objects[7:]))
	require.Equal(t, objects, subject.GetObjects(predicate))
}
