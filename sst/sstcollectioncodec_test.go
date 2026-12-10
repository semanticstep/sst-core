// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"testing"

	"github.com/stretchr/testify/require"
)

func collectionCodecFixture(t *testing.T, body string, mode TriplexMode) (NamedGraph, []byte) {
	t.Helper()
	st := readRdfCollectionFixture(t, body, RdfFormatTurtle, mode)
	g := st.NamedGraph(rdfCollectionTestIRI)
	var encoded bytes.Buffer
	require.NoError(t, g.SstWrite(&encoded))
	return g, encoded.Bytes()
}

func TestSstCollectionHeaderErrors(t *testing.T) {
	for _, tt := range []struct {
		input string
		cause error
	}{
		{"", ErrNoContent},
		{"SST-1.0", io.ErrUnexpectedEOF},
		{"SST-1.1\x00", ErrHeaderExpected},
	} {
		graph, err := SstRead(bufio.NewReader(bytes.NewBufferString(tt.input)), DefaultTriplexMode)
		require.ErrorIs(t, err, tt.cause)
		require.Nil(t, graph)
	}
}

func TestSstCollectionLiteralSlots(t *testing.T) {
	for name, body := range map[string]string{
		"first then Literal": `:n :p (rdf:first 123) .`,
		"Literal then first": `:n :p (123 rdf:first) .`,
		"IRI only":           `:n :p (rdf:first) .`,
		"repeated IRI":       `:n :p (rdf:first rdf:first rdf:first) .`,
		"mixed repeated":     `:n :p (rdf:first 123 rdf:type "x" rdf:first 123) .`,
		"nested":             `:n :p ((rdf:first 123) (123 rdf:first) rdf:first) .`,
		"shared nested":      `:n :p (_:inner _:inner) . _:inner rdf:first rdf:first ; rdf:rest (123) .`,
	} {
		t.Run(name, func(t *testing.T) {
			for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
				t.Run(fmt.Sprintf("mode-%d", mode), func(t *testing.T) {
					original, data := collectionCodecFixture(t, body, mode)
					require.True(t, bytes.HasPrefix(data, sstFileHeader[:]))
					read, err := SstRead(bufio.NewReader(bytes.NewReader(data)), mode)
					require.NoError(t, err)
					t.Cleanup(read.Stage().Close)
					require.Equal(t, collectionNodeSnapshot(original.GetIRINodeByFragment("n")), collectionNodeSnapshot(read.GetIRINodeByFragment("n")))
					require.NoError(t, read.Stage().(*stage).validateTriplexIndexes())
					var written bytes.Buffer
					require.NoError(t, read.SstWrite(&written))
					require.Equal(t, data, written.Bytes())
				})
			}
		})
	}
	_, a := collectionCodecFixture(t, `:n :p (rdf:first 123) .`, DefaultTriplexMode)
	_, b := collectionCodecFixture(t, `:n :p (123 rdf:first) .`, DefaultTriplexMode)
	require.NotEqual(t, a, b, "different member orders must not share an encoding")
}

func TestSstCollectionLiteralSlotWireAndBounds(t *testing.T) {
	graph, data := collectionCodecFixture(t, `:n :p (rdf:first 123) .`, DefaultTriplexMode)
	r := bufio.NewReader(bytes.NewReader(data))
	err := readHeaderMagic(r)
	require.NoError(t, err)
	_, err = readString(r)
	require.NoError(t, err)
	st := OpenStage(DefaultTriplexMode)
	t.Cleanup(st.Close)
	var gc graphReadingContext
	g := st.CreateNamedGraph(graph.IRI())
	require.NoError(t, readHeader(r, st, g, &gc))
	require.NoError(t, readDictionary(r, g, &gc))
	recordOffset := 0
	actualFirstOffset := 0
	var firstIndex uint
	for _, subject := range gc.sortedNodes {
		count, err := readUint(r)
		require.NoError(t, err)
		for range count {
			pred, err := readUint(r)
			require.NoError(t, err)
			offset := len(data) - r.Buffered()
			obj, err := readUint(r)
			require.NoError(t, err)
			predicate, err := gc.nodeAt(pred)
			require.NoError(t, err)
			if subject.IsBlankNode() && predicate.Is(rdfFirst) {
				if actualFirstOffset == 0 {
					actualFirstOffset = offset
					require.Equal(t, pred, obj, "actual rdf:first must use its ordinary Node index")
				} else {
					recordOffset, firstIndex = offset, pred
					require.Equal(t, gc.nodeCount, obj, "only a Literal slot uses the first unused dictionary index")
				}
			}
		}
		literals, err := readUint(r)
		require.NoError(t, err)
		for range literals {
			_, err := readUint(r)
			require.NoError(t, err)
			require.NoError(t, readLiteral(r, true, nil, nil))
		}
	}
	require.NotZero(t, recordOffset)
	require.Less(t, gc.nodeCount+1, uint(128))
	for name, mutate := range map[string]func([]byte){
		"outside dictionary": func(b []byte) { b[recordOffset] = byte(gc.nodeCount + 1) },
		"wrong predicate":    func(b []byte) { b[recordOffset-1] = 0 },
		"unfilled slot":      func(b []byte) { b[recordOffset] = byte(firstIndex) },
	} {
		t.Run(name, func(t *testing.T) {
			broken := bytes.Clone(data)
			mutate(broken)
			var read NamedGraph
			var err error
			require.NotPanics(t, func() { read, err = SstRead(bufio.NewReader(bytes.NewReader(broken)), DefaultTriplexMode) })
			require.ErrorIs(t, err, ErrInvalidSST)
			require.Nil(t, read)
		})
	}
	read, err := SstReadOld(bufio.NewReader(bytes.NewReader(data)), DefaultTriplexMode)
	require.NoError(t, err)
	t.Cleanup(read.Stage().Close)
	require.Equal(t, collectionNodeSnapshot(graph.GetIRINodeByFragment("n")), collectionNodeSnapshot(read.GetIRINodeByFragment("n")))
}

func TestSstCollectionLiteralSlotsRetainVersion10(t *testing.T) {
	for _, body := range []string{`:n :p rdf:first .`, `:n :p (rdf:type 123) .`, `:n :p (1 2 3) .`} {
		_, data := collectionCodecFixture(t, body, DefaultTriplexMode)
		require.True(t, bytes.HasPrefix(data, sstFileHeader[:]))
		read, err := SstRead(bufio.NewReader(bytes.NewReader(data)), DefaultTriplexMode)
		require.NoError(t, err)
		var actual bytes.Buffer
		require.NoError(t, read.SstWrite(&actual))
		require.Equal(t, data, actual.Bytes())
		read.Stage().Close()
	}
}

func TestSstCollectionLiteralSlotDiff(t *testing.T) {
	fixtures := []string{
		`:n :p (rdf:type 123) .`,
		`:n :p (rdf:first 123) .`,
		`:n :p (123 rdf:first) .`,
		`:n :p (rdf:first rdf:first 123 rdf:type) . :z :q "extra node" .`,
		`:n :p ((123 rdf:first) rdf:first (rdf:type 456)) .`,
	}
	for i, fromBody := range fixtures {
		_, from := collectionCodecFixture(t, fromBody, DefaultTriplexMode)
		for j, toBody := range fixtures {
			t.Run(fmt.Sprintf("%d-to-%d", i, j), func(t *testing.T) {
				_, to := collectionCodecFixture(t, toBody, DefaultTriplexMode)
				var diff bytes.Buffer
				_, err := SstDiffWrite(bufio.NewReader(bytes.NewReader(from)), bufio.NewReader(bytes.NewReader(to)), &diff, true)
				require.NoError(t, err)
				require.True(t, bytes.HasPrefix(diff.Bytes(), []byte(sstDiffMagic)))
				for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
					for _, polarity := range []bool{true, false} {
						base, expected := from, to
						if !polarity {
							base, expected = to, from
						}
						read, _, err := SstDiffRead(mode, bufio.NewReader(bytes.NewReader(base)), bufio.NewReader(bytes.NewReader(diff.Bytes())), polarity, true)
						require.NoError(t, err)
						var actual bytes.Buffer
						require.NoError(t, read.SstWrite(&actual))
						require.Equal(t, expected, actual.Bytes())
						require.NoError(t, read.Stage().(*stage).validateTriplexIndexes())
						read.Stage().Close()
					}
				}
			})
		}
	}
}

func TestSstCollectionLiteralSlotLegacyDiff(t *testing.T) {
	_, from := collectionCodecFixture(t, `:n :p (rdf:type 123) .`, DefaultTriplexMode)
	_, to := collectionCodecFixture(t, `:n :p (123 rdf:first) .`, DefaultTriplexMode)
	for _, pair := range [][3][]byte{
		{from, to, to},
		{to, from, from},
		{to, to, to},
	} {
		var diff bytes.Buffer
		_, err := SstWriteDiff(bufio.NewReader(bytes.NewReader(pair[0])), bufio.NewReader(bytes.NewReader(pair[1])), &diff, true)
		require.NoError(t, err)
		require.False(t, bytes.HasPrefix(diff.Bytes(), []byte("SST-DELTA")))
		for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
			read, err := SstReadDiff(mode, bufio.NewReader(bytes.NewReader(pair[0])), bufio.NewReader(bytes.NewReader(diff.Bytes())))
			require.NoError(t, err)
			var actual bytes.Buffer
			require.NoError(t, read.SstWrite(&actual))
			require.Equal(t, pair[2], actual.Bytes())
			require.NoError(t, read.Stage().(*stage).validateTriplexIndexes())
			read.Stage().Close()
		}
	}
}

func TestSstCollectionLiteralSlotCountsImportedAndReferencedNodes(t *testing.T) {
	st := OpenStage(DefaultTriplexMode)
	t.Cleanup(st.Close)
	graph := st.CreateNamedGraph(rdfCollectionTestIRI)
	imported := st.CreateNamedGraph(IRI("urn:uuid:b4c7b0ea-0a84-4a0e-8585-3dd14ef99a51"))
	graph.AddImport(imported)
	owner := graph.CreateIRINode("n")
	predicate := graph.CreateIRINode("p")
	first, err := st.IBNodeByVocabulary(rdfFirst)
	require.NoError(t, err)
	members := []Term{first, NewLiteralCollection(IntegerOf(1), IntegerOf(2)), IntegerOf(123), first}
	for i := range 130 {
		members = append(members, imported.CreateIRINode(fmt.Sprintf("member-%03d", i)))
	}
	owner.AddStatement(predicate, graph.CreateCollection(members...))
	var encoded bytes.Buffer
	require.NoError(t, graph.SstWrite(&encoded))
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		read, err := SstRead(bufio.NewReader(bytes.NewReader(encoded.Bytes())), mode)
		require.NoError(t, err)
		t.Cleanup(read.Stage().Close)
		got := read.GetIRINodeByFragment("n").GetObjects(read.GetIRINodeByFragment("p"))[0].(TermCollection)
		require.Equal(t, len(members), got.MemberCount())
		require.Equal(t, first.IRI(), got.Member(0).(IBNode).IRI())
		require.Equal(t, []Literal{IntegerOf(1), IntegerOf(2)}, []Literal{got.Member(1).(LiteralCollection).Member(0), got.Member(1).(LiteralCollection).Member(1)})
		require.Equal(t, IntegerOf(123), got.Member(2))
		require.Equal(t, first.IRI(), got.Member(3).(IBNode).IRI())
		for i := 4; i < len(members); i++ {
			require.Equal(t, members[i].(IBNode).IRI(), got.Member(i).(IBNode).IRI())
		}
		require.NoError(t, read.Stage().(*stage).validateTriplexIndexes())
		var actual bytes.Buffer
		require.NoError(t, read.SstWrite(&actual))
		require.Equal(t, encoded.Bytes(), actual.Bytes())
	}
	// Adding/removing an imported dictionary shifts F and changes N across a
	// varint boundary. The delta must translate the slot, not resolve it.
	_, plain := collectionCodecFixture(t, `:n :p (rdf:type 123) .`, DefaultTriplexMode)
	var diff bytes.Buffer
	_, err = SstDiffWrite(bufio.NewReader(bytes.NewReader(plain)), bufio.NewReader(bytes.NewReader(encoded.Bytes())), &diff, true)
	require.NoError(t, err)
	for _, polarity := range []bool{true, false} {
		base, expected := plain, encoded.Bytes()
		if !polarity {
			base, expected = expected, base
		}
		read, _, err := SstDiffRead(DefaultTriplexMode, bufio.NewReader(bytes.NewReader(base)), bufio.NewReader(bytes.NewReader(diff.Bytes())), polarity, true)
		require.NoError(t, err)
		var actual bytes.Buffer
		require.NoError(t, read.SstWrite(&actual))
		require.Equal(t, expected, actual.Bytes())
		require.NoError(t, read.Stage().(*stage).validateTriplexIndexes())
		read.Stage().Close()
	}
}

// Convert only the small test fixtures' one-byte Literal markers to the
// historical wire encoding. This does not use the production Writer.
func collectionCodecLegacyFixture(t *testing.T, data []byte) []byte {
	t.Helper()
	legacy := bytes.Clone(data)
	r := bufio.NewReaderSize(bytes.NewReader(data), len(data))
	require.NoError(t, readHeaderMagic(r))
	iri, err := readString(r)
	require.NoError(t, err)
	st := OpenStage(SubjectTriplexMode)
	t.Cleanup(st.Close)
	g := st.CreateNamedGraph(IRI(iri))
	var gc graphReadingContext
	require.NoError(t, readHeader(r, st, g, &gc))
	require.NoError(t, readDictionary(r, g, &gc))
	require.Less(t, gc.nodeCount, uint(128))
	for range gc.sortedNodes {
		count, err := readUint(r)
		require.NoError(t, err)
		for range count {
			pred, err := readUint(r)
			require.NoError(t, err)
			offset := len(data) - r.Buffered()
			obj, err := readUint(r)
			require.NoError(t, err)
			if obj == gc.nodeCount {
				legacy[offset] = byte(pred)
			}
		}
		count, err = readUint(r)
		require.NoError(t, err)
		for range count {
			_, err := readUint(r)
			require.NoError(t, err)
			require.NoError(t, readLiteral(r, true, nil, nil))
		}
	}
	return legacy
}

func TestSstCollectionLegacySlotsRequireMigration(t *testing.T) {
	for _, body := range []string{
		`:n :p (rdf:type 123 "same" 123) .`,
		`:n :p ((rdf:type 123) (456 rdf:type)) .`,
		`:n :p (rdf:type 1.5e0) .`,
	} {
		original, modern := collectionCodecFixture(t, body, DefaultTriplexMode)
		legacy := collectionCodecLegacyFixture(t, modern)
		require.NotEqual(t, legacy, modern)
		for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
			read, err := SstRead(bufio.NewReader(bytes.NewReader(legacy)), mode)
			require.ErrorIs(t, err, ErrInvalidSST)
			require.Nil(t, read)
			read, err = ReadLegacySST(bufio.NewReader(bytes.NewReader(legacy)), mode)
			require.NoError(t, err)
			require.Equal(t, collectionNodeSnapshot(original.GetIRINodeByFragment("n")), collectionNodeSnapshot(read.GetIRINodeByFragment("n")))
			require.NoError(t, read.Stage().(*stage).validateTriplexIndexes())
			var restored bytes.Buffer
			require.NoError(t, read.SstWrite(&restored))
			require.Equal(t, modern, restored.Bytes())
			read.Stage().Close()
			current, err := SstRead(bufio.NewReader(bytes.NewReader(restored.Bytes())), mode)
			require.NoError(t, err)
			current.Stage().Close()
		}
		normalized, changed, err := normalizeUpgradeSST(legacy)
		require.NoError(t, err)
		require.True(t, changed)
		require.Equal(t, modern, normalized)
		unchanged, changed, err := normalizeUpgradeSST(modern)
		require.NoError(t, err)
		require.False(t, changed)
		require.Equal(t, modern, unchanged)
	}
}

func TestSstCollectionDiffRejectsLegacySlots(t *testing.T) {
	_, modern := collectionCodecFixture(t, `:n :p (rdf:type 123) .`, DefaultTriplexMode)
	_, future := collectionCodecFixture(t, `:n :p (rdf:first 456) .`, DefaultTriplexMode)
	legacy := collectionCodecLegacyFixture(t, modern)
	for _, pair := range [][2][]byte{{legacy, future}, {future, legacy}, {legacy, legacy}} {
		var diff bytes.Buffer
		_, err := SstDiffWrite(bufio.NewReader(bytes.NewReader(pair[0])), bufio.NewReader(bytes.NewReader(pair[1])), &diff, false)
		require.ErrorIs(t, err, ErrInvalidSST)
		require.Empty(t, diff.Bytes())
	}
	var diff bytes.Buffer
	_, err := SstDiffWrite(bufio.NewReader(bytes.NewReader(modern)), bufio.NewReader(bytes.NewReader(future)), &diff, false)
	require.NoError(t, err)
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		read, _, err := SstDiffRead(mode, bufio.NewReader(bytes.NewReader(legacy)), bufio.NewReader(bytes.NewReader(diff.Bytes())), true, false)
		require.ErrorIs(t, err, ErrDiffBaseMismatch)
		require.Nil(t, read)
	}
}

func TestSstLegacyMigrationReadsFloatCollection(t *testing.T) {
	original, modern := collectionCodecFixture(t, `:n :p (rdf:type "1.25"^^<http://www.w3.org/2001/XMLSchema#float>) .`, DefaultTriplexMode)
	legacy := collectionCodecLegacyFixture(t, modern)
	read, err := SstReadOld(bufio.NewReader(bytes.NewReader(legacy)), DefaultTriplexMode)
	require.NoError(t, err)
	defer read.Stage().Close()
	require.Equal(t, collectionNodeSnapshot(original.GetIRINodeByFragment("n")), collectionNodeSnapshot(read.GetIRINodeByFragment("n")))
	var migrated bytes.Buffer
	require.NoError(t, read.SstWrite(&migrated))
	require.Equal(t, modern, migrated.Bytes())
}

func TestSstCollectionDiffDisplayDoesNotChangeBytes(t *testing.T) {
	_, from := collectionCodecFixture(t, `:n :p (rdf:first 123 rdf:first "same") .`, DefaultTriplexMode)
	_, to := collectionCodecFixture(t, `:n :p (123 rdf:first "changed" rdf:first) .`, DefaultTriplexMode)
	var withRows, withoutRows bytes.Buffer
	rows, err := SstDiffWrite(bufio.NewReader(bytes.NewReader(from)), bufio.NewReader(bytes.NewReader(to)), &withRows, true)
	require.NoError(t, err)
	require.NotEmpty(t, rows)
	rows, err = SstDiffWrite(bufio.NewReader(bytes.NewReader(from)), bufio.NewReader(bytes.NewReader(to)), &withoutRows, false)
	require.NoError(t, err)
	require.Empty(t, rows)
	require.Equal(t, withRows.Bytes(), withoutRows.Bytes())
	_, err = writeSstDiffPayload(bufio.NewReader(bytes.NewReader(from)), bufio.NewReader(bytes.NewReader(to)), &withRows, true, nil, nil)
	require.NoError(t, err)
	_, err = writeSstDiffPayload(bufio.NewReader(bytes.NewReader(from)), bufio.NewReader(bytes.NewReader(to)), &withoutRows, false, nil, nil)
	require.NoError(t, err)
	require.Equal(t, withRows.Bytes(), withoutRows.Bytes())
}

func TestSstDiffDisplayPreservesExternalNamespacesAndGraphSubject(t *testing.T) {
	root := "<" + rdfCollectionTestIRI.String() + ">"
	_, from := collectionCodecFixture(t, `:n <urn:unregistered:a#label> "old"; <urn:unregistered:b#label> "same"; :label "local" . `+root+` :label "root old" .`, DefaultTriplexMode)
	_, to := collectionCodecFixture(t, `:n <urn:unregistered:a#label> "new"; <urn:unregistered:b#label> "same"; :label "local" . `+root+` :label "root new" .`, DefaultTriplexMode)
	var withRows, withoutRows bytes.Buffer
	rows, err := SstDiffWrite(bufio.NewReader(bytes.NewReader(from)), bufio.NewReader(bytes.NewReader(to)), &withRows, true)
	require.NoError(t, err)
	var subject, predicate string
	external, graphSubject := false, false
	for _, row := range rows {
		if row.Sub != "" {
			subject = row.Sub
		}
		if row.Pred != "" {
			predicate = row.Pred
		}
		if row.Flag == TripleEqual {
			continue
		}
		if subject == ":n" {
			require.Equal(t, "<urn:unregistered:a#label>", predicate)
			external = true
		}
		if subject == ":" {
			require.Equal(t, ":label", predicate)
			graphSubject = true
		}
	}
	require.True(t, external, "external namespaces must not collapse to the local :label")
	require.True(t, graphSubject, "the NamedGraph's own node must not disappear as an elided subject")
	_, err = SstDiffWrite(bufio.NewReader(bytes.NewReader(from)), bufio.NewReader(bytes.NewReader(to)), &withoutRows, false)
	require.NoError(t, err)
	require.Equal(t, withoutRows.Bytes(), withRows.Bytes(), "display formatting must not change binary deltas")
}

func collectionCodecBenchmarkData(b *testing.B, count int, changed bool) []byte {
	b.Helper()
	st := OpenStage(DefaultTriplexMode)
	defer st.Close()
	graph := st.CreateNamedGraph(rdfCollectionTestIRI)
	first, err := st.IBNodeByVocabulary(rdfFirst)
	require.NoError(b, err)
	members := make([]Term, count)
	for i := range members {
		if i%2 == 0 {
			members[i] = first
		} else {
			members[i] = IntegerOf(int64(i))
		}
	}
	owner := graph.CreateIRINode("n")
	owner.AddStatement(graph.CreateIRINode("p"), graph.CreateCollection(members...))
	if changed {
		owner.AddStatement(graph.CreateIRINode("q"), String("extra property"))
	}
	var encoded bytes.Buffer
	require.NoError(b, graph.SstWrite(&encoded))
	return encoded.Bytes()
}

func BenchmarkSstCollectionRead(b *testing.B) {
	for _, count := range []int{128, 4096} {
		b.Run(fmt.Sprintf("members-%d", count), func(b *testing.B) {
			data := collectionCodecBenchmarkData(b, count, false)
			b.SetBytes(int64(len(data)))
			b.ReportAllocs()
			for b.Loop() {
				read, err := SstRead(bufio.NewReader(bytes.NewReader(data)), DefaultTriplexMode)
				if err != nil {
					b.Fatal(err)
				}
				read.Stage().Close()
			}
		})
	}
}

func BenchmarkSstCollectionWrite(b *testing.B) {
	for _, count := range []int{128, 4096} {
		b.Run(fmt.Sprintf("members-%d", count), func(b *testing.B) {
			data := collectionCodecBenchmarkData(b, count, false)
			graph, err := SstRead(bufio.NewReader(bytes.NewReader(data)), DefaultTriplexMode)
			require.NoError(b, err)
			defer graph.Stage().Close()
			b.SetBytes(int64(len(data)))
			b.ReportAllocs()
			for b.Loop() {
				if err := graph.SstWrite(io.Discard); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkSstCollectionDiff(b *testing.B) {
	for _, count := range []int{128, 4096} {
		b.Run(fmt.Sprintf("members-%d", count), func(b *testing.B) {
			from := collectionCodecBenchmarkData(b, count, false)
			to := collectionCodecBenchmarkData(b, count, true)
			b.SetBytes(int64(len(from) + len(to)))
			b.ReportAllocs()
			for b.Loop() {
				_, err := SstDiffWrite(bufio.NewReader(bytes.NewReader(from)), bufio.NewReader(bytes.NewReader(to)), io.Discard, false)
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
