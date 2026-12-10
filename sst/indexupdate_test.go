// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/analysis/analyzer/keyword"
	"github.com/blevesearch/bleve/v2/mapping"
	"github.com/blevesearch/bleve/v2/search/query"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

func TestRebuildIndexWarnsOnExistingDuplicatesButCommitsRemainStrict(t *testing.T) {
	for _, full := range []bool{true, false} {
		name := "basic"
		if full {
			name = "full"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			dir := filepath.Join(t.TempDir(), "repo")
			repo, err := CreateLocalRepository(dir, "test@example.com", "test", full)
			require.NoError(t, err)
			stage := repo.OpenStage(DefaultTriplexMode)
			for range 2 {
				stage.CreateNamedGraph(IRI("urn:uuid:" + uuid.NewString()))
			}
			_, _, err = stage.Commit(ctx, "Existing duplicate identifiers", DefaultBranch)
			require.NoError(t, err)
			stage.Close()
			require.NoError(t, repo.Close())

			deriveInfo := &SSTDeriveInfo{
				DerivePackageName: "rebuild-test", DerivePackageVersion: "1",
				DefaultIndexMapping: func() *mapping.IndexMappingImpl { return bleve.NewIndexMapping() },
				DeriveDocuments: func(_ Repository, graph NamedGraph) (string, map[string]interface{}, []query.Query, error) {
					condition := bleve.NewMatchQuery("duplicate")
					condition.SetField("identifier")
					return graph.ID().String(), map[string]interface{}{"identifier": "duplicate"}, []query.Query{condition}, nil
				},
			}
			core, logs := observer.New(zap.WarnLevel)
			previousLogger := GlobalLogger
			GlobalLogger = zap.New(core)
			t.Cleanup(func() { GlobalLogger = previousLogger })
			if full {
				server, err := NewServer(&RepositoryServerConfig{RepoDir: dir, DeriveInfo: deriveInfo})
				require.NoError(t, err)
				t.Cleanup(func() { require.NoError(t, server.GracefulStopAndClose()) })
				repo = server.repoMap[defaultSuperRepoName]
			} else {
				repo, err = OpenLocalRepository(dir, "test@example.com", "test")
				require.NoError(t, err)
				t.Cleanup(func() { _ = repo.Close() })
				require.NoError(t, repo.RegisterIndexHandler(deriveInfo))
			}
			const warning = "uniqueness conflict while rebuilding index; existing Dataset retained"
			require.Equal(t, 2, logs.FilterMessage(warning).Len())
			require.NoError(t, repo.RebuildBleveIndex())
			require.Equal(t, 4, logs.FilterMessage(warning).Len())
			for _, entry := range logs.FilterMessage(warning).All() {
				require.NotEmpty(t, entry.ContextMap()["dataset"])
				require.Contains(t, entry.ContextMap()["error"], "conflicts:")
			}

			stage = repo.OpenStage(DefaultTriplexMode)
			defer stage.Close()
			stage.CreateNamedGraph(IRI("urn:uuid:" + uuid.NewString()))
			_, _, err = stage.Commit(ctx, "Reject a new duplicate", DefaultBranch)
			require.ErrorContains(t, err, errUnsatisfiedConstraint.Error())
			if full {
				require.ErrorIs(t, err, errUnsatisfiedConstraint)
			}
			result, err := repo.Bleve().Search(bleve.NewSearchRequest(bleve.NewMatchAllQuery()))
			require.NoError(t, err)
			require.EqualValues(t, 2, result.Total)
			info, err := repo.Info(ctx, DefaultBranch)
			require.NoError(t, err)
			require.EqualValues(t, 2, info.NumberOfDatasetsInBranch)
		})
	}
}

type preConditionBaseIndex = bleve.Index

type preConditionFailureIndex struct {
	preConditionBaseIndex
	batchErr  error
	searchErr error
}

func (i *preConditionFailureIndex) Batch(batch *bleve.Batch) error {
	if i.batchErr != nil {
		return i.batchErr
	}
	return i.preConditionBaseIndex.Batch(batch)
}

func (i *preConditionFailureIndex) Search(request *bleve.SearchRequest) (*bleve.SearchResult, error) {
	if i.searchErr != nil {
		return nil, i.searchErr
	}
	return i.preConditionBaseIndex.Search(request)
}

func TestRebuildPreConditionsPreserveIndexErrors(t *testing.T) {
	for _, operation := range []string{"batch", "search"} {
		t.Run(operation, func(t *testing.T) {
			repo, _, _ := createIntegrityTestRepository(t)
			defer repo.Close()
			idx, err := bleve.NewMemOnly(bleve.NewIndexMapping())
			require.NoError(t, err)
			failure := errors.New("injected index " + operation + " failure")
			failing := &preConditionFailureIndex{preConditionBaseIndex: idx}
			if operation == "batch" {
				failing.batchErr = failure
			} else {
				failing.searchErr = failure
			}
			repo.bleveIndex = failing
			batch := &indexBatch{index: failing, batch: idx.NewBatch(), preConditions: []batchPreCondition{{id: "test", query: bleve.NewMatchAllQuery()}}}
			require.ErrorIs(t, indexAndCheckPreConditionsWithPolicy(repo, batch, true), failure)
		})
	}
}

func TestDefaultBleveIndexUpdaterFlushDuringClose(t *testing.T) {
	updater := newDefaultBleveIndexUpdater(nil)
	var completed atomic.Int64
	for range 100 {
		updater.submit(func() { completed.Add(1) })
	}
	var callers sync.WaitGroup
	callers.Add(1)
	go func() {
		defer callers.Done()
		updater.flush()
	}()
	updater.close()
	callers.Wait()
	require.EqualValues(t, 100, completed.Load())

	// Calls after close must return without enqueuing work or waiting forever.
	finished := make(chan struct{})
	go func() {
		updater.submit(func() { completed.Add(1) })
		updater.flush()
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(3 * time.Second):
		t.Fatal("flush did not return after close")
	}
	require.EqualValues(t, 100, completed.Load())
}

func TestUpdateAfterCommitIndexesOversizedBatchesOnWorker(t *testing.T) {
	ctx := context.Background()
	repo, err := CreateLocalRepository(filepath.Join(t.TempDir(), "repo"), "test@example.com", "test", true)
	require.NoError(t, err)
	t.Cleanup(func() { _ = repo.Close() })
	big := IRI("urn:uuid:" + uuid.NewString())
	require.NoError(t, repo.RegisterIndexHandler(&SSTDeriveInfo{
		DerivePackageName: "oversized-batch-test", DerivePackageVersion: "1",
		DefaultIndexMapping: func() *mapping.IndexMappingImpl {
			im := bleve.NewIndexMapping()
			im.DefaultMapping.Dynamic = false
			im.DefaultMapping.AddFieldMappingsAt("label", bleve.NewTextFieldMapping())
			return im
		},
		DeriveDocuments: func(_ Repository, graph NamedGraph) (string, map[string]interface{}, []query.Query, error) {
			document := map[string]interface{}{"label": oversizedBatchLabel(graph)}
			if graph.IRI() == big {
				// Kept only in the stored original, which counts towards the batch size.
				document["padding"] = string(make([]byte, maxBatchDocSize+1))
			}
			return graph.ID().String(), document, nil, nil
		},
	}))

	health := repo.(*localFullRepository).bleveIndex.(*healthAwareIndex)
	blocked := &blockedBatchIndex{preConditionBaseIndex: health.inner, release: make(chan struct{})}
	health.inner = blocked
	var once sync.Once
	release := func() { once.Do(func() { close(blocked.release) }) }
	t.Cleanup(release)

	stage := repo.OpenStage(DefaultTriplexMode)
	graphs := []NamedGraph{stage.CreateNamedGraph(big), stage.CreateNamedGraph(IRI("urn:uuid:" + uuid.NewString()))}
	committed := make(chan error, 1)
	go func() {
		_, _, err := stage.Commit(ctx, "one graph over the batch limit", DefaultBranch)
		committed <- err
	}()
	select {
	case err := <-committed:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("the commit indexed its oversized batch itself instead of leaving it to the worker")
	}
	release()
	repo.(*localFullRepository).config.bleveIndexUpdater.flush()

	for _, graph := range graphs {
		q := bleve.NewTermQuery(oversizedBatchLabel(graph))
		q.SetField("label")
		result, err := repo.Bleve().Search(bleve.NewSearchRequest(q))
		require.NoError(t, err)
		require.EqualValues(t, 1, result.Total, "graph %s", graph.IRI())
	}
}

func oversizedBatchLabel(graph NamedGraph) string {
	return strings.ReplaceAll(graph.ID().String(), "-", "")
}

// Opening a Repository re-indexes Datasets whose index updates were lost, as when the process is
// killed with work still queued, and drops documents of Datasets that no longer have a master Branch.
func TestOpenRepositoryRepairsIndexLeftBehind(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "repo")
	deriveInfo := &SSTDeriveInfo{
		DerivePackageName: "repair-test", DerivePackageVersion: "1",
		DefaultIndexMapping: bleve.NewIndexMapping,
		DeriveDocuments: func(_ Repository, graph NamedGraph) (string, map[string]interface{}, []query.Query, error) {
			return graph.ID().String(), map[string]interface{}{"label": "graph"}, nil, nil
		},
	}
	repo, err := CreateLocalRepository(dir, "test@example.com", "test", true)
	require.NoError(t, err)
	require.NoError(t, repo.RegisterIndexHandler(deriveInfo))
	stage := repo.OpenStage(DefaultTriplexMode)
	missing := stage.CreateNamedGraph(IRI("urn:uuid:" + uuid.NewString()))
	stale := stage.CreateNamedGraph(IRI("urn:uuid:" + uuid.NewString()))
	commitID, _, err := stage.Commit(ctx, "two graphs", DefaultBranch)
	require.NoError(t, err)
	FlushBleveIndex(repo)

	index := repo.Bleve()
	require.NoError(t, index.Delete(missing.ID().String()))
	require.NoError(t, index.Index(stale.ID().String(), map[string]interface{}{"label": "graph", "commitHash": "stale"}))
	orphan := uuid.NewString()
	require.NoError(t, index.Index(orphan, map[string]interface{}{"label": "graph", "commitHash": commitID.String()}))
	require.NoError(t, repo.Close())

	repo, err = OpenLocalRepository(dir, "test@example.com", "test")
	require.NoError(t, err)
	t.Cleanup(func() { _ = repo.Close() })
	require.NoError(t, repo.RegisterIndexHandler(deriveInfo))

	want := map[string]struct{}{missing.ID().String(): {}, stale.ID().String(): {}}
	indexed, err := searchIDs(ctx, repo.Bleve(), bleve.NewMatchAllQuery())
	require.NoError(t, err)
	require.Equal(t, want, indexed)
	current, err := documentsAtCommit(ctx, repo.Bleve(), map[string]string{
		missing.ID().String(): commitID.String(), stale.ID().String(): commitID.String(),
	})
	require.NoError(t, err)
	require.Equal(t, want, current)
}

// uniquenessTestRepository has every graph derive the same identifier, under a uniqueness condition.
func uniquenessTestRepository(t *testing.T, derives *atomic.Int32) (Repository, *defaultBleveIndexUpdater) {
	t.Helper()
	repo, err := CreateLocalRepository(filepath.Join(t.TempDir(), "repo"), "test@example.com", "test", true)
	require.NoError(t, err)
	t.Cleanup(func() { _ = repo.Close() })
	require.NoError(t, repo.RegisterIndexHandler(&SSTDeriveInfo{
		DerivePackageName: "uniqueness-test", DerivePackageVersion: "1",
		DefaultIndexMapping: bleve.NewIndexMapping,
		DeriveDocuments: func(_ Repository, graph NamedGraph) (string, map[string]interface{}, []query.Query, error) {
			if derives != nil {
				derives.Add(1)
			}
			condition := bleve.NewMatchQuery("duplicate")
			condition.SetField("identifier")
			return graph.ID().String(), map[string]interface{}{"identifier": "duplicate"}, []query.Query{condition}, nil
		},
	}))
	return repo, repo.(*localFullRepository).config.bleveIndexUpdater.(*defaultBleveIndexUpdater)
}

// blockWorker holds the index worker until the returned release runs; cleanup releases it too.
func blockWorker(t *testing.T, updater *defaultBleveIndexUpdater) (release func()) {
	t.Helper()
	blocked := make(chan struct{})
	var once sync.Once
	release = func() { once.Do(func() { close(blocked) }) }
	t.Cleanup(release)
	require.True(t, updater.submit(func() { <-blocked }))
	return release
}

func commitNewGraph(ctx context.Context, repo Repository, message string) error {
	stage := repo.OpenStage(DefaultTriplexMode)
	stage.CreateNamedGraph(IRI("urn:uuid:" + uuid.NewString()))
	_, _, err := stage.Commit(ctx, message, DefaultBranch)
	return err
}

func TestCommitRejectsDuplicateOfCommitStillBeingIndexed(t *testing.T) {
	ctx := context.Background()
	repo, _ := uniquenessTestRepository(t, nil)
	health := repo.(*localFullRepository).bleveIndex.(*healthAwareIndex)
	blocked := &blockedBatchIndex{preConditionBaseIndex: health.inner, release: make(chan struct{})}
	health.inner = blocked
	var once sync.Once
	release := func() { once.Do(func() { close(blocked.release) }) }
	t.Cleanup(release)
	require.NoError(t, commitNewGraph(ctx, repo, "first"))

	done := make(chan error, 1)
	go func() { done <- commitNewGraph(ctx, repo, "duplicate of the first") }()
	select {
	case err := <-done:
		t.Fatalf("the duplicate commit finished before the first was indexed: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	release()
	require.ErrorIs(t, <-done, errUnsatisfiedConstraint)
}

// blockedBatchIndex holds every Batch until release is closed.
type blockedBatchIndex struct {
	preConditionBaseIndex
	release chan struct{}
}

func (i *blockedBatchIndex) Batch(batch *bleve.Batch) error {
	<-i.release
	return i.preConditionBaseIndex.Batch(batch)
}

func TestCommitWaitingForIndexStopsWithContext(t *testing.T) {
	repo, updater := uniquenessTestRepository(t, nil)
	blockWorker(t, updater)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, commitNewGraph(ctx, repo, "waits for a blocked worker"), context.DeadlineExceeded)
}

func TestCommitDerivesEachChangedDatasetOnce(t *testing.T) {
	ctx := context.Background()
	var derives atomic.Int32
	repo, err := CreateLocalRepository(filepath.Join(t.TempDir(), "repo"), "test@example.com", "test", true)
	require.NoError(t, err)
	t.Cleanup(func() { _ = repo.Close() })
	require.NoError(t, repo.RegisterIndexHandler(&SSTDeriveInfo{
		DerivePackageName: "derive-count-test", DerivePackageVersion: "1",
		DefaultIndexMapping: bleve.NewIndexMapping,
		DeriveDocuments: func(_ Repository, graph NamedGraph) (string, map[string]interface{}, []query.Query, error) {
			derives.Add(1)
			condition := bleve.NewMatchQuery(oversizedBatchLabel(graph))
			condition.SetField("identifier")
			return graph.ID().String(), map[string]interface{}{"identifier": oversizedBatchLabel(graph)}, []query.Query{condition}, nil
		},
	}))
	stage := repo.OpenStage(DefaultTriplexMode)
	changed := stage.CreateNamedGraph(IRI("urn:uuid:" + uuid.NewString()))
	stage.CreateNamedGraph(IRI("urn:uuid:" + uuid.NewString()))
	_, _, err = stage.Commit(ctx, "two graphs", DefaultBranch)
	require.NoError(t, err)
	FlushBleveIndex(repo)
	require.EqualValues(t, 2, derives.Load())

	derives.Store(0)
	// Index derivation requires an RDF change; an unused IRI has no Triple to persist.
	changed.CreateIRINode("edit").AddStatement(changed.CreateIRINode("p"), String("changed"))
	_, _, err = stage.Commit(ctx, "edit one graph", DefaultBranch)
	require.NoError(t, err)
	FlushBleveIndex(repo)
	require.EqualValues(t, 1, derives.Load())
}

// Once the Repository is closing, a uniqueness check reports the index unavailable instead of panicking.
func TestCheckPreConditionOnClosedRepository(t *testing.T) {
	repo, _ := uniquenessTestRepository(t, nil)
	require.NoError(t, repo.Close())
	require.ErrorIs(t, checkPreCondition(repo, nil, "dataset", bleve.NewMatchAllQuery()), ErrNotAvailable)
}

// A search through Bleve waits for the index work of commits that already returned, and gives up
// when its context ends.
func TestSearchWaitsForIndexingOfReturnedCommits(t *testing.T) {
	ctx := context.Background()
	repo, _ := uniquenessTestRepository(t, nil)
	health := repo.(*localFullRepository).bleveIndex.(*healthAwareIndex)
	blocked := &blockedBatchIndex{preConditionBaseIndex: health.inner, release: make(chan struct{})}
	health.inner = blocked
	var once sync.Once
	release := func() { once.Do(func() { close(blocked.release) }) }
	t.Cleanup(release)
	require.NoError(t, commitNewGraph(ctx, repo, "indexed later"))

	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	_, err := repo.Bleve().SearchInContext(short, bleve.NewSearchRequest(bleve.NewMatchAllQuery()))
	require.ErrorIs(t, err, context.DeadlineExceeded)

	searched := make(chan *bleve.SearchResult, 1)
	go func() {
		result, err := repo.Bleve().Search(bleve.NewSearchRequest(bleve.NewMatchAllQuery()))
		assert.NoError(t, err)
		searched <- result
	}()
	select {
	case <-searched:
		t.Fatal("the search answered before the commit was indexed")
	case <-time.After(100 * time.Millisecond):
	}
	release()
	require.EqualValues(t, 1, (<-searched).Total)
}

// A failed oversized batch stops the rest of its commit's indexing, which leaves the index unhealthy.
func TestUpdateAfterCommitStopsAfterFailedBatch(t *testing.T) {
	ctx := context.Background()
	repo, err := CreateLocalRepository(filepath.Join(t.TempDir(), "repo"), "test@example.com", "test", true)
	require.NoError(t, err)
	t.Cleanup(func() { _ = repo.Close() })
	big := IRI("urn:uuid:" + uuid.NewString())
	require.NoError(t, repo.RegisterIndexHandler(&SSTDeriveInfo{
		DerivePackageName: "failed-batch-test", DerivePackageVersion: "1",
		DefaultIndexMapping: bleve.NewIndexMapping,
		DeriveDocuments: func(_ Repository, graph NamedGraph) (string, map[string]interface{}, []query.Query, error) {
			document := map[string]interface{}{"label": "graph"}
			if graph.IRI() == big {
				document["padding"] = string(make([]byte, maxBatchDocSize+1))
			}
			return graph.ID().String(), document, nil, nil
		},
	}))
	health := repo.(*localFullRepository).bleveIndex.(*healthAwareIndex)
	failing := &failingBatchIndex{preConditionBaseIndex: health.inner}
	health.inner = failing

	stage := repo.OpenStage(DefaultTriplexMode)
	stage.CreateNamedGraph(big)
	stage.CreateNamedGraph(IRI("urn:uuid:" + uuid.NewString()))
	_, _, err = stage.Commit(ctx, "one graph over the batch limit", DefaultBranch)
	require.NoError(t, err)
	FlushBleveIndex(repo)

	require.EqualValues(t, 1, failing.calls.Load(), "the batch after the failed one ran")
	require.False(t, health.currentHealth().healthy)
}

type failingBatchIndex struct {
	preConditionBaseIndex
	calls atomic.Int32
}

func (i *failingBatchIndex) Batch(*bleve.Batch) error {
	i.calls.Add(1)
	return errors.New("batch failed")
}

// The document indexed for a commit is derived from the triples in the order the commit writes them,
// as a rebuild derives it, not in the order they were added.
func TestCommitIndexesDocumentDerivedInWrittenOrder(t *testing.T) {
	ctx := context.Background()
	repo, err := CreateLocalRepository(filepath.Join(t.TempDir(), "repo"), "test@example.com", "test", true)
	require.NoError(t, err)
	t.Cleanup(func() { _ = repo.Close() })
	require.NoError(t, repo.RegisterIndexHandler(&SSTDeriveInfo{
		DerivePackageName: "derive-order-test", DerivePackageVersion: "1",
		DefaultIndexMapping: func() *mapping.IndexMappingImpl {
			im := bleve.NewIndexMapping()
			first := bleve.NewTextFieldMapping()
			first.Analyzer = keyword.Name
			im.DefaultMapping.AddFieldMappingsAt("first", first)
			return im
		},
		DeriveDocuments: func(_ Repository, graph NamedGraph) (string, map[string]interface{}, []query.Query, error) {
			first := "literal"
			if _, _, o := graph.GetIRINodeByFragment("node").GetTriple(0); o.TermKind() == TermKindIBNode {
				first = "node"
			}
			return graph.ID().String(), map[string]interface{}{"first": first}, nil, nil
		},
	}))
	stage := repo.OpenStage(DefaultTriplexMode)
	graph := stage.CreateNamedGraph(IRI("urn:uuid:" + uuid.NewString()))
	node := graph.CreateIRINode("node")
	node.AddStatement(graph.CreateIRINode("label"), String("added first"))
	node.AddStatement(graph.CreateIRINode("refers"), graph.CreateIRINode("other"))
	_, _, err = stage.Commit(ctx, "literal added before node", DefaultBranch)
	require.NoError(t, err)

	q := bleve.NewTermQuery("node")
	q.SetField("first")
	result, err := repo.Bleve().Search(bleve.NewSearchRequest(q))
	require.NoError(t, err)
	require.EqualValues(t, 1, result.Total)
}

func TestFailedRepairLeavesIndexUsable(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "repo")
	var fail atomic.Bool
	deriveInfo := &SSTDeriveInfo{
		DerivePackageName: "failed-repair-test", DerivePackageVersion: "1",
		DefaultIndexMapping: bleve.NewIndexMapping,
		DeriveDocuments: func(_ Repository, graph NamedGraph) (string, map[string]interface{}, []query.Query, error) {
			if fail.Load() {
				return "", nil, nil, errors.New("derive failed")
			}
			return graph.ID().String(), map[string]interface{}{"label": "graph"}, nil, nil
		},
	}
	repo, err := CreateLocalRepository(dir, "test@example.com", "test", true)
	require.NoError(t, err)
	require.NoError(t, repo.RegisterIndexHandler(deriveInfo))
	require.NoError(t, commitNewGraph(ctx, repo, "indexed, then dropped"))
	FlushBleveIndex(repo)
	require.NoError(t, repo.(*localFullRepository).bleveIndex.(*healthAwareIndex).inner.Delete(
		mustOnlyDocumentID(t, repo),
	))
	require.NoError(t, repo.Close())

	repo, err = OpenLocalRepository(dir, "test@example.com", "test")
	require.NoError(t, err)
	t.Cleanup(func() { _ = repo.Close() })
	fail.Store(true)
	require.NoError(t, repo.RegisterIndexHandler(deriveInfo))
	fail.Store(false)

	_, err = repo.Bleve().Search(bleve.NewSearchRequest(bleve.NewMatchAllQuery()))
	require.NoError(t, err)
	require.NoError(t, commitNewGraph(ctx, repo, "after the failed repair"))
}

func mustOnlyDocumentID(t *testing.T, repo Repository) string {
	t.Helper()
	ids, err := searchIDs(context.Background(), repo.Bleve(), bleve.NewMatchAllQuery())
	require.NoError(t, err)
	require.Len(t, ids, 1)
	for id := range ids {
		return id
	}
	return ""
}

func TestWorkerDerivationSearchingIndexDoesNotWaitForItself(t *testing.T) {
	ctx := context.Background()
	var search atomic.Bool
	repo, err := CreateLocalRepository(filepath.Join(t.TempDir(), "repo"), "test@example.com", "test", true)
	require.NoError(t, err)
	t.Cleanup(func() { _ = repo.Close() })
	require.NoError(t, repo.RegisterIndexHandler(&SSTDeriveInfo{
		DerivePackageName: "searching-deriver-test", DerivePackageVersion: "1",
		DefaultIndexMapping: bleve.NewIndexMapping,
		DeriveDocuments: func(r Repository, graph NamedGraph) (string, map[string]interface{}, []query.Query, error) {
			if search.Load() {
				if _, err := r.Bleve().Search(bleve.NewSearchRequest(bleve.NewMatchAllQuery())); err != nil {
					return "", nil, nil, err
				}
			}
			return graph.ID().String(), map[string]interface{}{"label": "graph"}, nil, nil
		},
	}))
	stage := repo.OpenStage(DefaultTriplexMode)
	graph := stage.CreateNamedGraph(IRI("urn:uuid:" + uuid.NewString()))
	commitID, _, err := stage.Commit(ctx, "one graph", DefaultBranch)
	require.NoError(t, err)
	ds, err := repo.Dataset(ctx, graph.IRI())
	require.NoError(t, err)

	search.Store(true)
	require.NoError(t, ds.SetBranchCommit(ctx, commitID, DefaultBranch))
	flushed := make(chan struct{})
	go func() {
		FlushBleveIndex(repo)
		close(flushed)
	}()
	select {
	case <-flushed:
	case <-time.After(10 * time.Second):
		t.Fatal("the index worker waited for its own queue")
	}
}

func TestDocCountWaitsForIndexingOfReturnedCommits(t *testing.T) {
	ctx := context.Background()
	repo, _ := uniquenessTestRepository(t, nil)
	health := repo.(*localFullRepository).bleveIndex.(*healthAwareIndex)
	blocked := &blockedBatchIndex{preConditionBaseIndex: health.inner, release: make(chan struct{})}
	health.inner = blocked
	var once sync.Once
	release := func() { once.Do(func() { close(blocked.release) }) }
	t.Cleanup(release)
	require.NoError(t, commitNewGraph(ctx, repo, "indexed later"))

	counted := make(chan uint64, 1)
	go func() {
		count, err := repo.Bleve().DocCount()
		assert.NoError(t, err)
		counted <- count
	}()
	select {
	case <-counted:
		t.Fatal("the count answered before the commit was indexed")
	case <-time.After(100 * time.Millisecond):
	}
	release()
	require.EqualValues(t, 1, <-counted)
}

func TestFlushStopsWithContextWhileQueueIsFull(t *testing.T) {
	d := &defaultBleveIndexUpdater{queue: make(chan func(), 1)}
	d.wg.Add(1)
	go d.run()
	t.Cleanup(d.close)
	release := blockWorker(t, d)
	require.Eventually(t, func() bool { return len(d.queue) == 0 }, time.Second, time.Millisecond)
	require.True(t, d.submit(func() {}))

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	flushed := make(chan error, 1)
	go func() { flushed <- d.flushContext(ctx) }()
	select {
	case err := <-flushed:
		require.ErrorIs(t, err, context.DeadlineExceeded)
	case <-time.After(10 * time.Second):
		t.Fatal("the flush kept waiting to queue after its context ended")
	}
	release()
}
