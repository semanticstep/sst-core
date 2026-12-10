// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"fmt"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
)

// statedFixture returns the fixture with its Triples added one by one, a replacement node r, and the nodes ReplaceObjects visits.
func statedFixture(t *testing.T, mode TriplexMode) (addTriplesFixture, IBNode, []IBNode) {
	f := newAddTriplesFixture(t, mode)
	subjects, predicates, objects := f.triples()
	for i := range subjects {
		subjects[i].AddStatement(predicates[i], objects[i])
	}
	r := f.local.CreateIRINode("r")
	f.nodes = append(f.nodes, r)
	nodes := []IBNode{f.node("s1"), f.node("s2"), f.node("s3")}
	for _, o := range f.node("s2").GetObjects(f.node("q")) {
		if o.TermKind() == TermKindTermCollection {
			nodes = append(nodes, o.(IBNode))
		}
	}
	return f, r, nodes
}

func TestReplaceObjectsMatchesDeleteAndAddInEveryTriplexMode(t *testing.T) {
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		t.Run(fmt.Sprint(mode), func(t *testing.T) {
			replaced := func(f addTriplesFixture, r IBNode) map[IBNode]IBNode {
				return map[IBNode]IBNode{f.node("a"): r, f.node("remoteO"): r, f.node("s1"): f.node("s3")}
			}

			want, r, nodes := statedFixture(t, mode)
			replacements := replaced(want, r)
			for _, n := range nodes {
				if collection, ok := n.(TermCollection); ok && n.IsTermCollection() {
					members := collection.Members()
					for i, m := range members {
						if node, ok := m.(IBNode); ok && replacements[node] != nil {
							members[i] = replacements[node]
						}
					}
					collection.SetMembers(members...)
					continue
				}
				var added []Term
				var predicates []IBNode
				n.ForDelete(func(_ int, _, p IBNode, o Term) bool {
					object, ok := o.(IBNode)
					if !ok || replacements[object] == nil {
						return false
					}
					predicates, added = append(predicates, p), append(added, replacements[object])
					return true
				})
				for i := range added {
					n.AddStatement(predicates[i], added[i])
				}
			}

			got, r, nodes := statedFixture(t, mode)
			replacements = replaced(got, r)
			ReplaceObjects(nodes, func(_, _, object IBNode) IBNode { return replacements[object] })

			wantLines, gotLines := want.dump(t), got.dump(t)
			slices.Sort(wantLines)
			slices.Sort(gotLines)
			require.Equal(t, wantLines, gotLines)
		})
	}
}

func TestReplaceObjectsKeepsPositions(t *testing.T) {
	f, r, _ := statedFixture(t, DefaultTriplexMode)
	s1, q := f.node("s1"), f.node("q")
	require.Equal(t, []Term{f.node("s2"), f.node("b")}, s1.GetObjects(q))
	ReplaceObjects([]IBNode{s1}, func(_, _, object IBNode) IBNode {
		if object == f.node("s2") {
			return r
		}
		return nil
	})
	require.Equal(t, []Term{r, f.node("b")}, s1.GetObjects(q))
}

func TestReplaceObjectsSwapsObjects(t *testing.T) {
	f, _, _ := statedFixture(t, DefaultTriplexMode)
	s1, q, s2, b := f.node("s1"), f.node("q"), f.node("s2"), f.node("b")
	ReplaceObjects([]IBNode{s1}, func(_, predicate, object IBNode) IBNode {
		switch {
		case predicate != q:
			return nil
		case object == s2:
			return b
		case object == b:
			return s2
		}
		return nil
	})
	require.Equal(t, []Term{b, s2}, s1.GetObjects(q))
	require.Equal(t, []IBNode{s1}, subjectsOf(t, s2, q))
	require.Equal(t, []IBNode{s1}, subjectsOf(t, b, q))
}

func TestReplaceObjectsPanicsBeforeReplacingAny(t *testing.T) {
	f, r, nodes := statedFixture(t, DefaultTriplexMode)
	before := f.dump(t)

	require.PanicsWithValue(t, ErrDuplicateTriplex, func() {
		// s2's p s1 is replaced first; s1 then states q b twice.
		ReplaceObjects([]IBNode{f.node("s2"), f.node("s1")}, func(subject, _, object IBNode) IBNode {
			switch {
			case object == f.node("s1"):
				return r
			case subject == f.node("s1") && object == f.node("s2"):
				return f.node("b")
			}
			return nil
		})
	}, "a later node would state a Triple twice")
	require.Equal(t, before, f.dump(t))

	other := OpenStage(DefaultTriplexMode)
	t.Cleanup(other.Close)
	foreign := other.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000072")).CreateIRINode("foreign")
	require.PanicsWithValue(t, ErrStagesAreNotTheSame, func() {
		ReplaceObjects(nodes, func(_, _, object IBNode) IBNode {
			switch object {
			case f.node("a"):
				return r
			case f.node("b"):
				return foreign
			}
			return nil
		})
	})
	require.Equal(t, before, f.dump(t))
}

func TestMoveIBNodesMovesAsMoveIBNodeDoes(t *testing.T) {
	type state struct {
		graph    IRI
		fragment string
		blank    bool
		triples  int
	}
	snapshot := func(nodes []IBNode) []state {
		var states []state
		for _, n := range nodes {
			s := state{graph: n.OwningGraph().IRI(), blank: n.IsBlankNode()}
			if !s.blank {
				s.fragment = n.Fragment()
			}
			require.NoError(t, n.ForAll(func(int, IBNode, IBNode, Term) error { s.triples++; return nil }))
			states = append(states, s)
		}
		return states
	}
	moved := func(t *testing.T, bulk bool) []state {
		f := newAddTriplesFixture(t, DefaultTriplexMode)
		subjects, predicates, objects := f.triples()
		for i := range subjects {
			subjects[i].AddStatement(predicates[i], objects[i])
		}
		blank := f.local.CreateBlankNode()
		blank.AddStatement(f.node("p"), f.node("s1"))
		uuidNode := f.local.CreateIRINode("15550000-0000-0000-0000-0000000000ff")
		uuidNode.AddStatement(f.node("q"), blank)
		target := f.stage.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000073"))
		already := target.CreateIRINode("already")
		already.AddStatement(f.node("p"), f.node("s2"))

		nodes := []IBNode{f.node("s1"), f.node("s2"), blank, uuidNode, already}
		if bulk {
			target.MoveIBNodes(nodes)
		} else {
			for _, n := range nodes {
				fragment := ""
				if !n.IsBlankNode() {
					fragment = n.Fragment()
				}
				target.MoveIBNode(n, fragment)
			}
		}
		require.Equal(t, f.node("s1"), target.GetIRINodeByFragment("s1"))
		require.Nil(t, f.local.GetIRINodeByFragment("s1"))
		require.Equal(t, uuidNode, target.GetIRINodeByFragment("15550000-0000-0000-0000-0000000000ff"))
		return snapshot(append(nodes, f.node("p"), f.node("q")))
	}
	require.Equal(t, moved(t, false), moved(t, true))
}
