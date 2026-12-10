// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"context"
	"errors"
	"syscall"
	"testing"

	"github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/mapping"
	"github.com/blevesearch/bleve/v2/search/query"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type failedCommitIndexUpdater struct {
	bleveIndexUpdaterI
	called bool
}

func (u *failedCommitIndexUpdater) updateAfterCommit(
	_ context.Context, repo Repository, _ Stage, _ postCommitNotifier, _ commitInfo, _ []uuid.UUID, _ string,
) {
	u.called = true
	repo.(*localFullRepository).bleveIndex.(*healthAwareIndex).recordError(errors.New("injected Bleve update failure"))
}

func TestLocalFullCommitRollsBackAtEachCheckpoint(t *testing.T) {
	for _, scenario := range []struct {
		name, phase string
		failure     error
	}{
		{"writer-error", "named-graph-write", errors.New("injected writer failure")},
		{"disk-full", "named-graph-write", syscall.ENOSPC},
		{"named-graph-1", "named-graph-1", errors.New("injected Commit failure")},
		{"named-graph-2", "named-graph-2", errors.New("injected Commit failure")},
		{"named-graph-revisions", "named-graph-revisions", errors.New("injected Commit failure")},
		{"dataset-revisions", "dataset-revisions", errors.New("injected Commit failure")},
		{"commit-record", "commit-record", errors.New("injected Commit failure")},
		{"branch-refs", "branch-refs", errors.New("injected Commit failure")},
		{"before-transaction-commit", "before-transaction-commit", errors.New("injected Commit failure")},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			repo, oldCommit, graphID := createIntegrityTestRepository(t)
			dir := repo.config.repositoryDir
			iri := IRI(graphID.URN())
			dataset, err := repo.Dataset(context.Background(), iri)
			require.NoError(t, err)
			st, err := dataset.CheckoutBranch(context.Background(), DefaultBranch, DefaultTriplexMode)
			require.NoError(t, err)
			graph := st.NamedGraph(iri)
			graph.CreateIRINode("new-subject").AddStatement(graph.CreateIRINode("new-predicate"), graph.CreateIRINode("new-object"))
			otherID := uuid.MustParse("10000000-0000-4000-8000-000000009999")
			other := st.CreateNamedGraph(IRI(otherID.URN()))
			other.CreateIRINode("subject").AddStatement(other.CreateIRINode("predicate"), other.CreateIRINode("object"))

			repo.commitFault = func(at string) error {
				if at == scenario.phase {
					return scenario.failure
				}
				return nil
			}
			_, _, err = st.Commit(context.Background(), "failed update", DefaultBranch)
			require.ErrorIs(t, err, scenario.failure)
			require.True(t, st.(*stage).localGraphs[graphID].flags.modified)
			require.True(t, st.(*stage).localGraphs[otherID].flags.modified)
			repo.commitFault = nil
			st.Close()
			require.NoError(t, repo.Close())

			reopened, err := OpenLocalRepository(dir, "test@example.com", "test")
			require.NoError(t, err)
			defer reopened.Close()
			full := reopened.(*localFullRepository)
			report, err := full.CheckIntegrity(context.Background(), RepositoryIntegrityOptions{})
			require.NoError(t, err)
			require.True(t, report.Valid, "%#v", report.Issues)
			require.Equal(t, 1, report.NamedGraphRevisions)
			require.Equal(t, 1, report.DatasetRevisions)
			require.Equal(t, 1, report.Commits)
			loaded, err := full.Dataset(context.Background(), iri)
			require.NoError(t, err)
			head, err := loaded.CommitDetailsByBranch(context.Background(), DefaultBranch)
			require.NoError(t, err)
			require.Equal(t, oldCommit, head.Commit)
		})
	}
}

func TestLocalFullFailedCommitKeepsUnchangedGraphDirtyForRetry(t *testing.T) {
	repo, _, graphID := createIntegrityTestRepository(t)
	defer repo.Close()
	iri := IRI(graphID.URN())
	dataset, err := repo.Dataset(context.Background(), iri)
	require.NoError(t, err)
	st, err := dataset.CheckoutBranch(context.Background(), DefaultBranch, DefaultTriplexMode)
	require.NoError(t, err)
	defer st.Close()
	st.(*stage).localGraphs[graphID].flags.modified = true
	otherID := uuid.MustParse("10000000-0000-4000-8000-000000009998")
	other := st.CreateNamedGraph(IRI(otherID.URN()))
	other.CreateIRINode("subject").AddStatement(other.CreateIRINode("predicate"), other.CreateIRINode("object"))

	injected := errors.New("failure after unchanged graph filtering")
	repo.commitFault = func(at string) error {
		if at == "dataset-revisions" {
			return injected
		}
		return nil
	}
	_, _, err = st.Commit(context.Background(), "failed update", DefaultBranch)
	require.ErrorIs(t, err, injected)
	require.True(t, st.(*stage).localGraphs[graphID].flags.modified)
	require.True(t, st.(*stage).localGraphs[otherID].flags.modified)
	repo.commitFault = nil
	_, _, err = st.Commit(context.Background(), "retry", DefaultBranch)
	require.NoError(t, err)
	report, err := repo.CheckIntegrity(context.Background(), RepositoryIntegrityOptions{})
	require.NoError(t, err)
	require.True(t, report.Valid, "%#v", report.Issues)
}

func TestLocalFullCommitCancellationRollsBack(t *testing.T) {
	repo, oldCommit, graphID := createIntegrityTestRepository(t)
	defer repo.Close()
	iri := IRI(graphID.URN())
	dataset, err := repo.Dataset(context.Background(), iri)
	require.NoError(t, err)
	st, err := dataset.CheckoutBranch(context.Background(), DefaultBranch, DefaultTriplexMode)
	require.NoError(t, err)
	defer st.Close()
	graph := st.NamedGraph(iri)
	graph.CreateIRINode("new-subject").AddStatement(graph.CreateIRINode("new-predicate"), graph.CreateIRINode("new-object"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	repo.commitFault = func(at string) error {
		if at == "commit-record" {
			cancel()
		}
		return nil
	}
	_, _, err = st.Commit(ctx, "cancelled", DefaultBranch)
	require.ErrorIs(t, err, context.Canceled)
	repo.commitFault = nil
	report, err := repo.CheckIntegrity(context.Background(), RepositoryIntegrityOptions{})
	require.NoError(t, err)
	require.True(t, report.Valid, "%#v", report.Issues)
	require.Equal(t, 1, report.Commits)
	details, err := dataset.CommitDetailsByBranch(context.Background(), DefaultBranch)
	require.NoError(t, err)
	require.Equal(t, oldCommit, details.Commit)
}

func TestLocalFullIndexFailureAfterCommitIsDetectedAndRepairedOnOpen(t *testing.T) {
	repo, oldCommit, graphID := createIntegrityTestRepository(t)
	dir := repo.config.repositoryDir
	sdi := &SSTDeriveInfo{
		DerivePackageName: "defaultderive", DerivePackageVersion: "atomicity-test",
		DefaultIndexMapping: func() *mapping.IndexMappingImpl { return bleve.NewIndexMapping() },
		DeriveDocuments: func(_ Repository, graph NamedGraph) (string, map[string]interface{}, []query.Query, error) {
			return graph.ID().String(), map[string]interface{}{"label": graph.ID().String()}, nil, nil
		},
	}
	require.NoError(t, repo.RegisterIndexHandler(sdi))
	original := repo.config.bleveIndexUpdater
	original.close()
	failing := &failedCommitIndexUpdater{bleveIndexUpdaterI: original}
	repo.config.bleveIndexUpdater = failing
	iri := IRI(graphID.URN())
	dataset, err := repo.Dataset(context.Background(), iri)
	require.NoError(t, err)
	st, err := dataset.CheckoutBranch(context.Background(), DefaultBranch, DefaultTriplexMode)
	require.NoError(t, err)
	graph := st.NamedGraph(iri)
	graph.CreateIRINode("new-subject").AddStatement(graph.CreateIRINode("new-predicate"), graph.CreateIRINode("new-object"))
	newCommit, _, err := st.Commit(context.Background(), "commit despite index failure", DefaultBranch)
	require.NoError(t, err)
	require.True(t, failing.called)
	require.NotEqual(t, oldCommit, newCommit)
	details, err := dataset.CommitDetailsByBranch(context.Background(), DefaultBranch)
	require.NoError(t, err)
	require.Equal(t, newCommit, details.Commit)
	report, err := repo.CheckIntegrity(context.Background(), RepositoryIntegrityOptions{Level: RepositoryIntegrityFull})
	require.NoError(t, err)
	requireIntegrityIssue(t, report, RepositoryIntegrityCodeBleveCommitMismatch)
	st.Close()
	require.NoError(t, repo.Close())
	reopened, err := OpenLocalRepository(dir, "test@example.com", "test")
	require.NoError(t, err)
	full := reopened.(*localFullRepository)
	defer full.Close()
	require.NoError(t, full.RegisterIndexHandler(sdi))
	report, err = full.CheckIntegrity(context.Background(), RepositoryIntegrityOptions{Level: RepositoryIntegrityFull})
	require.NoError(t, err)
	require.True(t, report.Valid, "%#v", report.Issues)
}
