// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package filterextraction

import (
	"bufio"
	"io"
	"log"
	"os"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/step/p21"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A sub-assembly's occurrences defined by two designs of one Part's version leave that Part's
// designs within their reach, rather than in the Dataset graph, which imports the sub-assembly.
func TestExtractImportedGraphs_PartUsedThroughItsDesigns(t *testing.T) {
	graph, err := splitDesigns(t, "testdata/shared-version-designs-214.stp")
	require.NoError(t, err)
	assertDesignsExtracted(t, graph, "D1", "D2")
}

// The release reaches down: a released Part's design using both designs of another releases that one too.
func TestExtractImportedGraphs_PartUsedThroughItsDesignsTwoLevelsDown(t *testing.T) {
	graph, err := splitDesigns(t, "testdata/nested-designs-214.stp")
	require.NoError(t, err)
	assertDesignsExtracted(t, graph, "D1", "D2", "E1", "E2")
}

func splitDesigns(t *testing.T, path string) (sst.NamedGraph, error) {
	t.Helper()
	file, err := os.Open(path)
	require.NoError(t, err)
	defer file.Close()
	graph, err := p21.Import(bufio.NewReader(file), log.New(io.Discard, "", 0))
	require.NoError(t, err)
	t.Cleanup(graph.Stage().Close)
	usages, err := CollectNodeAsPredicateUsages(graph)
	require.NoError(t, err)
	groups, err := SearchRootNodes(graph)
	require.NoError(t, err)
	return graph, ExtractImportedGraphs(graph, groups, usages)
}

func assertDesignsExtracted(t *testing.T, graph sst.NamedGraph, ids ...string) {
	t.Helper()
	stage := graph.Stage()
	for _, id := range ids {
		design := nodeLabelled(t, stage, "design "+id)
		assert.NotEqual(t, graph.IRI(), design.OwningGraph().IRI(), "design %s", id)
	}
	assert.Empty(t, unreachableReferences(stage))
}

// A sub-assembly one of whose occurrences' designs uses it in turn is a cyclic assembly, though
// only designs name it.
func TestExtractImportedGraphs_CycleThroughDesigns(t *testing.T) {
	_, err := splitDesigns(t, "testdata/cyclic-designs-214.stp")
	require.ErrorIs(t, err, ErrCyclicAssembly)
	assert.EqualError(t, err, "cyclic assembly: P contains S contains P")
}
