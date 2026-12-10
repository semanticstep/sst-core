// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/sst_test/testutil"
	"github.com/semanticstep/sst-core/sstauth"
	"github.com/stretchr/testify/require"
	"go.etcd.io/bbolt"
)

func openIntegrityTestRemoteRepository(t *testing.T, repositoryDir string) (context.Context, sst.Repository) {
	t.Helper()
	url := testutil.ServerServe(t, repositoryDir)
	transportCredentials, err := testutil.TestTransportCreds()
	require.NoError(t, err)
	ctx := sstauth.ContextWithAuthProvider(context.Background(), testutil.TestProviderInstance)
	repository, err := sst.OpenRemoteRepository(ctx, url, transportCredentials)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, repository.Close()) })
	return ctx, repository
}

func copyIntegrityFixture(t *testing.T) string {
	t.Helper()
	destination := filepath.Join(t.TempDir(), "repository")
	require.NoError(t, os.MkdirAll(destination, 0o755))
	content, err := os.ReadFile(filepath.Join("..", "sst", "testdata", "repository_integrity_invalid", "bbolt.db"))
	require.NoError(t, err)
	databasePath := filepath.Join(destination, "bbolt.db")
	require.NoError(t, os.WriteFile(databasePath, content, 0o644))

	// The retained fixture also contains a broken Branch reference, which prevents
	// the server from rebuilding its derived search index. Repair only that
	// reference here so the remote check can report the remaining Commit tampering.
	database, err := bbolt.Open(databasePath, 0o600, nil)
	require.NoError(t, err)
	require.NoError(t, database.Update(func(tx *bbolt.Tx) error {
		commitKey, _ := tx.Bucket([]byte("c")).Cursor().First()
		commitHash := append([]byte(nil), commitKey...)
		datasets := tx.Bucket([]byte("ds"))
		return datasets.ForEach(func(datasetKey, value []byte) error {
			if value != nil {
				return nil
			}
			dataset := datasets.Bucket(datasetKey)
			var branchKeys [][]byte
			if err := dataset.ForEach(func(key, _ []byte) error {
				if len(key) > 1 && key[0] == 0 {
					branchKeys = append(branchKeys, append([]byte(nil), key...))
				}
				return nil
			}); err != nil {
				return err
			}
			for _, branchKey := range branchKeys {
				if err := dataset.Put(branchKey, commitHash); err != nil {
					return err
				}
			}
			return nil
		})
	}))
	require.NoError(t, database.Close())
	return destination
}

func TestRemoteRepositoryCheckIntegrityEmptyRepository(t *testing.T) {
	ctx, repository := openIntegrityTestRemoteRepository(t, filepath.Join(t.TempDir(), "repository"))
	report, err := repository.CheckIntegrity(ctx, sst.RepositoryIntegrityOptions{})
	require.NoError(t, err)
	require.True(t, report.Valid, "%#v", report.Issues)
	require.Empty(t, report.Issues)
	require.Zero(t, report.NamedGraphRevisions)
	require.Zero(t, report.DatasetRevisions)
	require.Zero(t, report.Commits)
	require.Zero(t, report.Datasets)
}

func TestRemoteRepositoryCheckIntegrityInvalidFixture(t *testing.T) {
	ctx, repository := openIntegrityTestRemoteRepository(t, copyIntegrityFixture(t))
	report, err := repository.CheckIntegrity(ctx, sst.RepositoryIntegrityOptions{MaxIssues: 1})
	require.NoError(t, err)
	require.False(t, report.Valid)
	require.Len(t, report.Issues, 1)
	require.Equal(t, sst.RepositoryIntegrityCodeCommitHashMismatch, report.Issues[0].Code)
	require.Equal(t, 1, report.NamedGraphRevisions)
	require.Equal(t, 1, report.DatasetRevisions)
	require.Equal(t, 1, report.Commits)
	require.Equal(t, 1, report.Datasets)
}

func TestRemoteRepositoryCheckIntegrityFull(t *testing.T) {
	ctx, repository := openIntegrityTestRemoteRepository(t, filepath.Join(t.TempDir(), "repository"))
	report, err := repository.CheckIntegrity(ctx, sst.RepositoryIntegrityOptions{Level: sst.RepositoryIntegrityFull})
	require.NoError(t, err)
	require.True(t, report.Valid, "%#v", report.Issues)
}
