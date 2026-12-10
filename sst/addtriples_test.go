// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

type addTriplesFixture struct {
	stage       Stage
	local, peer NamedGraph
	nodes       []IBNode
}

func newAddTriplesFixture(t *testing.T, mode TriplexMode) addTriplesFixture {
	st := OpenStage(mode)
	t.Cleanup(st.Close)
	f := addTriplesFixture{
		stage: st,
		local: st.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000070")),
		peer:  st.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000071")),
	}
	for _, name := range []string{"s1", "s2", "s3", "p", "q", "a", "b"} {
		f.nodes = append(f.nodes, f.local.CreateIRINode(name))
	}
	for _, name := range []string{"remoteP", "remoteO"} {
		f.nodes = append(f.nodes, f.peer.CreateIRINode(name))
	}
	return f
}

func (f addTriplesFixture) node(name string) IBNode {
	for _, n := range f.nodes {
		if n.Fragment() == name {
			return n
		}
	}
	panic(name)
}

// triples interleaves subjects and mixes local, cross-graph, predefined, vocabulary Element, IRI, literal and
// collection objects.
func (f addTriplesFixture) triples() (subjects, predicates []IBNode, objects []Term) {
	rdfTypeNode := f.local.(*namedGraph).stage.vocabularyElementToIBNode(rdfType)
	n := f.node
	add := func(s, p IBNode, o Term) {
		subjects, predicates, objects = append(subjects, s), append(predicates, p), append(objects, o)
	}
	add(n("s1"), rdfTypeNode, n("a"))
	add(n("s2"), n("p"), n("s1"))
	add(n("s1"), n("p"), String("one"))
	add(n("s1"), n("remoteP"), n("remoteO"))
	add(n("s3"), n("q"), NewLiteralCollection(IntegerOf(1), IntegerOf(2)))
	add(n("s2"), n("q"), f.local.CreateCollection(n("a"), n("b"), String("member")))
	add(n("s1"), n("q"), n("s2"))
	add(n("s3"), n("p"), rdfTypeNode)
	add(n("s2"), n("remoteP"), n("s3"))
	add(n("s1"), n("q"), n("b"))
	add(n("s3"), n("q"), rdfsLabel)
	add(n("s1"), n("p"), rdfsComment.IRI())
	return
}

func renderTerm(term Term) string {
	switch term.TermKind() {
	case TermKindTermCollection:
		var members []string
		for _, m := range term.(TermCollection).Members() {
			members = append(members, renderTerm(m))
		}
		return "(" + strings.Join(members, " ") + ")"
	case TermKindIBNode:
		return string(term.(IBNode).IRI())
	default:
		return fmt.Sprint(term)
	}
}

// dump renders every Triple each fixture node takes part in, in the order ForAll visits them.
func (f addTriplesFixture) dump(t *testing.T) []string {
	var lines []string
	for _, n := range f.nodes {
		require.NoError(t, n.ForAll(func(_ int, s, p IBNode, o Term) error {
			lines = append(lines, fmt.Sprintf("%s: %s %s %s", n.Fragment(), renderTerm(s), renderTerm(p), renderTerm(o)))
			return nil
		}))
	}
	return lines
}

func subjectsOf(t *testing.T, object, predicate IBNode) []IBNode {
	var subjects []IBNode
	require.NoError(t, object.ForAll(func(_ int, s, p IBNode, o Term) error {
		if o == Term(object) && p == predicate {
			subjects = append(subjects, s)
		}
		return nil
	}))
	return subjects
}

func TestAddTriplesMatchesAddStatementInEveryTriplexMode(t *testing.T) {
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		t.Run(fmt.Sprint(mode), func(t *testing.T) {
			one := newAddTriplesFixture(t, mode)
			subjects, predicates, objects := one.triples()
			for i := range subjects {
				subjects[i].AddStatement(predicates[i], objects[i])
			}
			bulk := newAddTriplesFixture(t, mode)
			AddTriples(bulk.triples())
			require.Equal(t, one.dump(t), bulk.dump(t))
		})
	}
}

func TestAddTriplesAppendsToNodesWithTriples(t *testing.T) {
	f := newAddTriplesFixture(t, DefaultTriplexMode)
	s1, p, q := f.node("s1"), f.node("p"), f.node("q")
	var want []Term
	for i := range 4 {
		object := f.local.CreateIRINode(fmt.Sprint("existing", i))
		s1.AddStatement(p, object)
		want = append(want, object)
	}
	for round := range 3 {
		var subjects, predicates []IBNode
		var objects []Term
		for i := range 5 {
			object := f.local.CreateIRINode(fmt.Sprint("added", round, i))
			subjects, predicates, objects = append(subjects, s1), append(predicates, p), append(objects, object)
			want = append(want, object)
		}
		AddTriples(subjects, predicates, objects)
	}
	require.Equal(t, want, s1.GetObjects(p))
	AddTriples([]IBNode{s1}, []IBNode{q}, []Term{want[0]})
	require.Equal(t, []IBNode{s1}, subjectsOf(t, want[0].(IBNode), q))
}

func TestAddTriplesFillsWindowsWithHoles(t *testing.T) {
	f := newAddTriplesFixture(t, DefaultTriplexMode)
	s1, p, q := f.node("s1"), f.node("p"), f.node("q")
	for _, name := range []string{"a", "b", "s2"} {
		s1.AddStatement(p, f.node(name))
	}
	s1.ForDelete(func(_ int, s, _ IBNode, o Term) bool { return s == s1 && o == Term(f.node("b")) })
	for _, count := range []int{1, 12} {
		var subjects, predicates []IBNode
		var objects []Term
		for i := range count {
			subjects = append(subjects, s1)
			predicates = append(predicates, q)
			objects = append(objects, f.local.CreateIRINode(fmt.Sprint("filler", count, i)))
		}
		AddTriples(subjects, predicates, objects)
		require.Equal(t, []Term{f.node("a"), f.node("s2")}, s1.GetObjects(p))
		require.Len(t, s1.GetObjects(q), map[int]int{1: 1, 12: 13}[count])
	}
	require.Equal(t, []IBNode{s1}, subjectsOf(t, f.node("s2"), p))
}

func TestAddTriplesPanicsOnDuplicatesBeforeAddingAny(t *testing.T) {
	f := newAddTriplesFixture(t, DefaultTriplexMode)
	s1, s2, p, a := f.node("s1"), f.node("s2"), f.node("p"), f.node("a")
	s1.AddStatement(p, a)
	before := f.dump(t)

	require.PanicsWithValue(t, ErrDuplicateTriplex, func() {
		AddTriples([]IBNode{s2, s1}, []IBNode{p, p}, []Term{a, a})
	}, "a Triple the subject states already")
	require.PanicsWithValue(t, ErrDuplicateTriplex, func() {
		AddTriples([]IBNode{s2, s2}, []IBNode{p, p}, []Term{String("x"), String("x")})
	}, "a Triple stated twice in the batch")

	var subjects, predicates []IBNode
	var objects []Term
	for i := range 20 {
		subjects, predicates, objects = append(subjects, s2), append(predicates, p), append(objects, IntegerOf(int64(i%19)))
	}
	require.PanicsWithValue(t, ErrDuplicateTriplex, func() { AddTriples(subjects, predicates, objects) },
		"a duplicate among more Triples than are compared pairwise")
	require.Equal(t, before, f.dump(t))
}
