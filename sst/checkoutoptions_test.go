// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"context"
	"path/filepath"
	"sort"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

var (
	withoutImportsA = uuid.MustParse("20000000-0000-4000-8000-00000000000a")
	withoutImportsB = uuid.MustParse("20000000-0000-4000-8000-00000000000b")
	withoutImportsC = uuid.MustParse("20000000-0000-4000-8000-00000000000c")
)

// commitWithoutImportsFixture commits A imports B imports C, where A's node points at B's
// node and nothing in A points into C.
func commitWithoutImportsFixture(t *testing.T) (Repository, Hash) {
	repo, err := CreateLocalRepository(filepath.Join(t.TempDir(), "repo"), "default@semanticstep.net", "default", true)
	require.NoError(t, err)
	t.Cleanup(func() { _ = repo.Close() })
	return repo, commitWithoutImportsGraphs(t, repo)
}

func commitWithoutImportsGraphs(t *testing.T, repo Repository) Hash {
	st := repo.OpenStage(DefaultTriplexMode)
	a := st.CreateNamedGraph(IRI(withoutImportsA.URN()))
	b := st.CreateNamedGraph(IRI(withoutImportsB.URN()))
	c := st.CreateNamedGraph(IRI(withoutImportsC.URN()))
	require.NoError(t, b.AddImport(c))
	require.NoError(t, a.AddImport(b))
	cNode := c.CreateIRINode("c")
	cNode.AddStatement(c.CreateIRINode("p"), c.CreateIRINode("o"))
	bNode := b.CreateIRINode("b")
	bNode.AddStatement(b.CreateIRINode("q"), cNode)
	a.CreateIRINode("a").AddStatement(a.CreateIRINode("r"), bNode)

	commit, _, err := st.Commit(context.Background(), "A imports B imports C", DefaultBranch)
	require.NoError(t, err)
	return commit
}

func directImportIDs(ng NamedGraph) []uuid.UUID {
	var ids []uuid.UUID
	for _, imported := range ng.DirectImports() {
		ids = append(ids, imported.ID())
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i].String() < ids[j].String() })
	return ids
}

func TestCheckoutWithoutImports(t *testing.T) {
	ctx := context.Background()
	repo, commit := commitWithoutImportsFixture(t)
	ds, err := repo.Dataset(ctx, IRI(withoutImportsA.URN()))
	require.NoError(t, err)

	full, err := ds.CheckoutCommit(ctx, commit, DefaultTriplexMode)
	require.NoError(t, err)
	t.Cleanup(full.Close)

	for name, checkout := range map[string]func() (Stage, error){
		"CheckoutBranch": func() (Stage, error) {
			return ds.CheckoutBranch(ctx, DefaultBranch, DefaultTriplexMode, WithoutImports())
		},
		"CheckoutCommit": func() (Stage, error) {
			return ds.CheckoutCommit(ctx, commit, DefaultTriplexMode, WithoutImports())
		},
	} {
		t.Run(name, func(t *testing.T) {
			st, err := checkout()
			require.NoError(t, err)
			t.Cleanup(st.Close)

			requireCheckedOutWithoutImports(t, st, full)
		})
	}
}

func TestCheckoutWithoutImportsIsIgnoredByRepositoryCheckoutCommit(t *testing.T) {
	ctx := context.Background()
	repo, commit := commitWithoutImportsFixture(t)

	st, err := repo.CheckoutCommit(ctx, commit, DefaultTriplexMode, WithoutImports())
	require.NoError(t, err)
	t.Cleanup(st.Close)
	require.Len(t, st.NamedGraphs(), 3)
}

func TestMergingAnImportIntoAStageWithoutItAllowsCommitAgain(t *testing.T) {
	ctx := context.Background()
	repo, commit := commitWithoutImportsFixture(t)
	ds, err := repo.Dataset(ctx, IRI(withoutImportsA.URN()))
	require.NoError(t, err)

	st, err := ds.CheckoutCommit(ctx, commit, DefaultTriplexMode, WithoutImports())
	require.NoError(t, err)
	t.Cleanup(st.Close)
	full, err := ds.CheckoutCommit(ctx, commit, DefaultTriplexMode)
	require.NoError(t, err)
	t.Cleanup(full.Close)

	fullInfo := map[uuid.UUID]NamedGraphInfo{}
	for _, id := range []uuid.UUID{withoutImportsB, withoutImportsC} {
		fullInfo[id] = full.NamedGraph(IRI(id.URN())).Info()
	}

	_, err = st.MoveAndMerge(ctx, full)
	require.NoError(t, err)
	require.Len(t, st.NamedGraphs(), 3)
	for _, ng := range st.(*stage).referencedGraphs {
		require.False(t, ng.flags.omittedImport, ng.baseIRI)
	}
	for id, want := range fullInfo {
		got := st.NamedGraph(IRI(id.URN())).Info()
		require.Equal(t, want.CheckedOutCommits, got.CheckedOutCommits, "merged %s keeps one lineage", id)
		require.Equal(t, want.CheckedOutNGRevisions, got.CheckedOutNGRevisions, id)
		require.Equal(t, want.CheckedOutDSRevisions, got.CheckedOutDSRevisions, id)
	}
	_, _, err = st.Commit(ctx, "merged", DefaultBranch)
	require.ErrorIs(t, err, ErrNothingToCommit, "the merged imports are what the repository holds")
}

// Omitted imports merged into a stage that only references the same graphs keep the refusal.
func TestMergingAStageWithoutImportsIntoAReferenceKeepsTheRefusal(t *testing.T) {
	ctx := context.Background()
	repo, commit := commitWithoutImportsFixture(t)
	ds, err := repo.Dataset(ctx, IRI(withoutImportsA.URN()))
	require.NoError(t, err)
	lazy, err := ds.CheckoutCommit(ctx, commit, DefaultTriplexMode, WithoutImports())
	require.NoError(t, err)
	t.Cleanup(lazy.Close)

	target := repo.OpenStage(DefaultTriplexMode)
	t.Cleanup(target.Close)
	for _, id := range []uuid.UUID{withoutImportsB, withoutImportsC} {
		target.(*stage).referencedGraphByURI(id.URN())
	}

	_, err = target.MoveAndMerge(ctx, lazy)
	require.NoError(t, err)
	require.True(t, target.ReferencedGraph(IRI(withoutImportsB.URN())).IsReferenced())
	_, _, err = target.Commit(ctx, "refused", DefaultBranch)
	require.ErrorIs(t, err, ErrImportsNotCheckedOut)
}

func TestMergingTwoStagesWithoutImportsKeepsOneLineage(t *testing.T) {
	ctx := context.Background()
	repo, commit := commitWithoutImportsFixture(t)
	ds, err := repo.Dataset(ctx, IRI(withoutImportsA.URN()))
	require.NoError(t, err)
	target, err := ds.CheckoutCommit(ctx, commit, DefaultTriplexMode, WithoutImports())
	require.NoError(t, err)
	t.Cleanup(target.Close)
	lazy, err := ds.CheckoutCommit(ctx, commit, DefaultTriplexMode, WithoutImports())
	require.NoError(t, err)
	t.Cleanup(lazy.Close)
	want := map[uuid.UUID]NamedGraphInfo{}
	for _, id := range []uuid.UUID{withoutImportsB, withoutImportsC} {
		want[id] = target.ReferencedGraph(IRI(id.URN())).Info()
	}

	_, err = target.MoveAndMerge(ctx, lazy)
	require.NoError(t, err)
	for id, info := range want {
		got := target.ReferencedGraph(IRI(id.URN())).Info()
		require.Equal(t, info.CheckedOutCommits, got.CheckedOutCommits, "merged %s keeps one lineage", id)
		require.Equal(t, info.CheckedOutNGRevisions, got.CheckedOutNGRevisions, id)
		require.Equal(t, info.CheckedOutDSRevisions, got.CheckedOutDSRevisions, id)
	}
	_, _, err = target.Commit(ctx, "refused", DefaultBranch)
	require.ErrorIs(t, err, ErrImportsNotCheckedOut)
}

// requireCheckedOutWithoutImports requires st, a checkout of A WithoutImports, to hold A alone and
// B and C as referenced graphs carrying what full, a checkout of A with its imports, holds of them.
func requireCheckedOutWithoutImports(t *testing.T, st, full Stage) {
	t.Helper()
	ctx := context.Background()
	local := st.NamedGraphs()
	require.Len(t, local, 1)
	require.Equal(t, withoutImportsA, local[0].ID())
	require.Equal(t, full.NamedGraph(IRI(withoutImportsA.URN())).Info().CheckedOutCommits,
		local[0].Info().CheckedOutCommits)

	a := local[0]
	b := st.ReferencedGraph(IRI(withoutImportsB.URN()))
	c := st.ReferencedGraph(IRI(withoutImportsC.URN()))
	require.NotNil(t, b)
	require.NotNil(t, c, "an import nothing in A points at is still in the checkout")
	require.True(t, b.IsReferenced())
	require.True(t, c.IsReferenced())

	require.Equal(t, []uuid.UUID{withoutImportsB}, directImportIDs(a))
	require.Equal(t, []uuid.UUID{withoutImportsC}, directImportIDs(b))
	require.Empty(t, directImportIDs(c))

	for _, id := range []uuid.UUID{withoutImportsB, withoutImportsC} {
		want := full.NamedGraph(IRI(id.URN())).Info()
		got := st.ReferencedGraph(IRI(id.URN())).Info()
		require.Equal(t, want.CheckedOutCommits, got.CheckedOutCommits, id)
		require.Equal(t, want.CheckedOutNGRevisions, got.CheckedOutNGRevisions, id)
		require.Equal(t, want.CheckedOutDSRevisions, got.CheckedOutDSRevisions, id)
		require.Equal(t, want.NamedGraphRevision, got.NamedGraphRevision, id)
		require.Equal(t, want.DatasetRevision, got.DatasetRevision, id)
	}

	var object Term
	require.NoError(t, a.GetIRINodeByFragment("a").ForAll(func(_ int, _, p IBNode, o Term) error {
		if p.Fragment() == "r" {
			object = o
		}
		return nil
	}))
	require.NotNil(t, object)
	require.Equal(t, b, object.(IBNode).OwningGraph())

	_, _, err := st.Commit(ctx, "refused", DefaultBranch)
	require.ErrorIs(t, err, ErrImportsNotCheckedOut)
}

func TestMergingAStageWithoutImportsIntoAFullOneKeepsOneLineage(t *testing.T) {
	ctx := context.Background()
	repo, commit := commitWithoutImportsFixture(t)
	ds, err := repo.Dataset(ctx, IRI(withoutImportsA.URN()))
	require.NoError(t, err)
	full, err := ds.CheckoutCommit(ctx, commit, DefaultTriplexMode)
	require.NoError(t, err)
	t.Cleanup(full.Close)
	lazy, err := ds.CheckoutCommit(ctx, commit, DefaultTriplexMode, WithoutImports())
	require.NoError(t, err)
	t.Cleanup(lazy.Close)
	want := map[uuid.UUID]NamedGraphInfo{}
	for _, id := range []uuid.UUID{withoutImportsB, withoutImportsC} {
		want[id] = full.NamedGraph(IRI(id.URN())).Info()
	}

	_, err = full.MoveAndMerge(ctx, lazy)
	require.NoError(t, err)
	for id, info := range want {
		got := full.NamedGraph(IRI(id.URN())).Info()
		require.Equal(t, info.CheckedOutCommits, got.CheckedOutCommits, "merged %s keeps one lineage", id)
		require.Equal(t, info.CheckedOutNGRevisions, got.CheckedOutNGRevisions, id)
	}
	_, _, err = full.Commit(ctx, "merged", DefaultBranch)
	require.ErrorIs(t, err, ErrNothingToCommit, "the merged imports are what the repository holds")
}

// AlignHistory takes an omitted import for a stand-in, not for deleted content.
func TestAlignHistoryKeepsOmittedImports(t *testing.T) {
	ctx := context.Background()
	repo, commit := commitWithoutImportsFixture(t)
	ds, err := repo.Dataset(ctx, IRI(withoutImportsA.URN()))
	require.NoError(t, err)
	full, err := ds.CheckoutCommit(ctx, commit, DefaultTriplexMode)
	require.NoError(t, err)
	t.Cleanup(full.Close)
	lazy, err := ds.CheckoutCommit(ctx, commit, DefaultTriplexMode, WithoutImports())
	require.NoError(t, err)
	t.Cleanup(lazy.Close)

	lazy.AlignHistory(full)
	require.Len(t, lazy.NamedGraphs(), 1)
	for _, id := range []uuid.UUID{withoutImportsB, withoutImportsC} {
		require.True(t, lazy.ReferencedGraph(IRI(id.URN())).IsReferenced(), id)
	}
	_, _, err = lazy.Commit(ctx, "refused", DefaultBranch)
	require.ErrorIs(t, err, ErrImportsNotCheckedOut)
}
