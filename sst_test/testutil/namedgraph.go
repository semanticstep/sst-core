// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package testutil

import (
	"bufio"
	"bytes"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/stretchr/testify/require"
)

// AssertNamedGraphSstRoundTrip compares every persisted Triple, Blank Node
// relationship, and Collection member after reading. It also checks graph
// statistics, SST bytes, and revision hashes across repeated read/write cycles.
func AssertNamedGraphSstRoundTrip(t *testing.T, original sst.NamedGraph, modes ...sst.TriplexMode) sst.NamedGraph {
	t.Helper()
	mode := sst.DefaultTriplexMode
	if len(modes) > 0 {
		mode = modes[0]
	}

	var firstWrite bytes.Buffer
	require.NoError(t, original.SstWrite(&firstWrite))

	loaded, err := sst.SstRead(bufio.NewReader(bytes.NewReader(firstWrite.Bytes())), mode)
	require.NoError(t, err)
	t.Cleanup(loaded.Stage().Close)
	require.NoError(t, CompareNamedGraphs(original, loaded))

	want := original.Info()
	got := loaded.Info()
	require.Equal(t, want.Iri, got.Iri)
	require.Equal(t, want.Id, got.Id)
	require.Equal(t, want.IsReferenced, got.IsReferenced)
	require.Equal(t, want.IsEmpty, got.IsEmpty)
	require.Equal(t, want.NumberOfIRINodes, got.NumberOfIRINodes)
	require.Equal(t, want.NumberOfBlankNodes, got.NumberOfBlankNodes)
	require.Equal(t, want.NumberOfTermCollections, got.NumberOfTermCollections)
	require.Equal(t, want.NumberOfDirectImportedGraphs, got.NumberOfDirectImportedGraphs)
	require.Equal(t, want.NumberOfAllImportedGraphs, got.NumberOfAllImportedGraphs)
	require.Equal(t, want.NumberOfSubjectTriples, got.NumberOfSubjectTriples)
	require.Equal(t, want.NumberOfTermCollectionTriples, got.NumberOfTermCollectionTriples)

	var normalizedWrite bytes.Buffer
	require.NoError(t, loaded.SstWrite(&normalizedWrite))
	require.Equal(t, firstWrite.Bytes(), normalizedWrite.Bytes(), "SST bytes must be stable after the first read")
	normalized, err := sst.SstRead(bufio.NewReader(bytes.NewReader(normalizedWrite.Bytes())), mode)
	require.NoError(t, err)
	t.Cleanup(normalized.Stage().Close)

	var stableWrite bytes.Buffer
	require.NoError(t, normalized.SstWrite(&stableWrite))
	require.Equal(t, normalizedWrite.Bytes(), stableWrite.Bytes(), "normalized SST bytes must be stable")
	stable, err := sst.SstRead(bufio.NewReader(bytes.NewReader(stableWrite.Bytes())), mode)
	require.NoError(t, err)
	t.Cleanup(stable.Stage().Close)
	require.Equal(t, normalized.Info().NamedGraphRevision, stable.Info().NamedGraphRevision)
	require.Equal(t, normalized.Info().DatasetRevision, stable.Info().DatasetRevision)

	return loaded
}
