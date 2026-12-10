// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package repositorymigrate

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/stretchr/testify/require"
	"go.etcd.io/bbolt"
)

func legacyUpgradeFallbackFixture(t *testing.T) string {
	t.Helper()
	dir := createLocalUpgradeTestRepository(t)
	repo, err := OpenLocalUpgradeRepository(dir)
	require.NoError(t, err)
	dataset, err := repo.Dataset(context.Background(), sst.IRI("urn:uuid:50000000-0000-4000-8000-000000001624"))
	require.NoError(t, err)
	stage, err := dataset.CheckoutBranch(context.Background(), sst.DefaultBranch, sst.DefaultTriplexMode)
	require.NoError(t, err)
	graph := stage.NamedGraph(dataset.IRI())
	graph.GetIRINodeByFragment("n").AddStatement(graph.CreateIRINode("q"), sst.String("latest value"))
	_, _, err = stage.Commit(context.Background(), "second historical Commit", sst.DefaultBranch)
	require.NoError(t, err)
	stage.Close()
	require.NoError(t, repo.Close())
	db, err := bbolt.Open(filepath.Join(dir, bboltFileName), 0o600, nil)
	require.NoError(t, err)
	require.NoError(t, db.Update(func(tx *bbolt.Tx) error {
		legacy, err := tx.CreateBucket([]byte("dl"))
		if err != nil {
			return err
		}
		return legacy.Put([]byte("history"), []byte("legacy log schema"))
	}))
	require.NoError(t, db.Close())
	return dir
}

func TestUpgradeSnapshotFallbackRecognizesLegacyCreatingCommit(t *testing.T) {
	dir := createLocalUpgradeTestRepository(t)
	db, err := bbolt.Open(filepath.Join(dir, bboltFileName), 0o600, nil)
	require.NoError(t, err)
	require.NoError(t, db.Update(func(tx *bbolt.Tx) error {
		commit, _ := tx.Bucket(keyCommits).Cursor().First()
		return tx.Bucket(keyCommits).Bucket(commit).ForEach(func(key, value []byte) error {
			if len(key) == 17 && key[0] == 0 && len(value) >= 32 {
				return tx.Bucket(keyDatasetRevisions).Bucket(value[:32]).Put([]byte{2}, commit)
			}
			return nil
		})
	}))
	require.NoError(t, db.Close())
	before, err := os.ReadFile(filepath.Join(dir, bboltFileName))
	require.NoError(t, err)
	var out bytes.Buffer
	require.NoError(t, Run(context.Background(), []string{"upgrade", "plan", "--local", dir}, &out, &out))
	var plan SnapshotUpgradePlan
	require.NoError(t, json.Unmarshal(out.Bytes(), &plan))
	require.Equal(t, "snapshot", plan.Strategy)
	require.Contains(t, plan.Reason, "0x02")
	destination := filepath.Join(t.TempDir(), "upgraded")
	out.Reset()
	require.NoError(t, Run(context.Background(), []string{"upgrade", "start", "--local", dir, "--allow-snapshot", "--destination", destination}, &out, &out))
	require.Contains(t, out.String(), "Snapshot migration completed successfully")
	after, err := os.ReadFile(filepath.Join(dir, bboltFileName))
	require.NoError(t, err)
	require.Equal(t, before, after)
}

func TestUpgradeSnapshotFallbackRequiresConsentAndPreservesSource(t *testing.T) {
	dir := legacyUpgradeFallbackFixture(t)
	before, err := os.ReadFile(filepath.Join(dir, bboltFileName))
	require.NoError(t, err)
	destination := filepath.Join(t.TempDir(), "upgraded")
	var stdout, stderr bytes.Buffer
	require.NoError(t, Run(context.Background(), []string{"upgrade", "plan", "--local", dir}, &stdout, &stderr))
	var plan SnapshotUpgradePlan
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &plan))
	require.Equal(t, "snapshot", plan.Strategy)
	require.True(t, plan.RequiresConfirmation)
	require.Equal(t, 1, plan.Datasets)
	require.Contains(t, plan.Losses, "Commit history")
	require.Contains(t, plan.Losses, "Documents")
	stdout.Reset()
	err = Run(context.Background(), []string{"upgrade", "start", "--local", dir}, &stdout, &stderr)
	require.ErrorIs(t, err, sst.ErrRepositoryUpgradeHistoryUnsupported)
	require.ErrorContains(t, err, "--allow-snapshot")
	require.NoDirExists(t, destination)
	after, err := os.ReadFile(filepath.Join(dir, bboltFileName))
	require.NoError(t, err)
	require.Equal(t, before, after, "pre-check and unaccepted fallback must be read-only")
	stdout.Reset()
	require.NoError(t, Run(context.Background(), []string{"upgrade", "start", "--local", dir, "--allow-snapshot", "--destination", destination}, &stdout, &stderr))
	require.Contains(t, stdout.String(), "Snapshot migration completed successfully")
	require.Contains(t, stdout.String(), "API writable:  passed")
	require.Contains(t, stderr.String(), "other Branches")
	after, err = os.ReadFile(filepath.Join(dir, bboltFileName))
	require.NoError(t, err)
	require.Equal(t, before, after, "fallback must retain the exact source database")
	report, err := sst.CheckLocalRepository(context.Background(), destination, sst.RepositoryIntegrityOptions{})
	require.NoError(t, err)
	require.True(t, report.Valid)
	require.Equal(t, 1, report.Commits, "Snapshot has one new Commit rather than the source history")
	repo, err := OpenLocalUpgradeRepository(destination)
	require.NoError(t, err)
	defer repo.Close()
	dataset, err := repo.Dataset(context.Background(), sst.IRI("urn:uuid:50000000-0000-4000-8000-000000001624"))
	require.NoError(t, err)
	stage, err := dataset.CheckoutBranch(context.Background(), sst.DefaultBranch, sst.DefaultTriplexMode)
	require.NoError(t, err)
	defer stage.Close()
	graph := stage.NamedGraph(dataset.IRI())
	require.Equal(t, sst.String("latest value"), graph.GetIRINodeByFragment("n").GetObjects(graph.GetIRINodeByFragment("q"))[0])
}

func TestUpgradeSnapshotConsentDoesNotOverrideHistorySupport(t *testing.T) {
	dir := createLocalUpgradeTestRepository(t)
	destination := filepath.Join(t.TempDir(), "unused")
	var stdout bytes.Buffer
	require.NoError(t, Run(context.Background(), []string{"upgrade", "start", "--local", dir, "--allow-snapshot", "--destination", destination}, &stdout, &stdout))
	require.Contains(t, stdout.String(), "completed")
	require.NotContains(t, stdout.String(), "Snapshot migration completed")
	require.NoDirExists(t, destination)
}

func TestUpgradeSnapshotFallbackRejectsCorruption(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		dir := createLocalUpgradeTestRepository(t)
		if legacy {
			dir = legacyUpgradeFallbackFixture(t)
		}
		db, err := bbolt.Open(filepath.Join(dir, bboltFileName), 0o600, nil)
		require.NoError(t, err)
		require.NoError(t, db.Update(func(tx *bbolt.Tx) error {
			bucket := tx.Bucket(keyNamedGraphRevisions)
			key, value := bucket.Cursor().First()
			changed := bytes.Clone(value)
			changed[len(changed)-1] ^= 1
			return bucket.Put(key, changed)
		}))
		require.NoError(t, db.Close())
		destination := filepath.Join(t.TempDir(), "must-not-exist")
		var output bytes.Buffer
		err = Run(context.Background(), []string{"upgrade", "start", "--local", dir, "--allow-snapshot", "--destination", destination}, &output, &output)
		require.Error(t, err)
		require.False(t, sst.IsRepositoryUpgradeHistoryUnsupported(err))
		require.NotContains(t, output.String(), "Snapshot migration completed")
		require.NoDirExists(t, destination)
	}
}

func TestUpgradeSnapshotFallbackValidatesOptionsAndBranch(t *testing.T) {
	dir := legacyUpgradeFallbackFixture(t)
	for _, args := range [][]string{
		{"upgrade", "start", "--local", dir, "--allow-snapshot"},
		{"upgrade", "start", "--local", dir, "--destination", filepath.Join(t.TempDir(), "new")},
		{"upgrade", "plan", "--local", dir, "--branch", "missing"},
		{"upgrade", "start", "--server", "unused:443", "--allow-snapshot", "--destination", "unused"},
	} {
		var output bytes.Buffer
		require.Error(t, Run(context.Background(), args, &output, &output))
	}
}
