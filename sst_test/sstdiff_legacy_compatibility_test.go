// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst_test

import (
	"bytes"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/stretchr/testify/require"
)

// Keep the pre-migration output contract frozen while the new API evolves.
func TestDeprecatedDiffPreservesCollectionDisplay(t *testing.T) {
	from := collectionDiffFile(t, []string{"A", "B"}, false)
	to := collectionDiffFile(t, []string{"B", "A"}, false)
	var legacy, current bytes.Buffer
	oldRows, err := sst.SstWriteDiff(diffTestReader(from), diffTestReader(to), &legacy, true)
	require.NoError(t, err)
	// These are the original API's rows, including its historical sorted display.
	require.Equal(t, []sst.DiffTriple{
		{Flag: sst.TripleEqual, Sub: ":Owner", Pred: "lci:contains", Obj: "_:b0"},
		{Flag: sst.TripleRemoved, Sub: "_:b0", Pred: "<TermCollection>", Obj: "( :A :B )"},
		{Flag: sst.TripleAdded, Obj: "( :A :B )"},
	}, oldRows)
	newRows, err := sst.SstDiffWrite(diffTestReader(from), diffTestReader(to), &current, true)
	require.NoError(t, err)
	require.Equal(t, []sst.DiffTriple{
		{Flag: sst.TripleRemoved, Sub: ":Owner", Pred: "lci:contains", Obj: "( :A :B )"},
		{Flag: sst.TripleAdded, Obj: "( :B :A )"},
	}, newRows)
	require.False(t, bytes.HasPrefix(legacy.Bytes(), []byte("SST-DIFF")))
	require.True(t, bytes.HasPrefix(current.Bytes(), []byte("SST-DIFF-1.0\x00")))
	g, err := sst.SstReadDiff(sst.DefaultTriplexMode, diffTestReader(from), diffTestReader(legacy.Bytes()))
	require.NoError(t, err)
	defer g.Stage().Close()
	var result bytes.Buffer
	require.NoError(t, g.SstWrite(&result))
	require.Equal(t, to, result.Bytes())
}

func TestCurrentReaderRejectsLegacyDiff(t *testing.T) {
	from := collectionDiffFile(t, []string{"A", "B"}, false)
	to := collectionDiffFile(t, []string{"B", "A"}, false)
	var legacy bytes.Buffer
	_, err := sst.SstWriteDiff(diffTestReader(from), diffTestReader(to), &legacy, false)
	require.NoError(t, err)
	for _, forward := range []bool{true, false} {
		base := from
		if !forward {
			base = to
		}
		graph, rows, err := sst.SstDiffRead(sst.DefaultTriplexMode, diffTestReader(base), diffTestReader(legacy.Bytes()), forward, true)
		require.ErrorIs(t, err, sst.ErrInvalidDiff)
		require.Nil(t, graph)
		require.Nil(t, rows)
	}
}
