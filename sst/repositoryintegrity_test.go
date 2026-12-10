// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/analysis/analyzer/keyword"
	"github.com/blevesearch/bleve/v2/mapping"
	"github.com/blevesearch/bleve/v2/search/query"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.etcd.io/bbolt"

	"github.com/semanticstep/sst-core/sstauth"
)

func createIntegrityTestRepository(t *testing.T) (*localFullRepository, Hash, uuid.UUID) {
	t.Helper()
	repo, err := CreateLocalRepository(filepath.Join(t.TempDir(), "repo"), "test@example.com", "test", true)
	require.NoError(t, err)
	local := repo.(*localFullRepository)
	stage := local.OpenStage(DefaultTriplexMode)
	iri := IRI(uuid.MustParse("10000000-0000-4000-8000-000000001466").URN())
	graph := stage.CreateNamedGraph(iri)
	graph.CreateIRINode("subject").AddStatement(graph.CreateIRINode("predicate"), graph.CreateIRINode("object"))
	commit, _, err := stage.Commit(context.Background(), "integrity test", DefaultBranch)
	require.NoError(t, err)
	return local, commit, graph.ID()
}

func requireIntegrityIssue(t *testing.T, report RepositoryIntegrityReport, code string) {
	t.Helper()
	for _, issue := range report.Issues {
		if issue.Code == code {
			return
		}
	}
	t.Fatalf("integrity issue %s not found in %#v", code, report.Issues)
}

func TestLocalFullRepositoryCheckIntegrityHealthy(t *testing.T) {
	repo, _, _ := createIntegrityTestRepository(t)
	defer repo.Close()
	dir := repo.config.repositoryDir
	report, err := repo.CheckIntegrity(context.Background(), RepositoryIntegrityOptions{})
	require.NoError(t, err)
	require.True(t, report.Valid, "%#v", report.Issues)
	require.Equal(t, 1, report.NamedGraphRevisions)
	require.Equal(t, 1, report.DatasetRevisions)
	require.Equal(t, 1, report.Commits)
	require.Equal(t, 1, report.Datasets)
	require.NoError(t, repo.Close())

	offline, err := CheckLocalRepository(context.Background(), dir, RepositoryIntegrityOptions{})
	require.NoError(t, err)
	require.True(t, offline.Valid, "%#v", offline.Issues)
}

func TestRepositoryIntegrityAcceptsExplicitVersion5UUIDURN(t *testing.T) {
	repository, err := CreateLocalRepository(filepath.Join(t.TempDir(), "repo"), "test@example.com", "test", true)
	require.NoError(t, err)
	defer repository.Close()
	id := uuid.NewSHA1(uuid.NameSpaceURL, []byte("https://example.com/source"))
	stage := repository.OpenStage(DefaultTriplexMode)
	stage.CreateNamedGraph(IRI(id.URN()))
	_, _, err = stage.Commit(context.Background(), "explicit Version 5 UUID URN", DefaultBranch)
	require.NoError(t, err)
	stage.Close()
	report, err := repository.CheckIntegrity(context.Background(), RepositoryIntegrityOptions{})
	require.NoError(t, err)
	require.True(t, report.Valid, "%#v", report.Issues)
	other := uuid.NewSHA1(uuid.NameSpaceURL, []byte("https://example.com/other"))
	full := repository.(*localFullRepository)
	require.NoError(t, full.db.Update(func(tx *bbolt.Tx) error {
		return tx.Bucket(keyDatasets).Bucket(id[:]).Put([]byte{dsIRIPrefix}, []byte(other.URN()))
	}))
	report, err = repository.CheckIntegrity(context.Background(), RepositoryIntegrityOptions{})
	require.NoError(t, err)
	requireIntegrityIssue(t, report, RepositoryIntegrityCodeDatasetIRIMismatch)
}

func TestLocalFullRepositoryCheckIntegrityDetectsOrphanRevisions(t *testing.T) {
	repo, _, _ := createIntegrityTestRepository(t)
	defer repo.Close()
	stage := repo.OpenStage(DefaultTriplexMode)
	graph := stage.CreateNamedGraph(IRI(uuid.MustParse("10000000-0000-4000-8000-000000001467").URN()))
	graph.CreateIRINode("orphan-subject").AddStatement(graph.CreateIRINode("predicate"), graph.CreateIRINode("object"))
	var content bytes.Buffer
	require.NoError(t, graph.SstWrite(&content))
	standalone := stage.CreateNamedGraph(IRI(uuid.MustParse("10000000-0000-4000-8000-000000001468").URN()))
	standalone.CreateIRINode("unreferenced-subject").AddStatement(standalone.CreateIRINode("predicate"), standalone.CreateIRINode("object"))
	var standaloneContent bytes.Buffer
	require.NoError(t, standalone.SstWrite(&standaloneContent))
	stage.Close()
	ngrHash := Hash(sha256.Sum256(content.Bytes()))
	standaloneHash := Hash(sha256.Sum256(standaloneContent.Bytes()))
	dsrHash := computeDatasetRevisionHash(ngrHash, nil)
	require.NoError(t, repo.db.Update(func(tx *bbolt.Tx) error {
		if err := tx.Bucket(keyNamedGraphRevisions).Put(ngrHash[:], content.Bytes()); err != nil {
			return err
		}
		if err := tx.Bucket(keyNamedGraphRevisions).Put(standaloneHash[:], standaloneContent.Bytes()); err != nil {
			return err
		}
		bucket, err := tx.Bucket(keyDatasetRevisions).CreateBucket(dsrHash[:])
		if err != nil {
			return err
		}
		return bucket.Put([]byte{dsPrefix}, ngrHash[:])
	}))
	report, err := repo.CheckIntegrity(context.Background(), RepositoryIntegrityOptions{})
	require.NoError(t, err)
	require.False(t, report.Valid)
	requireIntegrityIssue(t, report, RepositoryIntegrityCodeNGROrphan)
	requireIntegrityIssue(t, report, RepositoryIntegrityCodeDSROrphan)
}

func TestLocalFullRepositoryCheckIntegrityDetectsNGRHashMismatch(t *testing.T) {
	repo, _, _ := createIntegrityTestRepository(t)
	defer repo.Close()
	require.NoError(t, repo.db.Update(func(tx *bbolt.Tx) error {
		bucket := tx.Bucket(keyNamedGraphRevisions)
		key, value := bucket.Cursor().First()
		corrupt := append([]byte(nil), value...)
		corrupt[len(corrupt)-1] ^= 0xff
		return bucket.Put(key, corrupt)
	}))
	report, err := repo.CheckIntegrity(context.Background(), RepositoryIntegrityOptions{})
	require.NoError(t, err)
	require.False(t, report.Valid)
	requireIntegrityIssue(t, report, RepositoryIntegrityCodeNGRHashMismatch)
	require.NoError(t, repo.Close())
}

func TestLocalFullRepositoryCheckIntegrityDetectsCommitTampering(t *testing.T) {
	repo, commit, _ := createIntegrityTestRepository(t)
	defer repo.Close()
	require.NoError(t, repo.db.Update(func(tx *bbolt.Tx) error {
		return tx.Bucket(keyCommits).Bucket(commit[:]).Put(commitKeyMessage, []byte("tampered"))
	}))
	report, err := repo.CheckIntegrity(context.Background(), RepositoryIntegrityOptions{})
	require.NoError(t, err)
	require.False(t, report.Valid)
	requireIntegrityIssue(t, report, RepositoryIntegrityCodeCommitHashMismatch)
	require.NoError(t, repo.Close())
}

func TestLocalFullRepositoryCheckIntegrityDetectsDSRTampering(t *testing.T) {
	repo, commit, _ := createIntegrityTestRepository(t)
	defer repo.Close()
	require.NoError(t, repo.db.Update(func(tx *bbolt.Tx) error {
		commitBucket := tx.Bucket(keyCommits).Bucket(commit[:])
		var revision []byte
		require.NoError(t, commitBucket.ForEach(func(k, v []byte) error {
			if len(k) == len(uuid.UUID{})+1 && k[0] == commitDsPrefix {
				revision = append([]byte(nil), v[:len(Hash{})]...)
			}
			return nil
		}))
		require.Len(t, revision, len(Hash{}))
		missing := Hash{0x77}
		return tx.Bucket(keyDatasetRevisions).Bucket(revision).Put([]byte{dsPrefix}, missing[:])
	}))
	report, err := repo.CheckIntegrity(context.Background(), RepositoryIntegrityOptions{})
	require.NoError(t, err)
	require.False(t, report.Valid)
	requireIntegrityIssue(t, report, RepositoryIntegrityCodeDSRHashMismatch)
	require.NoError(t, repo.Close())
}

func TestLocalFullRepositoryCheckIntegrityMaxIssues(t *testing.T) {
	repo, commit, datasetID := createIntegrityTestRepository(t)
	defer repo.Close()
	require.NoError(t, repo.db.Update(func(tx *bbolt.Tx) error {
		if err := tx.Bucket(keyCommits).Bucket(commit[:]).Put(commitKeyMessage, []byte("tampered")); err != nil {
			return err
		}
		missing := Hash{0x42}
		return tx.Bucket(keyDatasets).Bucket(datasetID[:]).Put(
			bytesToRefKey([]byte(DefaultBranch), refBranchPrefix), missing[:],
		)
	}))
	report, err := repo.CheckIntegrity(context.Background(), RepositoryIntegrityOptions{MaxIssues: 1})
	require.NoError(t, err)
	require.False(t, report.Valid)
	require.Len(t, report.Issues, 1)
	require.NoError(t, repo.Close())
}

func TestLocalFullRepositoryCheckIntegrityEmptyRepository(t *testing.T) {
	repo, err := CreateLocalRepository(filepath.Join(t.TempDir(), "repo"), "test@example.com", "test", true)
	require.NoError(t, err)
	defer repo.Close()
	report, err := repo.CheckIntegrity(context.Background(), RepositoryIntegrityOptions{})
	require.NoError(t, err)
	require.True(t, report.Valid, "%#v", report.Issues)
}

func TestLocalFullRepositoryCheckIntegrityDetectsInvalidBranch(t *testing.T) {
	repo, _, datasetID := createIntegrityTestRepository(t)
	defer repo.Close()
	missing := Hash{0x42}
	require.NoError(t, repo.db.Update(func(tx *bbolt.Tx) error {
		return tx.Bucket(keyDatasets).Bucket(datasetID[:]).Put(
			bytesToRefKey([]byte(DefaultBranch), refBranchPrefix), missing[:],
		)
	}))
	report, err := repo.CheckIntegrity(context.Background(), RepositoryIntegrityOptions{})
	require.NoError(t, err)
	require.False(t, report.Valid)
	requireIntegrityIssue(t, report, RepositoryIntegrityCodeBranchInvalidReference)
	require.NoError(t, repo.Close())
}

func TestLocalFullRepositoryCheckIntegrityContextCancellation(t *testing.T) {
	repo, _, _ := createIntegrityTestRepository(t)
	defer repo.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := repo.CheckIntegrity(ctx, RepositoryIntegrityOptions{})
	require.ErrorIs(t, err, context.Canceled)
	require.NoError(t, repo.Close())
}

func TestCheckLocalRepositoryInvalidFixture(t *testing.T) {
	report, err := CheckLocalRepository(
		context.Background(),
		filepath.Join("testdata", "repository_integrity_invalid"),
		RepositoryIntegrityOptions{Level: RepositoryIntegrityCore},
	)
	require.NoError(t, err)
	require.False(t, report.Valid)
	require.Equal(t, 1, report.NamedGraphRevisions)
	require.Equal(t, 1, report.DatasetRevisions)
	require.Equal(t, 1, report.Commits)
	require.Equal(t, 1, report.Datasets)
	requireIntegrityIssue(t, report, RepositoryIntegrityCodeCommitHashMismatch)
	requireIntegrityIssue(t, report, RepositoryIntegrityCodeBranchInvalidReference)
}

func TestFullIntegrityChecksDocumentVault(t *testing.T) {
	repo, _, _ := createIntegrityTestRepository(t)
	defer repo.Close()
	hash, err := repo.DocumentSet(context.Background(), "text/plain", bufio.NewReader(strings.NewReader("document content")))
	require.NoError(t, err)

	report, err := repo.CheckIntegrity(context.Background(), RepositoryIntegrityOptions{Level: RepositoryIntegrityFull})
	require.NoError(t, err)
	require.True(t, report.Valid)
	require.Equal(t, 1, report.Documents)

	path := vaultPath(filepath.Join(repo.config.repositoryDir, VaultDirName), hash)
	require.NoError(t, os.WriteFile(path, []byte("tampered content"), 0o600))
	report, err = repo.CheckIntegrity(context.Background(), RepositoryIntegrityOptions{Level: RepositoryIntegrityFull})
	require.NoError(t, err)
	require.False(t, report.Valid)
	requireIntegrityIssue(t, report, RepositoryIntegrityCodeDocumentHashMismatch)

	require.NoError(t, os.Remove(path))
	orphanPath := filepath.Join(repo.config.repositoryDir, VaultDirName, "AA", "orphan")
	require.NoError(t, os.MkdirAll(filepath.Dir(orphanPath), 0o755))
	require.NoError(t, os.WriteFile(orphanPath, []byte("orphan"), 0o600))
	report, err = repo.CheckIntegrity(context.Background(), RepositoryIntegrityOptions{Level: RepositoryIntegrityFull})
	require.NoError(t, err)
	requireIntegrityIssue(t, report, RepositoryIntegrityCodeDocumentMissingFile)
	requireIntegrityIssue(t, report, RepositoryIntegrityCodeDocumentOrphanFile)
}

func TestFullIntegrityDetectsUnreadableBleveIndex(t *testing.T) {
	repo, _, _ := createIntegrityTestRepository(t)
	defer repo.Close()
	indexPath := filepath.Join(repo.config.repositoryDir, indexBleveDir)
	require.NoError(t, os.MkdirAll(indexPath, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(indexPath, "invalid"), []byte("not a Bleve index"), 0o600))

	report, err := repo.CheckIntegrity(context.Background(), RepositoryIntegrityOptions{Level: RepositoryIntegrityFull})
	require.NoError(t, err)
	require.False(t, report.Valid)
	requireIntegrityIssue(t, report, RepositoryIntegrityCodeBleveOpen)
}

func TestFullIntegrityChecksBleveAgainstMasterBranches(t *testing.T) {
	repo, commit, datasetID := createIntegrityTestRepository(t)
	defer repo.Close()
	indexPath := filepath.Join(repo.config.repositoryDir, indexBleveDir)
	index, err := bleve.New(indexPath, bleve.NewIndexMapping())
	require.NoError(t, err)
	require.NoError(t, index.Index(datasetID.String(), map[string]interface{}{"commitHash": commit.String()}))
	orphanID := uuid.New().String()
	require.NoError(t, index.Index(orphanID, map[string]interface{}{"commitHash": commit.String()}))
	require.NoError(t, index.Close())
	info, err := json.Marshal(SSTDeriveInfo{DerivePackageName: "defaultderive", DerivePackageVersion: "test"})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(indexPath, bleveInfoName), info, 0o600))

	report, err := repo.CheckIntegrity(context.Background(), RepositoryIntegrityOptions{Level: RepositoryIntegrityFull})
	require.NoError(t, err)
	requireIntegrityIssue(t, report, RepositoryIntegrityCodeBleveOrphanDocument)

	index, err = bleve.Open(indexPath)
	require.NoError(t, err)
	require.NoError(t, index.Delete(orphanID))
	require.NoError(t, index.Index(datasetID.String(), map[string]interface{}{"commitHash": Hash{0x42}.String()}))
	require.NoError(t, index.Close())
	report, err = repo.CheckIntegrity(context.Background(), RepositoryIntegrityOptions{Level: RepositoryIntegrityFull})
	require.NoError(t, err)
	requireIntegrityIssue(t, report, RepositoryIntegrityCodeBleveCommitMismatch)

	index, err = bleve.Open(indexPath)
	require.NoError(t, err)
	require.NoError(t, index.Delete(datasetID.String()))
	require.NoError(t, index.Close())
	report, err = repo.CheckIntegrity(context.Background(), RepositoryIntegrityOptions{Level: RepositoryIntegrityFull})
	require.NoError(t, err)
	requireIntegrityIssue(t, report, RepositoryIntegrityCodeBleveMissingDocument)
}

func TestRemoteIntegrityCheckRequiresAdmin(t *testing.T) {
	require.Equal(
		t,
		sstauth.AccessMode_Admin,
		repositoryMethodRoles["/sst.repository.DatasetService/CheckIntegrity"],
	)
}

// commitHash may be a keyword in one document type and lower-cased by the standard analyzer in
// another, as with defaultderive's default type; both reference their master Commit.
func TestFullIntegrityAcceptsCommitHashUnderEitherAnalyzer(t *testing.T) {
	repo, err := CreateLocalRepository(filepath.Join(t.TempDir(), "repo"), "test@example.com", "test", true)
	require.NoError(t, err)
	t.Cleanup(func() { _ = repo.Close() })
	typed := IRI("urn:uuid:" + uuid.NewString())
	require.NoError(t, repo.RegisterIndexHandler(&SSTDeriveInfo{
		DerivePackageName: "defaultderive", DerivePackageVersion: "analyzer-test",
		DefaultIndexMapping: func() *mapping.IndexMappingImpl {
			im := bleve.NewIndexMapping()
			commitHash := bleve.NewTextFieldMapping()
			commitHash.Analyzer = keyword.Name
			typedMapping := bleve.NewDocumentMapping()
			typedMapping.AddFieldMappingsAt("commitHash", commitHash)
			im.AddDocumentMapping("typed", typedMapping)
			return im
		},
		DeriveDocuments: func(_ Repository, graph NamedGraph) (string, map[string]interface{}, []query.Query, error) {
			document := map[string]interface{}{"label": "graph"}
			if graph.IRI() == typed {
				document["_type"] = "typed"
			}
			return graph.ID().String(), document, nil, nil
		},
	}))
	stage := repo.OpenStage(DefaultTriplexMode)
	stage.CreateNamedGraph(typed)
	stage.CreateNamedGraph(IRI("urn:uuid:" + uuid.NewString()))
	_, _, err = stage.Commit(context.Background(), "two document types", DefaultBranch)
	require.NoError(t, err)

	report, err := repo.CheckIntegrity(context.Background(), RepositoryIntegrityOptions{Level: RepositoryIntegrityFull})
	require.NoError(t, err)
	require.True(t, report.Valid, "%#v", report.Issues)
}
