// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst_test

import (
	"bufio"
	"bytes"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/vocabularies/lci"
	"github.com/semanticstep/sst-core/vocabularies/rdfs"
	"github.com/stretchr/testify/require"
)

// diffTestReader wraps snapshot bytes in a buffered reader.
func diffTestReader(data []byte) *bufio.Reader { return bufio.NewReader(bytes.NewReader(data)) }

// reversibleDiffFile creates an independent NamedGraph snapshot for a test.
func reversibleDiffFile(t *testing.T, iri string, setup func(sst.NamedGraph)) []byte {
	t.Helper()
	stage := sst.OpenStage(sst.DefaultTriplexMode)
	defer stage.Close()
	g := stage.CreateNamedGraph(sst.IRI(iri))
	setup(g)
	var file bytes.Buffer
	require.NoError(t, g.SstWrite(&file))
	return file.Bytes()
}

// checkReversibleDiff verifies snapshot reconstruction and display Triples in both directions.
func checkReversibleDiff(t *testing.T, from, to []byte) {
	t.Helper()
	var file bytes.Buffer
	_, err := sst.SstDiffWrite(diffTestReader(from), diffTestReader(to), &file, true)
	require.NoError(t, err)
	for _, direction := range []bool{true, false} {
		base, want := from, to
		if !direction {
			base, want = to, from
		}
		g, rows, err := sst.SstDiffRead(sst.DefaultTriplexMode, diffTestReader(base), diffTestReader(file.Bytes()), direction, true)
		require.NoError(t, err)
		var got bytes.Buffer
		require.NoError(t, g.SstWrite(&got))
		g.Stage().Close()
		require.Equal(t, want, got.Bytes())
		var legacy bytes.Buffer
		expected, err := sst.SstDiffWrite(diffTestReader(base), diffTestReader(want), &legacy, true)
		require.NoError(t, err)
		require.Equal(t, expected, rows)
	}
}

// TestReversibleDiffDisplayDoesNotChangeFile checks that collecting display rows leaves both payloads unchanged.
func TestReversibleDiffDisplayDoesNotChangeFile(t *testing.T) {
	withoutCollectionsFrom := reversibleDiffFile(t, "urn:uuid:80c106a0-34af-4f81-96dc-a585845262f3", func(g sst.NamedGraph) {
		g.CreateIRINode("owner", rdfs.Label, sst.String("before"))
	})
	withoutCollectionsTo := reversibleDiffFile(t, "urn:uuid:80c106a0-34af-4f81-96dc-a585845262f3", func(g sst.NamedGraph) {
		g.CreateIRINode("owner", rdfs.Label, sst.String("after"))
	})
	for name, snapshots := range map[string][2][]byte{
		"without Collections": {withoutCollectionsFrom, withoutCollectionsTo},
		"with Collections":    {collectionDiffFile(t, []string{"A", "B"}, false), collectionDiffFile(t, []string{"B", "A"}, false)},
	} {
		t.Run(name, func(t *testing.T) {
			var withoutRows, withRows bytes.Buffer
			rows, err := sst.SstDiffWrite(diffTestReader(snapshots[0]), diffTestReader(snapshots[1]), &withoutRows, false)
			require.NoError(t, err)
			require.Nil(t, rows)
			rows, err = sst.SstDiffWrite(diffTestReader(snapshots[0]), diffTestReader(snapshots[1]), &withRows, true)
			require.NoError(t, err)
			require.NotEmpty(t, rows)
			require.Equal(t, withoutRows.Bytes(), withRows.Bytes())
		})
	}
}

// TestReversibleDiffRestoresDeletedNode checks that reverse application restores deleted Nodes and their Triples.
func TestReversibleDiffRestoresDeletedNode(t *testing.T) {
	for _, iri := range []string{"urn:uuid:c1efcf54-3e8e-4cc7-a7d1-82a9f613a361", "https://example.org/diff"} {
		from := reversibleDiffFile(t, iri, func(g sst.NamedGraph) {
			n := g.CreateIRINode("Deleted", lci.Person)
			n.AddStatement(rdfs.Label, sst.String("original"))
			n.AddStatement(rdfs.Comment, sst.IntegerOf(42))
			n.AddStatement(lci.Contains, g.CreateIRINode("Member", lci.Person))
		})
		to := reversibleDiffFile(t, iri, func(g sst.NamedGraph) { g.CreateIRINode("Member", lci.Person) })
		checkReversibleDiff(t, from, to)
	}
}

// TestReversibleDiffRestoresDeletedBlankNode checks every subject Triple of a deleted Blank Node.
func TestReversibleDiffRestoresDeletedBlankNode(t *testing.T) {
	makeFile := func(includeBlank bool) []byte {
		return reversibleDiffFile(t, "urn:uuid:a7e582c7-51d8-4780-b49e-2f6527f0fc44", func(g sst.NamedGraph) {
			owner := g.CreateIRINode("Owner", lci.Organization)
			member := g.CreateIRINode("Member", lci.Person)
			if includeBlank {
				deleted := g.CreateBlankNode(lci.Person)
				deleted.AddStatement(rdfs.Label, sst.String("original"))
				deleted.AddStatement(rdfs.Comment, sst.IntegerOf(42))
				deleted.AddStatement(lci.Contains, member)
				owner.AddStatement(lci.Contains, deleted)
			}
		})
	}
	from, to := makeFile(true), makeFile(false)
	var diff bytes.Buffer
	rows, err := sst.SstDiffWrite(diffTestReader(from), diffTestReader(to), &diff, true)
	require.NoError(t, err)
	wantRemoved := []sst.DiffTriple{
		{Flag: sst.TripleRemoved, Sub: ":Owner", Pred: "lci:contains", Obj: "_:c0"},
		{Flag: sst.TripleRemoved, Sub: "_:c0", Pred: "lci:contains", Obj: ":Member"},
		{Flag: sst.TripleRemoved, Sub: "_:c0", Pred: "rdf:type", Obj: "lci:Person"},
		{Flag: sst.TripleRemoved, Sub: "_:c0", Pred: "rdfs:comment", Obj: "42"},
		{Flag: sst.TripleRemoved, Sub: "_:c0", Pred: "rdfs:label", Obj: `"original"`},
	}
	require.Equal(t, wantRemoved, expandedDiffRows(rows))

	for _, forward := range []bool{true, false} {
		base, want, wantRows := from, to, wantRemoved
		if !forward {
			base, want = to, from
			wantRows = make([]sst.DiffTriple, len(wantRemoved))
			for i, row := range wantRemoved {
				row.Flag = sst.TripleAdded
				wantRows[i] = row
			}
		}
		graph, readRows, readErr := sst.SstDiffRead(
			sst.DefaultTriplexMode, diffTestReader(base), diffTestReader(diff.Bytes()), forward, true,
		)
		require.NoError(t, readErr)
		require.Equal(t, wantRows, expandedDiffRows(readRows))
		var got bytes.Buffer
		require.NoError(t, graph.SstWrite(&got))
		graph.Stage().Close()
		require.Equal(t, want, got.Bytes())
	}
}

// TestReversibleDiffRejectsWrongBaseAndCorruption checks envelope and base validation.
func TestReversibleDiffRejectsWrongBaseAndCorruption(t *testing.T) {
	from := collectionDiffFile(t, []string{"A", "B"}, false)
	to := collectionDiffFile(t, []string{"B", "A"}, false)
	var file bytes.Buffer
	rows, err := sst.SstDiffWrite(diffTestReader(from), diffTestReader(to), &file, false)
	require.NoError(t, err)
	require.Nil(t, rows)
	g, _, err := sst.SstDiffRead(sst.DefaultTriplexMode, diffTestReader(to), diffTestReader(file.Bytes()), true, false)
	require.ErrorIs(t, err, sst.ErrDiffBaseMismatch)
	require.Nil(t, g)
	corrupt := append([]byte(nil), file.Bytes()...)
	corrupt[len(corrupt)/2] ^= 1
	for _, data := range [][]byte{corrupt, file.Bytes()[:20], []byte("SST-DIFF-99.0\x00")} {
		g, _, err = sst.SstDiffRead(sst.DefaultTriplexMode, diffTestReader(from), diffTestReader(data), true, false)
		require.ErrorIs(t, err, sst.ErrInvalidDiff)
		require.Nil(t, g)
	}
}

// TestReversibleDiffKeepsUnchangedLiteralsOnModifiedNode checks that object changes preserve unchanged Literal Triples.
func TestReversibleDiffKeepsUnchangedLiteralsOnModifiedNode(t *testing.T) {
	makeFile := func(changed bool) []byte {
		return reversibleDiffFile(t, "urn:uuid:c1efcf54-3e8e-4cc7-a7d1-82a9f613a361", func(g sst.NamedGraph) {
			n := g.CreateIRINode("Owner", lci.Organization)
			n.AddStatement(rdfs.Label, sst.String("unchanged"))
			a, b := g.CreateIRINode("A", lci.Person), g.CreateIRINode("B", lci.Person)
			if changed {
				n.AddStatement(lci.Contains, b)
			} else {
				n.AddStatement(lci.Contains, a)
			}
		})
	}
	checkReversibleDiff(t, makeFile(false), makeFile(true))
}

// TestReversibleDiffAllTriplexModes checks delta application with every supported TriplexMode.
func TestReversibleDiffAllTriplexModes(t *testing.T) {
	from := collectionDiffFile(t, []string{"A", "B"}, false)
	to := collectionDiffFile(t, []string{"B", "A"}, false)
	var file bytes.Buffer
	_, err := sst.SstDiffWrite(diffTestReader(from), diffTestReader(to), &file, false)
	require.NoError(t, err)
	for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
		for _, forward := range []bool{true, false} {
			base := from
			wantNames := []string{"B", "A"}
			if !forward {
				base = to
				wantNames = []string{"A", "B"}
			}
			g, rows, err := sst.SstDiffRead(mode, diffTestReader(base), diffTestReader(file.Bytes()), forward, false)
			require.NoError(t, err)
			require.Nil(t, rows)
			collection := g.GetIRINodeByFragment("Owner").GetObjects(lci.Contains)[0].(sst.TermCollection)
			var names []string
			collection.ForMembers(func(_ int, term sst.Term) { names = append(names, term.(sst.IBNode).Fragment()) })
			require.Equal(t, wantNames, names, "mode %d", mode)
			g.Stage().Close()
		}
	}
}
