// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// canonicalTriples renders a NamedGraph's IRI nodes and their Subject Triples, blank collections
// by their members, independent of order and blank node IDs.
func canonicalTriples(t *testing.T, graph NamedGraph) []string {
	t.Helper()
	var term func(Term) string
	term = func(o Term) string {
		switch v := o.(type) {
		case IBNode:
			if col, ok := v.AsCollection(); ok {
				var members []string
				col.ForMembers(func(_ int, m Term) { members = append(members, term(m)) })
				return "(" + strings.Join(members, " ") + ")"
			}
			if v.IsBlankNode() {
				return "_:blank"
			}
			return v.IRI().String()
		case LiteralCollection:
			var members []string
			v.ForMembers(func(_ int, l Literal) { members = append(members, fmt.Sprint(l)) })
			return "[" + strings.Join(members, " ") + "]"
		default:
			return fmt.Sprintf("%T %v", o, o)
		}
	}
	var out []string
	require.NoError(t, graph.ForIRINodes(func(n IBNode) error {
		return n.ForAll(func(_ int, s, p IBNode, o Term) error {
			if s == n {
				out = append(out, n.Fragment()+" "+p.IRI().String()+" "+term(o))
			}
			return nil
		})
	}))
	slices.Sort(out)
	return out
}

func liveTriplexes(g *namedGraph) int {
	live := 0
	for _, tx := range g.triplexStorage {
		if tx.p != nil {
			live++
		}
	}
	return live
}

type builderFixture struct {
	vocabulary *namedGraph
	class      IBNode
	property   IBNode
}

func newBuilderFixture(st *stage) builderFixture {
	vocabulary := st.referencedGraphByURI("http://example.org/vocabulary")
	return builderFixture{
		vocabulary: vocabulary,
		class:      vocabulary.CreateIRINode("Class"),
		property:   vocabulary.CreateIRINode("property"),
	}
}

// fill writes the same content through add and collection, which are either the
// NamedGraph's own methods or a GraphBuilder's; keep is Keep for a GraphBuilder.
func (f builderFixture) fill(graph NamedGraph, keep func(IBNode), add func(s IBNode, p Node, o Term) bool, collection func(...Term) TermCollection) {
	a, b, local := graph.CreateIRINode("a"), graph.CreateIRINode("b"), graph.CreateIRINode("local")
	keep(a)
	keep(b)
	keep(local)
	add(a, rdfType, f.class)
	add(a, f.property, b)
	add(a, f.property, String("text"))
	add(a, f.property, NewLiteralCollection(Double(1), Double(2)))
	add(a, local, b)
	add(b, f.property, collection(a, String("member"), a))
	add(b, local, collection(IntegerOf(int64(1)), collection(b)))
	for i := range 2 * builderDedupScanLimit {
		add(local, f.property, IntegerOf(int64(i)))
	}
}

func TestGraphBuilderWritesWhatAddStatementWrites(t *testing.T) {
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		t.Run(fmt.Sprintf("mode-%d", mode), func(t *testing.T) {
			want := OpenStage(mode).(*stage)
			wantGraph := want.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000070"))
			newBuilderFixture(want).fill(wantGraph, func(IBNode) {}, func(s IBNode, p Node, o Term) bool {
				s.AddStatement(p, o)
				return true
			}, wantGraph.CreateCollection)

			got := OpenStage(mode).(*stage)
			gotGraph := got.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000070"))
			b := NewGraphBuilder(gotGraph)
			fixture := newBuilderFixture(got)
			fixture.fill(gotGraph, b.Keep, b.Add, b.CreateCollection)
			require.NoError(t, b.Build())

			require.Equal(t, canonicalTriples(t, wantGraph), canonicalTriples(t, gotGraph))
			require.NoError(t, got.validateTriplexIndexes())
			g := gotGraph.(*namedGraph)
			require.Equal(t, len(g.triplexStorage), liveTriplexes(g), "every window is full")
			require.Equal(t, liveTriplexes(want.referencedGraphs["http://example.org/vocabulary"]),
				liveTriplexes(got.referencedGraphs["http://example.org/vocabulary"]))
			typeIRI := func(g NamedGraph) IRI {
				if typ := g.GetIRINodeByFragment("a").TypeOf(); typ != nil {
					return typ.IRI()
				}
				return ""
			}
			require.Equal(t, typeIRI(wantGraph), typeIRI(gotGraph), "typeOf is replayed")

			// The built content is an ordinary graph from here on.
			a := gotGraph.GetIRINodeByFragment("a")
			a.AddStatement(fixture.property, String("later"))
			a.Delete()
			require.NoError(t, got.validateTriplexIndexes())
		})
	}
}

func TestGraphBuilderDeduplicates(t *testing.T) {
	st := OpenStage(DefaultTriplexMode).(*stage)
	graph := st.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000071"))
	f := newBuilderFixture(st)
	b := NewGraphBuilder(graph)
	s, o := graph.CreateIRINode("s"), graph.CreateIRINode("o")
	b.Keep(s)
	b.Keep(o)
	require.True(t, b.Add(s, f.property, o))
	require.False(t, b.Add(s, f.property, o))
	require.True(t, b.Add(s, f.property, String("x")))
	require.False(t, b.Add(s, f.property, String("x")))
	for i := range 2 * builderDedupScanLimit {
		require.True(t, b.Add(s, f.property, IntegerOf(int64(i))))
	}
	require.False(t, b.Add(s, f.property, IntegerOf(int64(3))), "the map past the scan limit finds old Triples")
	require.False(t, b.Add(s, f.property, String("x")))
	require.True(t, b.Add(s, f.property, NewLiteralCollection(IntegerOf(int64(1)), IntegerOf(int64(2)))))
	require.False(t, b.Add(s, f.property, NewLiteralCollection(IntegerOf(int64(1)), IntegerOf(int64(2)))))
	require.True(t, b.Add(s, f.property, NewLiteralCollection(IntegerOf(int64(1)), IntegerOf(int64(3)))))
	require.True(t, b.Add(s, f.property, NewLiteralCollection(String("a\x00b"))))
	require.True(t, b.Add(s, f.property, NewLiteralCollection(String("a"), String("b"))), "members are not joined ambiguously")
	require.Len(t, b.Objects(s, f.property), 2*builderDedupScanLimit+6)
	require.NoError(t, b.Build())
	require.Len(t, s.GetObjects(f.property), 2*builderDedupScanLimit+6)
	require.Panics(t, func() { b.Objects(s, f.property) }, "a built GraphBuilder answers no more queries")
	require.NoError(t, st.validateTriplexIndexes())
}

func TestGraphBuilderReplacesContentAndDetachesTheRest(t *testing.T) {
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		t.Run(fmt.Sprintf("mode-%d", mode), func(t *testing.T) { testGraphBuilderReplacesContent(t, mode) })
	}
}

func testGraphBuilderReplacesContent(t *testing.T, mode TriplexMode) {
	st := OpenStage(mode).(*stage)
	graph := st.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000072"))
	f := newBuilderFixture(st)
	kept, keptQuiet, raw := graph.CreateIRINode("kept"), graph.CreateIRINode("quiet"), graph.CreateIRINode("raw")
	rawList := graph.CreateCollection(kept, raw, String("v"))
	kept.AddStatement(f.property, rawList)
	kept.AddStatement(rdfType, f.class)
	raw.AddStatement(f.property, kept)
	raw.AddStatement(rdfType, f.class)
	keptQuiet.AddStatement(f.property, String("old"))

	b := NewGraphBuilder(graph)
	b.Keep(keptQuiet)
	b.Keep(kept)
	b.Add(kept, f.property, String("new"))
	b.Add(kept, f.property, raw)
	b.Add(kept, raw, String("raw as predicate"))
	b.Add(raw, f.property, kept)
	b.Add(kept, f.property, rawList)
	unkept := graph.CreateIRINode("unkept")
	b.Add(kept, f.property, unkept)
	require.Len(t, b.Objects(kept, f.property), 4, "reads before Build see every added Triple")
	require.NoError(t, b.Build())

	require.Nil(t, graph.GetIRINodeByFragment("raw"))
	require.Nil(t, graph.GetIRINodeByFragment("unkept"), "a node that is not kept leaves, however new")
	require.Equal(t, kept, graph.GetIRINodeByFragment("kept"))
	require.Equal(t, keptQuiet, graph.GetIRINodeByFragment("quiet"))
	require.Equal(t, []Term{String("new")}, kept.GetObjects(f.property))
	require.Nil(t, kept.TypeOf(), "old types go with the old Triples")
	require.Zero(t, keptQuiet.TripleCount())

	// Detached nodes still read their previous Triples, with the identity of kept nodes.
	require.Equal(t, []Term{kept}, raw.GetObjects(f.property))
	require.Equal(t, []Term{kept, raw, String("v")}, rawList.Members())
	require.Panics(t, func() { raw.AddStatement(f.property, String("x")) })

	require.NoError(t, st.validateTriplexIndexes())
	vocabulary := st.referencedGraphs["http://example.org/vocabulary"]
	require.Zero(t, f.class.TripleCount(), "the class no longer indexes the old rdf:type Triples")
	require.Equal(t, len(vocabulary.triplexStorage), liveTriplexes(vocabulary))
}

func TestGraphBuilderRejectsTriplesOfOtherLocalGraphs(t *testing.T) {
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		for _, asPredicate := range []bool{false, true} {
			t.Run(fmt.Sprintf("mode-%d-predicate-%v", mode, asPredicate), func(t *testing.T) {
				st := OpenStage(mode).(*stage)
				graph := st.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000073"))
				other := st.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000074"))
				target := graph.CreateIRINode("target")
				if asPredicate {
					other.CreateIRINode("s").AddStatement(target, String("v"))
				} else {
					other.CreateIRINode("s").AddStatement(other.CreateIRINode("p"), target)
				}

				limit := target.(*ibNode).readTriplexLimit
				b := NewGraphBuilder(graph)
				b.Keep(target)
				b.Add(target, other.CreateIRINode("q"), b.CreateCollection(String("m")))
				require.ErrorIs(t, b.Build(), ErrGraphBuilderForeignTriples)
				require.Empty(t, graph.(*namedGraph).uuidNodes, "the new collection did not join the NamedGraph")
				require.Equal(t, limit, target.(*ibNode).readTriplexLimit)
				require.Same(t, graph.(*namedGraph), target.(*ibNode).ng)
				require.NoError(t, st.validateTriplexIndexes())
			})
		}
	}
}

func TestGraphBuilderLeavesOtherLocalGraphsAlone(t *testing.T) {
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		t.Run(fmt.Sprintf("mode-%d", mode), func(t *testing.T) {
			st := OpenStage(mode).(*stage)
			f := newBuilderFixture(st)
			other := st.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000075"))
			otherNode := other.CreateIRINode("x")
			otherNode.AddStatement(f.property, String("other"))
			otherNode.AddStatement(rdfType, f.class)
			graph := st.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000076"))
			old := graph.CreateIRINode("old")
			old.AddStatement(rdfType, f.class)
			old.AddStatement(f.property, otherNode)

			b := NewGraphBuilder(graph)
			s := graph.CreateIRINode("s")
			b.Keep(s)
			b.Add(s, rdfType, f.class)
			b.Add(s, f.property, otherNode)
			require.NoError(t, b.Build())

			require.Equal(t, []Term{String("other")}, otherNode.GetObjects(f.property))
			var referrers []IBNode
			require.NoError(t, otherNode.ForAll(func(_ int, subject, _ IBNode, object Term) error {
				if object == otherNode {
					referrers = append(referrers, subject)
				}
				return nil
			}))
			if mode != SubjectTriplexMode {
				require.Equal(t, []IBNode{s}, referrers, "the other graph indexes the new content only")
			}
			require.NoError(t, st.validateTriplexIndexes())
		})
	}
}
