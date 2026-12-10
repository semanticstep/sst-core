// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bufio"
	"bytes"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestForDeleteTriplesClearsMirrorsInEveryTriplexMode(t *testing.T) {
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		t.Run(fmt.Sprintf("mode-%d", mode), func(t *testing.T) {
			st := OpenStage(mode).(*stage)
			graph := st.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000060"))
			deleted := graph.CreateIRINode("deleted")
			kept := graph.CreateIRINode("kept")
			a := graph.CreateIRINode("a")
			b := graph.CreateIRINode("b")
			c := graph.CreateIRINode("c")
			a.AddStatement(deleted, b)
			a.AddStatement(deleted, String("literal"))
			a.AddStatement(deleted, NewLiteralCollection(Double(1), Double(2)))
			a.AddStatement(deleted, &rdfFirstProperty.ibNode)
			a.AddStatement(kept, b)
			b.AddStatement(deleted, a)
			b.AddStatement(deleted, b)
			c.AddStatement(deleted, a)

			ForDeleteTriples([]IBNode{a, b, a}, func(_ int, _ IBNode, predicate IBNode, _ Term) bool {
				return predicate == deleted
			})

			require.Empty(t, a.GetObjects(deleted))
			require.Empty(t, b.GetObjects(deleted))
			require.Equal(t, []Term{b}, a.GetObjects(kept))
			require.Equal(t, []Term{a}, c.GetObjects(deleted), "a node outside the batch keeps its Triples")
			require.NoError(t, st.validateTriplexIndexes())
		})
	}
}

func TestForDeleteAcceptsPredefinedObjects(t *testing.T) {
	st := OpenStage(DefaultTriplexMode).(*stage)
	graph := st.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000061"))
	predicate := graph.CreateIRINode("predicate")
	subject := graph.CreateIRINode("subject")
	subject.AddStatement(predicate, &rdfFirstProperty.ibNode)

	subject.ForDelete(func(int, IBNode, IBNode, Term) bool { return true })

	require.Empty(t, subject.GetObjects(predicate))
	require.NoError(t, st.validateTriplexIndexes())
}

func TestDeleteNodesLeavesNoFlagsAfterAPanic(t *testing.T) {
	st := OpenStage(DefaultTriplexMode).(*stage)
	graph := st.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000062"))
	predicate := graph.CreateIRINode("predicate")
	live := graph.CreateIRINode("live")
	other := graph.CreateIRINode("other")
	subject := graph.CreateIRINode("subject")
	subject.AddStatement(predicate, live)
	subject.AddStatement(predicate, other)
	referenced := st.referencedGraphByURI("http://example.org/vocabulary").CreateIRINode("term")

	require.Panics(t, func() { DeleteNodes([]IBNode{live, referenced}) })
	require.True(t, live.IsValid())
	require.Zero(t, live.(*ibNode).flags&(ibNodeFlagDeleting|ibNodeFlagDeletePeer))

	DeleteNodes([]IBNode{other})
	require.Equal(t, []Term{live}, subject.GetObjects(predicate), "a later batch keeps Triples naming the surviving node")
	require.Zero(t, subject.(*ibNode).flags&(ibNodeFlagDeleting|ibNodeFlagDeletePeer))
	require.NoError(t, st.validateTriplexIndexes())
}

func TestDeleteNodesDropsEveryTriplexNamingTheBatch(t *testing.T) {
	st := OpenStage(DefaultTriplexMode).(*stage)
	graph := st.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000063"))
	predicate := graph.CreateIRINode("predicate")
	deleted := graph.CreateIRINode("deleted")
	peer := graph.CreateIRINode("peer")
	alsoDeleted := graph.CreateIRINode("also-deleted")
	peer.AddStatement(predicate, graph.CreateCollection(deleted, peer, deleted))
	peer.AddStatement(predicate, deleted)
	deleted.AddStatement(predicate, alsoDeleted)
	deleted.AddStatement(predicate, &rdfFirstProperty.ibNode)
	predefinedFlags := rdfFirstProperty.flags

	DeleteNodes([]IBNode{deleted, alsoDeleted, deleted})

	require.False(t, deleted.IsValid())
	require.False(t, alsoDeleted.IsValid())
	require.Len(t, peer.GetObjects(predicate), 1, "only the collection is left")
	collection := peer.GetObjects(predicate)[0].(TermCollection)
	require.Equal(t, []Term{peer}, collection.Members())
	require.Equal(t, predefinedFlags, rdfFirstProperty.flags, "predefined nodes are shared and stay untouched")
	require.NoError(t, st.validateTriplexIndexes())
}

// The server derives index documents from received graphs unsorted, as a rebuild does.
func TestSstReadKeepsTheSortedTripleOrder(t *testing.T) {
	graph := OpenStage(DefaultTriplexMode).CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000064"))
	p, q := graph.CreateIRINode("p"), graph.CreateIRINode("q")
	nodes := []IBNode{graph.CreateIRINode("z"), graph.CreateIRINode("a"), graph.CreateBlankNode()}
	for i, node := range nodes {
		node.AddStatement(q, String(fmt.Sprintf("last %d", i)))
		node.AddStatement(p, nodes[(i+1)%len(nodes)])
		node.AddStatement(q, IntegerOf(int64(i)))
		node.AddStatement(p, NewLiteralCollection(String("b"), String("a")))
	}
	var content bytes.Buffer
	require.NoError(t, graph.SstWrite(&content))
	read, err := SstRead(bufio.NewReader(bytes.NewReader(content.Bytes())), DefaultTriplexMode)
	require.NoError(t, err)

	order := func() map[*ibNode][]triplex {
		all := map[*ibNode][]triplex{}
		_ = read.(*namedGraph).forAllIBNodes(func(node *ibNode) error {
			_ = node.forAllTriplexes(func(i int, tx triplex, kind triplexKind) (triplex, error) {
				if kind == subjectTriplexKind {
					all[node] = append(all[node], tx)
				}
				return triplex{}, nil
			})
			return nil
		})
		return all
	}
	before := order()
	read.SortTriples()
	require.Equal(t, before, order())
}

func TestDeleteNodesMarksOtherNamedGraphsItChanges(t *testing.T) {
	st := OpenStage(DefaultTriplexMode).(*stage)
	deletedIn := st.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000065"))
	referring := st.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000066"))
	deleted := deletedIn.CreateIRINode("deleted")
	referring.CreateIRINode("subject").AddStatement(referring.CreateIRINode("predicate"), deleted)
	referring.(*namedGraph).flags.modified = false

	DeleteNodes([]IBNode{deleted})

	require.True(t, referring.IsModified())
	require.NoError(t, st.validateTriplexIndexes())
}
