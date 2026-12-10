// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bufio"
	"bytes"
	"fmt"
	"testing"
)

type diffEncodingScenario struct {
	name     string
	from, to []byte
}

func diffEncodingScenarios(tb testing.TB) []diffEncodingScenario {
	tb.Helper()
	return []diffEncodingScenario{
		{name: "shared_twins", from: benchmarkSST(tb, 4, 0, "shared_twins"), to: benchmarkSST(tb, 4, 1, "shared_twins")},
		{name: "unanchored_twins", from: benchmarkSST(tb, 4, 0, "unanchored_twins"), to: benchmarkSST(tb, 4, 1, "unanchored_twins")},
		{name: "mixed_literal_insert", from: benchmarkSST(tb, 4, 0, "mixed_literal_insert"), to: benchmarkSST(tb, 4, 1, "mixed_literal_insert")},
		{name: "mixed_literal_duplicate", from: benchmarkSST(tb, 4, 0, "mixed_literal_duplicate"), to: benchmarkSST(tb, 4, 1, "mixed_literal_duplicate")},
		{name: "mixed_literal_reorder", from: benchmarkSST(tb, 4, 0, "mixed_literal_reorder"), to: benchmarkSST(tb, 4, 1, "mixed_literal_reorder")},
		{name: "literal_change_1000", from: benchmarkSST(tb, 1000, 0, "literal"), to: benchmarkSST(tb, 1000, 1, "literal")},
		{name: "middle_insert_1000", from: benchmarkSST(tb, 1000, 0, "insert"), to: benchmarkSST(tb, 1000, 1, "insert")},
		{name: "ordinary_blanks_200", from: benchmarkSST(tb, 200, 0, "blank"), to: benchmarkSST(tb, 200, 1, "blank")},
		{name: "flat_collections_200", from: benchmarkSST(tb, 200, 0, "collection"), to: benchmarkSST(tb, 200, 1, "collection")},
		{name: "shared_nested_blanks_200", from: benchmarkSST(tb, 200, 0, "complex"), to: benchmarkSST(tb, 200, 1, "complex")},
		{name: "mixed_anonymous_200", from: benchmarkSST(tb, 200, 0, "mixed"), to: benchmarkSST(tb, 200, 1, "mixed")},
	}
}

func benchmarkSST(tb testing.TB, count, revision int, shape string) []byte {
	tb.Helper()
	stage := OpenStage(DefaultTriplexMode)
	defer stage.Close()
	graph := stage.CreateNamedGraph(IRI("urn:uuid:83e43e45-b370-50f6-a416-8bf584503d9d"))
	label := graph.CreateIRINode("label")
	contains := graph.CreateIRINode("contains")
	nodes := make([]IBNode, count)
	for i := range nodes {
		nodes[i] = graph.CreateIRINode(fmt.Sprintf("node-%04d", i))
		value := fmt.Sprintf("unchanged-value-%04d", i)
		if shape == "literal" && revision > 0 && i == count/2 {
			value = "changed-value"
		} else if shape == "mixed" && revision > 0 && i%3 == 1 {
			value = fmt.Sprintf("changed-value-%04d", i)
		}
		nodes[i].AddStatement(label, String(value))
		if shape == "mixed" {
			switch i % 4 {
			case 0:
				nodes[i].AddStatement(graph.CreateIRINode(fmt.Sprintf("comment-%d", i)), IntegerOf(int64(i)))
			case 1:
				nodes[i].AddStatement(graph.CreateIRINode(fmt.Sprintf("comment-%d", i)), Double(float64(i)/10))
			case 2:
				nodes[i].AddStatement(graph.CreateIRINode(fmt.Sprintf("comment-%d", i)), Boolean(i%2 == 0))
			case 3:
				nodes[i].AddStatement(graph.CreateIRINode(fmt.Sprintf("comment-%d", i)), LangStringOf(value, "en"))
			}
		}
	}
	switch shape {
	case "shared_twins", "unanchored_twins":
		for i := 0; i < 3; i++ {
			blank := graph.CreateBlankNode()
			value := fmt.Sprintf("blank-%d", i)
			if revision != 0 && i == 1 {
				value = "changed"
			}
			blank.AddStatement(label, String(value))
			if shape == "shared_twins" {
				nodes[0].AddStatement(contains, blank)
				nodes[1].AddStatement(contains, blank)
			}
		}
	case "mixed_literal_insert":
		members := []Term{String("first"), nodes[1], String("last")}
		if revision != 0 {
			members = []Term{String("first"), String("inserted"), nodes[1], String("last")}
		}
		nodes[0].AddStatement(contains, graph.CreateCollection(members...))
	case "mixed_literal_duplicate":
		members := []Term{String("same"), nodes[1], String("same"), IntegerOf(2)}
		if revision != 0 {
			members = []Term{String("same"), IntegerOf(2), nodes[1], String("same")}
		}
		nodes[0].AddStatement(contains, graph.CreateCollection(members...))
	case "mixed_literal_reorder":
		first, last := String("first"), String("last")
		if revision != 0 {
			first, last = last, first
		}
		nodes[0].AddStatement(contains, graph.CreateCollection(first, nodes[1], last))
	case "insert":
		if revision > 0 {
			graph.CreateIRINode("node-0500a").AddStatement(label, String("inserted"))
		}
	case "blank":
		for i, owner := range nodes {
			blank := graph.CreateBlankNode()
			blank.AddStatement(label, String(fmt.Sprintf("blank-%04d", i)))
			owner.AddStatement(contains, blank)
		}
		if revision > 0 {
			blank := graph.CreateBlankNode()
			blank.AddStatement(label, String("inserted-blank"))
			graph.CreateIRINode("owner-middle").AddStatement(contains, blank)
		}
	case "collection":
		for i := 0; i+1 < len(nodes); i += 2 {
			nodes[i].AddStatement(contains, graph.CreateCollection(nodes[i], nodes[i+1]))
		}
		if revision > 0 {
			nodes[0].AddStatement(contains, graph.CreateCollection(nodes[1], nodes[0]))
		}
	case "complex":
		shared := graph.CreateBlankNode()
		nested := graph.CreateBlankNode()
		nestedValue := "before"
		if revision > 0 {
			nestedValue = "after"
		}
		nested.AddStatement(label, String(nestedValue))
		shared.AddStatement(contains, nested)
		nodes[0].AddStatement(contains, shared)
		nodes[1].AddStatement(contains, shared)
		nodes[2].AddStatement(contains, graph.CreateCollection(nodes[0], shared, nodes[1]))
	case "mixed":
		shared := graph.CreateBlankNode()
		nested := graph.CreateBlankNode()
		nested.AddStatement(label, String("nested"))
		shared.AddStatement(contains, nested)
		nodes[0].AddStatement(contains, shared)
		nodes[1].AddStatement(contains, shared)
		nestedCollection := graph.CreateCollection(nodes[0], String("nested-member"), nested)
		outerCollection := graph.CreateCollection(
			nodes[0], shared, nodes[1], nodes[0], String("literal-member"), nestedCollection,
		)
		nodes[2].AddStatement(contains, outerCollection)
		nodes[3].AddStatement(label, NewLiteralCollection(IntegerOf(1), IntegerOf(2), IntegerOf(2)))
		if revision > 0 {
			graph.CreateIRINode("extra").AddStatement(contains, nodes[4])
		}
	}
	var output bytes.Buffer
	if err := graph.SstWrite(&output); err != nil {
		tb.Fatal(err)
	}
	return output.Bytes()
}

func structuredBenchmarkPayload(from, to []byte) ([]byte, bool) {
	fromView, err := readDiffView(from)
	if err != nil {
		return nil, false
	}
	defer fromView.graph.Stage().Close()
	toView, err := readDiffView(to)
	if err != nil {
		return nil, false
	}
	defer toView.graph.Stage().Close()
	alignment := blankNodeAlignment(fromView, toView)
	var payload bytes.Buffer
	_, err = writeSstDiffPayload(
		bufio.NewReader(bytes.NewReader(from)), bufio.NewReader(bytes.NewReader(to)),
		&payload, false, nil, alignment,
	)
	if err != nil {
		return payload.Bytes(), false
	}
	graph, err := applySstDelta(
		DefaultTriplexMode, bufio.NewReader(bytes.NewReader(from)), bufio.NewReader(bytes.NewReader(payload.Bytes())),
	)
	if err != nil {
		if graph != nil {
			graph.Stage().Close()
		}
		return payload.Bytes(), false
	}
	defer graph.Stage().Close()
	var reconstructed bytes.Buffer
	if graph.SstWrite(&reconstructed) != nil {
		return payload.Bytes(), false
	}
	return payload.Bytes(), bytes.Equal(reconstructed.Bytes(), to)
}

func TestStructuredDiffScenarios(t *testing.T) {
	for _, scenario := range diffEncodingScenarios(t) {
		structuredForward, forwardOK := structuredBenchmarkPayload(scenario.from, scenario.to)
		structuredReverse, reverseOK := structuredBenchmarkPayload(scenario.to, scenario.from)
		if !forwardOK || !reverseOK {
			t.Fatalf("%s: structured reconstruction failed: forward=%t reverse=%t", scenario.name, forwardOK, reverseOK)
		}
		t.Logf("%s: SST=%d/%d structured=%d/%d", scenario.name,
			len(scenario.from), len(scenario.to), len(structuredForward), len(structuredReverse))
	}
}

func BenchmarkStructuredDiff(b *testing.B) {
	for _, scenario := range diffEncodingScenarios(b) {
		b.Run(scenario.name+"/structured_write", func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				structuredBenchmarkPayload(scenario.from, scenario.to)
			}
		})
		structuredPayload, structuredValid := structuredBenchmarkPayload(scenario.from, scenario.to)
		if structuredValid {
			b.Run(scenario.name+"/structured_read", func(b *testing.B) {
				b.ReportAllocs()
				for range b.N {
					graph, _ := applySstDelta(
						DefaultTriplexMode,
						bufio.NewReader(bytes.NewReader(scenario.from)),
						bufio.NewReader(bytes.NewReader(structuredPayload)),
					)
					if graph != nil {
						graph.Stage().Close()
					}
				}
			})
		}
	}
}
