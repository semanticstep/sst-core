// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/sst_test/testutil"
	"github.com/semanticstep/sst-core/sstauth"
	"github.com/semanticstep/sst-core/vocabularies/rdf"
	"github.com/semanticstep/sst-core/vocabularies/rep"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func createDatasetHistoryFixture(t *testing.T, dir string) (sst.IRI, sst.Hash, sst.Hash, sst.Hash) {
	t.Helper()
	ctx := context.TODO()
	datasetIRI := sst.IRI(uuid.MustParse("4fb1ec32-554d-4de6-b96b-6d808b672691").URN())

	repo, err := sst.CreateLocalRepository(dir, "default@semanticstep.net", "default", true)
	require.NoError(t, err)
	defer repo.Close()

	stage := repo.OpenStage(sst.DefaultTriplexMode)
	graph := stage.CreateNamedGraph(datasetIRI)
	graph.CreateIRINode("a").AddStatement(rdf.Type, rep.SchematicPort)
	commitA, _, err := stage.Commit(ctx, "A", sst.DefaultBranch)
	require.NoError(t, err)

	graph.CreateIRINode("b").AddStatement(rdf.Type, rep.Angle)
	commitB, _, err := stage.Commit(ctx, "B", sst.DefaultBranch)
	require.NoError(t, err)

	dataset, err := repo.Dataset(ctx, datasetIRI)
	require.NoError(t, err)
	feature, err := dataset.CheckoutCommit(ctx, commitA, sst.DefaultTriplexMode)
	require.NoError(t, err)
	feature.NamedGraph(datasetIRI).CreateIRINode("c").AddStatement(rdf.Type, rep.SchematicPort)
	commitC, _, err := feature.Commit(ctx, "C", "feature")
	require.NoError(t, err)

	return datasetIRI, commitA, commitB, commitC
}

func assertPagedDatasetHistory(t *testing.T, ctx context.Context, dataset sst.Dataset, commitA, commitB, commitC sst.Hash) {
	t.Helper()
	var entries []sst.DatasetHistoryEntry
	cursor := ""
	for {
		page, err := dataset.CommitHistoryPage(ctx, sst.DatasetHistoryOptions{PageSize: 1, Cursor: cursor})
		require.NoError(t, err)
		require.LessOrEqual(t, len(page.Entries), 1)
		entries = append(entries, page.Entries...)
		cursor = page.NextCursor
		if cursor == "" {
			break
		}
	}
	require.Len(t, entries, 3)
	assert.ElementsMatch(t, []sst.Hash{commitB, commitC}, []sst.Hash{entries[0].Commit, entries[1].Commit})
	assert.Equal(t, commitA, entries[2].Commit)
	assert.False(t, entries[0].DatasetRevision.IsNil())
	assert.NotEmpty(t, entries[0].Author)
}

func Test_LocalFullRepository_DatasetCommitHistory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), t.Name())
	datasetIRI, commitA, commitB, commitC := createDatasetHistoryFixture(t, dir)
	repo, err := sst.OpenLocalRepository(dir, "default@semanticstep.net", "default")
	require.NoError(t, err)
	defer repo.Close()
	dataset, err := repo.Dataset(context.TODO(), datasetIRI)
	require.NoError(t, err)
	assertPagedDatasetHistory(t, context.TODO(), dataset, commitA, commitB, commitC)

	otherIRI := sst.IRI(uuid.MustParse("a6f7bbec-f357-4c9b-b9ef-68140b31b967").URN())
	stage := repo.OpenStage(sst.DefaultTriplexMode)
	stage.CreateNamedGraph(otherIRI).CreateIRINode("other").AddStatement(rdf.Type, rep.Angle)
	otherCommit, _, err := stage.Commit(context.TODO(), "other", sst.DefaultBranch)
	require.NoError(t, err)
	_, err = dataset.CommitHistoryPage(context.TODO(), sst.DatasetHistoryOptions{Starts: []sst.Hash{otherCommit}})
	assert.ErrorIs(t, err, sst.ErrCommitNotFound)
}

func Test_LocalFullRepository_DatasetCommitHistoryPage_Behavior(t *testing.T) {
	dir := filepath.Join(t.TempDir(), t.Name())
	datasetIRI, commitA, commitB, commitC := createDatasetHistoryFixture(t, dir)
	ctx := context.TODO()
	repo, err := sst.OpenLocalRepository(dir, "default@semanticstep.net", "default")
	require.NoError(t, err)
	defer repo.Close()
	dataset, err := repo.Dataset(ctx, datasetIRI)
	require.NoError(t, err)

	t.Run("specified_start_follows_only_reachable_parents", func(t *testing.T) {
		first, err := dataset.CommitHistoryPage(ctx, sst.DatasetHistoryOptions{
			Starts:   []sst.Hash{commitB},
			PageSize: 1,
		})
		require.NoError(t, err)
		require.Len(t, first.Entries, 1)
		assert.Equal(t, commitB, first.Entries[0].Commit)
		assert.Equal(t, []sst.Hash{commitA}, first.Entries[0].ParentCommits)
		assert.NotEmpty(t, first.NextCursor)

		second, err := dataset.CommitHistoryPage(ctx, sst.DatasetHistoryOptions{
			PageSize: 1,
			Cursor:   first.NextCursor,
		})
		require.NoError(t, err)
		require.Len(t, second.Entries, 1)
		assert.Equal(t, commitA, second.Entries[0].Commit)
		assert.Empty(t, second.NextCursor)
	})

	t.Run("multiple_starts_share_one_ancestor", func(t *testing.T) {
		page, err := dataset.CommitHistoryPage(ctx, sst.DatasetHistoryOptions{
			Starts:   []sst.Hash{commitB, commitC, commitB},
			PageSize: 10,
		})
		require.NoError(t, err)
		require.Len(t, page.Entries, 3)
		assert.ElementsMatch(t, []sst.Hash{commitB, commitC}, []sst.Hash{page.Entries[0].Commit, page.Entries[1].Commit})
		assert.Equal(t, commitA, page.Entries[2].Commit)
		assert.Empty(t, page.NextCursor)
	})

	t.Run("entry_is_lightweight_but_complete_for_history", func(t *testing.T) {
		page, err := dataset.CommitHistoryPage(ctx, sst.DatasetHistoryOptions{
			Starts:   []sst.Hash{commitB},
			PageSize: 1,
		})
		require.NoError(t, err)
		entry := page.Entries[0]
		assert.Equal(t, commitB, entry.Commit)
		assert.False(t, entry.DatasetRevision.IsNil())
		assert.Equal(t, []sst.Hash{commitA}, entry.ParentCommits)
		assert.Equal(t, "default@semanticstep.net", entry.Author)
		assert.False(t, entry.AuthorDate.IsZero())
		assert.Equal(t, "B", entry.Message)
	})

	t.Run("cursor_cannot_be_combined_with_new_starts", func(t *testing.T) {
		first, err := dataset.CommitHistoryPage(ctx, sst.DatasetHistoryOptions{PageSize: 1})
		require.NoError(t, err)
		require.NotEmpty(t, first.NextCursor)
		_, err = dataset.CommitHistoryPage(ctx, sst.DatasetHistoryOptions{
			Starts:   []sst.Hash{commitA},
			PageSize: 1,
			Cursor:   first.NextCursor,
		})
		assert.Error(t, err)
	})

	t.Run("invalid_page_size_and_cursor_are_rejected", func(t *testing.T) {
		_, err := dataset.CommitHistoryPage(ctx, sst.DatasetHistoryOptions{PageSize: 1001})
		assert.Error(t, err)
		_, err = dataset.CommitHistoryPage(ctx, sst.DatasetHistoryOptions{PageSize: 1, Cursor: "not-a-cursor"})
		assert.Error(t, err)
	})

	t.Run("cursor_belongs_to_one_dataset", func(t *testing.T) {
		first, err := dataset.CommitHistoryPage(ctx, sst.DatasetHistoryOptions{PageSize: 1})
		require.NoError(t, err)
		require.NotEmpty(t, first.NextCursor)

		otherIRI := sst.IRI(uuid.MustParse("04d0b352-0546-4871-9872-cfb6d4585236").URN())
		stage := repo.OpenStage(sst.DefaultTriplexMode)
		stage.CreateNamedGraph(otherIRI).CreateIRINode("other").AddStatement(rdf.Type, rep.Angle)
		_, _, err = stage.Commit(ctx, "other Dataset", sst.DefaultBranch)
		require.NoError(t, err)
		other, err := repo.Dataset(ctx, otherIRI)
		require.NoError(t, err)
		_, err = other.CommitHistoryPage(ctx, sst.DatasetHistoryOptions{PageSize: 1, Cursor: first.NextCursor})
		assert.Error(t, err)
	})
}

func Test_RemoteRepository_DatasetCommitHistory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), t.Name())
	datasetIRI, commitA, commitB, commitC := createDatasetHistoryFixture(t, dir)
	url := testutil.ServerServe(t, dir)
	transportCreds, err := testutil.TestTransportCreds()
	require.NoError(t, err)
	ctx := sstauth.ContextWithAuthProvider(context.TODO(), testutil.TestProviderInstance)
	repo, err := sst.OpenRemoteRepository(ctx, url, transportCreds)
	require.NoError(t, err)
	defer repo.Close()
	dataset, err := repo.Dataset(ctx, datasetIRI)
	require.NoError(t, err)
	assertPagedDatasetHistory(t, ctx, dataset, commitA, commitB, commitC)

	first, err := dataset.CommitHistoryPage(ctx, sst.DatasetHistoryOptions{
		Starts:   []sst.Hash{commitB},
		PageSize: 1,
	})
	require.NoError(t, err)
	require.Len(t, first.Entries, 1)
	assert.Equal(t, commitB, first.Entries[0].Commit)
	second, err := dataset.CommitHistoryPage(ctx, sst.DatasetHistoryOptions{
		PageSize: 1,
		Cursor:   first.NextCursor,
	})
	require.NoError(t, err)
	require.Len(t, second.Entries, 1)
	assert.Equal(t, commitA, second.Entries[0].Commit)
	assert.Empty(t, second.NextCursor)

	_, err = dataset.CommitHistoryPage(ctx, sst.DatasetHistoryOptions{PageSize: 1001})
	assert.Error(t, err)

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = dataset.CommitHistoryPage(cancelled, sst.DatasetHistoryOptions{Starts: []sst.Hash{commitB}})
	require.ErrorIs(t, err, context.Canceled)
}

func Test_DatasetCommitHistoryIncludesRevisionRelationships(t *testing.T) {
	ctx := context.TODO()
	dir := filepath.Join(t.TempDir(), t.Name())
	rootIRI := sst.IRI(uuid.MustParse("fe393592-676f-4d73-8a82-59accae8f057").URN())
	importedIRI := sst.IRI(uuid.MustParse("dd3a1990-d686-4c6c-b668-0664f776fd87").URN())

	local, err := sst.CreateLocalRepository(dir, "default@semanticstep.net", "default", true)
	require.NoError(t, err)
	stage := local.OpenStage(sst.DefaultTriplexMode)
	root := stage.CreateNamedGraph(rootIRI)
	root.CreateIRINode("root").AddStatement(rdf.Type, rep.Angle)
	imported := stage.CreateNamedGraph(importedIRI)
	imported.CreateIRINode("imported").AddStatement(rdf.Type, rep.SchematicPort)
	require.NoError(t, root.AddImport(imported))
	commit, _, err := stage.Commit(ctx, "Dataset import", sst.DefaultBranch)
	require.NoError(t, err)

	assertRelationships := func(t *testing.T, repository sst.Repository, requestContext context.Context) {
		dataset, datasetErr := repository.Dataset(requestContext, rootIRI)
		require.NoError(t, datasetErr)
		page, historyErr := dataset.CommitHistoryPage(requestContext, sst.DatasetHistoryOptions{
			Starts:   []sst.Hash{commit},
			PageSize: 1,
		})
		require.NoError(t, historyErr)
		require.Len(t, page.Entries, 1)
		entry := page.Entries[0]
		assert.False(t, entry.DefaultNamedGraphRevision.IsNil())
		require.Contains(t, entry.ImportedDatasetRevisions, importedIRI)
		assert.False(t, entry.ImportedDatasetRevisions[importedIRI].IsNil())
		require.Contains(t, entry.ImportedNamedGraphRevisions, importedIRI)
		assert.False(t, entry.ImportedNamedGraphRevisions[importedIRI].IsNil())
	}

	t.Run("local", func(t *testing.T) {
		assertRelationships(t, local, ctx)
	})
	require.NoError(t, local.Close())

	t.Run("remote", func(t *testing.T) {
		url := testutil.ServerServe(t, dir)
		transportCreds, credsErr := testutil.TestTransportCreds()
		require.NoError(t, credsErr)
		remoteContext := sstauth.ContextWithAuthProvider(context.TODO(), testutil.TestProviderInstance)
		remote, remoteErr := sst.OpenRemoteRepository(remoteContext, url, transportCreds)
		require.NoError(t, remoteErr)
		defer remote.Close()
		assertRelationships(t, remote, remoteContext)
	})
}
