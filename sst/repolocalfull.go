// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/semanticstep/sst-core/bboltproto"
	"github.com/semanticstep/sst-core/sstauth"
	"github.com/blevesearch/bleve/v2"
	"github.com/google/uuid"
	fs "github.com/relab/wrfs"
	"go.etcd.io/bbolt"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/oauth"
)

type (
	hashT [sha256.Size]byte
	// upgradeRef interface{ UpgradeRef() CommitRef }.
)

var (
	errCommitAuthorNotAvailable   = errors.New("commit author not available")
	errDatasetRevisionMissing     = errors.New("dataset revision is missing")
	errBucketNotExist             = errors.New("bucket not exist")
	errUnknownValue               = errors.New("unknown value")
	errCommitHasNoDatasetRevision = errors.New("commit has no dataset revision")
	ErrSameRevisions              = errors.New("expected different revisions provided")
	// This means the bbolt name and index name are fixed for every repository.
	indexBleveDir = "index.bleve"
	bboltName     = "bbolt.db"
	bleveInfoName = "bleveInfo.json"
)

// createUnnamedCommitRef creates an unnamed Commit reference in the Dataset bucket.
// Key: refUnnamedCommitPrefix (0x02) + commitHash, Value: commitHash.
func createUnnamedCommitRef(dsBucket *bbolt.Bucket, commitHash []byte) error {
	refKey := bytesToRefKey(commitHash, refUnnamedCommitPrefix)
	return dsBucket.Put(refKey, commitHash)
}

// datasetCommitAlreadyReferenced reports whether commitHash is already a branch tip
// or unnamed Commit ref in the Dataset bucket.
func datasetCommitAlreadyReferenced(dsBucket *bbolt.Bucket, commitHash []byte) bool {
	if dsBucket == nil || len(commitHash) == 0 {
		return false
	}
	found := false
	_ = dsBucket.ForEach(func(k, v []byte) error {
		if found {
			return nil
		}
		if len(k) == 0 {
			return nil
		}
		if (k[0] == byte(refBranchPrefix) || k[0] == byte(refUnnamedCommitPrefix)) && bytes.Equal(v, commitHash) {
			found = true
		}
		return nil
	})
	return found
}

// primaryDatasetSet returns the set of explicitly requested (primary) dataset IDs.
// A nil return means full-repo sync: every dataset is primary (source names win).
func primaryDatasetSet(datasetIDs []uuid.UUID) map[uuid.UUID]struct{} {
	if len(datasetIDs) == 0 {
		return nil
	}
	m := make(map[uuid.UUID]struct{}, len(datasetIDs))
	for _, id := range datasetIDs {
		m[id] = struct{}{}
	}
	return m
}

// primaryDatasetSetFromBytes builds a primary set from protobuf dataset ID bytes.
func primaryDatasetSetFromBytes(datasetIDs [][]byte) map[uuid.UUID]struct{} {
	if len(datasetIDs) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, 0, len(datasetIDs))
	for _, b := range datasetIDs {
		if len(b) == len(uuid.UUID{}) {
			ids = append(ids, uuid.UUID(b))
		}
	}
	return primaryDatasetSet(ids)
}

// isPrimaryDataset reports whether dsID should use source-wins branch merge policy.
// primarySet == nil means full-repo sync (all datasets are primary).
func isPrimaryDataset(dsID uuid.UUID, primarySet map[uuid.UUID]struct{}) bool {
	if primarySet == nil {
		return true
	}
	_, ok := primarySet[dsID]
	return ok
}

// mergeIncomingDatasetRef applies a single streamed dataset ref from source into target.
// sourceWins selects primary vs import merge policy (see mergeDatasetRefsFromSource).
// Returns true when a master branch tip was written (caller may reindex Bleve).
func mergeIncomingDatasetRef(dsBucket *bbolt.Bucket, subKey, subValue []byte, sourceWins bool) (masterUpdated bool, err error) {
	if dsBucket == nil || len(subKey) == 0 {
		return false, nil
	}
	existing := dsBucket.Get(subKey)

	if subKey[0] == byte(refBranchPrefix) {
		if !sourceWins {
			if existing != nil && bytes.Equal(existing, subValue) {
				return false, nil
			}
			if !datasetCommitAlreadyReferenced(dsBucket, subValue) {
				if err := createUnnamedCommitRef(dsBucket, subValue); err != nil {
					return false, err
				}
			}
			return false, nil
		}
		if existing == nil {
			if err := dsBucket.Put(subKey, subValue); err != nil {
				return false, err
			}
			_ = deleteUnnamedCommitRef(dsBucket, subValue)
			return isMasterBranchRefKey(subKey), nil
		}
		if bytes.Equal(existing, subValue) {
			return false, nil
		}
		if err := dsBucket.Put(subKey, subValue); err != nil {
			return false, err
		}
		_ = deleteUnnamedCommitRef(dsBucket, subValue)
		if !datasetCommitAlreadyReferenced(dsBucket, existing) {
			if err := createUnnamedCommitRef(dsBucket, existing); err != nil {
				return false, err
			}
		}
		return isMasterBranchRefKey(subKey), nil
	}

	if existing == nil {
		if subKey[0] == byte(refUnnamedCommitPrefix) && datasetCommitAlreadyReferenced(dsBucket, subValue) {
			return false, nil
		}
		if err := dsBucket.Put(subKey, subValue); err != nil {
			return false, err
		}
	}
	return false, nil
}

// putNewDatasetRef writes a ref into a newly created dataset bucket.
// For imported datasets under single-branch sync, branch tips are stored as leaves.
func putNewDatasetRef(dsBucket *bbolt.Bucket, subKey, subValue []byte, sourceWins bool, branchName string) error {
	if len(subKey) == 0 {
		return nil
	}
	if !sourceWins && !isAllBranches(branchName) && subKey[0] == byte(refBranchPrefix) {
		if datasetCommitAlreadyReferenced(dsBucket, subValue) {
			return nil
		}
		return createUnnamedCommitRef(dsBucket, subValue)
	}
	return dsBucket.Put(subKey, subValue)
}

// deleteUnnamedCommitRef deletes an unnamed Commit reference from the Dataset bucket.
func deleteUnnamedCommitRef(dsBucket *bbolt.Bucket, commitHash []byte) error {
	refKey := bytesToRefKey(commitHash, refUnnamedCommitPrefix)
	return dsBucket.Delete(refKey)
}

// getBranchCommitRef gets the commit hash that a branch points to.
// Returns nil if the branch doesn't exist.
func getBranchCommitRef(dsBucket *bbolt.Bucket, branchName string) []byte {
	branchKey := bytesToRefKey(stringAsImmutableBytes(branchName), refBranchPrefix)
	return dsBucket.Get(branchKey)
}

// setBranchCommitRef sets the branch to point to a commit hash.
func setBranchCommitRef(dsBucket *bbolt.Bucket, branchName string, commitHash []byte) error {
	branchKey := bytesToRefKey(stringAsImmutableBytes(branchName), refBranchPrefix)
	return dsBucket.Put(branchKey, commitHash)
}

// deleteBranchCommitRef deletes a branch reference.
func deleteBranchCommitRef(dsBucket *bbolt.Bucket, branchName string) error {
	branchKey := bytesToRefKey(stringAsImmutableBytes(branchName), refBranchPrefix)
	return dsBucket.Delete(branchKey)
}

// convertBranchCommitToUnnamedRef replaces a Branch ref with an unnamed Commit ref.
// This is used for:
// 1. Converting old commit to leaf when new commit has no parent (normal commit)
// 2. Converting new commit to leaf for deleted NamedGraph.
func convertBranchCommitToUnnamedRef(dsBucket *bbolt.Bucket, branchName string, commitHash []byte) error {
	if err := createUnnamedCommitRef(dsBucket, commitHash); err != nil {
		return err
	}
	// Delete the branch reference
	return deleteBranchCommitRef(dsBucket, branchName)
}

// commitHasParentInBucketC checks if a commit has a parent commit in Bucket C (Commits bucket).
// It checks the dataset entry in the commit to see if there's parent commit info.
func commitHasParentInBucketC(commitsBucket *bbolt.Bucket, dsID uuid.UUID, commitHash []byte) bool {
	commitBucket := commitsBucket.Bucket(commitHash)
	if commitBucket == nil {
		return false
	}
	dsKey := iDToPrefixedKey(dsID, commitDsPrefix)
	dsValue := commitBucket.Get(dsKey)
	// dsValue contains DS-SHA (32 bytes) + parent commits
	// If length > 32, it means there's at least one parent commit
	return dsValue != nil && len(dsValue) > 32
}

// commitExistsInBucketC checks if a commit exists in Bucket C (Commits bucket).
// It validates that the commit hash references an actual commit object.
func commitExistsInBucketC(commitsBucket *bbolt.Bucket, commitHash []byte) bool {
	if commitsBucket == nil {
		return false
	}
	commitBucket := commitsBucket.Bucket(commitHash)
	return commitBucket != nil
}

// quotaState holds the per-repository quota bookkeeping fields.
// It is allocated only when the repository belongs to a SuperRepository.
type quotaState struct {
	writeMu           sync.Mutex // serializes quota-check-and-write for DocumentSet/Commit
	documentSizeBytes atomic.Int64
}

// localFullRepository and related types implement bbolt based LocalFull repository.
//
// See [storageDB] for bbolt database layout.
type localFullRepository struct {
	stateControl
	upgrade     repositoryUpgradeControl
	quota       *quotaState // nil when the repository is not part of a SuperRepository
	sr          SuperRepository
	url         *url.URL
	config      repoConfig
	authInfo    *sstauth.SstUserInfo
	bleveIndex  bleve.Index // getter method Bleve()
	db          *bbolt.DB
	accessRight sstauth.AccessMode // fixed at open/create time from filesystem probe
	commitFault func(string) error // optional fault injection for transaction tests
	commitSlot  chan struct{}      // one token, held while a commit checks uniqueness and writes, so each sees all earlier ones
	// Set only on a private migration view used to restore an index after rollback.
	migrationGraphReader func(*bufio.Reader, TriplexMode) (NamedGraph, error)
}

func (r *localFullRepository) lockCommit(ctx context.Context) (unlock func(), err error) {
	select {
	case r.commitSlot <- struct{}{}:
		return func() { <-r.commitSlot }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (r *localFullRepository) SuperRepository() SuperRepository {
	return r.sr
}

func (r *localFullRepository) URL() string {
	return r.url.String()
}

func (r *localFullRepository) DB() *bbolt.DB {
	return r.db
}

func (r *localFullRepository) OpenStage(mode TriplexMode) Stage {
	if err := r.enter(); err != nil {
		GlobalLogger.Error("failed to open stage", zap.Error(err))
		return nil
	}
	defer r.leave()

	return newStage(r, mode)
}

func (r *localFullRepository) RegisterIndexHandler(sdi *SSTDeriveInfo) (returnErr error) {
	if err := r.enter(); err != nil {
		return err
	}
	defer r.leave()
	defer func() {
		if returnErr == nil {
			returnErr = r.finishUpgradeIndexRecovery()
		}
	}()

	blevePath := filepath.Join(r.config.repositoryDir, indexBleveDir)
	bleveInfoPath := filepath.Join(blevePath, bleveInfoName)

	if sdi.isEmpty() {
		GlobalLogger.Info("RegisterIndexHandler received empty SSTDeriveInfo, deleting bleve index")
		err := os.RemoveAll(blevePath)
		if err != nil {
			GlobalLogger.Error("failed to remove bleve index", zap.Error(err))
			return err
		}
		GlobalLogger.Info("bleve index deleted", zap.String("path", blevePath))
		return nil
	}

	r.config.deriveInfo = sdi

	// check if it already has a bleve
	bleve, err := bleve.Open(blevePath)

	// This means it has an existed bleve folder
	if err == nil {
		// Checks if the saved bleve is the same as the newly provided
		file, err := os.Open(bleveInfoPath)
		if err != nil {
			GlobalLogger.Warn("failed to open bleve info file, will rebuild index", zap.Error(err))
			bleve.Close()
			return r.buildBleveIndex()
		}
		defer file.Close()

		decoder := json.NewDecoder(file)

		// save JSON file data
		var p SSTDeriveInfo

		err = decoder.Decode(&p)
		if err != nil {
			GlobalLogger.Warn("failed to decode bleve info, will rebuild index", zap.Error(err))
			bleve.Close()
			return r.buildBleveIndex()
		}

		same := (p.DerivePackageName == sdi.DerivePackageName) && (p.DerivePackageVersion == sdi.DerivePackageVersion)
		// if same is true, use opened bleve, and only set update function
		if same {
			// set PreCommitCondition for update
			// PreCommitCondition checks for the combination of mainType + ID + IDOwner is unique for the whole repository
			r.config.preCommitCondition = func(stage Stage) (postCommitNotifier, error) {
				return stagePreCommitChecks(r, stage)
			}
			healthIndex := newHealthAwareIndex(bleve)
			r.bleveIndex = healthIndex
			r.config.bleveIndexUpdater = newDefaultBleveIndexUpdater(healthIndex)
			logLoadedBleveIndex(bleve, blevePath)
			// Not recorded as unhealthy, which would fail the next search; the integrity check finds what is left unrepaired.
			unlock, _ := r.lockCommit(context.Background())
			if err := repairIndex(context.Background(), r, bleve); err != nil {
				GlobalLogger.Error("failed to repair bleve index", zap.String("path", blevePath), zap.Error(err))
			}
			unlock()
		} else {
			GlobalLogger.Info("bleve index version changed, rebuilding", zap.String("path", blevePath),
				zap.String("previousVersion", p.DerivePackageVersion), zap.String("version", sdi.DerivePackageVersion))
			// if same is false, it will recreate all in index.bleve
			bleve.Close()
			if err := r.buildBleveIndex(); err != nil {
				GlobalLogger.Error("failed to rebuild bleve index", zap.Error(err))
				return fmt.Errorf("failed to rebuild bleve index: %w", err)
			}
		}
	} else {
		// If there is no index folder before, create a new one
		GlobalLogger.Info("bleve index unavailable, rebuilding", zap.String("path", blevePath), zap.Error(err))
		if err := r.buildBleveIndex(); err != nil {
			GlobalLogger.Error("failed to create bleve index", zap.Error(err))
			return fmt.Errorf("failed to create bleve index: %w", err)
		}
	}
	return nil
}

// After register, the building index work should be taken care of by caching().
// This will do all the Index work and caching it.
func (r *localFullRepository) buildBleveIndex() (returnErr error) {
	indexDir := filepath.Join(r.config.repositoryDir, indexBleveDir)
	bleveInfoPath := filepath.Join(indexDir, bleveInfoName)
	finish := logBleveIndexRebuild(indexDir)
	defer func() { finish(returnErr) }()

	if r.bleveIndex != nil {
		r.bleveIndex.Close()
		r.bleveIndex = nil
	}

	// Check if the directory exists
	if _, err := os.Stat(indexDir); os.IsNotExist(err) {
		// Directory does not exist, create it
		if err := os.MkdirAll(indexDir, os.ModePerm); err != nil {
			GlobalLogger.Error("failed to create bleve index directory", zap.Error(err))
			return fmt.Errorf("failed to create bleve index directory: %w", err)
		}
		GlobalLogger.Info("bleve index directory created", zap.String("path", indexDir))
	} else if err != nil {
		GlobalLogger.Error("failed to stat bleve index directory", zap.Error(err))
		return fmt.Errorf("failed to stat bleve index directory: %w", err)
	} else {
		// Directory exists, removeAll
		GlobalLogger.Info("removing existing bleve index directory", zap.String("path", indexDir))
		if err := os.RemoveAll(indexDir); err != nil {
			GlobalLogger.Error("failed to remove old bleve index directory", zap.Error(err))
			return fmt.Errorf("failed to remove old bleve index directory: %w", err)
		}
		GlobalLogger.Info("old bleve index directory removed", zap.String("path", indexDir))
	}

	// creates a new bleve index
	bi, err := bleve.New(indexDir, r.config.deriveInfo.DefaultIndexMapping())
	if err != nil {
		GlobalLogger.Error("failed to create bleve index", zap.Error(err))
		return fmt.Errorf("failed to create bleve index: %w", err)
	}
	//  create JSON data for saving deriveInfo
	jsonData, err := json.MarshalIndent(r.config.deriveInfo, "", "    ")
	if err != nil {
		GlobalLogger.Error("failed to marshal derive info", zap.Error(err))
		bi.Close()
		return fmt.Errorf("failed to marshal derive info: %w", err)
	}

	// Create a JSON file
	file, err := os.Create(bleveInfoPath)
	if err != nil {
		GlobalLogger.Error("failed to create bleve info file", zap.Error(err))
		bi.Close()
		return fmt.Errorf("failed to create bleve info file: %w", err)
	}
	defer file.Close()

	// put data into JSON file
	_, err = file.Write(jsonData)
	if err != nil {
		GlobalLogger.Error("failed to write bleve info file", zap.Error(err))
		bi.Close()
		return fmt.Errorf("failed to write bleve info file: %w", err)
	}

	// set PreCommitCondition for update
	r.config.preCommitCondition = func(stage Stage) (postCommitNotifier, error) {
		return stagePreCommitChecks(r, stage)
	}

	r.bleveIndex = newHealthAwareIndex(bi)

	// Use the default asynchronous Bleve updater.
	r.config.bleveIndexUpdater = newDefaultBleveIndexUpdater(r.bleveIndex.(*healthAwareIndex))

	if err := r.view(func(rFS fs.FS) error {
		return rebuildIndex(context.Background(), r, bi, rFS)
	}); err != nil {
		GlobalLogger.Error("failed to rebuild index", zap.Error(err))
		bi.Close()
		return fmt.Errorf("failed to rebuild index: %w", err)
	}

	return nil
}

func (r *localFullRepository) Bleve() bleve.Index {
	if err := r.enter(); err != nil {
		GlobalLogger.Error("failed to get bleve", zap.Error(err))
		return nil
	}
	defer r.leave()

	if r.bleveIndex == nil {
		return nil
	}
	return searchAfterIndexing{indexBase: r.bleveIndex, updater: r.config.bleveIndexUpdater}
}

// searchAfterIndexing is the index a LocalFullRepository hands out: a commit returns before its index
// work runs, so a read first waits for the work queued so far and sees every commit that returned.
type searchAfterIndexing struct {
	indexBase
	updater bleveIndexUpdaterI
}

// indexBase names the embedded bleve.Index, whose own Index method rules out the default field name.
type indexBase = bleve.Index

func (i searchAfterIndexing) Search(req *bleve.SearchRequest) (*bleve.SearchResult, error) {
	return i.SearchInContext(context.Background(), req)
}

func (i searchAfterIndexing) SearchInContext(ctx context.Context, req *bleve.SearchRequest) (*bleve.SearchResult, error) {
	if err := flushUpdaterContext(ctx, i.updater); err != nil {
		return nil, err
	}
	return i.indexBase.SearchInContext(ctx, req)
}

// RebuildBleveIndex closes the current index, removes the index directory,
// and rebuilds it from scratch. The repository remains usable for BBolt
// operations during the rebuild, but search is unavailable.
func (r *localFullRepository) RebuildBleveIndex() error {
	if err := r.enter(); err != nil {
		return err
	}
	defer r.leave()
	// A commit during the rebuild would index into the index being replaced.
	unlock, _ := r.lockCommit(context.Background())
	defer unlock()

	if r.config.bleveIndexUpdater != nil {
		r.config.bleveIndexUpdater.close()
		r.config.bleveIndexUpdater = nil
	}

	if r.bleveIndex != nil {
		r.bleveIndex.Close()
		r.bleveIndex = nil
	}

	return r.buildBleveIndex()
}

func (r *localFullRepository) DatasetIDs(ctx context.Context) ([]uuid.UUID, error) {
	if err := r.enter(); err != nil {
		return nil, wrapError(err)
	}
	defer r.leave()

	var datasets []uuid.UUID

	err := r.db.View(func(tx *bbolt.Tx) error {
		datasetsBucket := tx.Bucket(keyDatasets)
		if datasetsBucket == nil {
			return fmt.Errorf("datasets bucket not found")
		}

		return datasetsBucket.ForEach(func(k, v []byte) error {
			id, err := uuid.FromBytes(k)
			if err != nil {
				return fmt.Errorf("invalid dataset ID: %w", err)
			}
			datasets = append(datasets, id)
			return nil
		})
	})
	if err != nil {
		return nil, wrapError(err)
	}

	return datasets, nil
}

func (r *localFullRepository) Datasets(ctx context.Context) ([]IRI, error) {
	if err := r.enter(); err != nil {
		return nil, wrapError(err)
	}
	defer r.leave()

	var datasetIRIs []IRI

	err := r.db.View(func(tx *bbolt.Tx) error {
		datasets := tx.Bucket(keyDatasets)
		if datasets == nil {
			return nil
		}
		c := datasets.Cursor()

		for k, _ := c.First(); k != nil; k, _ = c.Next() {
			dsBucket := datasets.Bucket(k)
			dsID := uuid.UUID(*(*[len(uuid.UUID{})]byte)(k))

			// Use getDatasetIRI to get the IRI from the dataset bucket
			dsIRI := getDatasetIRI(dsBucket, dsID)
			datasetIRIs = append(datasetIRIs, IRI(strings.TrimSuffix(dsIRI, "#")))
		}
		return nil
	})
	if err != nil {
		return nil, wrapError(err)
	}
	return datasetIRIs, nil
}

func (r *localFullRepository) ForDatasets(ctx context.Context, c func(ds Dataset) error) error {
	if err := r.enter(); err != nil {
		return wrapError(err)
	}
	defer r.leave()

	return r.db.View(func(tx *bbolt.Tx) error {
		datasets := tx.Bucket(keyDatasets)
		if datasets == nil {
			return nil
		}
		cursor := datasets.Cursor()

		for k, _ := cursor.First(); k != nil; k, _ = cursor.Next() {
			dsBucket := datasets.Bucket(k)
			dsID := uuid.UUID(*(*[len(uuid.UUID{})]byte)(k))

			// Use getDatasetIRI to get the IRI from the dataset bucket
			dsIRI := getDatasetIRI(dsBucket, dsID)
			ds := &localFullDataset{r: r, id: dsID, iri: IRI(dsIRI)}

			if err := c(ds); err != nil {
				return err
			}
		}
		return nil
	})
}

func (r *localFullRepository) datasetByID(ctx context.Context, id uuid.UUID) (di Dataset, err error) {
	if err := r.enter(); err != nil {
		return nil, wrapError(err)
	}
	defer r.leave()

	storedIRI := ""

	err = r.db.View(func(tx *bbolt.Tx) error {
		if datasets := tx.Bucket(keyDatasets); datasets != nil {
			actualID, _ := datasets.Cursor().Seek(id[:])
			if !bytes.Equal(actualID, id[:]) {
				return ErrDatasetNotFound
			}
			// Get the stored IRI for this dataset
			dsBucket := datasets.Bucket(id[:])
			if dsBucket != nil {
				storedIRI = getDatasetIRI(dsBucket, id)
				if storedIRI == "" {
					// If no stored IRI found, fall back to URN format
					storedIRI = id.URN()
				}
			} else {
				storedIRI = id.URN()
			}
			return nil
		}

		return ErrDatasetNotFound
	})
	if err != nil {
		return
	}

	return &localFullDataset{r: r, id: id, iri: IRI(storedIRI)}, nil
}

func (r *localFullRepository) Dataset(ctx context.Context, iri IRI) (di Dataset, err error) {
	id, err := iriToUUID(iri)
	if err != nil {
		return nil, err
	}
	return r.datasetByID(ctx, id)
}

func (r *localFullRepository) CommitDetails(ctx context.Context, hashes []Hash) ([]*CommitDetails, error) {
	if err := r.enter(); err != nil {
		return nil, wrapError(err)
	}
	defer r.leave()

	var results []*CommitDetails

	err := r.db.View(func(tx *bbolt.Tx) error {
		var err error
		results, err = commitDetailsInTx(tx, hashes)
		return err
	})
	if err != nil {
		return results, wrapError(err)
	}
	return results, nil
}

func commitDetailsInTx(tx *bbolt.Tx, hashes []Hash) ([]*CommitDetails, error) {
	commitsBucket := tx.Bucket(keyCommits)
	if commitsBucket == nil {
		return nil, fmt.Errorf("commits bucket not found")
	}
	results := make([]*CommitDetails, 0, len(hashes))
	for _, hash := range hashes {
		commitBucket := commitsBucket.Bucket(hash[:])
		if commitBucket == nil {
			// If commit not found, skip
			continue
		}

		details := &CommitDetails{
			Commit:              hash,
			Author:              "",
			AuthorDate:          time.Time{},
			Message:             "",
			ParentCommits:       map[IRI][]Hash{},
			DatasetRevisions:    map[IRI]Hash{},
			NamedGraphRevisions: map[IRI]Hash{},
		}
		datasets := tx.Bucket(keyDatasets)

		// 1. Author
		if authorData := commitBucket.Get(commitKeyAuthor); len(authorData) > 8 {
			details.Author = string(authorData[:len(authorData)-8])
			ts := binary.BigEndian.Uint64(authorData[len(authorData)-8:])
			details.AuthorDate = time.Unix(int64(ts), 0).UTC()
		}

		// 2. Message
		if msg := commitBucket.Get(commitKeyMessage); msg != nil {
			details.Message = string(msg)
		}

		// 3. DatasetRevisions and ParentCommits
		_ = commitBucket.ForEach(func(k, v []byte) error {
			if len(k) != 17 || k[0] != commitDsPrefix || len(v) < 32 {
				return nil
			}
			var dsID uuid.UUID
			copy(dsID[:], k[1:])
			// Get IRI for this dataset
			dsIRI := IRI(dsID.URN())
			if datasets != nil {
				if dsBucket := datasets.Bucket(k[1:]); dsBucket != nil {
					dsIRI = IRI(getDatasetIRI(dsBucket, dsID))
				}
			}

			var dsHash Hash
			copy(dsHash[:], v[:32])
			details.DatasetRevisions[dsIRI] = dsHash

			// parse all parent commits (if any)
			extra := v[32:]
			for i := 0; i+32 <= len(extra); i += 32 {
				var parent Hash
				copy(parent[:], extra[i:i+32])
				details.ParentCommits[dsIRI] = append(details.ParentCommits[dsIRI], parent)
			}
			return nil
		})

		// 4. NamedGraphRevisions
		dsrTop := tx.Bucket(keyDatasetRevisions)
		if dsrTop != nil {
			for dsIRI, dsrHash := range details.DatasetRevisions {
				dsrBucket := dsrTop.Bucket(dsrHash[:])
				if dsrBucket == nil {
					continue
				}

				// 4.1 Default Named Graph (key = 0x00)
				// The default Named Graph UUID is the same as the Dataset UUID
				if v := dsrBucket.Get([]byte{0x00}); len(v) == 32 {
					var ngr Hash
					copy(ngr[:], v)
					if ngr != (Hash{}) {
						details.NamedGraphRevisions[dsIRI] = ngr
					}
				}

				// 4.2 Imported Named Graphs (key = ngPrefix + NG_UUID)
				_ = dsrBucket.ForEach(func(k, v []byte) error {
					if len(k) == 17 && k[0] == ngPrefix && len(v) == 32 {
						var ngID uuid.UUID
						copy(ngID[:], k[1:])
						ngIRI := IRI(ngID.URN())
						if datasets != nil {
							if ngBucket := datasets.Bucket(k[1:]); ngBucket != nil {
								ngIRI = IRI(getDatasetIRI(ngBucket, ngID))
							}
						}
						var ngr Hash
						copy(ngr[:], v)
						if ngr != (Hash{}) {
							details.NamedGraphRevisions[ngIRI] = ngr
						}
					}
					// Note: dsPrefix + UUID represents the DSR of an imported Dataset, ignored here
					return nil
				})
			}
		}

		results = append(results, details)
	}
	return results, nil
}

func (r *localFullRepository) CheckoutCommit(ctx context.Context, commitID Hash, mode TriplexMode, _ ...CheckoutOption) (Stage, error) {
	if err := r.enter(); err != nil {
		return nil, wrapError(err)
	}
	defer r.leave()

	cds, err := r.CommitDetails(ctx, []Hash{commitID})
	if err != nil || len(cds) == 0 || cds[0] == nil {
		return nil, wrapError(ErrCommitNotFound)
	}
	return checkoutCommitFromCommitDetails(ctx, r, commitID, mode, cds[0])
}

func (r *localFullRepository) Close() error {
	// mark stateClosing - CompareAndSwap will make sure only marked once
	r.upgrade.mu.Lock()
	if !r.beginClose() {
		r.upgrade.mu.Unlock()
		// Already closing or closed
		return nil
	}
	if r.upgrade.cancel != nil {
		r.upgrade.cancel()
	}
	r.upgrade.mu.Unlock()
	r.upgrade.wg.Wait()
	r.upgrade.readers.Wait()

	// Wait for all operations that have been entered to exit
	r.wg.Wait()

	// Close the Bleve index updater so the background worker drains
	// before the Bleve index itself is closed.
	if r.config.bleveIndexUpdater != nil {
		r.config.bleveIndexUpdater.close()
	}

	// Close the bleveIndex and bbolt
	if r.bleveIndex != nil {
		r.bleveIndex.Close()
	}
	if err := r.db.Close(); err != nil {
		return err
	}

	r.state.Store(int32(stateClosed))

	return nil
}

func (r *localFullRepository) preCommitCondition() preCommitConditionCallback {
	return r.config.preCommitCondition
}

func (r *localFullRepository) postCommitNotification() postCommitNotificationCallback {
	return r.config.postCommitNotification
}

type localFullDataset struct {
	r   *localFullRepository
	id  uuid.UUID
	iri IRI
}

func (d *localFullDataset) FindCommonParentRevision(ctx context.Context, revision1, revision2 Hash) (parent Hash, err error) {
	if err := d.r.enter(); err != nil {
		return emptyHash, wrapError(err)
	}
	defer d.r.leave()

	if revision1 == revision2 {
		return HashNil(), ErrSameRevisions
	}

	// Double pointer to find common parent
	// Two pointers walk backward through commit history
	// When they hit the end, they jump to the other commit's start
	// If they meet → found common parent
	// If pCd1 hits the end twice → no common commit
	commitDetail1, err := d.CommitDetailsByHash(ctx, revision1)
	if err != nil {
		GlobalLogger.Error("CommitDetailsByHash error", zap.Error(err))
		return HashNil(), err
	}

	commitDetail2, err := d.CommitDetailsByHash(ctx, revision2)
	if err != nil {
		GlobalLogger.Error("CommitDetailsByHash error", zap.Error(err))
		return HashNil(), err
	}

	if len(commitDetail1.ParentCommits[d.iri]) == 0 && len(commitDetail2.ParentCommits[d.iri]) == 0 {
		return HashNil(), nil
	}

	pCd1 := commitDetail1
	pCd2 := commitDetail2
	noCommonCommit := false
	loopTimes := 0

	for pCd1.Commit != pCd2.Commit {
		if len(pCd1.ParentCommits[d.iri]) == 0 {
			if loopTimes == 1 {
				noCommonCommit = true
				break
			}
			loopTimes++
			pCd1 = commitDetail2
		} else {
			pCd1, err = d.CommitDetailsByHash(ctx, pCd1.ParentCommits[d.iri][0])
			if err != nil {
				GlobalLogger.Error("CommitDetailsByHash error", zap.Error(err))
				return HashNil(), err
			}
		}

		if len(pCd2.ParentCommits[d.iri]) == 0 {
			pCd2 = commitDetail1
		} else {
			pCd2, err = d.CommitDetailsByHash(ctx, pCd2.ParentCommits[d.iri][0])
			if err != nil {
				GlobalLogger.Error("CommitDetailsByHash error", zap.Error(err))
				return HashNil(), err
			}
		}
	}

	if noCommonCommit {
		return HashNil(), nil
	} else {
		return pCd1.Commit, nil
	}
}

func (d *localFullDataset) IRI() IRI {
	return d.iri
}

func (d *localFullDataset) SetBranchCommit(ctx context.Context, commit Hash, branch string) error {
	if err := d.r.enter(); err != nil {
		return wrapError(err)
	}
	defer d.r.leave()

	err := d.r.db.Update(func(tx *bbolt.Tx) error {
		bucketDs, err := tx.CreateBucketIfNotExists(keyDatasets)
		if err != nil {
			GlobalLogger.Error("", zap.Error(err))
			return err
		}

		specifiedDsBucket, err := createDatasetBucketIfNotExists(bucketDs, d.id)
		if err != nil {
			GlobalLogger.Error("", zap.Error(err))
			return err
		}

		// Validate that the commit belongs to this dataset's history: it must
		// exist in the commits bucket and record an entry for this dataset
		// (#1506). The dataset bucket only indexes frontier commits (branch
		// tips and leaves), so it cannot serve as the existence check for
		// interior commits.
		var commitBucket *bbolt.Bucket
		if commitsBucket := tx.Bucket(keyCommits); commitsBucket != nil {
			commitBucket = commitsBucket.Bucket(commit[:])
		}
		if commitBucket == nil {
			return fmt.Errorf("failed to set branch, commit %s not found", commit.String())
		}
		if dsEntry := commitBucket.Get(iDToPrefixedKey(d.id, commitDsPrefix)); dsEntry == nil {
			return fmt.Errorf("failed to set branch, commit %s not found in dataset %s", commit.String(), d.id.String())
		}

		if err := specifiedDsBucket.Put(bytesToRefKey(stringAsImmutableBytes(branch), refBranchPrefix), commit[:]); err != nil {
			GlobalLogger.Error("", zap.Error(err))
			return err
		}
		// The Commit is now named by a Branch, so delete its unnamed ref.
		// This is not needed if the commit is already pointed by a branch
		// because there could be multiple branches pointing to the same commit.
		unnamedRefKey := bytesToRefKey(commit[:], refUnnamedCommitPrefix)
		if specifiedDsBucket.Get(unnamedRefKey) != nil {
			if err := specifiedDsBucket.Delete(unnamedRefKey); err != nil {
				return err
			}
		}

		// Write log entry
		repoLogBucket, err := tx.CreateBucketIfNotExists([]byte("log"))
		if err != nil {
			return err
		}

		cd, err := d.CommitDetailsByHash(ctx, commit)
		if err != nil {
			return err
		}

		revisionHash := ""
		if cd != nil {
			if revHash, ok := cd.DatasetRevisions[d.iri]; ok {
				revisionHash = revHash.String()
			}
		}

		email := "default@semanticstep.net"
		if u := sstauth.SstUserInfoFromContext(ctx); u != nil && u.Email != "" {
			email = u.Email
		}

		fields := map[string]string{
			"type":        "set_branch",
			"message":     "set branch",
			"author":      email,
			"timestamp":   time.Now().UTC().Format(time.RFC3339),
			"dataset":     d.id.String(),
			"branch":      branch,
			"ds_revision": revisionHash,
		}

		return writeRepositoryLogEntry(repoLogBucket, fields)
	})
	if err != nil {
		return wrapError(err)
	}

	if d.r.config.bleveIndexUpdater != nil {
		d.r.config.bleveIndexUpdater.updateAfterSetBranch(ctx, d.r, d.id, branch)
	}

	return nil
}

func (d *localFullDataset) RemoveBranch(ctx context.Context, branch string) error {
	if err := d.r.enter(); err != nil {
		return wrapError(err)
	}
	defer d.r.leave()

	err := d.r.db.Update(func(tx *bbolt.Tx) error {
		bucketDs, err := tx.CreateBucketIfNotExists(keyDatasets)
		if err != nil {
			GlobalLogger.Error("", zap.Error(err))
			return err
		}

		newDsBucket, err := createDatasetBucketIfNotExists(bucketDs, d.id)
		if err != nil {
			GlobalLogger.Error("", zap.Error(err))
			return err
		}

		refKey := bytesToRefKey(stringAsImmutableBytes(branch), refBranchPrefix)
		commitBytes := newDsBucket.Get(refKey)
		if commitBytes == nil {
			return fmt.Errorf("branch %s not found in dataset %s", branch, d.id.String())
		}

		revisionHash := ""
		if len(commitBytes) == len(Hash{}) {
			var commit Hash
			copy(commit[:], commitBytes)

			if cd, err := d.CommitDetailsByHash(ctx, commit); err == nil && cd != nil {
				if revHash, ok := cd.DatasetRevisions[d.iri]; ok {
					revisionHash = revHash.String()
				}
			}
		}

		// branch commit is deleted, this commit will become a leaf commit when this is no branch pointing to it
		if err := newDsBucket.Delete(refKey); err != nil {
			GlobalLogger.Error("", zap.Error(err))
			return err
		}

		// looking for if the commit is pointed by other branches
		found := false
		isBranchCommit := false
		err = newDsBucket.ForEach(func(k, v []byte) error {
			if bytes.Equal(v, commitBytes) {
				found = true
				if bytes.HasPrefix(k, []byte{byte(refBranchPrefix)}) {
					isBranchCommit = true
				}
				return nil
			}
			return nil
		})
		if err != nil {
			return err
		}

		// if found means this commit is still stored in the dataset
		// maybe as a branch commit or leaf commit
		// if this is a branch commit, do nothing
		// if this is not a branch commit, means no branch is pointing to it, this should not happen
		if found {
			if isBranchCommit {
				// do nothing, as other branches are still pointing to this commit
			} else {
				GlobalLogger.Error("commit is still stored as leaf commit, but no branch is pointing to it, this should not happen",
					zap.String("dataset", d.id.String()), zap.String("branch", branch), zap.String("commit", BytesToHash(commitBytes).String()))
			}
		} else {
			// else if not found, means no branch is pointing to this commit anymore
			// add it as a leaf commit
			if err := newDsBucket.Put(bytesToRefKey(commitBytes, refUnnamedCommitPrefix), commitBytes); err != nil {
				GlobalLogger.Error("", zap.Error(err))
				return err
			}
		}

		// Write log entry
		repoLogBucket, err := tx.CreateBucketIfNotExists([]byte("log"))
		if err != nil {
			return err
		}

		email := "default@semanticstep.net"
		if u := sstauth.SstUserInfoFromContext(ctx); u != nil && u.Email != "" {
			email = u.Email
		}

		fields := map[string]string{
			"type":        "remove_branch",
			"message":     "remove branch",
			"author":      email,
			"timestamp":   time.Now().UTC().Format(time.RFC3339),
			"dataset":     d.id.String(),
			"branch":      branch,
			"ds_revision": revisionHash,
		}

		return writeRepositoryLogEntry(repoLogBucket, fields)
	})
	if err != nil {
		return wrapError(err)
	}

	if d.r.config.bleveIndexUpdater != nil {
		d.r.config.bleveIndexUpdater.updateAfterRemoveBranch(ctx, d.r, d.id, branch)
	}

	return nil
}

func (d *localFullDataset) ID() uuid.UUID {
	return d.id
}

func (d *localFullDataset) Branches(ctx context.Context) (map[string]Hash, error) {
	if err := d.r.enter(); err != nil {
		return nil, wrapError(err)
	}
	defer d.r.leave()

	branchCommitHashMap := make(map[string]Hash)
	err := d.r.db.Update(func(tx *bbolt.Tx) error {
		bucketDs, err := tx.CreateBucketIfNotExists(keyDatasets)
		if err != nil {
			GlobalLogger.Error("", zap.Error(err))
			return err
		}

		newDsBucket, err := createDatasetBucketIfNotExists(bucketDs, d.id)
		if err != nil {
			GlobalLogger.Error("", zap.Error(err))
			return err
		}

		newDsBucket.ForEach(func(k, v []byte) error {
			if len(k) > 0 && k[0] == '\x00' {
				// fmt.Printf("%s branch: %s latest _Commit_SHA: %x\n", indent, k[1:], v)
				branchCommitHashMap[string(k[1:])] = BytesToHash(v)
			} else if len(k) > 0 && k[0] == '\x01' {
				// fmt.Printf("%stag name: %s latest _Commit_SHA: %x\n", indent, k[1:], v)
			} else if len(k) > 0 && k[0] == '\x02' {
				// fmt.Printf("%s_Commit_SHA_: %s latest _Commit_SHA: %x\n", indent, k[1:], v)
			} else {
				// fmt.Printf("%sKey: %s, Value: %x\n", indent, k, v)
				GlobalLogger.Error("unknown value in Dataset Bucket", zap.String("key", string(k)))
				return errUnknownValue
			}
			return nil
		})

		return nil
	})
	if err != nil {
		return branchCommitHashMap, wrapError(err)
	}
	return branchCommitHashMap, nil
}

func (d *localFullDataset) UnnamedCommitRefs(ctx context.Context) ([]Hash, error) {
	if err := d.r.enter(); err != nil {
		return nil, wrapError(err)
	}
	defer d.r.leave()

	var returnHashes []Hash

	err := d.r.db.View(func(tx *bbolt.Tx) error {
		bucketDs := tx.Bucket(keyDatasets)
		if bucketDs == nil {
			GlobalLogger.Error("datasets bucket not found", zap.Error(errBucketNotExist))
			return errBucketNotExist
		}

		currentDsBucket := bucketDs.Bucket(d.id[:])
		if currentDsBucket == nil {
			GlobalLogger.Error("dataset not found in bucket", zap.Error(errBucketNotExist))
			return errBucketNotExist
		}
		// Return persisted unnamed Commit refs (historically called leaf Commits).
		return currentDsBucket.ForEach(func(k, v []byte) error {
			if len(k) == 0 {
				return nil
			}
			switch k[0] {
			case byte(refBranchPrefix), dsIRIPrefix:
				// Branch tips and the original Dataset IRI are not unnamed refs.
			case byte(refUnnamedCommitPrefix):
				returnHashes = append(returnHashes, BytesToHash(v))
			default:
				GlobalLogger.Error("unknown value in Dataset Bucket when getting LeafCommits", zap.String("key", string(k)))
				return errUnknownValue
			}
			return nil
		})
	})
	if err != nil {
		return nil, wrapError(err)
	}

	return returnHashes, nil
}

func (d *localFullDataset) LeafCommits(ctx context.Context) ([]Hash, error) {
	return d.UnnamedCommitRefs(ctx)
}

func (d *localFullDataset) AssertStage(Stage) {}

func checkoutCommon(ds *localFullDataset, commitHash Hash, mode TriplexMode, o checkoutOptions) (Stage, error) {
	var dsRevision Hash
	err := ds.r.db.View(func(tx *bbolt.Tx) error {
		bucketC := tx.Bucket(keyCommits)
		if bucketC == nil {
			GlobalLogger.Error("commits bucket not found", zap.Error(errBucketNotExist))
			return errBucketNotExist
		}

		// find specific commit as sub-bucket
		subBucketC := bucketC.Bucket(commitHash[:])
		if subBucketC == nil {
			GlobalLogger.Error("commit bucket not found", zap.Error(errBucketNotExist))
			return errBucketNotExist
		}

		// find specific Dataset Revision
		dsKey := iDToPrefixedKey(ds.id, commitDsPrefix)
		actualDSKey, dsHash := subBucketC.Cursor().Seek(dsKey)
		if !bytes.Equal(actualDSKey, dsKey) {
			GlobalLogger.Error("DatasetRevision not found", zap.Error(errBucketNotExist))
			return errDatasetRevisionMissing
		}

		dsRevision = BytesToHash(dsHash[:len(hashT{})])
		return nil
	})
	if err != nil {
		return nil, wrapError(err)
	}
	return checkoutRevisionCommon(ds, dsRevision, commitHash, mode, o)
}

func checkoutRevisionCommon(ds *localFullDataset, dsRevision Hash, commitHash Hash, mode TriplexMode, o checkoutOptions) (Stage, error) {
	readGraph := SstRead
	if ds.r.migrationGraphReader != nil {
		readGraph = ds.r.migrationGraphReader
	}
	var st *stage

	err := ds.r.db.View(func(tx *bbolt.Tx) error {
		var checkoutCommitBucket *bbolt.Bucket
		if commitHash != emptyHash {
			commitsBucket := tx.Bucket(keyCommits)
			if commitsBucket != nil {
				checkoutCommitBucket = commitsBucket.Bucket(commitHash[:])
			}
			if checkoutCommitBucket == nil || checkoutCommitBucket.Get(iDToPrefixedKey(ds.id, commitDsPrefix)) == nil {
				return fmt.Errorf("%w: Commit %s does not contain Dataset %s", ErrCommitNotFound, commitHash, ds.iri)
			}
		}
		var subBucketDSR *bbolt.Bucket
		bucketDSR := tx.Bucket(keyDatasetRevisions)

		// find specific DSR as sub-bucket
		subBucketDSR = bucketDSR.Bucket(dsRevision[:])
		if subBucketDSR == nil {
			GlobalLogger.Error("DatasetRevision not found", zap.Error(errDatasetRevisionMissing))
			return errDatasetRevisionMissing
		}

		// result: all imported dataset UUID -> imported DS-SHA
		importedDsIDAndDsrHash := make(map[uuid.UUID]Hash)

		// visited revisions by DS-SHA to avoid cycles and repeated work
		visitedSHA := make(map[Hash]struct{})
		directImportsOf := make(map[Hash][]uuid.UUID)

		var walk func(dsSHA Hash) error
		walk = func(dsSHA Hash) error {
			if _, ok := visitedSHA[dsSHA]; ok {
				return nil
			}
			visitedSHA[dsSHA] = struct{}{}

			subDsrBucket := bucketDSR.Bucket(dsSHA[:])
			if subDsrBucket == nil {
				// Depending on your needs: treat as hard error or just ignore missing nodes.
				return fmt.Errorf("dsr subBucket not found for DS-SHA %q", dsSHA)
			}

			// Extract all direct imports from this subBucket.
			imports := make(map[uuid.UUID]Hash)
			subDsrBucket.ForEach(func(k, v []byte) error {
				if len(k) > 1 && k[0] == '\x00' {
					if uuid.UUID(k[1:]) != ds.id {
						imports[uuid.UUID(k[1:])] = BytesToHash(v)
					}
				}
				return nil
			})

			for id := range imports {
				directImportsOf[dsSHA] = append(directImportsOf[dsSHA], id)
			}
			for id, sha := range imports {
				// record result
				if prev, exists := importedDsIDAndDsrHash[id]; exists && prev != sha {
					// conflict: same dataset id points to different sha via different paths
					// choose to keep first; you can also return error if you want strictness
					// return fmt.Errorf("conflict: imported dataset %s has multiple DS-SHA: %q vs %q", id, prev, sha)
				} else {
					importedDsIDAndDsrHash[id] = sha
				}

				// recurse
				if err := walk(sha); err != nil {
					return err
				}
			}
			return nil
		}

		err := walk(dsRevision)
		if err != nil {
			return err
		}

		// save imported NG ID and Hash into a map
		importedNGAndHash := make(map[uuid.UUID]Hash)
		subBucketDSR.ForEach(func(k, v []byte) error {
			if len(k) > 0 && k[0] == '\x01' {
				// fmt.Printf("NG-UUID:%x\n", k[1:])
				if uuid.UUID(k[1:]) != ds.id {
					importedNGAndHash[uuid.UUID(k[1:])] = BytesToHash(v)
				}
				// fmt.Printf("NG-SHA :%x\n", v)
			}
			return nil
		})

		// find dataset default NG
		// nameKeySeek := IDToPrefixedKey(d.id, NgPrefix)
		tempKey, ngHash := subBucketDSR.Cursor().Seek([]byte{0x00})
		if tempKey == nil {
			GlobalLogger.Error("NamedGraph not found", zap.Error(errNamedGraphNotFoundInDataset))
			return errNamedGraphNotFoundInDataset
		}

		// means this NamedGraph is deleted
		if bytes.Equal(ngHash, emptyHash[:]) {
			return ErrDatasetHasBeenDeleted
		}

		var ngActualHash []byte
		var ngContent []byte
		if !bytes.Equal(ngHash, emptyHash[:]) {
			// find NG content from bucketNGR
			ngActualHash, ngContent = tx.Bucket(keyNamedGraphRevisions).Cursor().Seek(ngHash)
			if !bytes.Equal(ngHash, ngActualHash) {
				GlobalLogger.Error("NamedGraphRevision not found", zap.Error(errNamedGraphRevisionNotFound))
				return errNamedGraphRevisionNotFound
			}
		}
		// handle imported NGs
		reads := make([]closureGraphRead, 0, len(importedNGAndHash)+1)
		reads = append(reads, closureGraphRead{id: ds.id, content: ngContent})
		for importedNGID, importedNGHash := range importedNGAndHash {
			if importedNGHash == emptyHash || o.withoutImports {
				continue
			}
			// find importedNGContent from bucketNGR
			importedNGActualHash, importedNGContent := tx.Bucket(keyNamedGraphRevisions).Cursor().Seek(importedNGHash[:])
			if importedNGHash != BytesToHash(importedNGActualHash) {
				GlobalLogger.Error("NamedGraphRevision not found", zap.Error(errNamedGraphRevisionNotFound))
				return errNamedGraphRevisionNotFound
			}
			reads = append(reads, closureGraphRead{id: importedNGID, hash: importedNGHash, content: importedNGContent})
		}
		readClosureGraphs(reads, readGraph, mode)
		for _, read := range reads {
			if read.err != nil {
				GlobalLogger.Error("", zap.Error(read.err))
				return read.err
			}
		}
		for k, i := range importsFirstOrder(reads, ds.id) {
			if k == 0 {
				st = reads[i].ng.Stage().(*stage)
				st.repo = ds.r
				continue
			}
			if _, err := st.moveAndMerge(context.TODO(), reads[i].ng.Stage(), false); err != nil {
				GlobalLogger.Error("", zap.Error(err))
				return err
			}
		}

		defaultNG := st.localGraphs[ds.id]
		if commitHash != emptyHash {
			defaultNG.checkedOutCommits = []Hash{commitHash}
		} else {
			defaultNG.checkedOutCommits = nil
		}
		defaultNG.checkedOutDSRevisions = []Hash{dsRevision}
		defaultNG.checkedOutNGRevisions = []Hash{Hash(ngHash)}
		// defaultNG.flags.modified = false

		for _, imported := range reads {
			if imported.id == ds.id {
				continue
			}
			importedNGID, importedNGHash := imported.id, imported.hash
			importedNG := st.localGraphs[importedNGID]

			// Prefer the history context recorded by the Commit being checked
			// out. DatasetRevisions are content-addressed and therefore cannot
			// distinguish two Commits that use the same imported content.
			importedDatasetRevisionHash, foundImportedDatasetRevision := importedDsIDAndDsrHash[importedNGID]
			if !foundImportedDatasetRevision {
				GlobalLogger.Error("DatasetRevision not found for imported NG", zap.String("importedNGID", importedNGID.String()))
				// return errDatasetRevisionMissing
			}

			importedNG.checkedOutCommits = importedCommitContexts(checkoutCommitBucket, commitHash, importedNGID)
			importedNG.checkedOutDSRevisions = []Hash{importedDatasetRevisionHash}
			importedNG.checkedOutNGRevisions = []Hash{importedNGHash}
			// importedNG.flags.modified = false
		}
		if o.withoutImports {
			omitted := make(map[uuid.UUID]omittedImport, len(importedNGAndHash))
			for id, ngHash := range importedNGAndHash {
				if ngHash == emptyHash {
					continue
				}
				dsHash := importedDsIDAndDsrHash[id]
				omitted[id] = omittedImport{
					ngRevision: ngHash,
					dsRevision: dsHash,
					commits:    importedCommitContexts(checkoutCommitBucket, commitHash, id),
					imports:    directImportsOf[dsHash],
				}
			}
			st.addOmittedImports(defaultNG, directImportsOf[dsRevision], omitted)
		}
		if len(reads) > 1 {
			if err := st.rebuildDerivedTriplexes(); err != nil {
				return err
			}
		}
		for _, ng := range st.localGraphs {
			ng.flags.modified = false
		}

		return nil
	})
	if err != nil {
		return st, wrapError(err)
	}
	return st, nil
}

// importedCommitContexts returns the Commits recorded as the context of an imported Dataset
// in the Commit being checked out.
func importedCommitContexts(checkoutCommitBucket *bbolt.Bucket, commitHash Hash, importedNGID uuid.UUID) []Hash {
	if checkoutCommitBucket == nil {
		return nil
	}
	if checkoutCommitBucket.Get(iDToPrefixedKey(importedNGID, commitDsPrefix)) != nil {
		// The imported Dataset is part of this Commit, so its context is
		// the Commit itself. It is intentionally not stored as a 0x01
		// self-reference because that cannot participate in its own hash.
		return []Hash{commitHash}
	}
	return decodeCommitHashes(checkoutCommitBucket.Get(iDToPrefixedKey(importedNGID, commitImportedNGPrefix)))
}

type closureGraphRead struct {
	id      uuid.UUID
	hash    Hash
	content []byte
	ng      NamedGraph
	err     error
}

// importsFirstOrder orders a closure's graphs so that each follows the graphs it imports, root last: a graph
// merged before any graph naming it moves over whole, where merging it into a stub would copy every node.
func importsFirstOrder(reads []closureGraphRead, root uuid.UUID) []int {
	index := make(map[uuid.UUID]int, len(reads))
	for i, read := range reads {
		index[read.id] = i
	}
	order := make([]int, 0, len(reads))
	visited := make([]bool, len(reads))
	var visit func(i int)
	visit = func(i int) {
		if visited[i] {
			return
		}
		visited[i] = true
		imported := reads[i].ng.DirectImports()
		slices.SortFunc(imported, func(a, b NamedGraph) int {
			ai, bi := a.ID(), b.ID()
			return bytes.Compare(ai[:], bi[:])
		})
		for _, g := range imported {
			if j, ok := index[g.ID()]; ok {
				visit(j)
			}
		}
		if reads[i].id != root {
			order = append(order, i)
		}
	}
	for i := range reads {
		visit(i)
	}
	return append(order, index[root])
}

// readClosureGraphs reads each graph's content into its own Stage, in parallel, and orders them by ID
// so that they merge in the same order every time.
func readClosureGraphs(reads []closureGraphRead, readGraph func(*bufio.Reader, TriplexMode) (NamedGraph, error), mode TriplexMode) {
	slices.SortFunc(reads, func(a, b closureGraphRead) int { return bytes.Compare(a.id[:], b.id[:]) })
	forEachParallel(len(reads), func(i int) {
		content := byteFileReader{keyedFile: keyedFile{reads[i].id}, byteReader: bytes.NewReader(reads[i].content)}
		reads[i].ng, reads[i].err = readGraph(bufio.NewReader(content), mode)
	})
}

func (d *localFullDataset) CheckoutBranch(ctx context.Context, br string, mode TriplexMode, opts ...CheckoutOption) (Stage, error) {
	if err := d.r.enter(); err != nil {
		return nil, wrapError(err)
	}
	defer d.r.leave()

	commitHash, err := branchToCommit(d.r, d.id, br)
	if err != nil {
		return nil, wrapError(err)
	}

	s, err := checkoutCommon(d, commitHash, mode, newCheckoutOptions(opts))
	if err != nil {
		if errors.Is(err, ErrDatasetHasBeenDeleted) {
			return nil, err
		} else {
			GlobalLogger.Error("", zap.Error(err))
			return nil, wrapError(err)
		}
	}

	return s, nil
}

func (d *localFullDataset) Repository() Repository {
	if err := d.r.enter(); err != nil {
		GlobalLogger.Error("failed to get Repository", zap.Error(err))
		return nil
	}
	defer d.r.leave()

	return d.r
}

func (d *localFullDataset) CheckoutCommit(ctx context.Context, commitID Hash, mode TriplexMode, opts ...CheckoutOption) (Stage, error) {
	if err := d.r.enter(); err != nil {
		return nil, wrapError(err)
	}
	defer d.r.leave()

	s, err := checkoutCommon(d, commitID, mode, newCheckoutOptions(opts))
	if err != nil {
		if errors.Is(err, ErrDatasetHasBeenDeleted) {
			return nil, err
		} else {
			GlobalLogger.Error("", zap.Error(err))
			return nil, wrapError(err)
		}
	}

	return s, nil
}

func (d *localFullDataset) CommitDetailsByHash(ctx context.Context, commitID Hash) (*CommitDetails, error) {
	if err := d.r.enter(); err != nil {
		return nil, wrapError(err)
	}
	defer d.r.leave()

	cds, err := d.r.CommitDetails(ctx, []Hash{commitID})
	if err != nil {
		return nil, wrapError(err)
	}

	if len(cds) == 0 {
		return nil, wrapError(ErrCommitNotFound)
	}

	return cds[0], nil
}

func branchToCommit(r *localFullRepository, dsID uuid.UUID, branch string) (Hash, error) {
	var commitHashByte []byte

	err := r.db.View(func(tx *bbolt.Tx) error {
		if datasets := tx.Bucket(keyDatasets); datasets != nil {
			dsRefs := datasets.Bucket(dsID[:])
			if dsRefs == nil {
				return ErrDatasetNotFound
			}
			branchKey := bytesToRefKey([]byte(branch), refBranchPrefix)
			var actualBranchKey []byte
			actualBranchKey, commitHashByte = dsRefs.Cursor().Seek(branchKey)
			if !bytes.Equal(actualBranchKey, branchKey) {
				return ErrBranchNotFound
			}
			return nil
		}
		return ErrDatasetNotFound
	})
	if err != nil {
		return HashNil(), err
	}

	return BytesToHash(commitHashByte), nil
}

func (d *localFullDataset) CommitDetailsByBranch(ctx context.Context, branch string) (*CommitDetails, error) {
	if err := d.r.enter(); err != nil {
		return nil, wrapError(err)
	}
	defer d.r.leave()

	commitHash, err := branchToCommit(d.r, d.id, branch)
	if err != nil {
		return nil, wrapError(err)
	}

	return d.CommitDetailsByHash(ctx, commitHash)
}

func (d *localFullDataset) CommitForRevision(ctx context.Context, datasetRevision Hash) ([]Hash, error) {
	if err := d.r.enter(); err != nil {
		return nil, wrapError(err)
	}
	defer d.r.leave()

	var commitHashes []Hash
	err := d.r.db.View(func(tx *bbolt.Tx) error {
		var err error
		commitHashes, err = findCommitHashesForDatasetRevision(tx, d.id, datasetRevision)
		return err
	})
	if err != nil {
		return nil, wrapError(err)
	}
	return commitHashes, nil
}

func findCommitHashesForDatasetRevision(tx *bbolt.Tx, dsID uuid.UUID, dsRevision Hash) ([]Hash, error) {
	// Scan Commit Records for a Commit containing this DatasetRevision. A
	// DatasetRevision does not store a back-reference to a Commit.
	var commitHashes []Hash

	err := tx.Bucket(keyCommits).ForEach(func(k, v []byte) error {
		// In bbolt, if v==nil, k is a subBucket name.
		if v != nil {
			return nil
		}
		cb := tx.Bucket(keyCommits).Bucket(k) // commit subBucket
		if cb == nil {
			return nil
		}

		if vv := cb.Get(iDToPrefixedKey(dsID, commitDsPrefix)); len(vv) >= len(Hash{}) && bytes.Equal(vv[:len(Hash{})], dsRevision[:]) {
			commitHashes = append(commitHashes, BytesToHash(k))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	if len(commitHashes) == 0 {
		return nil, ErrDatasetRevisionNotFound
	}
	sort.Slice(commitHashes, func(i, j int) bool { return bytes.Compare(commitHashes[i][:], commitHashes[j][:]) < 0 })
	return commitHashes, nil
}

// bucket manipulation for commit:
//  1. calculate NamedGraph-Revision-Hash for each modified NG and put into bucketNGR.
//     bucketNGR (NamedGraph Revision): key: NG-Revision-Hash, value: sst file content
//     for each modified NG, collect its new NG-Revision-Hash and update
//     stage.localGraphs[id].checkedOutNGRevisions after the transaction commits
//  2. calculate Dataset-Revision-Hash for each modified Dataset and put into bucketDSR.
//     for each modified Dataset, collect its new Dataset-Revision-Hash and update
//     stage.localGraphs[id].checkedOutDSRevisions after the transaction commits
//  3. create a new commit in bucketCommit, with all modified Dataset and commit info.
//  4. update bucketDataset with new commit Hash (and branch if any)
//  5. update Repository Log bucket
//
// Notes:
//
//	How to calculate Revision Hashes:
//	1. NamedGraph-Revision-Hash: sha256(sst file content)
//	2. Dataset-Revision-Hash: sha256(NamedGraph-Revision-Hash + Imported-NamedGraph-Revision-Hash)
//	3. Commit-Hash: sha256 over the following fields in order, each uvarint length-prefixed:
//	   for each modified Dataset, sorted by Dataset-UUID:
//	     Dataset-UUID + Dataset-Revision-Hash + uvarint(parent count) + Parent-Commit-Hashes (sorted)
//	   then: Author-Email + Timestamp (Unix seconds) + commit-message
func (r *localFullRepository) commitNewVersion(ctx context.Context, stage *stage, message string, branchName string) (Hash, []uuid.UUID, error) {
	if err := r.enter(); err != nil {
		return emptyHash, nil, err
	}
	defer r.leave()
	if err := r.checkUpgradeStage(stage); err != nil {
		return emptyHash, nil, err
	}
	author := r.authInfo.Email
	if userInfo := sstauth.SstUserInfoFromContext(ctx); userInfo != nil {
		author = userInfo.Email
	}
	if message == "" {
		return emptyHash, nil, ErrEmptyCommitMessage
	}
	if author == "" {
		return emptyHash, nil, ErrEmptyCommitAuthor
	}

	unlock, err := r.lockCommit(ctx)
	if err != nil {
		return emptyHash, nil, err
	}
	defer unlock()
	if r.quota != nil {
		r.quota.writeMu.Lock()
		defer r.quota.writeMu.Unlock()
	}

	// The returned notifier carries the documents derived for the check, for indexing after the commit.
	var derived postCommitNotifier
	if r.config.preCommitCondition != nil {
		// Uniqueness is checked against the live index, so it must first hold what earlier commits queued.
		if err := flushIndexContext(ctx, r); err != nil {
			return HashNil(), nil, err
		}
		if derived, err = r.config.preCommitCondition(stage); err != nil {
			return HashNil(), nil, err
		}
	}
	var newCommitID Hash
	var commitTime time.Time

	var modifiedNGIDs []uuid.UUID
	deletedNGIDs := make(map[uuid.UUID]struct{})
	// find modified NGs
	for id, ng := range stage.localGraphs {
		if ng.flags.modified {
			modifiedNGIDs = append(modifiedNGIDs, id)
			GlobalLogger.Debug("Found modified Named Graph", zap.String("ngID", id.String()))
			// ng.flags.modified = false
		}

		if ng.flags.deleted {
			deletedNGIDs[id] = struct{}{}
		}
	}

	sort.Slice(modifiedNGIDs, func(i, j int) bool {
		return bytes.Compare(modifiedNGIDs[i][:], modifiedNGIDs[j][:]) < 0
	})

	if len(modifiedNGIDs) == 0 {
		return HashNil(), nil, ErrNothingToCommit
	}

	// modifiedDSsMap is computed inside the transaction after filtering out
	// named graphs whose content did not actually change.
	var modifiedDSsMap map[uuid.UUID]struct{}

	// Capture pre-commit BBolt file size for quota delta calculation.
	var preBboltSize int64
	if fi, err := os.Stat(r.db.Path()); err == nil {
		preBboltSize = fi.Size()
	}

	// Stage state mutations collected inside the transaction; they are
	// applied to the stage only after db.Update has committed successfully,
	// so a rolled-back transaction never leaves the stage pointing at
	// unpersisted revisions or commits (#1495).
	pendingNGRevisions := make(map[uuid.UUID]Hash, len(modifiedNGIDs)+len(deletedNGIDs))
	pendingDSRevisions := make(map[uuid.UUID]Hash, len(stage.localGraphs))
	pendingCleanNGIDs := make([]uuid.UUID, 0)
	ngRevisionOf := func(id uuid.UUID) Hash {
		if h, pending := pendingNGRevisions[id]; pending {
			return h
		}
		return stage.localGraphs[id].lastCheckedOutNGRevision()
	}
	dsRevisionOf := func(id uuid.UUID) Hash {
		if h, pending := pendingDSRevisions[id]; pending {
			return h
		}
		return stage.localGraphs[id].lastCheckedOutDSRevision()
	}

	err = r.db.Update(func(tx *bbolt.Tx) error {
		checkpoint := func(phase string) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if r.commitFault != nil {
				if err := r.commitFault(phase); err != nil {
					return err
				}
			}
			return ctx.Err()
		}
		if err := checkpoint("before-write"); err != nil {
			return err
		}
		/* Start Filling Bucket NGR (NamedGraph Revision) */
		bucketNgr, err := tx.CreateBucketIfNotExists(keyNamedGraphRevisions)
		if err != nil {
			GlobalLogger.Error("", zap.Error(err))
			return err
		}
		modifiedNGHashes := make([]Hash, len(modifiedNGIDs))
		if len(modifiedNGIDs) > 0 {
			graphFS := localFullFsOf(
				bucketNgr, modifiedNGIDs, modifiedNGHashes,
			)
			graphFS.writeFault = func() error { return checkpoint("named-graph-write") }
			writtenGraphs := 0
			graphFS.afterWrite = func() error {
				writtenGraphs++
				return checkpoint(fmt.Sprintf("named-graph-%d", writtenGraphs))
			}
			err = stage.writeStageToSstFilesWithIDMatched(graphFS, func(ngID uuid.UUID) bool {
				if _, found := deletedNGIDs[ngID]; found {
					return false
				}
				return true
			})
			if err != nil {
				GlobalLogger.Error("", zap.Error(err))
				return err
			}
		}
		if err := checkpoint("named-graph-revisions"); err != nil {
			return err
		}

		// Drop named graphs whose content is identical to the revision this
		// repository recorded for their checked-out commit: the modified flag
		// can be set without an actual content change (e.g. re-asserting an
		// existing triple). The baseline is resolved from the commit record
		// in this repository instead of trusting stage state, so graphs moved
		// in from another repository (MoveAndMerge) carry foreign commits
		// that resolve to nothing here and are always kept, as are deleted
		// graphs.
		commitsBucket := tx.Bucket(keyCommits)
		dsrTopBucket := tx.Bucket(keyDatasetRevisions)
		isUnchanged := func(id uuid.UUID, newHash Hash) bool {
			if commitsBucket == nil || dsrTopBucket == nil {
				return false
			}
			for _, c := range stage.localGraphs[id].checkedOutCommits {
				commitBucket := commitsBucket.Bucket(c[:])
				if commitBucket == nil {
					continue
				}
				// The commit's dataset entry: DS-SHA (32 bytes) + parent commits.
				dsEntry := commitBucket.Get(iDToPrefixedKey(id, commitDsPrefix))
				if len(dsEntry) < 32 {
					continue
				}
				dsrBucket := dsrTopBucket.Bucket(dsEntry[:32])
				if dsrBucket == nil {
					continue
				}
				// The default named graph revision is stored under key 0x00.
				if ngRev := dsrBucket.Get([]byte{0x00}); len(ngRev) == 32 && newHash == BytesToHash(ngRev) {
					return true
				}
			}
			return false
		}
		keptNGIDs := make([]uuid.UUID, 0, len(modifiedNGIDs))
		keptNGHashes := make([]Hash, 0, len(modifiedNGHashes))
		for i, id := range modifiedNGIDs {
			_, deleted := deletedNGIDs[id]
			if !deleted && isUnchanged(id, modifiedNGHashes[i]) {
				// No content change: clear the dirty flag so this graph and
				// datasets that only import it are excluded from the commit.
				pendingCleanNGIDs = append(pendingCleanNGIDs, id)
				continue
			}
			keptNGIDs = append(keptNGIDs, id)
			keptNGHashes = append(keptNGHashes, modifiedNGHashes[i])
		}
		modifiedNGIDs = keptNGIDs
		modifiedNGHashes = keptNGHashes

		if len(modifiedNGIDs) == 0 {
			return ErrNothingToCommit
		}

		// Recompute the modified datasets without the unchanged graphs.
		modifiedDSsMap = stage.modifiedDatasetsFor(keptNGIDs)

		// Quota check after the heavy BBolt write but before committing metadata.
		// tx.Size() reflects the database file size after the NGR writes.
		if r.sr != nil {
			bboltDelta := tx.Size() - preBboltSize
			if err := r.checkQuota(ctx, bboltDelta, 0); err != nil {
				return err
			}
		}

		// modifiedNGIDs and modifiedNGHashes in a map, for convenience
		modifiedNgMap := make(map[uuid.UUID]Hash, len(modifiedNGIDs))
		for i, value := range modifiedNGIDs {
			modifiedNgMap[value] = modifiedNGHashes[i]
			// after each commit, need update the checkedOutNGHash of the loadedGraph in the stage
			pendingNGRevisions[value] = modifiedNGHashes[i]
		}

		// set deleted NG Hash to emptyHash
		for key := range deletedNGIDs {
			modifiedNgMap[key] = emptyHash
			pendingNGRevisions[key] = emptyHash
		}

		/* Finish Filling Bucket NGR (NamedGraph Revision) */

		/* Start Filling Bucket DSR (DatasetRevision) */
		bucketDsr, err := tx.CreateBucketIfNotExists(keyDatasetRevisions)
		if err != nil {
			GlobalLogger.Error("", zap.Error(err))
			return err
		}

		type dsrStruct struct {
			generatedDSHash            Hash
			directImportsNGIdAndNGHash map[uuid.UUID]Hash
			allImportsNGIdAndNGHash    map[uuid.UUID]Hash
		}

		dsrMap := make(map[uuid.UUID]dsrStruct)

		// collect dsr information
		for i := range stage.localGraphs {
			tempDsrStruct := dsrStruct{}
			tempDsrStruct.allImportsNGIdAndNGHash = make(map[uuid.UUID]Hash)
			ngHash := ngRevisionOf(i)
			tempAllImportsNGIdAndNGHash := make(map[uuid.UUID]Hash)

			// Keep the direct-import tree separate from the flattened transitive
			// import list. Both use NamedGraphRevision hashes here; direct entries
			// are later converted to the imported DatasetRevision hashes stored in
			// the DSR, while the flattened list remains a content-loading index.
			tempDirectImportsNGIdAndNGHash := make(map[uuid.UUID]Hash)
			for _, importedNG := range stage.localGraphs[i].DirectImports() {
				importedID := importedNG.(*namedGraph).id
				tempDirectImportsNGIdAndNGHash[importedID] = ngRevisionOf(importedID)
			}
			for _, importedNG := range stage.localGraphs[i].allImports() {
				importedID := importedNG.(*namedGraph).id
				tempAllImportsNGIdAndNGHash[importedID] = ngRevisionOf(importedID)
			}
			tempDsrStruct.directImportsNGIdAndNGHash = tempDirectImportsNGIdAndNGHash
			// generate the DatasetRevision hash via the shared helper (#1491)
			dsHash := computeDatasetRevisionHash(ngHash, tempAllImportsNGIdAndNGHash)

			// if it is modified, update
			if _, found := modifiedDSsMap[i]; found {
				tempDsrStruct.generatedDSHash = dsHash
				pendingDSRevisions[i] = dsHash
			} else {
				// not modified, use before
				tempDsrStruct.generatedDSHash = dsRevisionOf(i)
			}

			dsrMap[i] = tempDsrStruct
		}

		// fill AllImportsIdAndHash by add directImportsIdAndHash recursively
		var fillAllImportsIdAndHash func(map[uuid.UUID]dsrStruct, dsrStruct, map[uuid.UUID]Hash)
		fillAllImportsIdAndHash = func(tempDsrMap map[uuid.UUID]dsrStruct, dsrS dsrStruct, directImportsIdAndHash map[uuid.UUID]Hash) {
			for importedID, importedHash := range directImportsIdAndHash {
				if _, found := dsrS.allImportsNGIdAndNGHash[importedID]; found {
					continue
				}
				dsrS.allImportsNGIdAndNGHash[importedID] = importedHash
				fillAllImportsIdAndHash(tempDsrMap, dsrS, dsrMap[importedID].directImportsNGIdAndNGHash)
			}
		}
		for _, dsrS := range dsrMap {
			fillAllImportsIdAndHash(dsrMap, dsrS, dsrS.directImportsNGIdAndNGHash)
		}

		// fill bucket DSR
		for id, dsrS := range dsrMap {
			// fmt.Printf("Dataset ID: %s, Generated DS Hash: %s\n", id.String(), dsrS.generatedDSHash.String())
			if _, found := modifiedDSsMap[id]; !found {
				continue
			}
			// according generated new dsHash to create sub-bucket in bucketDsr
			datasetRevision, _, err := recordBucket(tx, bucketDsr, "dsr", dsrS.generatedDSHash[:])
			if err != nil {
				GlobalLogger.Error("", zap.Error(err))
				return err
			}

			// put current default NG-SHA
			defaultNGSha := ngRevisionOf(id)

			// 	1. Default NG SHA hash (cardinality 1)
			// 		- key is "\x00"
			// 		- value is _NG-SHA_
			err = datasetRevision.Put([]byte{0x00}, defaultNGSha[:])
			if err != nil {
				GlobalLogger.Error("", zap.Error(err))
				return err
			}

			// 	2. Directly imported DSs (one by one) (cardinality 0 to *):
			// 		- key is byte '\x00' concatenated with imported _DS-UUID_
			// 		- value is _DS-SHA_
			for importsDsID := range dsrS.directImportsNGIdAndNGHash {
				hashBytes := make([]byte, len(dsrMap[importsDsID].generatedDSHash))
				hash := dsrMap[importsDsID].generatedDSHash
				copy(hashBytes, hash[:])
				// put imports id and hash
				err := datasetRevision.Put(iDToPrefixedKey(importsDsID, dsPrefix), hashBytes)
				if err != nil {
					GlobalLogger.Error("", zap.Error(err))
					return err
				}
				// fmt.Println("  Imported DS ID:", importsDsID.String(), " DS Hash:", hash.String())
			}

			// 	3. all (both direct and transitive) DS NGs (one by one) (cardinality 1 to *):
			// 		- key is byte '\x01' concatenated with _NG-UUID_
			// 		- value is _NG-SHA_
			for id, hash := range dsrS.allImportsNGIdAndNGHash {
				hashBytes := make([]byte, len(hash))
				copy(hashBytes, hash[:])
				err := datasetRevision.Put(iDToPrefixedKey(id, ngPrefix), hashBytes)
				if err != nil {
					GlobalLogger.Error("", zap.Error(err))
					return err
				}
			}
		}
		/* Finish Filling Bucket DSR (DatasetRevision) */
		if err := checkpoint("dataset-revisions"); err != nil {
			return err
		}

		/* Start Filling Bucket C (Commit) */
		bucketC, err := tx.CreateBucketIfNotExists(keyCommits)
		if err != nil {
			GlobalLogger.Error("", zap.Error(err))
			return err
		}

		commitTime = r.config.timeNow()
		unixCommitTime := commitTime.Unix()

		// Resolve the parent commits of every modified dataset before hashing:
		// the parent hashes are part of the commit hash input (#1493) and are
		// stored in the commit entry, so they are resolved once here.
		modifiedDSIDs := make([]uuid.UUID, 0, len(modifiedDSsMap))
		for id := range modifiedDSsMap {
			modifiedDSIDs = append(modifiedDSIDs, id)
		}
		sort.Slice(modifiedDSIDs, func(i, j int) bool {
			return bytes.Compare(modifiedDSIDs[i][:], modifiedDSIDs[j][:]) < 0
		})
		parentCommitsMap := make(map[uuid.UUID][]Hash, len(modifiedDSIDs))
		for _, id := range modifiedDSIDs {
			parents, err := resolveParentCommits(tx, stage, id, branchName)
			if err != nil {
				return err
			}
			// Sort for a deterministic hash input and stored entry.
			sort.Slice(parents, func(i, j int) bool {
				return bytes.Compare(parents[i][:], parents[j][:]) < 0
			})
			parentCommitsMap[id] = parents
		}

		// Persist only external imported Commit contexts. Imported Datasets
		// included in this Commit infer their context from the Commit's own
		// 0x00 entry, avoiding an impossible self-reference in the hash input.
		affectedDatasets := make(map[uuid.UUID]struct{}, len(modifiedDSIDs))
		for _, dsID := range modifiedDSIDs {
			affectedDatasets[dsID] = struct{}{}
		}
		importedContexts := make(map[uuid.UUID][]Hash)
		for _, dsID := range modifiedDSIDs {
			for _, imported := range stage.localGraphs[dsID].allImports() {
				importedNG := imported.(*namedGraph)
				if _, affected := affectedDatasets[importedNG.id]; affected {
					continue
				}
				importedContexts[importedNG.id] = append(importedContexts[importedNG.id], importedNG.checkedOutCommits...)
			}
		}
		importedContextIDs := make([]uuid.UUID, 0, len(importedContexts))
		for id, contexts := range importedContexts {
			encoded := encodeCommitHashes(contexts)
			contexts = decodeCommitHashes(encoded)
			sort.Slice(contexts, func(i, j int) bool {
				return bytes.Compare(contexts[i][:], contexts[j][:]) < 0
			})
			if len(contexts) == 0 {
				delete(importedContexts, id)
				continue
			}
			for _, contextCommit := range contexts {
				contextBucket := bucketC.Bucket(contextCommit[:])
				if contextBucket == nil || contextBucket.Get(iDToPrefixedKey(id, commitDsPrefix)) == nil {
					return fmt.Errorf("imported Dataset %s context Commit %s is invalid", id, contextCommit)
				}
			}
			importedContexts[id] = contexts
			importedContextIDs = append(importedContextIDs, id)
		}
		sort.Slice(importedContextIDs, func(i, j int) bool {
			return bytes.Compare(importedContextIDs[i][:], importedContextIDs[j][:]) < 0
		})

		hashDatasets := make([]commitHashDataset, 0, len(modifiedDSIDs))
		for _, id := range modifiedDSIDs {
			hashDatasets = append(hashDatasets, commitHashDataset{
				id:       id,
				revision: dsrMap[id].generatedDSHash,
				parents:  append([]Hash(nil), parentCommitsMap[id]...),
			})
		}
		hashContexts := make([]commitHashContext, 0, len(importedContextIDs))
		for _, id := range importedContextIDs {
			hashContexts = append(hashContexts, commitHashContext{
				id:      id,
				commits: append([]Hash(nil), importedContexts[id]...),
			})
		}
		newCommitID = computeCommitHash(hashDatasets, hashContexts, author, unixCommitTime, message)
		commitHashBytes := newCommitID[:]
		buf := make([]byte, 10)

		bucketNewCommit, commitAlreadyExists, err := recordBucket(tx, bucketC, "c", commitHashBytes)
		if err != nil {
			GlobalLogger.Error("", zap.Error(err))
			return err
		}
		if commitAlreadyExists {
			// The commit hash covers the dataset revisions, parents, external
			// imported contexts, author, timestamp (seconds), and message, so an existing bucket matching it holds a
			// byte-identical commit record: the commit is idempotent and the
			// stored record is reused (#1493).
			GlobalLogger.Debug("Identical commit already exists, reusing the stored record", zap.String("commit", newCommitID.String()))
		}
		var valueBuf bytes.Buffer
		for _, id := range modifiedDSIDs {
			valueBuf.Reset()
			// put current DS-SHA
			dsSha := dsrMap[id].generatedDSHash
			valueBuf.Write(dsSha[:])

			// put the sorted parent Commit-SHAs (resolved before hashing, #1493)
			for _, parent := range parentCommitsMap[id] {
				valueBuf.Write(parent[:])
			}

			valBufBytes := valueBuf.Bytes()
			value := make([]byte, len(valBufBytes))
			copy(value, valBufBytes)
			err = bucketNewCommit.Put(iDToPrefixedKey(id, commitDsPrefix), value)
			if err != nil {
				GlobalLogger.Error("", zap.Error(err))
				return err
			}

		}
		for _, importedID := range importedContextIDs {
			contexts := importedContexts[importedID]
			encoded := encodeCommitHashes(contexts)
			key := iDToPrefixedKey(importedID, commitImportedNGPrefix)
			if err := bucketNewCommit.Put(key, encoded); err != nil {
				return err
			}
		}
		valueBuf.Reset()
		valueBuf.Write([]byte(author))
		binary.BigEndian.PutUint64(buf, uint64(unixCommitTime))
		valueBuf.Write(buf[:8])
		valBufBytes := valueBuf.Bytes()
		value := make([]byte, len(valBufBytes))
		copy(value, valBufBytes)
		err = bucketNewCommit.Put(commitKeyAuthor, value)
		if err != nil {
			GlobalLogger.Error("", zap.Error(err))
			return err
		}
		err = bucketNewCommit.Put(commitKeyMessage, stringAsImmutableBytes(message))
		if err != nil {
			GlobalLogger.Error("", zap.Error(err))
			return err
		}
		/* Finish Filling Bucket C (Commit) */
		if err := checkpoint("commit-record"); err != nil {
			return err
		}

		/* Start Filling Bucket DS (Dataset) */
		for dsID := range modifiedDSsMap {
			bucketDs, err := tx.CreateBucketIfNotExists(keyDatasets)
			if err != nil {
				GlobalLogger.Error("", zap.Error(err))
				return err
			}
			newDsBucket, err := createDatasetBucketIfNotExists(bucketDs, dsID)
			if err != nil {
				GlobalLogger.Error("", zap.Error(err))
				return err
			}

			// Store IRI for Version 5 UUIDs
			if dsID.Version() == 5 {
				err = putDatasetIRI(newDsBucket, dsID, stage.localGraphs[dsID].baseIRI)
				if err != nil {
					GlobalLogger.Error("failed to store IRI for Version 5 UUID", zap.Error(err), zap.String("dsID", dsID.String()))
					return err
				}
			}

			// If branchName is empty string
			// key is refUnnamedCommitPrefix concatenated with _Commit_Hash_
			// value is _Commit_Hash_
			if branchName == "" {
				// Move every unnamed parent tip to the new Commit. Keeping the
				// parent refs would make them historical interior Commits rather
				// than tips, despite the public method's legacy LeafCommits name.
				for _, parent := range parentCommitsMap[dsID] {
					if err := deleteUnnamedCommitRef(newDsBucket, parent[:]); err != nil {
						GlobalLogger.Error("failed to remove parent unnamed Commit ref", zap.Error(err))
						return err
					}
				}

				// No Branch specified: the new Commit becomes the unnamed tip.
				if err := createUnnamedCommitRef(newDsBucket, commitHashBytes); err != nil {
					GlobalLogger.Error("", zap.Error(err))
					return err
				}
			} else {
				// Branch specified, check if there's an existing commit on this branch
				oldCommitBytes := getBranchCommitRef(newDsBucket, branchName)

				// Check if this is a deleted NG
				if _, deleted := deletedNGIDs[dsID]; deleted {
					// For deleted NG, convert branch to leaf (new commit becomes leaf)
					if err := convertBranchCommitToUnnamedRef(newDsBucket, branchName, commitHashBytes); err != nil {
						GlobalLogger.Error("", zap.Error(err))
						return err
					}
				} else {
					// Normal commit (not deleted). An idempotent duplicate
					// commit already sits at the branch head: nothing to
					// update, and the head must not be converted to a
					// leaf (#1493).
					if !bytes.Equal(oldCommitBytes, commitHashBytes) {
						// Check if the new created commit has a parent in Bucket C
						if oldCommitBytes != nil && !commitHasParentInBucketC(bucketC, dsID, commitHashBytes) {
							// New commit has no parent, convert old commit to leaf
							if err := convertBranchCommitToUnnamedRef(newDsBucket, branchName, oldCommitBytes); err != nil {
								GlobalLogger.Error("", zap.Error(err))
								return err
							}
						}

						// Update branch to point to new commit
						if err := setBranchCommitRef(newDsBucket, branchName, commitHashBytes); err != nil {
							GlobalLogger.Error("", zap.Error(err))
							return err
						}
					}
				}
			}
		}
		/* Finish Filling Bucket DS (Dataset) */
		if err := checkpoint("branch-refs"); err != nil {
			return err
		}

		// Start Filling Bucket RepositoryLog
		// An idempotent duplicate commit adds no new log entry (#1493).
		if !commitAlreadyExists {
			// Create or get top-level "log" bucket
			repoLogBucket, err := tx.CreateBucketIfNotExists([]byte("log"))
			if err != nil {
				return err
			}

			commitBase58 := newCommitID.String()

			fields := map[string]string{
				"type":      "commit",
				"commit_id": commitBase58,
				"branch":    branchName,
			}

			if err := writeRepositoryLogEntry(repoLogBucket, fields); err != nil {
				return err
			}
		}
		// Finish Filling Bucket RepositoryLog
		if err := checkpoint("before-transaction-commit"); err != nil {
			return err
		}

		return nil
	})
	if err != nil {
		if !errors.Is(err, ErrNothingToCommit) {
			GlobalLogger.Error("", zap.Error(err))
		}
		return HashNil(), nil, err
	}

	// The commit is persisted: apply the collected stage state mutations
	// (#1495).
	for id, h := range pendingNGRevisions {
		stage.localGraphs[id].checkedOutNGRevisions = []Hash{h}
	}
	for _, id := range pendingCleanNGIDs {
		stage.localGraphs[id].flags.modified = false
	}
	for id, h := range pendingDSRevisions {
		stage.localGraphs[id].checkedOutDSRevisions = []Hash{h}
	}
	// The commit moved the branch (or unnamed) ref of every modified Dataset,
	// including Datasets that only import a modified NamedGraph without being
	// modified themselves. The Stage state of all of them must refer to the
	// new Commit, otherwise the next Commit of this Stage would be rejected
	// with ErrBranchHasMoved.
	for id := range modifiedDSsMap {
		stage.localGraphs[id].checkedOutCommits = []Hash{newCommitID}
	}

	commitInfo := commitInfo{}
	commitInfo.CommitHash = newCommitID.String()
	commitInfo.CommitAuthor = author
	commitInfo.CommitTime = commitTime.UTC().Format(time.RFC3339)
	commitInfo.CommitMessage = message

	modifiedDatasets := make([]uuid.UUID, 0)
	for key := range modifiedDSsMap {
		modifiedDatasets = append(modifiedDatasets, key)
	}

	if r.config.bleveIndexUpdater != nil {
		r.config.bleveIndexUpdater.updateAfterCommit(ctx, r, stage, derived, commitInfo, modifiedDatasets, branchName)
	}

	sort.SliceStable(modifiedDatasets, func(i, j int) bool {
		return bytes.Compare(modifiedDatasets[i][:], modifiedDatasets[j][:]) < 0
	})

	return newCommitID, modifiedDatasets, err
}

// resolveParentCommits determines the parent commit hashes that a new commit
// records for one modified dataset. When branchName is given, the parents are
// the stage's checked-out commits, but only if the branch's current head is
// among them; a Stage that is not based on the Branch head is rejected so it
// cannot silently replace the Branch with an unrelated, parentless Commit.
// For the first commit on a new branch (no branch head yet), the checked-out
// commits are recorded so the branch stays connected to its origin (#1511).
// Without a branch name, the parents are the checked-out commits that are
// registered as unnamed refs of the Dataset.
func resolveParentCommits(tx *bbolt.Tx, stage *stage, dsID uuid.UUID, branchName string) ([]Hash, error) {
	parents := make([]Hash, 0, 1)

	bucketDs := tx.Bucket(keyDatasets)
	if bucketDs == nil {
		return parents, nil
	}
	subBucketDs := bucketDs.Bucket(dsID[:])
	if subBucketDs == nil {
		return parents, nil
	}
	commitsBucket := tx.Bucket(keyCommits)

	if branchName != "" {
		// Key: refBranchPrefix (0x00) + branch name, Value: commit hash
		branchKey := bytesToRefKey(stringAsImmutableBytes(branchName), refBranchPrefix)
		branchCommitBytes := subBucketDs.Get(branchKey)
		if branchCommitBytes == nil {
			// First commit on this branch: fall back to the stage's
			// checked-out commits so the branch stays connected to the
			// commit it was created from (#1511).
			for _, val := range stage.localGraphs[dsID].checkedOutCommits {
				if commitExistsInBucketC(commitsBucket, val[:]) {
					parents = append(parents, val)
				}
			}
			return parents, nil
		}
		if !commitExistsInBucketC(commitsBucket, branchCommitBytes) {
			return nil, fmt.Errorf("branch commit hash %s not found in commits bucket for dataset %s", BytesToHash(branchCommitBytes).String(), dsID.String())
		}
		branchCommit := BytesToHash(branchCommitBytes)
		branchCommitExistsInCheckedOut := false
		for _, val := range stage.localGraphs[dsID].checkedOutCommits {
			// Validate that the checkedOutCommit exists in Bucket C
			if commitExistsInBucketC(commitsBucket, val[:]) && val == branchCommit {
				branchCommitExistsInCheckedOut = true
				break
			}
		}
		if !branchCommitExistsInCheckedOut {
			return nil, fmt.Errorf(
				"%w: Dataset %s Branch %q is at Commit %s",
				ErrBranchHasMoved,
				dsID,
				branchName,
				branchCommit,
			)
		}
		for _, val := range stage.localGraphs[dsID].checkedOutCommits {
			// Validate that the checkedOutCommit exists in Bucket C
			if commitExistsInBucketC(commitsBucket, val[:]) {
				parents = append(parents, val)
			}
		}
		return parents, nil
	}

	// No Branch name: parents are the checked-out Commits registered as unnamed
	// refs. Key: refUnnamedCommitPrefix (0x02) + Commit Hash, value: Commit Hash.
	for _, val := range stage.localGraphs[dsID].checkedOutCommits {
		// Validate that the checkedOutCommit exists in Bucket C
		if !commitExistsInBucketC(commitsBucket, val[:]) {
			return nil, fmt.Errorf("commit hash %s not found in commits bucket for dataset %s", val.String(), dsID.String())
		}
		unnamedRefKey := bytesToRefKey(val[:], refUnnamedCommitPrefix)
		if refCommitBytes := subBucketDs.Get(unnamedRefKey); refCommitBytes != nil && val == BytesToHash(refCommitBytes) {
			parents = append(parents, val)
		}
	}
	return parents, nil
}

type datasetPushStream struct {
	bboltproto.DatasetService_PushDatasetsClient
}

func (s datasetPushStream) Send(obj *bboltproto.DatasetObject) error {
	return s.DatasetService_PushDatasetsClient.Send(&bboltproto.DatasetSuggestion{
		Sgg: &bboltproto.DatasetSuggestion_Obj{
			Obj: obj,
		},
	})
}

func datasetRevision(tx *bbolt.Tx, commits *bbolt.Bucket, dsID uuid.UUID, commitHash hashT) (*bbolt.Bucket, error) {
	commit := commits.Bucket(commitHash[:])
	if commit == nil {
		return nil, nil
	}
	dsKey := iDToPrefixedKey(dsID, commitDsPrefix)
	actualDSKey, dsHash := commit.Cursor().Seek(dsKey)
	if !bytes.Equal(actualDSKey, dsKey) {
		return nil, errDatasetRevisionMissing
	}
	datasetRevisions := tx.Bucket(keyDatasetRevisions)
	datasetRevision := datasetRevisions.Bucket(dsHash[:len(hashT{})])
	if datasetRevision == nil {
		return nil, errDatasetRevisionMissing
	}
	return datasetRevision, nil
}

func (r *localFullRepository) view(f func(rFS fs.FS) error) error {
	return r.db.View(func(tx *bbolt.Tx) error {
		datasets := tx.Bucket(keyDatasets)
		if datasets == nil {
			return nil
		}
		return f(datasetsFSOf(datasets))
	})
}

// calculateRepositoryVersionHash computes a SHA256 hash representing the content state of the repository.
// The hash is based on:
// - All dataset IRIs and their revision hashes for all branches (sorted by IRI, then by branch name)
// - All commit hashes (sorted)
// - All document hashes (sorted)
// This provides a quick way to check if a repository clone has the same content.
func (r *localFullRepository) calculateRepositoryVersionHash() (string, error) {
	var hashInput bytes.Buffer

	err := r.db.View(func(tx *bbolt.Tx) error {
		datasetsBucket := tx.Bucket(keyDatasets)
		commitsBucket := tx.Bucket(keyCommits)
		datasetRevisionsBucket := tx.Bucket(keyDatasetRevisions)
		namedGraphRevisionsBucket := tx.Bucket(keyNamedGraphRevisions)

		// 1. Collect all dataset IRIs and their revision hashes for all branches
		if datasetsBucket != nil {
			type datasetBranchRevision struct {
				iri    string
				branch string
				dsHash Hash
			}
			var datasetRevisions []datasetBranchRevision

			err := datasetsBucket.ForEach(func(k, v []byte) error {
				dsBucket := datasetsBucket.Bucket(k)
				if dsBucket == nil {
					return nil
				}

				dsID := uuid.UUID(*(*[len(uuid.UUID{})]byte)(k))

				// Get IRI once for this dataset (used for all branches)
				var dsIRI string
				iriBytes := dsBucket.Get([]byte{dsIRIPrefix})
				if iriBytes != nil {
					dsIRI = string(iriBytes)
				}

				// Iterate through all branches for this dataset
				err := dsBucket.ForEach(func(branchKey, commitHashBytes []byte) error {
					// Check if this is a branch (key starts with refBranchPrefix = 0x00)
					if len(branchKey) == 0 || branchKey[0] != byte(refBranchPrefix) {
						return nil // Not a branch, skip
					}

					if len(commitHashBytes) != 32 {
						return nil // Invalid commit hash, skip
					}

					branchName := string(branchKey[1:]) // Remove prefix byte
					commitHash := BytesToHash(commitHashBytes)

					// Get dataset revision hash from commit
					if commitsBucket != nil {
						commitBucket := commitsBucket.Bucket(commitHash[:])
						if commitBucket != nil {
							// Find dataset revision hash from commit
							dsKey := iDToPrefixedKey(dsID, commitDsPrefix)
							dsRevData := commitBucket.Get(dsKey)
							if len(dsRevData) >= 32 {
								dsRevHash := BytesToHash(dsRevData[:32])

								// Get IRI if not already retrieved
								if dsIRI == "" {
									if datasetRevisionsBucket != nil {
										dsrBucket := datasetRevisionsBucket.Bucket(dsRevHash[:])
										if dsrBucket != nil {
											// Get IRI from named graph revision
											ngKey := []byte{dsPrefix}
											ngHashBytes := dsrBucket.Get(ngKey)
											if len(ngHashBytes) == 32 && namedGraphRevisionsBucket != nil {
												ngBytes := namedGraphRevisionsBucket.Get(ngHashBytes)
												if ngBytes != nil {
													ngIRI, err := sstReadGraphURI(bufio.NewReader(bytes.NewBuffer(ngBytes)))
													if err == nil {
														dsIRI = strings.TrimSuffix(ngIRI, "#")
													}
												}
											}
											// Fallback to URN-UUID if still empty
											if dsIRI == "" {
												dsIRI = dsID.URN()
											}
										}
									}
								}

								if dsIRI != "" {
									datasetRevisions = append(datasetRevisions, datasetBranchRevision{
										iri:    dsIRI,
										branch: branchName,
										dsHash: dsRevHash,
									})
								}
							}
						}
					}

					return nil
				})
				return err
			})
			if err != nil {
				return err
			}

			// Sort by IRI, then by branch name for deterministic order
			sort.Slice(datasetRevisions, func(i, j int) bool {
				if datasetRevisions[i].iri != datasetRevisions[j].iri {
					return datasetRevisions[i].iri < datasetRevisions[j].iri
				}
				return datasetRevisions[i].branch < datasetRevisions[j].branch
			})

			// Write dataset revisions to hash input
			for _, dr := range datasetRevisions {
				hashInput.WriteString(dr.iri)
				hashInput.WriteString(dr.branch)
				hashInput.Write(dr.dsHash[:])
			}
		}

		// 2. Collect all commit hashes (sorted)
		if commitsBucket != nil {
			var commitHashes []Hash
			err := commitsBucket.ForEach(func(k, v []byte) error {
				commitBucket := commitsBucket.Bucket(k)
				if commitBucket != nil {
					commitHashes = append(commitHashes, BytesToHash(k))
				}
				return nil
			})
			if err != nil {
				return err
			}

			// Sort commit hashes for deterministic order
			sort.Slice(commitHashes, func(i, j int) bool {
				return bytes.Compare(commitHashes[i][:], commitHashes[j][:]) < 0
			})

			// Write commit hashes to hash input
			for _, ch := range commitHashes {
				hashInput.Write(ch[:])
			}
		}

		// 3. Collect all document hashes (sorted)
		docBucket := tx.Bucket([]byte(documentInfoBucket))
		if docBucket != nil {
			var docHashes []string
			err := docBucket.ForEach(func(k, v []byte) error {
				sub := docBucket.Bucket(k)
				if sub != nil {
					docHashes = append(docHashes, string(k))
				}
				return nil
			})
			if err != nil {
				return err
			}

			// Sort document hashes for deterministic order
			sort.Strings(docHashes)

			// Write document hashes to hash input
			for _, dh := range docHashes {
				hashInput.WriteString(dh)
			}
		}

		return nil
	})
	if err != nil {
		return "", fmt.Errorf("failed to calculate version hash: %w", err)
	}

	sum := sha256.Sum256(hashInput.Bytes())
	return Hash(sum).String(), nil
}

func (r *localFullRepository) Info(ctx context.Context, branchName string) (RepositoryInfo, error) {
	if err := r.enter(); err != nil {
		return RepositoryInfo{}, err
	}
	defer r.leave()

	// bbolt size
	BboltSize, err := getBboltSize(r.db)
	if err != nil {
		return RepositoryInfo{}, err
	}

	// Bleve size
	var bleveSize int64
	if r.bleveIndex != nil {
		bleveSize, err = r.getBleveSize()
		if err != nil {
			return RepositoryInfo{}, err
		}
	}

	NumberOfDatasets, NumberOfDatasetsInBranch, err := countDatasets(r.db, branchName)
	if err != nil {
		return RepositoryInfo{}, err
	}
	NumberOfDatasetRevisions, err := countDatasetRevisions(r.db)
	if err != nil {
		return RepositoryInfo{}, err
	}
	NumberOfNamedGraphRevisions, err := countNamedGraphRevisions(r.db)
	if err != nil {
		return RepositoryInfo{}, err
	}
	NumberOfCommits, err := countCommits(r.db)
	if err != nil {
		return RepositoryInfo{}, err
	}
	NumberOfRepositoryLogs, err := countRepositoryLogEntries(r.db)
	if err != nil {
		return RepositoryInfo{}, err
	}

	// Document DB size
	DocumentDBSize, err := calculateDocumentDBSize(r.config.repositoryDir)
	if err != nil {
		return RepositoryInfo{}, err
	}

	// Number of documents
	NumberOfDocuments, err := countDocuments(r.db)
	if err != nil {
		return RepositoryInfo{}, err
	}

	// Calculate version hash
	VersionHash, err := r.calculateRepositoryVersionHash()
	if err != nil {
		return RepositoryInfo{}, err
	}

	// Quota information
	var actualSize int64
	if fi, err := os.Stat(r.db.Path()); err == nil {
		if r.quota != nil {
			actualSize = fi.Size() + r.quota.documentSizeBytes.Load()
		}
	}
	var maxSize int64
	if r.sr != nil {
		name := filepath.Base(r.config.repositoryDir)
		if q, err := r.sr.GetQuota(ctx, name); err == nil {
			maxSize = q.MaxSizeBytes
		}
	}

	createdAt, updatedAt, err := repositoryTimestamps(r.db)
	if err != nil {
		return RepositoryInfo{}, err
	}

	// return RepositoryStatistics
	return RepositoryInfo{
		URL: r.url.String(),
		// AccessRight was fixed at open/create time and never changes
		// during the lifetime of the repository instance.
		AccessRight:                 r.accessRight,
		CreatedAt:                   createdAt,
		UpdatedAt:                   updatedAt,
		MasterDBSize:                BboltSize,
		DerivedDBSize:               bleveSize,
		DocumentDBSize:              DocumentDBSize,
		ActualRepositorySize:        actualSize,
		MaxRepositorySize:           maxSize,
		NumberOfDatasets:            NumberOfDatasets,
		NumberOfDatasetsInBranch:    NumberOfDatasetsInBranch,
		NumberOfDatasetRevisions:    NumberOfDatasetRevisions,
		NumberOfNamedGraphRevisions: NumberOfNamedGraphRevisions,
		NumberOfCommits:             NumberOfCommits,
		NumberOfRepositoryLogs:      NumberOfRepositoryLogs,
		NumberOfDocuments:           NumberOfDocuments,
		IsRemote:                    false,
		SupportRevisionHistory:      true,
		BleveName:                   r.config.deriveInfo.DerivePackageName,
		BleveVersion:                r.config.deriveInfo.DerivePackageVersion,
		VersionHash:                 VersionHash,
	}, nil
}

// Log returns a list of log entries.
//   - `start`: starting logKey. If nil or 0, starts from latest.
//   - `end`: if negative, max number of entries.
//     if positive, end logKey (exclusive): logs strictly > end.
func (r *localFullRepository) Log(ctx context.Context, start, end *int) ([]RepositoryLogEntry, error) {
	if err := r.enter(); err != nil {
		return nil, err
	}
	defer r.leave()

	var results []RepositoryLogEntry

	err := r.db.View(func(tx *bbolt.Tx) error {
		bucket := tx.Bucket([]byte("log"))
		if bucket == nil {
			return nil
		}

		uint64ToKey := func(n uint64) []byte {
			b := make([]byte, 8)
			binary.BigEndian.PutUint64(b, n)
			return b
		}
		keyToUint64 := func(b []byte) uint64 {
			if len(b) != 8 {
				return 0
			}
			return binary.BigEndian.Uint64(b)
		}

		var startKey []byte
		var endKey []byte
		var maxCount int

		c := bucket.Cursor()

		// Default to last key if start is nil or 0
		if start == nil || *start == 0 {
			startKey, _ = c.Last()
		} else {
			startKey = uint64ToKey(uint64(*start))

			lastKey, _ := c.Last()
			if lastKey == nil || bytes.Compare(startKey, lastKey) > 0 {
				GlobalLogger.Debug(
					"log start key beyond max",
					zap.Int("start", *start),
					zap.Uint64("maxKey", keyToUint64(lastKey)),
				)
				return nil // return empty result
			}
		}

		// If end is negative, interpret as max count
		if end != nil && *end < 0 {
			maxCount = -*end
		} else if start != nil && end != nil {
			// Validate: in reverse range, start must >= end
			if *start < *end {
				GlobalLogger.Debug(
					"invalid log range in reverse mode",
					zap.Int("start", *start),
					zap.Int("end", *end),
				)
				return nil
			}
			endKey = uint64ToKey(uint64(*end))
		}

		// Traverse backward from startKey
		for k, _ := c.Seek(startKey); k != nil; k, _ = c.Prev() {
			if endKey != nil && bytes.Compare(k, endKey) <= 0 {
				break
			}
			if maxCount > 0 && len(results) >= maxCount {
				break
			}

			sub := bucket.Bucket(k)
			if sub == nil {
				continue
			}

			fields := make(map[string]string)
			_ = sub.ForEach(func(sk, sv []byte) error {
				fields[string(sk)] = string(sv)
				return nil
			})

			logKey := keyToUint64(k)

			results = append(results, RepositoryLogEntry{
				LogKey: logKey,
				Fields: fields,
			})
		}

		return nil
	})

	return results, err
}

func getBboltSize(db *bbolt.DB) (int64, error) {
	info, err := os.Stat(db.Path())
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}

func (r *localFullRepository) getBlevePaths() (indexPath string, infoPath string) {
	blevePath := filepath.Join(r.config.repositoryDir, indexBleveDir)
	bleveInfoPath := filepath.Join(blevePath, bleveInfoName)
	return blevePath, bleveInfoPath
}

func (r *localFullRepository) getBleveSize() (int64, error) {
	blevePath, _ := r.getBlevePaths()

	if _, err := os.Stat(blevePath); os.IsNotExist(err) {
		return 0, fmt.Errorf("bleve index not initialized")
	}

	var size int64
	err := filepath.Walk(blevePath, func(_ string, info os.FileInfo, err error) error {
		if err != nil {
			// when counting size, if file not exist, just skip
			// this can happen if bleve is updating during the walk
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if info == nil || info.IsDir() {
			return nil
		}
		size += info.Size()
		return nil
	})
	if err != nil {
		return 0, err
	}
	return size, nil
}

func countDatasets(db *bbolt.DB, branchName string) (int64, int64, error) {
	var datasetCount int64
	var datasetCountInBranch int64
	err := db.View(func(tx *bbolt.Tx) error {
		bucketDS := tx.Bucket(keyDatasets)
		if bucketDS == nil {
			return nil
		}

		// count = bucket.Stats().KeyN
		datasetCount = 0
		datasetCountInBranch = 0
		err := bucketDS.ForEach(func(k, v []byte) error {
			datasetCount++

			specificDs := bucketDS.Bucket(k)
			if specificDs == nil {
				return fmt.Errorf("dataset sub-bucket missing for dataset %x", k)
			}
			isBranchFound := false
			specificDs.ForEach(func(sk, sv []byte) error {
				// check if branchName is "", then count all datasets with any branch
				if bytes.HasPrefix(sk, []byte{byte(refBranchPrefix)}) {
					if branchName == "" {
						isBranchFound = true
					} else {
						if bytes.HasSuffix(sk, []byte(branchName)) {
							isBranchFound = true
						}
					}
					return nil
				}

				return nil
			})
			if isBranchFound {
				datasetCountInBranch++
			}

			return nil
		})
		if err != nil {
			return fmt.Errorf("error iterating bucket: %w", err)
		}

		return nil
	})
	return datasetCount, datasetCountInBranch, err
}

func countDatasetRevisions(db *bbolt.DB) (int64, error) {
	var count int64
	err := db.View(func(tx *bbolt.Tx) error {
		bucket := tx.Bucket(keyDatasetRevisions)
		if bucket == nil {
			return nil
		}

		// count = bucket.Stats().KeyN
		count = 0
		err := bucket.ForEach(func(k, v []byte) error {
			count++
			return nil
		})
		if err != nil {
			return fmt.Errorf("error iterating bucket: %w", err)
		}

		return nil
	})
	return count, err
}

func countNamedGraphRevisions(db *bbolt.DB) (int64, error) {
	var count int64
	err := db.View(func(tx *bbolt.Tx) error {
		bucket := tx.Bucket(keyNamedGraphRevisions)
		if bucket == nil {
			return nil
		}

		// count = bucket.Stats().KeyN
		count = 0
		err := bucket.ForEach(func(k, v []byte) error {
			count++
			return nil
		})
		if err != nil {
			return fmt.Errorf("error iterating bucket: %w", err)
		}

		return nil
	})
	return count, err
}

func countCommits(db *bbolt.DB) (int64, error) {
	var count int64
	err := db.View(func(tx *bbolt.Tx) error {
		bucket := tx.Bucket(keyCommits)
		if bucket == nil {
			return nil
		}

		// count = bucket.Stats().KeyN
		count = 0
		err := bucket.ForEach(func(k, v []byte) error {
			count++
			return nil
		})
		if err != nil {
			return fmt.Errorf("error iterating bucket: %w", err)
		}

		return nil
	})
	return count, err
}

func countRepositoryLogEntries(db *bbolt.DB) (int64, error) {
	var count int64
	err := db.View(func(tx *bbolt.Tx) error {
		bucket := tx.Bucket([]byte("log"))
		if bucket == nil {
			return nil
		}

		// count = bucket.Stats().KeyN
		count = 0
		err := bucket.ForEach(func(k, v []byte) error {
			count++
			return nil
		})
		if err != nil {
			return fmt.Errorf("error iterating bucket: %w", err)
		}

		return nil
	})
	return count, err
}

func countDocuments(db *bbolt.DB) (int64, error) {
	var count int64
	err := db.View(func(tx *bbolt.Tx) error {
		bucket := tx.Bucket([]byte(documentInfoBucket))
		if bucket == nil {
			return nil
		}

		count = 0
		err := bucket.ForEach(func(k, v []byte) error {
			// k is the document hash (as string), v is a sub-bucket
			sub := bucket.Bucket(k)
			if sub != nil {
				count++
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("error iterating document info bucket: %w", err)
		}

		return nil
	})
	return count, err
}

// initDocumentSize walks the document vault and initializes the atomic counter.
func (r *localFullRepository) initDocumentSize() error {
	if r.quota == nil {
		return nil
	}
	size, err := calculateDocumentDBSize(r.config.repositoryDir)
	if err != nil {
		return err
	}
	r.quota.documentSizeBytes.Store(size)
	return nil
}

// checkQuota verifies that writing bboltDelta and docDelta bytes does not exceed
// the per-repository quota or the SuperRepository total quota.
// Caller must hold r.quota.writeMu when r.quota is non-nil.
func (r *localFullRepository) checkQuota(ctx context.Context, bboltDelta, docDelta int64) error {
	if r.sr == nil || r.quota == nil {
		return nil
	}

	name := filepath.Base(r.config.repositoryDir)

	// Per-repository quota.
	repoQuota, err := r.sr.GetQuota(ctx, name)
	if err != nil {
		return err
	}
	if repoQuota.MaxSizeBytes > 0 {
		info, err := os.Stat(r.db.Path())
		if err != nil {
			return fmt.Errorf("stat bbolt db: %w", err)
		}
		docSize := r.quota.documentSizeBytes.Load()
		if info.Size()+docSize+bboltDelta+docDelta > repoQuota.MaxSizeBytes {
			return ErrQuotaExceeded
		}
	}

	// SuperRepository total quota (soft limit).
	totalQuota, err := r.sr.GetTotalQuota(ctx)
	if err != nil {
		return err
	}
	if totalQuota.MaxSizeBytes > 0 {
		if totalQuota.ActualSizeBytes+bboltDelta+docDelta > totalQuota.MaxSizeBytes {
			return ErrQuotaExceeded
		}
	}

	return nil
}

func calculateDocumentDBSize(repositoryDir string) (int64, error) {
	vaultDir := filepath.Join(repositoryDir, VaultDirName)

	// Check if vault directory exists
	if _, err := os.Stat(vaultDir); os.IsNotExist(err) {
		return 0, nil // No documents stored yet
	}

	var size int64
	err := filepath.Walk(vaultDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			// when counting size, if file not exist, just skip
			// this can happen if documents are being updated during the walk
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if info == nil || info.IsDir() {
			return nil
		}
		size += info.Size()
		return nil
	})
	if err != nil {
		return 0, err
	}
	return size, nil
}

// nextLogKey allocates the key for a new log entry using the bucket's
// built-in sequence, which is O(1) per append (#1497). Buckets whose entries
// were allocated by the former linear scan have no sequence set; it is
// initialized once from the highest existing key and the sequence then
// continues from there.
func nextLogKey(bucket *bbolt.Bucket) (uint64, *bbolt.Bucket, error) {
	if bucket.Sequence() == 0 {
		var max uint64
		if k, _ := bucket.Cursor().Last(); len(k) == 8 {
			max = binary.BigEndian.Uint64(k)
		}
		if err := bucket.SetSequence(max); err != nil {
			return 0, nil, fmt.Errorf("failed to set log sequence: %w", err)
		}
	}
	seq, err := bucket.NextSequence()
	if err != nil {
		return 0, nil, fmt.Errorf("failed to allocate log key: %w", err)
	}
	k := make([]byte, 8)
	binary.BigEndian.PutUint64(k, seq)
	entryBucket, err := bucket.CreateBucket(k)
	if err != nil {
		return 0, nil, fmt.Errorf("failed to create log entry bucket at key %d: %w", seq, err)
	}
	return seq, entryBucket, nil
}

func writeRepositoryLogEntry(bucket *bbolt.Bucket, fields map[string]string) error {
	_, entryBucket, err := nextLogKey(bucket)
	if err != nil {
		return err
	}
	for k, v := range fields {
		if err := entryBucket.Put([]byte(k), []byte(v)); err != nil {
			return err
		}
	}
	return nil
}

func (r *localFullRepository) DocumentSet(ctx context.Context, mimeType string, source *bufio.Reader) (Hash, error) {
	if err := r.enter(); err != nil {
		return emptyHash, err
	}
	defer r.leave()

	if r.quota != nil {
		r.quota.writeMu.Lock()
		defer r.quota.writeMu.Unlock()
	}

	// Step 0: Read content and compute hash
	var buf bytes.Buffer
	hasher := sha256.New()
	multiWriter := io.MultiWriter(&buf, hasher)

	written, err := io.Copy(multiWriter, source) // number of bytes read
	if err != nil {
		return emptyHash, fmt.Errorf("failed to read document for hashing: %w", err)
	}
	size := written

	var hash Hash
	copy(hash[:], hasher.Sum(nil))

	// Step 1: Prepare vault path
	vaultDir := filepath.Join(r.config.repositoryDir, VaultDirName)
	if err := os.MkdirAll(vaultDir, os.ModePerm); err != nil {
		return emptyHash, fmt.Errorf("failed to create vault directory: %w", err)
	}

	fullPath := vaultPath(vaultDir, hash)

	author := "default@semanticstep.net"
	if user := sstauth.SstUserInfoFromContext(ctx); user != nil && user.Email != "" {
		author = user.Email
	}

	// Step 2: Check if file exists
	if _, err := os.Stat(fullPath); err == nil {
		// Ensure document info exists
		if _, err := readDocumentInfo(r.db, hash); err != nil {
			_ = writeDocumentInfo(r.db, hash, &DocumentInfo{
				MIMEType:  mimeType,
				Author:    author,
				Timestamp: time.Now(),
			})
		}
		return hash, nil
	}

	// Step 2.5: Quota check before writing the vault file.
	if err := r.checkQuota(ctx, 0, size); err != nil {
		return emptyHash, err
	}

	// Step 3: Store file
	if err := storeStreamToVault(&buf, vaultDir, hash); err != nil {
		return emptyHash, fmt.Errorf("failed to store file: %w", err)
	}

	// Update document size counter to match physical state.
	if r.quota != nil {
		r.quota.documentSizeBytes.Add(size)
	}

	// Step 4: Store info
	docInfo := &DocumentInfo{
		MIMEType:  mimeType,
		Author:    author,
		Timestamp: time.Now(),
	}
	if err := writeDocumentInfo(r.db, hash, docInfo); err != nil {
		return emptyHash, fmt.Errorf("failed to write document info: %w", err)
	}

	// Step 5: Write upload log
	err = r.db.Update(func(tx *bbolt.Tx) error {
		repoLogBucket, err := tx.CreateBucketIfNotExists([]byte("log"))
		if err != nil {
			return err
		}

		fields := map[string]string{
			"type":       "upload_document",
			"message":    "upload document",
			"author":     docInfo.Author,
			"timestamp":  docInfo.Timestamp.UTC().Format(time.RFC3339),
			"mime_type":  docInfo.MIMEType,
			"hash":       hash.String(),
			"size_bytes": strconv.FormatInt(size, 10),
		}

		return writeRepositoryLogEntry(repoLogBucket, fields)
	})
	if err != nil {
		return emptyHash, fmt.Errorf("failed to write document upload log entry: %w", err)
	}

	return hash, nil
}

// Document retrieves the document and its metadata from the vault,
// writes the content to the provided writer (if not nil), and logs the download event when content is streamed.
func (r *localFullRepository) Document(ctx context.Context, hash Hash, target io.Writer) (*DocumentInfo, error) {
	if err := r.enter(); err != nil {
		return nil, err
	}
	defer r.leave()

	vaultDir := filepath.Join(r.config.repositoryDir, VaultDirName)
	fullPath := vaultPath(vaultDir, hash)

	// Step 1: Open the file
	file, err := os.Open(fullPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("document not found: %w", err)
		}
		return nil, fmt.Errorf("failed to open document: %w", err)
	}
	defer file.Close()

	// Step 1.1: Hydrate size via Stat
	var size int64
	if fi, statErr := file.Stat(); statErr == nil {
		size = fi.Size()
	}

	// Step 1.2: Stream file content only if target is provided
	if target != nil {
		if _, err := io.Copy(target, file); err != nil {
			return nil, fmt.Errorf("failed to write document to target: %w", err)
		}
	}

	// Step 2: Read document info (DB does not include Size)
	docInfo, err := readDocumentInfo(r.db, hash)
	if err != nil {
		return nil, fmt.Errorf("failed to retrieve document info: %w", err)
	}
	docInfo.Size = size // Populate Size at runtime

	// Step 3: If content was streamed, write download log
	if target != nil {
		if err := r.db.Update(func(tx *bbolt.Tx) error {
			repoLogBucket, err := tx.CreateBucketIfNotExists([]byte("log"))
			if err != nil {
				return err
			}

			fields := map[string]string{
				"type":       "download_document",
				"message":    "download document",
				"author":     docInfo.Author,
				"timestamp":  time.Now().UTC().Format(time.RFC3339),
				"mime_type":  docInfo.MIMEType,
				"hash":       hash.String(),
				"size_bytes": strconv.FormatInt(docInfo.Size, 10),
			}
			return writeRepositoryLogEntry(repoLogBucket, fields)
		}); err != nil {
			return nil, fmt.Errorf("failed to write document download log entry: %w", err)
		}
	}

	return docInfo, nil
}

func (r *localFullRepository) Documents(ctx context.Context) ([]DocumentInfo, error) {
	if err := r.enter(); err != nil {
		return nil, err
	}
	defer r.leave()

	var results []DocumentInfo

	// Read metadata (without Size) inside a short read transaction.
	err := r.db.View(func(tx *bbolt.Tx) error {
		root := tx.Bucket([]byte(documentInfoBucket))
		if root == nil {
			// No document info bucket yet.
			return nil
		}

		return root.ForEach(func(k, _ []byte) error {
			sub := root.Bucket(k)
			if sub == nil {
				return nil
			}

			hash, err := StringToHash(string(k))
			if err != nil {
				return fmt.Errorf("invalid document hash key %q: %w", k, err)
			}

			mime := sub.Get([]byte("mime_type"))
			author := sub.Get([]byte("author"))
			timestampRaw := sub.Get([]byte("timestamp"))
			if mime == nil || author == nil || timestampRaw == nil {
				// Skip incomplete records silently.
				return nil
			}

			timestamp, err := time.Parse(time.RFC3339, string(timestampRaw))
			if err != nil {
				return fmt.Errorf("invalid timestamp format for %q: %w", k, err)
			}

			classifications, err := readDocumentClassifications(sub)
			if err != nil {
				return err
			}
			results = append(results, DocumentInfo{
				Classifications: classifications,
				Hash:            hash,
				MIMEType:        string(mime),
				Author:          string(author),
				Timestamp:       timestamp.UTC(),
				// Size will be hydrated after the transaction.
			})
			return nil
		})
	})
	if err != nil {
		return nil, err
	}

	// Hydrate Size from the filesystem outside the DB transaction.
	vaultDir := filepath.Join(r.config.repositoryDir, VaultDirName)
	for i := range results {
		fullPath := vaultPath(vaultDir, results[i].Hash)
		if fi, statErr := os.Stat(fullPath); statErr == nil {
			results[i].Size = fi.Size()
		} else {
			// If the file is missing/corrupted, leave Size = 0.
		}
	}

	return results, nil
}

func (r *localFullRepository) ForDocuments(ctx context.Context, c func(d DocumentInfo) error) error {
	docs, err := r.Documents(ctx)
	if err != nil {
		return err
	}
	for _, d := range docs {
		if err := c(d); err != nil {
			return err
		}
	}
	return nil
}

func (r *localFullRepository) DocumentClassificationsSet(ctx context.Context, hash Hash, updates map[string]IRI) error {
	if err := r.enter(); err != nil {
		return err
	}
	defer r.leave()
	if err := ctx.Err(); err != nil {
		return err
	}
	encoded, err := encodeDocumentClassifications(updates)
	if err != nil {
		return err
	}
	return r.db.Update(func(tx *bbolt.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		root := tx.Bucket([]byte(documentInfoBucket))
		if root == nil {
			return wrapError(fmt.Errorf("document info not found for hash %s", hash))
		}
		sub := root.Bucket([]byte(hash.String()))
		if sub == nil {
			return wrapError(fmt.Errorf("document info not found for hash %s", hash))
		}
		for key, value := range encoded {
			var err error
			if value == nil {
				err = sub.Delete([]byte(key))
			} else {
				err = sub.Put([]byte(key), value)
			}
			if err != nil {
				return wrapError(err)
			}
		}
		return nil
	})
}

func (r *localFullRepository) DocumentDelete(ctx context.Context, hash Hash) error {
	if err := r.enter(); err != nil {
		return err
	}
	defer r.leave()

	if r.quota != nil {
		r.quota.writeMu.Lock()
		defer r.quota.writeMu.Unlock()
	}

	vaultDir := filepath.Join(r.config.repositoryDir, VaultDirName)
	filePath := vaultPath(vaultDir, hash)

	// Step 0: Stat before deletion (for logging size)
	var deletedSize int64
	var sizeBytes string
	if fi, err := os.Stat(filePath); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("document file not found for hash %s", hash.String())
		}
		return fmt.Errorf("failed to stat document file: %w", err)
	} else {
		deletedSize = fi.Size()
		sizeBytes = strconv.FormatInt(deletedSize, 10)
	}

	// Step 1: Delete the file
	if err := os.Remove(filePath); err != nil {
		return fmt.Errorf("failed to delete document file: %w", err)
	}

	// Update document size counter to match physical state.
	if r.quota != nil {
		r.quota.documentSizeBytes.Add(-deletedSize)
	}

	// Step 2: Delete metadata and write deletion log
	err := r.db.Update(func(tx *bbolt.Tx) error {
		author := "unknown"
		mimeType := "unknown"

		metaRoot := tx.Bucket([]byte(documentInfoBucket))
		if metaRoot != nil {
			sub := metaRoot.Bucket([]byte(hash.String()))
			if sub != nil {
				if a := sub.Get([]byte("author")); a != nil {
					author = string(a)
				}
				if m := sub.Get([]byte("mime_type")); m != nil {
					mimeType = string(m)
				}
				_ = metaRoot.DeleteBucket([]byte(hash.String()))
			}
		}

		// Write repository log entry
		repoLogBucket, err := tx.CreateBucketIfNotExists([]byte("log"))
		if err != nil {
			return err
		}

		fields := map[string]string{
			"type":       "delete_document",
			"message":    "delete document",
			"author":     author,
			"timestamp":  time.Now().UTC().Format(time.RFC3339),
			"mime_type":  mimeType,
			"hash":       hash.String(),
			"size_bytes": sizeBytes,
		}
		return writeRepositoryLogEntry(repoLogBucket, fields)
	})
	if err != nil {
		return fmt.Errorf("failed to delete metadata or write log: %w", err)
	}

	return nil
}

var errNamedGraphRevisionsOverBudget = errors.New("NamedGraphRevisions exceed the byte budget")

// namedGraphRevisionContents returns the stored content of each hash it holds, and the hashes it does not;
// it fails with errNamedGraphRevisionsOverBudget before copying more than budget bytes.
func (r *localFullRepository) namedGraphRevisionContents(hashes []Hash, budget int64) (contents [][]byte, missing []Hash, err error) {
	if err := r.enter(); err != nil {
		return nil, nil, err
	}
	defer r.leave()

	err = r.db.View(func(tx *bbolt.Tx) error {
		bucket := tx.Bucket(keyNamedGraphRevisions)
		for _, h := range hashes {
			var content []byte
			if bucket != nil {
				content = bucket.Get(h[:])
			}
			if content == nil {
				missing = append(missing, h)
				continue
			}
			if budget -= int64(len(content)); budget < 0 {
				return errNamedGraphRevisionsOverBudget
			}
			contents = append(contents, bytes.Clone(content))
		}
		return nil
	})
	return contents, missing, err
}

func (r *localFullRepository) ExtractSstFile(ctx context.Context, namedGraphRevision Hash, w io.Writer) error {
	if err := r.enter(); err != nil {
		return err
	}
	defer r.leave()

	return r.db.View(func(tx *bbolt.Tx) error {
		bucket := tx.Bucket([]byte("ngr"))
		if bucket == nil {
			return fmt.Errorf("bucket 'ngr' not found")
		}

		value := bucket.Get(namedGraphRevision[:])
		if value == nil {
			return fmt.Errorf("namedGraphRevision %x not found in 'ngr' bucket", namedGraphRevision)
		}

		_, err := w.Write(value)
		if err != nil {
			return fmt.Errorf("failed to write SST data to writer: %w", err)
		}

		return nil
	})
}

// SyncFrom synchronizes data from the source repository to this repository.
// It copies NamedGraphRevisions, DatasetRevisions, Datasets, Commits, and document_info.
// Options can be used to specify which datasets and branches to sync.
func (r *localFullRepository) SyncFrom(ctx context.Context, from Repository, options ...SyncOption) error {
	if err := r.enter(); err != nil {
		return err
	}
	defer r.leave()

	// Parse sync options
	opts := defaultSyncOptions()
	for _, option := range options {
		option(&opts)
	}

	switch from := from.(type) {
	case *localFullRepository:
		return r.syncFromLocal(ctx, from, opts)
	case *remoteRepository:
		return r.syncFromRemote(ctx, from, opts)
	}

	// Unsupported repository type
	return fmt.Errorf("syncing from %T is not yet implemented", from)
}

// parentCommitsFromCommitBucket returns parent commit hashes recorded for dsID in a commit.
func parentCommitsFromCommitBucket(commitBucket *bbolt.Bucket, dsID uuid.UUID) []Hash {
	dsKey := iDToPrefixedKey(dsID, commitDsPrefix)
	actualKey, v := commitBucket.Cursor().Seek(dsKey)
	if !bytes.Equal(actualKey, dsKey) || len(v) < len(hashT{}) {
		return nil
	}
	extra := v[len(hashT{}):]
	parents := make([]Hash, 0, len(extra)/len(hashT{}))
	for i := 0; i+len(hashT{}) <= len(extra); i += len(hashT{}) {
		var p Hash
		copy(p[:], extra[i:i+len(hashT{})])
		parents = append(parents, p)
	}
	return parents
}

// walkCommitAncestry visits start and all ancestors reachable via parent links for dsID.
// fn returns true to stop early.
func walkCommitAncestry(
	start Hash,
	dsID uuid.UUID,
	commitsBucket *bbolt.Bucket,
	fn func(commitHash Hash, commitBucket *bbolt.Bucket) bool,
) {
	if commitsBucket == nil {
		return
	}
	visited := make(map[Hash]struct{})
	queue := []Hash{start}
	for len(queue) > 0 {
		h := queue[0]
		queue = queue[1:]
		if _, seen := visited[h]; seen {
			continue
		}
		visited[h] = struct{}{}
		cb := commitsBucket.Bucket(h[:])
		if cb == nil {
			continue
		}
		if fn(h, cb) {
			return
		}
		queue = append(queue, parentCommitsFromCommitBucket(cb, dsID)...)
	}
}

// forEachBranchTip calls fn for each branch tip of dsID. If branchName is a specific
// branch, only that tip is used; otherwise every branch tip is used.
func forEachBranchTip(
	dsID uuid.UUID,
	branchName string,
	datasetsBucket *bbolt.Bucket,
	fn func(tip Hash),
) {
	dsBucket := datasetsBucket.Bucket(dsID[:])
	if dsBucket == nil {
		return
	}
	if !isAllBranches(branchName) {
		branchKey := bytesToRefKey(stringAsImmutableBytes(branchName), refBranchPrefix)
		if tipBytes := dsBucket.Get(branchKey); tipBytes != nil {
			fn(BytesToHash(tipBytes))
		}
		return
	}
	_ = dsBucket.ForEach(func(k, v []byte) error {
		if len(k) > 1 && k[0] == byte(refBranchPrefix) {
			fn(BytesToHash(v))
		}
		return nil
	})
}

// datasetRevisionHashFromCommit returns the DatasetRevision hash for dsID in a commit, if present.
func datasetRevisionHashFromCommit(commitBucket *bbolt.Bucket, dsID uuid.UUID) (Hash, bool) {
	dsKey := iDToPrefixedKey(dsID, commitDsPrefix)
	actualKey, v := commitBucket.Cursor().Seek(dsKey)
	if !bytes.Equal(actualKey, dsKey) || len(v) < len(hashT{}) {
		return Hash{}, false
	}
	return BytesToHash(v[:len(hashT{})]), true
}

// isNamedGraphRevisionForDatasets checks if a NamedGraphRevision belongs to any of the specified datasets.
// It does this by checking if the NamedGraphRevision hash is referenced in any DatasetRevision of the specified datasets.
// If branchName is specified, checks the tip and all ancestor commits of that branch.
func isNamedGraphRevisionForDatasets(
	ngRevisionHash Hash,
	datasetIDSet map[uuid.UUID]struct{},
	branchName string,
	dsrBucket *bbolt.Bucket,
	datasetsBucket *bbolt.Bucket,
	commitsBucket *bbolt.Bucket,
) bool {
	if datasetIDSet == nil && isAllBranches(branchName) {
		return true // No filter, include all
	}

	found := false

	// Determine which datasets to check
	datasetsToCheck := datasetIDSet
	if datasetsToCheck == nil {
		// If no dataset filter, check all datasets
		datasetsToCheck = make(map[uuid.UUID]struct{})
		datasetsBucket.ForEach(func(k, v []byte) error {
			if datasetsBucket.Bucket(k) != nil {
				datasetsToCheck[uuid.UUID(k)] = struct{}{}
			}
			return nil
		})
	}

	ngrReferencedInCommit := func(_ Hash, commitBucket *bbolt.Bucket, dsID uuid.UUID) bool {
		dsRevisionHash, ok := datasetRevisionHashFromCommit(commitBucket, dsID)
		if !ok {
			return false
		}
		dsrSubBucket := dsrBucket.Bucket(dsRevisionHash[:])
		if dsrSubBucket == nil {
			return false
		}
		hit := false
		_ = dsrSubBucket.ForEach(func(dsrK, dsrV []byte) error {
			if (len(dsrK) == 1 && dsrK[0] == '\x00') || (len(dsrK) > 1 && dsrK[0] == '\x01') {
				if bytes.Equal(dsrV, ngRevisionHash[:]) {
					hit = true
					return nil
				}
			}
			return nil
		})
		return hit
	}

	for dsID := range datasetsToCheck {
		if found {
			break
		}
		forEachBranchTip(dsID, branchName, datasetsBucket, func(tip Hash) {
			if found {
				return
			}
			walkCommitAncestry(tip, dsID, commitsBucket, func(h Hash, cb *bbolt.Bucket) bool {
				if ngrReferencedInCommit(h, cb, dsID) {
					found = true
					return true
				}
				return false
			})
		})
	}

	return found
}

// isDatasetRevisionForDatasets checks if a DatasetRevision belongs to any of the specified datasets.
// It does this by checking if the DatasetRevision hash is used in any commit of the specified datasets.
// If branchName is specified, checks the tip and all ancestor commits of that branch.
func isDatasetRevisionForDatasets(
	dsRevisionHash Hash,
	datasetIDSet map[uuid.UUID]struct{},
	branchName string,
	datasetsBucket *bbolt.Bucket,
	commitsBucket *bbolt.Bucket,
) bool {
	if datasetIDSet == nil && isAllBranches(branchName) {
		return true // No filter, include all
	}

	found := false

	// Determine which datasets to check
	datasetsToCheck := datasetIDSet
	if datasetsToCheck == nil {
		// If no dataset filter, check all datasets
		datasetsToCheck = make(map[uuid.UUID]struct{})
		datasetsBucket.ForEach(func(k, v []byte) error {
			if datasetsBucket.Bucket(k) != nil {
				datasetsToCheck[uuid.UUID(k)] = struct{}{}
			}
			return nil
		})
	}

	for dsID := range datasetsToCheck {
		if found {
			break
		}
		forEachBranchTip(dsID, branchName, datasetsBucket, func(tip Hash) {
			if found {
				return
			}
			walkCommitAncestry(tip, dsID, commitsBucket, func(_ Hash, commitBucket *bbolt.Bucket) bool {
				rev, ok := datasetRevisionHashFromCommit(commitBucket, dsID)
				if ok && rev == dsRevisionHash {
					found = true
					return true
				}
				return false
			})
		})
	}

	return found
}

// syncFromRemote synchronizes data from a RemoteRepository to this LocalFullRepository via gRPC.
func (r *localFullRepository) syncFromRemote(ctx context.Context, fromRemote *remoteRepository, syncOpts SyncOptions) error {
	datasetIDs := syncOpts.DatasetIDs
	branchName := syncOpts.BranchName

	// Setup authentication
	var grpcOpts []grpc.CallOption
	authProvider := sstauth.AuthProviderFromContext(ctx)
	if p, ok := authProvider.(sstauth.Provider); ok {
		token, err := p.Oauth2Token()
		if err != nil {
			return fmt.Errorf("failed to get oauth token: %w", err)
		}
		if token != nil && token.AccessToken != "" {
			grpcOpts = append(grpcOpts, grpc.PerRPCCredentials(oauth.NewOauthAccess(token)))
		}
	}

	// Prepare metadata with dataset IDs and branch name
	metadata := &bboltproto.SyncToMetadata{
		BranchName:       branchName,
		RepoName:         fromRemote.repoName,
		AcceptsContinued: true,
	}
	if len(datasetIDs) > 0 {
		metadata.DatasetIds = make([][]byte, len(datasetIDs))
		for i, dsID := range datasetIDs {
			metadata.DatasetIds[i] = dsID[:]
		}
	}

	// Create gRPC stream to receive bucket data from server
	GlobalLogger.Debug("gRPC dsClient call SyncTo")
	stream, err := fromRemote.dsClient.SyncTo(ctx, &bboltproto.SyncToRequest{
		Metadata: metadata,
	}, grpcOpts...)
	if err != nil {
		return fmt.Errorf("failed to initiate SyncTo stream: %w", err)
	}
	stream = syncToPieceJoiner{stream}

	// Filtering is done server-side in SyncTo; do not re-filter on the client with an incomplete dataset set.
	return r.receiveSync(ctx, fromRemote, syncOpts, func(receiver *syncReceiver[*bboltproto.SyncToBucketData]) error {
		for {
			resp, err := stream.Recv()
			if errors.Is(err, io.EOF) {
				return nil
			}
			if err != nil {
				return fmt.Errorf("failed to receive sync data: %w", err)
			}

			switch data := resp.Data.(type) {
			case *bboltproto.SyncToResponse_BucketData:
				if err := receiver.receive(data.BucketData); err != nil {
					return fmt.Errorf("failed to process bucket data: %w", err)
				}

			case *bboltproto.SyncToResponse_Complete:
				complete := data.Complete
				GlobalLogger.Debug(
					"SyncTo completed",
					zap.Int32("namedGraphRevisions", complete.NamedGraphRevisionsSynced),
					zap.Int32("datasetRevisions", complete.DatasetRevisionsSynced),
					zap.Int32("datasets", complete.DatasetsSynced),
					zap.Int32("commits", complete.CommitsSynced),
					zap.Int32("documentInfo", complete.DocumentInfoSynced),
				)
				return nil
			}
		}
	})
}

// syncFromLocal synchronizes data from another LocalFullRepository, sending it as SyncTo would so it meets the same checks.
func (r *localFullRepository) syncFromLocal(ctx context.Context, fromLocal *localFullRepository, syncOpts SyncOptions) error {
	return r.receiveSync(ctx, fromLocal, syncOpts, func(receiver *syncReceiver[*bboltproto.SyncToBucketData]) error {
		err := streamBucketsToClient(fromLocal.db, syncToReceiverSender{receiver}, &bboltproto.SyncToComplete{}, syncOpts.DatasetIDs, syncOpts.BranchName)
		if err != nil {
			return fmt.Errorf("failed to process bucket data: %w", err)
		}
		return nil
	})
}

// receiveSync stores what feed passes its receiver, then fetches the documents it names from source and updates the index, log and summary.
func (r *localFullRepository) receiveSync(
	ctx context.Context,
	source Repository,
	syncOpts SyncOptions,
	feed func(*syncReceiver[*bboltproto.SyncToBucketData]) error,
) error {
	branchName := syncOpts.BranchName
	primarySet := primaryDatasetSet(syncOpts.DatasetIDs)

	// Track document_info hashes that need file sync
	documentHashesToSync := make(map[string]bool)

	// Track dataset IDs whose master branch was updated and need a Bleve re-index.
	dsIDsToReindex := make(map[uuid.UUID]struct{})

	existingDSRs, err := snapshotExistingDSRs(r.db)
	if err != nil {
		return fmt.Errorf("failed to snapshot existing dataset revisions: %w", err)
	}

	receiver := newSyncReceiver(r.db, func(tx *bbolt.Tx, bd *bboltproto.SyncToBucketData) error {
		var reindexID uuid.UUID
		err := applySyncedEntry(tx, bd, nil, documentHashesToSync, primarySet, branchName, &reindexID)
		if reindexID != uuid.Nil {
			dsIDsToReindex[reindexID] = struct{}{}
		}
		return err
	}, func(id uuid.UUID) { dsIDsToReindex[id] = struct{}{} })
	defer receiver.discard()

	if err := feed(receiver); err != nil {
		return err
	}
	if err := receiver.finish(); err != nil {
		return fmt.Errorf("failed to process bucket data: %w", err)
	}

	if err := r.syncDocumentFiles(ctx, source, documentHashesToSync); err != nil {
		GlobalLogger.Warn("failed to sync some document files", zap.Error(err))
		// Don't fail the entire sync if some files fail
	}

	// Update Bleve index for datasets whose master branch changed.
	if r.config.bleveIndexUpdater != nil {
		for id := range dsIDsToReindex {
			r.config.bleveIndexUpdater.updateAfterSync(ctx, r, id, DefaultBranch)
		}
	}

	if err := writeSyncFromLogAfterSync(ctx, r, source.URL(), existingDSRs, branchName); err != nil {
		return fmt.Errorf("failed to write sync_from log entry: %w", err)
	}
	if err := fillSyncFromSummary(r.db, existingDSRs, branchName, syncOpts.DatasetIDs, syncOpts.Summary); err != nil {
		return fmt.Errorf("failed to collect sync_from summary: %w", err)
	}

	return nil
}

// syncDocumentFiles copies the files of documentHashes missing from this vault from source.
func (r *localFullRepository) syncDocumentFiles(ctx context.Context, source Repository, documentHashes map[string]bool) error {
	vaultDir := filepath.Join(r.config.repositoryDir, VaultDirName)
	if err := os.MkdirAll(vaultDir, os.ModePerm); err != nil {
		return fmt.Errorf("failed to create vault directory: %w", err)
	}

	for hashStr := range documentHashes {
		hash, err := StringToHash(hashStr)
		if err != nil {
			GlobalLogger.Warn("invalid document hash during sync", zap.String("hash", hashStr), zap.Error(err))
			continue
		}

		// Check if file already exists in target
		fullPath := vaultPath(vaultDir, hash)
		if _, err := os.Stat(fullPath); err == nil {
			// File already exists, skip
			continue
		}

		// Read document from source repository
		var buf bytes.Buffer
		docInfo, err := source.Document(ctx, hash, &buf)
		if err != nil {
			GlobalLogger.Warn("failed to read document from source repository during sync",
				zap.Error(err),
				zap.String("hash", hash.String()))
			continue // Skip this document but continue with others
		}

		// Write document to target repository vault
		if err := storeStreamToVault(&buf, vaultDir, hash); err != nil {
			GlobalLogger.Warn("failed to store document to target vault during sync",
				zap.Error(err),
				zap.String("hash", hash.String()))
			continue // Skip this document but continue with others
		}

		GlobalLogger.Debug("synced document file",
			zap.String("hash", hash.String()),
			zap.String("mime_type", docInfo.MIMEType))
	}

	return nil
}

// isCommitForDatasets checks if a Commit contains any of the specified datasets.
// It does this by checking if the commit bucket contains entries for the specified datasets.
func isCommitForDatasets(
	commitHash Hash,
	datasetIDSet map[uuid.UUID]struct{},
	commitBucket *bbolt.Bucket,
) bool {
	if datasetIDSet == nil {
		return true // No filter, include all
	}

	found := false

	// Check if commit contains any of the specified datasets
	// Key format in commit: \x00 + dataset UUID, value is DatasetRevision hash
	commitBucket.ForEach(func(k, v []byte) error {
		if found {
			return nil // Already found, skip
		}
		if len(k) > 1 && k[0] == commitDsPrefix {
			dsID := uuid.UUID(k[1:])
			if _, ok := datasetIDSet[dsID]; ok {
				found = true
				return nil
			}
		}
		return nil
	})

	return found
}

// isCommitInBranch checks if a commit belongs to the specified branch history.
// A commit matches if it is the branch tip or any ancestor reachable via parent
// links for a dataset that has that branch (optionally restricted by datasetIDSet).
func isCommitInBranch(
	commitHash Hash,
	branchName string,
	datasetIDSet map[uuid.UUID]struct{},
	datasetsBucket *bbolt.Bucket,
	commitsBucket *bbolt.Bucket,
) bool {
	if isAllBranches(branchName) {
		return true // All branches, include all commits
	}
	if datasetsBucket == nil || commitsBucket == nil {
		return false
	}

	found := false
	_ = datasetsBucket.ForEach(func(k, v []byte) error {
		if found {
			return nil
		}
		if datasetsBucket.Bucket(k) == nil {
			return nil
		}

		dsID := uuid.UUID(k)
		if datasetIDSet != nil {
			if _, ok := datasetIDSet[dsID]; !ok {
				return nil
			}
		}

		forEachBranchTip(dsID, branchName, datasetsBucket, func(tip Hash) {
			if found {
				return
			}
			walkCommitAncestry(tip, dsID, commitsBucket, func(h Hash, _ *bbolt.Bucket) bool {
				if h == commitHash {
					found = true
					return true
				}
				return false
			})
		})
		return nil
	})

	return found
}
