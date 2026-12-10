// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"sort"
	"sync"

	"go.etcd.io/bbolt"
)

// inspectionCommitKey identifies an immutable position in a transaction's Commit order.
type inspectionCommitKey struct {
	key     []byte
	seconds int64
	valid   bool
}

// inspectionCommitOrder caches one database snapshot's ordering in memory.
type inspectionCommitOrder struct {
	mu      sync.Mutex
	db      *bbolt.DB
	txID    int
	entries []inspectionCommitKey
}

// reset releases a closed source's cached keys.
func (c *inspectionCommitOrder) reset() {
	c.mu.Lock()
	c.db, c.txID, c.entries = nil, 0, nil
	c.mu.Unlock()
}

func inspectionCommitTime(bucket *bbolt.Bucket) (int64, bool) {
	if bucket == nil {
		return 0, false
	}
	author := bucket.Get([]byte("author"))
	if len(author) < 8 {
		return 0, false
	}
	seconds := int64(binary.BigEndian.Uint64(author[len(author)-8:]))
	return seconds, seconds >= -62135596800 && seconds <= 253402300799
}

func compareInspectionCommits(a, b inspectionCommitKey) int {
	if a.valid != b.valid {
		if a.valid {
			return -1
		}
		return 1
	}
	if a.valid && a.seconds != b.seconds {
		if a.seconds > b.seconds {
			return -1
		}
		return 1
	}
	return bytes.Compare(a.key, b.key)
}

// after returns keys ordered by descending author time and ascending Hash for
// ties. Missing timestamps follow valid ones. Returned entries are immutable.
func (c *inspectionCommitOrder) after(ctx context.Context, bucket *bbolt.Bucket, after []byte) ([]inspectionCommitKey, error) {
	c.mu.Lock()
	entries, cached := c.entries, c.db == bucket.Tx().DB() && c.txID == bucket.Tx().ID()
	c.mu.Unlock()
	if !cached {
		entries = make([]inspectionCommitKey, 0)
		var size int
		cursor := bucket.Cursor()
		for key, _ := cursor.First(); key != nil; key, _ = cursor.Next() {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			size += len(key) + 64
			if size > 64<<20 {
				return nil, wrapError(fmt.Errorf("Commit time index exceeds the 64 MiB memory budget"))
			}
			seconds, valid := inspectionCommitTime(bucket.Bucket(key))
			entries = append(entries, inspectionCommitKey{key: bytes.Clone(key), seconds: seconds, valid: valid})
		}
		sort.Slice(entries, func(i, j int) bool { return compareInspectionCommits(entries[i], entries[j]) < 0 })
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		c.mu.Lock()
		c.db, c.txID, c.entries = bucket.Tx().DB(), bucket.Tx().ID(), entries
		c.mu.Unlock()
	}
	if len(after) == 0 {
		return entries, nil
	}
	key, _ := bucket.Cursor().Seek(after)
	if !bytes.Equal(key, after) {
		return nil, wrapError(fmt.Errorf("Commit time cursor is missing; reload the page"))
	}
	seconds, valid := inspectionCommitTime(bucket.Bucket(after))
	position := inspectionCommitKey{key: after, seconds: seconds, valid: valid}
	index := sort.Search(len(entries), func(i int) bool { return compareInspectionCommits(entries[i], position) > 0 })
	return entries[index:], nil
}
