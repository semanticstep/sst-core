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

func TestCommitOrderPaginationAndInvalidation(t *testing.T) {
	db, err := bbolt.Open(filepath.Join(t.TempDir(), "test.db"), 0o600, nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	author := func(seconds uint64) []byte {
		value := append([]byte("alice@example.com"), make([]byte, 8)...)
		binary.BigEndian.PutUint64(value[len(value)-8:], seconds)
		return value
	}
	require.NoError(t, db.Update(func(tx *bbolt.Tx) error {
		root, err := tx.CreateBucket([]byte("c"))
		if err != nil {
			return err
		}
		for name, seconds := range map[string]uint64{"a": 100, "b": 300, "c": 300, "d": 0} {
			bucket, err := root.CreateBucket([]byte(name))
			if err != nil {
				return err
			}
			if name != "d" {
				if err := bucket.Put([]byte("author"), author(seconds)); err != nil {
					return err
				}
			}
		}
		return nil
	}))
	var cache inspectionCommitOrder
	read := func(after []byte) []string {
		var keys []string
		require.NoError(t, db.View(func(tx *bbolt.Tx) error {
			entries, err := cache.after(context.Background(), tx.Bucket([]byte("c")), after)
			require.NoError(t, err)
			for _, entry := range entries {
				keys = append(keys, string(entry.key))
			}
			return nil
		}))
		return keys
	}
	require.Equal(t, []string{"b", "c", "a", "d"}, read(nil))
	require.Equal(t, []string{"c", "a", "d"}, read([]byte("b")))
	require.Empty(t, read([]byte("d")))
	require.NoError(t, db.Update(func(tx *bbolt.Tx) error {
		return tx.Bucket([]byte("c")).Bucket([]byte("a")).Put([]byte("author"), author(400))
	}))
	require.Equal(t, []string{"a", "b", "c", "d"}, read(nil))
	cache.reset()
	require.Nil(t, cache.entries)
}
