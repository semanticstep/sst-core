// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"
	"path/filepath"
	"testing"

	"github.com/semanticstep/sst-core/bboltproto"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func readCanonical(t *testing.T, content []byte) bool {
	t.Helper()
	g, gc, err := sstRead(bufio.NewReader(bytes.NewReader(content)), DefaultTriplexMode)
	require.NoError(t, err)
	return sstContentIsCanonical(g.(*namedGraph), gc, content)
}

func TestSstWriteOutputIsCanonical(t *testing.T) {
	st := OpenStage(DefaultTriplexMode).(*stage)
	graph := st.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000070"))
	imported := st.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000071"))
	require.NoError(t, graph.AddImport(imported))
	importedTerm := imported.CreateIRINode("imported-term")
	vocabulary := st.referencedGraphByURI("http://example.org/vocabulary")
	label, part := vocabulary.CreateIRINode("label"), vocabulary.CreateIRINode("part")
	local := graph.CreateIRINode("local")
	uuidNode := graph.CreateIRINode(uuid.NewString())
	blank, otherBlank := graph.CreateBlankNode(), graph.CreateBlankNode()

	local.AddStatement(part, importedTerm)
	local.AddStatement(part, uuidNode)
	// Blank and IRI node objects of one predicate, whose order must survive reading.
	local.AddStatement(part, blank)
	local.AddStatement(part, otherBlank)
	local.AddStatement(local, local)
	blank.AddStatement(part, graph.CreateCollection(uuidNode, String("member"), IntegerOf(3), blank))
	otherBlank.AddStatement(part, blank)
	for _, value := range []Literal{
		String("text"),
		LangString{Val: "text", LangTag: "en"},
		IntegerOf(-7), Double(math.Inf(-1)), Double(0.5),
		Float(1.25), Boolean(true), Byte(-1), Short(-2), Int(-3), Long(-4), UnsignedByte(1), UnsignedShort(2),
		UnsignedInt(3), UnsignedLong(4),
		TypedString{Val: "2026-11-02T10:00:00", Type: &literalTypeDateTime.ibNode},
	} {
		uuidNode.AddStatement(label, value)
	}
	uuidNode.AddStatement(label, NewLiteralCollection(Double(2), Double(1)))
	uuidNode.AddStatement(label, NewLiteralCollection(String("b"), String("a")))

	var content bytes.Buffer
	require.NoError(t, graph.SstWrite(&content))
	require.True(t, readCanonical(t, content.Bytes()))
}

// sstTestContent encodes an SST file field by field, so tests can write what SstWrite never does.
type sstTestContent struct {
	padVarints bool
	content    bytes.Buffer
}

func (c *sstTestContent) uint(v uint64) *sstTestContent {
	var b [binary.MaxVarintLen64 + 2]byte
	n := binary.PutUvarint(b[:], v)
	if c.padVarints {
		b[n-1] |= 0x80
		b[n] = 0
		n++
	}
	c.content.Write(b[:n])
	return c
}

func (c *sstTestContent) string(s string) *sstTestContent {
	c.uint(uint64(len(s)))
	c.content.WriteString(s)
	return c
}

type sstTestNode struct {
	fragment  string
	allocated uint64
	triples   [][2]uint64 // predicate and object dictionary positions
}

type sstTestGraph struct {
	iri        string
	referenced string         // a referenced NamedGraph's IRI, if any
	refNodes   []sstTestNode  // its nodes, after the local ones in the dictionary
	nodes      []sstTestNode  // local IRI nodes
	literals   map[int][]byte // a predicate position and literal, as written, per local node
	padVarints bool
}

func (g sstTestGraph) encode() []byte {
	c := &sstTestContent{padVarints: g.padVarints}
	c.content.Write(sstFileHeader[:])
	c.string(g.iri).uint(0)
	if g.referenced == "" {
		c.uint(0)
	} else {
		c.uint(1).string(g.referenced)
	}
	c.uint(uint64(len(g.nodes))).uint(0)
	for _, n := range g.nodes {
		c.string(n.fragment).uint(n.allocated)
	}
	if g.referenced != "" {
		c.uint(uint64(len(g.refNodes)))
		for _, n := range g.refNodes {
			c.string(n.fragment).uint(n.allocated)
		}
	}
	for i, n := range g.nodes {
		c.uint(uint64(len(n.triples)))
		for _, po := range n.triples {
			c.uint(po[0]).uint(po[1])
		}
		if literal, ok := g.literals[i]; ok {
			c.uint(1)
			c.content.Write(literal)
		} else {
			c.uint(0)
		}
	}
	return c.content.Bytes()
}

func TestSstContentIsCanonicalRejectsWhatSstWriteNeverWrites(t *testing.T) {
	iri := "urn:uuid:15550000-0000-0000-0000-000000000072"
	// <a> <p> <b>, with <p> in a referenced NamedGraph and <a> <p> true.
	boolean := func(value uint64) []byte {
		var c sstTestContent
		c.uint(3).uint(uint64(writtenLiteralBoolean)).uint(value)
		return c.content.Bytes()
	}
	canonical := func() sstTestGraph {
		return sstTestGraph{
			iri:        iri,
			referenced: "http://example.org/vocabulary",
			refNodes:   []sstTestNode{{fragment: "p", allocated: 2}},
			nodes:      []sstTestNode{{fragment: "", allocated: 0}, {fragment: "a", allocated: 2, triples: [][2]uint64{{3, 2}}}, {fragment: "b", allocated: 1}},
			literals:   map[int][]byte{1: boolean(1)},
		}
	}
	content := canonical().encode()
	g, err := SstRead(bufio.NewReader(bytes.NewReader(content)), DefaultTriplexMode)
	require.NoError(t, err)
	var written bytes.Buffer
	require.NoError(t, g.SstWrite(&written))
	require.Equal(t, written.Bytes(), content, "the fixture is what SstWrite writes")
	require.True(t, readCanonical(t, content))

	for name, change := range map[string]func(*sstTestGraph){
		"nodes out of order": func(g *sstTestGraph) {
			g.nodes[1], g.nodes[2] = g.nodes[2], g.nodes[1]
			g.literals = map[int][]byte{2: boolean(1)}
			g.nodes[2].triples = [][2]uint64{{3, 1}}
		},
		"padded varints":            func(g *sstTestGraph) { g.padVarints = true },
		"boolean other than 0 or 1": func(g *sstTestGraph) { g.literals[1] = boolean(2) },
		"node allocated more Triplexes than its Triples need": func(g *sstTestGraph) { g.nodes[2].allocated = 1 << 20 },
		"referenced node allocated more Triplexes":            func(g *sstTestGraph) { g.refNodes[0].allocated = 1 << 20 },
		"unused referenced node": func(g *sstTestGraph) {
			g.refNodes = append(g.refNodes, sstTestNode{fragment: "unused"})
		},
		"node no Triple uses": func(g *sstTestGraph) {
			g.nodes = append(g.nodes, sstTestNode{fragment: "c"})
			g.nodes[1].triples = [][2]uint64{{4, 2}}
			var c sstTestContent
			c.uint(4).uint(uint64(writtenLiteralBoolean)).uint(1)
			g.literals[1] = c.content.Bytes()
		},
		"one fragment twice": func(g *sstTestGraph) {
			g.nodes[2] = sstTestNode{fragment: "a", allocated: 3}
			g.nodes[1].allocated = 3
		},
		"one Triple twice": func(g *sstTestGraph) {
			g.nodes[1].triples = append(g.nodes[1].triples, g.nodes[1].triples[0])
			g.nodes[1].allocated, g.nodes[2].allocated, g.refNodes[0].allocated = 3, 2, 3
		},
		"graph IRI not as SstWrite writes it": func(g *sstTestGraph) { g.iri = "urn:uuid:15550000-0000-0000-0000-00000000007A" },
	} {
		t.Run(name, func(t *testing.T) {
			variant := canonical()
			change(&variant)
			require.False(t, readCanonical(t, variant.encode()))
		})
	}

	t.Run("a Literal member's position written as rdf:first rdf:first", func(t *testing.T) {
		graph := OpenStage(DefaultTriplexMode).CreateNamedGraph(IRI(iri))
		graph.CreateIRINode("a").AddStatement(graph.CreateIRINode("p"), graph.CreateCollection(String("member")))
		var written bytes.Buffer
		require.NoError(t, graph.SstWrite(&written))
		_, gc, err := sstRead(bufio.NewReader(bytes.NewReader(written.Bytes())), DefaultTriplexMode)
		require.NoError(t, err)
		first := -1
		for i, rg := range gc.sortedReferencedGraphs {
			for j, n := range rg.sortedNodes {
				if n.Is(rdfFirst) {
					first = gc.graphOffsets[1+len(gc.sortedImportedGraphs)+i] + j
				}
			}
		}
		require.GreaterOrEqual(t, first, 0)
		slot := binary.AppendUvarint(binary.AppendUvarint(nil, uint64(first)), uint64(gc.nodeCount))
		require.Equal(t, 1, bytes.Count(written.Bytes(), slot))
		legacy := bytes.Replace(written.Bytes(), slot, binary.AppendUvarint(binary.AppendUvarint(nil, uint64(first)), uint64(first)), 1)
		read, err := SstRead(bufio.NewReader(bytes.NewReader(legacy)), DefaultTriplexMode)
		require.ErrorIs(t, err, ErrInvalidSST)
		require.Nil(t, read)
		require.True(t, readCanonical(t, written.Bytes()))
	})
}

func TestCreateCommitStoresOnlyCanonicalContentAsReceived(t *testing.T) {
	ctx := context.Background()
	repo, err := CreateLocalRepository(filepath.Join(t.TempDir(), "repo"), "default@semanticstep.net", "default", true)
	require.NoError(t, err)
	t.Cleanup(func() { _ = repo.Close() })
	server := &commitServiceServer{r: repo}
	commit := func(content []byte) []byte {
		id, _, err := sstReadGraphID(bufio.NewReader(bytes.NewReader(content)))
		require.NoError(t, err)
		response, err := server.CreateCommit(ctx, &bboltproto.CreateCommitRequest{
			RefName:     &bboltproto.RefName{RefName: &bboltproto.RefName_Branch{Branch: DefaultBranch}},
			NamedGraphs: [][]byte{content},
			ModifiedNGs: [][]byte{id[:]},
			Message:     "commit",
		})
		require.NoError(t, err)
		var stored bytes.Buffer
		require.NoError(t, repo.(*localFullRepository).ExtractSstFile(ctx, Hash(response.CheckoutNamedGraphSignatures[0].NgHash), &stored))
		require.Equal(t, Hash(sha256.Sum256(stored.Bytes())), Hash(response.CheckoutNamedGraphSignatures[0].NgHash))
		return stored.Bytes()
	}

	graph := sstTestGraph{
		iri:      "urn:uuid:15550000-0000-0000-0000-000000000073",
		nodes:    []sstTestNode{{fragment: ""}, {fragment: "a", allocated: 1, triples: [][2]uint64{{2, 2}}}, {fragment: "p", allocated: 2}},
		literals: map[int][]byte{},
	}
	canonical := graph.encode()
	require.Equal(t, canonical, commit(canonical))

	graph.iri = "urn:uuid:15550000-0000-0000-0000-000000000074"
	graph.padVarints = true
	padded := graph.encode()
	graph.padVarints = false
	require.Equal(t, graph.encode(), commit(padded), "the server stores its own serialisation instead")
}

func TestSstContentIsCanonicalAcrossShards(t *testing.T) {
	graph := OpenStage(DefaultTriplexMode).CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000075"))
	next, flag := graph.CreateIRINode("a-next"), graph.CreateIRINode("a-flag")
	nodes := make([]IBNode, 20000)
	for i := range nodes {
		nodes[i] = graph.CreateIRINode(fmt.Sprintf("n%05d", i))
	}
	for i, node := range nodes {
		node.AddStatement(next, nodes[(i+1)%len(nodes)])
		node.AddStatement(flag, Boolean(true))
	}
	var content bytes.Buffer
	require.NoError(t, graph.SstWrite(&content))
	require.True(t, readCanonical(t, content.Bytes()))

	// The last node's flag, true, is the content's last byte.
	changed := bytes.Clone(content.Bytes())
	changed[len(changed)-1] = 2
	require.False(t, readCanonical(t, changed))
}

func TestCreateCommitStreamStoresNonCanonicalContentAsTheServerWritesIt(t *testing.T) {
	r, _ := dialLargeCommitRepository(t, serveLargeGraphRepository(t, largeGraphServerConfig(t)))
	graph := sstTestGraph{
		iri:      "urn:uuid:15550000-0000-0000-0000-000000000076",
		nodes:    []sstTestNode{{fragment: ""}, {fragment: "a", allocated: 1, triples: [][2]uint64{{2, 2}}}, {fragment: "p", allocated: 2}},
		literals: map[int][]byte{},
	}
	canonical := graph.encode()
	graph.padVarints = true
	padded := graph.encode()
	id := uuid.MustParse("15550000-0000-0000-0000-000000000076")

	stream, err := r.commitClient.CreateCommitStream(context.Background())
	require.NoError(t, err)
	require.NoError(t, stream.Send(&bboltproto.CreateCommitPart{Part: &bboltproto.CreateCommitPart_Request{Request: &bboltproto.CreateCommitRequest{
		RefName:     &bboltproto.RefName{RefName: &bboltproto.RefName_Branch{Branch: DefaultBranch}},
		ModifiedNGs: [][]byte{id[:]},
		Message:     "padded",
	}}}))
	require.NoError(t, stream.Send(&bboltproto.CreateCommitPart{Part: &bboltproto.CreateCommitPart_NamedGraphChunk{
		NamedGraphChunk: &bboltproto.NamedGraphChunk{Content: padded, Last: true, Size: uint64(len(padded))},
	}}))
	response, err := stream.CloseAndRecv()
	require.NoError(t, err)
	require.Equal(t, Hash(sha256.Sum256(canonical)), Hash(response.CheckoutNamedGraphSignatures[0].NgHash))
}
