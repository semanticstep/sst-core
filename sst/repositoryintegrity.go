// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/semanticstep/sst-core/bboltproto"
	"github.com/semanticstep/sst-core/sstauth"
	"github.com/blevesearch/bleve/v2"
	"github.com/google/uuid"
	"go.etcd.io/bbolt"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/oauth"
	"google.golang.org/grpc/status"
)

// RepositoryIntegrityLevel selects the scope of a Repository integrity check.
type RepositoryIntegrityLevel int

// Repository integrity codes classify violations that an integrity check can
// record and continue past. Failures that prevent the check from completing,
// such as cancellation or failure to open the BBolt database, are returned as
// errors instead of being represented by these codes.
const (
	// RepositoryIntegrityCore checks BBolt and the SST content-addressed history model.
	RepositoryIntegrityCore RepositoryIntegrityLevel = iota
	// RepositoryIntegrityFull additionally checks Bleve and the Document Vault.
	RepositoryIntegrityFull
)

// RepositoryIntegrityOptions controls a Repository integrity check.
type RepositoryIntegrityOptions struct {
	Level RepositoryIntegrityLevel
	// MaxIssues limits reported issues. Zero means no limit. Checking continues
	// after the limit is reached so counters and Valid remain accurate.
	MaxIssues int
}

// RepositoryIntegrityIssue describes one detected integrity violation.
type RepositoryIntegrityIssue struct {
	// Code identifies the violation category. Its value is one of the
	// RepositoryIntegrityCode constants.
	Code string
	// Bucket identifies the BBolt bucket or Repository storage component in
	// which the violation was detected. It is empty when no single component
	// applies.
	Bucket string
	// Key identifies the affected entry within Bucket. Depending on the Code,
	// it is a Hash, UUID, document ID, or file path. It can be empty for an
	// issue that applies to the complete Bucket.
	Key string
	// Message contains human-readable details specific to this occurrence.
	// Callers should use Code, rather than parsing Message, for classification.
	Message string
}

// RepositoryIntegrityReport is the result of a completed integrity check.
type RepositoryIntegrityReport struct {
	// Valid reports whether the check found no integrity violations. It remains
	// accurate when [RepositoryIntegrityOptions.MaxIssues] limits Issues because
	// checking continues after that limit is reached.
	Valid bool
	// Issues contains the reported integrity violations. Its length may be limited
	// by [RepositoryIntegrityOptions.MaxIssues], so an invalid report can contain
	// fewer issues than were detected.
	Issues []RepositoryIntegrityIssue
	// NamedGraphRevisions is the number of NamedGraphRevision entries inspected.
	// The count includes malformed or otherwise invalid entries.
	NamedGraphRevisions int
	// DatasetRevisions is the number of DatasetRevision entries inspected. The
	// count includes malformed or otherwise invalid entries.
	DatasetRevisions int
	// Commits is the number of Commit entries inspected. The count includes
	// malformed or otherwise invalid entries.
	Commits int
	// Datasets is the number of Dataset entries inspected. The count includes
	// malformed or otherwise invalid entries.
	Datasets int
	// Documents is the number of Document metadata entries inspected during a
	// [RepositoryIntegrityFull] check. It is zero for [RepositoryIntegrityCore].
	// The count includes malformed or otherwise invalid entries.
	Documents int
}

const (
	// RepositoryIntegrityCodeBBolt reports a structural inconsistency detected
	// by BBolt's transaction-level integrity checker.
	RepositoryIntegrityCodeBBolt = "BBOLT_INTEGRITY"
	// RepositoryIntegrityCodeMissingBucket reports that some, but not all, of
	// the four SST core buckets exist. A Repository with none of them is a valid
	// empty Repository because core buckets are created lazily.
	RepositoryIntegrityCodeMissingBucket = "MISSING_BUCKET"
	// RepositoryIntegrityCodeInvalidKey reports an entry whose key length,
	// encoding, or bucket/value shape does not match the BBolt schema.
	RepositoryIntegrityCodeInvalidKey = "INVALID_KEY"
	// RepositoryIntegrityCodeInvalidValue reports a DatasetRevision or Commit
	// value whose length, encoding, required fields, or entry type is invalid.
	RepositoryIntegrityCodeInvalidValue = "INVALID_VALUE"
	// RepositoryIntegrityCodeNGRHashMismatch reports that NamedGraphRevision
	// bytes do not hash to the Hash used as their BBolt key.
	RepositoryIntegrityCodeNGRHashMismatch = "NGR_HASH_MISMATCH"
	// RepositoryIntegrityCodeNGRInvalidContent reports that NamedGraphRevision
	// bytes cannot be decoded as valid SST content.
	RepositoryIntegrityCodeNGRInvalidContent = "NGR_INVALID_CONTENT"
	// RepositoryIntegrityCodeNGROrphan reports a NamedGraphRevision that cannot
	// be reached from any Commit through DatasetRevisions.
	RepositoryIntegrityCodeNGROrphan = "NGR_ORPHAN"
	// RepositoryIntegrityCodeDSRMissingReference reports a missing
	// DatasetRevision or NamedGraphRevision referenced by a DatasetRevision.
	RepositoryIntegrityCodeDSRMissingReference = "DSR_MISSING_REFERENCE"
	// RepositoryIntegrityCodeDSRImportCycle reports a cycle in the direct-import
	// graph of DatasetRevisions.
	RepositoryIntegrityCodeDSRImportCycle = "DSR_IMPORT_CYCLE"
	// RepositoryIntegrityCodeDSRFlatImportMismatch reports that the stored flat
	// NamedGraphRevision import index differs from the transitive closure of the
	// DatasetRevision's direct imports, or resolves one NamedGraph to conflicting
	// revisions.
	RepositoryIntegrityCodeDSRFlatImportMismatch = "DSR_FLAT_IMPORT_MISMATCH"
	// RepositoryIntegrityCodeDSRHashMismatch reports that the default and
	// imported NamedGraphRevision references do not hash to the Hash used as the
	// DatasetRevision bucket key.
	RepositoryIntegrityCodeDSRHashMismatch = "DSR_HASH_MISMATCH"
	// RepositoryIntegrityCodeDSROrphan reports a DatasetRevision that cannot
	// be reached from any Commit.
	RepositoryIntegrityCodeDSROrphan = "DSR_ORPHAN"
	// RepositoryIntegrityCodeCommitMissingReference reports that a Commit refers
	// to a missing DatasetRevision, parent Commit, or imported Dataset checkout
	// Commit, or that the referenced Commit does not contain the expected Dataset.
	RepositoryIntegrityCodeCommitMissingReference = "COMMIT_MISSING_REFERENCE"
	// RepositoryIntegrityCodeCommitHashMismatch reports that the canonical Commit
	// fields do not hash to the Hash used as the Commit bucket key.
	RepositoryIntegrityCodeCommitHashMismatch = "COMMIT_HASH_MISMATCH"
	// RepositoryIntegrityCodeBranchInvalidReference reports an invalid Branch or
	// unnamed Commit reference, including an empty Branch name, malformed Commit
	// Hash, missing Commit, wrong Dataset, or missing DatasetRevision.
	RepositoryIntegrityCodeBranchInvalidReference = "BRANCH_INVALID_REFERENCE"
	// RepositoryIntegrityCodeDatasetIRIMismatch reports that the stored Dataset
	// IRI does not produce the Dataset UUID through SST's deterministic mapping.
	RepositoryIntegrityCodeDatasetIRIMismatch = "DATASET_IRI_MISMATCH"
	// RepositoryIntegrityCodeBleveOpen reports that the Bleve index path cannot
	// be inspected or that the index cannot be opened.
	RepositoryIntegrityCodeBleveOpen = "BLEVE_OPEN"
	// RepositoryIntegrityCodeBleveRead reports a failure while counting,
	// searching, or validating documents in an opened Bleve index.
	RepositoryIntegrityCodeBleveRead = "BLEVE_READ"
	// RepositoryIntegrityCodeBleveUnhealthy reports a failed asynchronous index update.
	RepositoryIntegrityCodeBleveUnhealthy = "BLEVE_UNHEALTHY"
	// RepositoryIntegrityCodeBleveMissingDocument reports that a Dataset with a
	// master Branch has no corresponding Bleve document.
	RepositoryIntegrityCodeBleveMissingDocument = "BLEVE_MISSING_DOCUMENT"
	// RepositoryIntegrityCodeBleveOrphanDocument reports that a Bleve document
	// has no corresponding Dataset with a master Branch.
	RepositoryIntegrityCodeBleveOrphanDocument = "BLEVE_ORPHAN_DOCUMENT"
	// RepositoryIntegrityCodeBleveCommitMismatch reports that a Bleve document
	// produced by defaultderive does not reference its Dataset's master Commit.
	RepositoryIntegrityCodeBleveCommitMismatch = "BLEVE_COMMIT_MISMATCH"
	// RepositoryIntegrityCodeDocumentInvalidMetadata reports malformed Document
	// metadata, including an invalid Hash, missing required field, invalid
	// timestamp, or an unexpected BBolt entry shape.
	RepositoryIntegrityCodeDocumentInvalidMetadata = "DOCUMENT_INVALID_METADATA"
	// RepositoryIntegrityCodeDocumentRead reports an I/O failure while inspecting
	// the Document Vault or reading Document content.
	RepositoryIntegrityCodeDocumentRead = "DOCUMENT_READ"
	// RepositoryIntegrityCodeDocumentMissingFile reports Document metadata whose
	// content file is absent from the Document Vault.
	RepositoryIntegrityCodeDocumentMissingFile = "DOCUMENT_MISSING_FILE"
	// RepositoryIntegrityCodeDocumentHashMismatch reports Document content that
	// does not hash to the Hash recorded by its metadata and vault path.
	RepositoryIntegrityCodeDocumentHashMismatch = "DOCUMENT_HASH_MISMATCH"
	// RepositoryIntegrityCodeDocumentOrphanFile reports a file in the Document
	// Vault for which no Document metadata entry exists.
	RepositoryIntegrityCodeDocumentOrphanFile = "DOCUMENT_ORPHAN_FILE"
)

type integrityCollector struct {
	report    RepositoryIntegrityReport
	maxIssues int
	invalid   bool
}

func (c *integrityCollector) add(code, bucket, key, message string) {
	c.invalid = true
	if c.maxIssues == 0 || len(c.report.Issues) < c.maxIssues {
		c.report.Issues = append(c.report.Issues, RepositoryIntegrityIssue{
			Code: code, Bucket: bucket, Key: key, Message: message,
		})
	}
}

func (c *integrityCollector) finish() RepositoryIntegrityReport {
	c.report.Valid = !c.invalid
	return c.report
}

// CheckLocalRepository performs an offline, read-only integrity check of a Local Full Repository.
func CheckLocalRepository(
	ctx context.Context,
	repoDir string,
	options RepositoryIntegrityOptions,
) (RepositoryIntegrityReport, error) {
	if options.MaxIssues < 0 {
		return RepositoryIntegrityReport{}, wrapError(fmt.Errorf("MaxIssues must not be negative"))
	}
	if options.Level != RepositoryIntegrityCore && options.Level != RepositoryIntegrityFull {
		return RepositoryIntegrityReport{}, wrapError(ErrNotSupported)
	}
	path := filepath.Join(repoDir, bboltName)
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return RepositoryIntegrityReport{}, wrapError(ErrRepositoryDoesNotExist)
		}
		return RepositoryIntegrityReport{}, wrapError(err)
	}
	db, err := bbolt.Open(path, 0o444, &bbolt.Options{ReadOnly: true, FreelistType: bbolt.FreelistMapType})
	if err != nil {
		return RepositoryIntegrityReport{}, wrapError(err)
	}
	defer db.Close()
	return checkLocalFullRepositoryIntegrity(ctx, db, repoDir, nil, options)
}

func (r *localFullRepository) CheckIntegrity(
	ctx context.Context,
	options RepositoryIntegrityOptions,
) (RepositoryIntegrityReport, error) {
	if options.Level == RepositoryIntegrityFull {
		FlushBleveIndex(r)
	}
	if err := r.enter(); err != nil {
		return RepositoryIntegrityReport{}, wrapError(err)
	}
	defer r.leave()
	if options.Level != RepositoryIntegrityCore && options.Level != RepositoryIntegrityFull {
		return RepositoryIntegrityReport{}, wrapError(ErrNotSupported)
	}
	if options.MaxIssues < 0 {
		return RepositoryIntegrityReport{}, wrapError(fmt.Errorf("MaxIssues must not be negative"))
	}
	return checkLocalFullRepositoryIntegrity(ctx, r.db, r.config.repositoryDir, r.bleveIndex, options)
}

func (r *localBasicRepository) CheckIntegrity(
	context.Context,
	RepositoryIntegrityOptions,
) (RepositoryIntegrityReport, error) {
	return RepositoryIntegrityReport{}, wrapError(ErrNotSupported)
}

func (r *localFlatRepository) CheckIntegrity(
	context.Context,
	RepositoryIntegrityOptions,
) (RepositoryIntegrityReport, error) {
	return RepositoryIntegrityReport{}, wrapError(ErrNotSupported)
}

func (r *localFlatFileSystemRepository) CheckIntegrity(
	context.Context,
	RepositoryIntegrityOptions,
) (RepositoryIntegrityReport, error) {
	return RepositoryIntegrityReport{}, wrapError(ErrNotSupported)
}

func (r *remoteRepository) CheckIntegrity(
	ctx context.Context,
	options RepositoryIntegrityOptions,
) (RepositoryIntegrityReport, error) {
	if err := r.enter(); err != nil {
		return RepositoryIntegrityReport{}, wrapError(err)
	}
	defer r.leave()
	if options.MaxIssues < 0 {
		return RepositoryIntegrityReport{}, wrapError(fmt.Errorf("MaxIssues must not be negative"))
	}
	if options.MaxIssues > int(^uint32(0)>>1) {
		return RepositoryIntegrityReport{}, wrapError(fmt.Errorf("MaxIssues is too large for a remote request"))
	}

	var opts []grpc.CallOption
	if provider, ok := sstauth.AuthProviderFromContext(ctx).(sstauth.Provider); ok {
		token, err := provider.Oauth2Token()
		if err != nil {
			return RepositoryIntegrityReport{}, wrapError(fmt.Errorf("failed to get oauth token: %w", err))
		}
		opts = append(opts, grpc.PerRPCCredentials(oauth.NewOauthAccess(token)))
	}
	stream, err := r.dsClient.CheckIntegrity(ctx, &bboltproto.CheckIntegrityRequest{
		RepoName:  r.repoName,
		Level:     int32(options.Level),
		MaxIssues: int32(options.MaxIssues),
	}, opts...)
	if err != nil {
		return RepositoryIntegrityReport{}, wrapRemoteIntegrityError(err)
	}

	var report RepositoryIntegrityReport
	gotSummary := false
	for {
		event, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			if !gotSummary {
				return RepositoryIntegrityReport{}, wrapError(fmt.Errorf("integrity response ended without a summary"))
			}
			return report, nil
		}
		if err != nil {
			return RepositoryIntegrityReport{}, wrapRemoteIntegrityError(err)
		}
		if issue := event.GetIssue(); issue != nil {
			if gotSummary {
				return RepositoryIntegrityReport{}, wrapError(fmt.Errorf("integrity response contains an issue after its summary"))
			}
			report.Issues = append(report.Issues, RepositoryIntegrityIssue{
				Code: issue.Code, Bucket: issue.Bucket, Key: issue.Key, Message: issue.Message,
			})
			continue
		}
		summary := event.GetSummary()
		if summary == nil || gotSummary {
			return RepositoryIntegrityReport{}, wrapError(fmt.Errorf("invalid integrity response event"))
		}
		counts, err := remoteIntegrityCounts(summary)
		if err != nil {
			return RepositoryIntegrityReport{}, err
		}
		report.Valid = summary.Valid
		report.NamedGraphRevisions = counts[0]
		report.DatasetRevisions = counts[1]
		report.Commits = counts[2]
		report.Datasets = counts[3]
		report.Documents = counts[4]
		gotSummary = true
	}
}

func wrapRemoteIntegrityError(err error) error {
	if status.Code(err) == codes.Unimplemented {
		return wrapError(ErrNotSupported)
	}
	return wrapError(err)
}

func remoteIntegrityCounts(summary *bboltproto.RepositoryIntegritySummary) ([5]int, error) {
	values := [...]int64{
		summary.NamedGraphRevisions,
		summary.DatasetRevisions,
		summary.Commits,
		summary.Datasets,
		summary.Documents,
	}
	var result [5]int
	maxInt := uint64(^uint(0) >> 1)
	for index, value := range values {
		if value < 0 || uint64(value) > maxInt {
			return [5]int{}, wrapError(fmt.Errorf("invalid integrity summary count %d", value))
		}
		result[index] = int(value)
	}
	return result, nil
}

func checkLocalFullRepositoryIntegrity(
	ctx context.Context,
	db *bbolt.DB,
	repositoryDir string,
	openBleve bleve.Index,
	options RepositoryIntegrityOptions,
) (RepositoryIntegrityReport, error) {
	collector := &integrityCollector{maxIssues: options.MaxIssues}
	err := db.View(func(tx *bbolt.Tx) error {
		for checkErr := range tx.Check() {
			collector.add(RepositoryIntegrityCodeBBolt, "", "", checkErr.Error())
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return checkSSTBuckets(ctx, tx, collector)
	})
	if err != nil {
		return RepositoryIntegrityReport{}, wrapError(err)
	}
	if options.Level == RepositoryIntegrityFull {
		if err := checkDocuments(ctx, db, repositoryDir, collector); err != nil {
			return RepositoryIntegrityReport{}, wrapError(err)
		}
		if err := checkBleve(ctx, db, repositoryDir, openBleve, collector); err != nil {
			return RepositoryIntegrityReport{}, wrapError(err)
		}
	}
	return collector.finish(), nil
}

func checkDocuments(ctx context.Context, db *bbolt.DB, repositoryDir string, collector *integrityCollector) error {
	vaultDir := filepath.Join(repositoryDir, VaultDirName)
	expectedFiles := make(map[string]string)
	err := db.View(func(tx *bbolt.Tx) error {
		root := tx.Bucket([]byte(documentInfoBucket))
		if root == nil {
			return nil
		}
		return root.ForEach(func(key, value []byte) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			collector.report.Documents++
			keyText := string(key)
			sub := root.Bucket(key)
			if value != nil || sub == nil {
				collector.add(RepositoryIntegrityCodeDocumentInvalidMetadata, documentInfoBucket, keyText,
					"expected document metadata to be stored as a sub-bucket")
				return nil
			}
			hash, hashErr := StringToHash(keyText)
			if hashErr != nil {
				collector.add(RepositoryIntegrityCodeDocumentInvalidMetadata, documentInfoBucket, keyText,
					fmt.Sprintf("invalid document Hash: %v", hashErr))
				return nil
			}
			mimeType := sub.Get([]byte("mime_type"))
			author := sub.Get([]byte("author"))
			timestamp := sub.Get([]byte("timestamp"))
			if len(mimeType) == 0 || len(author) == 0 || len(timestamp) == 0 {
				collector.add(RepositoryIntegrityCodeDocumentInvalidMetadata, documentInfoBucket, keyText,
					"mime_type, author, and timestamp are required")
			} else if _, parseErr := time.Parse(time.RFC3339, string(timestamp)); parseErr != nil {
				collector.add(RepositoryIntegrityCodeDocumentInvalidMetadata, documentInfoBucket, keyText,
					fmt.Sprintf("invalid timestamp: %v", parseErr))
			}
			path := vaultPath(vaultDir, hash)
			expectedFiles[filepath.Clean(path)] = keyText
			file, openErr := os.Open(path)
			if openErr != nil {
				code := RepositoryIntegrityCodeDocumentRead
				if errors.Is(openErr, os.ErrNotExist) {
					code = RepositoryIntegrityCodeDocumentMissingFile
				}
				collector.add(code, documentInfoBucket, keyText, openErr.Error())
				return nil
			}
			hasher := sha256.New()
			_, copyErr := io.Copy(hasher, file)
			closeErr := file.Close()
			if copyErr != nil || closeErr != nil {
				collector.add(RepositoryIntegrityCodeDocumentRead, documentInfoBucket, keyText,
					fmt.Sprintf("cannot read document content: %v", errors.Join(copyErr, closeErr)))
				return nil
			}
			if !bytes.Equal(hasher.Sum(nil), hash[:]) {
				collector.add(RepositoryIntegrityCodeDocumentHashMismatch, documentInfoBucket, keyText,
					fmt.Sprintf("content hashes to %s", BytesToHash(hasher.Sum(nil))))
			}
			return nil
		})
	})
	if err != nil {
		return err
	}
	if _, err := os.Stat(vaultDir); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		collector.add(RepositoryIntegrityCodeDocumentRead, VaultDirName, "", err.Error())
		return nil
	}
	return filepath.WalkDir(vaultDir, func(path string, entry fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			collector.add(RepositoryIntegrityCodeDocumentRead, VaultDirName, path, walkErr.Error())
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		if _, exists := expectedFiles[filepath.Clean(path)]; !exists {
			collector.add(RepositoryIntegrityCodeDocumentOrphanFile, VaultDirName, path,
				"file has no document_info metadata")
		}
		return nil
	})
}

func checkBleve(
	ctx context.Context,
	db *bbolt.DB,
	repositoryDir string,
	openIndex bleve.Index,
	collector *integrityCollector,
) error {
	indexPath := filepath.Join(repositoryDir, indexBleveDir)
	if _, err := os.Stat(indexPath); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		collector.add(RepositoryIntegrityCodeBleveOpen, indexBleveDir, "", err.Error())
		return nil
	}
	index := openIndex
	if healthIndex, ok := index.(*healthAwareIndex); ok {
		if health := healthIndex.currentHealth(); !health.healthy {
			collector.add(RepositoryIntegrityCodeBleveUnhealthy, indexBleveDir, "",
				fmt.Sprintf("asynchronous index update failed: %v", health.lastError))
		}
		// Inspect the stored documents even when the health wrapper reports a
		// previous failure, so the same check can identify the actual mismatch.
		index = healthIndex.inner
	}
	closeIndex := false
	if index == nil {
		var err error
		index, err = bleve.Open(indexPath)
		if err != nil {
			collector.add(RepositoryIntegrityCodeBleveOpen, indexBleveDir, "", err.Error())
			return nil
		}
		closeIndex = true
	}
	if closeIndex {
		defer index.Close()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := index.DocCount(); err != nil {
		collector.add(RepositoryIntegrityCodeBleveRead, indexBleveDir, "", fmt.Sprintf("cannot read document count: %v", err))
		return nil
	}
	expected, err := expectedBleveDocuments(ctx, db)
	if err != nil {
		return err
	}
	actual, err := searchIDs(ctx, index, bleve.NewMatchAllQuery())
	if err != nil {
		collector.add(RepositoryIntegrityCodeBleveRead, indexBleveDir, "", fmt.Sprintf("MatchAll query failed: %v", err))
		return nil
	}
	for id := range actual {
		if _, exists := expected[id]; !exists {
			collector.add(RepositoryIntegrityCodeBleveOrphanDocument, indexBleveDir, id,
				"Bleve document has no Dataset with a master Branch")
		}
	}

	// As in repairIndex, Commits are checked only when the index holds commitHash at all.
	current, err := documentsAtCommit(ctx, index, expected)
	if err != nil {
		collector.add(RepositoryIntegrityCodeBleveRead, indexBleveDir, "",
			fmt.Sprintf("cannot validate master Commits: %v", err))
	}
	checkCommitHash := current != nil
	for id, commit := range expected {
		if _, exists := actual[id]; !exists {
			collector.add(RepositoryIntegrityCodeBleveMissingDocument, indexBleveDir, id,
				"Dataset has a master Branch but no Bleve document")
			continue
		}
		if _, ok := current[id]; checkCommitHash && !ok {
			collector.add(RepositoryIntegrityCodeBleveCommitMismatch, indexBleveDir, id,
				fmt.Sprintf("document does not reference master Commit %s", commit))
		}
	}
	return ctx.Err()
}

func expectedBleveDocuments(ctx context.Context, db *bbolt.DB) (map[string]string, error) {
	expected := make(map[string]string)
	err := db.View(func(tx *bbolt.Tx) error {
		datasets := tx.Bucket(keyDatasets)
		if datasets == nil {
			return nil
		}
		return datasets.ForEach(func(key, value []byte) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if value != nil || len(key) != len(uuid.UUID{}) {
				return nil
			}
			dataset := datasets.Bucket(key)
			commitBytes := getBranchCommitRef(dataset, DefaultBranch)
			if len(commitBytes) != len(Hash{}) {
				return nil
			}
			id, err := uuid.FromBytes(key)
			if err != nil {
				return nil
			}
			expected[id.String()] = BytesToHash(commitBytes).String()
			return nil
		})
	})
	return expected, err
}

func checkSSTBuckets(ctx context.Context, tx *bbolt.Tx, collector *integrityCollector) error {
	// Core buckets are created lazily. A newly created Local Full Repository
	// contains only its log and is a valid empty Repository.
	ngr := tx.Bucket(keyNamedGraphRevisions)
	dsr := tx.Bucket(keyDatasetRevisions)
	commits := tx.Bucket(keyCommits)
	datasets := tx.Bucket(keyDatasets)
	coreBuckets := []struct {
		name   []byte
		bucket *bbolt.Bucket
	}{
		{keyNamedGraphRevisions, ngr},
		{keyDatasetRevisions, dsr},
		{keyCommits, commits},
		{keyDatasets, datasets},
	}
	var present int
	for _, core := range coreBuckets {
		if core.bucket != nil {
			present++
		}
	}
	if present != 0 && present != len(coreBuckets) {
		for _, core := range coreBuckets {
			if core.bucket == nil {
				collector.add(RepositoryIntegrityCodeMissingBucket, string(core.name), "", "required core bucket is missing")
			}
		}
	}
	if err := checkNamedGraphRevisions(ctx, ngr, collector); err != nil {
		return err
	}
	if err := checkDatasetRevisions(ctx, ngr, dsr, collector); err != nil {
		return err
	}
	if err := checkCommits(ctx, dsr, commits, collector); err != nil {
		return err
	}
	if err := checkDatasetReferences(ctx, dsr, commits, datasets, collector); err != nil {
		return err
	}
	return checkOrphanRevisions(ctx, ngr, dsr, commits, collector)
}

func checkOrphanRevisions(ctx context.Context, ngr, dsr, commits *bbolt.Bucket, collector *integrityCollector) error {
	reachableNGR := make(map[string]struct{})
	reachableDSR := make(map[string]struct{})
	var visitDSR func([]byte) error
	visitDSR = func(hash []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(hash) != len(Hash{}) || dsr == nil {
			return nil
		}
		key := string(hash)
		if _, seen := reachableDSR[key]; seen {
			return nil
		}
		bucket := dsr.Bucket(hash)
		if bucket == nil {
			return nil
		}
		reachableDSR[key] = struct{}{}
		return bucket.ForEach(func(entryKey, entryValue []byte) error {
			if len(entryValue) != len(Hash{}) || len(entryKey) == 0 {
				return nil
			}
			switch {
			case len(entryKey) == 1 && entryKey[0] == dsPrefix:
				reachableNGR[string(entryValue)] = struct{}{}
			case len(entryKey) == len(uuid.UUID{})+1 && entryKey[0] == ngPrefix:
				reachableNGR[string(entryValue)] = struct{}{}
			case len(entryKey) == len(uuid.UUID{})+1 && entryKey[0] == dsPrefix:
				return visitDSR(entryValue)
			}
			return nil
		})
	}
	if commits != nil {
		if err := commits.ForEach(func(key, value []byte) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if value != nil || len(key) != len(Hash{}) {
				return nil
			}
			return commits.Bucket(key).ForEach(func(entryKey, entryValue []byte) error {
				if len(entryKey) == len(uuid.UUID{})+1 && entryKey[0] == commitDsPrefix && len(entryValue) >= len(Hash{}) {
					return visitDSR(entryValue[:len(Hash{})])
				}
				return nil
			})
		}); err != nil {
			return err
		}
	}
	if ngr != nil {
		if err := ngr.ForEach(func(key, _ []byte) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if len(key) == len(Hash{}) {
				if _, found := reachableNGR[string(key)]; !found {
					collector.add(RepositoryIntegrityCodeNGROrphan, string(keyNamedGraphRevisions), BytesToHash(key).String(),
						"NamedGraphRevision is not reachable from any Commit")
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	if dsr != nil {
		return dsr.ForEach(func(key, value []byte) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if len(key) == len(Hash{}) && value == nil {
				if _, found := reachableDSR[string(key)]; !found {
					collector.add(RepositoryIntegrityCodeDSROrphan, string(keyDatasetRevisions), BytesToHash(key).String(),
						"DatasetRevision is not reachable from any Commit")
				}
			}
			return nil
		})
	}
	return nil
}

func checkNamedGraphRevisions(ctx context.Context, bucket *bbolt.Bucket, collector *integrityCollector) error {
	if bucket == nil {
		return nil
	}
	return bucket.ForEach(func(k, v []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		collector.report.NamedGraphRevisions++
		key := BytesToHash(k).String()
		if len(k) != len(Hash{}) || v == nil {
			collector.add(RepositoryIntegrityCodeInvalidKey, string(keyNamedGraphRevisions), key, "expected a 32-byte key with a value")
			return nil
		}
		actual := sha256.Sum256(v)
		if !bytes.Equal(k, actual[:]) {
			collector.add(RepositoryIntegrityCodeNGRHashMismatch, string(keyNamedGraphRevisions), key,
				fmt.Sprintf("content hashes to %s", Hash(actual)))
		}
		if err := validateNamedGraphRevisionContent(v); err != nil {
			collector.add(RepositoryIntegrityCodeNGRInvalidContent, string(keyNamedGraphRevisions), key, err.Error())
		}
		return nil
	})
}

func validateNamedGraphRevisionContent(content []byte) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("invalid SST content: %v", recovered)
		}
	}()
	reader := byteFileReader{byteReader: bytes.NewReader(content)}
	_, err = SstRead(bufio.NewReader(reader), DefaultTriplexMode)
	return err
}

type dsrCheckResult struct {
	defaultNGR Hash
	allImports map[uuid.UUID]Hash
}

func checkDatasetRevisions(
	ctx context.Context,
	ngr, top *bbolt.Bucket,
	collector *integrityCollector,
) error {
	if top == nil {
		return nil
	}
	states := make(map[Hash]byte)
	cache := make(map[Hash]dsrCheckResult)
	var check func(Hash) dsrCheckResult
	check = func(hash Hash) dsrCheckResult {
		if states[hash] == 1 {
			collector.add(RepositoryIntegrityCodeDSRImportCycle, string(keyDatasetRevisions), hash.String(), "direct import cycle detected")
			return dsrCheckResult{allImports: map[uuid.UUID]Hash{}}
		}
		if states[hash] == 2 {
			return cache[hash]
		}
		states[hash] = 1
		result := dsrCheckResult{allImports: make(map[uuid.UUID]Hash)}
		bucket := top.Bucket(hash[:])
		if bucket == nil {
			collector.add(RepositoryIntegrityCodeDSRMissingReference, string(keyDatasetRevisions), hash.String(), "DatasetRevision bucket is missing")
			states[hash] = 2
			cache[hash] = result
			return result
		}
		defaultBytes := bucket.Get([]byte{dsPrefix})
		if len(defaultBytes) != len(Hash{}) {
			collector.add(RepositoryIntegrityCodeInvalidValue, string(keyDatasetRevisions), hash.String(), errDatasetRevisionDefault.Error())
		} else {
			result.defaultNGR = BytesToHash(defaultBytes)
			if result.defaultNGR != emptyHash && (ngr == nil || ngr.Get(defaultBytes) == nil) {
				collector.add(RepositoryIntegrityCodeDSRMissingReference, string(keyDatasetRevisions), hash.String(),
					fmt.Sprintf("default NamedGraphRevision %s is missing", result.defaultNGR))
			}
		}
		record := newDatasetRevisionRecord()
		_ = bucket.ForEach(func(k, v []byte) error {
			if !record.add(k, v) {
				collector.add(RepositoryIntegrityCodeInvalidValue, string(keyDatasetRevisions), hash.String(),
					fmt.Sprintf("invalid DatasetRevision entry %x", k))
			}
			return nil
		})
		direct, storedFlat := record.direct, record.flat
		ids := make([]uuid.UUID, 0, len(direct))
		for id := range direct {
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool { return bytes.Compare(ids[i][:], ids[j][:]) < 0 })
		for _, id := range ids {
			imported := check(direct[id])
			if imported.defaultNGR != zeroHash {
				result.allImports[id] = imported.defaultNGR
			}
			for nestedID, nestedNGR := range imported.allImports {
				if previous, exists := result.allImports[nestedID]; exists && previous != nestedNGR {
					collector.add(RepositoryIntegrityCodeDSRFlatImportMismatch, string(keyDatasetRevisions), hash.String(),
						fmt.Sprintf("NamedGraph %s resolves to multiple revisions", nestedID))
				}
				result.allImports[nestedID] = nestedNGR
			}
		}
		if !equalUUIDHashMaps(result.allImports, storedFlat) {
			collector.add(RepositoryIntegrityCodeDSRFlatImportMismatch, string(keyDatasetRevisions), hash.String(),
				"flattened NamedGraphRevision index does not match direct imports")
		}
		for id, ngrHash := range storedFlat {
			if ngrHash != emptyHash && (ngr == nil || ngr.Get(ngrHash[:]) == nil) {
				collector.add(RepositoryIntegrityCodeDSRMissingReference, string(keyDatasetRevisions), hash.String(),
					fmt.Sprintf("NamedGraphRevision %s for %s is missing", ngrHash, id))
			}
		}
		actual := computeDatasetRevisionHash(result.defaultNGR, storedFlat)
		if actual != hash {
			collector.add(RepositoryIntegrityCodeDSRHashMismatch, string(keyDatasetRevisions), hash.String(),
				fmt.Sprintf("content hashes to %s", actual))
		}
		states[hash] = 2
		cache[hash] = result
		return result
	}
	return top.ForEach(func(k, v []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		collector.report.DatasetRevisions++
		if len(k) != len(Hash{}) || v != nil {
			collector.add(RepositoryIntegrityCodeInvalidKey, string(keyDatasetRevisions), fmt.Sprintf("%x", k),
				"expected a 32-byte sub-bucket key")
			return nil
		}
		check(BytesToHash(k))
		return nil
	})
}

func equalUUIDHashMaps(a, b map[uuid.UUID]Hash) bool {
	if len(a) != len(b) {
		return false
	}
	for id, hash := range a {
		if b[id] != hash {
			return false
		}
	}
	return true
}

type commitHashDataset struct {
	id       uuid.UUID
	revision Hash
	parents  []Hash
}

type commitHashContext struct {
	id      uuid.UUID
	commits []Hash
}

func computeCommitHash(
	datasets []commitHashDataset,
	contexts []commitHashContext,
	author string,
	unixTime int64,
	message string,
) Hash {
	sort.Slice(datasets, func(i, j int) bool { return bytes.Compare(datasets[i].id[:], datasets[j].id[:]) < 0 })
	sort.Slice(contexts, func(i, j int) bool { return bytes.Compare(contexts[i].id[:], contexts[j].id[:]) < 0 })
	hasher := sha256.New()
	buf := make([]byte, 10)
	for i := range datasets {
		dataset := &datasets[i]
		sort.Slice(dataset.parents, func(i, j int) bool { return bytes.Compare(dataset.parents[i][:], dataset.parents[j][:]) < 0 })
		hasher.Write(buf[:binary.PutUvarint(buf, uint64(len(dataset.id)))])
		hasher.Write(dataset.id[:])
		hasher.Write(buf[:binary.PutUvarint(buf, uint64(len(dataset.revision)))])
		hasher.Write(dataset.revision[:])
		hasher.Write(buf[:binary.PutUvarint(buf, uint64(len(dataset.parents)))])
		for _, parent := range dataset.parents {
			hasher.Write(buf[:binary.PutUvarint(buf, uint64(len(parent)))])
			hasher.Write(parent[:])
		}
	}
	for i := range contexts {
		context := &contexts[i]
		sort.Slice(context.commits, func(i, j int) bool { return bytes.Compare(context.commits[i][:], context.commits[j][:]) < 0 })
		key := iDToPrefixedKey(context.id, commitImportedNGPrefix)
		hasher.Write(buf[:binary.PutUvarint(buf, uint64(len(key)))])
		hasher.Write(key)
		hasher.Write(buf[:binary.PutUvarint(buf, uint64(len(context.commits)))])
		for _, commit := range context.commits {
			hasher.Write(commit[:])
		}
	}
	hasher.Write(buf[:binary.PutUvarint(buf, uint64(len(commitKeyAuthor)))])
	hasher.Write(commitKeyAuthor)
	hasher.Write(buf[:binary.PutUvarint(buf, uint64(len(author)+8))])
	hasher.Write([]byte(author))
	binary.BigEndian.PutUint64(buf, uint64(unixTime))
	hasher.Write(buf[:8])
	hasher.Write(buf[:binary.PutUvarint(buf, uint64(len(commitKeyMessage)))])
	hasher.Write(commitKeyMessage)
	hasher.Write(buf[:binary.PutUvarint(buf, uint64(len(message)))])
	hasher.Write([]byte(message))
	return BytesToHash(hasher.Sum(nil))
}

// commitKeyReason is an entry Commits made in 2024 carry, some instead of Datasets and a message.
var commitKeyReason = []byte("reason")

// commitRecord is a Commit's entries, decoded into what its hash covers.
type commitRecord struct {
	datasets []commitHashDataset
	contexts []commitHashContext
	author   []byte // The author's name, then the Commit time as 8 bytes.
	message  []byte
}

var (
	errCommitDatasetValue = errors.New("invalid committed Dataset value")
	errCommitContextValue = errors.New("invalid imported Commit context")
	errCommitIncomplete   = errors.New("Commit requires Dataset, author, timestamp, and message")
)

// add decodes one entry of the Commit; known is false for an entry no Commit holds.
func (r *commitRecord) add(k, v []byte) (known bool, _ error) {
	switch {
	case len(k) == len(uuid.UUID{})+1 && k[0] == commitDsPrefix:
		if len(v) < len(Hash{}) || len(v)%len(Hash{}) != 0 {
			return true, errCommitDatasetValue
		}
		dataset := commitHashDataset{id: uuid.UUID(k[1:]), revision: BytesToHash(v[:len(Hash{})])}
		for offset := len(Hash{}); offset < len(v); offset += len(Hash{}) {
			dataset.parents = append(dataset.parents, BytesToHash(v[offset:offset+len(Hash{})]))
		}
		r.datasets = append(r.datasets, dataset)
	case len(k) == len(uuid.UUID{})+1 && k[0] == commitImportedNGPrefix:
		if len(v) == 0 || len(v)%len(Hash{}) != 0 {
			return true, errCommitContextValue
		}
		r.contexts = append(r.contexts, commitHashContext{id: uuid.UUID(k[1:]), commits: decodeCommitHashes(v)})
	case bytes.Equal(k, commitKeyAuthor):
		r.author = v
	case bytes.Equal(k, commitKeyMessage):
		r.message = v
	case bytes.Equal(k, commitKeyReason):
	default:
		return false, nil
	}
	return true, nil
}

// complete fails for a Commit without Datasets, an author, a timestamp or a message, as every commit writes now.
func (r *commitRecord) complete() error {
	if len(r.datasets) == 0 || len(r.author) <= 8 || len(r.message) == 0 {
		return errCommitIncomplete
	}
	return nil
}

// hash is the Commit's key, which earlier commits also had with an empty author or message.
func (r *commitRecord) hash() (Hash, error) {
	if len(r.datasets) == 0 || len(r.author) < 8 {
		return Hash{}, errCommitIncomplete
	}
	author, unixTime := r.author[:len(r.author)-8], int64(binary.BigEndian.Uint64(r.author[len(r.author)-8:]))
	return computeCommitHash(r.datasets, r.contexts, string(author), unixTime, string(r.message)), nil
}

// datasetRevisionRecord is a DatasetRevision's entries.
type datasetRevisionRecord struct {
	defaultNGR []byte
	direct     map[uuid.UUID]Hash // Each directly imported Dataset's DatasetRevision.
	flat       map[uuid.UUID]Hash // Each imported NamedGraph's revision, direct or not.
}

var errDatasetRevisionDefault = errors.New("default NamedGraphRevision must be 32 bytes")

func newDatasetRevisionRecord() datasetRevisionRecord {
	return datasetRevisionRecord{direct: make(map[uuid.UUID]Hash), flat: make(map[uuid.UUID]Hash)}
}

// add decodes one entry of the DatasetRevision, reporting false for an entry no DatasetRevision holds.
func (r *datasetRevisionRecord) add(k, v []byte) bool {
	switch {
	case len(k) == 1 && k[0] == dsPrefix:
		r.defaultNGR = v
	case len(k) == len(uuid.UUID{})+1 && k[0] == dsPrefix && len(v) == len(Hash{}):
		r.direct[uuid.UUID(k[1:])] = BytesToHash(v)
	case len(k) == len(uuid.UUID{})+1 && k[0] == ngPrefix && len(v) == len(Hash{}):
		r.flat[uuid.UUID(k[1:])] = BytesToHash(v)
	default:
		return false
	}
	return true
}

// hash is the DatasetRevision's key, which its direct imports are not part of.
func (r *datasetRevisionRecord) hash() (Hash, error) {
	if len(r.defaultNGR) != len(Hash{}) {
		return Hash{}, errDatasetRevisionDefault
	}
	return computeDatasetRevisionHash(BytesToHash(r.defaultNGR), r.flat), nil
}

func checkCommits(ctx context.Context, dsr, commits *bbolt.Bucket, collector *integrityCollector) error {
	if commits == nil {
		return nil
	}
	return commits.ForEach(func(k, v []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		collector.report.Commits++
		if len(k) != len(Hash{}) || v != nil {
			collector.add(RepositoryIntegrityCodeInvalidKey, string(keyCommits), fmt.Sprintf("%x", k), "expected a 32-byte sub-bucket key")
			return nil
		}
		storedHash := BytesToHash(k)
		var record commitRecord
		validShape := true
		_ = commits.Bucket(k).ForEach(func(entryKey, entryValue []byte) error {
			known, err := record.add(entryKey, entryValue)
			switch {
			case err != nil:
				collector.add(RepositoryIntegrityCodeInvalidValue, string(keyCommits), storedHash.String(), err.Error())
				validShape = false
			case !known:
				collector.add(RepositoryIntegrityCodeInvalidValue, string(keyCommits), storedHash.String(),
					fmt.Sprintf("unknown Commit entry %x", entryKey))
			}
			return nil
		})
		for _, dataset := range record.datasets {
			if dsr == nil || dsr.Bucket(dataset.revision[:]) == nil {
				collector.add(RepositoryIntegrityCodeCommitMissingReference, string(keyCommits), storedHash.String(),
					fmt.Sprintf("DatasetRevision %s is missing", dataset.revision))
			}
			for _, parent := range dataset.parents {
				parentBucket := commits.Bucket(parent[:])
				if parentBucket == nil || parentBucket.Get(iDToPrefixedKey(dataset.id, commitDsPrefix)) == nil {
					collector.add(RepositoryIntegrityCodeCommitMissingReference, string(keyCommits), storedHash.String(),
						fmt.Sprintf("parent Commit %s does not contain Dataset %s", parent, dataset.id))
				}
			}
		}
		for _, contextEntry := range record.contexts {
			for _, contextCommit := range contextEntry.commits {
				contextBucket := commits.Bucket(contextCommit[:])
				if contextBucket == nil || contextBucket.Get(iDToPrefixedKey(contextEntry.id, commitDsPrefix)) == nil {
					collector.add(RepositoryIntegrityCodeCommitMissingReference, string(keyCommits), storedHash.String(),
						fmt.Sprintf("imported context Commit %s does not contain Dataset %s", contextCommit, contextEntry.id))
				}
			}
		}
		if err := record.complete(); err != nil {
			collector.add(RepositoryIntegrityCodeInvalidValue, string(keyCommits), storedHash.String(), err.Error())
		}
		if actual, err := record.hash(); err == nil && validShape && actual != storedHash {
			collector.add(RepositoryIntegrityCodeCommitHashMismatch, string(keyCommits), storedHash.String(),
				fmt.Sprintf("content hashes to %s", actual))
		}
		return nil
	})
}

func checkDatasetReferences(
	ctx context.Context,
	dsr, commits, datasets *bbolt.Bucket,
	collector *integrityCollector,
) error {
	if datasets == nil {
		return nil
	}
	return datasets.ForEach(func(k, v []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		collector.report.Datasets++
		if len(k) != len(uuid.UUID{}) || v != nil {
			collector.add(RepositoryIntegrityCodeInvalidKey, string(keyDatasets), fmt.Sprintf("%x", k), "expected a UUID sub-bucket key")
			return nil
		}
		datasetID := uuid.UUID(k)
		bucket := datasets.Bucket(k)
		_ = bucket.ForEach(func(refKey, refValue []byte) error {
			if len(refKey) == 1 && refKey[0] == dsIRIPrefix {
				expected, err := iriToUUID(IRI(string(refValue)))
				if err != nil {
					collector.add(RepositoryIntegrityCodeDatasetIRIMismatch, string(keyDatasets), datasetID.String(),
						fmt.Sprintf("invalid Dataset IRI %q: %v", refValue, err))
					return nil
				}
				if expected != datasetID {
					collector.add(RepositoryIntegrityCodeDatasetIRIMismatch, string(keyDatasets), datasetID.String(),
						fmt.Sprintf("IRI %q maps to %s", refValue, expected))
				}
				return nil
			}
			if len(refKey) == 0 || (refKey[0] != byte(refBranchPrefix) && refKey[0] != byte(refUnnamedCommitPrefix)) {
				return nil
			}
			if refKey[0] == byte(refBranchPrefix) && len(refKey) == 1 {
				collector.add(RepositoryIntegrityCodeBranchInvalidReference, string(keyDatasets), datasetID.String(), "Branch name is empty")
			}
			if len(refValue) != len(Hash{}) {
				collector.add(RepositoryIntegrityCodeBranchInvalidReference, string(keyDatasets), datasetID.String(), "reference value is not a Commit Hash")
				return nil
			}
			if refKey[0] == byte(refUnnamedCommitPrefix) &&
				(len(refKey) != len(Hash{})+1 || !bytes.Equal(refKey[1:], refValue)) {
				collector.add(RepositoryIntegrityCodeBranchInvalidReference, string(keyDatasets), datasetID.String(),
					"unnamed Commit reference key does not match its value")
			}
			commit := commits.Bucket(refValue)
			if commit == nil {
				reference := "Unnamed Commit reference"
				if refKey[0] == byte(refBranchPrefix) {
					reference = fmt.Sprintf("Branch %q", string(refKey[1:]))
				}
				collector.add(RepositoryIntegrityCodeBranchInvalidReference, string(keyDatasets), datasetID.String(),
					fmt.Sprintf("%s points to missing Commit %s", reference, BytesToHash(refValue)))
				return nil
			}
			entry := commit.Get(iDToPrefixedKey(datasetID, commitDsPrefix))
			if len(entry) < len(Hash{}) {
				collector.add(RepositoryIntegrityCodeBranchInvalidReference, string(keyDatasets), datasetID.String(),
					fmt.Sprintf("Commit %s does not contain this Dataset", BytesToHash(refValue)))
				return nil
			}
			if dsr == nil || dsr.Bucket(entry[:len(Hash{})]) == nil {
				collector.add(RepositoryIntegrityCodeBranchInvalidReference, string(keyDatasets), datasetID.String(), "referenced DatasetRevision is missing")
			}
			return nil
		})
		return nil
	})
}
