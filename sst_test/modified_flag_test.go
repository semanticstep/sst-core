// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst_test

import (
	"context"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/vocabularies/rdf"
	"github.com/semanticstep/sst-core/vocabularies/rep"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Regression tests for Redmine #1499: several content mutations did not set
// the named graph's modified flag, so the commit write path skipped the graph
// and the change was silently dropped.

func checkoutMaster(t *testing.T, repo sst.Repository, ctx context.Context, iri sst.IRI) sst.Stage {
	t.Helper()
	ds, err := repo.Dataset(ctx, iri)
	require.NoError(t, err)
	st, err := ds.CheckoutBranch(ctx, sst.DefaultBranch, sst.DefaultTriplexMode)
	require.NoError(t, err)
	return st
}

func Test_localRepository_DeleteTriplesPersistsCommit(t *testing.T) {
	repo, ctx := openLocalRepo(t)
	ngIRI := sst.IRI("urn:uuid:c1efcf54-3e8e-4cc7-a7d1-82a9f613a301")

	st := repo.OpenStage(sst.DefaultTriplexMode)
	ng := st.CreateNamedGraph(ngIRI)
	node := ng.CreateIRINode("node1")
	node.AddStatement(rdf.Type, rep.SchematicPort)
	node.AddStatement(rdf.Bag, rep.Angle)
	_, _, err := st.Commit(ctx, "first commit", sst.DefaultBranch)
	require.NoError(t, err)

	// Sole change: delete all subject triples. Must not be rejected and
	// must be persisted.
	node.DeleteTriples()
	commit2, _, err := st.Commit(ctx, "delete triples", sst.DefaultBranch)
	require.NoError(t, err, "DeleteTriples must dirty the graph (#1499)")
	require.NotEqual(t, sst.HashNil(), commit2)

	co := checkoutMaster(t, repo, ctx, ngIRI)
	got := co.NamedGraph(ngIRI).GetIRINodeByFragment("node1")
	assert.Nil(t, got, "removing all Triples leaves no isolated node in the committed RDF graph")
}

func Test_localRepository_ForDeletePersistsCommit(t *testing.T) {
	repo, ctx := openLocalRepo(t)
	ngIRI := sst.IRI("urn:uuid:c1efcf54-3e8e-4cc7-a7d1-82a9f613a302")

	st := repo.OpenStage(sst.DefaultTriplexMode)
	ng := st.CreateNamedGraph(ngIRI)
	node := ng.CreateIRINode("node1")
	node.AddStatement(rdf.Type, rep.SchematicPort)
	node.AddStatement(rdf.Bag, rep.Angle)
	_, _, err := st.Commit(ctx, "first commit", sst.DefaultBranch)
	require.NoError(t, err)

	node.ForDelete(func(_ int, _, predicate sst.IBNode, _ sst.Term) bool {
		return predicate.Is(rdf.Bag)
	})
	commit2, _, err := st.Commit(ctx, "delete bag triples", sst.DefaultBranch)
	require.NoError(t, err, "ForDelete must dirty the graph (#1499)")
	require.NotEqual(t, sst.HashNil(), commit2)

	co := checkoutMaster(t, repo, ctx, ngIRI)
	got := co.NamedGraph(ngIRI).GetIRINodeByFragment("node1")
	require.NotNil(t, got)
	assert.False(t, got.CheckTriple(rdf.Bag, rep.Angle), "rdf:Bag triple must be deleted")
	assert.True(t, got.CheckTriple(rdf.Type, rep.SchematicPort), "rdf:type triple must remain")
}

func Test_localRepository_MoveIBNodePersistsCommit(t *testing.T) {
	repo, ctx := openLocalRepo(t)
	ngAIRI := sst.IRI("urn:uuid:c1efcf54-3e8e-4cc7-a7d1-82a9f613a303")
	ngBIRI := sst.IRI("urn:uuid:c1efcf54-3e8e-4cc7-a7d1-82a9f613a304")

	st := repo.OpenStage(sst.DefaultTriplexMode)
	ngA := st.CreateNamedGraph(ngAIRI)
	node := ngA.CreateIRINode("node1")
	node.AddStatement(rdf.Type, rep.SchematicPort)
	ngB := st.CreateNamedGraph(ngBIRI)
	ngB.CreateIRINode("nodeB").AddStatement(rdf.Type, rep.SchematicPort)
	_, _, err := st.Commit(ctx, "first commit", sst.DefaultBranch)
	require.NoError(t, err)

	ngB.MoveIBNode(node, "node1")
	commit2, modified, err := st.Commit(ctx, "move node1 to B", sst.DefaultBranch)
	require.NoError(t, err, "MoveIBNode must dirty both graphs (#1499)")
	require.NotEqual(t, sst.HashNil(), commit2)
	require.Len(t, modified, 2, "both source and target dataset must be committed")

	details, err := repo.CommitDetails(ctx, []sst.Hash{commit2})
	require.NoError(t, err)
	require.Len(t, details, 1)
	assert.Contains(t, details[0].DatasetRevisions, ngAIRI)
	assert.Contains(t, details[0].DatasetRevisions, ngBIRI)

	coA := checkoutMaster(t, repo, ctx, ngAIRI)
	assert.Nil(t, coA.NamedGraph(ngAIRI).GetIRINodeByFragment("node1"),
		"node1 must be removed from the source graph")
	coB := checkoutMaster(t, repo, ctx, ngBIRI)
	moved := coB.NamedGraph(ngBIRI).GetIRINodeByFragment("node1")
	require.NotNil(t, moved, "node1 must be present in the target graph")
	assert.True(t, moved.CheckTriple(rdf.Type, rep.SchematicPort))
}

func Test_localRepository_LoneNodeDoesNotCreateCommit(t *testing.T) {
	repo, ctx := openLocalRepo(t)
	ngIRI := sst.IRI("urn:uuid:c1efcf54-3e8e-4cc7-a7d1-82a9f613a305")

	st := repo.OpenStage(sst.DefaultTriplexMode)
	ng := st.CreateNamedGraph(ngIRI)
	ng.CreateIRINode("node1").AddStatement(rdf.Type, rep.SchematicPort)
	first, _, err := st.Commit(ctx, "first commit", sst.DefaultBranch)
	require.NoError(t, err)

	// Constructing an isolated node does not add RDF content. A Commit is
	// unnecessary until the node participates in a local Triple.
	ng.CreateIRINode("lone")
	_, _, err = st.Commit(ctx, "add lone node", sst.DefaultBranch)
	require.ErrorIs(t, err, sst.ErrNothingToCommit)

	co := checkoutMaster(t, repo, ctx, ngIRI)
	lone := co.NamedGraph(ngIRI).GetIRINodeByFragment("lone")
	assert.Nil(t, lone, "an isolated node must not be persisted")
	assert.True(t, co.NamedGraph(ngIRI).GetIRINodeByFragment("node1").CheckTriple(rdf.Type, rep.SchematicPort))
	dataset, err := repo.Dataset(ctx, ngIRI)
	require.NoError(t, err)
	branches, err := dataset.Branches(ctx)
	require.NoError(t, err)
	assert.Equal(t, first, branches[sst.DefaultBranch], "a construction-only change must not advance the Branch")
}

func Test_localRepository_UnreferencedCollectionPersistsCommit(t *testing.T) {
	repo, ctx := openLocalRepo(t)
	ngIRI := sst.IRI("urn:uuid:c1efcf54-3e8e-4cc7-a7d1-82a9f613a306")

	st := repo.OpenStage(sst.DefaultTriplexMode)
	ng := st.CreateNamedGraph(ngIRI)
	ng.CreateIRINode("node1").AddStatement(rdf.Type, rep.SchematicPort)
	_, _, err := st.Commit(ctx, "first commit", sst.DefaultBranch)
	require.NoError(t, err)

	// Sole change: create an unreferenced collection.
	ng.CreateCollection(ng.GetIRINodeByFragment("node1"))
	commit2, _, err := st.Commit(ctx, "add collection", sst.DefaultBranch)
	require.NoError(t, err, "creating a collection must dirty the graph (#1499)")
	require.NotEqual(t, sst.HashNil(), commit2)

	co := checkoutMaster(t, repo, ctx, ngIRI)
	var collections int
	err = co.NamedGraph(ngIRI).ForTermCollection(func(sst.TermCollection) error {
		collections++
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, 1, collections, "the unreferenced collection must be persisted")
}

func Test_localRepository_MixedFlagAndUnflaggedMutationsPersist(t *testing.T) {
	repo, ctx := openLocalRepo(t)
	ngAIRI := sst.IRI("urn:uuid:c1efcf54-3e8e-4cc7-a7d1-82a9f613a307")
	ngBIRI := sst.IRI("urn:uuid:c1efcf54-3e8e-4cc7-a7d1-82a9f613a308")

	st := repo.OpenStage(sst.DefaultTriplexMode)
	ngA := st.CreateNamedGraph(ngAIRI)
	ngA.CreateIRINode("a").AddStatement(rdf.Type, rep.SchematicPort)
	ngB := st.CreateNamedGraph(ngBIRI)
	ngB.CreateIRINode("b").AddStatement(rdf.Type, rep.SchematicPort)
	_, _, err := st.Commit(ctx, "first commit", sst.DefaultBranch)
	require.NoError(t, err)

	// One stage, two mutations: a flagged one (AddStatement) and a
	// previously unflagged one (DeleteTriples). Both must be persisted.
	ngA.GetIRINodeByFragment("a").AddStatement(rdf.Bag, rep.Angle)
	ngB.GetIRINodeByFragment("b").DeleteTriples()
	commit2, modified, err := st.Commit(ctx, "mixed commit", sst.DefaultBranch)
	require.NoError(t, err)
	require.NotEqual(t, sst.HashNil(), commit2)
	require.Len(t, modified, 2)

	coA := checkoutMaster(t, repo, ctx, ngAIRI)
	assert.True(t, coA.NamedGraph(ngAIRI).GetIRINodeByFragment("a").CheckTriple(rdf.Bag, rep.Angle),
		"the flagged mutation must be persisted")
	coB := checkoutMaster(t, repo, ctx, ngBIRI)
	assert.Nil(t, coB.NamedGraph(ngBIRI).GetIRINodeByFragment("b"),
		"the deleted Triples must not reappear; no isolated node is persisted")
}

// Remote/gRPC path: the client must report DeleteTriples as a modification so
// the server commits it.
func Test_remoteRepository_DeleteTriplesPersistsCommit(t *testing.T) {
	repo, ctx := openRemoteRepo(t)
	ngIRI := sst.IRI("urn:uuid:c1efcf54-3e8e-4cc7-a7d1-82a9f613a309")

	st := repo.OpenStage(sst.DefaultTriplexMode)
	ng := st.CreateNamedGraph(ngIRI)
	node := ng.CreateIRINode("node1")
	node.AddStatement(rdf.Type, rep.SchematicPort)
	_, _, err := st.Commit(ctx, "first commit", sst.DefaultBranch)
	require.NoError(t, err)

	node.DeleteTriples()
	commit2, _, err := st.Commit(ctx, "delete triples", sst.DefaultBranch)
	require.NoError(t, err, "DeleteTriples must dirty the graph (#1499)")
	require.NotEqual(t, sst.HashNil(), commit2)

	co := checkoutMaster(t, repo, ctx, ngIRI)
	got := co.NamedGraph(ngIRI).GetIRINodeByFragment("node1")
	assert.Nil(t, got, "remote Commit must persist the deletion without an isolated node")
}
