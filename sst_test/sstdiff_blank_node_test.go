// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst_test

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/vocabularies/lci"
	"github.com/semanticstep/sst-core/vocabularies/rdfs"
	"github.com/stretchr/testify/require"
)

// ordinaryBlankDiffFile creates independently allocated Blank Nodes with stable IRI-rooted usage paths.
func ordinaryBlankDiffFile(t *testing.T, ownerCount int, extra bool) []byte {
	t.Helper()
	return reversibleDiffFile(t, "urn:uuid:75d87e4c-5573-4f04-8955-d65f659e50b8", func(g sst.NamedGraph) {
		add := func(owner, label string) {
			blank := g.CreateBlankNode(lci.Person)
			blank.AddStatement(rdfs.Label, sst.String(label))
			g.CreateIRINode(owner, lci.Organization).AddStatement(lci.Contains, blank)
		}
		for i := range ownerCount {
			name := fmt.Sprintf("Owner%03d", i)
			add(name, name)
		}
		if extra {
			add("Before", "Before")
		}
	})
}

// TestDiffOrdinaryBlankInsertionDoesNotChangeExistingOwners checks display and bidirectional payload alignment.
func TestDiffOrdinaryBlankInsertionDoesNotChangeExistingOwners(t *testing.T) {
	from := ordinaryBlankDiffFile(t, 8, false)
	to := ordinaryBlankDiffFile(t, 8, true)
	var diff bytes.Buffer
	rows, err := sst.SstDiffWrite(diffTestReader(from), diffTestReader(to), &diff, true)
	require.NoError(t, err)
	rows = expandedDiffRows(rows)
	for _, row := range rows {
		require.Equal(t, sst.TripleAdded, row.Flag)
		require.False(t, strings.HasPrefix(row.Sub, ":Owner"), row)
	}
	checkReversibleDiff(t, from, to)
}

// TestDiffOrdinaryBlankMiddleInsertionPreservesNeighbors checks an insertion between two anchored Blank Nodes.
func TestDiffOrdinaryBlankMiddleInsertionPreservesNeighbors(t *testing.T) {
	makeFile := func(withMiddle bool) []byte {
		return reversibleDiffFile(t, "urn:uuid:ed3d0a3f-47e7-4fbd-9c65-588658cc85a4", func(g sst.NamedGraph) {
			add := func(owner, label string) {
				blank := g.CreateBlankNode(lci.Person)
				blank.AddStatement(rdfs.Label, sst.String(label))
				g.CreateIRINode(owner, lci.Organization).AddStatement(lci.Contains, blank)
			}
			add("OwnerA", "A")
			if withMiddle {
				add("OwnerB", "B")
			}
			add("OwnerC", "C")
		})
	}
	from, to := makeFile(false), makeFile(true)
	var diff bytes.Buffer
	rows, err := sst.SstDiffWrite(diffTestReader(from), diffTestReader(to), &diff, true)
	require.NoError(t, err)
	forwardRows := []sst.DiffTriple{
		{Flag: sst.TripleAdded, Sub: ":OwnerB", Pred: "lci:contains", Obj: "_:c1"},
		{Flag: sst.TripleAdded, Sub: ":OwnerB", Pred: "rdf:type", Obj: "lci:Organization"},
		{Flag: sst.TripleAdded, Sub: "_:c1", Pred: "rdf:type", Obj: "lci:Person"},
		{Flag: sst.TripleAdded, Sub: "_:c1", Pred: "rdfs:label", Obj: `"B"`},
	}
	require.Equal(t, forwardRows, expandedDiffRows(rows))
	reverse, rows, err := sst.SstDiffRead(
		sst.DefaultTriplexMode,
		diffTestReader(to),
		diffTestReader(diff.Bytes()),
		false,
		true,
	)
	require.NoError(t, err)
	reverse.Stage().Close()
	require.Equal(t, []sst.DiffTriple{
		{Flag: sst.TripleRemoved, Sub: ":OwnerB", Pred: "lci:contains", Obj: "_:c1"},
		{Flag: sst.TripleRemoved, Sub: ":OwnerB", Pred: "rdf:type", Obj: "lci:Organization"},
		{Flag: sst.TripleRemoved, Sub: "_:c1", Pred: "rdf:type", Obj: "lci:Person"},
		{Flag: sst.TripleRemoved, Sub: "_:c1", Pred: "rdfs:label", Obj: `"B"`},
	}, expandedDiffRows(rows))
	checkReversibleDiff(t, from, to)
}

// TestDiffOrdinaryBlankInsertionPayloadDoesNotScale checks bounded payload growth as unchanged owners increase.
func TestDiffOrdinaryBlankInsertionPayloadDoesNotScale(t *testing.T) {
	writeAndVerify := func(ownerCount int) int {
		from := ordinaryBlankDiffFile(t, ownerCount, false)
		to := ordinaryBlankDiffFile(t, ownerCount, true)
		var diff bytes.Buffer
		rows, err := sst.SstDiffWrite(diffTestReader(from), diffTestReader(to), &diff, false)
		require.NoError(t, err)
		require.Nil(t, rows)
		for _, forward := range []bool{true, false} {
			base, want := from, to
			if !forward {
				base, want = to, from
			}
			graph, readRows, err := sst.SstDiffRead(
				sst.DefaultTriplexMode,
				diffTestReader(base),
				diffTestReader(diff.Bytes()),
				forward,
				false,
			)
			require.NoError(t, err)
			require.Nil(t, readRows)
			var got bytes.Buffer
			require.NoError(t, graph.SstWrite(&got))
			graph.Stage().Close()
			require.Equal(t, want, got.Bytes())
		}
		return diff.Len()
	}
	smallSize, largeSize := writeAndVerify(2), writeAndVerify(40)
	sizeDelta := largeSize - smallSize
	absoluteDelta := sizeDelta
	if absoluteDelta < 0 {
		absoluteDelta = -absoluteDelta
	}
	t.Logf("reversible Diff size: 2 owners=%d bytes, 40 owners=%d bytes, delta=%d bytes", smallSize, largeSize, sizeDelta)
	require.LessOrEqual(t, absoluteDelta, 16)
}

// TestDiffSharedAndNestedOrdinaryBlankNodes checks multiple incoming paths and recursive predicate paths.
func TestDiffSharedAndNestedOrdinaryBlankNodes(t *testing.T) {
	makeFile := func(label string) []byte {
		return reversibleDiffFile(t, "urn:uuid:13cfc772-2566-45d5-ae3f-4a9b571c7d57", func(g sst.NamedGraph) {
			outer := g.CreateBlankNode(lci.Organization)
			inner := g.CreateBlankNode(lci.Person)
			inner.AddStatement(rdfs.Label, sst.String(label))
			outer.AddStatement(lci.Contains, inner)
			g.CreateIRINode("Owner1", lci.Organization).AddStatement(lci.Contains, outer)
			g.CreateIRINode("Owner2", lci.Organization).AddStatement(lci.Contains, outer)
		})
	}
	from, to := makeFile("before"), makeFile("after")
	var diff bytes.Buffer
	rows, err := sst.SstDiffWrite(diffTestReader(from), diffTestReader(to), &diff, true)
	require.NoError(t, err)
	require.Equal(t, []sst.DiffTriple{
		{Flag: sst.TripleEqual, Sub: "_:c0", Pred: "lci:contains", Obj: "_:c1"},
		{Flag: sst.TripleRemoved, Sub: "_:c1", Pred: "rdfs:label", Obj: `"before"`},
		{Flag: sst.TripleAdded, Sub: "_:c1", Pred: "rdfs:label", Obj: `"after"`},
	}, expandedDiffRows(rows))
	graph, reverseRows, err := sst.SstDiffRead(
		sst.DefaultTriplexMode,
		diffTestReader(to),
		diffTestReader(diff.Bytes()),
		false,
		true,
	)
	require.NoError(t, err)
	graph.Stage().Close()
	require.Equal(t, []sst.DiffTriple{
		{Flag: sst.TripleEqual, Sub: "_:c0", Pred: "lci:contains", Obj: "_:c1"},
		{Flag: sst.TripleRemoved, Sub: "_:c1", Pred: "rdfs:label", Obj: `"after"`},
		{Flag: sst.TripleAdded, Sub: "_:c1", Pred: "rdfs:label", Obj: `"before"`},
	}, expandedDiffRows(reverseRows))
	checkReversibleDiff(t, from, to)
}

// TestDiffOrdinaryBlankCyclesTerminate checks rooted and unrooted Blank Node cycles.
func TestDiffOrdinaryBlankCyclesTerminate(t *testing.T) {
	makeFile := func(rooted bool, label string) []byte {
		return reversibleDiffFile(t, "urn:uuid:0e28a05b-d1c4-4367-ae9f-4dcf7565ec76", func(g sst.NamedGraph) {
			a, b := g.CreateBlankNode(lci.Organization), g.CreateBlankNode(lci.Organization)
			a.AddStatement(lci.Contains, b)
			b.AddStatement(lci.Contains, a)
			b.AddStatement(rdfs.Label, sst.String(label))
			if rooted {
				g.CreateIRINode("Owner", lci.Organization).AddStatement(lci.Contains, a)
			}
		})
	}
	for _, rooted := range []bool{false, true} {
		t.Run(fmt.Sprintf("rooted=%t", rooted), func(t *testing.T) {
			from, to := makeFile(rooted, "before"), makeFile(rooted, "after")
			if rooted {
				checkReversibleDiff(t, from, to)
				return
			}
			var diff bytes.Buffer
			_, err := sst.SstDiffWrite(diffTestReader(from), diffTestReader(to), &diff, false)
			require.NoError(t, err)
			for _, direction := range []bool{true, false} {
				base, wantLabel := from, "after"
				if !direction {
					base, wantLabel = to, "before"
				}
				graph, _, err := sst.SstDiffRead(sst.DefaultTriplexMode, diffTestReader(base), diffTestReader(diff.Bytes()), direction, false)
				require.NoError(t, err)
				blankCount, containsCount := 0, 0
				var labels []string
				require.NoError(t, graph.ForAllIBNodes(func(node sst.IBNode) error {
					if !node.IsBlankNode() {
						return nil
					}
					blankCount++
					return node.ForAll(func(_ int, subject, predicate sst.IBNode, object sst.Term) error {
						if subject != node {
							return nil
						}
						if predicate.IRI() == lci.Contains.IRI() {
							containsCount++
						}
						if predicate.IRI() == rdfs.Label.IRI() {
							labels = append(labels, string(object.(sst.String)))
						}
						return nil
					})
				}))
				graph.Stage().Close()
				require.Equal(t, 2, blankCount)
				require.Equal(t, 2, containsCount)
				require.Equal(t, []string{wantLabel}, labels)
			}
		})
	}
}
