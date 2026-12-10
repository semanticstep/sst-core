// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"testing"
	"unsafe"
)

const (
	triplexModeBenchmarkStatementCount    = 1000
	triplexModeBenchmarkDeleteCount       = triplexModeBenchmarkStatementCount
	triplexModeBenchmarkDeleteSampleCount = 500
	triplexModeBenchmarkAPIStatementCount = 1000
)

var triplexModeBenchmarkSizes = []struct {
	name  string
	count int
}{
	{"1K", 1_000},
	{"10K", 10_000},
	{"100K", 100_000},
}

var triplexModeBenchmarks = []struct {
	name string
	mode TriplexMode
}{
	{"Default", DefaultTriplexMode},
	{"SubjectObject", SubjectObjectTriplexMode},
	{"Subject", SubjectTriplexMode},
}

type triplexModeBenchmarkGraph struct {
	stage     *stage
	graph     *namedGraph
	predicate *ibNode
	subjects  []*ibNode
	objects   []*ibNode
}

var triplexModeBenchmarkSink int

// newTriplexModeBenchmarkGraph creates the requested number of authoritative
// RDF Statements in every mode. Half use IBNode Objects and half use Literal
// Objects, so the modes differ only in the derived Triplex indexes they keep.
func newTriplexModeBenchmarkGraph(mode TriplexMode, statementCount int) triplexModeBenchmarkGraph {
	st := OpenStage(mode).(*stage)
	graph := st.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000057")).(*namedGraph)
	predicate := graph.CreateIRINode("predicate").(*ibNode)
	subjectCount := statementCount / 2
	subjects := make([]*ibNode, statementCount)
	objects := make([]*ibNode, subjectCount)
	for i := range subjectCount {
		subject := graph.CreateIRINode(fmt.Sprintf("subject-%d", i)).(*ibNode)
		object := graph.CreateIRINode(fmt.Sprintf("object-%d", i)).(*ibNode)
		subject.AddStatement(predicate, object)
		object.AddStatement(predicate, Int(i))
		subjects[i*2] = subject
		subjects[i*2+1] = object
		objects[i] = object
	}
	return triplexModeBenchmarkGraph{
		stage:     st,
		graph:     graph,
		predicate: predicate,
		subjects:  subjects,
		objects:   objects,
	}
}

// BenchmarkTriplexModeBuild measures constructing authoritative Statements,
// including the derived indexes selected by each mode. Each requested graph
// size includes equal numbers of IBNode-Object and Literal-Object Statements.
func BenchmarkTriplexModeBuild(b *testing.B) {
	for _, size := range triplexModeBenchmarkSizes {
		for _, tt := range triplexModeBenchmarks {
			b.Run(size.name+"/"+tt.name, func(b *testing.B) {
				b.ReportAllocs()
				b.ReportMetric(float64(size.count), "statements/op")
				for range b.N {
					data := newTriplexModeBenchmarkGraph(tt.mode, size.count)
					data.stage.Close()
				}
			})
		}
	}
}

// BenchmarkTriplexModeStorageFootprint reports active Triplex count and the
// allocated capacity of the Triplex and Triplex-kind backing slices. The custom
// byte metric intentionally excludes IBNodes and other Stage data shared by all
// modes; B/op continues to report all allocations made while building the graph.
func BenchmarkTriplexModeStorageFootprint(b *testing.B) {
	for _, size := range triplexModeBenchmarkSizes {
		for _, tt := range triplexModeBenchmarks {
			b.Run(size.name+"/"+tt.name, func(b *testing.B) {
				b.ReportAllocs()
				var activeTriplexes int
				var storageBytes uintptr
				for range b.N {
					data := newTriplexModeBenchmarkGraph(tt.mode, size.count)
					activeTriplexes = 0
					for _, tx := range data.graph.triplexStorage {
						if tx.p != nil {
							activeTriplexes++
						}
					}
					storageBytes = uintptr(cap(data.graph.triplexStorage))*unsafe.Sizeof(triplex{}) +
						uintptr(cap(data.graph.triplexKinds))*unsafe.Sizeof(uint(0))
					data.stage.Close()
				}
				b.ReportMetric(float64(activeTriplexes), "active-triplexes/graph")
				b.ReportMetric(float64(storageBytes), "triplex-storage-bytes/graph")
			})
		}
	}
}

// BenchmarkTriplexModeForwardTraversal reads the Object of every Subject.
// Forward traversal is supported by every TriplexMode.
func BenchmarkTriplexModeForwardTraversal(b *testing.B) {
	for _, size := range triplexModeBenchmarkSizes {
		for _, tt := range triplexModeBenchmarks {
			b.Run(size.name+"/"+tt.name, func(b *testing.B) {
				data := newTriplexModeBenchmarkGraph(tt.mode, size.count)
				defer data.stage.Close()
				b.ReportAllocs()
				b.ResetTimer()
				for range b.N {
					count := 0
					for _, subject := range data.subjects {
						count += len(subject.GetObjects(data.predicate))
					}
					triplexModeBenchmarkSink = count
				}
			})
		}
	}
}

// newTriplexModeBenchmarkHotspot creates many Statements that share one
// Predicate and one Object. It isolates reverse-index traversal from the cost
// of visiting unrelated nodes.
func newTriplexModeBenchmarkHotspot(mode TriplexMode, statementCount int) triplexModeBenchmarkGraph {
	st := OpenStage(mode).(*stage)
	graph := st.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000058")).(*namedGraph)
	predicate := graph.CreateIRINode("predicate").(*ibNode)
	object := graph.CreateIRINode("shared-object").(*ibNode)
	subjects := make([]*ibNode, statementCount)
	for i := range statementCount {
		subject := graph.CreateIRINode(fmt.Sprintf("subject-%d", i)).(*ibNode)
		subject.AddStatement(predicate, object)
		subjects[i] = subject
	}
	return triplexModeBenchmarkGraph{
		stage: st, graph: graph, predicate: predicate, subjects: subjects, objects: []*ibNode{object},
	}
}

// BenchmarkTriplexModeInverseTraversal visits Statements through their shared
// Object. SubjectTriplexMode is omitted because it deliberately has no Object
// index and therefore does not support this operation.
func BenchmarkTriplexModeInverseTraversal(b *testing.B) {
	modes := triplexModeBenchmarks[:2]
	for _, size := range triplexModeBenchmarkSizes {
		for _, tt := range modes {
			b.Run(size.name+"/"+tt.name, func(b *testing.B) {
				data := newTriplexModeBenchmarkHotspot(tt.mode, size.count)
				defer data.stage.Close()
				b.ReportAllocs()
				b.ResetTimer()
				for range b.N {
					count := 0
					_ = data.objects[0].ForAll(func(_ int, _, _ IBNode, _ Term) error {
						count++
						return nil
					})
					triplexModeBenchmarkSink = count
				}
			})
		}
	}
}

// BenchmarkTriplexModePredicateTraversal visits Statements through their
// shared Predicate. Only DefaultTriplexMode maintains the Predicate index.
func BenchmarkTriplexModePredicateTraversal(b *testing.B) {
	for _, size := range triplexModeBenchmarkSizes {
		b.Run(size.name+"/Default", func(b *testing.B) {
			data := newTriplexModeBenchmarkHotspot(DefaultTriplexMode, size.count)
			defer data.stage.Close()
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				count := 0
				_ = data.predicate.ForAll(func(_ int, _, _ IBNode, _ Term) error {
					count++
					return nil
				})
				triplexModeBenchmarkSink = count
			}
		})
	}
}

// BenchmarkTriplexModeDeleteByGraphSize deletes 500 Object nodes
// from increasingly large graphs. Overall ns/op and B/op include graph
// construction so benchmark calibration remains bounded.
func BenchmarkTriplexModeDeleteByGraphSize(b *testing.B) {
	for _, size := range triplexModeBenchmarkSizes {
		for _, tt := range triplexModeBenchmarks {
			b.Run(size.name+"/"+tt.name, func(b *testing.B) {
				b.ReportAllocs()
				for range b.N {
					data := newTriplexModeBenchmarkGraph(tt.mode, size.count)
					for _, target := range data.objects[:triplexModeBenchmarkDeleteSampleCount] {
						target.Delete()
					}
					data.stage.Close()
				}
			})
		}
	}
}

// BenchmarkTriplexModeDeleteMany deletes 1,000 Object nodes individually from
// a graph containing 2,000 Statements. It is a bounded multi-delete pressure
// test rather than a graph-size scaling test.
func BenchmarkTriplexModeDeleteMany(b *testing.B) {
	for _, tt := range triplexModeBenchmarks {
		b.Run(tt.name, func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				data := newTriplexModeBenchmarkGraph(tt.mode, triplexModeBenchmarkDeleteCount*2)
				for _, target := range data.objects[:triplexModeBenchmarkDeleteCount] {
					target.Delete()
				}
				data.stage.Close()
			}
		})
	}
}

// BenchmarkTriplexModeAddStatements compares repeated AddStatement calls with
// one AddStatements call. The standard metrics include fixture construction,
// which keeps automatic benchmark calibration bounded and makes this an
// end-to-end API comparison.
func BenchmarkTriplexModeAddStatements(b *testing.B) {
	for _, tt := range triplexModeBenchmarks {
		for _, bulk := range []bool{false, true} {
			operation := "AddStatement"
			if bulk {
				operation = "AddStatements"
			}
			b.Run(tt.name+"/"+operation, func(b *testing.B) {
				b.ReportAllocs()
				for range b.N {
					st := OpenStage(tt.mode).(*stage)
					graph := st.CreateNamedGraph(
						IRI("urn:uuid:15550000-0000-0000-0000-000000000059"),
					).(*namedGraph)
					subject := graph.CreateIRINode("subject").(*ibNode)
					predicate := graph.CreateIRINode("predicate").(*ibNode)
					objects := make([]Term, triplexModeBenchmarkAPIStatementCount)
					for i := range objects {
						objects[i] = graph.CreateIRINode(fmt.Sprintf("object-%d", i))
					}

					if bulk {
						if err := subject.AddStatements(predicate, objects); err != nil {
							b.Fatal(err)
						}
					} else {
						for _, object := range objects {
							subject.AddStatement(predicate, object)
						}
					}
					st.Close()
				}
			})
		}
	}
}

func newTriplexModeReadFixtures(b *testing.B) (rdfData, sstData []byte) {
	b.Helper()
	data := newTriplexModeBenchmarkGraph(DefaultTriplexMode, triplexModeBenchmarkAPIStatementCount)
	defer data.stage.Close()

	var rdfBuffer bytes.Buffer
	if err := data.graph.RdfWrite(&rdfBuffer, RdfFormatTurtle); err != nil {
		b.Fatal(err)
	}
	var sstBuffer bytes.Buffer
	if err := data.graph.SstWrite(&sstBuffer); err != nil {
		b.Fatal(err)
	}
	return rdfBuffer.Bytes(), sstBuffer.Bytes()
}

// BenchmarkTriplexModeRead measures construction of each mode through the two
// public readers. The same serialized graph is supplied to every mode.
func BenchmarkTriplexModeRead(b *testing.B) {
	rdfData, sstData := newTriplexModeReadFixtures(b)
	formats := []struct {
		name string
		data []byte
		rdf  bool
	}{
		{"RDF", rdfData, true},
		{"SST", sstData, false},
	}
	for _, format := range formats {
		for _, tt := range triplexModeBenchmarks {
			b.Run(format.name+"/"+tt.name, func(b *testing.B) {
				b.ReportAllocs()
				b.ReportMetric(triplexModeBenchmarkAPIStatementCount, "statements/op")
				for range b.N {
					reader := bufio.NewReader(bytes.NewReader(format.data))
					if format.rdf {
						st, err := RdfRead(reader, RdfFormatTurtle, StrictHandler, tt.mode)
						if err != nil {
							b.Fatal(err)
						}
						st.Close()
					} else {
						graph, err := SstRead(reader, tt.mode)
						if err != nil {
							b.Fatal(err)
						}
						graph.Stage().Close()
					}
				}
			})
		}
	}
}

// BenchmarkTriplexModeMoveAndMerge measures the end-to-end cost of constructing
// a source graph and normalizing it into a Stage with a different index mode.
// Both Stages are recreated for each iteration because MoveAndMerge consumes
// the source graph.
func BenchmarkTriplexModeMoveAndMerge(b *testing.B) {
	conversions := []struct {
		name     string
		fromMode TriplexMode
		toMode   TriplexMode
	}{
		{"SubjectToDefault", SubjectTriplexMode, DefaultTriplexMode},
		{"DefaultToSubject", DefaultTriplexMode, SubjectTriplexMode},
		{"SubjectObjectToDefault", SubjectObjectTriplexMode, DefaultTriplexMode},
	}
	for _, conversion := range conversions {
		b.Run(conversion.name, func(b *testing.B) {
			b.ReportAllocs()
			b.ReportMetric(triplexModeBenchmarkAPIStatementCount, "statements/op")
			for range b.N {
				from := newTriplexModeBenchmarkGraph(
					conversion.fromMode,
					triplexModeBenchmarkAPIStatementCount,
				)
				to := OpenStage(conversion.toMode).(*stage)
				if _, err := to.MoveAndMerge(context.Background(), from.stage); err != nil {
					b.Fatal(err)
				}
				to.Close()
				from.stage.Close()
			}
		})
	}
}
