// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/semanticstep/sst-core/bboltproto"
	"github.com/semanticstep/sst-core/sstauth"
	"github.com/google/uuid"
	"go.etcd.io/bbolt"
)

type syncFromAffectedEntry struct {
	datasetIRI string
	branch     string
	dsRevision string
}

func snapshotExistingDSRs(db *bbolt.DB) (map[Hash]struct{}, error) {
	snapshot := make(map[Hash]struct{})
	err := db.View(func(tx *bbolt.Tx) error {
		bucket := tx.Bucket(keyDatasetRevisions)
		if bucket == nil {
			return nil
		}
		return bucket.ForEach(func(k, _ []byte) error {
			if bucket.Bucket(k) != nil {
				snapshot[BytesToHash(k)] = struct{}{}
			}
			return nil
		})
	})
	return snapshot, err
}

func dsRevisionFromCommit(commitsBucket *bbolt.Bucket, dsID uuid.UUID, commitHash Hash) (Hash, bool) {
	if commitsBucket == nil {
		return emptyHash, false
	}
	commitBucket := commitsBucket.Bucket(commitHash[:])
	if commitBucket == nil {
		return emptyHash, false
	}
	dsKey := iDToPrefixedKey(dsID, commitDsPrefix)
	dsHash := commitBucket.Get(dsKey)
	if dsHash == nil || len(dsHash) < len(hashT{}) {
		return emptyHash, false
	}
	return BytesToHash(dsHash[:len(hashT{})]), true
}

func collectSyncFromAffectedEntries(
	tx *bbolt.Tx,
	existingDSRs map[Hash]struct{},
	branchName string,
) ([]syncFromAffectedEntry, error) {
	dsrBucket := tx.Bucket(keyDatasetRevisions)
	datasetsBucket := tx.Bucket(keyDatasets)
	commitsBucket := tx.Bucket(keyCommits)
	if dsrBucket == nil || datasetsBucket == nil {
		return nil, nil
	}

	newDSRs := make(map[Hash]struct{})
	if err := dsrBucket.ForEach(func(k, _ []byte) error {
		if dsrBucket.Bucket(k) == nil {
			return nil
		}
		h := BytesToHash(k)
		if _, existed := existingDSRs[h]; !existed {
			newDSRs[h] = struct{}{}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if len(newDSRs) == 0 {
		return nil, nil
	}

	datasetsToScan := make(map[uuid.UUID]struct{})
	if err := datasetsBucket.ForEach(func(k, _ []byte) error {
		if datasetsBucket.Bucket(k) != nil {
			datasetsToScan[uuid.UUID(k)] = struct{}{}
		}
		return nil
	}); err != nil {
		return nil, err
	}

	seen := make(map[string]struct{})
	var entries []syncFromAffectedEntry

	for dsID := range datasetsToScan {
		dsBucket := datasetsBucket.Bucket(dsID[:])
		if dsBucket == nil {
			continue
		}
		datasetIRI := getDatasetIRI(dsBucket, dsID)
		if datasetIRI == "" {
			datasetIRI = dsID.URN()
		}

		if err := dsBucket.ForEach(func(k, v []byte) error {
			if len(k) == 0 {
				return nil
			}

			var branch string
			switch refPrefix(k[0]) {
			case refBranchPrefix:
				branch = string(k[1:])
				if !isAllBranches(branchName) && branch != branchName {
					return nil
				}
			case refUnnamedCommitPrefix:
				if !isAllBranches(branchName) {
					return nil
				}
				branch = "leaf"
			default:
				if k[0] == dsIRIPrefix {
					return nil
				}
				return nil
			}

			if len(v) != len(Hash{}) {
				return nil
			}
			commitHash := BytesToHash(v)
			dsRevision, ok := dsRevisionFromCommit(commitsBucket, dsID, commitHash)
			if !ok {
				return nil
			}
			if _, isNew := newDSRs[dsRevision]; !isNew {
				return nil
			}

			key := fmt.Sprintf("%s\x00%s\x00%s", datasetIRI, branch, dsRevision.String())
			if _, dup := seen[key]; dup {
				return nil
			}
			seen[key] = struct{}{}
			entries = append(entries, syncFromAffectedEntry{
				datasetIRI: datasetIRI,
				branch:     branch,
				dsRevision: dsRevision.String(),
			})
			return nil
		}); err != nil {
			return nil, err
		}
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].datasetIRI != entries[j].datasetIRI {
			return entries[i].datasetIRI < entries[j].datasetIRI
		}
		if entries[i].branch != entries[j].branch {
			return entries[i].branch < entries[j].branch
		}
		return entries[i].dsRevision < entries[j].dsRevision
	})

	return entries, nil
}

func writeSyncFromLogEntry(ctx context.Context, db *bbolt.DB, fromRepoURL string, affected []syncFromAffectedEntry) error {
	if len(affected) == 0 {
		return nil
	}

	author := "default@semanticstep.net"
	if u := sstauth.SstUserInfoFromContext(ctx); u != nil && u.Email != "" {
		author = u.Email
	}

	fields := map[string]string{
		"type":           "sync_from",
		"message":        "sync from repository",
		"author":         author,
		"timestamp":      time.Now().UTC().Format(time.RFC3339),
		"from_repo_url":  fromRepoURL,
		"affected_count": fmt.Sprintf("%d", len(affected)),
	}
	for i, entry := range affected {
		idx := fmt.Sprintf("%d", i)
		fields["dataset_"+idx] = entry.datasetIRI
		fields["branch_"+idx] = entry.branch
		fields["ds_revision_"+idx] = entry.dsRevision
	}

	return db.Update(func(tx *bbolt.Tx) error {
		repoLogBucket, err := tx.CreateBucketIfNotExists([]byte("log"))
		if err != nil {
			return err
		}
		return writeRepositoryLogEntry(repoLogBucket, fields)
	})
}

func writeSyncFromLogAfterSync(
	ctx context.Context,
	r *localFullRepository,
	fromRepoURL string,
	existingDSRs map[Hash]struct{},
	branchName string,
) error {
	var affected []syncFromAffectedEntry
	err := r.db.View(func(tx *bbolt.Tx) error {
		var collectErr error
		affected, collectErr = collectSyncFromAffectedEntries(tx, existingDSRs, branchName)
		return collectErr
	})
	if err != nil {
		return fmt.Errorf("failed to collect sync_from log entries: %w", err)
	}
	return writeSyncFromLogEntry(ctx, r.db, fromRepoURL, affected)
}

// fillSyncFromSummary populates summary with counts of newly synced DatasetRevisions per Dataset.
// datasetIDs identifies primary (specified) Datasets; when empty, all entries go into Specified.
func fillSyncFromSummary(
	db *bbolt.DB,
	existingDSRs map[Hash]struct{},
	branchName string,
	datasetIDs []uuid.UUID,
	summary *SyncFromSummary,
) error {
	if summary == nil {
		return nil
	}
	*summary = SyncFromSummary{}

	var counts map[string]int
	var dsIDByIRI map[string]uuid.UUID
	err := db.View(func(tx *bbolt.Tx) error {
		var collectErr error
		counts, dsIDByIRI, collectErr = collectNewDSRCountsByDataset(tx, existingDSRs, branchName)
		return collectErr
	})
	if err != nil {
		return err
	}
	if len(counts) == 0 {
		return nil
	}

	specifiedIDs := make(map[uuid.UUID]struct{}, len(datasetIDs))
	for _, id := range datasetIDs {
		specifiedIDs[id] = struct{}{}
	}
	filterSpecified := len(datasetIDs) > 0

	iris := make([]string, 0, len(counts))
	for iri := range counts {
		iris = append(iris, iri)
	}
	sort.Strings(iris)

	for _, iri := range iris {
		entry := SyncFromDatasetSummary{DatasetIRI: iri, NewRevisions: counts[iri]}
		if !filterSpecified {
			summary.Specified = append(summary.Specified, entry)
			continue
		}
		if id, ok := dsIDByIRI[iri]; ok {
			if _, isSpecified := specifiedIDs[id]; isSpecified {
				summary.Specified = append(summary.Specified, entry)
				continue
			}
		}
		summary.Imported = append(summary.Imported, entry)
	}
	return nil
}

// collectNewDSRCountsByDataset returns IRI → count of unique new DatasetRevisions and IRI → dataset ID.
func collectNewDSRCountsByDataset(
	tx *bbolt.Tx,
	existingDSRs map[Hash]struct{},
	branchName string,
) (map[string]int, map[string]uuid.UUID, error) {
	dsrBucket := tx.Bucket(keyDatasetRevisions)
	datasetsBucket := tx.Bucket(keyDatasets)
	commitsBucket := tx.Bucket(keyCommits)
	if dsrBucket == nil || datasetsBucket == nil {
		return nil, nil, nil
	}

	newDSRs := make(map[Hash]struct{})
	if err := dsrBucket.ForEach(func(k, _ []byte) error {
		if dsrBucket.Bucket(k) == nil {
			return nil
		}
		h := BytesToHash(k)
		if _, existed := existingDSRs[h]; !existed {
			newDSRs[h] = struct{}{}
		}
		return nil
	}); err != nil {
		return nil, nil, err
	}
	if len(newDSRs) == 0 {
		return nil, nil, nil
	}

	counts := make(map[string]int)
	dsIDByIRI := make(map[string]uuid.UUID)

	if err := datasetsBucket.ForEach(func(k, _ []byte) error {
		if datasetsBucket.Bucket(k) == nil {
			return nil
		}
		dsID := uuid.UUID(k)
		dsBucket := datasetsBucket.Bucket(dsID[:])
		if dsBucket == nil {
			return nil
		}
		datasetIRI := getDatasetIRI(dsBucket, dsID)
		if datasetIRI == "" {
			datasetIRI = dsID.URN()
		}

		seen := make(map[Hash]struct{})
		visitTip := func(tip Hash) {
			walkCommitAncestry(tip, dsID, commitsBucket, func(_ Hash, commitBucket *bbolt.Bucket) bool {
				rev, ok := datasetRevisionHashFromCommit(commitBucket, dsID)
				if !ok {
					return false
				}
				if _, isNew := newDSRs[rev]; !isNew {
					return false
				}
				if _, dup := seen[rev]; dup {
					return false
				}
				seen[rev] = struct{}{}
				return false
			})
		}

		// Branch tips (filtered) plus leaf refs so imported Datasets stored as leaves are counted.
		forEachBranchTip(dsID, branchName, datasetsBucket, visitTip)
		_ = dsBucket.ForEach(func(refKey, v []byte) error {
			if len(refKey) == 0 || refKey[0] != byte(refUnnamedCommitPrefix) {
				return nil
			}
			if len(v) != len(Hash{}) {
				return nil
			}
			visitTip(BytesToHash(v))
			return nil
		})

		if len(seen) == 0 {
			return nil
		}
		counts[datasetIRI] = len(seen)
		dsIDByIRI[datasetIRI] = dsID
		return nil
	}); err != nil {
		return nil, nil, err
	}

	return counts, dsIDByIRI, nil
}

func syncFromDatasetSummariesToProto(entries []SyncFromDatasetSummary) []*bboltproto.SyncFromDatasetSummary {
	if len(entries) == 0 {
		return nil
	}
	out := make([]*bboltproto.SyncFromDatasetSummary, len(entries))
	for i, entry := range entries {
		out[i] = &bboltproto.SyncFromDatasetSummary{
			DatasetIri:   entry.DatasetIRI,
			NewRevisions: int32(entry.NewRevisions),
		}
	}
	return out
}

func applySyncFromSummaryFromProto(summary *SyncFromSummary, resp *bboltproto.SyncFromResponse) {
	if summary == nil || resp == nil {
		return
	}
	*summary = SyncFromSummary{}
	for _, entry := range resp.GetSpecifiedDatasets() {
		if entry == nil {
			continue
		}
		summary.Specified = append(summary.Specified, SyncFromDatasetSummary{
			DatasetIRI:   entry.GetDatasetIri(),
			NewRevisions: int(entry.GetNewRevisions()),
		})
	}
	for _, entry := range resp.GetImportedDatasets() {
		if entry == nil {
			continue
		}
		summary.Imported = append(summary.Imported, SyncFromDatasetSummary{
			DatasetIRI:   entry.GetDatasetIri(),
			NewRevisions: int(entry.GetNewRevisions()),
		})
	}
}
