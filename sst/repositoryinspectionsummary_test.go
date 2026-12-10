// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"context"
	"encoding/binary"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"go.etcd.io/bbolt"
)

func TestNamedGraphIRIHeaderBounds(t *testing.T) {
	iri := "urn:example:equipment"
	header := append([]byte("SST-1.0\x00"), binary.AppendUvarint(nil, uint64(len(iri)))...)
	valid := append(append([]byte(nil), header...), []byte(iri)...)
	require.Equal(t, iri, readInspectionNamedGraphIRI(valid))
	for _, value := range [][]byte{
		nil, []byte("invalid"), []byte("SST-1.0\x00"), header,
		valid[:len(valid)-1], append([]byte("SST-1.0\x00"), 0x80),
		append([]byte("SST-1.0\x00"), binary.AppendUvarint(nil, 1<<32)...),
		append([]byte("SST-1.0\x00\x01"), 0xff),
	} {
		require.Empty(t, readInspectionNamedGraphIRI(value))
	}
}

func TestSummaryBudgetProducesLowerBounds(t *testing.T) {
	db, err := bbolt.Open(filepath.Join(t.TempDir(), "test.db"), 0o600, nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	require.NoError(t, db.Update(func(tx *bbolt.Tx) error {
		bucket, err := tx.CreateBucket([]byte("revision"))
		if err != nil {
			return err
		}
		for _, prefix := range []byte{0, 1} {
			key := make([]byte, 17)
			key[0] = prefix
			if err := bucket.Put(key, make([]byte, 32)); err != nil {
				return err
			}
		}
		return nil
	}))
	require.NoError(t, db.View(func(tx *bbolt.Tx) error {
		budget := 1
		summary := readInspectionSummary(context.Background(), "dsr", nil, tx.Bucket([]byte("revision")), &budget)
		require.EqualValues(t, 1, summary.DirectImportCount)
		require.False(t, summary.CountsComplete)
		require.True(t, summary.Truncated)
		require.Zero(t, budget)
		budget = inspectionSummaryPageBudget
		summary = readInspectionSummary(context.Background(), "dsr", nil, tx.Bucket([]byte("revision")), &budget)
		require.True(t, summary.CountsComplete)
		require.EqualValues(t, 1, summary.NamedGraphIndexCount)
		return nil
	}))
}
