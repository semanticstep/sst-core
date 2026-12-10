// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst_test

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/vocabularies/lci"
	"github.com/semanticstep/sst-core/vocabularies/rdfs"
	"github.com/stretchr/testify/require"
)

func checkBidirectionalBlankSemantics(
	t *testing.T, from, to []byte, returnDiffTriples bool, verify func(*testing.T, sst.NamedGraph, bool),
) {
	t.Helper()
	var diff bytes.Buffer
	writeRows, err := sst.SstDiffWrite(diffTestReader(from), diffTestReader(to), &diff, returnDiffTriples)
	require.NoError(t, err)
	if !returnDiffTriples {
		require.Nil(t, writeRows)
	}
	for _, forward := range []bool{true, false} {
		base := from
		if !forward {
			base = to
		}
		graph, rows, err := sst.SstDiffRead(
			sst.DefaultTriplexMode,
			diffTestReader(base),
			diffTestReader(diff.Bytes()),
			forward,
			returnDiffTriples,
		)
		require.NoError(t, err)
		if !returnDiffTriples {
			require.Nil(t, rows)
		}
		verify(t, graph, forward)
		graph.Stage().Close()
	}
}

// TestSstDiffOrdinaryBlankSharingTransition covers merging independent Blank Nodes and splitting them again.
func TestSstDiffOrdinaryBlankSharingTransition(t *testing.T) {
	makeFile := func(shared bool) []byte {
		return reversibleDiffFile(t, "urn:uuid:37633e22-c510-4824-b532-39b4803622a2", func(g sst.NamedGraph) {
			first := g.CreateBlankNode(lci.Person)
			first.AddStatement(rdfs.Label, sst.String("same"))
			second := first
			if !shared {
				second = g.CreateBlankNode(lci.Person)
				second.AddStatement(rdfs.Label, sst.String("same"))
			}
			g.CreateIRINode("Owner1", lci.Organization).AddStatement(lci.Contains, first)
			g.CreateIRINode("Owner2", lci.Organization).AddStatement(lci.Contains, second)
		})
	}
	checkReversibleDiff(t, makeFile(false), makeFile(true))
}

// TestSstDiffAmbiguousOrdinaryBlankSiblings checks conservative fallback for equal usage paths.
func TestSstDiffAmbiguousOrdinaryBlankSiblings(t *testing.T) {
	makeFile := func(labels ...string) []byte {
		return reversibleDiffFile(t, "urn:uuid:ae66e493-a22f-46fa-a515-fb9140d22cd4", func(g sst.NamedGraph) {
			owner := g.CreateIRINode("Owner", lci.Organization)
			for _, label := range labels {
				blank := g.CreateBlankNode(lci.Person)
				blank.AddStatement(rdfs.Label, sst.String(label))
				owner.AddStatement(lci.Contains, blank)
			}
		})
	}
	checkBidirectionalBlankSemantics(t, makeFile("A", "B"), makeFile("A", "C", "D"), true, func(t *testing.T, graph sst.NamedGraph, forward bool) {
		want := []string{"A", "C", "D"}
		if !forward {
			want = []string{"A", "B"}
		}
		var got []string
		for _, object := range graph.GetIRINodeByFragment("Owner").GetObjects(lci.Contains) {
			for _, label := range object.(sst.IBNode).GetObjects(rdfs.Label) {
				got = append(got, string(label.(sst.String)))
			}
		}
		require.ElementsMatch(t, want, got)
	})
}

// TestSstDiffCrossingBlankAnchors checks that crossing dictionary candidates use a safe partial alignment.
func TestSstDiffCrossingBlankAnchors(t *testing.T) {
	makeFile := func(reverseCreation bool, changed string) []byte {
		return reversibleDiffFile(t, "urn:uuid:57fd95df-8ab2-4822-91b6-6c75ee76e22f", func(g sst.NamedGraph) {
			labels := []string{"A", "B"}
			if reverseCreation {
				labels = []string{"B", "A"}
			}
			nodes := make(map[string]sst.IBNode)
			for _, label := range labels {
				nodes[label] = g.CreateBlankNode(lci.Person)
				nodes[label].AddStatement(rdfs.Label, sst.String(label+changed))
			}
			g.CreateIRINode("OwnerA", lci.Organization).AddStatement(lci.Contains, nodes["A"])
			g.CreateIRINode("OwnerB", lci.Organization).AddStatement(lci.Contains, nodes["B"])
		})
	}
	checkReversibleDiff(t, makeFile(false, ""), makeFile(true, "!"))
}

// TestSstDiffBlankPathDepthLimit checks fallback beyond the bounded recursive path depth.
func TestSstDiffBlankPathDepthLimit(t *testing.T) {
	makeFile := func(label string) []byte {
		return reversibleDiffFile(t, "urn:uuid:e390e2fb-1e5c-4b2e-a6e6-01b9a052ed36", func(g sst.NamedGraph) {
			root := g.CreateBlankNode(lci.Organization)
			current := root
			for range 70 {
				next := g.CreateBlankNode(lci.Organization)
				current.AddStatement(lci.Contains, next)
				current = next
			}
			current.AddStatement(rdfs.Label, sst.String(label))
			g.CreateIRINode("Owner", lci.Organization).AddStatement(lci.Contains, root)
		})
	}
	checkBidirectionalBlankSemantics(t, makeFile("before"), makeFile("after"), false, func(t *testing.T, graph sst.NamedGraph, forward bool) {
		want := "after"
		if !forward {
			want = "before"
		}
		blankCount := 0
		var labels []string
		require.NoError(t, graph.ForAllIBNodes(func(node sst.IBNode) error {
			if node.IsBlankNode() {
				blankCount++
				for _, label := range node.GetObjects(rdfs.Label) {
					labels = append(labels, string(label.(sst.String)))
				}
			}
			return nil
		}))
		require.Equal(t, 71, blankCount)
		require.Equal(t, []string{want}, labels)
	})
}

// TestSstDiffBlankPathCountLimit checks fallback for a Blank Node with more recorded roots than the path cap.
func TestSstDiffBlankPathCountLimit(t *testing.T) {
	makeFile := func(label string) []byte {
		return reversibleDiffFile(t, "urn:uuid:8807bfc0-ab88-4021-a0ea-a4e45d66af47", func(g sst.NamedGraph) {
			shared := g.CreateBlankNode(lci.Person)
			shared.AddStatement(rdfs.Label, sst.String(label))
			for i := range 270 {
				g.CreateIRINode(fmt.Sprintf("Owner%03d", i), lci.Organization).AddStatement(lci.Contains, shared)
			}
		})
	}
	checkBidirectionalBlankSemantics(t, makeFile("before"), makeFile("after"), false, func(t *testing.T, graph sst.NamedGraph, forward bool) {
		want := "after"
		if !forward {
			want = "before"
		}
		blankCount := 0
		var labels []string
		require.NoError(t, graph.ForAllIBNodes(func(node sst.IBNode) error {
			if node.IsBlankNode() {
				blankCount++
				for _, label := range node.GetObjects(rdfs.Label) {
					labels = append(labels, string(label.(sst.String)))
				}
			}
			return nil
		}))
		require.Equal(t, 1, blankCount)
		require.Equal(t, []string{want}, labels)
	})
}
