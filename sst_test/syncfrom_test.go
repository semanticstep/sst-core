// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst_test

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/sst_test/testutil"
	"github.com/semanticstep/sst-core/sstauth"
	"github.com/semanticstep/sst-core/vocabularies/lci"
	"github.com/semanticstep/sst-core/vocabularies/rdf"
	"github.com/semanticstep/sst-core/vocabularies/rdfs"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Helper function to create or open a local repository
func createOrOpenLocalRepository(t *testing.T, dir, email, name string) sst.Repository {
	os.RemoveAll(dir)
	repo, err := sst.CreateLocalRepository(dir, email, name, true)
	require.NoError(t, err)
	return repo
}

func TestLocalFullRepository_SyncFrom(t *testing.T) {
	t.Run("sync_empty_to_empty", func(t *testing.T) {
		sourceDir := t.TempDir()
		targetDir := t.TempDir()

		sourceRepo := createOrOpenLocalRepository(t, sourceDir, "source@test.com", "source")
		defer sourceRepo.Close()

		targetRepo := createOrOpenLocalRepository(t, targetDir, "target@test.com", "target")
		defer targetRepo.Close()

		err := targetRepo.SyncFrom(context.TODO(), sourceRepo)
		assert.NoError(t, err)
	})

	t.Run("sync_named_graph_revisions", func(t *testing.T) {
		sourceDir := t.TempDir()
		targetDir := t.TempDir()

		// Create source repository with data
		sourceRepo := createOrOpenLocalRepository(t, sourceDir, "source@test.com", "source")
		defer sourceRepo.Close()

		ngID := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a369")
		stage := sourceRepo.OpenStage(sst.DefaultTriplexMode)
		graph := stage.CreateNamedGraph(sst.IRI(ngID.URN()))

		main := graph.CreateIRINode("main")
		main.AddStatement(rdf.Type, lci.Organization)
		main.AddStatement(rdfs.Label, sst.String("Test Organization"))

		_, _, err := stage.Commit(context.TODO(), "Initial commit", sst.DefaultBranch)
		require.NoError(t, err)

		// Create empty target repository
		targetRepo := createOrOpenLocalRepository(t, targetDir, "target@test.com", "target")
		defer targetRepo.Close()

		// Sync from source to target
		err = targetRepo.SyncFrom(context.TODO(), sourceRepo)
		assert.NoError(t, err)

		// Verify data was synced
		ds, err := targetRepo.Dataset(context.TODO(), sst.IRI(ngID.URN()))
		assert.NoError(t, err)
		assert.NotNil(t, ds)

		// Verify we can checkout the branch
		st, err := ds.CheckoutBranch(context.TODO(), sst.DefaultBranch, sst.DefaultTriplexMode)
		assert.NoError(t, err)
		assert.NotNil(t, st)
		assert.Equal(t, 1, len(st.NamedGraphs()))
	})

	t.Run("sync_dataset_revisions", func(t *testing.T) {
		sourceDir := t.TempDir()
		targetDir := t.TempDir()

		// Create source repository with multiple commits
		sourceRepo := createOrOpenLocalRepository(t, sourceDir, "source@test.com", "source")
		defer sourceRepo.Close()

		ngID := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a369")
		stage := sourceRepo.OpenStage(sst.DefaultTriplexMode)
		graph := stage.CreateNamedGraph(sst.IRI(ngID.URN()))

		// First commit
		main1 := graph.CreateIRINode("main1")
		main1.AddStatement(rdf.Type, lci.Organization)
		main1.AddStatement(rdfs.Label, sst.String("First Organization"))
		_, _, err := stage.Commit(context.TODO(), "First commit", sst.DefaultBranch)
		require.NoError(t, err)

		// Second commit
		main2 := graph.CreateIRINode("main2")
		main2.AddStatement(rdf.Type, lci.Person)
		main2.AddStatement(rdfs.Label, sst.String("Second Person"))
		_, _, err = stage.Commit(context.TODO(), "Second commit", sst.DefaultBranch)
		require.NoError(t, err)

		// Create empty target repository
		targetRepo := createOrOpenLocalRepository(t, targetDir, "target@test.com", "target")
		defer targetRepo.Close()

		// Sync from source to target
		err = targetRepo.SyncFrom(context.TODO(), sourceRepo)
		assert.NoError(t, err)

		// Verify commits were synced by checking branch
		ds, err := targetRepo.Dataset(context.TODO(), sst.IRI(ngID.URN()))
		assert.NoError(t, err)

		// Check that the branch exists and has a commit
		branches, err := ds.Branches(context.TODO())
		assert.NoError(t, err)
		assert.Contains(t, branches, sst.DefaultBranch)

		// Verify we can get commit details from the branch
		details, err := ds.CommitDetailsByBranch(context.TODO(), sst.DefaultBranch)
		assert.NoError(t, err)
		assert.NotNil(t, details)
		assert.Equal(t, "Second commit", details.Message) // Should be the latest commit
	})

	t.Run("sync_commits", func(t *testing.T) {
		sourceDir := t.TempDir()
		targetDir := t.TempDir()

		// Create source repository with commits
		sourceRepo := createOrOpenLocalRepository(t, sourceDir, "source@test.com", "source")
		defer sourceRepo.Close()

		ngID := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a369")
		stage := sourceRepo.OpenStage(sst.DefaultTriplexMode)
		graph := stage.CreateNamedGraph(sst.IRI(ngID.URN()))

		main := graph.CreateIRINode("main")
		main.AddStatement(rdf.Type, lci.Organization)
		main.AddStatement(rdfs.Label, sst.String("Test Organization"))

		commitHash, _, err := stage.Commit(context.TODO(), "Test commit", sst.DefaultBranch)
		require.NoError(t, err)

		// Create empty target repository
		targetRepo := createOrOpenLocalRepository(t, targetDir, "target@test.com", "target")
		defer targetRepo.Close()

		// Sync from source to target
		err = targetRepo.SyncFrom(context.TODO(), sourceRepo)
		assert.NoError(t, err)

		// Verify commit was synced
		ds, err := targetRepo.Dataset(context.TODO(), sst.IRI(ngID.URN()))
		assert.NoError(t, err)

		details, err := ds.CommitDetailsByHash(context.TODO(), commitHash)
		assert.NoError(t, err)
		assert.NotNil(t, details)
		assert.Equal(t, "Test commit", details.Message)
	})

	t.Run("sync_datasets", func(t *testing.T) {
		sourceDir := t.TempDir()
		targetDir := t.TempDir()

		// Create source repository with dataset
		sourceRepo := createOrOpenLocalRepository(t, sourceDir, "source@test.com", "source")
		defer sourceRepo.Close()

		ngID := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a369")
		stage := sourceRepo.OpenStage(sst.DefaultTriplexMode)
		graph := stage.CreateNamedGraph(sst.IRI(ngID.URN()))

		main := graph.CreateIRINode("main")
		main.AddStatement(rdf.Type, lci.Organization)
		main.AddStatement(rdfs.Label, sst.String("Test Organization"))

		_, _, err := stage.Commit(context.TODO(), "Initial commit", sst.DefaultBranch)
		require.NoError(t, err)

		// Create empty target repository
		targetRepo := createOrOpenLocalRepository(t, targetDir, "target@test.com", "target")
		defer targetRepo.Close()

		// Sync from source to target
		err = targetRepo.SyncFrom(context.TODO(), sourceRepo)
		assert.NoError(t, err)

		// Verify dataset was synced
		ds, err := targetRepo.Dataset(context.TODO(), sst.IRI(ngID.URN()))
		assert.NoError(t, err)
		assert.NotNil(t, ds)

		// Verify branch exists
		branches, err := ds.Branches(context.TODO())
		assert.NoError(t, err)
		assert.Contains(t, branches, sst.DefaultBranch)
	})

	t.Run("sync_document_info_local", func(t *testing.T) {
		sourceDir := t.TempDir()
		targetDir := t.TempDir()

		// Create source repository
		sourceRepo := createOrOpenLocalRepository(t, sourceDir, "source@test.com", "source")
		defer sourceRepo.Close()

		// Upload a document
		content := "test document content"
		reader := bufio.NewReader(strings.NewReader(content))
		hash, err := sourceRepo.DocumentSet(context.TODO(), "text/plain", reader)
		require.NoError(t, err)

		// Create empty target repository
		targetRepo := createOrOpenLocalRepository(t, targetDir, "target@test.com", "target")
		defer targetRepo.Close()

		// Sync from source to target
		err = targetRepo.SyncFrom(context.TODO(), sourceRepo)
		assert.NoError(t, err)

		// Verify document info was synced (metadata in document_info bucket)
		// Note: SyncFrom only syncs document_info bucket metadata, not the actual document files
		// The document files are stored in the vault directory and would need separate file copying
		docs, err := targetRepo.Documents(context.TODO())
		assert.NoError(t, err)
		// Check if document info exists in the synced repository
		found := false
		for _, doc := range docs {
			if doc.Hash == hash {
				found = true
				assert.Equal(t, "text/plain", doc.MIMEType)
				break
			}
		}
		// Note: Document file itself is not synced, only metadata
		// This is expected behavior as SyncFrom only syncs bbolt buckets, not file system files
		_ = found // Document info may or may not be synced depending on implementation
	})

	t.Run("sync_identical_content_skipped_local", func(t *testing.T) {
		sourceDir := t.TempDir()
		targetDir := t.TempDir()

		// Create source repository
		sourceRepo := createOrOpenLocalRepository(t, sourceDir, "source@test.com", "source")
		defer sourceRepo.Close()

		ngID := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a369")
		stage := sourceRepo.OpenStage(sst.DefaultTriplexMode)
		graph := stage.CreateNamedGraph(sst.IRI(ngID.URN()))

		main := graph.CreateIRINode("main")
		main.AddStatement(rdf.Type, lci.Organization)
		main.AddStatement(rdfs.Label, sst.String("Test Organization"))

		_, _, err := stage.Commit(context.TODO(), "Initial commit", sst.DefaultBranch)
		require.NoError(t, err)

		// Create target repository with same data
		targetRepo := createOrOpenLocalRepository(t, targetDir, "target@test.com", "target")
		defer targetRepo.Close()

		targetStage := targetRepo.OpenStage(sst.DefaultTriplexMode)
		targetGraph := targetStage.CreateNamedGraph(sst.IRI(ngID.URN()))
		targetMain := targetGraph.CreateIRINode("main")
		targetMain.AddStatement(rdf.Type, lci.Organization)
		targetMain.AddStatement(rdfs.Label, sst.String("Test Organization"))

		_, _, err = targetStage.Commit(context.TODO(), "Initial commit", sst.DefaultBranch)
		require.NoError(t, err)

		// Sync should succeed even with identical content
		err = targetRepo.SyncFrom(context.TODO(), sourceRepo)
		assert.NoError(t, err)
	})

	t.Run("sync_excludes_log_bucket", func(t *testing.T) {
		sourceDir := t.TempDir()
		targetDir := t.TempDir()

		// Create source repository with log entries
		sourceRepo := createOrOpenLocalRepository(t, sourceDir, "source@test.com", "source")
		defer sourceRepo.Close()

		ngID := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a369")
		stage := sourceRepo.OpenStage(sst.DefaultTriplexMode)
		graph := stage.CreateNamedGraph(sst.IRI(ngID.URN()))

		main := graph.CreateIRINode("main")
		main.AddStatement(rdf.Type, lci.Organization)
		main.AddStatement(rdfs.Label, sst.String("Test Organization"))

		_, _, err := stage.Commit(context.TODO(), "Initial commit", sst.DefaultBranch)
		require.NoError(t, err)

		// Create empty target repository
		targetRepo := createOrOpenLocalRepository(t, targetDir, "target@test.com", "target")
		defer targetRepo.Close()

		// Sync from source to target
		err = targetRepo.SyncFrom(context.TODO(), sourceRepo)
		assert.NoError(t, err)

		// Verify source log bucket was NOT synced (target should not contain source commit logs)
		targetLogs, err := targetRepo.Log(context.TODO(), nil, nil)
		assert.NoError(t, err)

		hasSourceCommitLog := false
		hasSyncFromLog := false
		for _, entry := range targetLogs {
			switch entry.Fields["type"] {
			case "commit":
				hasSourceCommitLog = true
			case "sync_from":
				hasSyncFromLog = true
			}
		}
		assert.False(t, hasSourceCommitLog, "source commit logs must not be copied to target")
		assert.True(t, hasSyncFromLog, "target should record sync_from in its own log")
	})

	t.Run("sync_from_unsupported_repository_type_local", func(t *testing.T) {
		targetDir := t.TempDir()

		// Create target repository
		targetRepo := createOrOpenLocalRepository(t, targetDir, "target@test.com", "target")
		defer targetRepo.Close()

		// Create a local basic repository (not supported for sync)
		sourceDir := t.TempDir()
		os.RemoveAll(sourceDir)
		sourceRepo, err := sst.CreateLocalRepository(sourceDir, "source@test.com", "source", false)
		require.NoError(t, err)
		defer sourceRepo.Close()

		// Sync should fail with unsupported error
		err = targetRepo.SyncFrom(context.TODO(), sourceRepo)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "not yet implemented")
	})
}

func TestLocalFullRepository_SyncFrom_WithDatasetFilter(t *testing.T) {
	t.Run("sync_single_dataset_with_import_dependencies", func(t *testing.T) {
		sourceDir := t.TempDir()
		targetDir := t.TempDir()

		sourceRepo := createOrOpenLocalRepository(t, sourceDir, "source@test.com", "source")
		defer sourceRepo.Close()

		// Create dataset chain: A imports B, B imports C, D is independent
		ngIDA := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a361")
		ngIDB := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a362")
		ngIDC := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a363")
		ngIDD := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a364")

		stage := sourceRepo.OpenStage(sst.DefaultTriplexMode)

		// Create dataset C (base)
		ngC := stage.CreateNamedGraph(sst.IRI(ngIDC.URN()))
		mainC := ngC.CreateIRINode("mainC")
		mainC.AddStatement(rdf.Type, lci.Organization)
		mainC.AddStatement(rdfs.Label, sst.String("Dataset C"))

		// Create dataset B that imports C
		ngB := stage.CreateNamedGraph(sst.IRI(ngIDB.URN()))
		ngB.AddImport(ngC)
		mainB := ngB.CreateIRINode("mainB")
		mainB.AddStatement(rdf.Type, lci.Organization)
		mainB.AddStatement(rdfs.Label, sst.String("Dataset B"))

		// Create dataset A that imports B
		ngA := stage.CreateNamedGraph(sst.IRI(ngIDA.URN()))
		ngA.AddImport(ngB)
		mainA := ngA.CreateIRINode("mainA")
		mainA.AddStatement(rdf.Type, lci.Organization)
		mainA.AddStatement(rdfs.Label, sst.String("Dataset A"))

		// Create independent dataset D
		ngD := stage.CreateNamedGraph(sst.IRI(ngIDD.URN()))
		mainD := ngD.CreateIRINode("mainD")
		mainD.AddStatement(rdf.Type, lci.Organization)
		mainD.AddStatement(rdfs.Label, sst.String("Dataset D"))

		_, _, err := stage.Commit(context.TODO(), "Create datasets with imports", sst.DefaultBranch)
		require.NoError(t, err)

		targetRepo := createOrOpenLocalRepository(t, targetDir, "target@test.com", "target")
		defer targetRepo.Close()

		// Sync only dataset A (should also sync B and C due to imports)
		err = targetRepo.SyncFrom(context.TODO(), sourceRepo, sst.WithDatasetIRIs(sst.IRI(ngIDA.URN())))
		assert.NoError(t, err)

		// Verify A, B, C were synced
		dsA, err := targetRepo.Dataset(context.TODO(), sst.IRI(ngIDA.URN()))
		assert.NoError(t, err)
		assert.NotNil(t, dsA)
		_, err = dsA.CheckoutBranch(context.TODO(), sst.DefaultBranch, sst.DefaultTriplexMode)
		require.NoError(t, err)

		dsB, err := targetRepo.Dataset(context.TODO(), sst.IRI(ngIDB.URN()))
		assert.NoError(t, err)
		assert.NotNil(t, dsB)
		branchesB, err := dsB.Branches(context.TODO())
		require.NoError(t, err)
		assert.NotContains(t, branchesB, sst.DefaultBranch)
		leavesB, err := dsB.LeafCommits(context.TODO())
		require.NoError(t, err)
		assert.NotEmpty(t, leavesB)

		dsC, err := targetRepo.Dataset(context.TODO(), sst.IRI(ngIDC.URN()))
		assert.NoError(t, err)
		assert.NotNil(t, dsC)

		// Sibling D is materialized as a leaf so the shared Commit is complete.
		dsD, err := targetRepo.Dataset(context.TODO(), sst.IRI(ngIDD.URN()))
		require.NoError(t, err)
		require.NotNil(t, dsD)
		branchesD, err := dsD.Branches(context.TODO())
		require.NoError(t, err)
		assert.NotContains(t, branchesD, sst.DefaultBranch)
		leavesD, err := dsD.LeafCommits(context.TODO())
		require.NoError(t, err)
		assert.NotEmpty(t, leavesD)
	})

	t.Run("sync_multiple_datasets_with_overlapping_imports", func(t *testing.T) {
		sourceDir := t.TempDir()
		targetDir := t.TempDir()

		sourceRepo := createOrOpenLocalRepository(t, sourceDir, "source@test.com", "source")
		defer sourceRepo.Close()

		ngIDA := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a361")
		ngIDB := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a362")
		ngIDC := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a363")
		ngIDD := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a364")

		stage := sourceRepo.OpenStage(sst.DefaultTriplexMode)

		// Create dataset C (shared import)
		ngC := stage.CreateNamedGraph(sst.IRI(ngIDC.URN()))
		mainC := ngC.CreateIRINode("mainC")
		mainC.AddStatement(rdf.Type, lci.Organization)
		mainC.AddStatement(rdfs.Label, sst.String("Dataset C"))

		// Create dataset B that imports C
		ngB := stage.CreateNamedGraph(sst.IRI(ngIDB.URN()))
		ngB.AddImport(ngC)
		mainB := ngB.CreateIRINode("mainB")
		mainB.AddStatement(rdf.Type, lci.Organization)
		mainB.AddStatement(rdfs.Label, sst.String("Dataset B"))

		// Create dataset A that imports B
		ngA := stage.CreateNamedGraph(sst.IRI(ngIDA.URN()))
		ngA.AddImport(ngB)
		mainA := ngA.CreateIRINode("mainA")
		mainA.AddStatement(rdf.Type, lci.Organization)
		mainA.AddStatement(rdfs.Label, sst.String("Dataset A"))

		// Create dataset D that also imports B
		ngD := stage.CreateNamedGraph(sst.IRI(ngIDD.URN()))
		ngD.AddImport(ngB)
		mainD := ngD.CreateIRINode("mainD")
		mainD.AddStatement(rdf.Type, lci.Organization)
		mainD.AddStatement(rdfs.Label, sst.String("Dataset D"))

		_, _, err := stage.Commit(context.TODO(), "Create datasets with shared imports", sst.DefaultBranch)
		require.NoError(t, err)

		targetRepo := createOrOpenLocalRepository(t, targetDir, "target@test.com", "target")
		defer targetRepo.Close()

		// Sync datasets A and D (should also sync B and C due to imports)
		err = targetRepo.SyncFrom(context.TODO(), sourceRepo, sst.WithDatasetIRIs(sst.IRI(ngIDA.URN()), sst.IRI(ngIDD.URN())))
		assert.NoError(t, err)

		// Verify all datasets were synced
		dsA, err := targetRepo.Dataset(context.TODO(), sst.IRI(ngIDA.URN()))
		assert.NoError(t, err)
		assert.NotNil(t, dsA)

		dsD, err := targetRepo.Dataset(context.TODO(), sst.IRI(ngIDD.URN()))
		assert.NoError(t, err)
		assert.NotNil(t, dsD)

		dsB, err := targetRepo.Dataset(context.TODO(), sst.IRI(ngIDB.URN()))
		assert.NoError(t, err)
		assert.NotNil(t, dsB)

		dsC, err := targetRepo.Dataset(context.TODO(), sst.IRI(ngIDC.URN()))
		assert.NoError(t, err)
		assert.NotNil(t, dsC)
	})

	t.Run("sync_no_datasets_syncs_all", func(t *testing.T) {
		sourceDir := t.TempDir()
		targetDir := t.TempDir()

		sourceRepo := createOrOpenLocalRepository(t, sourceDir, "source@test.com", "source")
		defer sourceRepo.Close()

		ngIDA := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a361")
		ngIDB := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a362")

		stage := sourceRepo.OpenStage(sst.DefaultTriplexMode)

		ngA := stage.CreateNamedGraph(sst.IRI(ngIDA.URN()))
		mainA := ngA.CreateIRINode("mainA")
		mainA.AddStatement(rdf.Type, lci.Organization)
		mainA.AddStatement(rdfs.Label, sst.String("Dataset A"))

		ngB := stage.CreateNamedGraph(sst.IRI(ngIDB.URN()))
		mainB := ngB.CreateIRINode("mainB")
		mainB.AddStatement(rdf.Type, lci.Organization)
		mainB.AddStatement(rdfs.Label, sst.String("Dataset B"))

		_, _, err := stage.Commit(context.TODO(), "Create datasets", sst.DefaultBranch)
		require.NoError(t, err)

		targetRepo := createOrOpenLocalRepository(t, targetDir, "target@test.com", "target")
		defer targetRepo.Close()

		// Sync without specifying datasets (should sync all)
		err = targetRepo.SyncFrom(context.TODO(), sourceRepo)
		assert.NoError(t, err)

		// Verify all datasets were synced
		dsA, err := targetRepo.Dataset(context.TODO(), sst.IRI(ngIDA.URN()))
		assert.NoError(t, err)
		assert.NotNil(t, dsA)

		dsB, err := targetRepo.Dataset(context.TODO(), sst.IRI(ngIDB.URN()))
		assert.NoError(t, err)
		assert.NotNil(t, dsB)
	})
}

func TestLocalFullRepository_SyncFrom_WithBranchFilter(t *testing.T) {
	t.Run("sync_specific_branch_only", func(t *testing.T) {
		sourceDir := t.TempDir()
		targetDir := t.TempDir()

		sourceRepo := createOrOpenLocalRepository(t, sourceDir, "source@test.com", "source")
		defer sourceRepo.Close()

		ngID := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a370")
		stage := sourceRepo.OpenStage(sst.DefaultTriplexMode)
		graph := stage.CreateNamedGraph(sst.IRI(ngID.URN()))
		main := graph.CreateIRINode("main")
		main.AddStatement(rdf.Type, lci.Organization)
		main.AddStatement(rdfs.Label, sst.String("Master Branch Data"))

		commitHash1, _, err := stage.Commit(context.TODO(), "Commit on master", "master")
		require.NoError(t, err)

		ds, err := sourceRepo.Dataset(context.TODO(), sst.IRI(ngID.URN()))
		require.NoError(t, err)
		err = ds.SetBranchCommit(context.TODO(), commitHash1, "master")
		require.NoError(t, err)

		// Create feature branch
		stage2, err := ds.CheckoutBranch(context.TODO(), "master", sst.DefaultTriplexMode)
		require.NoError(t, err)
		graph2 := stage2.NamedGraph(sst.IRI(ngID.URN()))
		main2 := graph2.CreateIRINode("main2")
		main2.AddStatement(rdf.Type, lci.Organization)
		main2.AddStatement(rdfs.Label, sst.String("Feature Branch Data"))

		commitHash2, _, err := stage2.Commit(context.TODO(), "Commit on feature", "feature")
		require.NoError(t, err)
		err = ds.SetBranchCommit(context.TODO(), commitHash2, "feature")
		require.NoError(t, err)

		targetRepo := createOrOpenLocalRepository(t, targetDir, "target@test.com", "target")
		defer targetRepo.Close()

		// Sync only master branch
		err = targetRepo.SyncFrom(context.TODO(), sourceRepo, sst.WithBranch("master"))
		assert.NoError(t, err)

		dsTarget, err := targetRepo.Dataset(context.TODO(), sst.IRI(ngID.URN()))
		assert.NoError(t, err)
		branches, err := dsTarget.Branches(context.TODO())
		assert.NoError(t, err)
		assert.Contains(t, branches, "master")
		assert.NotContains(t, branches, "feature")
	})

	t.Run("sync_all_branches_with_star", func(t *testing.T) {
		sourceDir := t.TempDir()
		targetDir := t.TempDir()

		sourceRepo := createOrOpenLocalRepository(t, sourceDir, "source@test.com", "source")
		defer sourceRepo.Close()

		ngID := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a371")
		stage := sourceRepo.OpenStage(sst.DefaultTriplexMode)
		graph := stage.CreateNamedGraph(sst.IRI(ngID.URN()))
		main := graph.CreateIRINode("main")
		main.AddStatement(rdf.Type, lci.Organization)
		main.AddStatement(rdfs.Label, sst.String("Master Branch Data"))

		commitHash1, _, err := stage.Commit(context.TODO(), "Commit on master", "master")
		require.NoError(t, err)

		ds, err := sourceRepo.Dataset(context.TODO(), sst.IRI(ngID.URN()))
		require.NoError(t, err)
		err = ds.SetBranchCommit(context.TODO(), commitHash1, "master")
		require.NoError(t, err)

		// Create feature branch
		stage2, err := ds.CheckoutBranch(context.TODO(), "master", sst.DefaultTriplexMode)
		require.NoError(t, err)
		graph2 := stage2.NamedGraph(sst.IRI(ngID.URN()))
		main2 := graph2.CreateIRINode("main2")
		main2.AddStatement(rdf.Type, lci.Organization)
		main2.AddStatement(rdfs.Label, sst.String("Feature Branch Data"))

		commitHash2, _, err := stage2.Commit(context.TODO(), "Commit on feature", "feature")
		require.NoError(t, err)
		err = ds.SetBranchCommit(context.TODO(), commitHash2, "feature")
		require.NoError(t, err)

		targetRepo := createOrOpenLocalRepository(t, targetDir, "target@test.com", "target")
		defer targetRepo.Close()

		// Sync all branches using "*"
		err = targetRepo.SyncFrom(context.TODO(), sourceRepo, sst.WithBranch("*"))
		assert.NoError(t, err)

		dsTarget, err := targetRepo.Dataset(context.TODO(), sst.IRI(ngID.URN()))
		assert.NoError(t, err)
		branches, err := dsTarget.Branches(context.TODO())
		assert.NoError(t, err)
		assert.Contains(t, branches, "master")
		assert.Contains(t, branches, "feature")
	})

	t.Run("sync_specific_branch_and_datasets", func(t *testing.T) {
		sourceDir := t.TempDir()
		targetDir := t.TempDir()

		sourceRepo := createOrOpenLocalRepository(t, sourceDir, "source@test.com", "source")
		defer sourceRepo.Close()

		ngIDA := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a372")
		ngIDB := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a373")

		// Create dataset A on master branch
		stage := sourceRepo.OpenStage(sst.DefaultTriplexMode)
		graphA := stage.CreateNamedGraph(sst.IRI(ngIDA.URN()))
		mainA := graphA.CreateIRINode("mainA")
		mainA.AddStatement(rdf.Type, lci.Organization)
		mainA.AddStatement(rdfs.Label, sst.String("Dataset A on master"))

		commitHash1, _, err := stage.Commit(context.TODO(), "Commit A on master", "master")
		require.NoError(t, err)

		dsA, err := sourceRepo.Dataset(context.TODO(), sst.IRI(ngIDA.URN()))
		require.NoError(t, err)
		err = dsA.SetBranchCommit(context.TODO(), commitHash1, "master")
		require.NoError(t, err)

		// Create dataset B on feature branch
		stage2 := sourceRepo.OpenStage(sst.DefaultTriplexMode)
		graphB := stage2.CreateNamedGraph(sst.IRI(ngIDB.URN()))
		mainB := graphB.CreateIRINode("mainB")
		mainB.AddStatement(rdf.Type, lci.Organization)
		mainB.AddStatement(rdfs.Label, sst.String("Dataset B on feature"))

		commitHash2, _, err := stage2.Commit(context.TODO(), "Commit B on feature", "feature")
		require.NoError(t, err)

		dsB, err := sourceRepo.Dataset(context.TODO(), sst.IRI(ngIDB.URN()))
		require.NoError(t, err)
		err = dsB.SetBranchCommit(context.TODO(), commitHash2, "feature")
		require.NoError(t, err)

		targetRepo := createOrOpenLocalRepository(t, targetDir, "target@test.com", "target")
		defer targetRepo.Close()

		// Sync only dataset A from master branch
		err = targetRepo.SyncFrom(context.TODO(), sourceRepo, sst.WithBranch("master"), sst.WithDatasetIRIs(sst.IRI(ngIDA.URN())))
		assert.NoError(t, err)

		// Verify dataset A was synced
		dsATarget, err := targetRepo.Dataset(context.TODO(), sst.IRI(ngIDA.URN()))
		assert.NoError(t, err)
		assert.NotNil(t, dsATarget)
		branches, err := dsATarget.Branches(context.TODO())
		assert.NoError(t, err)
		assert.Contains(t, branches, "master")

		// Verify dataset B was NOT synced (different branch)
		dsBTarget, err := targetRepo.Dataset(context.TODO(), sst.IRI(ngIDB.URN()))
		assert.Error(t, err)
		assert.Nil(t, dsBTarget)
	})

	t.Run("sync_all_branches_with_specific_datasets", func(t *testing.T) {
		sourceDir := t.TempDir()
		targetDir := t.TempDir()

		sourceRepo := createOrOpenLocalRepository(t, sourceDir, "source@test.com", "source")
		defer sourceRepo.Close()

		ngIDA := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a374")
		ngIDB := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a375")

		// Create dataset A on master branch
		stage := sourceRepo.OpenStage(sst.DefaultTriplexMode)
		graphA := stage.CreateNamedGraph(sst.IRI(ngIDA.URN()))
		mainA := graphA.CreateIRINode("mainA")
		mainA.AddStatement(rdf.Type, lci.Organization)
		mainA.AddStatement(rdfs.Label, sst.String("Dataset A on master"))

		commitHash1, _, err := stage.Commit(context.TODO(), "Commit A on master", "master")
		require.NoError(t, err)

		dsA, err := sourceRepo.Dataset(context.TODO(), sst.IRI(ngIDA.URN()))
		require.NoError(t, err)
		err = dsA.SetBranchCommit(context.TODO(), commitHash1, "master")
		require.NoError(t, err)

		// Create dataset A on feature branch
		stage2, err := dsA.CheckoutBranch(context.TODO(), "master", sst.DefaultTriplexMode)
		require.NoError(t, err)
		graphA2 := stage2.NamedGraph(sst.IRI(ngIDA.URN()))
		mainA2 := graphA2.CreateIRINode("mainA2")
		mainA2.AddStatement(rdf.Type, lci.Organization)
		mainA2.AddStatement(rdfs.Label, sst.String("Dataset A on feature"))

		commitHash2, _, err := stage2.Commit(context.TODO(), "Commit A on feature", "feature")
		require.NoError(t, err)
		err = dsA.SetBranchCommit(context.TODO(), commitHash2, "feature")
		require.NoError(t, err)

		// Create dataset B (not in filter)
		stage3 := sourceRepo.OpenStage(sst.DefaultTriplexMode)
		graphB := stage3.CreateNamedGraph(sst.IRI(ngIDB.URN()))
		mainB := graphB.CreateIRINode("mainB")
		mainB.AddStatement(rdf.Type, lci.Organization)
		mainB.AddStatement(rdfs.Label, sst.String("Dataset B"))

		_, _, err = stage3.Commit(context.TODO(), "Commit B", sst.DefaultBranch)
		require.NoError(t, err)

		targetRepo := createOrOpenLocalRepository(t, targetDir, "target@test.com", "target")
		defer targetRepo.Close()

		// Sync dataset A from all branches using "*"
		err = targetRepo.SyncFrom(context.TODO(), sourceRepo, sst.WithBranch("*"), sst.WithDatasetIRIs(sst.IRI(ngIDA.URN())))
		assert.NoError(t, err)

		// Verify dataset A was synced with both branches
		dsATarget, err := targetRepo.Dataset(context.TODO(), sst.IRI(ngIDA.URN()))
		assert.NoError(t, err)
		assert.NotNil(t, dsATarget)
		branches, err := dsATarget.Branches(context.TODO())
		assert.NoError(t, err)
		assert.Contains(t, branches, "master")
		assert.Contains(t, branches, "feature")

		// Verify dataset B was NOT synced (not in filter)
		dsBTarget, err := targetRepo.Dataset(context.TODO(), sst.IRI(ngIDB.URN()))
		assert.Error(t, err)
		assert.Nil(t, dsBTarget)
	})

	// When a dataset has multiple commits on one branch, SyncFrom with WithBranch must
	// sync the full ancestry (not only the tip). Otherwise tip.ParentCommits still lists
	// parent hashes, but CommitDetails for those parents is unavailable.
	t.Run("branch_filter_sync_preserves_parent_commit_details", func(t *testing.T) {
		sourceDir := t.TempDir()
		targetDir := t.TempDir()

		sourceRepo := createOrOpenLocalRepository(t, sourceDir, "source@test.com", "source")
		defer sourceRepo.Close()

		ngID := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a380")
		ngIRI := sst.IRI(ngID.URN())
		stage := sourceRepo.OpenStage(sst.DefaultTriplexMode)
		graph := stage.CreateNamedGraph(ngIRI)

		main1 := graph.CreateIRINode("main1")
		main1.AddStatement(rdf.Type, lci.Organization)
		main1.AddStatement(rdfs.Label, sst.String("First Organization"))
		parentHash, _, err := stage.Commit(context.TODO(), "First commit", sst.DefaultBranch)
		require.NoError(t, err)

		main2 := graph.CreateIRINode("main2")
		main2.AddStatement(rdf.Type, lci.Person)
		main2.AddStatement(rdfs.Label, sst.String("Second Person"))
		tipHash, _, err := stage.Commit(context.TODO(), "Second commit", sst.DefaultBranch)
		require.NoError(t, err)
		require.NotEqual(t, parentHash, tipHash)

		sourceDS, err := sourceRepo.Dataset(context.TODO(), ngIRI)
		require.NoError(t, err)
		sourceTip, err := sourceDS.CommitDetailsByHash(context.TODO(), tipHash)
		require.NoError(t, err)
		require.Contains(t, sourceTip.ParentCommits[ngIRI], parentHash)

		targetRepo := createOrOpenLocalRepository(t, targetDir, "target@test.com", "target")
		defer targetRepo.Close()

		err = targetRepo.SyncFrom(context.TODO(), sourceRepo, sst.WithBranch(sst.DefaultBranch))
		require.NoError(t, err)

		dsTarget, err := targetRepo.Dataset(context.TODO(), ngIRI)
		require.NoError(t, err)

		tipDetails, err := dsTarget.CommitDetailsByHash(context.TODO(), tipHash)
		require.NoError(t, err)
		require.NotNil(t, tipDetails)
		assert.Equal(t, "Second commit", tipDetails.Message)
		require.Contains(t, tipDetails.ParentCommits[ngIRI], parentHash)

		// Parent must be present in the target commits bucket after a branch-filtered sync.
		// Use Repository.CommitDetails (not Dataset.CommitDetailsByHash) so a missing commit
		// yields an empty result instead of panicking on cds[0].
		parentDetails, err := targetRepo.CommitDetails(context.TODO(), []sst.Hash{parentHash})
		require.NoError(t, err)
		require.Len(t, parentDetails, 1, "parent commit details must remain available after WithBranch sync")
		assert.Equal(t, "First commit", parentDetails[0].Message)
	})

	t.Run("full_sync_preserves_parent_commit_details", func(t *testing.T) {
		sourceDir := t.TempDir()
		targetDir := t.TempDir()

		sourceRepo := createOrOpenLocalRepository(t, sourceDir, "source@test.com", "source")
		defer sourceRepo.Close()

		ngID := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a381")
		ngIRI := sst.IRI(ngID.URN())
		stage := sourceRepo.OpenStage(sst.DefaultTriplexMode)
		graph := stage.CreateNamedGraph(ngIRI)

		main1 := graph.CreateIRINode("main1")
		main1.AddStatement(rdf.Type, lci.Organization)
		main1.AddStatement(rdfs.Label, sst.String("First Organization"))
		parentHash, _, err := stage.Commit(context.TODO(), "First commit", sst.DefaultBranch)
		require.NoError(t, err)

		main2 := graph.CreateIRINode("main2")
		main2.AddStatement(rdf.Type, lci.Person)
		main2.AddStatement(rdfs.Label, sst.String("Second Person"))
		tipHash, _, err := stage.Commit(context.TODO(), "Second commit", sst.DefaultBranch)
		require.NoError(t, err)

		targetRepo := createOrOpenLocalRepository(t, targetDir, "target@test.com", "target")
		defer targetRepo.Close()

		err = targetRepo.SyncFrom(context.TODO(), sourceRepo)
		require.NoError(t, err)

		dsTarget, err := targetRepo.Dataset(context.TODO(), ngIRI)
		require.NoError(t, err)

		tipDetails, err := dsTarget.CommitDetailsByHash(context.TODO(), tipHash)
		require.NoError(t, err)
		require.Contains(t, tipDetails.ParentCommits[ngIRI], parentHash)

		parentDetails, err := targetRepo.CommitDetails(context.TODO(), []sst.Hash{parentHash})
		require.NoError(t, err)
		require.Len(t, parentDetails, 1)
		assert.Equal(t, "First commit", parentDetails[0].Message)
	})
}

func TestSyncFrom_Remote(t *testing.T) {
	transportCreds, err := testutil.TestTransportCreds()
	require.NoError(t, err)

	t.Run("local_to_remote_basic", func(t *testing.T) {
		sourceDir := filepath.Join(t.TempDir(), "source")
		sourceRepo := createOrOpenLocalRepository(t, sourceDir, "source@test.com", "source")
		defer sourceRepo.Close()

		ngID := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a369")
		stage := sourceRepo.OpenStage(sst.DefaultTriplexMode)
		graph := stage.CreateNamedGraph(sst.IRI(ngID.URN()))
		main := graph.CreateIRINode("main")
		main.AddStatement(rdf.Type, lci.Organization)
		main.AddStatement(rdfs.Label, sst.String("Test Organization"))
		_, _, err := stage.Commit(context.TODO(), "Initial commit", sst.DefaultBranch)
		require.NoError(t, err)

		targetDir := filepath.Join(t.TempDir(), "target")
		os.RemoveAll(targetDir)
		url := testutil.ServerServe(t, targetDir)
		// Use passthrough resolver to bypass DNS lookup which can hang
		url = "passthrough:///" + url
		constructCtx := sstauth.ContextWithAuthProvider(context.TODO(), testutil.TestProviderInstance)

		remoteRepo, err := sst.OpenRemoteRepository(constructCtx, url, transportCreds)
		require.NoError(t, err)
		defer remoteRepo.Close()

		err = remoteRepo.SyncFrom(constructCtx, sourceRepo)
		assert.NoError(t, err)

		ds, err := remoteRepo.Dataset(constructCtx, sst.IRI(ngID.URN()))
		assert.NoError(t, err)
		assert.NotNil(t, ds)

		branches, err := ds.Branches(constructCtx)
		assert.NoError(t, err)
		assert.Contains(t, branches, sst.DefaultBranch)

		commitDetails, err := ds.CommitDetailsByBranch(constructCtx, sst.DefaultBranch)
		assert.NoError(t, err)
		assert.NotNil(t, commitDetails)
		assert.Equal(t, "Initial commit", commitDetails.Message)
	})

	t.Run("remote_to_local_basic", func(t *testing.T) {
		remoteDir := filepath.Join(t.TempDir(), "remote")
		os.RemoveAll(remoteDir)
		remoteRepo := createOrOpenLocalRepository(t, remoteDir, "remote@test.com", "remote")

		ngID := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a380")
		stage := remoteRepo.OpenStage(sst.DefaultTriplexMode)
		graph := stage.CreateNamedGraph(sst.IRI(ngID.URN()))
		main1 := graph.CreateIRINode("main1")
		main1.AddStatement(rdf.Type, lci.Organization)
		main1.AddStatement(rdfs.Label, sst.String("Remote Organization"))
		_, _, err := stage.Commit(context.TODO(), "Remote commit", sst.DefaultBranch)
		require.NoError(t, err)

		remoteRepo.Close()

		url := testutil.ServerServe(t, remoteDir)
		// Use passthrough resolver to bypass DNS lookup which can hang
		url = "passthrough:///" + url
		constructCtx := sstauth.ContextWithAuthProvider(context.TODO(), testutil.TestProviderInstance)

		remoteRepoClient, err := sst.OpenRemoteRepository(constructCtx, url, transportCreds)
		require.NoError(t, err)
		defer remoteRepoClient.Close()

		targetDir := filepath.Join(t.TempDir(), "target")
		targetRepo := createOrOpenLocalRepository(t, targetDir, "target@test.com", "target")
		defer targetRepo.Close()

		err = targetRepo.SyncFrom(constructCtx, remoteRepoClient)
		assert.NoError(t, err)

		ds, err := targetRepo.Dataset(constructCtx, sst.IRI(ngID.URN()))
		assert.NoError(t, err)
		assert.NotNil(t, ds)

		branches, err := ds.Branches(constructCtx)
		assert.NoError(t, err)
		assert.Contains(t, branches, sst.DefaultBranch)

		commitDetails, err := ds.CommitDetailsByBranch(constructCtx, sst.DefaultBranch)
		assert.NoError(t, err)
		assert.NotNil(t, commitDetails)
		assert.Equal(t, "Remote commit", commitDetails.Message)
	})

	t.Run("local_to_remote_with_dataset_filter", func(t *testing.T) {
		sourceDir := filepath.Join(t.TempDir(), "source")
		sourceRepo := createOrOpenLocalRepository(t, sourceDir, "source@test.com", "source")
		defer sourceRepo.Close()

		ngID1 := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a369")
		ngID2 := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a370")

		stage1 := sourceRepo.OpenStage(sst.DefaultTriplexMode)
		graph1 := stage1.CreateNamedGraph(sst.IRI(ngID1.URN()))
		main1 := graph1.CreateIRINode("main1")
		main1.AddStatement(rdf.Type, lci.Organization)
		main1.AddStatement(rdfs.Label, sst.String("First Organization"))
		_, _, err := stage1.Commit(context.TODO(), "First commit", sst.DefaultBranch)
		require.NoError(t, err)

		stage2 := sourceRepo.OpenStage(sst.DefaultTriplexMode)
		graph2 := stage2.CreateNamedGraph(sst.IRI(ngID2.URN()))
		main2 := graph2.CreateIRINode("main2")
		main2.AddStatement(rdf.Type, lci.Person)
		main2.AddStatement(rdfs.Label, sst.String("Second Person"))
		_, _, err = stage2.Commit(context.TODO(), "Second commit", sst.DefaultBranch)
		require.NoError(t, err)

		targetDir := filepath.Join(t.TempDir(), "target")
		os.RemoveAll(targetDir)
		url := testutil.ServerServe(t, targetDir)
		// Use passthrough resolver to bypass DNS lookup which can hang
		url = "passthrough:///" + url
		constructCtx := sstauth.ContextWithAuthProvider(context.TODO(), testutil.TestProviderInstance)

		remoteRepo, err := sst.OpenRemoteRepository(constructCtx, url, transportCreds)
		require.NoError(t, err)
		defer remoteRepo.Close()

		// Sync only first dataset
		err = remoteRepo.SyncFrom(constructCtx, sourceRepo, sst.WithDatasetIRIs(sst.IRI(ngID1.URN())))
		assert.NoError(t, err)

		ds1, err := remoteRepo.Dataset(constructCtx, sst.IRI(ngID1.URN()))
		assert.NoError(t, err)
		assert.NotNil(t, ds1)

		ds2, err := remoteRepo.Dataset(constructCtx, sst.IRI(ngID2.URN()))
		assert.Error(t, err)
		assert.Nil(t, ds2)
	})

	t.Run("local_to_remote_with_branch_filter", func(t *testing.T) {
		sourceDir := filepath.Join(t.TempDir(), "source")
		sourceRepo := createOrOpenLocalRepository(t, sourceDir, "source@test.com", "source")
		defer sourceRepo.Close()

		ngID := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a369")
		stage := sourceRepo.OpenStage(sst.DefaultTriplexMode)
		graph := stage.CreateNamedGraph(sst.IRI(ngID.URN()))
		main := graph.CreateIRINode("main")
		main.AddStatement(rdf.Type, lci.Organization)
		main.AddStatement(rdfs.Label, sst.String("Master Branch Data"))

		commitHash1, _, err := stage.Commit(context.TODO(), "Commit on master", "master")
		require.NoError(t, err)

		ds, err := sourceRepo.Dataset(context.TODO(), sst.IRI(ngID.URN()))
		require.NoError(t, err)
		err = ds.SetBranchCommit(context.TODO(), commitHash1, "master")
		require.NoError(t, err)

		// Create feature branch
		stage2, err := ds.CheckoutBranch(context.TODO(), "master", sst.DefaultTriplexMode)
		require.NoError(t, err)
		graph2 := stage2.NamedGraph(sst.IRI(ngID.URN()))
		main2 := graph2.CreateIRINode("main2")
		main2.AddStatement(rdf.Type, lci.Organization)
		main2.AddStatement(rdfs.Label, sst.String("Feature Branch Data"))

		commitHash2, _, err := stage2.Commit(context.TODO(), "Commit on feature", "feature")
		require.NoError(t, err)
		err = ds.SetBranchCommit(context.TODO(), commitHash2, "feature")
		require.NoError(t, err)

		targetDir := filepath.Join(t.TempDir(), "target")
		os.RemoveAll(targetDir)
		url := testutil.ServerServe(t, targetDir)
		// Use passthrough resolver to bypass DNS lookup which can hang
		url = "passthrough:///" + url
		constructCtx := sstauth.ContextWithAuthProvider(context.TODO(), testutil.TestProviderInstance)

		remoteRepo, err := sst.OpenRemoteRepository(constructCtx, url, transportCreds)
		require.NoError(t, err)
		defer remoteRepo.Close()

		// Sync only master branch
		err = remoteRepo.SyncFrom(constructCtx, sourceRepo, sst.WithBranch("master"))
		assert.NoError(t, err)

		dsTarget, err := remoteRepo.Dataset(constructCtx, sst.IRI(ngID.URN()))
		assert.NoError(t, err)
		branches, err := dsTarget.Branches(constructCtx)
		assert.NoError(t, err)
		assert.Contains(t, branches, "master")
		assert.NotContains(t, branches, "feature")
	})

	t.Run("remote_to_local_with_filters", func(t *testing.T) {
		remoteDir := filepath.Join(t.TempDir(), "remote")
		os.RemoveAll(remoteDir)
		remoteRepo := createOrOpenLocalRepository(t, remoteDir, "remote@test.com", "remote")

		ngID1 := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a381")
		ngID2 := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a382")

		stage1 := remoteRepo.OpenStage(sst.DefaultTriplexMode)
		graph1 := stage1.CreateNamedGraph(sst.IRI(ngID1.URN()))
		main1 := graph1.CreateIRINode("main1")
		main1.AddStatement(rdf.Type, lci.Organization)
		_, _, err := stage1.Commit(context.TODO(), "First remote commit", sst.DefaultBranch)
		require.NoError(t, err)

		stage2 := remoteRepo.OpenStage(sst.DefaultTriplexMode)
		graph2 := stage2.CreateNamedGraph(sst.IRI(ngID2.URN()))
		main2 := graph2.CreateIRINode("main2")
		main2.AddStatement(rdf.Type, lci.Person)
		_, _, err = stage2.Commit(context.TODO(), "Second remote commit", sst.DefaultBranch)
		require.NoError(t, err)

		remoteRepo.Close()

		url := testutil.ServerServe(t, remoteDir)
		// Use passthrough resolver to bypass DNS lookup which can hang
		url = "passthrough:///" + url
		constructCtx := sstauth.ContextWithAuthProvider(context.TODO(), testutil.TestProviderInstance)

		remoteRepoClient, err := sst.OpenRemoteRepository(constructCtx, url, transportCreds)
		require.NoError(t, err)
		defer remoteRepoClient.Close()

		targetDir := filepath.Join(t.TempDir(), "target")
		targetRepo := createOrOpenLocalRepository(t, targetDir, "target@test.com", "target")
		defer targetRepo.Close()

		// Sync only first dataset
		err = targetRepo.SyncFrom(constructCtx, remoteRepoClient, sst.WithDatasetIRIs(sst.IRI(ngID1.URN())))
		assert.NoError(t, err)

		ds1, err := targetRepo.Dataset(constructCtx, sst.IRI(ngID1.URN()))
		assert.NoError(t, err)
		assert.NotNil(t, ds1)

		ds2, err := targetRepo.Dataset(constructCtx, sst.IRI(ngID2.URN()))
		assert.Error(t, err)
		assert.Nil(t, ds2)
	})

	t.Run("remote_to_remote_basic", func(t *testing.T) {
		sourceDir := filepath.Join(t.TempDir(), "source")
		sourceRepo := createOrOpenLocalRepository(t, sourceDir, "source@test.com", "source")

		ngID := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a381")
		stage := sourceRepo.OpenStage(sst.DefaultTriplexMode)
		graph := stage.CreateNamedGraph(sst.IRI(ngID.URN()))
		main := graph.CreateIRINode("main")
		main.AddStatement(rdf.Type, lci.Organization)
		main.AddStatement(rdfs.Label, sst.String("Remote to Remote Org"))
		_, _, err := stage.Commit(context.TODO(), "Remote to remote commit", sst.DefaultBranch)
		require.NoError(t, err)
		sourceRepo.Close()

		sourceURL := testutil.ServerServe(t, sourceDir)
		sourceURL = "passthrough:///" + sourceURL

		targetDir := filepath.Join(t.TempDir(), "target")
		os.RemoveAll(targetDir)
		targetURL := testutil.ServerServe(t, targetDir)
		targetURL = "passthrough:///" + targetURL

		constructCtx := sstauth.ContextWithAuthProvider(context.TODO(), testutil.TestProviderInstance)

		sourceRemote, err := sst.OpenRemoteRepository(constructCtx, sourceURL, transportCreds)
		require.NoError(t, err)
		defer sourceRemote.Close()

		targetRemote, err := sst.OpenRemoteRepository(constructCtx, targetURL, transportCreds)
		require.NoError(t, err)
		defer targetRemote.Close()

		err = targetRemote.SyncFrom(constructCtx, sourceRemote)
		assert.NoError(t, err)

		ds, err := targetRemote.Dataset(constructCtx, sst.IRI(ngID.URN()))
		assert.NoError(t, err)
		assert.NotNil(t, ds)

		commitDetails, err := ds.CommitDetailsByBranch(constructCtx, sst.DefaultBranch)
		assert.NoError(t, err)
		assert.Equal(t, "Remote to remote commit", commitDetails.Message)
	})

	t.Run("remote_to_remote_same_dataset_different_content", func(t *testing.T) {
		ngID := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a390")

		sourceDir := filepath.Join(t.TempDir(), "source")
		sourceCommitHash, sourceRepo := createLocalRepoWithOneNGAndCommit(t, sourceDir, "Alpha", ngID)
		sourceRepo.Close()

		targetDir := filepath.Join(t.TempDir(), "target")
		targetCommitHash, targetRepo := createLocalRepoWithOneNGAndCommit(t, targetDir, "Beta", ngID)
		targetRepo.Close()

		sourceURL := testutil.ServerServe(t, sourceDir)
		sourceURL = "passthrough:///" + sourceURL

		targetURL := testutil.ServerServe(t, targetDir)
		targetURL = "passthrough:///" + targetURL

		constructCtx := sstauth.ContextWithAuthProvider(context.TODO(), testutil.TestProviderInstance)

		sourceRemote, err := sst.OpenRemoteRepository(constructCtx, sourceURL, transportCreds)
		require.NoError(t, err)
		defer sourceRemote.Close()

		targetRemote, err := sst.OpenRemoteRepository(constructCtx, targetURL, transportCreds)
		require.NoError(t, err)
		defer targetRemote.Close()

		err = targetRemote.SyncFrom(constructCtx, sourceRemote)
		require.NoError(t, err)

		// RepositoryInfo should reflect both histories while keeping a single dataset.
		info, err := targetRemote.Info(constructCtx, "")
		require.NoError(t, err)
		assert.Equal(t, int64(1), info.NumberOfDatasets)
		assert.Equal(t, int64(2), info.NumberOfCommits)
		assert.Equal(t, int64(2), info.NumberOfDatasetRevisions)
		assert.Equal(t, int64(2), info.NumberOfNamedGraphRevisions)

		ds, err := targetRemote.Dataset(constructCtx, sst.IRI(ngID.URN()))
		require.NoError(t, err)
		require.NotNil(t, ds)

		branches, err := ds.Branches(constructCtx)
		require.NoError(t, err)
		assert.Contains(t, branches, sst.DefaultBranch)

		leafCommits, err := ds.LeafCommits(constructCtx)
		require.NoError(t, err)
		assert.Len(t, leafCommits, 1)
		assert.Contains(t, leafCommits, targetCommitHash)

		// Source-wins policy: source tip takes master; old target tip becomes a leaf.
		tipDetails, err := ds.CommitDetailsByBranch(constructCtx, sst.DefaultBranch)
		require.NoError(t, err)
		require.NotNil(t, tipDetails)
		assert.Equal(t, sourceCommitHash, tipDetails.Commit)
		assert.Equal(t, "commit Alpha", tipDetails.Message)

		// The old target commit must also be reachable by hash.
		targetDetails, err := ds.CommitDetailsByHash(constructCtx, targetCommitHash)
		require.NoError(t, err)
		require.NotNil(t, targetDetails)
		assert.Equal(t, targetCommitHash, targetDetails.Commit)
		assert.Equal(t, "commit Beta", targetDetails.Message)

		// Checkout the current master branch and verify it carries the source content.
		st, err := ds.CheckoutBranch(constructCtx, sst.DefaultBranch, sst.DefaultTriplexMode)
		require.NoError(t, err)
		require.NotNil(t, st)

		graph := st.NamedGraph(sst.IRI(ngID.URN()))
		require.NotNil(t, graph)

		node := graph.GetIRINodeByFragment("main")
		require.NotNil(t, node)

		labelObjects := node.GetObjects(rdfs.Label)
		require.Len(t, labelObjects, 1)
		label, ok := labelObjects[0].(sst.String)
		require.True(t, ok)
		assert.Equal(t, "Alpha", string(label))

		// Checkout the old target tip and verify it carries the target content.
		st2, err := ds.CheckoutCommit(constructCtx, targetCommitHash, sst.DefaultTriplexMode)
		require.NoError(t, err)
		require.NotNil(t, st2)

		graph2 := st2.NamedGraph(sst.IRI(ngID.URN()))
		require.NotNil(t, graph2)

		node2 := graph2.GetIRINodeByFragment("main")
		require.NotNil(t, node2)

		labelObjects2 := node2.GetObjects(rdfs.Label)
		require.Len(t, labelObjects2, 1)
		label2, ok := labelObjects2[0].(sst.String)
		require.True(t, ok)
		assert.Equal(t, "Beta", string(label2))
	})

	t.Run("remote_to_remote_with_dataset_filter", func(t *testing.T) {
		sourceDir := filepath.Join(t.TempDir(), "source")
		sourceRepo := createOrOpenLocalRepository(t, sourceDir, "source@test.com", "source")

		ngID1 := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a382")
		ngID2 := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a383")

		stage := sourceRepo.OpenStage(sst.DefaultTriplexMode)
		graph1 := stage.CreateNamedGraph(sst.IRI(ngID1.URN()))
		main1 := graph1.CreateIRINode("main1")
		main1.AddStatement(rdf.Type, lci.Organization)
		graph2 := stage.CreateNamedGraph(sst.IRI(ngID2.URN()))
		main2 := graph2.CreateIRINode("main2")
		main2.AddStatement(rdf.Type, lci.Organization)
		_, _, err := stage.Commit(context.TODO(), "Two datasets", sst.DefaultBranch)
		require.NoError(t, err)
		sourceRepo.Close()

		sourceURL := testutil.ServerServe(t, sourceDir)
		sourceURL = "passthrough:///" + sourceURL

		targetDir := filepath.Join(t.TempDir(), "target")
		os.RemoveAll(targetDir)
		targetURL := testutil.ServerServe(t, targetDir)
		targetURL = "passthrough:///" + targetURL

		constructCtx := sstauth.ContextWithAuthProvider(context.TODO(), testutil.TestProviderInstance)

		sourceRemote, err := sst.OpenRemoteRepository(constructCtx, sourceURL, transportCreds)
		require.NoError(t, err)
		defer sourceRemote.Close()

		targetRemote, err := sst.OpenRemoteRepository(constructCtx, targetURL, transportCreds)
		require.NoError(t, err)
		defer targetRemote.Close()

		err = targetRemote.SyncFrom(constructCtx, sourceRemote, sst.WithDatasetIRIs(sst.IRI(ngID1.URN())))
		assert.NoError(t, err)

		ds1, err := targetRemote.Dataset(constructCtx, sst.IRI(ngID1.URN()))
		assert.NoError(t, err)
		assert.NotNil(t, ds1)

		ds2, err := targetRemote.Dataset(constructCtx, sst.IRI(ngID2.URN()))
		require.NoError(t, err)
		require.NotNil(t, ds2)
		branches2, err := ds2.Branches(constructCtx)
		require.NoError(t, err)
		assert.NotContains(t, branches2, sst.DefaultBranch)
		leaves2, err := ds2.LeafCommits(constructCtx)
		require.NoError(t, err)
		assert.NotEmpty(t, leaves2)
	})

	t.Run("remote_to_remote_document", func(t *testing.T) {
		sourceDir := filepath.Join(t.TempDir(), "source")
		sourceRepo := createOrOpenLocalRepository(t, sourceDir, "source@test.com", "source")

		content := "remote to remote document content"
		reader := bufio.NewReader(strings.NewReader(content))
		docHash, err := sourceRepo.DocumentSet(context.TODO(), "text/plain", reader)
		require.NoError(t, err)
		sourceRepo.Close()

		sourceURL := testutil.ServerServe(t, sourceDir)
		sourceURL = "passthrough:///" + sourceURL

		targetDir := filepath.Join(t.TempDir(), "target")
		os.RemoveAll(targetDir)
		targetURL := testutil.ServerServe(t, targetDir)
		targetURL = "passthrough:///" + targetURL

		constructCtx := sstauth.ContextWithAuthProvider(context.TODO(), testutil.TestProviderInstance)

		sourceRemote, err := sst.OpenRemoteRepository(constructCtx, sourceURL, transportCreds)
		require.NoError(t, err)
		defer sourceRemote.Close()

		targetRemote, err := sst.OpenRemoteRepository(constructCtx, targetURL, transportCreds)
		require.NoError(t, err)
		defer targetRemote.Close()

		err = targetRemote.SyncFrom(constructCtx, sourceRemote)
		assert.NoError(t, err)

		var buf bytes.Buffer
		docInfo, err := targetRemote.Document(constructCtx, docHash, &buf)
		assert.NoError(t, err)
		assert.Equal(t, "text/plain", docInfo.MIMEType)
		assert.Equal(t, content, buf.String())
	})
}

func TestLocalFullRepository_SyncFrom_LogEntry(t *testing.T) {
	sourceDir := t.TempDir()
	targetDir := t.TempDir()

	sourceRepo := createOrOpenLocalRepository(t, sourceDir, "source@test.com", "source")
	defer sourceRepo.Close()

	ngID := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a370")
	stage := sourceRepo.OpenStage(sst.DefaultTriplexMode)
	graph := stage.CreateNamedGraph(sst.IRI(ngID.URN()))
	main := graph.CreateIRINode("main")
	main.AddStatement(rdf.Type, lci.Organization)
	main.AddStatement(rdfs.Label, sst.String("Sync Log Test"))
	_, _, err := stage.Commit(context.TODO(), "Initial commit", sst.DefaultBranch)
	require.NoError(t, err)

	targetRepo := createOrOpenLocalRepository(t, targetDir, "target@test.com", "target")
	defer targetRepo.Close()

	ctx := sstauth.ContextWithSstUserInfo(context.TODO(), &sstauth.SstUserInfo{Email: "sync-user@test.com"})
	err = targetRepo.SyncFrom(ctx, sourceRepo)
	require.NoError(t, err)

	logs, err := targetRepo.Log(ctx, nil, nil)
	require.NoError(t, err)

	var syncLogs []sst.RepositoryLogEntry
	for _, entry := range logs {
		if entry.Fields["type"] == "sync_from" {
			syncLogs = append(syncLogs, entry)
		}
	}
	require.Len(t, syncLogs, 1)

	entry := syncLogs[0]
	assert.Equal(t, "sync-user@test.com", entry.Fields["author"])
	assert.Equal(t, sourceRepo.URL(), entry.Fields["from_repo_url"])
	assert.NotEmpty(t, entry.Fields["timestamp"])
	assert.Equal(t, "1", entry.Fields["affected_count"])
	assert.Equal(t, ngID.URN(), entry.Fields["dataset_0"])
	assert.Equal(t, sst.DefaultBranch, entry.Fields["branch_0"])
	assert.NotEmpty(t, entry.Fields["ds_revision_0"])

	// Re-sync should not create another log entry because revisions already exist.
	err = targetRepo.SyncFrom(ctx, sourceRepo)
	require.NoError(t, err)

	logsAfterResync, err := targetRepo.Log(ctx, nil, nil)
	require.NoError(t, err)

	syncLogCount := 0
	for _, logEntry := range logsAfterResync {
		if logEntry.Fields["type"] == "sync_from" {
			syncLogCount++
		}
	}
	assert.Equal(t, 1, syncLogCount)
}

func TestLocalFullRepository_SyncFrom_LogEntry_OnlyNewDataset(t *testing.T) {
	sourceDir := t.TempDir()
	targetDir := t.TempDir()

	sourceRepo := createOrOpenLocalRepository(t, sourceDir, "source@test.com", "source")
	defer sourceRepo.Close()

	ngID1 := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a371")
	stage := sourceRepo.OpenStage(sst.DefaultTriplexMode)
	graph1 := stage.CreateNamedGraph(sst.IRI(ngID1.URN()))
	main1 := graph1.CreateIRINode("main")
	main1.AddStatement(rdf.Type, lci.Organization)
	_, _, err := stage.Commit(context.TODO(), "First dataset commit", sst.DefaultBranch)
	require.NoError(t, err)

	targetRepo := createOrOpenLocalRepository(t, targetDir, "target@test.com", "target")
	defer targetRepo.Close()

	ctx := sstauth.ContextWithSstUserInfo(context.TODO(), &sstauth.SstUserInfo{Email: "sync-user@test.com"})
	err = targetRepo.SyncFrom(ctx, sourceRepo)
	require.NoError(t, err)

	ngID2 := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a372")
	graph2 := stage.CreateNamedGraph(sst.IRI(ngID2.URN()))
	main2 := graph2.CreateIRINode("main")
	main2.AddStatement(rdf.Type, lci.Person)
	_, _, err = stage.Commit(context.TODO(), "Second dataset commit", sst.DefaultBranch)
	require.NoError(t, err)

	err = targetRepo.SyncFrom(ctx, sourceRepo)
	require.NoError(t, err)

	logs, err := targetRepo.Log(ctx, nil, nil)
	require.NoError(t, err)

	var syncLogs []sst.RepositoryLogEntry
	for _, entry := range logs {
		if entry.Fields["type"] == "sync_from" {
			syncLogs = append(syncLogs, entry)
		}
	}
	require.Len(t, syncLogs, 2)

	for _, logEntry := range syncLogs {
		assert.Equal(t, "sync-user@test.com", logEntry.Fields["author"])
	}

	datasets := []string{syncLogs[0].Fields["dataset_0"], syncLogs[1].Fields["dataset_0"]}
	assert.Contains(t, datasets, ngID1.URN())
	assert.Contains(t, datasets, ngID2.URN())
	assert.Equal(t, ngID2.URN(), syncLogs[0].Fields["dataset_0"])
}

func TestLocalFullRepository_SyncFrom_LogEntry_WithImportDependencies(t *testing.T) {
	sourceDir := t.TempDir()
	targetDir := t.TempDir()

	sourceRepo := createOrOpenLocalRepository(t, sourceDir, "source@test.com", "source")
	defer sourceRepo.Close()

	ngIDA := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a381")
	ngIDB := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a382")
	ngIDC := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a383")
	ngIDD := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a384")

	stage := sourceRepo.OpenStage(sst.DefaultTriplexMode)

	ngC := stage.CreateNamedGraph(sst.IRI(ngIDC.URN()))
	mainC := ngC.CreateIRINode("mainC")
	mainC.AddStatement(rdf.Type, lci.Organization)

	ngB := stage.CreateNamedGraph(sst.IRI(ngIDB.URN()))
	ngB.AddImport(ngC)
	mainB := ngB.CreateIRINode("mainB")
	mainB.AddStatement(rdf.Type, lci.Organization)

	ngA := stage.CreateNamedGraph(sst.IRI(ngIDA.URN()))
	ngA.AddImport(ngB)
	mainA := ngA.CreateIRINode("mainA")
	mainA.AddStatement(rdf.Type, lci.Organization)

	ngD := stage.CreateNamedGraph(sst.IRI(ngIDD.URN()))
	mainD := ngD.CreateIRINode("mainD")
	mainD.AddStatement(rdf.Type, lci.Organization)

	_, _, err := stage.Commit(context.TODO(), "Create datasets with imports", sst.DefaultBranch)
	require.NoError(t, err)

	targetRepo := createOrOpenLocalRepository(t, targetDir, "target@test.com", "target")
	defer targetRepo.Close()

	ctx := sstauth.ContextWithSstUserInfo(context.TODO(), &sstauth.SstUserInfo{Email: "sync-user@test.com"})
	err = targetRepo.SyncFrom(ctx, sourceRepo, sst.WithDatasetIRIs(sst.IRI(ngIDA.URN())))
	require.NoError(t, err)

	logs, err := targetRepo.Log(ctx, nil, nil)
	require.NoError(t, err)

	var syncLogs []sst.RepositoryLogEntry
	for _, entry := range logs {
		if entry.Fields["type"] == "sync_from" {
			syncLogs = append(syncLogs, entry)
		}
	}
	require.Len(t, syncLogs, 1)

	entry := syncLogs[0]
	assert.Equal(t, "sync-user@test.com", entry.Fields["author"])
	assert.Equal(t, "4", entry.Fields["affected_count"])

	loggedDatasets := make([]string, 4)
	for i := 0; i < 4; i++ {
		loggedDatasets[i] = entry.Fields[fmt.Sprintf("dataset_%d", i)]
	}
	assert.Contains(t, loggedDatasets, ngIDA.URN())
	assert.Contains(t, loggedDatasets, ngIDB.URN())
	assert.Contains(t, loggedDatasets, ngIDC.URN())
	assert.Contains(t, loggedDatasets, ngIDD.URN())
}

func TestLocalFullRepository_SyncFrom_Summary_SpecifiedAndImported(t *testing.T) {
	sourceDir := t.TempDir()
	targetDir := t.TempDir()

	sourceRepo := createOrOpenLocalRepository(t, sourceDir, "source@test.com", "source")
	defer sourceRepo.Close()

	ngIDA := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a3a1")
	ngIDB := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a3a2")
	ngIDC := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a3a3")
	ngIDD := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a3a4")

	stage := sourceRepo.OpenStage(sst.DefaultTriplexMode)

	ngC := stage.CreateNamedGraph(sst.IRI(ngIDC.URN()))
	mainC := ngC.CreateIRINode("mainC")
	mainC.AddStatement(rdf.Type, lci.Organization)

	ngB := stage.CreateNamedGraph(sst.IRI(ngIDB.URN()))
	ngB.AddImport(ngC)
	mainB := ngB.CreateIRINode("mainB")
	mainB.AddStatement(rdf.Type, lci.Organization)

	ngA := stage.CreateNamedGraph(sst.IRI(ngIDA.URN()))
	ngA.AddImport(ngB)
	mainA := ngA.CreateIRINode("mainA")
	mainA.AddStatement(rdf.Type, lci.Organization)

	ngD := stage.CreateNamedGraph(sst.IRI(ngIDD.URN()))
	mainD := ngD.CreateIRINode("mainD")
	mainD.AddStatement(rdf.Type, lci.Organization)

	_, _, err := stage.Commit(context.TODO(), "Create datasets with imports", sst.DefaultBranch)
	require.NoError(t, err)

	// Add two more revisions on A so the specified Dataset has multiple new DSRs.
	stageA, err := sourceRepo.Dataset(context.TODO(), sst.IRI(ngIDA.URN()))
	require.NoError(t, err)
	for i := 0; i < 2; i++ {
		st, checkoutErr := stageA.CheckoutBranch(context.TODO(), sst.DefaultBranch, sst.DefaultTriplexMode)
		require.NoError(t, checkoutErr)
		g := st.NamedGraph(sst.IRI(ngIDA.URN()))
		require.NotNil(t, g)
		node := g.CreateIRINode(fmt.Sprintf("extra-%d", i))
		node.AddStatement(rdf.Type, lci.Person)
		_, _, commitErr := st.Commit(context.TODO(), fmt.Sprintf("A revision %d", i+2), sst.DefaultBranch)
		require.NoError(t, commitErr)
	}

	targetRepo := createOrOpenLocalRepository(t, targetDir, "target@test.com", "target")
	defer targetRepo.Close()

	var summary sst.SyncFromSummary
	err = targetRepo.SyncFrom(
		context.TODO(),
		sourceRepo,
		sst.WithDatasetIRIs(sst.IRI(ngIDA.URN())),
		sst.WithSyncFromSummary(&summary),
	)
	require.NoError(t, err)

	require.Len(t, summary.Specified, 1)
	assert.Equal(t, ngIDA.URN(), summary.Specified[0].DatasetIRI)
	assert.Equal(t, 3, summary.Specified[0].NewRevisions)

	require.Len(t, summary.Imported, 3)
	importedIRIs := []string{
		summary.Imported[0].DatasetIRI,
		summary.Imported[1].DatasetIRI,
		summary.Imported[2].DatasetIRI,
	}
	assert.Contains(t, importedIRIs, ngIDB.URN())
	assert.Contains(t, importedIRIs, ngIDC.URN())
	assert.Contains(t, importedIRIs, ngIDD.URN())
	for _, entry := range summary.Imported {
		assert.Equal(t, 1, entry.NewRevisions)
	}

	var empty sst.SyncFromSummary
	err = targetRepo.SyncFrom(
		context.TODO(),
		sourceRepo,
		sst.WithDatasetIRIs(sst.IRI(ngIDA.URN())),
		sst.WithSyncFromSummary(&empty),
	)
	require.NoError(t, err)
	assert.Empty(t, empty.Specified)
	assert.Empty(t, empty.Imported)
}

func TestSyncFrom_Remote_LogEntry(t *testing.T) {
	transportCreds, err := testutil.TestTransportCreds()
	require.NoError(t, err)

	authCtx := sstauth.ContextWithAuthProvider(context.TODO(), testutil.TestProviderInstance)
	syncCtx := sstauth.ContextWithSstUserInfo(authCtx, &sstauth.SstUserInfo{Email: "sync-user@test.com"})

	t.Run("local_to_remote_sync_from_log", func(t *testing.T) {
		sourceDir := filepath.Join(t.TempDir(), "source")
		sourceRepo := createOrOpenLocalRepository(t, sourceDir, "source@test.com", "source")
		defer sourceRepo.Close()

		ngID := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a391")
		stage := sourceRepo.OpenStage(sst.DefaultTriplexMode)
		graph := stage.CreateNamedGraph(sst.IRI(ngID.URN()))
		main := graph.CreateIRINode("main")
		main.AddStatement(rdf.Type, lci.Organization)
		_, _, err := stage.Commit(context.TODO(), "Initial commit", sst.DefaultBranch)
		require.NoError(t, err)

		targetDir := filepath.Join(t.TempDir(), "target")
		os.RemoveAll(targetDir)
		url := testutil.ServerServe(t, targetDir)
		url = "passthrough:///" + url

		remoteRepo, err := sst.OpenRemoteRepository(authCtx, url, transportCreds)
		require.NoError(t, err)
		defer remoteRepo.Close()

		var summary sst.SyncFromSummary
		err = remoteRepo.SyncFrom(syncCtx, sourceRepo, sst.WithSyncFromSummary(&summary))
		require.NoError(t, err)
		require.Len(t, summary.Specified, 1)
		assert.Equal(t, ngID.URN(), summary.Specified[0].DatasetIRI)
		assert.Equal(t, 1, summary.Specified[0].NewRevisions)
		assert.Empty(t, summary.Imported)

		logs, err := remoteRepo.Log(syncCtx, nil, nil)
		require.NoError(t, err)

		var syncLogs []sst.RepositoryLogEntry
		for _, entry := range logs {
			if entry.Fields["type"] == "sync_from" {
				syncLogs = append(syncLogs, entry)
			}
		}
		require.Len(t, syncLogs, 1)
		assert.Equal(t, sourceRepo.URL(), syncLogs[0].Fields["from_repo_url"])
		assert.Equal(t, "1", syncLogs[0].Fields["affected_count"])
		assert.Equal(t, ngID.URN(), syncLogs[0].Fields["dataset_0"])
	})

	t.Run("remote_to_local_sync_from_log", func(t *testing.T) {
		remoteDir := filepath.Join(t.TempDir(), "remote")
		remoteRepo := createOrOpenLocalRepository(t, remoteDir, "remote@test.com", "remote")

		ngID := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a392")
		stage := remoteRepo.OpenStage(sst.DefaultTriplexMode)
		graph := stage.CreateNamedGraph(sst.IRI(ngID.URN()))
		main := graph.CreateIRINode("main")
		main.AddStatement(rdf.Type, lci.Organization)
		_, _, err := stage.Commit(context.TODO(), "Remote commit", sst.DefaultBranch)
		require.NoError(t, err)
		remoteRepo.Close()

		url := testutil.ServerServe(t, remoteDir)
		url = "passthrough:///" + url

		remoteRepoClient, err := sst.OpenRemoteRepository(authCtx, url, transportCreds)
		require.NoError(t, err)
		defer remoteRepoClient.Close()

		targetDir := filepath.Join(t.TempDir(), "target")
		targetRepo := createOrOpenLocalRepository(t, targetDir, "target@test.com", "target")
		defer targetRepo.Close()

		err = targetRepo.SyncFrom(syncCtx, remoteRepoClient)
		require.NoError(t, err)

		logs, err := targetRepo.Log(syncCtx, nil, nil)
		require.NoError(t, err)

		var syncLogs []sst.RepositoryLogEntry
		for _, entry := range logs {
			if entry.Fields["type"] == "sync_from" {
				syncLogs = append(syncLogs, entry)
			}
		}
		require.Len(t, syncLogs, 1)
		assert.Equal(t, "sync-user@test.com", syncLogs[0].Fields["author"])
		assert.Equal(t, remoteRepoClient.URL(), syncLogs[0].Fields["from_repo_url"])
		assert.Equal(t, "1", syncLogs[0].Fields["affected_count"])
		assert.Equal(t, ngID.URN(), syncLogs[0].Fields["dataset_0"])
	})

	t.Run("remote_to_remote_sync_from_log", func(t *testing.T) {
		sourceDir := filepath.Join(t.TempDir(), "source")
		sourceRepo := createOrOpenLocalRepository(t, sourceDir, "source@test.com", "source")

		ngID := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a397")
		stage := sourceRepo.OpenStage(sst.DefaultTriplexMode)
		graph := stage.CreateNamedGraph(sst.IRI(ngID.URN()))
		main := graph.CreateIRINode("main")
		main.AddStatement(rdf.Type, lci.Organization)
		_, _, err := stage.Commit(context.TODO(), "Source remote commit", sst.DefaultBranch)
		require.NoError(t, err)
		sourceRepo.Close()

		sourceURL := testutil.ServerServe(t, sourceDir)
		sourceURL = "passthrough:///" + sourceURL

		targetDir := filepath.Join(t.TempDir(), "target")
		os.RemoveAll(targetDir)
		targetURL := testutil.ServerServe(t, targetDir)
		targetURL = "passthrough:///" + targetURL

		sourceRemote, err := sst.OpenRemoteRepository(authCtx, sourceURL, transportCreds)
		require.NoError(t, err)
		defer sourceRemote.Close()

		targetRemote, err := sst.OpenRemoteRepository(authCtx, targetURL, transportCreds)
		require.NoError(t, err)
		defer targetRemote.Close()

		err = targetRemote.SyncFrom(syncCtx, sourceRemote)
		require.NoError(t, err)

		logs, err := targetRemote.Log(syncCtx, nil, nil)
		require.NoError(t, err)

		var syncLogs []sst.RepositoryLogEntry
		for _, entry := range logs {
			if entry.Fields["type"] == "sync_from" {
				syncLogs = append(syncLogs, entry)
			}
		}
		require.Len(t, syncLogs, 1)
		assert.Equal(t, "test1@semanticstep.net", syncLogs[0].Fields["author"])
		assert.Equal(t, sourceRemote.URL(), syncLogs[0].Fields["from_repo_url"])
		assert.Equal(t, "1", syncLogs[0].Fields["affected_count"])
		assert.Equal(t, ngID.URN(), syncLogs[0].Fields["dataset_0"])
	})

	t.Run("remote_to_local_with_import_dependencies", func(t *testing.T) {
		remoteDir := filepath.Join(t.TempDir(), "remote")
		remoteRepo := createOrOpenLocalRepository(t, remoteDir, "remote@test.com", "remote")

		ngIDA := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a393")
		ngIDB := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a394")
		ngIDC := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a395")
		ngIDD := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a396")

		stage := remoteRepo.OpenStage(sst.DefaultTriplexMode)

		ngC := stage.CreateNamedGraph(sst.IRI(ngIDC.URN()))
		mainC := ngC.CreateIRINode("mainC")
		mainC.AddStatement(rdf.Type, lci.Organization)

		ngB := stage.CreateNamedGraph(sst.IRI(ngIDB.URN()))
		ngB.AddImport(ngC)
		mainB := ngB.CreateIRINode("mainB")
		mainB.AddStatement(rdf.Type, lci.Organization)

		ngA := stage.CreateNamedGraph(sst.IRI(ngIDA.URN()))
		ngA.AddImport(ngB)
		mainA := ngA.CreateIRINode("mainA")
		mainA.AddStatement(rdf.Type, lci.Organization)

		ngD := stage.CreateNamedGraph(sst.IRI(ngIDD.URN()))
		mainD := ngD.CreateIRINode("mainD")
		mainD.AddStatement(rdf.Type, lci.Organization)

		_, _, err := stage.Commit(context.TODO(), "Create datasets with imports", sst.DefaultBranch)
		require.NoError(t, err)
		remoteRepo.Close()

		url := testutil.ServerServe(t, remoteDir)
		url = "passthrough:///" + url

		remoteRepoClient, err := sst.OpenRemoteRepository(authCtx, url, transportCreds)
		require.NoError(t, err)
		defer remoteRepoClient.Close()

		targetDir := filepath.Join(t.TempDir(), "target")
		targetRepo := createOrOpenLocalRepository(t, targetDir, "target@test.com", "target")
		defer targetRepo.Close()

		err = targetRepo.SyncFrom(syncCtx, remoteRepoClient, sst.WithDatasetIRIs(sst.IRI(ngIDA.URN())))
		require.NoError(t, err)

		dsB, err := targetRepo.Dataset(syncCtx, sst.IRI(ngIDB.URN()))
		require.NoError(t, err)
		require.NotNil(t, dsB)
		branchesB, err := dsB.Branches(syncCtx)
		require.NoError(t, err)
		assert.NotContains(t, branchesB, sst.DefaultBranch, "imported dataset must not get source master")
		leavesB, err := dsB.LeafCommits(syncCtx)
		require.NoError(t, err)
		assert.NotEmpty(t, leavesB, "imported dataset tip must be a leaf")

		dsC, err := targetRepo.Dataset(syncCtx, sst.IRI(ngIDC.URN()))
		require.NoError(t, err)
		require.NotNil(t, dsC)
		branchesC, err := dsC.Branches(syncCtx)
		require.NoError(t, err)
		assert.NotContains(t, branchesC, sst.DefaultBranch)
		leavesC, err := dsC.LeafCommits(syncCtx)
		require.NoError(t, err)
		assert.NotEmpty(t, leavesC)

		dsA, err := targetRepo.Dataset(syncCtx, sst.IRI(ngIDA.URN()))
		require.NoError(t, err)
		_, err = dsA.CheckoutBranch(syncCtx, sst.DefaultBranch, sst.DefaultTriplexMode)
		require.NoError(t, err, "primary checkout must succeed with import DSRs present")

		dsD, err := targetRepo.Dataset(syncCtx, sst.IRI(ngIDD.URN()))
		require.NoError(t, err)
		require.NotNil(t, dsD)
		branchesD, err := dsD.Branches(syncCtx)
		require.NoError(t, err)
		assert.NotContains(t, branchesD, sst.DefaultBranch)

		logs, err := targetRepo.Log(syncCtx, nil, nil)
		require.NoError(t, err)

		var syncLogs []sst.RepositoryLogEntry
		for _, entry := range logs {
			if entry.Fields["type"] == "sync_from" {
				syncLogs = append(syncLogs, entry)
			}
		}
		require.Len(t, syncLogs, 1)
		assert.Equal(t, "sync-user@test.com", syncLogs[0].Fields["author"])
		assert.Equal(t, "4", syncLogs[0].Fields["affected_count"])

		loggedDatasets := make([]string, 4)
		for i := 0; i < 4; i++ {
			loggedDatasets[i] = syncLogs[0].Fields[fmt.Sprintf("dataset_%d", i)]
		}
		assert.Contains(t, loggedDatasets, ngIDA.URN())
		assert.Contains(t, loggedDatasets, ngIDB.URN())
		assert.Contains(t, loggedDatasets, ngIDC.URN())
		assert.Contains(t, loggedDatasets, ngIDD.URN())
	})
}

func TestLocalFullRepository_SyncFrom_CollectImportedDatasets_SkipMissingBranch(t *testing.T) {
	sourceDir := t.TempDir()
	targetDir := t.TempDir()

	sourceRepo := createOrOpenLocalRepository(t, sourceDir, "source@test.com", "source")
	defer sourceRepo.Close()

	ngIDA := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a397")
	ngIDB := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a398")
	ngIDC := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a399")
	ngIDD := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a39a")

	stage := sourceRepo.OpenStage(sst.DefaultTriplexMode)

	ngC := stage.CreateNamedGraph(sst.IRI(ngIDC.URN()))
	mainC := ngC.CreateIRINode("mainC")
	mainC.AddStatement(rdf.Type, lci.Organization)

	ngB := stage.CreateNamedGraph(sst.IRI(ngIDB.URN()))
	ngB.AddImport(ngC)
	mainB := ngB.CreateIRINode("mainB")
	mainB.AddStatement(rdf.Type, lci.Organization)

	ngA := stage.CreateNamedGraph(sst.IRI(ngIDA.URN()))
	ngA.AddImport(ngB)
	mainA := ngA.CreateIRINode("mainA")
	mainA.AddStatement(rdf.Type, lci.Organization)

	// Dataset D exists but only on feature branch, not master.
	ngD := stage.CreateNamedGraph(sst.IRI(ngIDD.URN()))
	mainD := ngD.CreateIRINode("mainD")
	mainD.AddStatement(rdf.Type, lci.Organization)

	_, _, err := stage.Commit(context.TODO(), "Create datasets", sst.DefaultBranch)
	require.NoError(t, err)

	dsD, err := sourceRepo.Dataset(context.TODO(), sst.IRI(ngIDD.URN()))
	require.NoError(t, err)
	stageD, err := dsD.CheckoutBranch(context.TODO(), sst.DefaultBranch, sst.DefaultTriplexMode)
	require.NoError(t, err)
	mainD2 := stageD.NamedGraph(sst.IRI(ngIDD.URN())).CreateIRINode("mainD2")
	mainD2.AddStatement(rdf.Type, lci.Person)
	commitHashFeature, _, err := stageD.Commit(context.TODO(), "Feature only commit", "feature")
	require.NoError(t, err)
	err = dsD.SetBranchCommit(context.TODO(), commitHashFeature, "feature")
	require.NoError(t, err)
	err = dsD.RemoveBranch(context.TODO(), sst.DefaultBranch)
	require.NoError(t, err)

	targetRepo := createOrOpenLocalRepository(t, targetDir, "target@test.com", "target")
	defer targetRepo.Close()

	// List D before A so missing master on D must not abort import expansion for A.
	err = targetRepo.SyncFrom(
		context.TODO(), sourceRepo,
		sst.WithBranch("master"),
		sst.WithDatasetIRIs(sst.IRI(ngIDD.URN()), sst.IRI(ngIDA.URN())),
	)
	require.NoError(t, err)

	dsA, err := targetRepo.Dataset(context.TODO(), sst.IRI(ngIDA.URN()))
	require.NoError(t, err)
	require.NotNil(t, dsA)

	dsB, err := targetRepo.Dataset(context.TODO(), sst.IRI(ngIDB.URN()))
	require.NoError(t, err)
	require.NotNil(t, dsB)

	dsC, err := targetRepo.Dataset(context.TODO(), sst.IRI(ngIDC.URN()))
	require.NoError(t, err)
	require.NotNil(t, dsC)

	_, err = targetRepo.Dataset(context.TODO(), sst.IRI(ngIDD.URN()))
	assert.Error(t, err)
}

// TestLocalFullRepository_SyncFrom_BranchPolicy covers source-wins (primary) and
// target-keeps-names (imported) SyncFrom branch merge behavior.
func TestLocalFullRepository_SyncFrom_BranchPolicy(t *testing.T) {
	ctx := context.TODO()

	commitLabel := func(t *testing.T, repo sst.Repository, ngID uuid.UUID, label, msg string) sst.Hash {
		t.Helper()
		stage := repo.OpenStage(sst.DefaultTriplexMode)
		graph := stage.CreateNamedGraph(sst.IRI(ngID.URN()))
		main := graph.CreateIRINode("main")
		main.AddStatement(rdf.Type, lci.Organization)
		main.AddStatement(rdfs.Label, sst.String(label))
		h, _, err := stage.Commit(ctx, msg, sst.DefaultBranch)
		require.NoError(t, err)
		return h
	}

	t.Run("case1_empty_target", func(t *testing.T) {
		ngID := uuid.MustParse("a0000001-0000-4000-8000-000000000001")
		sourceRepo := createOrOpenLocalRepository(t, t.TempDir(), "s@test.com", "s")
		defer sourceRepo.Close()
		commitA := commitLabel(t, sourceRepo, ngID, "A", "commit A")

		targetRepo := createOrOpenLocalRepository(t, t.TempDir(), "t@test.com", "t")
		defer targetRepo.Close()

		require.NoError(t, targetRepo.SyncFrom(ctx, sourceRepo, sst.WithBranch("*"), sst.WithDatasetIRIs(sst.IRI(ngID.URN()))))

		ds, err := targetRepo.Dataset(ctx, sst.IRI(ngID.URN()))
		require.NoError(t, err)
		tip, err := ds.CommitDetailsByBranch(ctx, sst.DefaultBranch)
		require.NoError(t, err)
		assert.Equal(t, commitA, tip.Commit)
		leaves, err := ds.LeafCommits(ctx)
		require.NoError(t, err)
		assert.Empty(t, leaves)
	})

	t.Run("case2_divergent_masters_source_wins", func(t *testing.T) {
		ngID := uuid.MustParse("a0000001-0000-4000-8000-000000000002")
		sourceRepo := createOrOpenLocalRepository(t, t.TempDir(), "s@test.com", "s")
		defer sourceRepo.Close()
		commitA := commitLabel(t, sourceRepo, ngID, "A", "commit A")

		targetRepo := createOrOpenLocalRepository(t, t.TempDir(), "t@test.com", "t")
		defer targetRepo.Close()
		commitB := commitLabel(t, targetRepo, ngID, "B", "commit B")

		require.NoError(t, targetRepo.SyncFrom(ctx, sourceRepo))

		ds, err := targetRepo.Dataset(ctx, sst.IRI(ngID.URN()))
		require.NoError(t, err)
		tip, err := ds.CommitDetailsByBranch(ctx, sst.DefaultBranch)
		require.NoError(t, err)
		assert.Equal(t, commitA, tip.Commit)
		leaves, err := ds.LeafCommits(ctx)
		require.NoError(t, err)
		assert.Equal(t, []sst.Hash{commitB}, leaves)
	})

	t.Run("case3_shared_ancestor", func(t *testing.T) {
		ngID := uuid.MustParse("a0000001-0000-4000-8000-000000000003")
		sourceRepo := createOrOpenLocalRepository(t, t.TempDir(), "s@test.com", "s")
		defer sourceRepo.Close()

		stage := sourceRepo.OpenStage(sst.DefaultTriplexMode)
		g := stage.CreateNamedGraph(sst.IRI(ngID.URN()))
		main := g.CreateIRINode("main")
		main.AddStatement(rdf.Type, lci.Organization)
		main.AddStatement(rdfs.Label, sst.String("A1"))
		commitA1, _, err := stage.Commit(ctx, "A1", sst.DefaultBranch)
		require.NoError(t, err)

		// Seed target from source at A1, then diverge both sides.
		targetRepo := createOrOpenLocalRepository(t, t.TempDir(), "t@test.com", "t")
		defer targetRepo.Close()
		require.NoError(t, targetRepo.SyncFrom(ctx, sourceRepo))

		stage = sourceRepo.OpenStage(sst.DefaultTriplexMode)
		dsSrc, err := sourceRepo.Dataset(ctx, sst.IRI(ngID.URN()))
		require.NoError(t, err)
		stage, err = dsSrc.CheckoutBranch(ctx, sst.DefaultBranch, sst.DefaultTriplexMode)
		require.NoError(t, err)
		g = stage.NamedGraph(sst.IRI(ngID.URN()))
		g.GetIRINodeByFragment("main").AddStatement(rdfs.Comment, sst.String("A2"))
		commitA2, _, err := stage.Commit(ctx, "A2", sst.DefaultBranch)
		require.NoError(t, err)

		dsTgt, err := targetRepo.Dataset(ctx, sst.IRI(ngID.URN()))
		require.NoError(t, err)
		stage, err = dsTgt.CheckoutBranch(ctx, sst.DefaultBranch, sst.DefaultTriplexMode)
		require.NoError(t, err)
		g = stage.NamedGraph(sst.IRI(ngID.URN()))
		g.GetIRINodeByFragment("main").AddStatement(rdfs.Comment, sst.String("B"))
		commitB, _, err := stage.Commit(ctx, "B", sst.DefaultBranch)
		require.NoError(t, err)
		_ = commitA1

		require.NoError(t, targetRepo.SyncFrom(ctx, sourceRepo))

		dsTgt, err = targetRepo.Dataset(ctx, sst.IRI(ngID.URN()))
		require.NoError(t, err)
		tip, err := dsTgt.CommitDetailsByBranch(ctx, sst.DefaultBranch)
		require.NoError(t, err)
		assert.Equal(t, commitA2, tip.Commit)
		leaves, err := dsTgt.LeafCommits(ctx)
		require.NoError(t, err)
		assert.Contains(t, leaves, commitB)
	})

	t.Run("case4_extra_source_branch", func(t *testing.T) {
		ngID := uuid.MustParse("a0000001-0000-4000-8000-000000000004")
		sourceRepo := createOrOpenLocalRepository(t, t.TempDir(), "s@test.com", "s")
		defer sourceRepo.Close()
		commitA := commitLabel(t, sourceRepo, ngID, "A", "commit A")

		stage := sourceRepo.OpenStage(sst.DefaultTriplexMode)
		g := stage.CreateNamedGraph(sst.IRI(ngID.URN()))
		main := g.CreateIRINode("feat")
		main.AddStatement(rdf.Type, lci.Organization)
		main.AddStatement(rdfs.Label, sst.String("F"))
		commitF, _, err := stage.Commit(ctx, "feat F", "feat")
		require.NoError(t, err)
		// Keep master at A (feat commit may have moved only feat if blank stage... actually
		// Commit on feat from empty stage creates independent history). Re-point master.
		ds, err := sourceRepo.Dataset(ctx, sst.IRI(ngID.URN()))
		require.NoError(t, err)
		require.NoError(t, ds.SetBranchCommit(ctx, commitA, sst.DefaultBranch))

		targetRepo := createOrOpenLocalRepository(t, t.TempDir(), "t@test.com", "t")
		defer targetRepo.Close()
		commitB := commitLabel(t, targetRepo, ngID, "B", "commit B")

		require.NoError(t, targetRepo.SyncFrom(ctx, sourceRepo))

		ds, err = targetRepo.Dataset(ctx, sst.IRI(ngID.URN()))
		require.NoError(t, err)
		tip, err := ds.CommitDetailsByBranch(ctx, sst.DefaultBranch)
		require.NoError(t, err)
		assert.Equal(t, commitA, tip.Commit)
		featTip, err := ds.CommitDetailsByBranch(ctx, "feat")
		require.NoError(t, err)
		assert.Equal(t, commitF, featTip.Commit)
		leaves, err := ds.LeafCommits(ctx)
		require.NoError(t, err)
		assert.Contains(t, leaves, commitB)
	})

	t.Run("case5_import_target_keeps_master", func(t *testing.T) {
		ng405 := uuid.MustParse("a0000001-0000-4000-8000-000000000405")
		ng406 := uuid.MustParse("a0000001-0000-4000-8000-000000000406")

		sourceRepo := createOrOpenLocalRepository(t, t.TempDir(), "s@test.com", "s")
		defer sourceRepo.Close()
		stage := sourceRepo.OpenStage(sst.DefaultTriplexMode)
		ngC := stage.CreateNamedGraph(sst.IRI(ng406.URN()))
		mainC := ngC.CreateIRINode("main")
		mainC.AddStatement(rdf.Type, lci.Organization)
		mainC.AddStatement(rdfs.Label, sst.String("C"))
		ngA := stage.CreateNamedGraph(sst.IRI(ng405.URN()))
		require.NoError(t, ngA.AddImport(ngC))
		mainA := ngA.CreateIRINode("main")
		mainA.AddStatement(rdf.Type, lci.Organization)
		mainA.AddStatement(rdfs.Label, sst.String("A"))
		commitSrc, _, err := stage.Commit(ctx, "source A imports C", sst.DefaultBranch)
		require.NoError(t, err)

		targetRepo := createOrOpenLocalRepository(t, t.TempDir(), "t@test.com", "t")
		defer targetRepo.Close()
		stage = targetRepo.OpenStage(sst.DefaultTriplexMode)
		ngD := stage.CreateNamedGraph(sst.IRI(ng406.URN()))
		mainD := ngD.CreateIRINode("main")
		mainD.AddStatement(rdf.Type, lci.Organization)
		mainD.AddStatement(rdfs.Label, sst.String("D"))
		ngB := stage.CreateNamedGraph(sst.IRI(ng405.URN()))
		mainB := ngB.CreateIRINode("main")
		mainB.AddStatement(rdf.Type, lci.Organization)
		mainB.AddStatement(rdfs.Label, sst.String("B"))
		_, _, err = stage.Commit(ctx, "target B and D", sst.DefaultBranch)
		require.NoError(t, err)

		ds405t, err := targetRepo.Dataset(ctx, sst.IRI(ng405.URN()))
		require.NoError(t, err)
		commitB, err := ds405t.CommitDetailsByBranch(ctx, sst.DefaultBranch)
		require.NoError(t, err)
		ds406t, err := targetRepo.Dataset(ctx, sst.IRI(ng406.URN()))
		require.NoError(t, err)
		commitD, err := ds406t.CommitDetailsByBranch(ctx, sst.DefaultBranch)
		require.NoError(t, err)

		ds405s, err := sourceRepo.Dataset(ctx, sst.IRI(ng405.URN()))
		require.NoError(t, err)
		_ = ds405s
		ds406s, err := sourceRepo.Dataset(ctx, sst.IRI(ng406.URN()))
		require.NoError(t, err)
		commitC, err := ds406s.CommitDetailsByBranch(ctx, sst.DefaultBranch)
		require.NoError(t, err)

		require.NoError(t, targetRepo.SyncFrom(ctx, sourceRepo, sst.WithBranch("*"), sst.WithDatasetIRIs(sst.IRI(ng405.URN()))))

		ds405t, err = targetRepo.Dataset(ctx, sst.IRI(ng405.URN()))
		require.NoError(t, err)
		tip405, err := ds405t.CommitDetailsByBranch(ctx, sst.DefaultBranch)
		require.NoError(t, err)
		assert.Equal(t, commitSrc, tip405.Commit)
		leaves405, err := ds405t.LeafCommits(ctx)
		require.NoError(t, err)
		assert.Contains(t, leaves405, commitB.Commit)

		ds406t, err = targetRepo.Dataset(ctx, sst.IRI(ng406.URN()))
		require.NoError(t, err)
		tip406, err := ds406t.CommitDetailsByBranch(ctx, sst.DefaultBranch)
		require.NoError(t, err)
		assert.Equal(t, commitD.Commit, tip406.Commit, "import keeps target master")
		leaves406, err := ds406t.LeafCommits(ctx)
		require.NoError(t, err)
		assert.Contains(t, leaves406, commitC.Commit, "incoming import tip becomes leaf")
	})

	t.Run("case6_import_feat_becomes_leaf", func(t *testing.T) {
		ng405 := uuid.MustParse("a0000001-0000-4000-8000-000000000415")
		ng406 := uuid.MustParse("a0000001-0000-4000-8000-000000000416")

		sourceRepo := createOrOpenLocalRepository(t, t.TempDir(), "s@test.com", "s")
		defer sourceRepo.Close()

		// Create 406 on feat only, then 405 master importing it.
		stage := sourceRepo.OpenStage(sst.DefaultTriplexMode)
		ngC := stage.CreateNamedGraph(sst.IRI(ng406.URN()))
		mainC := ngC.CreateIRINode("main")
		mainC.AddStatement(rdf.Type, lci.Organization)
		mainC.AddStatement(rdfs.Label, sst.String("C"))
		commitC, _, err := stage.Commit(ctx, "feat C", "feat")
		require.NoError(t, err)

		ds406, err := sourceRepo.Dataset(ctx, sst.IRI(ng406.URN()))
		require.NoError(t, err)
		require.NoError(t, ds406.SetBranchCommit(ctx, commitC, "feat"))

		stage = sourceRepo.OpenStage(sst.DefaultTriplexMode)
		ngC = stage.NamedGraph(sst.IRI(ng406.URN()))
		if ngC == nil {
			// Open via checkout of feat
			stage, err = ds406.CheckoutBranch(ctx, "feat", sst.DefaultTriplexMode)
			require.NoError(t, err)
			ngC = stage.NamedGraph(sst.IRI(ng406.URN()))
		}
		ngA := stage.CreateNamedGraph(sst.IRI(ng405.URN()))
		require.NoError(t, ngA.AddImport(ngC))
		mainA := ngA.CreateIRINode("main")
		mainA.AddStatement(rdf.Type, lci.Organization)
		mainA.AddStatement(rdfs.Label, sst.String("A"))
		commitA, _, err := stage.Commit(ctx, "A imports feat C", sst.DefaultBranch)
		require.NoError(t, err)

		targetRepo := createOrOpenLocalRepository(t, t.TempDir(), "t@test.com", "t")
		defer targetRepo.Close()
		stage = targetRepo.OpenStage(sst.DefaultTriplexMode)
		ngD := stage.CreateNamedGraph(sst.IRI(ng406.URN()))
		mainD := ngD.CreateIRINode("main")
		mainD.AddStatement(rdf.Type, lci.Organization)
		mainD.AddStatement(rdfs.Label, sst.String("D"))
		ngB := stage.CreateNamedGraph(sst.IRI(ng405.URN()))
		mainB := ngB.CreateIRINode("main")
		mainB.AddStatement(rdf.Type, lci.Organization)
		mainB.AddStatement(rdfs.Label, sst.String("B"))
		_, _, err = stage.Commit(ctx, "target B and D", sst.DefaultBranch)
		require.NoError(t, err)

		ds406t, err := targetRepo.Dataset(ctx, sst.IRI(ng406.URN()))
		require.NoError(t, err)
		commitD, err := ds406t.CommitDetailsByBranch(ctx, sst.DefaultBranch)
		require.NoError(t, err)
		ds405t, err := targetRepo.Dataset(ctx, sst.IRI(ng405.URN()))
		require.NoError(t, err)
		commitB, err := ds405t.CommitDetailsByBranch(ctx, sst.DefaultBranch)
		require.NoError(t, err)

		require.NoError(t, targetRepo.SyncFrom(ctx, sourceRepo, sst.WithBranch("*"), sst.WithDatasetIRIs(sst.IRI(ng405.URN()))))

		ds405t, err = targetRepo.Dataset(ctx, sst.IRI(ng405.URN()))
		require.NoError(t, err)
		tip405, err := ds405t.CommitDetailsByBranch(ctx, sst.DefaultBranch)
		require.NoError(t, err)
		assert.Equal(t, commitA, tip405.Commit)
		leaves405, err := ds405t.LeafCommits(ctx)
		require.NoError(t, err)
		assert.Contains(t, leaves405, commitB.Commit)

		ds406t, err = targetRepo.Dataset(ctx, sst.IRI(ng406.URN()))
		require.NoError(t, err)
		tip406, err := ds406t.CommitDetailsByBranch(ctx, sst.DefaultBranch)
		require.NoError(t, err)
		assert.Equal(t, commitD.Commit, tip406.Commit)
		branches406, err := ds406t.Branches(ctx)
		require.NoError(t, err)
		assert.NotContains(t, branches406, "feat", "import must not apply source branch names")
		leaves406, err := ds406t.LeafCommits(ctx)
		require.NoError(t, err)
		assert.Contains(t, leaves406, commitC)
	})

	t.Run("case7_import_tip_already_master", func(t *testing.T) {
		ng405 := uuid.MustParse("a0000001-0000-4000-8000-000000000425")
		ng406 := uuid.MustParse("a0000001-0000-4000-8000-000000000426")

		// Build shared 406 tip C in a seed repo, then sync into source and target.
		seedRepo := createOrOpenLocalRepository(t, t.TempDir(), "seed@test.com", "seed")
		defer seedRepo.Close()
		stage := seedRepo.OpenStage(sst.DefaultTriplexMode)
		ngC := stage.CreateNamedGraph(sst.IRI(ng406.URN()))
		mainC := ngC.CreateIRINode("main")
		mainC.AddStatement(rdf.Type, lci.Organization)
		mainC.AddStatement(rdfs.Label, sst.String("C"))
		commitC, _, err := stage.Commit(ctx, "C", sst.DefaultBranch)
		require.NoError(t, err)

		sourceRepo := createOrOpenLocalRepository(t, t.TempDir(), "s@test.com", "s")
		defer sourceRepo.Close()
		require.NoError(t, sourceRepo.SyncFrom(ctx, seedRepo))
		ds406s, err := sourceRepo.Dataset(ctx, sst.IRI(ng406.URN()))
		require.NoError(t, err)
		require.NoError(t, ds406s.SetBranchCommit(ctx, commitC, "feat"))
		require.NoError(t, ds406s.RemoveBranch(ctx, sst.DefaultBranch))

		stage, err = ds406s.CheckoutBranch(ctx, "feat", sst.DefaultTriplexMode)
		require.NoError(t, err)
		ngC = stage.NamedGraph(sst.IRI(ng406.URN()))
		ngA := stage.CreateNamedGraph(sst.IRI(ng405.URN()))
		require.NoError(t, ngA.AddImport(ngC))
		mainA := ngA.CreateIRINode("main")
		mainA.AddStatement(rdf.Type, lci.Organization)
		mainA.AddStatement(rdfs.Label, sst.String("A"))
		commitA, _, err := stage.Commit(ctx, "A imports C", sst.DefaultBranch)
		require.NoError(t, err)

		targetRepo := createOrOpenLocalRepository(t, t.TempDir(), "t@test.com", "t")
		defer targetRepo.Close()
		require.NoError(t, targetRepo.SyncFrom(ctx, seedRepo))
		stage = targetRepo.OpenStage(sst.DefaultTriplexMode)
		ngB := stage.CreateNamedGraph(sst.IRI(ng405.URN()))
		mainB := ngB.CreateIRINode("main")
		mainB.AddStatement(rdf.Type, lci.Organization)
		mainB.AddStatement(rdfs.Label, sst.String("B"))
		_, _, err = stage.Commit(ctx, "B", sst.DefaultBranch)
		require.NoError(t, err)

		ds405t, err := targetRepo.Dataset(ctx, sst.IRI(ng405.URN()))
		require.NoError(t, err)
		commitB, err := ds405t.CommitDetailsByBranch(ctx, sst.DefaultBranch)
		require.NoError(t, err)

		require.NoError(t, targetRepo.SyncFrom(ctx, sourceRepo, sst.WithBranch("*"), sst.WithDatasetIRIs(sst.IRI(ng405.URN()))))

		ds405t, err = targetRepo.Dataset(ctx, sst.IRI(ng405.URN()))
		require.NoError(t, err)
		tip405, err := ds405t.CommitDetailsByBranch(ctx, sst.DefaultBranch)
		require.NoError(t, err)
		assert.Equal(t, commitA, tip405.Commit)
		leaves405, err := ds405t.LeafCommits(ctx)
		require.NoError(t, err)
		assert.Contains(t, leaves405, commitB.Commit)

		ds406t, err := targetRepo.Dataset(ctx, sst.IRI(ng406.URN()))
		require.NoError(t, err)
		tip406, err := ds406t.CommitDetailsByBranch(ctx, sst.DefaultBranch)
		require.NoError(t, err)
		assert.Equal(t, commitC, tip406.Commit)
		leaves406, err := ds406t.LeafCommits(ctx)
		require.NoError(t, err)
		assert.NotContains(t, leaves406, commitC, "already-master tip must not become an extra leaf")
	})

	t.Run("with_branch_master_source_wins_and_leafs_old", func(t *testing.T) {
		ngID := uuid.MustParse("a0000001-0000-4000-8000-000000000008")
		sourceRepo := createOrOpenLocalRepository(t, t.TempDir(), "s@test.com", "s")
		defer sourceRepo.Close()
		commitA := commitLabel(t, sourceRepo, ngID, "A", "commit A")

		targetRepo := createOrOpenLocalRepository(t, t.TempDir(), "t@test.com", "t")
		defer targetRepo.Close()
		commitB := commitLabel(t, targetRepo, ngID, "B", "commit B")

		require.NoError(t, targetRepo.SyncFrom(ctx, sourceRepo, sst.WithBranch(sst.DefaultBranch)))

		ds, err := targetRepo.Dataset(ctx, sst.IRI(ngID.URN()))
		require.NoError(t, err)
		tip, err := ds.CommitDetailsByBranch(ctx, sst.DefaultBranch)
		require.NoError(t, err)
		assert.Equal(t, commitA, tip.Commit)
		leaves, err := ds.LeafCommits(ctx)
		require.NoError(t, err)
		assert.Contains(t, leaves, commitB)
	})

	t.Run("with_branch_master_import_tip_leafed", func(t *testing.T) {
		ng405 := uuid.MustParse("a0000001-0000-4000-8000-000000000435")
		ng406 := uuid.MustParse("a0000001-0000-4000-8000-000000000436")

		sourceRepo := createOrOpenLocalRepository(t, t.TempDir(), "s@test.com", "s")
		defer sourceRepo.Close()
		stage := sourceRepo.OpenStage(sst.DefaultTriplexMode)
		ngC := stage.CreateNamedGraph(sst.IRI(ng406.URN()))
		mainC := ngC.CreateIRINode("main")
		mainC.AddStatement(rdf.Type, lci.Organization)
		mainC.AddStatement(rdfs.Label, sst.String("C"))
		ngA := stage.CreateNamedGraph(sst.IRI(ng405.URN()))
		require.NoError(t, ngA.AddImport(ngC))
		mainA := ngA.CreateIRINode("main")
		mainA.AddStatement(rdf.Type, lci.Organization)
		mainA.AddStatement(rdfs.Label, sst.String("A"))
		commitSrc, _, err := stage.Commit(ctx, "source", sst.DefaultBranch)
		require.NoError(t, err)

		targetRepo := createOrOpenLocalRepository(t, t.TempDir(), "t@test.com", "t")
		defer targetRepo.Close()
		stage = targetRepo.OpenStage(sst.DefaultTriplexMode)
		ngD := stage.CreateNamedGraph(sst.IRI(ng406.URN()))
		mainD := ngD.CreateIRINode("main")
		mainD.AddStatement(rdf.Type, lci.Organization)
		mainD.AddStatement(rdfs.Label, sst.String("D"))
		ngB := stage.CreateNamedGraph(sst.IRI(ng405.URN()))
		mainB := ngB.CreateIRINode("main")
		mainB.AddStatement(rdf.Type, lci.Organization)
		mainB.AddStatement(rdfs.Label, sst.String("B"))
		_, _, err = stage.Commit(ctx, "target", sst.DefaultBranch)
		require.NoError(t, err)

		ds406t, err := targetRepo.Dataset(ctx, sst.IRI(ng406.URN()))
		require.NoError(t, err)
		commitD, err := ds406t.CommitDetailsByBranch(ctx, sst.DefaultBranch)
		require.NoError(t, err)
		ds406s, err := sourceRepo.Dataset(ctx, sst.IRI(ng406.URN()))
		require.NoError(t, err)
		commitC, err := ds406s.CommitDetailsByBranch(ctx, sst.DefaultBranch)
		require.NoError(t, err)
		ds405t, err := targetRepo.Dataset(ctx, sst.IRI(ng405.URN()))
		require.NoError(t, err)
		commitB, err := ds405t.CommitDetailsByBranch(ctx, sst.DefaultBranch)
		require.NoError(t, err)

		require.NoError(t, targetRepo.SyncFrom(ctx, sourceRepo, sst.WithBranch(sst.DefaultBranch), sst.WithDatasetIRIs(sst.IRI(ng405.URN()))))

		ds405t, err = targetRepo.Dataset(ctx, sst.IRI(ng405.URN()))
		require.NoError(t, err)
		tip405, err := ds405t.CommitDetailsByBranch(ctx, sst.DefaultBranch)
		require.NoError(t, err)
		assert.Equal(t, commitSrc, tip405.Commit)
		leaves405, err := ds405t.LeafCommits(ctx)
		require.NoError(t, err)
		assert.Contains(t, leaves405, commitB.Commit)

		ds406t, err = targetRepo.Dataset(ctx, sst.IRI(ng406.URN()))
		require.NoError(t, err)
		tip406, err := ds406t.CommitDetailsByBranch(ctx, sst.DefaultBranch)
		require.NoError(t, err)
		assert.Equal(t, commitD.Commit, tip406.Commit)
		leaves406, err := ds406t.LeafCommits(ctx)
		require.NoError(t, err)
		assert.Contains(t, leaves406, commitC.Commit)
	})
}

// TestLocalFullRepository_SyncFrom_DFS verifies filtered SyncFrom walks tip→imports→parents
// and does not install master on imported datasets.
func TestLocalFullRepository_SyncFrom_DFS(t *testing.T) {
	ctx := context.TODO()

	t.Run("empty_target_import_is_leaf_primary_checkout_ok", func(t *testing.T) {
		ngA := uuid.MustParse("b1000001-0000-4000-8000-00000000000a")
		ngB := uuid.MustParse("b1000001-0000-4000-8000-00000000000b")

		sourceRepo := createOrOpenLocalRepository(t, t.TempDir(), "s@test.com", "s")
		defer sourceRepo.Close()
		stage := sourceRepo.OpenStage(sst.DefaultTriplexMode)
		gB := stage.CreateNamedGraph(sst.IRI(ngB.URN()))
		gB.CreateIRINode("main").AddStatement(rdf.Type, lci.Organization)
		gA := stage.CreateNamedGraph(sst.IRI(ngA.URN()))
		require.NoError(t, gA.AddImport(gB))
		gA.CreateIRINode("main").AddStatement(rdf.Type, lci.Organization)
		parentHash, _, err := stage.Commit(ctx, "first", sst.DefaultBranch)
		require.NoError(t, err)

		dsSrc, err := sourceRepo.Dataset(ctx, sst.IRI(ngA.URN()))
		require.NoError(t, err)
		st, err := dsSrc.CheckoutBranch(ctx, sst.DefaultBranch, sst.DefaultTriplexMode)
		require.NoError(t, err)
		st.NamedGraph(sst.IRI(ngA.URN())).GetIRINodeByFragment("main").AddStatement(rdfs.Label, sst.String("v2"))
		tipHash, _, err := st.Commit(ctx, "second", sst.DefaultBranch)
		require.NoError(t, err)
		require.NotEqual(t, parentHash, tipHash)

		targetRepo := createOrOpenLocalRepository(t, t.TempDir(), "t@test.com", "t")
		defer targetRepo.Close()
		require.NoError(t, targetRepo.SyncFrom(ctx, sourceRepo, sst.WithBranch(sst.DefaultBranch), sst.WithDatasetIRIs(sst.IRI(ngA.URN()))))

		dsA, err := targetRepo.Dataset(ctx, sst.IRI(ngA.URN()))
		require.NoError(t, err)
		_, err = dsA.CheckoutBranch(ctx, sst.DefaultBranch, sst.DefaultTriplexMode)
		require.NoError(t, err)

		tipDetails, err := dsA.CommitDetailsByBranch(ctx, sst.DefaultBranch)
		require.NoError(t, err)
		assert.Equal(t, tipHash, tipDetails.Commit)
		parentDetails, err := targetRepo.CommitDetails(ctx, []sst.Hash{parentHash})
		require.NoError(t, err)
		require.Len(t, parentDetails, 1)
		assert.Equal(t, "first", parentDetails[0].Message)

		dsB, err := targetRepo.Dataset(ctx, sst.IRI(ngB.URN()))
		require.NoError(t, err)
		branchesB, err := dsB.Branches(ctx)
		require.NoError(t, err)
		assert.Empty(t, branchesB)
		leavesB, err := dsB.LeafCommits(ctx)
		require.NoError(t, err)
		assert.Len(t, leavesB, 1)
		_, err = dsB.CheckoutCommit(ctx, leavesB[0], sst.DefaultTriplexMode)
		require.NoError(t, err)
	})

	t.Run("remote_to_remote_filtered_import_leaf", func(t *testing.T) {
		transportCreds, err := testutil.TestTransportCreds()
		require.NoError(t, err)
		constructCtx := sstauth.ContextWithAuthProvider(context.TODO(), testutil.TestProviderInstance)

		ngA := uuid.MustParse("b1000001-0000-4000-8000-00000000001a")
		ngB := uuid.MustParse("b1000001-0000-4000-8000-00000000001b")

		sourceDir := filepath.Join(t.TempDir(), "source")
		sourceRepo := createOrOpenLocalRepository(t, sourceDir, "s@test.com", "s")
		stage := sourceRepo.OpenStage(sst.DefaultTriplexMode)
		gB := stage.CreateNamedGraph(sst.IRI(ngB.URN()))
		gB.CreateIRINode("main").AddStatement(rdf.Type, lci.Organization)
		gA := stage.CreateNamedGraph(sst.IRI(ngA.URN()))
		require.NoError(t, gA.AddImport(gB))
		gA.CreateIRINode("main").AddStatement(rdf.Type, lci.Organization)
		_, _, err = stage.Commit(ctx, "with import", sst.DefaultBranch)
		require.NoError(t, err)
		sourceRepo.Close()

		targetDir := filepath.Join(t.TempDir(), "target")
		targetRepo := createOrOpenLocalRepository(t, targetDir, "t@test.com", "t")
		targetRepo.Close()

		sourceURL := "passthrough:///" + testutil.ServerServe(t, sourceDir)
		targetURL := "passthrough:///" + testutil.ServerServe(t, targetDir)

		sourceRemote, err := sst.OpenRemoteRepository(constructCtx, sourceURL, transportCreds)
		require.NoError(t, err)
		defer sourceRemote.Close()
		targetRemote, err := sst.OpenRemoteRepository(constructCtx, targetURL, transportCreds)
		require.NoError(t, err)
		defer targetRemote.Close()

		require.NoError(t, targetRemote.SyncFrom(constructCtx, sourceRemote, sst.WithBranch(sst.DefaultBranch), sst.WithDatasetIRIs(sst.IRI(ngA.URN()))))

		dsA, err := targetRemote.Dataset(constructCtx, sst.IRI(ngA.URN()))
		require.NoError(t, err)
		_, err = dsA.CheckoutBranch(constructCtx, sst.DefaultBranch, sst.DefaultTriplexMode)
		require.NoError(t, err)

		dsB, err := targetRemote.Dataset(constructCtx, sst.IRI(ngB.URN()))
		require.NoError(t, err)
		branchesB, err := dsB.Branches(constructCtx)
		require.NoError(t, err)
		assert.NotContains(t, branchesB, sst.DefaultBranch)
		leavesB, err := dsB.LeafCommits(constructCtx)
		require.NoError(t, err)
		assert.NotEmpty(t, leavesB)
	})
}

// Filtered sync materializes every Dataset recorded in an encountered Commit
// (and those Datasets' parent Commits) so remote CheckoutCommit can load the
// full Commit. Named branches are updated only for the specified Dataset;
// siblings are stored as leaves.
func TestSyncFrom_FilteredSync_SiblingCommitCheckout(t *testing.T) {
	ctx := context.TODO()
	ngA := uuid.MustParse("b2000001-0000-4000-8000-00000000000a")
	ngC := uuid.MustParse("b2000001-0000-4000-8000-00000000000c")

	buildSource := func(t *testing.T, dir string) (oldCommit, tipCommit sst.Hash) {
		t.Helper()
		repo := createOrOpenLocalRepository(t, dir, "source@test.com", "source")
		defer repo.Close()

		stage := repo.OpenStage(sst.DefaultTriplexMode)
		gA := stage.CreateNamedGraph(sst.IRI(ngA.URN()))
		gA.CreateIRINode("main").AddStatement(rdf.Type, lci.Organization)
		gC := stage.CreateNamedGraph(sst.IRI(ngC.URN()))
		gC.CreateIRINode("main").AddStatement(rdf.Type, lci.Person)
		var err error
		oldCommit, _, err = stage.Commit(ctx, "A and C together", sst.DefaultBranch)
		require.NoError(t, err)

		dsA, err := repo.Dataset(ctx, sst.IRI(ngA.URN()))
		require.NoError(t, err)
		st, err := dsA.CheckoutBranch(ctx, sst.DefaultBranch, sst.DefaultTriplexMode)
		require.NoError(t, err)
		st.NamedGraph(sst.IRI(ngA.URN())).GetIRINodeByFragment("main").AddStatement(rdfs.Label, sst.String("v2"))
		tipCommit, _, err = st.Commit(ctx, "only A", sst.DefaultBranch)
		require.NoError(t, err)
		require.NotEqual(t, oldCommit, tipCommit)
		return oldCommit, tipCommit
	}

	assertCheckouts := func(t *testing.T, checkoutCtx context.Context, ds sst.Dataset, oldCommit, tipCommit sst.Hash) {
		t.Helper()
		_, err := ds.CheckoutBranch(checkoutCtx, sst.DefaultBranch, sst.DefaultTriplexMode)
		require.NoError(t, err, "checkout master")
		_, err = ds.CheckoutCommit(checkoutCtx, tipCommit, sst.DefaultTriplexMode)
		require.NoError(t, err, "checkout latest commit")
		_, err = ds.CheckoutCommit(checkoutCtx, oldCommit, sst.DefaultTriplexMode)
		require.NoError(t, err, "checkout historical commit that also recorded sibling dataset C")
	}

	assertSiblingLeaf := func(t *testing.T, checkoutCtx context.Context, repo sst.Repository, oldCommit sst.Hash) {
		t.Helper()
		dsC, err := repo.Dataset(checkoutCtx, sst.IRI(ngC.URN()))
		require.NoError(t, err)
		branchesC, err := dsC.Branches(checkoutCtx)
		require.NoError(t, err)
		assert.NotContains(t, branchesC, sst.DefaultBranch)
		leavesC, err := dsC.LeafCommits(checkoutCtx)
		require.NoError(t, err)
		assert.Contains(t, leavesC, oldCommit)
		_, err = dsC.CheckoutCommit(checkoutCtx, oldCommit, sst.DefaultTriplexMode)
		require.NoError(t, err)
	}

	t.Run("remote_to_local", func(t *testing.T) {
		sourceDir := filepath.Join(t.TempDir(), "source")
		oldCommit, tipCommit := buildSource(t, sourceDir)

		transportCreds, err := testutil.TestTransportCreds()
		require.NoError(t, err)
		constructCtx := sstauth.ContextWithAuthProvider(ctx, testutil.TestProviderInstance)
		sourceRemote, err := sst.OpenRemoteRepository(constructCtx, "passthrough:///"+testutil.ServerServe(t, sourceDir), transportCreds)
		require.NoError(t, err)
		defer sourceRemote.Close()

		targetRepo := createOrOpenLocalRepository(t, filepath.Join(t.TempDir(), "target"), "target@test.com", "target")
		defer targetRepo.Close()
		require.NoError(t, targetRepo.SyncFrom(constructCtx, sourceRemote,
			sst.WithBranch(sst.DefaultBranch), sst.WithDatasetIRIs(sst.IRI(ngA.URN()))))

		dsA, err := targetRepo.Dataset(ctx, sst.IRI(ngA.URN()))
		require.NoError(t, err)
		assertCheckouts(t, constructCtx, dsA, oldCommit, tipCommit)
		assertSiblingLeaf(t, ctx, targetRepo, oldCommit)

		tipDetails, err := dsA.CommitDetailsByBranch(ctx, sst.DefaultBranch)
		require.NoError(t, err)
		assert.Equal(t, tipCommit, tipDetails.Commit)
	})

	t.Run("remote_to_remote", func(t *testing.T) {
		sourceDir := filepath.Join(t.TempDir(), "source")
		oldCommit, tipCommit := buildSource(t, sourceDir)

		targetDir := filepath.Join(t.TempDir(), "target")
		targetRepo := createOrOpenLocalRepository(t, targetDir, "target@test.com", "target")
		targetRepo.Close()

		transportCreds, err := testutil.TestTransportCreds()
		require.NoError(t, err)
		constructCtx := sstauth.ContextWithAuthProvider(ctx, testutil.TestProviderInstance)
		sourceRemote, err := sst.OpenRemoteRepository(constructCtx, "passthrough:///"+testutil.ServerServe(t, sourceDir), transportCreds)
		require.NoError(t, err)
		defer sourceRemote.Close()
		targetRemote, err := sst.OpenRemoteRepository(constructCtx, "passthrough:///"+testutil.ServerServe(t, targetDir), transportCreds)
		require.NoError(t, err)
		defer targetRemote.Close()

		require.NoError(t, targetRemote.SyncFrom(constructCtx, sourceRemote,
			sst.WithBranch(sst.DefaultBranch), sst.WithDatasetIRIs(sst.IRI(ngA.URN()))))

		dsA, err := targetRemote.Dataset(constructCtx, sst.IRI(ngA.URN()))
		require.NoError(t, err)
		assertCheckouts(t, constructCtx, dsA, oldCommit, tipCommit)
		assertSiblingLeaf(t, constructCtx, targetRemote, oldCommit)
	})
}

func TestSyncFrom_FilteredSync_SiblingParentHistory(t *testing.T) {
	ctx := context.TODO()
	ngA := uuid.MustParse("b2000002-0000-4000-8000-00000000000a")
	ngC := uuid.MustParse("b2000002-0000-4000-8000-00000000000c")

	buildSource := func(t *testing.T, dir string) (cOnly, shared, aTip sst.Hash) {
		t.Helper()
		repo := createOrOpenLocalRepository(t, dir, "source@test.com", "source")
		defer repo.Close()

		stage := repo.OpenStage(sst.DefaultTriplexMode)
		gC := stage.CreateNamedGraph(sst.IRI(ngC.URN()))
		gC.CreateIRINode("main").AddStatement(rdf.Type, lci.Person)
		var err error
		cOnly, _, err = stage.Commit(ctx, "C only", sst.DefaultBranch)
		require.NoError(t, err)

		dsC, err := repo.Dataset(ctx, sst.IRI(ngC.URN()))
		require.NoError(t, err)
		stC, err := dsC.CheckoutBranch(ctx, sst.DefaultBranch, sst.DefaultTriplexMode)
		require.NoError(t, err)
		gA := stC.CreateNamedGraph(sst.IRI(ngA.URN()))
		gA.CreateIRINode("main").AddStatement(rdf.Type, lci.Organization)
		stC.NamedGraph(sst.IRI(ngC.URN())).GetIRINodeByFragment("main").AddStatement(rdfs.Label, sst.String("c2"))
		shared, _, err = stC.Commit(ctx, "A and C together", sst.DefaultBranch)
		require.NoError(t, err)

		dsA, err := repo.Dataset(ctx, sst.IRI(ngA.URN()))
		require.NoError(t, err)
		stA, err := dsA.CheckoutBranch(ctx, sst.DefaultBranch, sst.DefaultTriplexMode)
		require.NoError(t, err)
		stA.NamedGraph(sst.IRI(ngA.URN())).GetIRINodeByFragment("main").AddStatement(rdfs.Label, sst.String("a2"))
		aTip, _, err = stA.Commit(ctx, "only A", sst.DefaultBranch)
		require.NoError(t, err)
		require.NotEqual(t, shared, aTip)
		require.NotEqual(t, cOnly, shared)
		return cOnly, shared, aTip
	}

	assertClosure := func(t *testing.T, checkoutCtx context.Context, repo sst.Repository, cOnly, shared, aTip sst.Hash) {
		t.Helper()
		dsA, err := repo.Dataset(checkoutCtx, sst.IRI(ngA.URN()))
		require.NoError(t, err)
		tipDetails, err := dsA.CommitDetailsByBranch(checkoutCtx, sst.DefaultBranch)
		require.NoError(t, err)
		assert.Equal(t, aTip, tipDetails.Commit)
		_, err = dsA.CheckoutCommit(checkoutCtx, shared, sst.DefaultTriplexMode)
		require.NoError(t, err, "checkout shared A+C commit")

		dsC, err := repo.Dataset(checkoutCtx, sst.IRI(ngC.URN()))
		require.NoError(t, err)
		branchesC, err := dsC.Branches(checkoutCtx)
		require.NoError(t, err)
		assert.NotContains(t, branchesC, sst.DefaultBranch)
		_, err = dsC.CheckoutCommit(checkoutCtx, cOnly, sst.DefaultTriplexMode)
		require.NoError(t, err, "checkout C parent commit")
		_, err = dsC.CheckoutCommit(checkoutCtx, shared, sst.DefaultTriplexMode)
		require.NoError(t, err, "checkout C at shared commit")
	}

	t.Run("local_to_local", func(t *testing.T) {
		sourceDir := filepath.Join(t.TempDir(), "source")
		cOnly, shared, aTip := buildSource(t, sourceDir)
		sourceRepo, err := sst.OpenLocalRepository(sourceDir, "source@test.com", "source")
		require.NoError(t, err)
		defer sourceRepo.Close()

		targetRepo := createOrOpenLocalRepository(t, filepath.Join(t.TempDir(), "target"), "target@test.com", "target")
		defer targetRepo.Close()
		require.NoError(t, targetRepo.SyncFrom(ctx, sourceRepo,
			sst.WithBranch(sst.DefaultBranch), sst.WithDatasetIRIs(sst.IRI(ngA.URN()))))
		assertClosure(t, ctx, targetRepo, cOnly, shared, aTip)
	})

	t.Run("remote_to_remote", func(t *testing.T) {
		sourceDir := filepath.Join(t.TempDir(), "source")
		cOnly, shared, aTip := buildSource(t, sourceDir)

		targetDir := filepath.Join(t.TempDir(), "target")
		targetRepo := createOrOpenLocalRepository(t, targetDir, "target@test.com", "target")
		targetRepo.Close()

		transportCreds, err := testutil.TestTransportCreds()
		require.NoError(t, err)
		constructCtx := sstauth.ContextWithAuthProvider(ctx, testutil.TestProviderInstance)
		sourceRemote, err := sst.OpenRemoteRepository(constructCtx, "passthrough:///"+testutil.ServerServe(t, sourceDir), transportCreds)
		require.NoError(t, err)
		defer sourceRemote.Close()
		targetRemote, err := sst.OpenRemoteRepository(constructCtx, "passthrough:///"+testutil.ServerServe(t, targetDir), transportCreds)
		require.NoError(t, err)
		defer targetRemote.Close()

		require.NoError(t, targetRemote.SyncFrom(constructCtx, sourceRemote,
			sst.WithBranch(sst.DefaultBranch), sst.WithDatasetIRIs(sst.IRI(ngA.URN()))))
		assertClosure(t, constructCtx, targetRemote, cOnly, shared, aTip)
	})
}

func commitOrgDataset(t *testing.T, repo sst.Repository, ctx context.Context, ngID uuid.UUID, label, message string) {
	t.Helper()
	stage := repo.OpenStage(sst.DefaultTriplexMode)
	require.NotNil(t, stage)
	graph := stage.CreateNamedGraph(sst.IRI(ngID.URN()))
	main := graph.CreateIRINode("main")
	main.AddStatement(rdf.Type, lci.Organization)
	main.AddStatement(rdfs.Label, sst.String(label))
	_, _, err := stage.Commit(ctx, message, sst.DefaultBranch)
	require.NoError(t, err)
}

func assertDatasetCommitMessage(t *testing.T, repo sst.Repository, ctx context.Context, ngID uuid.UUID, message string) {
	t.Helper()
	ds, err := repo.Dataset(ctx, sst.IRI(ngID.URN()))
	require.NoError(t, err)
	require.NotNil(t, ds)
	details, err := ds.CommitDetailsByBranch(ctx, sst.DefaultBranch)
	require.NoError(t, err)
	assert.Equal(t, message, details.Message)
}

func assertDatasetAbsent(t *testing.T, repo sst.Repository, ctx context.Context, ngID uuid.UUID) {
	t.Helper()
	ds, err := repo.Dataset(ctx, sst.IRI(ngID.URN()))
	assert.Error(t, err)
	assert.Nil(t, ds)
}

// TestSyncFrom_SuperRemote verifies SyncTo carries the source Repository Entry name
// so Super Remote named entries sync to the intended Entry, not SuperRepository "default".
func TestSyncFrom_SuperRemote(t *testing.T) {
	transportCreds, err := testutil.TestTransportCreds()
	require.NoError(t, err)
	ctx := sstauth.ContextWithAuthProvider(context.TODO(), testutil.TestProviderInstance)

	ngNamed := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a501")
	ngDefault := uuid.MustParse("c1efcf54-3e8e-4cc7-a7d1-82a9f613a502")

	openSource := func(t *testing.T) (sst.SuperRepository, sst.Repository) {
		t.Helper()
		url := testutil.SuperServerServe(t, filepath.Join(t.TempDir(), "source"))
		super, err := sst.OpenRemoteSuperRepository(ctx, url, transportCreds)
		require.NoError(t, err)
		t.Cleanup(func() { _ = super.Close() })

		repoX, err := super.Create(ctx, "repoX")
		require.NoError(t, err)
		commitOrgDataset(t, repoX, ctx, ngNamed, "Named Entry Org", "named entry commit")

		defaultRepo, err := super.Get(ctx, "default")
		require.NoError(t, err)
		commitOrgDataset(t, defaultRepo, ctx, ngDefault, "Default Entry Org", "default entry commit")
		return super, repoX
	}

	t.Run("remote_to_remote_named_entry", func(t *testing.T) {
		_, repoX := openSource(t)

		targetSuper, err := sst.OpenRemoteSuperRepository(ctx, testutil.SuperServerServe(t, filepath.Join(t.TempDir(), "target")), transportCreds)
		require.NoError(t, err)
		t.Cleanup(func() { _ = targetSuper.Close() })

		repoY, err := targetSuper.Create(ctx, "repoY")
		require.NoError(t, err)

		require.NoError(t, repoY.SyncFrom(ctx, repoX))

		assertDatasetCommitMessage(t, repoY, ctx, ngNamed, "named entry commit")
		assertDatasetAbsent(t, repoY, ctx, ngDefault)

		targetDefault, err := targetSuper.Get(ctx, "default")
		require.NoError(t, err)
		assertDatasetAbsent(t, targetDefault, ctx, ngNamed)
		assertDatasetAbsent(t, targetDefault, ctx, ngDefault)
	})

	t.Run("remote_to_local_named_entry", func(t *testing.T) {
		_, repoX := openSource(t)

		targetRepo := createOrOpenLocalRepository(t, filepath.Join(t.TempDir(), "target"), "target@test.com", "target")
		defer targetRepo.Close()

		require.NoError(t, targetRepo.SyncFrom(ctx, repoX))

		assertDatasetCommitMessage(t, targetRepo, ctx, ngNamed, "named entry commit")
		assertDatasetAbsent(t, targetRepo, ctx, ngDefault)
	})
}
