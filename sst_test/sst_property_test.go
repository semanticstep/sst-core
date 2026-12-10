// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst_test

import (
	"bufio"
	"bytes"
	"fmt"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/sst_test/testutil"
	_ "github.com/semanticstep/sst-core/vocabularies/dict"
	"github.com/stretchr/testify/require"
)

const randomNamedGraphSeedCount = 32

func graphSnapshot(t *testing.T, graph sst.NamedGraph, modes ...sst.TriplexMode) []byte {
	t.Helper()
	testutil.AssertNamedGraphSstRoundTrip(t, graph, modes...)
	var snapshot bytes.Buffer
	require.NoError(t, graph.SstWrite(&snapshot))
	return snapshot.Bytes()
}

func assertRandomDiffDirection(t *testing.T, base, target, diff []byte, forward bool, mode sst.TriplexMode) {
	t.Helper()
	graph, rows, err := sst.SstDiffRead(
		mode,
		bufio.NewReader(bytes.NewReader(base)),
		bufio.NewReader(bytes.NewReader(diff)),
		forward,
		true,
	)
	require.NoError(t, err)
	require.NotEmpty(t, rows)
	defer graph.Stage().Close()

	var reconstructed bytes.Buffer
	require.NoError(t, graph.SstWrite(&reconstructed))
	require.Equal(t, target, reconstructed.Bytes())
}

// TestRandomNamedGraphSstRoundTrip checks rich reproducible graphs across many
// seeds. A failing subtest name contains the seed required for reproduction.
func TestRandomNamedGraphSstRoundTrip(t *testing.T) {
	for seed := int64(1); seed <= randomNamedGraphSeedCount; seed++ {
		t.Run(fmt.Sprintf("seed-%d", seed), func(t *testing.T) {
			graphSnapshot(t, testutil.RandomNamedGraph(t, seed, int(seed%2)))
		})
	}
}

func TestRandomNamedGraphSizeAndTriplexModeMatrix(t *testing.T) {
	for _, size := range []int{0, 1, 64, 200} {
		for _, mode := range []sst.TriplexMode{
			sst.DefaultTriplexMode,
			sst.SubjectObjectTriplexMode,
			sst.SubjectTriplexMode,
		} {
			t.Run(fmt.Sprintf("size-%d-mode-%d", size, mode), func(t *testing.T) {
				graph := testutil.RandomNamedGraphWithSizeAndMode(t, 47, 0, size, mode)
				testutil.AssertNamedGraphSstRoundTrip(t, graph, mode)
			})
		}
	}
}

// TestRandomNamedGraphDiffRoundTrip checks forward and reverse reconstruction
// for reproducible pairs containing all structures produced by RandomNamedGraph.
func TestRandomNamedGraphDiffRoundTrip(t *testing.T) {
	for seed := int64(1); seed <= randomNamedGraphSeedCount; seed++ {
		t.Run(fmt.Sprintf("seed-%d", seed), func(t *testing.T) {
			from := graphSnapshot(t, testutil.RandomNamedGraph(t, seed, 0))
			to := graphSnapshot(t, testutil.RandomNamedGraph(t, seed, 1))

			var diff bytes.Buffer
			rows, err := sst.SstDiffWrite(
				bufio.NewReader(bytes.NewReader(from)),
				bufio.NewReader(bytes.NewReader(to)),
				&diff,
				true,
			)
			require.NoError(t, err)
			require.NotEmpty(t, rows)

			assertRandomDiffDirection(t, from, to, diff.Bytes(), true, sst.DefaultTriplexMode)
			assertRandomDiffDirection(t, to, from, diff.Bytes(), false, sst.DefaultTriplexMode)
		})
	}
}

func TestRandomNamedGraphDiffSizeAndModeMatrix(t *testing.T) {
	for _, size := range []int{64, 200} {
		for _, mode := range []sst.TriplexMode{
			sst.DefaultTriplexMode,
			sst.SubjectObjectTriplexMode,
		} {
			t.Run(fmt.Sprintf("size-%d-mode-%d", size, mode), func(t *testing.T) {
				from := graphSnapshot(t, testutil.RandomNamedGraphWithSizeAndMode(t, 47, 0, size, mode), mode)
				to := graphSnapshot(t, testutil.RandomNamedGraphWithSizeAndMode(t, 47, 1, size, mode), mode)
				var diff bytes.Buffer
				_, err := sst.SstDiffWrite(
					bufio.NewReader(bytes.NewReader(from)),
					bufio.NewReader(bytes.NewReader(to)),
					&diff, false,
				)
				require.NoError(t, err)
				assertRandomDiffDirection(t, from, to, diff.Bytes(), true, mode)
				assertRandomDiffDirection(t, to, from, diff.Bytes(), false, mode)
			})
		}
	}
}
