// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"fmt"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSstReadRejectsOversizedStringBeforeAllocation(t *testing.T) {
	var input bytes.Buffer
	input.Write(sstFileHeader[:])
	var encoded [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(encoded[:], maxSSTStringBytes+1)
	input.Write(encoded[:n])

	var graph NamedGraph
	require.NotPanics(t, func() {
		var err error
		graph, err = SstRead(bufio.NewReader(bytes.NewReader(input.Bytes())), DefaultTriplexMode)
		require.Error(t, err)
	})
	require.Nil(t, graph)
}

func TestSstReadAllocatesImportedGraphFromItsOwnDictionary(t *testing.T) {
	sourceStage := OpenStage(DefaultTriplexMode)
	defer sourceStage.Close()
	graph := sourceStage.CreateNamedGraph(IRI("urn:uuid:d3259706-0e41-4e70-86c7-9d9c021cc631"))
	imported := sourceStage.CreateNamedGraph(IRI("urn:uuid:b4c7b0ea-0a84-4a0e-8585-3dd14ef99a51"))
	graph.AddImport(imported)
	subject := graph.CreateIRINode("subject")
	for i := range 10 {
		predicate := imported.CreateIRINode(fmt.Sprintf("predicate-%d", i))
		object := imported.CreateIRINode(fmt.Sprintf("object-%d", i))
		subject.AddStatement(predicate, object)
	}
	var encoded bytes.Buffer
	require.NoError(t, graph.SstWrite(&encoded))
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		t.Run(fmt.Sprintf("mode-%d", mode), func(t *testing.T) {
			read, err := SstRead(bufio.NewReader(bytes.NewReader(encoded.Bytes())), mode)
			require.NoError(t, err)
			defer read.Stage().Close()
			readStage := read.Stage().(*stage)
			referenced := readStage.referencedGraphs[imported.IRI().String()]
			require.NotNil(t, referenced)
			for _, node := range referenced.stringNodes {
				require.LessOrEqual(t, int(node.triplexEnd), len(referenced.triplexStorage))
			}
			require.NoError(t, readStage.validateTriplexIndexes())
		})
	}
}

func TestCopyEmptyNodeIgnoresUnusedReaderReservation(t *testing.T) {
	from := &namedGraph{triplexStorage: make([]triplex, 38)}
	to := &namedGraph{triplexStorage: make([]triplex, 2)}
	node := &ibNode{ng: from, triplexStart: 137, triplexEnd: 137, readTriplexLimit: 140}
	require.NotPanics(t, func() { copyNodeToNamedGraph(to, node) })
	require.Same(t, to, node.ng)
	require.Equal(t, triplexOffset(2), node.triplexStart)
	require.Equal(t, node.triplexStart, node.triplexEnd)
	require.Len(t, to.triplexStorage, 2)
}

func TestReadLiteralCollectionAllocatesOnlyWhatItReads(t *testing.T) {
	read := func(memberCount uint64, members ...byte) error {
		wire := binary.AppendUvarint([]byte{byte(writtenLiteralCollection)}, memberCount)
		return readLiteral(bufio.NewReader(bytes.NewReader(append(wire, members...))), true, nil, nil)
	}
	member := []byte{byte(writtenLiteralBoolean), 1}
	require.NoError(t, read(1, member...))
	require.Error(t, read(1<<40, member...), "a count the content cannot back ends at its end")
	require.Error(t, read(0), "a LiteralCollection has a member")
}

func TestSstReadBoundedRefusesCountsTheContentCannotHold(t *testing.T) {
	read := func(content []byte) error {
		_, _, err := sstReadBounded(bufio.NewReader(bytes.NewReader(content)), DefaultTriplexMode, func(int) (int, error) { return len(content), nil })
		return err
	}
	allocatedBy := func(read func()) uint64 {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		read()
		runtime.ReadMemStats(&after)
		return after.TotalAlloc - before.TotalAlloc
	}
	graph := OpenStage(DefaultTriplexMode).CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000070"))
	graph.CreateIRINode("s").AddStatement(graph.CreateIRINode("p"), String("o"))
	var content bytes.Buffer
	require.NoError(t, graph.SstWrite(&content))
	require.NoError(t, read(content.Bytes()))

	// The dictionary's first node claims 2^30 Triplexes, in five bytes where one was.
	at := firstNodeAllocationOffset(t, content.Bytes())
	inflated := append(binary.AppendUvarint(bytes.Clone(content.Bytes()[:at]), 1<<30), content.Bytes()[at+1:]...)
	var err error
	require.Less(t, allocatedBy(func() { err = read(inflated) }), uint64(1<<24))
	require.ErrorContains(t, err, "Triplex count")

	// A header claiming 2^24 referenced graphs, in 59 bytes, read as a stream whose size is not known yet.
	header := append(binary.AppendUvarint(bytes.Clone(sstFileHeader[:]), uint64(len(graph.IRI()))), graph.IRI()...)
	header = binary.AppendUvarint(binary.AppendUvarint(header, 0), 1<<24)
	streamed := func(int) (int, error) { return 512 << 20, nil }
	require.Less(t, allocatedBy(func() {
		_, _, err = sstReadBounded(bufio.NewReader(bytes.NewReader(header)), DefaultTriplexMode, streamed)
	}), uint64(1<<24), "the list grows only as entries arrive")
	require.Error(t, err)
}

// firstNodeAllocationOffset is where content's dictionary gives its first node's Triplex count.
func firstNodeAllocationOffset(t *testing.T, content []byte) int {
	source := bytes.NewReader(content)
	r := bufio.NewReader(source)
	id, iri, err := sstReadGraphID(r)
	require.NoError(t, err)
	if iri == "" {
		iri = id.URN()
	}
	st := OpenStage(DefaultTriplexMode)
	require.NoError(t, readHeader(r, st, st.CreateNamedGraph(IRI(iri)), &graphReadingContext{}))
	for range 2 {
		_, err = readUint(r)
		require.NoError(t, err)
	}
	_, err = readString(r)
	require.NoError(t, err)
	return len(content) - source.Len() - r.Buffered()
}

// A TermCollection member belonging to a referenced (not imported) NamedGraph must
// land in that graph's dictionary so the member index written into the rdf:first
// triple resolves when read back.
func TestSstWriteCollectionWithReferencedMember(t *testing.T) {
	sourceStage := OpenStage(DefaultTriplexMode)
	defer sourceStage.Close()
	graph := sourceStage.CreateNamedGraph(IRI("urn:uuid:aaaaaaaa-0aaa-4aaa-aaaa-aaaaaaaaaaaa"))
	referenced := sourceStage.CreateNamedGraph(IRI("urn:uuid:bbbbbbbb-0bbb-4bbb-bbbb-bbbbbbbbbbbb"))
	member := referenced.CreateIRINode("member")
	predicate := graph.CreateIRINode("predicate")
	collection := graph.CreateCollection(graph.CreateIRINode("localMember"), member)
	graph.CreateIRINode("subject").AddStatement(predicate, collection)

	var encoded bytes.Buffer
	require.NoError(t, graph.SstWrite(&encoded))
	read, err := SstRead(bufio.NewReader(bytes.NewReader(encoded.Bytes())), DefaultTriplexMode)
	require.NoError(t, err)
	defer read.Stage().Close()
	var collections int
	require.NoError(t, read.ForTermCollection(func(c TermCollection) error {
		collections++
		var memberGraphs []string
		c.ForMembers(func(_ int, member Term) {
			if node, ok := member.(IBNode); ok {
				memberGraphs = append(memberGraphs, node.OwningGraph().IRI().String()+"#"+node.Fragment())
			}
		})
		require.Contains(t, memberGraphs, referenced.IRI().String()+"#member")
		return nil
	}))
	require.Equal(t, 1, collections)
}

// A malformed content section (here: truncated mid-triple) is answered with an
// error, not a panic escaping SstRead.
func TestSstReadAnswersTruncatedContentWithError(t *testing.T) {
	sourceStage := OpenStage(DefaultTriplexMode)
	defer sourceStage.Close()
	graph := sourceStage.CreateNamedGraph(IRI("urn:uuid:aaaaaaaa-0aaa-4aaa-aaaa-aaaaaaaaaaaa"))
	referenced := sourceStage.CreateNamedGraph(IRI("urn:uuid:bbbbbbbb-0bbb-4bbb-bbbb-bbbbbbbbbbbb"))
	graph.CreateIRINode("subject").AddStatement(graph.CreateIRINode("predicate"), referenced.CreateIRINode("object"))

	var encoded bytes.Buffer
	require.NoError(t, graph.SstWrite(&encoded))
	truncated := encoded.Bytes()[:encoded.Len()-2]
	var read NamedGraph
	require.NotPanics(t, func() {
		var err error
		read, err = SstRead(bufio.NewReader(bytes.NewReader(truncated)), DefaultTriplexMode)
		require.Error(t, err)
	})
	require.Nil(t, read)
}
