// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bytes"
	"context"
	"fmt"

	"go.etcd.io/bbolt"
)

// CheckRepositoryUpgradeHistoryFormat identifies known historical schemas in a
// read-only transaction. It does not certify current-format storage integrity.
// Keep local tools and the maintenance API on the same format classification.
func CheckRepositoryUpgradeHistoryFormat(ctx context.Context, tx *bbolt.Tx) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if legacy := tx.Bucket(keyDatasetLog); legacy != nil {
		if key, _ := legacy.Cursor().First(); key != nil {
			return wrapError(fmt.Errorf("%w: nonempty Dataset log bucket \"dl\"", ErrRepositoryUpgradeHistoryUnsupported))
		}
	}
	revisions, commits := tx.Bucket(keyDatasetRevisions), tx.Bucket(keyCommits)
	if revisions == nil {
		return nil
	}
	return revisions.ForEach(func(key, value []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if value != nil {
			return nil
		} // Normal integrity validation reports malformed core entries.
		bucket := revisions.Bucket(key)
		creatingCommit := bucket.Get([]byte{0x02})
		if creatingCommit == nil && bucket.Bucket([]byte{0x02}) == nil {
			return nil
		}
		// Before f01c2fb0, 0x02 stored the Commit that created this revision.
		// Validate that back-reference instead of treating any unknown field or
		// Hash mismatch as permission to discard history.
		if len(key) != len(Hash{}) || len(creatingCommit) != len(Hash{}) || commits == nil || commits.Bucket(creatingCommit) == nil {
			return wrapError(fmt.Errorf("%w: malformed legacy DatasetRevision creating-Commit field 0x02", ErrInvalidRepositoryUpgrade))
		}
		matches := false
		if err := commits.Bucket(creatingCommit).ForEach(func(k, v []byte) error {
			if len(k) == 17 && k[0] == commitDsPrefix && len(v) >= len(Hash{}) && bytes.Equal(v[:len(Hash{})], key) {
				matches = true
			}
			return nil
		}); err != nil {
			return err
		}
		if !matches {
			return wrapError(fmt.Errorf("%w: legacy creating Commit does not reference its DatasetRevision", ErrInvalidRepositoryUpgrade))
		}
		return wrapError(fmt.Errorf("%w: DatasetRevision %s uses legacy creating-Commit field 0x02", ErrRepositoryUpgradeHistoryUnsupported, BytesToHash(key)))
	})
}
