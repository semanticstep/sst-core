// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.etcd.io/bbolt"
)

func requireUpgradeMainSchema(t *testing.T, db *bbolt.DB) {
	t.Helper()
	require.NoError(t, db.View(func(tx *bbolt.Tx) error {
		return tx.ForEach(func(name []byte, _ *bbolt.Bucket) error {
			require.Contains(t, []string{"ngr", "dsr", "c", "ds", "log", "document_info", "dl"}, string(name))
			return nil
		})
	}))
}

func TestRepositoryUpgradeExternalJournal(t *testing.T) {
	for _, scenario := range []string{"history", "snapshot", "rollback", "noop"} {
		t.Run(scenario, func(t *testing.T) {
			r, _ := newUpgradeTestRepository(t)
			ctx := context.Background()
			_, err := GetRepositoryUpgradeStatus(ctx, r, "")
			require.ErrorIs(t, err, ErrRepositoryUpgradeJobNotFound)
			require.NoDirExists(t, filepath.Join(r.config.repositoryDir, repositoryMaintenanceDirectory))
			options := RepositoryUpgradeOptions{}
			switch scenario {
			case "snapshot":
				addUpgradeTestLegacyLog(t, r)
				options.AllowSnapshot = true
				plan, err := PlanRepositoryUpgrade(ctx, r, options)
				require.NoError(t, err)
				options.SnapshotPlanHash = plan.SnapshotPlanHash
			case "rollback":
				r.upgrade.fault = func(phase string) error {
					if phase == "before-commit" {
						return errors.New("rollback external journal")
					}
					return nil
				}
			case "noop":
				first := startUpgradeTest(t, r, options)
				require.Equal(t, "completed", first.State, first.Error)
			}
			var beforeID int
			require.NoError(t, r.db.View(func(tx *bbolt.Tx) error { beforeID = tx.ID(); return nil }))
			job := startUpgradeTest(t, r, options)
			if scenario == "rollback" {
				require.Equal(t, "failed", job.State)
			} else {
				require.Equal(t, "completed", job.State, job.Error)
			}
			requireUpgradeMainSchema(t, r.db)
			require.NoError(t, r.db.View(func(tx *bbolt.Tx) error {
				if scenario == "rollback" || scenario == "noop" {
					require.Equal(t, beforeID, tx.ID(), "maintenance must not commit to the main database")
				} else {
					require.Equal(t, beforeID+1, tx.ID(), "only core publication may commit to the main database")
				}
				return nil
			}))
			require.FileExists(t, filepath.Join(r.config.repositoryDir, repositoryMaintenanceDirectory, "state.db"))
			dir := r.config.repositoryDir
			require.NoError(t, r.Close())
			opened, err := OpenLocalRepository(dir, "test@example.com", "test")
			require.NoError(t, err)
			defer opened.Close()
			saved, err := GetRepositoryUpgradeStatus(ctx, opened, job.JobID)
			require.NoError(t, err)
			require.Equal(t, job.State, saved.State)
			require.Equal(t, job.Committed, saved.Committed)
			requireUpgradeMainSchema(t, opened.(*localFullRepository).db)
		})
	}
}

func TestRepositoryUpgradeLegacyJournalMigration(t *testing.T) {
	r, fixture := newUpgradeTestRepository(t)
	status := RepositoryUpgradeStatus{JobID: uuid.NewString(), State: "completed", Phase: "completed"}
	data, err := json.Marshal(status)
	require.NoError(t, err)
	retiredHash := fixture.commits[0]
	require.NoError(t, r.db.Update(func(tx *bbolt.Tx) error {
		legacy, err := tx.CreateBucket([]byte("sst_maintenance"))
		if err != nil {
			return err
		}
		if err := legacy.Put([]byte(status.JobID), data); err != nil {
			return err
		}
		if err := legacy.Put([]byte("latest"), []byte(status.JobID)); err != nil {
			return err
		}
		retired, err := legacy.CreateBucket([]byte("retired_c"))
		if err != nil {
			return err
		}
		return retired.Put(retiredHash[:], zeroHash[:])
	}))
	before := upgradeCoreDigest(t, r.db)
	// A failed external write must preserve all legacy metadata in the main DB.
	path := filepath.Join(r.config.repositoryDir, repositoryMaintenanceDirectory)
	require.NoError(t, os.WriteFile(path, []byte("blocked directory"), 0o600))
	require.Error(t, r.migrateUpgradeJournal())
	require.NoError(t, r.db.View(func(tx *bbolt.Tx) error {
		require.NotNil(t, tx.Bucket([]byte("sst_maintenance")))
		return nil
	}))
	require.NoError(t, os.Remove(path))
	// Repeat the migration after copying but rolling back the legacy deletion.
	rollback := errors.New("interrupted legacy deletion")
	require.ErrorIs(t, r.db.Update(func(tx *bbolt.Tx) error {
		require.NoError(t, r.upgradeStore(true, func(external *bbolt.Tx) error {
			jobs, err := external.CreateBucket(upgradeJobsBucket)
			if err != nil {
				return err
			}
			return copyUpgradeBucket(context.Background(), tx.Bucket([]byte("sst_maintenance")), jobs, nil)
		}))
		return rollback
	}), rollback)
	dir := r.config.repositoryDir
	require.NoError(t, r.Close())
	opened, err := OpenLocalRepository(dir, "test@example.com", "test")
	require.NoError(t, err)
	defer opened.Close()
	local := opened.(*localFullRepository)
	requireUpgradeMainSchema(t, local.db)
	require.Equal(t, before, upgradeCoreDigest(t, local.db))
	saved, err := GetRepositoryUpgradeStatus(context.Background(), local, status.JobID)
	require.NoError(t, err)
	require.Equal(t, status, saved)
	require.NoError(t, local.upgradeStore(false, func(tx *bbolt.Tx) error {
		require.Equal(t, zeroHash[:], tx.Bucket(upgradeJobsBucket).Bucket([]byte("retired_c")).Get(retiredHash[:]))
		return nil
	}))
	stale := checkoutLegacyUpgradeTestStage(t, local, fixture.root)
	defer stale.Close()
	require.ErrorIs(t, local.checkUpgradeStage(stale.(*stage)), ErrStageExpired)
}

func TestRepositoryUpgradeJournalSuperRepositoryReopen(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	super, err := NewLocalSuperRepository(root)
	require.NoError(t, err)
	defer super.Close()
	repo, err := super.Create(ctx, "target")
	require.NoError(t, err)
	local := repo.(*localFullRepository)
	createUpgradeTestHistory(t, local)
	job := startUpgradeTest(t, repo, RepositoryUpgradeOptions{})
	require.Equal(t, "completed", job.State, job.Error)
	other, err := super.Get(ctx, "default")
	require.NoError(t, err)
	_, err = GetRepositoryUpgradeStatus(ctx, other, job.JobID)
	require.ErrorIs(t, err, ErrRepositoryUpgradeJobNotFound)
	require.NoError(t, super.Close())
	reopened, err := NewLocalSuperRepository(root)
	require.NoError(t, err)
	defer reopened.Close()
	opened, err := reopened.Get(ctx, "target")
	require.NoError(t, err)
	saved, err := GetRepositoryUpgradeStatus(ctx, opened, job.JobID)
	require.NoError(t, err)
	require.Equal(t, job, saved)
	requireUpgradeMainSchema(t, opened.(*localFullRepository).db)
	names, err := reopened.List(ctx)
	require.NoError(t, err)
	require.Equal(t, []string{"default", "target"}, names)
}

func TestRepositoryUpgradeJournalWriteFailureRetry(t *testing.T) {
	r, _ := newUpgradeTestRepository(t)
	registerUpgradeTestIndex(t, r)
	failedSave := false
	r.upgrade.fault = func(phase string) error {
		if phase == "published" {
			failedSave = true
			return errors.New("maintenance storage unavailable after publication")
		}
		if phase == "saving-status" && failedSave {
			return errors.New("maintenance status write failed")
		}
		return nil
	}
	job := startUpgradeTest(t, r, RepositoryUpgradeOptions{})
	require.Equal(t, "failed", job.State)
	require.True(t, job.Committed)
	require.Contains(t, job.Error, "persisting final job report")
	_, err := r.Datasets(context.Background())
	require.ErrorIs(t, err, ErrRepositoryMaintenance)
	r.upgrade.fault = nil
	retry := startUpgradeTest(t, r, RepositoryUpgradeOptions{})
	require.Equal(t, "completed", retry.State, retry.Error)
	require.False(t, retry.IndexRebuildRequired)
	_, err = r.Datasets(context.Background())
	require.NoError(t, err)
	requireUpgradeMainSchema(t, r.db)
}

func TestRepositoryUpgradeJournalBackupRestore(t *testing.T) {
	r, fixture := newUpgradeTestRepository(t)
	job := startUpgradeTest(t, r, RepositoryUpgradeOptions{})
	require.Equal(t, "completed", job.State, job.Error)
	dir := filepath.Join(t.TempDir(), "restored")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, repositoryMaintenanceDirectory), 0o700))
	for source, destination := range map[string]string{
		job.BackupPath: filepath.Join(dir, bboltName),
		filepath.Join(filepath.Dir(job.BackupPath), "state-backup.db"): filepath.Join(dir, repositoryMaintenanceDirectory, "state.db"),
	} {
		data, err := os.ReadFile(source)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(destination, data, 0o600))
	}
	opened, err := OpenLocalRepository(dir, "test@example.com", "test")
	require.NoError(t, err)
	defer opened.Close()
	local := opened.(*localFullRepository)
	plan, err := PlanRepositoryUpgrade(context.Background(), local, RepositoryUpgradeOptions{})
	require.NoError(t, err)
	require.True(t, plan.NeedsUpgrade)
	saved, err := GetRepositoryUpgradeStatus(context.Background(), local, job.JobID)
	require.NoError(t, err)
	require.Equal(t, "failed", saved.State)
	require.False(t, saved.Committed)
	stale := checkoutLegacyUpgradeTestStage(t, local, fixture.root)
	defer stale.Close()
	require.NoError(t, local.checkUpgradeStage(stale.(*stage)))
	requireUpgradeMainSchema(t, local.db)
}

func TestRepositoryUpgradePublicationRecovery(t *testing.T) {
	for _, phase := range []string{"prepared", "rollback", "committed", "unrelated-transaction"} {
		t.Run(phase, func(t *testing.T) {
			r, fixture := newUpgradeTestRepository(t)
			ctx := context.Background()
			stale := checkoutLegacyUpgradeTestStage(t, r, fixture.root)
			defer stale.Close()
			status := RepositoryUpgradeStatus{JobID: uuid.NewString(), State: "running", Phase: "applying"}
			require.NoError(t, r.saveUpgradeStatus(status))
			work, err := bbolt.Open(filepath.Join(t.TempDir(), "prepared.db"), 0o600, nil)
			require.NoError(t, err)
			defer work.Close()
			_, err = prepareUpgrade(ctx, r.db, work, func(int64) {})
			require.NoError(t, err)
			rollback := errors.New("process interrupted before commit")
			err = work.View(func(prepared *bbolt.Tx) error {
				return r.db.Update(func(live *bbolt.Tx) error {
					if err := r.prepareUpgradePublication(ctx, live, prepared, false); err != nil {
						return err
					}
					if phase == "prepared" {
						return rollback
					}
					if err := publishUpgrade(ctx, live, prepared, func(string) error { return nil }); err != nil {
						return err
					}
					published := status
					published.Committed, published.Phase = true, "verifying"
					if err := r.markUpgradePublication(ctx, live, published); err != nil {
						return err
					}
					if phase != "committed" {
						return rollback
					}
					return nil
				})
			})
			if phase == "committed" {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, rollback)
			}
			if phase == "unrelated-transaction" {
				require.NoError(t, r.db.Update(func(*bbolt.Tx) error { return nil }))
			}
			dir := r.config.repositoryDir
			require.NoError(t, r.Close())
			opened, err := OpenLocalRepository(dir, "test@example.com", "test")
			if phase == "unrelated-transaction" {
				require.ErrorIs(t, err, ErrInvalidRepositoryUpgrade, "transaction ID alone must not confirm publication")
				return
			}
			require.NoError(t, err)
			defer opened.Close()
			local := opened.(*localFullRepository)
			saved, err := GetRepositoryUpgradeStatus(ctx, local, status.JobID)
			require.NoError(t, err)
			require.Equal(t, "failed", saved.State)
			require.Equal(t, phase == "committed", saved.Committed)
			if saved.Committed {
				require.ErrorIs(t, local.checkUpgradeStage(stale.(*stage)), ErrStageExpired)
			} else {
				require.NoError(t, local.checkUpgradeStage(stale.(*stage)))
			}
			require.NoError(t, local.upgradeStore(false, func(tx *bbolt.Tx) error {
				require.Nil(t, tx.Bucket(upgradePendingBucket))
				return nil
			}))
			requireUpgradeMainSchema(t, local.db)
		})
	}
}
