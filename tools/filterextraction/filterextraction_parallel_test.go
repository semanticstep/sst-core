// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package filterextraction

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"runtime"
	"sort"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/step/p21"
	"github.com/semanticstep/sst-core/vocabularies/rdf"
	"github.com/stretchr/testify/require"
)

// TestSplitChunking splits once with every parallel pass cut into a chunk per CPU, of which there are
// at least four for -race to check, and every consuming context read in one batch, and once with
// nothing in parallel at all; both must give NamedGraphs of the same shape.
func TestSplitChunking(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(max(4, runtime.GOMAXPROCS(0))))
	for _, path := range []string{
		"testdata/flat-two-parts-214.stp",
		"testdata/shared-solid-214.stp",
		"../../step/p21/testdata/assembly-placed-component-214.stp",
		"../../step/p21/testdata/as1-ec-214.stp",
	} {
		t.Run(path, func(t *testing.T) {
			require.Equal(t, splitShape(t, path, 1<<30, 1), splitShape(t, path, 1, 1<<30))
		})
	}
}

// splitShape splits path with the given minChunk and contextBatch and lists each NamedGraph's node,
// Triple and import counts and how many nodes it holds of each rdf:type, since node fragments differ
// between imports.
func splitShape(t *testing.T, path string, chunk, batch int) []string {
	t.Helper()
	defer func(previousChunk, previousBatch int) { minChunk, contextBatch = previousChunk, previousBatch }(minChunk, contextBatch)
	minChunk, contextBatch = chunk, batch

	file, err := os.Open(path)
	require.NoError(t, err)
	defer file.Close()
	graph, err := p21.Import(bufio.NewReader(file), log.New(io.Discard, "", 0))
	require.NoError(t, err)
	defer graph.Stage().Close()

	usages, err := CollectNodeAsPredicateUsages(graph)
	require.NoError(t, err)
	groups, err := SearchRootNodes(graph)
	require.NoError(t, err)
	require.NoError(t, ExtractImportedGraphs(graph, groups, usages))

	var shapes []string
	for _, ng := range graph.Stage().NamedGraphs() {
		var nodes, triples int
		types := map[string]int{}
		require.NoError(t, ng.ForAllIBNodes(func(n sst.IBNode) error {
			nodes++
			return n.ForAll(func(_ int, s, p sst.IBNode, o sst.Term) error {
				if s != n {
					return nil
				}
				triples++
				if typ, ok := o.(sst.IBNode); ok && p.Is(rdf.Type) {
					types[string(typ.IRI())]++
				}
				return nil
			})
		}))
		shapes = append(shapes, fmt.Sprintf("%d nodes, %d triples, %d imports, types %v",
			nodes, triples, len(ng.DirectImports()), types))
	}
	sort.Strings(shapes)
	return shapes
}

func TestInParallelReturnsLowestFailure(t *testing.T) {
	failure := errors.New("chunk 1")
	work := func(failing ...int) func(chunk, _, _ int) error {
		return func(chunk, _, _ int) error {
			switch {
			case chunk == failing[0]:
				return failure
			case chunk == failing[1]:
				panic(sst.ErrDuplicateTriplex)
			}
			return nil
		}
	}
	require.Same(t, failure, inParallel(4, 4, work(1, 2)))

	for _, chunks := range []int{4, 1} {
		func() {
			defer func() {
				p, ok := recover().(workerPanic)
				require.True(t, ok, "%d chunks", chunks)
				require.ErrorIs(t, p, sst.ErrDuplicateTriplex)
				require.Contains(t, p.Error(), "TestInParallelReturnsLowestFailure")
			}()
			_ = inParallel(4, chunks, work(3, chunks/2))
			t.Fatalf("the panic of chunk %d was not raised again", chunks/2)
		}()
	}
}
