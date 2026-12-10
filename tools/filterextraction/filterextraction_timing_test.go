// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package filterextraction

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/semanticstep/sst-core/sst"
	"github.com/stretchr/testify/require"
)

// TestStageTiming reports the wall time of each processFile stage.
// Set FE_TIMING_FILES to a comma-separated list of Turtle files to measure.
//
//	FE_TIMING_FILES=testdata/as1-ec-214_turtle19.ttl,testdata/t162.ttl go test -run TestStageTiming -v
func TestStageTiming(t *testing.T) {
	files := os.Getenv("FE_TIMING_FILES")
	if files == "" {
		t.Skip("set FE_TIMING_FILES to measure stage timings")
	}
	for path := range strings.SplitSeq(files, ",") {
		t.Run(filepath.Base(path), func(t *testing.T) {
			timeStages(t, path)
		})
	}
}

func readStage(t *testing.T, path string) (sst.Stage, sst.NamedGraph) {
	t.Helper()
	file, err := os.Open(path)
	require.NoError(t, err)
	defer file.Close()
	stage, err := sst.RdfRead(bufio.NewReader(file), sst.RdfFormatTurtle, sst.StrictHandler, sst.DefaultTriplexMode)
	require.NoError(t, err)
	graphs := stage.NamedGraphs()
	require.Len(t, graphs, 1)
	return stage, graphs[0]
}

func timeStages(t *testing.T, path string) {
	var timings []struct {
		name string
		d    time.Duration
	}
	measure := func(name string, f func() error) {
		start := time.Now()
		require.NoError(t, f(), name)
		timings = append(timings, struct {
			name string
			d    time.Duration
		}{name, time.Since(start)})
	}

	// Pass 1: time each planning sub-step of ExtractImportedGraphs step 1.
	var stage sst.Stage
	var graph sst.NamedGraph
	measure("RdfRead", func() error { stage, graph = readStage(t, path); return nil })
	nodes := 0
	_ = graph.ForAllIBNodes(func(sst.IBNode) error { nodes++; return nil })

	var usages map[sst.IBNode]map[sst.IBNode]struct{}
	var groups []nodeGroup
	measure("CollectNodeAsPredicateUsages", func() (err error) {
		usages, err = CollectNodeAsPredicateUsages(graph)
		return err
	})
	measure("SearchRootNodes", func() (err error) { groups, err = SearchRootNodes(graph); return err })
	var owners map[sst.IBNode]int
	measure("  planNodeGroups", func() (err error) { owners, err = planNodeGroups(graph, groups); return err })
	measure("  assignRelationshipOwners", func() error { return assignRelationshipOwners(graph, groups, usages, owners) })
	measure("  planGeometryDuplicates", func() error { return planGeometryDuplicates(groups, owners) })
	stage.Close()

	// Pass 2: fresh Stage, full extraction and commit.
	stage, graph = readStage(t, path)
	defer stage.Close()
	usages, err := CollectNodeAsPredicateUsages(graph)
	require.NoError(t, err)
	groups, err = SearchRootNodes(graph)
	require.NoError(t, err)
	measure("ExtractImportedGraphs (total)", func() error { return ExtractImportedGraphs(graph, groups, usages) })
	// Summarize the extracted Stage so runs of different code can be compared.
	var outNodes, outTriples int
	for _, ng := range stage.NamedGraphs() {
		require.NoError(t, ng.ForAllIBNodes(func(n sst.IBNode) error {
			outNodes++
			return n.ForAll(func(_ int, s, _ sst.IBNode, _ sst.Term) error {
				if s == n {
					outTriples++
				}
				return nil
			})
		}))
	}
	t.Logf("extracted: %d NamedGraphs, %d IBNodes, %d Triples", len(stage.NamedGraphs()), outNodes, outTriples)
	repo, err := sst.CreateLocalFlatRepository(filepath.Join(t.TempDir(), "repo"))
	require.NoError(t, err)
	defer repo.Close()
	measure("commitData", func() error { return commitData(graph, repo) })

	var total time.Duration
	for _, tm := range timings {
		if !strings.HasPrefix(tm.name, "  ") {
			total += tm.d
		}
	}
	t.Logf("%s: %d IBNodes, %d groups", filepath.Base(path), nodes, len(groups))
	for _, tm := range timings {
		t.Logf("  %-34s %12v  %5.1f%%", tm.name, tm.d.Round(time.Microsecond), 100*float64(tm.d)/float64(total))
	}
	t.Logf("  %-34s %12v", "TOTAL (excluding indented)", total.Round(time.Microsecond))
}
