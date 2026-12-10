// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.etcd.io/bbolt"
)

func TestCalculateBleveIndexSizeDuringFileRemoval(t *testing.T) {
	dir := t.TempDir()
	indexDir := filepath.Join(dir, indexBleveDir)
	require.NoError(t, os.Mkdir(indexDir, 0o700))
	parkedDir := filepath.Join(dir, "obsolete-segments")
	require.NoError(t, os.Mkdir(parkedDir, 0o700))
	stable := []byte("retained index data")
	require.NoError(t, os.WriteFile(filepath.Join(indexDir, "stable"), stable, 0o600))
	paths := make([]string, 16)
	for i := range paths {
		paths[i] = filepath.Join(indexDir, fmt.Sprintf("segment-%03d", i))
		require.NoError(t, os.WriteFile(paths[i], []byte{0}, 0o600))
	}

	done, result := make(chan struct{}), make(chan error, 1)
	go func() {
		for {
			for _, path := range paths {
				select {
				case <-done:
					result <- nil
					return
				default:
				}
				// Moving a segment out of the directory avoids Windows delete-pending
				// handles while exposing the same missing path to the size walk.
				parkedPath := filepath.Join(parkedDir, filepath.Base(path))
				if err := os.Rename(path, parkedPath); err != nil {
					result <- err
					return
				}
				if err := os.Rename(parkedPath, path); err != nil {
					result <- err
					return
				}
			}
		}
	}()
	t.Cleanup(func() {
		close(done)
		require.NoError(t, <-result)
	})

	for range 40 {
		size, err := calculateBleveIndexSize(dir)
		require.NoError(t, err)
		require.GreaterOrEqual(t, size, int64(len(stable)))
	}
}

func TestCalculateBleveIndexSizeMissingIndex(t *testing.T) {
	_, err := calculateBleveIndexSize(t.TempDir())
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestRepositoryTimestamps(t *testing.T) {
	path := filepath.Join(t.TempDir(), "repository.db")
	db, err := bbolt.Open(path, 0o600, nil)
	require.NoError(t, err)
	defer db.Close()
	require.NoError(t, writeInitialLogEntry(db, "Test User", "test@semanticstep.net"))

	modifiedAt := time.Date(2026, time.November, 12, 10, 30, 0, 0, time.UTC)
	require.NoError(t, os.Chtimes(path, modifiedAt, modifiedAt))
	createdAt, updatedAt, err := repositoryTimestamps(db)
	require.NoError(t, err)
	require.Equal(t, modifiedAt.Format(time.RFC3339), updatedAt)

	created, err := time.Parse(time.RFC3339, createdAt)
	require.NoError(t, err)
	require.WithinDuration(t, time.Now().UTC(), created, 5*time.Second)

	require.NoError(t, db.Update(func(tx *bbolt.Tx) error {
		return tx.Bucket([]byte("log")).Bucket(make([]byte, 8)).Put([]byte("type"), []byte("admin"))
	}))
	legacyCreatedAt, _, err := repositoryTimestamps(db)
	require.NoError(t, err)
	require.Equal(t, createdAt, legacyCreatedAt)

	require.NoError(t, db.Update(func(tx *bbolt.Tx) error {
		logs := tx.Bucket([]byte("log"))
		if err := logs.Bucket(make([]byte, 8)).Put([]byte("timestamp"), nil); err != nil {
			return err
		}
		entry, err := logs.CreateBucket([]byte{0, 0, 0, 0, 0, 0, 0, 1})
		if err != nil {
			return err
		}
		return entry.Put([]byte("timestamp"), []byte("2024-01-02T03:04:05Z"))
	}))
	fallbackCreatedAt, _, err := repositoryTimestamps(db)
	require.NoError(t, err)
	require.Equal(t, "2024-01-02T03:04:05Z", fallbackCreatedAt)
}
