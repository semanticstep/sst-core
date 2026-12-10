// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/google/uuid"
	"go.etcd.io/bbolt"
)

const (
	defaultDatasetHistoryPageSize = 100
	maxDatasetHistoryPageSize     = 1000
)

type datasetHistoryCursor struct {
	Version int      `json:"v"`
	Dataset string   `json:"d"`
	Current []string `json:"c,omitempty"`
	Next    []string `json:"n,omitempty"`
	Visited []string `json:"s,omitempty"`
}

func (d *localFullDataset) CommitHistoryPage(
	ctx context.Context,
	options DatasetHistoryOptions,
) (DatasetHistoryPage, error) {
	if err := d.r.enter(); err != nil {
		return DatasetHistoryPage{}, wrapError(err)
	}
	defer d.r.leave()
	var page DatasetHistoryPage
	err := d.r.db.View(func(tx *bbolt.Tx) error {
		var err error
		page, err = queryDatasetHistoryPage(tx, d.id, options)
		return err
	})
	if err != nil {
		return DatasetHistoryPage{}, wrapError(err)
	}
	return page, nil
}

func (d *remoteDataset) CommitHistoryPage(
	ctx context.Context,
	options DatasetHistoryOptions,
) (DatasetHistoryPage, error) {
	return d.commitHistoryPageRemote(ctx, options)
}

func (d *localBasicDataset) CommitHistoryPage(
	context.Context,
	DatasetHistoryOptions,
) (DatasetHistoryPage, error) {
	return DatasetHistoryPage{}, nil
}

func (d *localFlatDataset) CommitHistoryPage(
	context.Context,
	DatasetHistoryOptions,
) (DatasetHistoryPage, error) {
	return DatasetHistoryPage{}, nil
}

func (d *localFlatFileSystemDataset) CommitHistoryPage(
	context.Context,
	DatasetHistoryOptions,
) (DatasetHistoryPage, error) {
	return DatasetHistoryPage{}, nil
}

func queryDatasetHistoryPage(
	tx *bbolt.Tx,
	datasetID uuid.UUID,
	options DatasetHistoryOptions,
) (DatasetHistoryPage, error) {
	pageSize := options.PageSize
	if pageSize == 0 {
		pageSize = defaultDatasetHistoryPageSize
	}
	if pageSize < 0 || pageSize > maxDatasetHistoryPageSize {
		return DatasetHistoryPage{}, fmt.Errorf("Dataset history page size must be between 1 and %d", maxDatasetHistoryPageSize)
	}

	state, err := decodeDatasetHistoryCursor(options.Cursor, datasetID)
	if err != nil {
		return DatasetHistoryPage{}, err
	}
	if options.Cursor != "" && len(options.Starts) != 0 {
		return DatasetHistoryPage{}, fmt.Errorf("Dataset history Starts must be empty when Cursor is provided")
	}
	if options.Cursor == "" {
		roots := options.Starts
		if len(roots) == 0 {
			datasets := tx.Bucket(keyDatasets)
			if datasets == nil {
				return DatasetHistoryPage{}, nil
			}
			refs := datasets.Bucket(datasetID[:])
			if refs == nil {
				return DatasetHistoryPage{}, ErrDatasetNotFound
			}
			if err := refs.ForEach(func(k, v []byte) error {
				if len(k) > 0 && (k[0] == byte(refBranchPrefix) || k[0] == byte(refUnnamedCommitPrefix)) {
					roots = append(roots, BytesToHash(v))
				}
				return nil
			}); err != nil {
				return DatasetHistoryPage{}, err
			}
		}
		state.Current = hashesToStrings(uniqueSortedCommitHashes(roots, nil))
	}

	commits := tx.Bucket(keyCommits)
	if commits == nil && len(state.Current) != 0 {
		return DatasetHistoryPage{}, ErrCommitNotFound
	}
	visited, err := hashStringSet(state.Visited)
	if err != nil {
		return DatasetHistoryPage{}, err
	}
	page := DatasetHistoryPage{Entries: make([]DatasetHistoryEntry, 0, pageSize)}
	for len(page.Entries) < pageSize {
		if len(state.Current) == 0 {
			next, err := hashStrings(state.Next)
			if err != nil {
				return DatasetHistoryPage{}, err
			}
			state.Current = hashesToStrings(uniqueSortedCommitHashes(next, visited))
			state.Next = nil
			if len(state.Current) == 0 {
				break
			}
		}
		commit, err := StringToHash(state.Current[0])
		if err != nil {
			return DatasetHistoryPage{}, fmt.Errorf("invalid Dataset history cursor: %w", err)
		}
		state.Current = state.Current[1:]
		if _, seen := visited[commit]; seen {
			continue
		}
		commitBucket := commits.Bucket(commit[:])
		if commitBucket == nil {
			return DatasetHistoryPage{}, fmt.Errorf("%w: %s", ErrCommitNotFound, commit)
		}
		datasetValue := commitBucket.Get(iDToPrefixedKey(datasetID, commitDsPrefix))
		if len(datasetValue) < len(Hash{}) {
			return DatasetHistoryPage{}, fmt.Errorf("%w: %s does not contain Dataset %s", ErrCommitNotFound, commit, datasetID)
		}
		entry := DatasetHistoryEntry{
			Commit:                      commit,
			DatasetRevision:             BytesToHash(datasetValue[:len(Hash{})]),
			ImportedDatasetRevisions:    map[IRI]Hash{},
			ImportedNamedGraphRevisions: map[IRI]Hash{},
			Message:                     string(commitBucket.Get(commitKeyMessage)),
		}
		if datasetRevisions := tx.Bucket(keyDatasetRevisions); datasetRevisions != nil {
			if revisionBucket := datasetRevisions.Bucket(entry.DatasetRevision[:]); revisionBucket != nil {
				if revision := revisionBucket.Get([]byte{dsPrefix}); len(revision) == len(Hash{}) {
					entry.DefaultNamedGraphRevision = BytesToHash(revision)
				}
				datasets := tx.Bucket(keyDatasets)
				if err := revisionBucket.ForEach(func(key, value []byte) error {
					if len(key) != 1+len(uuid.UUID{}) || len(value) != len(Hash{}) {
						return nil
					}
					importedID, err := uuid.FromBytes(key[1:])
					if err != nil {
						return nil
					}
					importedIRI := IRI(importedID.URN())
					if datasets != nil {
						if importedDataset := datasets.Bucket(importedID[:]); importedDataset != nil {
							importedIRI = IRI(getDatasetIRI(importedDataset, importedID))
						}
					}
					switch key[0] {
					case dsPrefix:
						entry.ImportedDatasetRevisions[importedIRI] = BytesToHash(value)
					case ngPrefix:
						entry.ImportedNamedGraphRevisions[importedIRI] = BytesToHash(value)
					}
					return nil
				}); err != nil {
					return DatasetHistoryPage{}, err
				}
			}
		}
		for offset := len(Hash{}); offset+len(Hash{}) <= len(datasetValue); offset += len(Hash{}) {
			entry.ParentCommits = append(entry.ParentCommits, BytesToHash(datasetValue[offset:offset+len(Hash{})]))
		}
		if author := commitBucket.Get(commitKeyAuthor); len(author) > 8 {
			entry.Author = string(author[:len(author)-8])
			entry.AuthorDate = time.Unix(int64(binary.BigEndian.Uint64(author[len(author)-8:])), 0).UTC()
		}
		visited[commit] = struct{}{}
		page.Entries = append(page.Entries, entry)
		state.Next = append(state.Next, hashesToStrings(entry.ParentCommits)...)
	}
	if len(state.Current) == 0 && len(state.Next) != 0 {
		next, err := hashStrings(state.Next)
		if err != nil {
			return DatasetHistoryPage{}, err
		}
		state.Current = hashesToStrings(uniqueSortedCommitHashes(next, visited))
		state.Next = nil
	}
	if len(state.Current) != 0 || len(state.Next) != 0 {
		state.Visited = sortedHashSetStrings(visited)
		page.NextCursor, err = encodeDatasetHistoryCursor(state, datasetID)
		if err != nil {
			return DatasetHistoryPage{}, err
		}
	}
	return page, nil
}

func uniqueSortedCommitHashes(hashes []Hash, excluded map[Hash]struct{}) []Hash {
	unique := make(map[Hash]struct{}, len(hashes))
	for _, hash := range hashes {
		if hash.IsNil() {
			continue
		}
		if _, skip := excluded[hash]; skip {
			continue
		}
		unique[hash] = struct{}{}
	}
	result := make([]Hash, 0, len(unique))
	for hash := range unique {
		result = append(result, hash)
	}
	sort.Slice(result, func(i, j int) bool {
		return bytes.Compare(result[i][:], result[j][:]) < 0
	})
	return result
}

func encodeDatasetHistoryCursor(state datasetHistoryCursor, datasetID uuid.UUID) (string, error) {
	state.Version = 1
	state.Dataset = datasetID.String()
	encoded, err := json.Marshal(state)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(encoded), nil
}

func decodeDatasetHistoryCursor(encoded string, datasetID uuid.UUID) (datasetHistoryCursor, error) {
	if encoded == "" {
		return datasetHistoryCursor{Version: 1, Dataset: datasetID.String()}, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return datasetHistoryCursor{}, fmt.Errorf("invalid Dataset history cursor: %w", err)
	}
	var state datasetHistoryCursor
	if err := json.Unmarshal(raw, &state); err != nil {
		return datasetHistoryCursor{}, fmt.Errorf("invalid Dataset history cursor: %w", err)
	}
	if state.Version != 1 || state.Dataset != datasetID.String() {
		return datasetHistoryCursor{}, fmt.Errorf("Dataset history cursor does not belong to Dataset %s", datasetID)
	}
	return state, nil
}

func hashesToStrings(hashes []Hash) []string {
	result := make([]string, len(hashes))
	for i, hash := range hashes {
		result[i] = hash.String()
	}
	return result
}

func hashStrings(encoded []string) ([]Hash, error) {
	result := make([]Hash, 0, len(encoded))
	for _, value := range encoded {
		hash, err := StringToHash(value)
		if err != nil {
			return nil, fmt.Errorf("invalid Dataset history cursor: %w", err)
		}
		result = append(result, hash)
	}
	return result, nil
}

func hashStringSet(encoded []string) (map[Hash]struct{}, error) {
	hashes, err := hashStrings(encoded)
	if err != nil {
		return nil, err
	}
	result := make(map[Hash]struct{}, len(hashes))
	for _, hash := range hashes {
		result[hash] = struct{}{}
	}
	return result, nil
}

func sortedHashSetStrings(hashes map[Hash]struct{}) []string {
	values := make([]Hash, 0, len(hashes))
	for hash := range hashes {
		values = append(values, hash)
	}
	sort.Slice(values, func(i, j int) bool {
		return bytes.Compare(values[i][:], values[j][:]) < 0
	})
	return hashesToStrings(values)
}
