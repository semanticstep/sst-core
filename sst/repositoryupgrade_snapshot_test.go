// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/semanticstep/sst-core/bboltproto"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.etcd.io/bbolt"
	"google.golang.org/grpc"
)

func addUpgradeTestLegacyLog(t *testing.T, r *localFullRepository) {
	t.Helper()
	require.NoError(t, r.db.Update(func(tx *bbolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists(keyDatasetLog)
		if err != nil {
			return err
		}
		return b.Put([]byte("legacy-operation"), []byte("old schema"))
	}))
}

func addUpgradeTestLegacyCreatingCommits(t *testing.T, r *localFullRepository) {
	t.Helper()
	require.NoError(t, r.db.Update(func(tx *bbolt.Tx) error {
		return tx.Bucket(keyCommits).ForEach(func(hash, value []byte) error {
			if value != nil {
				return nil
			}
			return tx.Bucket(keyCommits).Bucket(hash).ForEach(func(key, entry []byte) error {
				if len(key) != 17 || key[0] != commitDsPrefix || len(entry) < len(Hash{}) {
					return nil
				}
				dsr := tx.Bucket(keyDatasetRevisions).Bucket(entry[:len(Hash{})])
				if dsr.Get([]byte{2}) != nil {
					return nil
				}
				return dsr.Put([]byte{2}, hash)
			})
		})
	}))
}

func TestRepositoryUpgradeSnapshotDeletedDataset(t *testing.T) {
	for _, stillImported := range []bool{false, true} {
		t.Run(map[bool]string{false: "deleted", true: "older revision still imported"}[stillImported], func(t *testing.T) {
			ctx := context.Background()
			repo, err := CreateLocalRepository(filepath.Join(t.TempDir(), "repo"), "test@example.com", "test", true)
			require.NoError(t, err)
			defer repo.Close()
			local := repo.(*localFullRepository)
			stage := repo.OpenStage(DefaultTriplexMode)
			liveIRI := IRI("urn:uuid:10000000-0000-4000-8000-000000001625")
			deletedIRI := IRI("urn:uuid:20000000-0000-4000-8000-000000001625")
			live, deleted := stage.CreateNamedGraph(liveIRI), stage.CreateNamedGraph(deletedIRI)
			deleted.CreateIRINode("n").AddStatement(deleted.CreateIRINode("p"), String("preserved import"))
			if stillImported {
				live.AddImport(deleted)
			}
			_, _, err = stage.Commit(ctx, "create", DefaultBranch)
			require.NoError(t, err)
			stage.Close()
			dataset, err := repo.Dataset(ctx, deletedIRI)
			require.NoError(t, err)
			deletion, err := dataset.CheckoutBranch(ctx, DefaultBranch, DefaultTriplexMode)
			require.NoError(t, err)
			require.NoError(t, deletion.NamedGraph(deletedIRI).Delete())
			deletedCommit, _, err := deletion.Commit(ctx, "delete", DefaultBranch)
			require.NoError(t, err)
			deletion.Close()
			// Historical writers kept the Branch pointing at the deletion Commit.
			require.NoError(t, local.db.Update(func(tx *bbolt.Tx) error {
				id := deleted.ID()
				return setBranchCommitRef(tx.Bucket(keyDatasets).Bucket(id[:]), DefaultBranch, deletedCommit[:])
			}))
			addUpgradeTestLegacyLog(t, local)
			before := upgradeCoreDigest(t, local.db)
			srv, err := newRepositoryServer(repo, &RepositoryServerConfig{})
			require.NoError(t, err)
			remote := &remoteRepository{cc: upgradeTestConnection(t, srv.Server)}
			remote.state.Store(int32(stateOpen))
			plan, err := PlanRepositoryUpgrade(ctx, remote, RepositoryUpgradeOptions{})
			require.NoError(t, err)
			require.Equal(t, "snapshot", plan.Strategy)
			require.EqualValues(t, 1, plan.Datasets)
			require.Equal(t, before, upgradeCoreDigest(t, local.db), "planning must be read-only")
			job := startUpgradeTest(t, remote, RepositoryUpgradeOptions{AllowSnapshot: true, SnapshotPlanHash: plan.SnapshotPlanHash})
			require.Equal(t, "completed", job.State, job.Error)
			report, err := repo.CheckIntegrity(ctx, RepositoryIntegrityOptions{})
			require.NoError(t, err)
			require.True(t, report.Valid, "%v", report.Issues)
			expected := 1
			if stillImported {
				expected = 2
			}
			require.EqualValues(t, expected, report.Datasets)
			dataset, err = repo.Dataset(ctx, liveIRI)
			require.NoError(t, err)
			loaded, err := dataset.CheckoutBranch(ctx, DefaultBranch, DefaultTriplexMode)
			require.NoError(t, err)
			defer loaded.Close()
			if stillImported {
				imported := loaded.NamedGraph(deletedIRI)
				require.NotNil(t, imported)
				require.True(t, imported.GetIRINodeByFragment("n").CheckTriple(imported.GetIRINodeByFragment("p"), String("preserved import")))
			} else {
				require.Nil(t, loaded.NamedGraph(deletedIRI))
			}
		})
	}
}

func TestRepositoryUpgradeSnapshotLegacyCreatingCommit(t *testing.T) {
	r, _ := newUpgradeTestRepository(t)
	addUpgradeTestLegacyCreatingCommits(t, r)
	before := upgradeCoreDigest(t, r.db)
	_, err := PlanRepositoryUpgrade(context.Background(), r, RepositoryUpgradeOptions{})
	require.ErrorIs(t, err, ErrRepositoryUpgradeHistoryUnsupported)
	require.ErrorContains(t, err, "0x02")
	require.Equal(t, before, upgradeCoreDigest(t, r.db))
	srv, err := newRepositoryServer(r, &RepositoryServerConfig{})
	require.NoError(t, err)
	remote := &remoteRepository{cc: upgradeTestConnection(t, srv.Server)}
	remote.state.Store(int32(stateOpen))
	plan, err := PlanRepositoryUpgrade(context.Background(), remote, RepositoryUpgradeOptions{})
	require.NoError(t, err)
	require.Equal(t, "snapshot", plan.Strategy)
	job := startUpgradeTest(t, remote, RepositoryUpgradeOptions{AllowSnapshot: true, SnapshotPlanHash: plan.SnapshotPlanHash})
	require.Equal(t, "completed", job.State, job.Error)
	require.True(t, job.Committed)
	report, err := r.CheckIntegrity(context.Background(), RepositoryIntegrityOptions{})
	require.NoError(t, err)
	require.True(t, report.Valid)
	require.Equal(t, 3, report.Commits)
}

func TestRepositoryUpgradeRejectsInvalidCreatingCommitMetadata(t *testing.T) {
	for _, malformed := range [][]byte{{1}, make([]byte, 32)} {
		r, fixture := newUpgradeTestRepository(t)
		require.NoError(t, r.db.Update(func(tx *bbolt.Tx) error {
			value := tx.Bucket(keyCommits).Bucket(fixture.commits[0][:]).Get(iDToPrefixedKey(fixture.stable, commitDsPrefix))
			return tx.Bucket(keyDatasetRevisions).Bucket(value[:32]).Put([]byte{2}, malformed)
		}))
		_, err := PlanRepositoryUpgrade(context.Background(), r, RepositoryUpgradeOptions{AllowSnapshot: true})
		require.ErrorIs(t, err, ErrInvalidRepositoryUpgrade)
		require.False(t, IsRepositoryUpgradeHistoryUnsupported(err))
	}
}

func TestRepositoryUpgradeSnapshotRemoteActivation(t *testing.T) {
	for _, superMode := range []bool{false, true} {
		t.Run(map[bool]string{false: "single", true: "super"}[superMode], func(t *testing.T) {
			ctx := context.Background()
			var local *localFullRepository
			var server *grpc.Server
			name := ""
			var fixture upgradeTestHistory
			if superMode {
				srv, err := NewSuperServer(&RepositoryServerConfig{RepoDir: t.TempDir(), DeriveInfo: deriveInfoPlaceholder})
				require.NoError(t, err)
				super := srv.super.(*localSuperRepository)
				t.Cleanup(func() { require.NoError(t, super.Close()) })
				repo, err := super.Create(ctx, "target")
				require.NoError(t, err)
				local = repo.(*localFullRepository)
				fixture = createUpgradeTestHistory(t, local)
				server, name = srv.Server, "target"
			} else {
				local, fixture = newUpgradeTestRepository(t)
				srv, err := newRepositoryServer(local, &RepositoryServerConfig{})
				require.NoError(t, err)
				server = srv.Server
			}
			registerUpgradeTestIndex(t, local)
			document, err := local.DocumentSet(ctx, "text/plain", bufio.NewReader(bytes.NewReader([]byte("preserved Document"))))
			require.NoError(t, err)
			addUpgradeTestLegacyLog(t, local)
			before := upgradeCoreDigest(t, local.db)
			originalDB, originalDir := local.db, local.config.repositoryDir
			conn := upgradeTestConnection(t, server)
			remote := &remoteRepository{cc: conn, repoName: name}
			remote.state.Store(int32(stateOpen))
			plan, err := PlanRepositoryUpgrade(ctx, remote, RepositoryUpgradeOptions{})
			require.NoError(t, err)
			require.Equal(t, "snapshot", plan.Strategy)
			require.EqualValues(t, 3, plan.Datasets)
			require.NotEmpty(t, plan.SnapshotPlanHash)
			require.Contains(t, plan.SnapshotLosses, "Commit history")
			require.NotContains(t, plan.SnapshotLosses, "Documents")
			// No flag means no lossy operation, even though Plan offers one.
			denied := startUpgradeTest(t, remote, RepositoryUpgradeOptions{})
			require.Equal(t, "failed", denied.State)
			require.False(t, denied.Committed)
			require.Equal(t, before, upgradeCoreDigest(t, local.db))
			dataset, err := local.datasetByID(ctx, fixture.root)
			require.NoError(t, err)
			stale := checkoutLegacyUpgradeTestStage(t, local, fixture.root)
			defer stale.Close()
			staleGraph := stale.NamedGraph(IRI(fixture.root.URN()))
			expectedData := collectionNodeSnapshot(staleGraph.GetIRINodeByFragment("n"))
			staleGraph.CreateIRINode("stale").AddStatement(staleGraph.GetIRINodeByFragment("p"), String("expired"))
			admitted, err := acquireMaintenanceRPC(ctx, maintenanceRepositoryLookup(func(context.Context, string) (Repository, error) { return local, nil }), name)
			require.NoError(t, err)
			job, err := StartRepositoryUpgrade(ctx, remote, RepositoryUpgradeOptions{AllowSnapshot: true, SnapshotBranch: plan.SnapshotBranch, SnapshotPlanHash: plan.SnapshotPlanHash})
			require.NoError(t, err)
			if superMode {
				_, err := bboltproto.NewDatasetServiceClient(conn).ListDatasets(ctx, &bboltproto.ListDatasetsRequest{RepoName: "default"})
				require.NoError(t, err, "other Entries remain usable while target waits to drain")
			}
			admitted()
			finished := waitUpgradeTest(t, remote, job.JobID)
			require.Equal(t, "completed", finished.State, finished.Error)
			require.True(t, finished.Committed)
			require.Equal(t, "snapshot", finished.Plan.Strategy)
			require.FileExists(t, finished.BackupPath)
			require.FileExists(t, finished.HashMappingPath)
			require.DirExists(t, finished.SnapshotPath)
			require.Same(t, originalDB, local.db)
			require.Equal(t, originalDir, local.config.repositoryDir)
			// BBolt may need to pad a compact backup for Windows mmap. Inspect a
			// disposable writable copy and leave the archived backup untouched.
			backupBytes, err := os.ReadFile(finished.BackupPath)
			require.NoError(t, err)
			backupCopy := filepath.Join(t.TempDir(), "backup.db")
			require.NoError(t, os.WriteFile(backupCopy, backupBytes, 0o600))
			backup, err := bbolt.Open(backupCopy, 0o600, nil)
			require.NoError(t, err)
			require.Equal(t, before, upgradeCoreDigest(t, backup))
			require.NoError(t, backup.View(func(tx *bbolt.Tx) error { require.NotNil(t, tx.Bucket(keyDatasetLog)); return nil }))
			require.NoError(t, backup.Close())
			report, err := local.CheckIntegrity(ctx, RepositoryIntegrityOptions{Level: RepositoryIntegrityFull})
			require.NoError(t, err)
			require.True(t, report.Valid, "%v", report.Issues)
			require.Equal(t, 3, report.Commits)
			require.Equal(t, 3, report.Datasets)
			require.Equal(t, 1, report.Documents)
			var contents bytes.Buffer
			_, err = local.Document(ctx, document, &contents)
			require.NoError(t, err)
			require.Equal(t, "preserved Document", contents.String())
			refs, err := dataset.Branches(ctx)
			require.NoError(t, err)
			require.Len(t, refs, 1)
			loaded, err := dataset.CheckoutBranch(ctx, DefaultBranch, DefaultTriplexMode)
			require.NoError(t, err)
			require.Equal(t, expectedData, collectionNodeSnapshot(loaded.NamedGraph(IRI(fixture.root.URN())).GetIRINodeByFragment("n")))
			loaded.Close()
			_, _, err = stale.Commit(ctx, "expired Snapshot Stage", DefaultBranch)
			require.ErrorIs(t, err, ErrStageExpired)
			remote.commitClient = bboltproto.NewCommitServiceClient(conn)
			_, _, err = remote.commitNewVersion(ctx, stale.(*stage), "expired remote Snapshot Stage", DefaultBranch)
			require.ErrorIs(t, err, ErrStageExpired)
			commitUpgradeTestCollection(t, local, fixture.root)
			require.NoError(t, local.db.View(func(tx *bbolt.Tx) error { require.Nil(t, tx.Bucket(keyDatasetLog)); return nil }))
		})
	}
}

func TestRepositoryUpgradeSnapshotRejectsStalePlanAndRollsBack(t *testing.T) {
	for _, phase := range []string{"stale-plan", "written-ngr", "before-commit"} {
		t.Run(phase, func(t *testing.T) {
			r, _ := newUpgradeTestRepository(t)
			addUpgradeTestLegacyLog(t, r)
			plan, err := PlanRepositoryUpgrade(context.Background(), r, RepositoryUpgradeOptions{AllowSnapshot: true})
			require.NoError(t, err)
			before := upgradeCoreDigest(t, r.db)
			options := RepositoryUpgradeOptions{AllowSnapshot: true, SnapshotPlanHash: plan.SnapshotPlanHash}
			if phase == "stale-plan" {
				options.SnapshotPlanHash = "outdated"
			} else {
				r.upgrade.fault = func(actual string) error {
					if actual == phase {
						return errors.New("injected Snapshot failure")
					}
					return nil
				}
			}
			job := startUpgradeTest(t, r, options)
			require.Equal(t, "failed", job.State, job.Error)
			require.False(t, job.Committed)
			require.Equal(t, before, upgradeCoreDigest(t, r.db))
			require.NoError(t, r.db.View(func(tx *bbolt.Tx) error { require.NotNil(t, tx.Bucket(keyDatasetLog)); return nil }))
			if phase == "stale-plan" {
				require.Empty(t, job.BackupPath)
			} else {
				require.FileExists(t, job.BackupPath)
			}
		})
	}
}

func TestRepositoryUpgradeSnapshotPreservesDatasetRevisions(t *testing.T) {
	r, fixture := newUpgradeTestRepository(t)
	ctx := context.Background()
	addUpgradeTestLegacyLog(t, r)
	// The imported Dataset selects its earlier version, while the root still
	// imports the newer version. Both Branch states are valid and must survive.
	require.NoError(t, r.db.Update(func(tx *bbolt.Tx) error {
		return tx.Bucket(keyDatasets).Bucket(fixture.imported[:]).Put(bytesToRefKey([]byte(DefaultBranch), refBranchPrefix), fixture.commits[1][:])
	}))
	read := func(id uuid.UUID, legacy bool) map[string][]any {
		dataset, err := r.datasetByID(ctx, id)
		require.NoError(t, err)
		var stage Stage
		if legacy {
			stage = checkoutLegacyUpgradeTestStage(t, r, id)
		} else {
			stage, err = dataset.CheckoutBranch(ctx, DefaultBranch, DefaultTriplexMode)
			require.NoError(t, err)
		}
		defer stage.Close()
		return collectionNodeSnapshot(stage.NamedGraph(IRI(fixture.imported.URN())).GetIRINodeByFragment("n"))
	}
	own, imported := read(fixture.imported, true), read(fixture.root, true)
	require.NotEqual(t, own, imported)
	before := upgradeCoreDigest(t, r.db)
	plan, err := PlanRepositoryUpgrade(ctx, r, RepositoryUpgradeOptions{AllowSnapshot: true})
	require.NoError(t, err)
	require.Empty(t, plan.SnapshotConflicts)
	require.Equal(t, before, upgradeCoreDigest(t, r.db))
	options := RepositoryUpgradeOptions{AllowSnapshot: true, SnapshotPlanHash: plan.SnapshotPlanHash}
	job := startUpgradeTest(t, r, options)
	require.Equal(t, "completed", job.State, job.Error)
	require.Equal(t, own, read(fixture.imported, false))
	require.Equal(t, imported, read(fixture.root, false))
	// A new edit must also retain the root's original import context, without
	// moving the imported Dataset's independently selected Branch.
	dataset, err := r.datasetByID(ctx, fixture.root)
	require.NoError(t, err)
	stage, err := dataset.CheckoutBranch(ctx, DefaultBranch, DefaultTriplexMode)
	require.NoError(t, err)
	graph := stage.NamedGraph(IRI(fixture.root.URN()))
	graph.CreateIRINode("after-snapshot").AddStatement(graph.GetIRINodeByFragment("p"), String("new"))
	_, _, err = stage.Commit(ctx, "edit after per-Dataset Snapshot", DefaultBranch)
	require.NoError(t, err)
	stage.Close()
	require.Equal(t, own, read(fixture.imported, false))
	require.Equal(t, imported, read(fixture.root, false))
	report, err := r.CheckIntegrity(ctx, RepositoryIntegrityOptions{})
	require.NoError(t, err)
	require.True(t, report.Valid, "%v", report.Issues)
	require.Equal(t, 5, report.NamedGraphRevisions, "both imported versions and the subsequent root edit remain stored")
}

func TestRepositoryUpgradeSnapshotRejectsOverridesAndIncompleteContext(t *testing.T) {
	for _, incomplete := range []bool{false, true} {
		r, fixture := newUpgradeTestRepository(t)
		addUpgradeTestLegacyLog(t, r)
		ctx := context.Background()
		if incomplete {
			require.NoError(t, r.db.Update(func(tx *bbolt.Tx) error {
				commit := tx.Bucket(keyDatasets).Bucket(fixture.root[:]).Get(bytesToRefKey([]byte(DefaultBranch), refBranchPrefix))
				entry := tx.Bucket(keyCommits).Bucket(commit).Get(iDToPrefixedKey(fixture.root, commitDsPrefix))
				return tx.Bucket(keyDatasetRevisions).Bucket(entry[:32]).Delete(iDToPrefixedKey(fixture.imported, ngPrefix))
			}))
		}
		before := upgradeCoreDigest(t, r.db)
		plan, err := PlanRepositoryUpgrade(ctx, r, RepositoryUpgradeOptions{AllowSnapshot: true})
		if incomplete {
			require.ErrorIs(t, err, ErrInvalidRepositoryUpgrade)
			require.ErrorContains(t, err, "missing imported NamedGraph")
		} else {
			require.NoError(t, err)
			job := startUpgradeTest(t, r, RepositoryUpgradeOptions{AllowSnapshot: true, SnapshotPlanHash: plan.SnapshotPlanHash, SnapshotRevisions: map[string]string{IRI(fixture.imported.URN()).String(): fixture.stableNGR.String()}})
			require.Equal(t, "failed", job.State)
			require.Contains(t, job.Error, "overrides are no longer supported")
			require.False(t, job.Committed)
		}
		require.Equal(t, before, upgradeCoreDigest(t, r.db))
	}
}

func TestRepositoryUpgradeSnapshotSharedRevisionWithForeignReference(t *testing.T) {
	ctx := context.Background()
	source := OpenStage(SubjectTriplexMode)
	defer source.Close()
	shared := source.CreateNamedGraph(IRI("urn:uuid:20000000-0000-4000-8000-000000001628"))
	shared.CreateIRINode("subject").AddStatement(shared.CreateIRINode("p"), String("preserved"))
	var sharedBody bytes.Buffer
	require.NoError(t, shared.SstWrite(&sharedBody))
	importer := source.CreateNamedGraph(IRI("urn:uuid:10000000-0000-4000-8000-000000001628"))
	importer.AddImport(shared)
	// Historical import dictionaries may reference an IRI absent from the
	// imported SST dictionary. Loading that reference must not rewrite its graph.
	importer.CreateIRINode("subject").AddStatement(importer.CreateIRINode("p"), shared.CreateIRINode("foreign-only"))
	var importerBody bytes.Buffer
	require.NoError(t, importer.SstWrite(&importerBody))
	oldShared := Hash(sha256.Sum256(sharedBody.Bytes()))
	data := snapshotUpgradeData{graphs: []snapshotUpgradeGraph{
		{hash: oldShared, id: shared.ID(), iri: shared.IRI(), data: sharedBody.Bytes()},
		{hash: Hash(sha256.Sum256(importerBody.Bytes())), id: importer.ID(), iri: importer.IRI(), data: importerBody.Bytes(), imports: []uuid.UUID{shared.ID()}},
	}}
	tips := []snapshotUpgradeTip{{id: shared.ID(), graphs: []int{0}}, {id: importer.ID(), graphs: []int{1, 0}}}
	for _, importerFirst := range []bool{false, true} {
		t.Run(map[bool]string{false: "shared first", true: "importer first"}[importerFirst], func(t *testing.T) {
			repo, err := CreateLocalRepository(filepath.Join(t.TempDir(), "repo"), "test@example.com", "test", true)
			require.NoError(t, err)
			defer repo.Close()
			order := []int{0, 1}
			if importerFirst {
				order[0], order[1] = order[1], order[0]
			}
			var mapped Hash
			for _, index := range order {
				commit, revisions, err := commitSnapshotDataset(ctx, repo, data, tips[index])
				require.NoError(t, err)
				if mapped != zeroHash {
					require.Equal(t, mapped, revisions[oldShared], "the shared source revision must have one normalized Hash")
				}
				mapped = revisions[oldShared]
				stage, err := repo.CheckoutCommit(ctx, commit, DefaultTriplexMode)
				require.NoError(t, err)
				loaded := stage.NamedGraph(shared.IRI())
				require.True(t, loaded.GetIRINodeByFragment("subject").CheckTriple(loaded.GetIRINodeByFragment("p"), String("preserved")))
				if index == 1 {
					root := stage.NamedGraph(importer.IRI())
					require.True(t, root.GetIRINodeByFragment("subject").CheckTriple(root.GetIRINodeByFragment("p"), loaded.GetIRINodeByFragment("foreign-only")))
				}
				stage.Close()
			}
			report, err := repo.CheckIntegrity(ctx, RepositoryIntegrityOptions{Level: RepositoryIntegrityCore})
			require.NoError(t, err)
			require.True(t, report.Valid, "%v", report.Issues)
		})
	}
}

func TestRepositoryUpgradeSnapshotScopesCommitMappings(t *testing.T) {
	ctx := context.Background()
	repo, err := CreateLocalRepository(filepath.Join(t.TempDir(), "repo"), "test@example.com", "test", true)
	require.NoError(t, err)
	defer repo.Close()
	stage := repo.OpenStage(DefaultTriplexMode)
	stage.CreateNamedGraph(IRI("urn:uuid:10000000-0000-4000-8000-000000001626"))
	stage.CreateNamedGraph(IRI("urn:uuid:20000000-0000-4000-8000-000000001626"))
	original, _, err := stage.Commit(ctx, "one source Commit for two Datasets", DefaultBranch)
	require.NoError(t, err)
	stage.Close()
	local := repo.(*localFullRepository)
	addUpgradeTestLegacyLog(t, local)
	plan, err := PlanRepositoryUpgrade(ctx, local, RepositoryUpgradeOptions{AllowSnapshot: true})
	require.NoError(t, err)
	job := startUpgradeTest(t, local, RepositoryUpgradeOptions{AllowSnapshot: true, SnapshotPlanHash: plan.SnapshotPlanHash})
	require.Equal(t, "completed", job.State, job.Error)
	content, err := os.ReadFile(job.HashMappingPath)
	require.NoError(t, err)
	var ids []string
	for _, line := range strings.Split(strings.TrimSpace(string(content)), "\n") {
		fields := strings.Split(line, ",")
		require.Len(t, fields, 4)
		if fields[0] == "c" {
			require.Equal(t, original.String(), fields[1])
			ids = append(ids, fields[3])
		}
	}
	require.ElementsMatch(t, []string{"10000000-0000-4000-8000-000000001626", "20000000-0000-4000-8000-000000001626"}, ids)
}

func TestRepositoryUpgradeSnapshotReopensInPlace(t *testing.T) {
	r, _ := newUpgradeTestRepository(t)
	addUpgradeTestLegacyLog(t, r)
	plan, err := PlanRepositoryUpgrade(context.Background(), r, RepositoryUpgradeOptions{AllowSnapshot: true})
	require.NoError(t, err)
	job := startUpgradeTest(t, r, RepositoryUpgradeOptions{AllowSnapshot: true, SnapshotPlanHash: plan.SnapshotPlanHash})
	require.Equal(t, "completed", job.State, job.Error)
	require.NoError(t, r.Close())
	reopened, err := OpenLocalRepository(r.config.repositoryDir, "test@example.com", "test")
	require.NoError(t, err)
	defer reopened.Close()
	current, err := GetRepositoryUpgradeStatus(context.Background(), reopened, job.JobID)
	require.NoError(t, err)
	require.Equal(t, "snapshot", current.Plan.Strategy)
	require.Equal(t, "completed", current.State)
	require.True(t, current.Committed)
	report, err := reopened.CheckIntegrity(context.Background(), RepositoryIntegrityOptions{})
	require.NoError(t, err)
	require.True(t, report.Valid)
	require.Equal(t, 3, report.Commits)
}

func TestRepositoryUpgradeSnapshotDoesNotBypassLimitsOrCorruption(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		r, fixture := newUpgradeTestRepository(t)
		if legacy {
			addUpgradeTestLegacyLog(t, r)
		}
		require.NoError(t, r.db.Update(func(tx *bbolt.Tx) error {
			b := tx.Bucket(keyNamedGraphRevisions)
			key := fixture.stableNGR[:]
			value := b.Get(key)
			changed := bytes.Clone(value)
			changed[len(changed)-1] ^= 1
			return b.Put(key, changed)
		}))
		_, err := PlanRepositoryUpgrade(context.Background(), r, RepositoryUpgradeOptions{AllowSnapshot: true})
		require.Error(t, err)
		require.False(t, IsRepositoryUpgradeHistoryUnsupported(err))
	}
	r, _ := newUpgradeTestRepository(t)
	addUpgradeTestLegacyLog(t, r)
	plan, err := PlanRepositoryUpgrade(context.Background(), r, RepositoryUpgradeOptions{AllowSnapshot: true})
	require.NoError(t, err)
	before := upgradeCoreDigest(t, r.db)
	job := startUpgradeTest(t, r, RepositoryUpgradeOptions{AllowSnapshot: true, SnapshotPlanHash: plan.SnapshotPlanHash, MaxRewriteBytes: 1})
	require.Equal(t, "failed", job.State)
	require.Contains(t, job.Error, ErrRepositoryUpgradeLimit.Error())
	require.False(t, job.Committed)
	require.Empty(t, job.BackupPath)
	require.Equal(t, before, upgradeCoreDigest(t, r.db))
}
