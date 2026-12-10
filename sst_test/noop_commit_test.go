// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst_test

import (
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/vocabularies/rdf"
	"github.com/semanticstep/sst-core/vocabularies/rep"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Regression tests for Redmine #1487: a commit whose named graph content is
// identical to its checked-out revision must be rejected with
// sst.ErrNothingToCommit instead of creating a new commit with identical
// Dataset/NamedGraph revisions.

func Test_localRepository_ReAssertSameTripleRejected(t *testing.T) {
	repo, ctx := openLocalRepo(t)

	st := repo.OpenStage(sst.DefaultTriplexMode)
	ng := st.CreateNamedGraph("")
	ng.CreateIRINode("node1").AddStatement(rdf.Type, rep.SchematicPort)
	commit1, _, err := st.Commit(ctx, "first commit", sst.DefaultBranch)
	require.NoError(t, err)

	// No-op: re-assert the exact same triple. AddStatementAlt sets the dirty
	// flag and reports the duplicate as an error instead of panicking; the
	// content stays identical.
	err = ng.GetIRINodeByFragment("node1").AddStatementAlt(rdf.Type, rep.SchematicPort)
	require.Error(t, err, "re-asserting an existing triple is a duplicate")
	commit2, modified, err := st.Commit(ctx, "no-op commit", sst.DefaultBranch)
	require.ErrorIs(t, err, sst.ErrNothingToCommit)
	assert.Equal(t, sst.HashNil(), commit2)
	assert.Empty(t, modified)

	// The branch must still point to the first commit.
	ds, err := repo.Dataset(ctx, ng.IRI())
	require.NoError(t, err)
	branches, err := ds.Branches(ctx)
	require.NoError(t, err)
	assert.Equal(t, commit1, branches[sst.DefaultBranch])
}

func Test_localRepository_AddThenDeleteNodeRejected(t *testing.T) {
	repo, ctx := openLocalRepo(t)

	st := repo.OpenStage(sst.DefaultTriplexMode)
	ng := st.CreateNamedGraph("")
	ng.CreateIRINode("node1").AddStatement(rdf.Type, rep.SchematicPort)
	_, _, err := st.Commit(ctx, "first commit", sst.DefaultBranch)
	require.NoError(t, err)

	// Add a node and remove it again within the same stage: the resulting
	// content equals the checked-out revision.
	node2 := ng.CreateIRINode("node2")
	node2.AddStatement(rdf.Bag, rep.Angle)
	node2.Delete()

	_, _, err = st.Commit(ctx, "no-op commit", sst.DefaultBranch)
	require.ErrorIs(t, err, sst.ErrNothingToCommit)
}

func Test_localRepository_RealChangeStillCommits(t *testing.T) {
	repo, ctx := openLocalRepo(t)

	st := repo.OpenStage(sst.DefaultTriplexMode)
	ng := st.CreateNamedGraph("")
	ng.CreateIRINode("node1").AddStatement(rdf.Type, rep.SchematicPort)
	commit1, _, err := st.Commit(ctx, "first commit", sst.DefaultBranch)
	require.NoError(t, err)

	// A no-op attempt in between must not disturb the next real commit.
	err = ng.GetIRINodeByFragment("node1").AddStatementAlt(rdf.Type, rep.SchematicPort)
	require.Error(t, err, "re-asserting an existing triple is a duplicate")
	_, _, err = st.Commit(ctx, "no-op commit", sst.DefaultBranch)
	require.ErrorIs(t, err, sst.ErrNothingToCommit)

	// Real change: commit succeeds with new revisions and correct parent.
	ng.GetIRINodeByFragment("node1").AddStatement(rdf.Bag, rep.Angle)
	commit2, modified, err := st.Commit(ctx, "second commit", sst.DefaultBranch)
	require.NoError(t, err)
	require.Len(t, modified, 1)

	detailsList, err := repo.CommitDetails(ctx, []sst.Hash{commit1, commit2})
	require.NoError(t, err)
	require.Len(t, detailsList, 2)

	assert.NotEqual(t,
		detailsList[0].DatasetRevisions[ng.IRI()],
		detailsList[1].DatasetRevisions[ng.IRI()],
		"real change must produce a new dataset revision")
	assert.NotEqual(t,
		detailsList[0].NamedGraphRevisions[ng.IRI()],
		detailsList[1].NamedGraphRevisions[ng.IRI()],
		"real change must produce a new named graph revision")
	assert.Contains(t, detailsList[1].ParentCommits[ng.IRI()], commit1,
		"parent of the second commit must be the first commit")
}

func Test_localRepository_MultiDatasetPartialNoOp(t *testing.T) {
	repo, ctx := openLocalRepo(t)

	st := repo.OpenStage(sst.DefaultTriplexMode)
	ngA := st.CreateNamedGraph("")
	ngA.CreateIRINode("a").AddStatement(rdf.Type, rep.SchematicPort)
	ngB := st.CreateNamedGraph("")
	ngB.CreateIRINode("b").AddStatement(rdf.Type, rep.SchematicPort)
	_, _, err := st.Commit(ctx, "first commit", sst.DefaultBranch)
	require.NoError(t, err)

	// Touch A without a content change; change B for real.
	err = ngA.GetIRINodeByFragment("a").AddStatementAlt(rdf.Type, rep.SchematicPort)
	require.Error(t, err, "re-asserting an existing triple is a duplicate")
	ngB.GetIRINodeByFragment("b").AddStatement(rdf.Bag, rep.Angle)

	commit2, modified, err := st.Commit(ctx, "second commit", sst.DefaultBranch)
	require.NoError(t, err)
	require.Len(t, modified, 1, "only dataset B has a real change")

	detailsList, err := repo.CommitDetails(ctx, []sst.Hash{commit2})
	require.NoError(t, err)
	require.Len(t, detailsList, 1)

	assert.Contains(t, detailsList[0].DatasetRevisions, ngB.IRI())
	assert.NotContains(t, detailsList[0].DatasetRevisions, ngA.IRI(),
		"dataset A was not really changed and must not be part of the commit")
}

// Remote/gRPC path: the server must reject a commit whose named graph content
// is identical to its checked-out revision.
func Test_remoteRepository_CommitNoContentChange(t *testing.T) {
	repo, ctx := openRemoteRepo(t)

	st := repo.OpenStage(sst.DefaultTriplexMode)
	ng := st.CreateNamedGraph("")
	ng.CreateIRINode("node1").AddStatement(rdf.Type, rep.SchematicPort)
	commit1, _, err := st.Commit(ctx, "first commit", sst.DefaultBranch)
	require.NoError(t, err)
	require.NotEqual(t, sst.HashNil(), commit1)

	// No-op: re-assert the exact same triple. The server must reject it.
	err = ng.GetIRINodeByFragment("node1").AddStatementAlt(rdf.Type, rep.SchematicPort)
	require.Error(t, err, "re-asserting an existing triple is a duplicate")
	_, _, err = st.Commit(ctx, "no-op commit", sst.DefaultBranch)
	require.Error(t, err)
	assert.Contains(t, err.Error(), sst.ErrNothingToCommit.Error())
}

// Remote/gRPC path: adding a node and deleting it again within the same stage
// leaves the content unchanged; the server must reject the commit.
func Test_remoteRepository_AddThenDeleteNodeRejected(t *testing.T) {
	repo, ctx := openRemoteRepo(t)

	st := repo.OpenStage(sst.DefaultTriplexMode)
	ng := st.CreateNamedGraph("")
	ng.CreateIRINode("node1").AddStatement(rdf.Type, rep.SchematicPort)
	_, _, err := st.Commit(ctx, "first commit", sst.DefaultBranch)
	require.NoError(t, err)

	node2 := ng.CreateIRINode("node2")
	node2.AddStatement(rdf.Bag, rep.Angle)
	node2.Delete()

	_, _, err = st.Commit(ctx, "no-op commit", sst.DefaultBranch)
	require.Error(t, err)
	assert.Contains(t, err.Error(), sst.ErrNothingToCommit.Error())
}

// Remote/gRPC path: a rejected no-op must not disturb the next real commit,
// which succeeds with new revisions and the correct parent.
func Test_remoteRepository_RealChangeStillCommits(t *testing.T) {
	repo, ctx := openRemoteRepo(t)

	st := repo.OpenStage(sst.DefaultTriplexMode)
	ng := st.CreateNamedGraph("")
	ng.CreateIRINode("node1").AddStatement(rdf.Type, rep.SchematicPort)
	commit1, _, err := st.Commit(ctx, "first commit", sst.DefaultBranch)
	require.NoError(t, err)

	err = ng.GetIRINodeByFragment("node1").AddStatementAlt(rdf.Type, rep.SchematicPort)
	require.Error(t, err, "re-asserting an existing triple is a duplicate")
	_, _, err = st.Commit(ctx, "no-op commit", sst.DefaultBranch)
	require.Error(t, err)
	assert.Contains(t, err.Error(), sst.ErrNothingToCommit.Error())

	ng.GetIRINodeByFragment("node1").AddStatement(rdf.Bag, rep.Angle)
	commit2, modified, err := st.Commit(ctx, "second commit", sst.DefaultBranch)
	require.NoError(t, err)
	require.Len(t, modified, 1)

	detailsList, err := repo.CommitDetails(ctx, []sst.Hash{commit1, commit2})
	require.NoError(t, err)
	require.Len(t, detailsList, 2)

	assert.NotEqual(t,
		detailsList[0].DatasetRevisions[ng.IRI()],
		detailsList[1].DatasetRevisions[ng.IRI()],
		"real change must produce a new dataset revision")
	assert.NotEqual(t,
		detailsList[0].NamedGraphRevisions[ng.IRI()],
		detailsList[1].NamedGraphRevisions[ng.IRI()],
		"real change must produce a new named graph revision")
	assert.Contains(t, detailsList[1].ParentCommits[ng.IRI()], commit1,
		"parent of the second commit must be the first commit")
}
