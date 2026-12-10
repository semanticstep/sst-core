// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bytes"
	"fmt"

	"github.com/semanticstep/sst-core/bboltproto"
	"github.com/google/uuid"
	"go.etcd.io/bbolt"
	"go.uber.org/zap"
)

// syncObjectWriter receives objects during filtered SyncFrom DFS walks.
// Implementations either apply into a target repository or stream gRPC bucket data.
type syncObjectWriter interface {
	writeNGR(key, value []byte) error
	writeDSREntry(dsrHash, subKey, subValue []byte) error
	writeCommitEntry(commitHash, subKey, subValue []byte) error
	writeDatasetEntry(dsID uuid.UUID, subKey, subValue []byte) error
	// applyPrimaryBranchRef installs sourceWins branch tip for a primary dataset.
	applyPrimaryBranchRef(dsID uuid.UUID, branchName string, tip []byte) (masterUpdated bool, err error)
	// applyImportLeafRef stores an imported tip as a leaf (no named branch).
	applyImportLeafRef(dsID uuid.UUID, tip []byte) error
}

type dfsVisitKey struct {
	dsID   uuid.UUID
	commit Hash
}

// syncFilteredDFS walks each primary dataset's selected branch tip(s).
// Every encountered Commit is synced as a complete closure: all Datasets recorded
// in the Commit, their parent Commits, and owl:imports. Primary branch refs use
// source-wins; co-committed and imported Datasets get leaves only.
func syncFilteredDFS(
	fromTx *bbolt.Tx,
	primaryIDs []uuid.UUID,
	branchName string,
	w syncObjectWriter,
) (dsIDsToReindex []uuid.UUID, err error) {
	datasetsBucket := fromTx.Bucket(keyDatasets)
	commitsBucket := fromTx.Bucket(keyCommits)
	dsrBucket := fromTx.Bucket(keyDatasetRevisions)
	ngrBucket := fromTx.Bucket(keyNamedGraphRevisions)
	if datasetsBucket == nil || commitsBucket == nil || dsrBucket == nil {
		return nil, nil
	}

	visited := make(map[dfsVisitKey]struct{})
	reindex := make(map[uuid.UUID]struct{})
	primarySet := primaryDatasetSet(primaryIDs)

	for _, dsID := range primaryIDs {
		dsBucket := datasetsBucket.Bucket(dsID[:])
		if dsBucket == nil {
			continue
		}
		// Copy IRI metadata if present.
		if iri := dsBucket.Get([]byte{dsIRIPrefix}); len(iri) > 0 {
			if err := w.writeDatasetEntry(dsID, []byte{dsIRIPrefix}, iri); err != nil {
				return nil, err
			}
		}

		tips := collectBranchTips(dsBucket, branchName)
		for _, tip := range tips {
			if err := syncCommitChainDFS(
				fromTx, datasetsBucket, commitsBucket, dsrBucket, ngrBucket,
				dsID, tip.commit, primarySet, visited, w,
			); err != nil {
				return nil, err
			}
			masterUpdated, err := w.applyPrimaryBranchRef(dsID, tip.branch, tip.commit[:])
			if err != nil {
				return nil, err
			}
			if masterUpdated {
				reindex[dsID] = struct{}{}
			}
		}
	}

	for id := range reindex {
		dsIDsToReindex = append(dsIDsToReindex, id)
	}
	return dsIDsToReindex, nil
}

type branchTip struct {
	branch string
	commit Hash
}

func collectBranchTips(dsBucket *bbolt.Bucket, branchName string) []branchTip {
	var tips []branchTip
	if !isAllBranches(branchName) {
		branchKey := bytesToRefKey(stringAsImmutableBytes(branchName), refBranchPrefix)
		if v := dsBucket.Get(branchKey); v != nil {
			tips = append(tips, branchTip{branch: branchName, commit: BytesToHash(v)})
		}
		return tips
	}
	_ = dsBucket.ForEach(func(k, v []byte) error {
		if len(k) > 1 && k[0] == byte(refBranchPrefix) {
			tips = append(tips, branchTip{branch: string(k[1:]), commit: BytesToHash(v)})
		}
		return nil
	})
	return tips
}

// syncCommitChainDFS syncs one Commit for dsID as a complete closure: sibling
// Datasets recorded in the Commit, owl:imports, this Dataset's NGR/DSR, the
// full Commit record, then parent Commits. Non-primary Datasets get leaves only.
func syncCommitChainDFS(
	fromTx *bbolt.Tx,
	datasetsBucket, commitsBucket, dsrBucket, ngrBucket *bbolt.Bucket,
	dsID uuid.UUID,
	commitHash Hash,
	primarySet map[uuid.UUID]struct{},
	visited map[dfsVisitKey]struct{},
	w syncObjectWriter,
) error {
	key := dfsVisitKey{dsID: dsID, commit: commitHash}
	if _, ok := visited[key]; ok {
		return nil
	}
	visited[key] = struct{}{}

	commitBucket := commitsBucket.Bucket(commitHash[:])
	if commitBucket == nil {
		return fmt.Errorf("commit %s not found for dataset %s", commitHash, dsID)
	}

	if dsBucket := datasetsBucket.Bucket(dsID[:]); dsBucket != nil {
		if iri := dsBucket.Get([]byte{dsIRIPrefix}); len(iri) > 0 {
			if err := w.writeDatasetEntry(dsID, []byte{dsIRIPrefix}, iri); err != nil {
				return err
			}
		}
	}

	// Sibling Datasets recorded in this Commit (not owl:imports).
	var siblingErr error
	_ = commitBucket.ForEach(func(k, _ []byte) error {
		if siblingErr != nil {
			return nil
		}
		if len(k) != 1+len(uuid.UUID{}) || k[0] != commitDsPrefix {
			return nil
		}
		otherID := uuid.UUID(k[1:])
		if otherID == dsID {
			return nil
		}
		if err := syncCommitChainDFS(
			fromTx, datasetsBucket, commitsBucket, dsrBucket, ngrBucket,
			otherID, commitHash, primarySet, visited, w,
		); err != nil {
			siblingErr = err
			return nil
		}
		if err := applyNonPrimaryLeaf(w, primarySet, otherID, commitHash[:]); err != nil {
			siblingErr = err
		}
		return nil
	})
	if siblingErr != nil {
		return siblingErr
	}

	dsrHash, ok := datasetRevisionHashFromCommit(commitBucket, dsID)
	if !ok {
		return fmt.Errorf("dataset revision missing in commit %s for dataset %s", commitHash, dsID)
	}

	dsrSub := dsrBucket.Bucket(dsrHash[:])
	if dsrSub == nil {
		return fmt.Errorf("dataset revision %s not found", dsrHash)
	}

	// Copy import dataset IRI metadata when present.
	_ = dsrSub.ForEach(func(k, v []byte) error {
		if len(k) > 1 && k[0] == '\x00' {
			importedID := uuid.UUID(k[1:])
			if impDS := datasetsBucket.Bucket(importedID[:]); impDS != nil {
				if iri := impDS.Get([]byte{dsIRIPrefix}); len(iri) > 0 {
					_ = w.writeDatasetEntry(importedID, []byte{dsIRIPrefix}, iri)
				}
			}
		}
		return nil
	})

	// 1. DFS imports pinned by this DSR.
	var importErr error
	_ = dsrSub.ForEach(func(k, v []byte) error {
		if importErr != nil {
			return nil
		}
		if len(k) <= 1 || k[0] != '\x00' {
			return nil
		}
		importedID := uuid.UUID(k[1:])
		importedDSR := BytesToHash(v)
		impCommits, err := findCommitHashesForDatasetRevision(fromTx, importedID, importedDSR)
		if err != nil {
			importErr = fmt.Errorf("resolve commit for imported dataset %s revision %s: %w", importedID, importedDSR, err)
			return nil
		}
		for _, impCommit := range impCommits {
			if err := syncCommitChainDFS(
				fromTx, datasetsBucket, commitsBucket, dsrBucket, ngrBucket,
				importedID, impCommit, primarySet, visited, w,
			); err != nil {
				importErr = err
				return nil
			}
			if err := applyNonPrimaryLeaf(w, primarySet, importedID, impCommit[:]); err != nil {
				importErr = err
				return nil
			}
		}
		return nil
	})
	if importErr != nil {
		return importErr
	}

	// 2. NGR blobs referenced by this DSR.
	if err := syncNGRFromDSR(ngrBucket, dsrSub, w); err != nil {
		return err
	}

	// 3. DSR entries.
	if err := dsrSub.ForEach(func(sk, sv []byte) error {
		return w.writeDSREntry(dsrHash[:], sk, sv)
	}); err != nil {
		return err
	}

	// 4. Commit entries.
	if err := commitBucket.ForEach(func(sk, sv []byte) error {
		return w.writeCommitEntry(commitHash[:], sk, sv)
	}); err != nil {
		return err
	}

	// 5. Parent ancestry (every Dataset in the closure, not only primaries).
	for _, parent := range parentCommitsFromCommitBucket(commitBucket, dsID) {
		if err := syncCommitChainDFS(
			fromTx, datasetsBucket, commitsBucket, dsrBucket, ngrBucket,
			dsID, parent, primarySet, visited, w,
		); err != nil {
			return err
		}
	}
	return nil
}

func applyNonPrimaryLeaf(w syncObjectWriter, primarySet map[uuid.UUID]struct{}, dsID uuid.UUID, commit []byte) error {
	if _, ok := primarySet[dsID]; ok {
		return nil
	}
	return w.applyImportLeafRef(dsID, commit)
}

func syncNGRFromDSR(ngrBucket *bbolt.Bucket, dsrSub *bbolt.Bucket, w syncObjectWriter) error {
	if ngrBucket == nil || dsrSub == nil {
		return nil
	}
	return dsrSub.ForEach(func(k, v []byte) error {
		isDefaultNG := len(k) == 1 && k[0] == '\x00'
		isAllNG := len(k) > 1 && k[0] == '\x01'
		if !isDefaultNG && !isAllNG {
			return nil
		}
		if len(v) == 0 {
			return nil
		}
		content := ngrBucket.Get(v)
		if content == nil {
			// Only the empty revision may lack stored content; any other is missing and is not sent.
			if !bytes.Equal(v, emptyHash[:]) {
				GlobalLogger.Warn("sync skips a NamedGraphRevision missing from the Repository", zap.String("revision", BytesToHash(v).String()))
				return nil
			}
			content = []byte{}
		}
		return w.writeNGR(v, content)
	})
}

// --- SyncFrom stream writer (local → remote) ---

type syncFromStreamWriter struct {
	stream bboltproto.DatasetService_SyncFromClient
}

func (w *syncFromStreamWriter) writeNGR(key, value []byte) error {
	return w.stream.Send(&bboltproto.SyncFromRequest{
		Data: &bboltproto.SyncFromRequest_BucketData{
			BucketData: &bboltproto.SyncFromBucketData{
				BucketName: "ngr",
				Key:        key,
				Value:      value,
				IsBucket:   false,
			},
		},
	})
}

func (w *syncFromStreamWriter) writeDSREntry(dsrHash, subKey, subValue []byte) error {
	return w.stream.Send(&bboltproto.SyncFromRequest{
		Data: &bboltproto.SyncFromRequest_BucketData{
			BucketData: &bboltproto.SyncFromBucketData{
				BucketName: "dsr",
				Key:        dsrHash,
				IsBucket:   true,
				SubKey:     subKey,
				SubValue:   subValue,
			},
		},
	})
}

func (w *syncFromStreamWriter) writeCommitEntry(commitHash, subKey, subValue []byte) error {
	return w.stream.Send(&bboltproto.SyncFromRequest{
		Data: &bboltproto.SyncFromRequest_BucketData{
			BucketData: &bboltproto.SyncFromBucketData{
				BucketName: "c",
				Key:        commitHash,
				IsBucket:   true,
				SubKey:     subKey,
				SubValue:   subValue,
			},
		},
	})
}

func (w *syncFromStreamWriter) writeDatasetEntry(dsID uuid.UUID, subKey, subValue []byte) error {
	return w.stream.Send(&bboltproto.SyncFromRequest{
		Data: &bboltproto.SyncFromRequest_BucketData{
			BucketData: &bboltproto.SyncFromBucketData{
				BucketName: "ds",
				Key:        dsID[:],
				IsBucket:   true,
				SubKey:     subKey,
				SubValue:   subValue,
			},
		},
	})
}

func (w *syncFromStreamWriter) applyPrimaryBranchRef(dsID uuid.UUID, branchName string, tip []byte) (bool, error) {
	branchKey := bytesToRefKey(stringAsImmutableBytes(branchName), refBranchPrefix)
	err := w.writeDatasetEntry(dsID, branchKey, tip)
	return branchName == DefaultBranch, err
}

func (w *syncFromStreamWriter) applyImportLeafRef(dsID uuid.UUID, tip []byte) error {
	unnamedRefKey := bytesToRefKey(tip, refUnnamedCommitPrefix)
	return w.writeDatasetEntry(dsID, unnamedRefKey, tip)
}

// --- SyncTo stream writer (server → client) ---

type syncToStreamWriter struct {
	stream syncToSender
	stats  *bboltproto.SyncToComplete
}

func (w *syncToStreamWriter) writeNGR(key, value []byte) error {
	err := w.stream.Send(&bboltproto.SyncToResponse{
		Data: &bboltproto.SyncToResponse_BucketData{
			BucketData: &bboltproto.SyncToBucketData{
				BucketName: "ngr",
				Key:        key,
				Value:      value,
				IsBucket:   false,
			},
		},
	})
	if err == nil && w.stats != nil {
		w.stats.NamedGraphRevisionsSynced++
	}
	return err
}

func (w *syncToStreamWriter) writeDSREntry(dsrHash, subKey, subValue []byte) error {
	err := w.stream.Send(&bboltproto.SyncToResponse{
		Data: &bboltproto.SyncToResponse_BucketData{
			BucketData: &bboltproto.SyncToBucketData{
				BucketName: "dsr",
				Key:        dsrHash,
				IsBucket:   true,
				SubKey:     subKey,
				SubValue:   subValue,
			},
		},
	})
	if err == nil && w.stats != nil {
		w.stats.DatasetRevisionsSynced++
	}
	return err
}

func (w *syncToStreamWriter) writeCommitEntry(commitHash, subKey, subValue []byte) error {
	err := w.stream.Send(&bboltproto.SyncToResponse{
		Data: &bboltproto.SyncToResponse_BucketData{
			BucketData: &bboltproto.SyncToBucketData{
				BucketName: "c",
				Key:        commitHash,
				IsBucket:   true,
				SubKey:     subKey,
				SubValue:   subValue,
			},
		},
	})
	if err == nil && w.stats != nil {
		w.stats.CommitsSynced++
	}
	return err
}

func (w *syncToStreamWriter) writeDatasetEntry(dsID uuid.UUID, subKey, subValue []byte) error {
	err := w.stream.Send(&bboltproto.SyncToResponse{
		Data: &bboltproto.SyncToResponse_BucketData{
			BucketData: &bboltproto.SyncToBucketData{
				BucketName: "ds",
				Key:        dsID[:],
				IsBucket:   true,
				SubKey:     subKey,
				SubValue:   subValue,
			},
		},
	})
	if err == nil && w.stats != nil {
		w.stats.DatasetsSynced++
	}
	return err
}

func (w *syncToStreamWriter) applyPrimaryBranchRef(dsID uuid.UUID, branchName string, tip []byte) (bool, error) {
	branchKey := bytesToRefKey(stringAsImmutableBytes(branchName), refBranchPrefix)
	err := w.writeDatasetEntry(dsID, branchKey, tip)
	return branchName == DefaultBranch, err
}

func (w *syncToStreamWriter) applyImportLeafRef(dsID uuid.UUID, tip []byte) error {
	unnamedRefKey := bytesToRefKey(tip, refUnnamedCommitPrefix)
	return w.writeDatasetEntry(dsID, unnamedRefKey, tip)
}
