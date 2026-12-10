// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst_test

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/vocabularies/lci"
	"github.com/semanticstep/sst-core/vocabularies/rdfs"
	"github.com/stretchr/testify/require"
)

// collectionDiffFile makes independent snapshots, so tests do not rely on runtime UUIDs.
func collectionDiffFile(t *testing.T, members []string, shared bool) []byte {
	t.Helper()
	stage := sst.OpenStage(sst.DefaultTriplexMode)
	defer stage.Close()
	g := stage.CreateNamedGraph(sst.IRI("urn:uuid:c1efcf54-3e8e-4cc7-a7d1-82a9f613a361"))
	owner := g.CreateIRINode("Owner", lci.Organization)
	terms := make([]sst.Term, len(members))
	nodes := make(map[string]sst.IBNode)
	for i, name := range members {
		if nodes[name] == nil {
			nodes[name] = g.CreateIRINode(name, lci.Person)
		}
		terms[i] = nodes[name]
	}
	collection := g.CreateCollection(terms...)
	owner.AddStatement(lci.Contains, collection)
	if shared {
		g.CreateIRINode("Other", lci.Organization).AddStatement(lci.Contains, collection)
	}
	var file bytes.Buffer
	require.NoError(t, g.SstWrite(&file))
	return file.Bytes()
}

// expandedDiffRows restores omitted subjects and predicates for row comparisons.
func expandedDiffRows(rows []sst.DiffTriple) []sst.DiffTriple {
	result := append([]sst.DiffTriple(nil), rows...)
	var sub, pred string
	for i := range result {
		if result[i].Sub == "" {
			result[i].Sub = sub
		}
		if result[i].Pred == "" {
			result[i].Pred = pred
		}
		sub, pred = result[i].Sub, result[i].Pred
	}
	return result
}

// TestDiffCollectionDisplayPreservesSequence checks that display rows preserve member order and repetitions.
func TestDiffCollectionDisplayPreservesSequence(t *testing.T) {
	for _, tc := range []struct {
		name     string
		from, to []string
		old, new string
	}{
		{"reorder", []string{"A", "B"}, []string{"B", "A"}, "( :A :B )", "( :B :A )"},
		{"duplicates", []string{"A", "A", "B"}, []string{"A", "B", "B"}, "( :A :A :B )", "( :A :B :B )"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			from := collectionDiffFile(t, tc.from, false)
			to := collectionDiffFile(t, tc.to, false)
			rows, err := sst.SstDiffWrite(bufio.NewReader(bytes.NewReader(from)), bufio.NewReader(bytes.NewReader(to)), io.Discard, true)
			require.NoError(t, err)
			require.Equal(t, []sst.DiffTriple{
				{Flag: sst.TripleRemoved, Sub: ":Owner", Pred: "lci:contains", Obj: tc.old},
				{Flag: sst.TripleAdded, Sub: ":Owner", Pred: "lci:contains", Obj: tc.new},
			}, expandedDiffRows(rows))
		})
	}
}

// TestDiffCollectionBinaryRoundTrip checks that applying a Collection delta reconstructs the target snapshot.
func TestDiffCollectionBinaryRoundTrip(t *testing.T) {
	from := collectionDiffFile(t, []string{"A", "A", "B"}, false)
	to := collectionDiffFile(t, []string{"B", "A", "B"}, false)
	var patch bytes.Buffer
	rows, err := sst.SstDiffWrite(bufio.NewReader(bytes.NewReader(from)), bufio.NewReader(bytes.NewReader(to)), &patch, true)
	require.NoError(t, err)
	forwardRows := []sst.DiffTriple{
		{Flag: sst.TripleRemoved, Sub: ":Owner", Pred: "lci:contains", Obj: "( :A :A :B )"},
		{Flag: sst.TripleAdded, Sub: ":Owner", Pred: "lci:contains", Obj: "( :B :A :B )"},
	}
	reverseRows := []sst.DiffTriple{
		{Flag: sst.TripleRemoved, Sub: ":Owner", Pred: "lci:contains", Obj: "( :B :A :B )"},
		{Flag: sst.TripleAdded, Sub: ":Owner", Pred: "lci:contains", Obj: "( :A :A :B )"},
	}
	require.Equal(t, forwardRows, expandedDiffRows(rows))

	g, rows, err := sst.SstDiffRead(
		sst.DefaultTriplexMode,
		bufio.NewReader(bytes.NewReader(from)),
		bufio.NewReader(bytes.NewReader(patch.Bytes())),
		true,
		true,
	)
	require.NoError(t, err)
	require.Equal(t, forwardRows, expandedDiffRows(rows))
	defer g.Stage().Close()
	objects := g.GetIRINodeByFragment("Owner").GetObjects(lci.Contains)
	require.Len(t, objects, 1)
	collection, ok := objects[0].(sst.TermCollection)
	require.True(t, ok)
	var names []string
	collection.ForMembers(func(_ int, term sst.Term) { names = append(names, term.(sst.IBNode).Fragment()) })
	require.Equal(t, []string{"B", "A", "B"}, names)
	var output bytes.Buffer
	require.NoError(t, g.SstWrite(&output))
	require.Equal(t, to, output.Bytes())

	reverse, rows, err := sst.SstDiffRead(
		sst.DefaultTriplexMode,
		bufio.NewReader(bytes.NewReader(to)),
		bufio.NewReader(bytes.NewReader(patch.Bytes())),
		false,
		true,
	)
	require.NoError(t, err)
	require.Equal(t, reverseRows, expandedDiffRows(rows))
	defer reverse.Stage().Close()
	output.Reset()
	require.NoError(t, reverse.SstWrite(&output))
	require.Equal(t, from, output.Bytes())
}

// TestDiffSharedCollectionRemainsExplicit checks that shared Collections retain explicit references.
func TestDiffSharedCollectionRemainsExplicit(t *testing.T) {
	from := collectionDiffFile(t, []string{"A", "B"}, true)
	to := collectionDiffFile(t, []string{"B", "A"}, true)
	rows, err := sst.SstDiffWrite(bufio.NewReader(bytes.NewReader(from)), bufio.NewReader(bytes.NewReader(to)), io.Discard, true)
	require.NoError(t, err)
	rows = expandedDiffRows(rows)
	require.Equal(t, []sst.DiffTriple{
		{Flag: sst.TripleEqual, Sub: ":Other", Pred: "lci:contains", Obj: "_:c0"},
		{Flag: sst.TripleRemoved, Sub: "_:c0", Pred: "<TermCollection>", Obj: "( :A :B )"},
		{Flag: sst.TripleAdded, Sub: "_:c0", Pred: "<TermCollection>", Obj: "( :B :A )"},
		{Flag: sst.TripleEqual, Sub: ":Owner", Pred: "lci:contains", Obj: "_:c0"},
	}, rows)
}

// TestDiffCollectionInsertionDoesNotChangeExistingOwners checks that inserting a Collection does not create unrelated display changes.
func TestDiffCollectionInsertionDoesNotChangeExistingOwners(t *testing.T) {
	makeFile := func(extra bool) []byte {
		stage := sst.OpenStage(sst.DefaultTriplexMode)
		defer stage.Close()
		g := stage.CreateNamedGraph(sst.IRI("urn:uuid:c1efcf54-3e8e-4cc7-a7d1-82a9f613a361"))
		a, b := g.CreateIRINode("A", lci.Person), g.CreateIRINode("B", lci.Person)
		for _, name := range []string{"Owner1", "Owner2", "Owner3"} {
			g.CreateIRINode(name, lci.Organization).AddStatement(lci.Contains, g.CreateCollection(a, b))
		}
		if extra {
			g.CreateIRINode("Before", lci.Organization).AddStatement(lci.Contains, g.CreateCollection(b, a))
		}
		var file bytes.Buffer
		require.NoError(t, g.SstWrite(&file))
		return file.Bytes()
	}
	rows, err := sst.SstDiffWrite(bufio.NewReader(bytes.NewReader(makeFile(false))), bufio.NewReader(bytes.NewReader(makeFile(true))), io.Discard, true)
	require.NoError(t, err)
	rows = expandedDiffRows(rows)
	require.Equal(t, []sst.DiffTriple{
		{Flag: sst.TripleAdded, Sub: ":Before", Pred: "lci:contains", Obj: "( :B :A )"},
		{Flag: sst.TripleAdded, Sub: ":Before", Pred: "rdf:type", Obj: "lci:Organization"},
	}, rows)
}

// TestDiffIdenticalUnsharedCollectionsRetainOccurrenceCount checks that identical independent Collections remain distinguishable by occurrence count.
func TestDiffIdenticalUnsharedCollectionsRetainOccurrenceCount(t *testing.T) {
	makeFile := func(count int) []byte {
		return reversibleDiffFile(t, "urn:uuid:c1efcf54-3e8e-4cc7-a7d1-82a9f613a361", func(g sst.NamedGraph) {
			a := g.CreateIRINode("A", lci.Person)
			owner := g.CreateIRINode("Owner", lci.Organization)
			for range count {
				owner.AddStatement(lci.Contains, g.CreateCollection(a))
			}
		})
	}
	rows, err := sst.SstDiffWrite(diffTestReader(makeFile(2)), diffTestReader(makeFile(1)), io.Discard, true)
	require.NoError(t, err)
	require.Equal(t, []sst.DiffTriple{{Flag: sst.TripleRemoved, Sub: ":Owner", Pred: "lci:contains", Obj: "( :A )"}}, expandedDiffRows(rows))
}

// TestDiffLiteralOnlyTermCollectionDisplay checks Collection detection when every member is a Literal.
func TestDiffLiteralOnlyTermCollectionDisplay(t *testing.T) {
	makeFile := func(values ...string) []byte {
		return reversibleDiffFile(t, "urn:uuid:ed46aa17-11fa-49e7-aac7-cf1c21c89d42", func(g sst.NamedGraph) {
			members := make([]sst.Term, len(values))
			for i, value := range values {
				members[i] = sst.String(value)
			}
			g.CreateIRINode("owner", lci.Organization).AddStatement(lci.Contains, g.CreateCollection(members...))
		})
	}
	rows, err := sst.SstDiffWrite(diffTestReader(makeFile("A", "B")), diffTestReader(makeFile("B", "A")), io.Discard, true)
	require.NoError(t, err)
	require.Equal(t, []sst.DiffTriple{
		{Flag: sst.TripleRemoved, Sub: ":owner", Pred: "lci:contains", Obj: `( "A" "B" )`},
		{Flag: sst.TripleAdded, Sub: ":owner", Pred: "lci:contains", Obj: `( "B" "A" )`},
	}, expandedDiffRows(rows))
	checkReversibleDiff(t, makeFile("A", "B"), makeFile("B", "A"))
}

// TestDiffMixedLiteralMemberOrder checks that Literal occurrences retain their
// positions relative to IRI members during structured replay.
func TestDiffMixedLiteralMemberOrder(t *testing.T) {
	makeFile := func(reverse bool) []byte {
		return reversibleDiffFile(t, "urn:uuid:be3670b8-aa6d-4b99-b1a1-cfef4c503bcb", func(g sst.NamedGraph) {
			member := g.CreateIRINode("Member", lci.Person)
			first, last := sst.String("first"), sst.String("last")
			if reverse {
				first, last = last, first
			}
			g.CreateIRINode("Owner", lci.Organization).AddStatement(lci.Contains, g.CreateCollection(first, member, last))
		})
	}
	from, to := makeFile(false), makeFile(true)
	rows, err := sst.SstDiffWrite(diffTestReader(from), diffTestReader(to), io.Discard, true)
	require.NoError(t, err)
	require.Equal(t, []sst.DiffTriple{
		{Flag: sst.TripleRemoved, Sub: ":Owner", Pred: "lci:contains", Obj: `( "first" :Member "last" )`},
		{Flag: sst.TripleAdded, Sub: ":Owner", Pred: "lci:contains", Obj: `( "last" :Member "first" )`},
	}, expandedDiffRows(rows))
	checkReversibleDiff(t, from, to)
}

// TestDiffUnanchoredBlankOwnerInlinesCollection checks the non-shared rule without an IRI-rooted path.
func TestDiffUnanchoredBlankOwnerInlinesCollection(t *testing.T) {
	makeFile := func(reverse bool) []byte {
		return reversibleDiffFile(t, "urn:uuid:a5014202-17c4-4b55-bf83-4eb0e9f4d15e", func(g sst.NamedGraph) {
			a, b := g.CreateIRINode("A", lci.Person), g.CreateIRINode("B", lci.Person)
			owner := g.CreateBlankNode(lci.Organization)
			members := []sst.Term{a, b}
			if reverse {
				members = []sst.Term{b, a}
			}
			owner.AddStatement(lci.Contains, g.CreateCollection(members...))
		})
	}
	rows, err := sst.SstDiffWrite(diffTestReader(makeFile(false)), diffTestReader(makeFile(true)), io.Discard, true)
	require.NoError(t, err)
	rows = expandedDiffRows(rows)
	require.Len(t, rows, 4)
	oldLabel, newLabel := rows[0].Sub, rows[2].Sub
	require.Regexp(t, `^_:c\d+$`, oldLabel)
	require.Regexp(t, `^_:c\d+$`, newLabel)
	require.NotEqual(t, oldLabel, newLabel)
	require.Equal(t, []sst.DiffTriple{
		{Flag: sst.TripleRemoved, Sub: oldLabel, Pred: "lci:contains", Obj: "( :A :B )"},
		{Flag: sst.TripleRemoved, Sub: oldLabel, Pred: "rdf:type", Obj: "lci:Organization"},
		{Flag: sst.TripleAdded, Sub: newLabel, Pred: "lci:contains", Obj: "( :B :A )"},
		{Flag: sst.TripleAdded, Sub: newLabel, Pred: "rdf:type", Obj: "lci:Organization"},
	}, rows)
}

// TestDiffSharedOuterCollectionInlinesNestedCollection checks that nested content is rendered once.
func TestDiffSharedOuterCollectionInlinesNestedCollection(t *testing.T) {
	makeFile := func(reverse bool) []byte {
		return reversibleDiffFile(t, "urn:uuid:909b8b25-12bd-42c0-898b-f9c70362ae98", func(g sst.NamedGraph) {
			a, b := g.CreateIRINode("A", lci.Person), g.CreateIRINode("B", lci.Person)
			members := []sst.Term{a, b}
			if reverse {
				members = []sst.Term{b, a}
			}
			outer := g.CreateCollection(g.CreateCollection(members...))
			g.CreateIRINode("Owner", lci.Organization).AddStatement(lci.Contains, outer)
			g.CreateIRINode("Other", lci.Organization).AddStatement(lci.Contains, outer)
		})
	}
	rows, err := sst.SstDiffWrite(diffTestReader(makeFile(false)), diffTestReader(makeFile(true)), io.Discard, true)
	require.NoError(t, err)
	require.Equal(t, []sst.DiffTriple{
		{Flag: sst.TripleEqual, Sub: ":Other", Pred: "lci:contains", Obj: "_:c0"},
		{Flag: sst.TripleRemoved, Sub: "_:c0", Pred: "<TermCollection>", Obj: "( ( :A :B ) )"},
		{Flag: sst.TripleAdded, Sub: "_:c0", Pred: "<TermCollection>", Obj: "( ( :B :A ) )"},
		{Flag: sst.TripleEqual, Sub: ":Owner", Pred: "lci:contains", Obj: "_:c0"},
	}, expandedDiffRows(rows))
}

// TestDiffCollectionInsertionPayloadDoesNotScaleWithUnchangedOwners checks semantic Collection alignment in the payload.
func TestDiffCollectionInsertionPayloadDoesNotScaleWithUnchangedOwners(t *testing.T) {
	makeFile := func(ownerCount int, extra bool) []byte {
		return reversibleDiffFile(t, "urn:uuid:50d87527-e0df-48e8-bd39-83f5d1973781", func(g sst.NamedGraph) {
			a, b := g.CreateIRINode("A", lci.Person), g.CreateIRINode("B", lci.Person)
			for i := range ownerCount {
				g.CreateIRINode(fmt.Sprintf("Owner%03d", i), lci.Organization).AddStatement(lci.Contains, g.CreateCollection(a, b))
			}
			if extra {
				g.CreateIRINode("Before", lci.Organization).AddStatement(lci.Contains, g.CreateCollection(b, a))
			}
		})
	}
	diffSizes := func(ownerCount int, writer func(*bufio.Reader, *bufio.Reader, io.Writer) error) int {
		var diff bytes.Buffer
		require.NoError(t, writer(diffTestReader(makeFile(ownerCount, false)), diffTestReader(makeFile(ownerCount, true)), &diff))
		return diff.Len()
	}
	newWriter := func(from, to *bufio.Reader, output io.Writer) error {
		_, err := sst.SstDiffWrite(from, to, output, false)
		return err
	}
	from, to := makeFile(8, false), makeFile(8, true)
	var patch bytes.Buffer
	rows, err := sst.SstDiffWrite(diffTestReader(from), diffTestReader(to), &patch, true)
	require.NoError(t, err)
	forwardRows := []sst.DiffTriple{
		{Flag: sst.TripleAdded, Sub: ":Before", Pred: "lci:contains", Obj: "( :B :A )"},
		{Flag: sst.TripleAdded, Sub: ":Before", Pred: "rdf:type", Obj: "lci:Organization"},
	}
	reverseRows := []sst.DiffTriple{
		{Flag: sst.TripleRemoved, Sub: ":Before", Pred: "lci:contains", Obj: "( :B :A )"},
		{Flag: sst.TripleRemoved, Sub: ":Before", Pred: "rdf:type", Obj: "lci:Organization"},
	}
	require.Equal(t, forwardRows, expandedDiffRows(rows))
	for _, forward := range []bool{true, false} {
		base, want, wantRows := from, to, forwardRows
		if !forward {
			base, want, wantRows = to, from, reverseRows
		}
		graph, readRows, readErr := sst.SstDiffRead(
			sst.DefaultTriplexMode,
			diffTestReader(base),
			diffTestReader(patch.Bytes()),
			forward,
			true,
		)
		require.NoError(t, readErr)
		require.Equal(t, wantRows, expandedDiffRows(readRows))
		var output bytes.Buffer
		require.NoError(t, graph.SstWrite(&output))
		graph.Stage().Close()
		require.Equal(t, want, output.Bytes())
	}
	newGrowth := diffSizes(40, newWriter) - diffSizes(2, newWriter)
	require.LessOrEqual(t, newGrowth, 16)
}

// TestReversibleDiffCollections checks reversible changes to Collection members and sharing.
func TestReversibleDiffCollections(t *testing.T) {
	for _, shared := range []bool{false, true} {
		from := collectionDiffFile(t, []string{"A", "A", "B"}, shared)
		to := collectionDiffFile(t, []string{"B", "A", "B"}, shared)
		checkReversibleDiff(t, from, to)
		checkReversibleDiff(t, from, from)
	}
	checkReversibleDiff(t, collectionDiffFile(t, []string{"A", "B"}, false), collectionDiffFile(t, []string{"A", "B"}, true))
}

// TestReversibleDiffNestedAndLiteralCollections checks reversible changes to nested Collections and LiteralCollections.
func TestReversibleDiffNestedAndLiteralCollections(t *testing.T) {
	makeFile := func(changed bool) []byte {
		return reversibleDiffFile(t, "urn:uuid:c1efcf54-3e8e-4cc7-a7d1-82a9f613a361", func(g sst.NamedGraph) {
			owner := g.CreateIRINode("Owner", lci.Organization)
			a := g.CreateIRINode("A", lci.Person)
			value := sst.IntegerOf(1)
			if changed {
				value = sst.IntegerOf(2)
			}
			inner := g.CreateCollection(a, sst.String("repeated"), sst.String("repeated"), value)
			owner.AddStatement(lci.Contains, g.CreateCollection(a, inner, a))
			owner.AddStatement(rdfs.Comment, sst.NewLiteralCollection(sst.IntegerOf(1), value, sst.IntegerOf(1)))
		})
	}
	checkReversibleDiff(t, makeFile(false), makeFile(true))
}

// TestReversibleDiffMultipleCollectionsAtSameProperty checks distinct Collections attached to the same predicate.
func TestReversibleDiffMultipleCollectionsAtSameProperty(t *testing.T) {
	makeFile := func(changed bool) []byte {
		return reversibleDiffFile(t, "urn:uuid:c1efcf54-3e8e-4cc7-a7d1-82a9f613a361", func(g sst.NamedGraph) {
			a, b := g.CreateIRINode("A", lci.Person), g.CreateIRINode("B", lci.Person)
			owner := g.CreateIRINode("Owner", lci.Organization)
			owner.AddStatement(lci.Contains, g.CreateCollection(a, b))
			if changed {
				owner.AddStatement(lci.Contains, g.CreateCollection(b, b))
			} else {
				owner.AddStatement(lci.Contains, g.CreateCollection(b, a))
			}
		})
	}
	from, to := makeFile(false), makeFile(true)
	var file bytes.Buffer
	writerRows, err := sst.SstDiffWrite(diffTestReader(from), diffTestReader(to), &file, true)
	require.NoError(t, err)
	forwardRows := []sst.DiffTriple{
		{Flag: sst.TripleRemoved, Sub: ":Owner", Pred: "lci:contains", Obj: "( :B :A )"},
		{Flag: sst.TripleAdded, Sub: ":Owner", Pred: "lci:contains", Obj: "( :B :B )"},
	}
	reverseRows := []sst.DiffTriple{
		{Flag: sst.TripleRemoved, Sub: ":Owner", Pred: "lci:contains", Obj: "( :B :B )"},
		{Flag: sst.TripleAdded, Sub: ":Owner", Pred: "lci:contains", Obj: "( :B :A )"},
	}
	require.Equal(t, forwardRows, expandedDiffRows(writerRows))
	for _, forward := range []bool{true, false} {
		base := from
		want := []string{"AB", "BB"}
		if !forward {
			base = to
			want = []string{"AB", "BA"}
		}
		g, rows, err := sst.SstDiffRead(sst.DefaultTriplexMode, diffTestReader(base), diffTestReader(file.Bytes()), forward, true)
		require.NoError(t, err)
		wantRows := forwardRows
		if !forward {
			wantRows = reverseRows
		}
		require.Equal(t, wantRows, expandedDiffRows(rows))
		var lists []string
		for _, term := range g.GetIRINodeByFragment("Owner").GetObjects(lci.Contains) {
			var list string
			term.(sst.TermCollection).ForMembers(func(_ int, member sst.Term) { list += member.(sst.IBNode).Fragment() })
			lists = append(lists, list)
		}
		g.Stage().Close()
		require.ElementsMatch(t, want, lists)
	}
}
