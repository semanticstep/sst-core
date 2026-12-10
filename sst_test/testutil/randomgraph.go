// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package testutil

import (
	"fmt"
	"math/rand"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/vocabularies/lci"
	"github.com/semanticstep/sst-core/vocabularies/rdfs"
	"github.com/semanticstep/sst-core/vocabularies/xsd"
)

// RandomNamedGraph creates a reproducible, bounded graph containing IRI nodes,
// shared and nested Blank Nodes, mixed and nested TermCollections, a
// LiteralCollection, repeated members, and several Literal datatypes.
func RandomNamedGraph(t *testing.T, seed int64, revision int) sst.NamedGraph {
	t.Helper()
	rng := rand.New(rand.NewSource(seed)) //nolint:gosec // Determinism is required for this test generator.
	return RandomNamedGraphWithSizeAndMode(t, seed, revision, 5+rng.Intn(5), sst.DefaultTriplexMode)
}

// RandomNamedGraphWithSizeAndMode keeps the seed reproducible while exercising
// empty, small, and large graphs in each supported TriplexMode.
func RandomNamedGraphWithSizeAndMode(
	t *testing.T, seed int64, revision int, nodeCount int, mode sst.TriplexMode,
) sst.NamedGraph {
	t.Helper()
	rng := rand.New(rand.NewSource(seed)) //nolint:gosec // Determinism is required for this test generator.
	stage := sst.OpenStage(mode)
	t.Cleanup(stage.Close)
	graph := stage.CreateNamedGraph(sst.IRI("urn:uuid:91c56c8e-e71d-5e7b-b08f-9ea9b8c4bf33"))

	nodes := make([]sst.IBNode, nodeCount)
	for i := range nodes {
		nodes[i] = graph.CreateIRINode(fmt.Sprintf("node-%02d", i), lci.Person)
		labelRevision := 0
		if revision > 0 && i%3 == int(seed%3) {
			labelRevision = revision
		}
		nodes[i].AddStatement(rdfs.Label, sst.String(fmt.Sprintf("seed-%d-node-%d-rev-%d", seed, i, labelRevision)))
		switch i % 15 {
		case 0:
			nodes[i].AddStatement(rdfs.Comment, sst.IntegerOf(seed+int64(i)))
		case 1:
			nodes[i].AddStatement(rdfs.Comment, sst.Double(float64(seed)+float64(i)/10))
		case 2:
			nodes[i].AddStatement(rdfs.Comment, sst.Boolean(i%2 == 0))
		case 3:
			nodes[i].AddStatement(rdfs.Comment, sst.LangStringOf(fmt.Sprintf("node %d", i), "en"))
		case 4:
			nodes[i].AddStatement(rdfs.Comment, sst.Byte(int8(i)))
		case 5:
			nodes[i].AddStatement(rdfs.Comment, sst.Short(int16(i)))
		case 6:
			nodes[i].AddStatement(rdfs.Comment, sst.Int(int32(i)))
		case 7:
			nodes[i].AddStatement(rdfs.Comment, sst.Long(int64(i)))
		case 8:
			nodes[i].AddStatement(rdfs.Comment, sst.UnsignedByte(uint8(i)))
		case 9:
			nodes[i].AddStatement(rdfs.Comment, sst.UnsignedShort(uint16(i)))
		case 10:
			nodes[i].AddStatement(rdfs.Comment, sst.UnsignedInt(uint32(i)))
		case 11:
			nodes[i].AddStatement(rdfs.Comment, sst.UnsignedLong(uint64(i)))
		case 12:
			nodes[i].AddStatement(rdfs.Comment, sst.Float(float32(i)+0.25))
		case 13:
			nodes[i].AddStatement(rdfs.Comment, sst.TypedStringOf("2026-02-25T11:35:51Z", xsd.DateTime))
		case 14:
			nodes[i].AddStatement(rdfs.Comment, sst.TypedStringOf("2026-02-25T11:35:51Z", xsd.DateTimeStamp))
		}
	}
	if nodeCount < 5 {
		return graph
	}

	shared := graph.CreateBlankNode(lci.Person)
	shared.AddStatement(rdfs.Label, sst.String(fmt.Sprintf("shared-%d", seed)))
	nested := graph.CreateBlankNode(lci.Person)
	nested.AddStatement(rdfs.Comment, sst.Boolean(seed%2 == 0))
	shared.AddStatement(lci.Contains, nested)
	nodes[0].AddStatement(lci.Contains, shared)
	nodes[1].AddStatement(lci.Contains, shared)

	order := rng.Perm(nodeCount)
	nestedCollection := graph.CreateCollection(nodes[order[0]], sst.String("nested"), nested)
	members := []sst.Term{
		nodes[order[0]],
		shared,
		nodes[order[1]],
		nodes[order[0]],
		sst.String(fmt.Sprintf("seed-%d", seed)),
		nestedCollection,
	}
	nodes[2].AddStatement(lci.Contains, graph.CreateCollection(members...))
	nodes[3].AddStatement(rdfs.Comment, sst.NewLiteralCollection(
		sst.IntegerOf(seed),
		sst.IntegerOf(seed+1),
		sst.IntegerOf(seed+1),
	))

	for i := 4; i < len(nodes); i++ {
		target := nodes[rng.Intn(i)]
		nodes[i].AddStatement(lci.Contains, target)
	}
	if revision > 0 {
		extra := graph.CreateIRINode(fmt.Sprintf("extra-%d", revision), lci.Organization)
		extra.AddStatement(rdfs.Label, sst.String(fmt.Sprintf("seed-%d-extra", seed)))
		extra.AddStatement(lci.Contains, nodes[rng.Intn(len(nodes))])
	}

	return graph
}
