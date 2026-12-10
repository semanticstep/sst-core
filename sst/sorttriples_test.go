// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

// SortTriples leaves every node's triples in the order computing the graph's revision does, however often it runs.
func TestSortTriplesOrdersAsRevision(t *testing.T) {
	build := func() NamedGraph {
		graph := OpenStage(DefaultTriplexMode).CreateNamedGraph(IRI("urn:uuid:0c6b47be-6c4e-4c1c-9d1f-6a1b2f0a5e11"))
		nodes := make([]IBNode, 8)
		for i := range nodes {
			nodes[i] = graph.CreateIRINode(fmt.Sprintf("n%d", i))
		}
		for i, n := range nodes {
			// Interleave each node's own triples with those pointing at it.
			n.AddStatement(nodes[(i+3)%len(nodes)], String(fmt.Sprintf("v%d", i)))
			nodes[(i+1)%len(nodes)].AddStatement(nodes[(i+5)%len(nodes)], n)
			n.AddStatement(nodes[(i+2)%len(nodes)], IntegerOf(int64(i)))
		}
		return graph
	}
	order := func(graph NamedGraph) []string {
		var out []string
		for i := range 8 {
			n := graph.GetIRINodeByFragment(fmt.Sprintf("n%d", i))
			_ = n.ForAll(func(_ int, s, p IBNode, o Term) error {
				object := fmt.Sprint(o)
				if node, ok := o.(IBNode); ok {
					object = node.Fragment()
				}
				out = append(out, fmt.Sprintf("%s: %s %s %s", n.Fragment(), s.Fragment(), p.Fragment(), object))
				return nil
			})
		}
		return out
	}

	hashed, sorted := build(), build()
	_ = hashed.Info()
	sorted.SortTriples()
	assert.Equal(t, order(hashed), order(sorted))
	assert.NotEqual(t, order(build()), order(sorted), "the fixture must start out of order")
	sorted.SortTriples()
	assert.Equal(t, order(hashed), order(sorted), "sorting again keeps the order")
}
