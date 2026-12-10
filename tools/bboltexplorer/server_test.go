// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/semanticstep/sst-core/sst"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.etcd.io/bbolt"
)

func TestDatasetRevisionEntrySeparatesMeaningAndValues(t *testing.T) {
	id := uuid.MustParse("12345678-1234-5678-9abc-123456789abc")
	hash := sst.Hash{1, 2, 3}
	path := [][]byte{[]byte("dsr"), make([]byte, 32)}
	for _, test := range []struct {
		key     []byte
		meaning string
		count   int
	}{
		{[]byte{0}, "Default NamedGraphRevision", 1},
		{[]byte{2}, "Creating Commit", 1},
		{append([]byte{0}, id[:]...), "Directly imported Dataset", 2},
		{append([]byte{1}, id[:]...), "NamedGraph", 1},
	} {
		t.Run(test.meaning, func(t *testing.T) {
			entry := entryFor(test.key, hash[:], false, path)
			require.Equal(t, test.meaning, entry.Meaning)
			require.NotContains(t, entry.Meaning, id.String())
			require.Len(t, entry.References, test.count)
			if len(test.key) == 17 {
				require.Equal(t, id.String(), entry.Identifier)
			}
			for _, reference := range entry.References {
				require.NotEmpty(t, reference.Title)
				require.NotEmpty(t, reference.Value)
				require.Equal(t, reference.Title+" "+reference.Value, reference.Label)
			}
		})
	}
}

func TestCommitEntrySeparatesMeaningAndDetails(t *testing.T) {
	path := [][]byte{[]byte("c"), make([]byte, 32)}
	message := entryFor([]byte("message"), []byte("Update equipment"), false, path)
	require.Equal(t, "Commit message", message.Meaning)
	require.Equal(t, "Update equipment", message.Summary.Message)
	author := append([]byte("alice@example.com"), make([]byte, 8)...)
	binary.BigEndian.PutUint64(author[len(author)-8:], 1700000000)
	entry := entryFor([]byte("author"), author, false, path)
	require.Equal(t, "Commit author", entry.Meaning)
	require.Equal(t, "alice@example.com", entry.Summary.Author)
	require.Equal(t, "2023-11-14T22:13:20Z", entry.Summary.Timestamp)
	invalid := entryFor([]byte("author"), []byte("short"), false, path)
	require.Equal(t, "Invalid encoded author", invalid.Summary.Details)
	id := uuid.MustParse("12345678-1234-5678-9abc-123456789abc")
	revision, parent := sst.Hash{1}, sst.Hash{2}
	value := append(append([]byte(nil), revision[:]...), parent[:]...)
	dataset := entryFor(append([]byte{0}, id[:]...), value, false, path)
	require.Equal(t, "Dataset revision", dataset.Meaning)
	require.Equal(t, id.String(), dataset.Identifier)
	require.Len(t, dataset.References, 3)
	require.Equal(t, "Parent Commit", dataset.References[2].Title)
	require.Equal(t, parent.String(), dataset.References[2].Value)
	imported := entryFor(append([]byte{1}, id[:]...), parent[:], false, path)
	require.Equal(t, "Imported Dataset Commit context", imported.Meaning)
	require.Len(t, imported.References, 2)
	require.Equal(t, id.String(), imported.References[0].Value)
	require.Equal(t, parent.String(), imported.References[1].Value)
}

func TestIntegrityFallsBackToCore(t *testing.T) {
	var levels []sst.RepositoryIntegrityLevel
	response, err := runIntegrityCheck(context.Background(), true, func(
		_ context.Context,
		options sst.RepositoryIntegrityOptions,
	) (sst.RepositoryIntegrityReport, error) {
		levels = append(levels, options.Level)
		if options.Level == sst.RepositoryIntegrityFull {
			return sst.RepositoryIntegrityReport{}, sst.ErrNotSupported
		}
		return sst.RepositoryIntegrityReport{Valid: true, Datasets: 3}, nil
	})
	require.NoError(t, err)
	require.Equal(t, []sst.RepositoryIntegrityLevel{sst.RepositoryIntegrityFull, sst.RepositoryIntegrityCore}, levels)
	require.True(t, response.Valid)
	require.Equal(t, 3, response.Datasets)
	require.Equal(t, "core", response.Level)
	require.True(t, response.Degraded)
	require.Contains(t, response.Warning, "Bleve and Document Vault")
}

func TestCopyMigrationDatabaseCreatesSnapshot(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "source.db")
	db, err := bbolt.Open(dbPath, 0o600, nil)
	require.NoError(t, err)
	require.NoError(t, db.Update(func(tx *bbolt.Tx) error {
		_, createErr := tx.CreateBucket([]byte("ds"))
		return createErr
	}))

	snapshotPath, cleanup, err := copyMigrationDatabase(db)
	require.NoError(t, err)
	t.Cleanup(cleanup)
	require.NoError(t, db.Close())
	require.FileExists(t, snapshotPath)
	snapshot, err := bbolt.Open(snapshotPath, 0o400, &bbolt.Options{ReadOnly: true})
	require.NoError(t, err)
	require.NoError(t, snapshot.View(func(tx *bbolt.Tx) error {
		require.NotNil(t, tx.Bucket([]byte("ds")))
		return nil
	}))
	require.NoError(t, snapshot.Close())
}

func TestBBoltMappingSizeMatchesGrowthRules(t *testing.T) {
	require.Equal(t, int64(32*1024), bboltMappingSize(24*1024))
	require.Equal(t, int64(4*1024*1024), bboltMappingSize(3_900_000))
	require.Equal(t, int64(2)*1024*1024*1024, bboltMappingSize(1_200_000_000))
}

func TestIntegrityDoesNotHideOtherFullCheckErrors(t *testing.T) {
	expected := errors.New("authentication failed")
	_, err := runIntegrityCheck(context.Background(), true, func(
		context.Context,
		sst.RepositoryIntegrityOptions,
	) (sst.RepositoryIntegrityReport, error) {
		return sst.RepositoryIntegrityReport{}, expected
	})
	require.ErrorIs(t, err, expected)
}

func TestOverviewAndBucketBrowsing(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "repo.db")
	db, err := bbolt.Open(dbPath, 0o600, nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })

	datasetID := uuid.MustParse("54c169ce-4ef2-4878-8e90-a13827cf4977")
	commitHash := sequentialBytes(32, 1)
	namedGraphHash := sequentialBytes(32, 41)
	require.NoError(t, db.Update(func(tx *bbolt.Tx) error {
		datasets, createErr := tx.CreateBucket([]byte("ds"))
		if createErr != nil {
			return createErr
		}
		dataset, createErr := datasets.CreateBucket(datasetID[:])
		if createErr != nil {
			return createErr
		}
		if createErr = dataset.Put(append([]byte{0}, []byte("master")...), commitHash); createErr != nil {
			return createErr
		}
		if createErr = dataset.Put(append([]byte{0}, []byte("feature")...), commitHash); createErr != nil {
			return createErr
		}
		commits, createErr := tx.CreateBucket([]byte("c"))
		if createErr != nil {
			return createErr
		}
		commit, createErr := commits.CreateBucket(commitHash)
		if createErr != nil {
			return createErr
		}
		if createErr = commit.Put([]byte("message"), []byte("Create initial Dataset")); createErr != nil {
			return createErr
		}
		namedGraphs, createErr := tx.CreateBucket([]byte("ngr"))
		if createErr != nil {
			return createErr
		}
		return namedGraphs.Put(namedGraphHash, []byte("binary NamedGraph content"))
	}))

	handler := newExplorerServer(db, dbPath).routes()
	overviewResponse := request(t, handler, "/api/overview")
	var overview databaseOverview
	require.NoError(t, json.NewDecoder(overviewResponse.Body).Decode(&overview))
	require.Len(t, overview.Buckets, 3)

	commitsResponse := request(t, handler, "/api/bucket?path="+encode([]byte("c")))
	var commitsPage bucketPage
	require.NoError(t, json.NewDecoder(commitsResponse.Body).Decode(&commitsPage))
	require.Contains(t, commitsPage.Entries[0].Interpretation, "Create initial Dataset")
	require.Equal(t, "Create initial Dataset", commitsPage.Entries[0].Summary.Message)

	namedGraphResponse := request(t, handler, "/api/bucket?path="+encode([]byte("ngr"))+"&focus="+encode(namedGraphHash))
	var namedGraphPage bucketPage
	require.NoError(t, json.NewDecoder(namedGraphResponse.Body).Decode(&namedGraphPage))
	require.Len(t, namedGraphPage.Entries, 1)
	require.Equal(t, hashText(namedGraphHash), namedGraphPage.Entries[0].Key)
	require.Equal(t, encode(namedGraphHash), referenceFocus("ngr", namedGraphHash))
	require.Len(t, referencePath("ngr", namedGraphHash), 1)

	datasetsResponse := request(t, handler, "/api/bucket?path="+encode([]byte("ds")))
	var datasetsPage bucketPage
	require.NoError(t, json.NewDecoder(datasetsResponse.Body).Decode(&datasetsPage))
	require.Equal(t, "Dataset "+datasetID.String(), datasetsPage.Entries[0].Interpretation)

	refsURL := "/api/bucket?path=" + encode([]byte("ds")) + "&path=" + encode(datasetID[:])
	refsResponse := request(t, handler, refsURL)
	var refsPage bucketPage
	require.NoError(t, json.NewDecoder(refsResponse.Body).Decode(&refsPage))
	require.Len(t, refsPage.Entries, 2)
	require.Contains(t, refsPage.Entries[0].Interpretation, "Branch \"feature\"")
	require.Contains(t, refsPage.Entries[1].Interpretation, "Branch \"master\"")
	require.Len(t, refsPage.Entries[0].References, 1)
	require.Equal(t, "c", refsPage.Entries[0].References[0].Path[0].Display)
	require.Equal(t, encode(commitHash), refsPage.Entries[0].References[0].Path[1].Raw)

	graphResponse := request(t, handler, "/api/graph")
	var graph relationshipGraph
	require.NoError(t, json.NewDecoder(graphResponse.Body).Decode(&graph))
	require.Len(t, graph.Nodes, 2)
	require.Len(t, graph.Edges, 1)
	require.Equal(t, "Branches feature, master", graph.Edges[0].Label)
	require.Equal(t, "Create initial Dataset", graph.Nodes[1].Detail)
}

func TestLocalLogPaginationDescending(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "repo.db")
	db, err := bbolt.Open(dbPath, 0o600, nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	require.NoError(t, db.Update(func(tx *bbolt.Tx) error {
		root, err := tx.CreateBucket([]byte("log"))
		if err != nil {
			return err
		}
		for number := uint64(1); number <= 3; number++ {
			key := make([]byte, 8)
			binary.BigEndian.PutUint64(key, number)
			if _, err := root.CreateBucket(key); err != nil {
				return err
			}
		}
		return nil
	}))
	handler := newExplorerServer(db, dbPath).routes()
	var first, second bucketPage
	require.NoError(t, json.NewDecoder(request(t, handler, "/api/bucket?path="+encode([]byte("log"))+"&limit=2").Body).Decode(&first))
	require.Equal(t, "3", first.Entries[0].Key)
	require.Equal(t, "2", first.Entries[1].Key)
	require.NoError(t, json.NewDecoder(request(t, handler, "/api/bucket?path="+encode([]byte("log"))+"&limit=2&after="+first.NextAfter).Body).Decode(&second))
	require.Len(t, second.Entries, 1)
	require.Equal(t, "1", second.Entries[0].Key)
	require.Empty(t, second.NextAfter)
}

func TestBucketPagination(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "repo.db")
	db, err := bbolt.Open(dbPath, 0o600, nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })

	require.NoError(t, db.Update(func(tx *bbolt.Tx) error {
		bucket, createErr := tx.CreateBucket([]byte("log"))
		if createErr != nil {
			return createErr
		}
		for i := uint64(1); i <= 3; i++ {
			key := make([]byte, 8)
			binary.BigEndian.PutUint64(key, i)
			if _, createErr = bucket.CreateBucket(key); createErr != nil {
				return createErr
			}
		}
		return nil
	}))

	handler := newExplorerServer(db, dbPath).routes()
	firstResponse := request(t, handler, "/api/bucket?path="+encode([]byte("log"))+"&limit=2")
	var first bucketPage
	require.NoError(t, json.NewDecoder(firstResponse.Body).Decode(&first))
	require.Len(t, first.Entries, 2)
	require.NotEmpty(t, first.NextAfter)

	secondResponse := request(t, handler, "/api/bucket?path="+encode([]byte("log"))+"&limit=2&after="+first.NextAfter)
	var second bucketPage
	require.NoError(t, json.NewDecoder(secondResponse.Body).Decode(&second))
	require.Len(t, second.Entries, 1)
	require.Empty(t, second.NextAfter)
}

func TestDatasetRevisionGraphShowsSemanticRelationships(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "relationships.db")
	db, err := bbolt.Open(dbPath, 0o600, nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })

	rootRevision := sequentialBytes(32, 1)
	defaultRevision := sequentialBytes(32, 41)
	importedRevision := sequentialBytes(32, 81)
	flattenedNamedGraphRevision := sequentialBytes(32, 121)
	importedID := uuid.MustParse("6d952daa-5ac3-49b5-8b22-c3b47100929a")

	require.NoError(t, db.Update(func(tx *bbolt.Tx) error {
		revisions, createErr := tx.CreateBucket([]byte("dsr"))
		if createErr != nil {
			return createErr
		}
		root, createErr := revisions.CreateBucket(rootRevision)
		if createErr != nil {
			return createErr
		}
		if createErr = root.Put([]byte{0}, defaultRevision); createErr != nil {
			return createErr
		}
		if createErr = root.Put(append([]byte{0}, importedID[:]...), importedRevision); createErr != nil {
			return createErr
		}
		return root.Put(append([]byte{1}, importedID[:]...), flattenedNamedGraphRevision)
	}))

	graph := relationshipGraph{}
	require.NoError(t, db.View(func(tx *bbolt.Tx) error {
		newGraphBuilder(&graph, 20).readDatasetRevisions(tx.Bucket([]byte("dsr")), nil)
		return nil
	}))
	require.Len(t, graph.Edges, 3)
	require.ElementsMatch(t, []string{"Default", "Imports Dataset", "Default"},
		[]string{graph.Edges[0].Label, graph.Edges[1].Label, graph.Edges[2].Label})
	require.Condition(t, func() bool {
		for _, node := range graph.Nodes {
			if node.ID == "ngr:"+encode(flattenedNamedGraphRevision) && node.Kind == "NamedGraphRevision" {
				return true
			}
		}
		return false
	})
}

func TestSelectedDatasetGraphStartsAtUnnamedCommit(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "unnamed-commit.db")
	db, err := bbolt.Open(dbPath, 0o600, nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })

	datasetID := uuid.MustParse("5aab126b-70ad-4b9f-accf-5121bd60779f")
	commitHash := sequentialBytes(32, 1)
	datasetRevision := sequentialBytes(32, 41)
	namedGraphRevision := sequentialBytes(32, 81)
	require.NoError(t, db.Update(func(tx *bbolt.Tx) error {
		datasets, createErr := tx.CreateBucket([]byte("ds"))
		if createErr != nil {
			return createErr
		}
		dataset, createErr := datasets.CreateBucket(datasetID[:])
		if createErr != nil {
			return createErr
		}
		if createErr = dataset.Put(append([]byte{2}, commitHash...), commitHash); createErr != nil {
			return createErr
		}
		commits, createErr := tx.CreateBucket([]byte("c"))
		if createErr != nil {
			return createErr
		}
		commit, createErr := commits.CreateBucket(commitHash)
		if createErr != nil {
			return createErr
		}
		if createErr = commit.Put(append([]byte{0}, datasetID[:]...), datasetRevision); createErr != nil {
			return createErr
		}
		revisions, createErr := tx.CreateBucket([]byte("dsr"))
		if createErr != nil {
			return createErr
		}
		revision, createErr := revisions.CreateBucket(datasetRevision)
		if createErr != nil {
			return createErr
		}
		return revision.Put([]byte{0}, namedGraphRevision)
	}))

	graph := relationshipGraph{}
	require.NoError(t, db.View(func(tx *bbolt.Tx) error {
		newGraphBuilder(&graph, 20).readSelectedDataset(tx, datasetID, 20)
		return nil
	}))
	require.ElementsMatch(t, []string{"Unnamed Commit", "Revision", "Default"},
		[]string{graph.Edges[0].Label, graph.Edges[1].Label, graph.Edges[2].Label})
	require.Condition(t, func() bool {
		for _, node := range graph.Nodes {
			if node.Kind == "Commit" && node.ID == "c:"+encode(commitHash) {
				return true
			}
		}
		return false
	})
}

func TestHashDisplayUsesShortPrefix(t *testing.T) {
	hash := sequentialBytes(32, 1)
	display := hashText(hash)
	require.Len(t, display, shortHashLength)
	require.NotContains(t, display, "...")
	require.Equal(t, fullHashText(hash)[:shortHashLength], display)
}

func TestOpenAndClearLocalSource(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "bbolt.db")
	db, err := bbolt.Open(dbPath, 0o600, nil)
	require.NoError(t, err)
	require.NoError(t, db.Close())

	server := newUnconfiguredExplorerServer()
	t.Cleanup(server.closeSource)
	handler := server.routes()

	unconfigured := httptest.NewRecorder()
	handler.ServeHTTP(unconfigured, httptest.NewRequest(http.MethodGet, "/api/overview", nil))
	require.Equal(t, http.StatusConflict, unconfigured.Code)

	fileBody := bytes.NewBufferString(`{"mode":"local","path":` + strconv.Quote(dbPath) + `}`)
	fileOpened := httptest.NewRecorder()
	handler.ServeHTTP(fileOpened, httptest.NewRequest(http.MethodPost, "/api/source", fileBody))
	require.Equal(t, http.StatusBadRequest, fileOpened.Code)

	body := bytes.NewBufferString(`{"mode":"local","path":` + strconv.Quote(filepath.Dir(dbPath)) + `}`)
	opened := httptest.NewRecorder()
	handler.ServeHTTP(opened, httptest.NewRequest(http.MethodPost, "/api/source", body))
	require.Equal(t, http.StatusOK, opened.Code)

	status := request(t, handler, "/api/source")
	var source map[string]any
	require.NoError(t, json.NewDecoder(status.Body).Decode(&source))
	require.Equal(t, true, source["connected"])
	require.Equal(t, "local", source["mode"])

	integrity := httptest.NewRecorder()
	handler.ServeHTTP(integrity, httptest.NewRequest(http.MethodPost, "/api/integrity", nil))
	require.Equal(t, http.StatusOK, integrity.Code)
	var report sst.RepositoryIntegrityReport
	require.NoError(t, json.NewDecoder(integrity.Body).Decode(&report))
	require.True(t, report.Valid)

	cleared := httptest.NewRecorder()
	handler.ServeHTTP(cleared, httptest.NewRequest(http.MethodDelete, "/api/source", nil))
	require.Equal(t, http.StatusOK, cleared.Code)
}

func TestBrokenLocalRepositoryFallsBackToRawBuckets(t *testing.T) {
	repositoryPath, err := filepath.Abs(filepath.Join("..", "..", "sst", "testdata", "repository_integrity_invalid"))
	require.NoError(t, err)

	server := newUnconfiguredExplorerServer()
	t.Cleanup(server.closeSource)
	handler := server.routes()
	body := bytes.NewBufferString(`{"mode":"local","path":` + strconv.Quote(repositoryPath) + `}`)
	opened := httptest.NewRecorder()
	handler.ServeHTTP(opened, httptest.NewRequest(http.MethodPost, "/api/source", body))
	require.Equal(t, http.StatusOK, opened.Code, opened.Body.String())

	overviewResponse := request(t, handler, "/api/overview")
	var overview databaseOverview
	require.NoError(t, json.NewDecoder(overviewResponse.Body).Decode(&overview))
	require.True(t, overview.RawBuckets)
	require.NotEmpty(t, overview.Buckets)

	datasetsResponse := request(t, handler, "/api/datasets")
	var datasets datasetList
	require.NoError(t, json.NewDecoder(datasetsResponse.Body).Decode(&datasets))
	require.NotEmpty(t, datasets.Items)
	graphResponse := request(t, handler, "/api/graph?dataset="+datasets.Items[0].ID)
	var graph relationshipGraph
	require.NoError(t, json.NewDecoder(graphResponse.Body).Decode(&graph))
	require.NotEmpty(t, graph.Nodes)
}

func TestRemoteProfilesDoNotExposeCredentials(t *testing.T) {
	server := &explorerServer{
		profiles: []remoteProfile{{Name: "example", Type: "regular", URL: "repository.example:5581"}},
		credentials: remoteCredentials{
			ClientSecret: "secret-value", Username: "private-user", Password: "private-password",
		},
	}
	recorder := httptest.NewRecorder()
	server.routes().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/remote-profiles", nil))
	require.Equal(t, http.StatusOK, recorder.Code)
	require.NotContains(t, recorder.Body.String(), "secret-value")
	require.NotContains(t, recorder.Body.String(), "private-user")
	require.NotContains(t, recorder.Body.String(), "private-password")
}

func TestReplaceMigrationDurationUsesEndToEndDuration(t *testing.T) {
	t.Parallel()

	output := "Snapshot migration completed successfully\n  Duration:    692ms\n"
	updated := replaceMigrationDuration(output, 12*time.Second+345*time.Millisecond)
	require.Contains(t, updated, "Duration:    12.345s")
	require.NotContains(t, updated, "692ms")
}

func request(t *testing.T, handler http.Handler, target string) *http.Response {
	t.Helper()
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, target, nil))
	response := recorder.Result()
	require.Equal(t, http.StatusOK, response.StatusCode)
	return response
}

func sequentialBytes(size int, start byte) []byte {
	result := make([]byte, size)
	for i := range result {
		result[i] = start + byte(i)
	}
	return result
}
