// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bytes"
	"context"
	"encoding/binary"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.etcd.io/bbolt"
)

func Test_commitNewVersion_StoresOnlyDirectImportsAndOmitsSelfContexts(t *testing.T) {
	dir := filepath.Join(t.TempDir(), t.Name())
	repo, err := CreateLocalRepository(dir, "test@semanticstep.net", "default", true)
	require.NoError(t, err)
	defer repo.Close()

	ctx := context.TODO()
	st := repo.OpenStage(DefaultTriplexMode).(*stage)
	aID := uuid.MustParse("10000000-0000-4000-8000-000000000001")
	bID := uuid.MustParse("10000000-0000-4000-8000-000000000002")
	cID := uuid.MustParse("10000000-0000-4000-8000-000000000003")
	a := st.CreateNamedGraph(IRI(aID.URN())).(*namedGraph)
	b := st.CreateNamedGraph(IRI(bID.URN())).(*namedGraph)
	c := st.CreateNamedGraph(IRI(cID.URN())).(*namedGraph)
	for _, ng := range []*namedGraph{a, b, c} {
		node := ng.CreateIRINode("node")
		node.AddStatement(ng.CreateIRINode("predicate"), ng.CreateIRINode("object"))
	}
	require.NoError(t, b.AddImport(c))
	require.NoError(t, a.AddImport(b))

	commit, _, err := st.Commit(ctx, "A imports B imports C", DefaultBranch)
	require.NoError(t, err)

	checkout, err := repo.CheckoutCommit(ctx, commit, DefaultTriplexMode)
	require.NoError(t, err)
	require.NoError(t, checkout.(*stage).validateTriplexIndexes())
	checkout.Close()

	err = repo.(*localFullRepository).db.View(func(tx *bbolt.Tx) error {
		commitBucket := tx.Bucket(keyCommits).Bucket(commit[:])
		require.NotNil(t, commitBucket)
		aEntry := commitBucket.Get(iDToPrefixedKey(aID, commitDsPrefix))
		require.GreaterOrEqual(t, len(aEntry), len(Hash{}))
		aDSR := tx.Bucket(keyDatasetRevisions).Bucket(aEntry[:len(Hash{})])
		require.NotNil(t, aDSR)

		require.NotNil(t, aDSR.Get(iDToPrefixedKey(bID, dsPrefix)), "B must be a direct import of A")
		require.Nil(t, aDSR.Get(iDToPrefixedKey(cID, dsPrefix)), "C must not be flattened into A's direct imports")
		require.NotNil(t, aDSR.Get(iDToPrefixedKey(bID, ngPrefix)), "flattened index must contain B")
		require.NotNil(t, aDSR.Get(iDToPrefixedKey(cID, ngPrefix)), "flattened index must contain transitive import C")

		for _, id := range []uuid.UUID{bID, cID} {
			require.Nil(t, commitBucket.Get(iDToPrefixedKey(id, commitImportedNGPrefix)),
				"Dataset included in the Commit must not store a self-referencing imported context")
		}
		return nil
	})
	require.NoError(t, err)
}

func TestNamedGraphInfo_ModifiedImportRevisionsMatchCommit(t *testing.T) {
	dir := filepath.Join(t.TempDir(), t.Name())
	repo, err := CreateLocalRepository(dir, "test@semanticstep.net", "default", true)
	require.NoError(t, err)
	defer repo.Close()

	st := repo.OpenStage(DefaultTriplexMode).(*stage)
	a := st.CreateNamedGraph(IRI(uuid.MustParse("10000000-0000-4000-8000-000000000011").URN())).(*namedGraph)
	b := st.CreateNamedGraph(IRI(uuid.MustParse("10000000-0000-4000-8000-000000000012").URN())).(*namedGraph)
	c := st.CreateNamedGraph(IRI(uuid.MustParse("10000000-0000-4000-8000-000000000013").URN())).(*namedGraph)
	for _, ng := range []*namedGraph{a, b, c} {
		node := ng.CreateIRINode("node")
		node.AddStatement(ng.CreateIRINode("predicate"), ng.CreateIRINode("object"))
	}
	require.NoError(t, b.AddImport(c))
	require.NoError(t, a.AddImport(b))

	commitMatchesInfo := func(message string, graphs ...*namedGraph) {
		t.Helper()
		before := make([]NamedGraphInfo, len(graphs))
		for i, ng := range graphs {
			before[i] = ng.Info()
		}
		_, _, err := st.Commit(context.TODO(), message, DefaultBranch)
		require.NoError(t, err)
		for i, ng := range graphs {
			after := ng.Info()
			require.False(t, after.IsModified)
			require.Equal(t, before[i].NamedGraphRevision, after.NamedGraphRevision, ng.IRI())
			require.Equal(t, before[i].DatasetRevision, after.DatasetRevision, ng.IRI())
		}
	}

	for _, ng := range []*namedGraph{a, b, c} {
		require.True(t, ng.IsModified())
	}
	commitMatchesInfo("A imports B imports C", a, b, c)

	a.GetIRINodeByFragment("node").AddStatement(a.CreateIRINode("other"), String("changed"))
	require.False(t, b.IsModified())
	require.False(t, c.IsModified())
	commitMatchesInfo("A changes", a, b, c)

	empty := st.CreateNamedGraph(IRI(uuid.MustParse("10000000-0000-4000-8000-000000000014").URN())).(*namedGraph)
	require.True(t, empty.IsEmpty())
	require.Equal(t, emptyHash, empty.Info().NamedGraphRevision, "a new empty NamedGraph reports HashNil()")
}

func TestDatasetCheckoutAppliesTriplexMode(t *testing.T) {
	dir := filepath.Join(t.TempDir(), t.Name())
	repo, err := CreateLocalRepository(dir, "test@semanticstep.net", "default", true)
	require.NoError(t, err)
	defer repo.Close()

	ctx := context.Background()
	const graphIRI = IRI("urn:uuid:15550000-0000-0000-0000-000000000056")
	initial := repo.OpenStage(DefaultTriplexMode).(*stage)
	graph := initial.CreateNamedGraph(graphIRI)
	predicate := graph.CreateIRINode("predicate")
	subject := graph.CreateIRINode("subject")
	object := graph.CreateIRINode("object")
	subject.AddStatement(predicate, object)
	commit, _, err := initial.Commit(ctx, "TriplexMode checkout test", DefaultBranch)
	require.NoError(t, err)
	initial.Close()

	dataset, err := repo.Dataset(ctx, graphIRI)
	require.NoError(t, err)
	tests := []struct {
		name                 string
		mode                 TriplexMode
		wantObjectTriplex    bool
		wantPredicateTriplex bool
	}{
		{"Default", DefaultTriplexMode, true, true},
		{"SubjectObject", SubjectObjectTriplexMode, true, false},
		{"Subject", SubjectTriplexMode, false, false},
	}

	var defaultRDF string
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			branchStage, branchErr := dataset.CheckoutBranch(ctx, DefaultBranch, tt.mode)
			require.NoError(t, branchErr)
			defer branchStage.Close()
			require.Equal(t, tt.mode, branchStage.(*stage).mode)
			branchGraph := branchStage.NamedGraph(graphIRI)
			require.NotNil(t, branchGraph)
			assertTriplexModeIndexes(t, branchGraph, tt.wantObjectTriplex, tt.wantPredicateTriplex)

			commitStage, commitErr := dataset.CheckoutCommit(ctx, commit, tt.mode)
			require.NoError(t, commitErr)
			defer commitStage.Close()
			require.Equal(t, tt.mode, commitStage.(*stage).mode)
			commitGraph := commitStage.NamedGraph(graphIRI)
			require.NotNil(t, commitGraph)
			assertTriplexModeIndexes(t, commitGraph, tt.wantObjectTriplex, tt.wantPredicateTriplex)

			var branchRDF, commitRDF bytes.Buffer
			require.NoError(t, branchGraph.RdfWrite(&branchRDF, RdfFormatTurtle))
			require.NoError(t, commitGraph.RdfWrite(&commitRDF, RdfFormatTurtle))
			require.Equal(t, branchRDF.String(), commitRDF.String())
			if tt.mode == DefaultTriplexMode {
				defaultRDF = branchRDF.String()
			} else {
				require.Equal(t, defaultRDF, branchRDF.String())
			}
		})
	}
}

func Test_commitNewVersion_ExternalImportedContextAffectsCommitHash(t *testing.T) {
	dir := filepath.Join(t.TempDir(), t.Name())
	repo, err := CreateLocalRepository(dir, "test@semanticstep.net", "default", true)
	require.NoError(t, err)
	defer repo.Close()
	localRepo := repo.(*localFullRepository)
	localRepo.config.timeNow = func() time.Time { return time.Unix(1750000000, 0) }

	ctx := context.TODO()
	bID := uuid.MustParse("20000000-0000-4000-8000-000000000002")
	aID := uuid.MustParse("20000000-0000-4000-8000-000000000001")
	createBCommit := func(message, branch string) Hash {
		st := repo.OpenStage(DefaultTriplexMode).(*stage)
		b := st.CreateNamedGraph(IRI(bID.URN())).(*namedGraph)
		b.CreateIRINode("node").AddStatement(b.CreateIRINode("predicate"), b.CreateIRINode("object"))
		commit, _, commitErr := st.Commit(ctx, message, branch)
		require.NoError(t, commitErr)
		return commit
	}
	bCommit1 := createBCommit("B1", "b1")
	bCommit2 := createBCommit("B2", "b2")
	require.NotEqual(t, bCommit1, bCommit2)

	bDataset, err := localRepo.Dataset(ctx, IRI(bID.URN()))
	require.NoError(t, err)
	createACommit := func(bCommit Hash, branch string) Hash {
		st, checkoutErr := bDataset.CheckoutCommit(ctx, bCommit, DefaultTriplexMode)
		require.NoError(t, checkoutErr)
		a := st.CreateNamedGraph(IRI(aID.URN())).(*namedGraph)
		a.CreateIRINode("node").AddStatement(a.CreateIRINode("predicate"), a.CreateIRINode("object"))
		require.NoError(t, a.AddImport(st.NamedGraph(IRI(bID.URN()))))
		commit, _, commitErr := st.Commit(ctx, "same A", branch)
		require.NoError(t, commitErr)
		return commit
	}
	aCommit1 := createACommit(bCommit1, "a1")
	aCommit2 := createACommit(bCommit2, "a2")
	require.NotEqual(t, aCommit1, aCommit2,
		"different external imported contexts must produce different Commit Hashes")

	err = localRepo.db.View(func(tx *bbolt.Tx) error {
		for aCommit, bCommit := range map[Hash]Hash{aCommit1: bCommit1, aCommit2: bCommit2} {
			commitBucket := tx.Bucket(keyCommits).Bucket(aCommit[:])
			require.NotNil(t, commitBucket)
			encoded := commitBucket.Get(iDToPrefixedKey(bID, commitImportedNGPrefix))
			require.True(t, bytes.Equal(bCommit[:], encoded), "external imported context must be persisted canonically")
		}
		return nil
	})
	require.NoError(t, err)
}

// The no-op detection in commitNewVersion must resolve the baseline revision
// from the checked-out commit's record in the repository, not from the
// stage's checkedOutNGRevisions. When the two diverge (e.g. a failed commit
// that updated the stage's revision but never persisted its commit, see
// #1495), a commit whose content differs from the repository state must
// still be accepted.
func Test_commitNewVersion_RejectsStageBehindBranchHead(t *testing.T) {
	dir := filepath.Join(t.TempDir(), t.Name())

	repo, err := CreateLocalRepository(dir, "test@semanticstep.net", "default", true)
	require.NoError(t, err)
	defer repo.Close()

	ctx := context.TODO()
	st := repo.OpenStage(DefaultTriplexMode).(*stage)

	ng := st.CreateNamedGraph("").(*namedGraph)
	node := ng.CreateIRINode("node1")
	node.AddStatement(ng.CreateIRINode("type"), ng.CreateIRINode("TypeA"))
	commit1, _, err := st.Commit(ctx, "first commit", DefaultBranch)
	require.NoError(t, err)

	// Real change: add another statement, commit again.
	node.AddStatement(ng.CreateIRINode("other"), ng.CreateIRINode("TypeB"))
	commit2, _, err := st.Commit(ctx, "second commit", DefaultBranch)
	require.NoError(t, err)

	// Simulate the #1495 divergence: the stage believes its baseline is the
	// second commit's revision (checkedOutNGRevisions was updated), but its
	// checked-out commit is still the first one (as if the second commit was
	// never persisted). The content is unchanged since the second commit;
	// only the dirty flag is set so the commit reaches the no-op check.
	require.NotEmpty(t, ng.checkedOutNGRevisions)
	ng.checkedOutCommits = []Hash{commit1}
	ng.flags.modified = true

	// The Branch has already advanced to commit2, so a Stage that claims to be
	// based on commit1 must be rejected before it can replace the Branch head.
	commit3, modified, err := st.Commit(ctx, "third commit", DefaultBranch)
	require.ErrorIs(t, err, ErrBranchHasMoved)
	require.Equal(t, HashNil(), commit3)
	require.Empty(t, modified)
	head, err := branchToCommit(repo.(*localFullRepository), ng.id, DefaultBranch)
	require.NoError(t, err)
	require.Equal(t, commit2, head)
}

// Two commits that differ only in their parent commits must produce different
// commit hashes, even when content, author, message, and timestamp are all
// identical (#1493). Before the parent commit hash became part of the commit
// hash input, such commits collided and the second one failed with
// bbolt.ErrBucketExists.
func Test_commitNewVersion_ParentCommitHashAffectsCommitHash(t *testing.T) {
	dir := filepath.Join(t.TempDir(), t.Name())

	repo, err := CreateLocalRepository(dir, "test@semanticstep.net", "default", true)
	require.NoError(t, err)
	defer repo.Close()

	// Freeze the commit clock so the timestamp cannot distinguish the commits.
	fixedTime := time.Unix(1750000000, 0)
	repo.(*localFullRepository).config.timeNow = func() time.Time { return fixedTime }

	ctx := context.TODO()
	st := repo.OpenStage(DefaultTriplexMode).(*stage)

	ng := st.CreateNamedGraph("").(*namedGraph)
	node := ng.CreateIRINode("node1")
	node.AddStatement(ng.CreateIRINode("type"), ng.CreateIRINode("TypeA"))
	commit1, _, err := st.Commit(ctx, "initial commit", DefaultBranch)
	require.NoError(t, err)

	node.AddStatement(ng.CreateIRINode("other"), ng.CreateIRINode("TypeB"))
	commit2, _, err := st.Commit(ctx, "same message", DefaultBranch)
	require.NoError(t, err)

	// Second lineage: a fresh stage recreates the same named graph (same IRI)
	// with identical content. Its checked-out commit chain is empty, so the
	// recorded parent set is empty, while commit2 has commit1 as its parent.
	st2 := repo.OpenStage(DefaultTriplexMode).(*stage)
	ng2 := st2.CreateNamedGraph(IRI(ng.baseIRI)).(*namedGraph)
	node2 := ng2.CreateIRINode("node1")
	node2.AddStatement(ng2.CreateIRINode("type"), ng2.CreateIRINode("TypeA"))
	node2.AddStatement(ng2.CreateIRINode("other"), ng2.CreateIRINode("TypeB"))

	commit3, _, err := st2.Commit(ctx, "same message", "independent")
	require.NoError(t, err)
	require.NotEqual(t, commit2, commit3)

	// The recorded parents must reflect the different lineages.
	details2, err := repo.(*localFullRepository).CommitDetails(ctx, []Hash{commit2})
	require.NoError(t, err)
	require.Len(t, details2, 1)
	require.Contains(t, details2[0].ParentCommits[IRI(ng.baseIRI)], commit1)

	details3, err := repo.(*localFullRepository).CommitDetails(ctx, []Hash{commit3})
	require.NoError(t, err)
	require.Len(t, details3, 1)
	require.Empty(t, details3[0].ParentCommits[IRI(ng.baseIRI)])
}

// An identical commit (same content, parents, author, message, and timestamp
// second) is idempotent: committing it again succeeds and returns the same
// commit hash instead of failing with bbolt.ErrBucketExists (#1493). The
// repository must not gain a second commit record, a second log entry, or a
// spurious leaf reference.
func Test_commitNewVersion_RejectsUnbasedIdenticalStage(t *testing.T) {
	dir := filepath.Join(t.TempDir(), t.Name())

	repo, err := CreateLocalRepository(dir, "test@semanticstep.net", "default", true)
	require.NoError(t, err)
	defer repo.Close()

	// Freeze the commit clock so both commits land in the same second.
	fixedTime := time.Unix(1750000000, 0)
	r := repo.(*localFullRepository)
	r.config.timeNow = func() time.Time { return fixedTime }

	ctx := context.TODO()
	ngIRI := IRI("urn:uuid:c1efcf54-3e8e-4cc7-a7d1-82a9f613a3f0")

	newStage := func() (*stage, *namedGraph) {
		st := r.OpenStage(DefaultTriplexMode).(*stage)
		ng := st.CreateNamedGraph(ngIRI).(*namedGraph)
		node := ng.CreateIRINode("node1")
		node.AddStatement(ng.CreateIRINode("type"), ng.CreateIRINode("TypeA"))
		return st, ng
	}

	st1, _ := newStage()
	commit1, _, err := st1.Commit(ctx, "same message", DefaultBranch)
	require.NoError(t, err)

	// Second identical stage: same named graph, same content, same message,
	// same (frozen) timestamp, and the same empty parent set.
	st2, _ := newStage()
	commit2, modified2, err := st2.Commit(ctx, "same message", DefaultBranch)
	require.ErrorIs(t, err, ErrBranchHasMoved)
	require.Equal(t, HashNil(), commit2)
	require.Empty(t, modified2)

	// The branch still points at the commit, and the commit did not become a leaf.
	ds, err := repo.Dataset(ctx, ngIRI)
	require.NoError(t, err)
	branches, err := ds.Branches(ctx)
	require.NoError(t, err)
	require.Equal(t, commit1, branches[DefaultBranch])
	leafCommits, err := ds.LeafCommits(ctx)
	require.NoError(t, err)
	require.Empty(t, leafCommits)

	// Exactly one commit log entry exists for the identical commits.
	var commitLogEntries int
	err = r.db.View(func(tx *bbolt.Tx) error {
		logBucket := tx.Bucket([]byte("log"))
		if logBucket == nil {
			return nil
		}
		return logBucket.ForEach(func(k, v []byte) error {
			if v != nil {
				return nil
			}
			if entry := logBucket.Bucket(k); entry != nil && string(entry.Get([]byte("type"))) == "commit" {
				commitLogEntries++
			}
			return nil
		})
	})
	require.NoError(t, err)
	require.Equal(t, 1, commitLogEntries)
}

// The first commit on a new branch records the stage's checked-out commits
// as its parents, so the branch's history stays connected to the commit it
// was created from (#1511).
func Test_commitNewVersion_FirstCommitOnNewBranchRecordsParent(t *testing.T) {
	dir := filepath.Join(t.TempDir(), t.Name())

	repo, err := CreateLocalRepository(dir, "test@semanticstep.net", "default", true)
	require.NoError(t, err)
	defer repo.Close()

	ctx := context.TODO()
	st := repo.OpenStage(DefaultTriplexMode).(*stage)

	ng := st.CreateNamedGraph("").(*namedGraph)
	node := ng.CreateIRINode("node1")
	node.AddStatement(ng.CreateIRINode("type"), ng.CreateIRINode("TypeA"))
	commit1, _, err := st.Commit(ctx, "first commit", DefaultBranch)
	require.NoError(t, err)

	// The stage is based on commit1; committing to a brand-new branch must
	// record commit1 as the parent, not an empty parent set.
	node.AddStatement(ng.CreateIRINode("other"), ng.CreateIRINode("TypeB"))
	commit2, _, err := st.Commit(ctx, "second commit", "feature")
	require.NoError(t, err)
	require.NotEqual(t, commit1, commit2)

	details, err := repo.(*localFullRepository).CommitDetails(ctx, []Hash{commit2})
	require.NoError(t, err)
	require.Len(t, details, 1)
	require.Equal(t, []Hash{commit1}, details[0].ParentCommits[IRI(ng.baseIRI)])

	// Both branches are intact and no leaf commit was created.
	ds, err := repo.Dataset(ctx, IRI(ng.baseIRI))
	require.NoError(t, err)
	branches, err := ds.Branches(ctx)
	require.NoError(t, err)
	require.Equal(t, commit1, branches[DefaultBranch])
	require.Equal(t, commit2, branches["feature"])
	leafCommits, err := ds.LeafCommits(ctx)
	require.NoError(t, err)
	require.Empty(t, leafCommits)
}

// A failed commit must leave the stage's checked-out revisions and commits
// untouched, so a retry from the same stage computes parents and revisions
// from persisted state only (#1495).
func Test_commitNewVersion_FailedCommitLeavesStageStateUntouched(t *testing.T) {
	dir := filepath.Join(t.TempDir(), t.Name())

	repo, err := CreateLocalRepository(dir, "test@semanticstep.net", "default", true)
	require.NoError(t, err)
	defer repo.Close()

	ctx := context.TODO()
	st := repo.OpenStage(DefaultTriplexMode).(*stage)
	ng := st.CreateNamedGraph("").(*namedGraph)
	node := ng.CreateIRINode("node1")
	node.AddStatement(ng.CreateIRINode("type"), ng.CreateIRINode("TypeA"))
	commit1, _, err := st.Commit(ctx, "first commit", DefaultBranch)
	require.NoError(t, err)

	// Baseline stage state after the successful commit.
	baseNGRevisions := append([]Hash(nil), ng.checkedOutNGRevisions...)
	baseDSRevisions := append([]Hash(nil), ng.checkedOutDSRevisions...)
	require.NotEmpty(t, baseNGRevisions)
	require.NotEmpty(t, baseDSRevisions)

	// Modify, then poison the checkout chain: the garbage commit is not in
	// Bucket C, so leaf-commit parent resolution fails mid-transaction,
	// after the point where the stage used to be mutated.
	node.AddStatement(ng.CreateIRINode("other"), ng.CreateIRINode("TypeB"))
	garbage := Hash{0x42}
	ng.checkedOutCommits = []Hash{garbage}
	_, _, err = st.Commit(ctx, "must fail", "")
	require.Error(t, err)
	require.Contains(t, err.Error(), "not found in commits bucket")

	// The stage state is unchanged.
	require.Equal(t, baseNGRevisions, ng.checkedOutNGRevisions)
	require.Equal(t, baseDSRevisions, ng.checkedOutDSRevisions)
	require.Equal(t, []Hash{garbage}, ng.checkedOutCommits)

	// Retry with the real parent: succeeds and updates the stage.
	ng.checkedOutCommits = []Hash{commit1}
	commit2, _, err := st.Commit(ctx, "second commit", DefaultBranch)
	require.NoError(t, err)
	require.NotEqual(t, commit1, commit2)
	require.Equal(t, []Hash{commit2}, ng.checkedOutCommits)
	require.NotEqual(t, baseNGRevisions, ng.checkedOutNGRevisions)

	details, err := repo.(*localFullRepository).CommitDetails(ctx, []Hash{commit2})
	require.NoError(t, err)
	require.Equal(t, []Hash{commit1}, details[0].ParentCommits[IRI(ng.baseIRI)])
}

// logKeys returns the sorted keys of all repository log entry buckets.
func logKeys(t *testing.T, r *localFullRepository) []uint64 {
	t.Helper()
	keys := make([]uint64, 0)
	err := r.db.View(func(tx *bbolt.Tx) error {
		logBucket := tx.Bucket([]byte("log"))
		if logBucket == nil {
			return nil
		}
		return logBucket.ForEach(func(k, v []byte) error {
			if v == nil && len(k) == 8 {
				keys = append(keys, binary.BigEndian.Uint64(k))
			}
			return nil
		})
	})
	require.NoError(t, err)
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	return keys
}

// Log key allocation uses the bucket sequence: after the hardcoded init
// entry at key 0, commit entries get unique, strictly increasing keys (#1497).
func Test_nextLogKey_SequenceStartsAtOneAndIncreases(t *testing.T) {
	dir := filepath.Join(t.TempDir(), t.Name())

	repo, err := CreateLocalRepository(dir, "test@semanticstep.net", "default", true)
	require.NoError(t, err)
	defer repo.Close()

	ctx := context.TODO()
	st := repo.OpenStage(DefaultTriplexMode).(*stage)
	ng := st.CreateNamedGraph("").(*namedGraph)
	node := ng.CreateIRINode("node1")
	node.AddStatement(ng.CreateIRINode("type"), ng.CreateIRINode("TypeA"))
	_, _, err = st.Commit(ctx, "first commit", DefaultBranch)
	require.NoError(t, err)

	node.AddStatement(ng.CreateIRINode("other"), ng.CreateIRINode("TypeB"))
	_, _, err = st.Commit(ctx, "second commit", DefaultBranch)
	require.NoError(t, err)

	// Key 0 is the init entry written at repository creation; the two
	// commit entries are allocated keys 1 and 2 by the bucket sequence.
	require.Equal(t, []uint64{0, 1, 2}, logKeys(t, repo.(*localFullRepository)))
}

// A repository whose log entries were allocated by the former linear scan
// (keys 0..N-1, no bucket sequence) migrates once: the next allocated key is
// N, and allocation stays unique and increasing (#1497).
func Test_nextLogKey_MigratesFromScanAllocatedLog(t *testing.T) {
	dir := filepath.Join(t.TempDir(), t.Name())

	repo, err := CreateLocalRepository(dir, "test@semanticstep.net", "default", true)
	require.NoError(t, err)
	defer repo.Close()

	r := repo.(*localFullRepository)

	// Seed legacy scan-allocated entries: keys 1..4 (key 0 is the init
	// entry), leaving the bucket sequence unset.
	err = r.db.Update(func(tx *bbolt.Tx) error {
		logBucket, err := tx.CreateBucketIfNotExists([]byte("log"))
		require.NoError(t, err)
		for i := uint64(1); i < 5; i++ {
			k := make([]byte, 8)
			binary.BigEndian.PutUint64(k, i)
			entry, err := logBucket.CreateBucket(k)
			require.NoError(t, err)
			require.NoError(t, entry.Put([]byte("type"), []byte("commit")))
		}
		return nil
	})
	require.NoError(t, err)

	ctx := context.TODO()
	st := repo.OpenStage(DefaultTriplexMode).(*stage)
	ng := st.CreateNamedGraph("").(*namedGraph)
	node := ng.CreateIRINode("node1")
	node.AddStatement(ng.CreateIRINode("type"), ng.CreateIRINode("TypeA"))
	_, _, err = st.Commit(ctx, "commit after migration", DefaultBranch)
	require.NoError(t, err)

	require.Equal(t, []uint64{0, 1, 2, 3, 4, 5}, logKeys(t, r))

	node.AddStatement(ng.CreateIRINode("other"), ng.CreateIRINode("TypeB"))
	_, _, err = st.Commit(ctx, "another commit", DefaultBranch)
	require.NoError(t, err)

	require.Equal(t, []uint64{0, 1, 2, 3, 4, 5, 6}, logKeys(t, r))
}
