// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"sync"
	"time"

	"github.com/semanticstep/sst-core/bboltproto"
	"github.com/google/uuid"
	"go.etcd.io/bbolt"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
)

var (
	errSyncedContentKey    = errors.New("synced content does not match its key")
	errSyncedRecordInvalid = errors.New("synced record is invalid")
)

// A batch is written once it holds this much, or has waited this long; no transaction stays open between messages.
// Dataset and document entries wait for the end of the stream, as they may name a record refused later in it.
const (
	syncBatchBytes = 32 << 20
	syncBatchDelay = 100 * time.Millisecond
	// What a received entry takes beyond its keys and values: its message, their slices and its unit, as measured.
	syncEntryOverhead = 224
)

// keySyncHeld holds each running sync's Dataset and document entries in a bucket of its own, on disk.
var keySyncHeld = []byte("sync_held")

// liveSyncHolds names the held buckets of syncs running in this process; bbolt's file lock keeps other processes out.
var liveSyncHolds sync.Map

// syncReceiver stores a sync stream in batched transactions, holding each DatasetRevision and Commit back until complete.
type syncReceiver[T syncBucketData] struct {
	db    *bbolt.DB
	apply func(tx *bbolt.Tx, bd T) error

	record []T       // The entries of the record arriving now.
	batch  [][]T     // Messages and complete records not written yet.
	size   int       // Their bytes.
	since  time.Time // When the first of them arrived.
	holdID []byte    // The bucket holding Dataset and document entries until every record is stored.

	unmatched, replaced int // Records stored though they do not match their key, and stored ones replaced by one that does.
	replacedCommits     map[Hash]struct{}
	replacedRevisions   map[Hash]struct{}
	replacedGraphs      map[Hash]struct{}
	reindex             func(uuid.UUID) // Called at finish for each Dataset whose master branch a replaced record is under.
}

func newSyncReceiver[T syncBucketData](db *bbolt.DB, apply func(tx *bbolt.Tx, bd T) error, reindex func(uuid.UUID)) *syncReceiver[T] {
	return &syncReceiver[T]{
		db: db, apply: apply, reindex: reindex,
		replacedCommits: make(map[Hash]struct{}), replacedRevisions: make(map[Hash]struct{}), replacedGraphs: make(map[Hash]struct{}),
	}
}

func isHeldSyncEntry[T syncBucketData](bd T) bool {
	return bd.GetBucketName() == "ds" || bd.GetBucketName() == "document_info"
}

func isSyncedRecord[T syncBucketData](bd T) bool {
	return bd.GetBucketName() == "dsr" || bd.GetBucketName() == "c"
}

func syncedRecordID[T syncBucketData](bd T) string {
	return bd.GetBucketName() + string(bd.GetKey())
}

func (r *syncReceiver[T]) receive(bd T) error {
	if isSyncedRecord(bd) {
		// A record's key without an entry stores nothing.
		if !bd.GetIsBucket() || len(bd.GetSubKey()) == 0 {
			return nil
		}
		if len(r.record) > 0 && syncedRecordID(r.record[0]) == syncedRecordID(bd) {
			r.record = append(r.record, bd)
			return nil
		}
		if err := r.endRecord(); err != nil {
			return err
		}
		r.record = []T{bd}
		return nil
	}
	if err := r.endRecord(); err != nil {
		return err
	}
	return r.add([]T{bd})
}

// endRecord queues the record arriving now, which a message for anything else shows complete.
func (r *syncReceiver[T]) endRecord() error {
	record := r.record
	r.record = nil
	if len(record) == 0 {
		return nil
	}
	return r.add(record)
}

func syncUnitSize[T syncBucketData](unit []T) int {
	size := 0
	for _, bd := range unit {
		size += syncEntryOverhead + len(bd.GetKey()) + len(bd.GetSubKey()) + len(bd.GetValue()) + len(bd.GetSubValue())
	}
	return size
}

func (r *syncReceiver[T]) add(unit []T) error {
	if len(r.batch) == 0 {
		r.since = time.Now()
	}
	r.batch = append(r.batch, unit)
	r.size += syncUnitSize(unit)
	if r.size >= syncBatchBytes || time.Since(r.since) >= syncBatchDelay {
		return r.write()
	}
	return nil
}

// write stores the batch in one transaction.
func (r *syncReceiver[T]) write() error {
	batch := r.batch
	r.batch, r.size = nil, 0
	if len(batch) == 0 {
		return nil
	}
	return r.db.Update(func(tx *bbolt.Tx) error {
		for _, unit := range batch {
			var err error
			switch {
			case isSyncedRecord(unit[0]):
				err = r.storeRecord(tx, unit)
			case isHeldSyncEntry(unit[0]):
				err = r.hold(tx, unit[0])
			case unit[0].GetBucketName() == "ngr":
				err = r.storeNamedGraphRevision(tx, unit[0])
			default:
				err = r.apply(tx, unit[0])
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
}

func (r *syncReceiver[T]) applyRecord(tx *bbolt.Tx, record []T) error {
	for _, bd := range record {
		if err := r.apply(tx, bd); err != nil {
			return err
		}
	}
	return nil
}

// storeRecord stores a DatasetRevision or Commit so that content matching its key wins.
func (r *syncReceiver[T]) storeRecord(tx *bbolt.Tx, record []T) error {
	bucketName, key := record[0].GetBucketName(), record[0].GetKey()
	incoming := make(map[string][]byte, len(record))
	for _, bd := range record {
		if _, ok := incoming[string(bd.GetSubKey())]; !ok {
			incoming[string(bd.GetSubKey())] = bd.GetSubValue()
		}
	}
	top := tx.Bucket(syncedRecordTop(bucketName))
	var stored *bbolt.Bucket
	if top != nil {
		stored = top.Bucket(key)
	}
	if stored != nil && holdsExactly(stored, incoming) {
		return nil
	}
	incomingMatches, err := checkSyncedRecord(tx, bucketName, key, incoming)
	if err != nil {
		return err
	}
	if stored == nil {
		if !incomingMatches {
			r.count(&r.unmatched, "sync stores a record that does not match its key", bucketName, key)
		}
		return r.applyRecord(tx, record)
	}

	storedEntries := bucketEntries(stored)
	merged := maps.Clone(incoming)
	maps.Copy(merged, storedEntries)
	adds := len(merged) > len(storedEntries)
	switch {
	case syncedRecordMatches(tx, bucketName, key, storedEntries):
		// A Commit's key covers all but 2024's reason entry, so a matching Commit takes no additions.
		if bucketName == "c" || !adds || !syncedRecordMatches(tx, bucketName, key, merged) {
			GlobalLogger.Debug("sync keeps a stored record that matches its key", zap.String(bucketName, BytesToHash(key).String()))
			return nil
		}
	case incomingMatches:
		if err := top.DeleteBucket(key); err != nil {
			return err
		}
		r.count(&r.replaced, "sync replaces a stored record by one that matches its key", bucketName, key)
		if bucketName == "c" {
			r.replacedCommits[BytesToHash(key)] = struct{}{}
		} else {
			r.replacedRevisions[BytesToHash(key)] = struct{}{}
		}
	case !adds:
		return nil
	default:
		r.count(&r.unmatched, "sync adds to a record that does not match its key", bucketName, key)
	}
	return r.applyRecord(tx, record)
}

// applySyncedEntry stores one synced entry in tx, counting what is new in stats when set, and setting dsIDToReindex
// to a Dataset whose master branch it moves; storeRecord has already decided which DatasetRevision or Commit wins.
func applySyncedEntry[T syncBucketData](
	tx *bbolt.Tx,
	bd T,
	stats *bboltproto.SyncFromResponse,
	documentHashesToSync map[string]bool,
	primarySet map[uuid.UUID]struct{},
	branchName string,
	dsIDToReindex *uuid.UUID,
) error {
	if stats == nil {
		stats = &bboltproto.SyncFromResponse{}
	}
	key, subKey := bd.GetKey(), bd.GetSubKey()
	entry := bd.GetIsBucket() && len(subKey) > 0
	bucket := func(top []byte) (b *bbolt.Bucket, created bool, err error) {
		parent, err := tx.CreateBucketIfNotExists(top)
		if err != nil {
			return nil, false, err
		}
		if b = parent.Bucket(key); b != nil {
			return b, false, nil
		}
		b, err = parent.CreateBucket(key)
		return b, true, err
	}
	putMissing := func(b *bbolt.Bucket) error {
		if !entry || b.Get(subKey) != nil {
			return nil
		}
		return b.Put(subKey, bd.GetSubValue())
	}

	switch bd.GetBucketName() {
	case "ngr":
		revisions, err := tx.CreateBucketIfNotExists(keyNamedGraphRevisions)
		if err != nil {
			return err
		}
		stored, err := putSyncedNamedGraphRevision(revisions, key, bd.GetValue())
		if stored {
			stats.NamedGraphRevisionsSynced++
		}
		return err
	case "dsr", "c":
		top, synced := keyDatasetRevisions, &stats.DatasetRevisionsSynced
		if bd.GetBucketName() == "c" {
			top, synced = keyCommits, &stats.CommitsSynced
		}
		b, created, err := bucket(top)
		if err != nil {
			return err
		}
		if created {
			*synced++
		}
		return putMissing(b)
	case "ds":
		if len(key) != len(uuid.UUID{}) {
			return fmt.Errorf("%w: Dataset key %x", errSyncedRecordInvalid, key)
		}
		dsID := uuid.UUID(key)
		sourceWins := isPrimaryDataset(dsID, primarySet)
		b, created, err := bucket(keyDatasets)
		if err != nil {
			return err
		}
		if created {
			stats.DatasetsSynced++
		}
		if !entry {
			return nil
		}
		if created {
			if err := putNewDatasetRef(b, subKey, bd.GetSubValue(), sourceWins, branchName); err != nil {
				return err
			}
			// Reindex only when a master branch tip was installed, not stored as a leaf.
			if isMasterBranchRefKey(subKey) && b.Get(subKey) != nil {
				*dsIDToReindex = dsID
			}
			return nil
		}
		masterUpdated, err := mergeIncomingDatasetRef(b, subKey, bd.GetSubValue(), sourceWins)
		if masterUpdated {
			*dsIDToReindex = dsID
		}
		return err
	case "document_info":
		b, created, err := bucket([]byte(documentInfoBucket))
		if err != nil {
			return err
		}
		if created {
			stats.DocumentInfoSynced++
		}
		documentHashesToSync[string(key)] = true
		return putMissing(b)
	default:
		return fmt.Errorf("unknown bucket name: %s", bd.GetBucketName())
	}
}

// storeNamedGraphRevision stores synced content so that content matching its key replaces stored content that differs.
func (r *syncReceiver[T]) storeNamedGraphRevision(tx *bbolt.Tx, bd T) error {
	if revisions := tx.Bucket(keyNamedGraphRevisions); revisions != nil {
		key, content := bd.GetKey(), bd.GetValue()
		if stored := revisions.Get(key); stored != nil && !bytes.Equal(stored, content) {
			if h := sha256.Sum256(content); bytes.Equal(h[:], key) {
				if err := revisions.Delete(key); err != nil {
					return err
				}
				r.count(&r.replaced, "sync replaces stored content by content that matches its key", "ngr", key)
				r.replacedGraphs[BytesToHash(key)] = struct{}{}
			}
		}
	}
	return r.apply(tx, bd)
}

func (r *syncReceiver[T]) count(n *int, message, bucketName string, key []byte) {
	*n++
	GlobalLogger.Debug(message, zap.String(bucketName, BytesToHash(key).String()))
}

func syncedRecordTop(bucketName string) []byte {
	if bucketName == "dsr" {
		return keyDatasetRevisions
	}
	return keyCommits
}

// holdsExactly reports whether bucket holds entries and nothing else; one holding more may be forged.
func holdsExactly(bucket *bbolt.Bucket, entries map[string][]byte) bool {
	held := 0
	err := bucket.ForEach(func(k, v []byte) error {
		if want, ok := entries[string(k)]; !ok || !bytes.Equal(want, v) {
			return errBreakFor
		}
		held++
		return nil
	})
	return err == nil && held == len(entries)
}

func bucketEntries(bucket *bbolt.Bucket) map[string][]byte {
	entries := make(map[string][]byte)
	_ = bucket.ForEach(func(k, v []byte) error {
		entries[string(k)] = v
		return nil
	})
	return entries
}

// recordBucket is the bucket a commit writes key's record into, emptied first when what it holds does not match key.
func recordBucket(tx *bbolt.Tx, top *bbolt.Bucket, bucketName string, key []byte) (bucket *bbolt.Bucket, existed bool, err error) {
	if stored := top.Bucket(key); stored != nil {
		if syncedRecordMatches(tx, bucketName, key, bucketEntries(stored)) {
			return stored, true, nil
		}
		GlobalLogger.Warn("commit replaces a stored record that does not match its key", zap.String(bucketName, BytesToHash(key).String()))
		if err := top.DeleteBucket(key); err != nil {
			return nil, false, err
		}
	}
	bucket, err = top.CreateBucket(key)
	return bucket, false, err
}

func (r *syncReceiver[T]) hold(tx *bbolt.Tx, bd T) error {
	holds, err := tx.CreateBucketIfNotExists(keySyncHeld)
	if err != nil {
		return err
	}
	if r.holdID == nil {
		id := uuid.New()
		r.holdID = id[:]
		liveSyncHolds.Store(string(r.holdID), struct{}{})
		if err := dropAbandonedSyncHolds(holds); err != nil {
			return err
		}
	}
	held, err := holds.CreateBucketIfNotExists(r.holdID)
	if err != nil {
		return err
	}
	seq, err := held.NextSequence()
	if err != nil {
		return err
	}
	value, err := proto.Marshal(bd)
	if err != nil {
		return err
	}
	return held.Put(binary.BigEndian.AppendUint64(nil, seq), value)
}

// dropAbandonedSyncHolds drops what syncs that ended without finish or discard, as in a crash, left held.
func dropAbandonedSyncHolds(holds *bbolt.Bucket) error {
	var abandoned [][]byte
	_ = holds.ForEach(func(k, _ []byte) error {
		if _, live := liveSyncHolds.Load(string(k)); !live {
			abandoned = append(abandoned, bytes.Clone(k))
		}
		return nil
	})
	for _, k := range abandoned {
		if err := holds.DeleteBucket(k); err != nil {
			return err
		}
	}
	return nil
}

func dropSyncHold(tx *bbolt.Tx, id []byte) error {
	holds := tx.Bucket(keySyncHeld)
	if holds == nil {
		return nil
	}
	if holds.Bucket(id) != nil {
		if err := holds.DeleteBucket(id); err != nil {
			return err
		}
	}
	if k, _ := holds.Cursor().First(); k == nil {
		return tx.DeleteBucket(keySyncHeld)
	}
	return nil
}

// finish stores the held Dataset and document entries once every record is stored.
func (r *syncReceiver[T]) finish() error {
	if err := r.endRecord(); err != nil {
		return err
	}
	if err := r.write(); err != nil {
		return err
	}
	if r.holdID != nil {
		if err := r.applyHeld(); err != nil {
			return err
		}
		liveSyncHolds.Delete(string(r.holdID))
		r.holdID = nil
	}
	if r.unmatched+r.replaced > 0 {
		GlobalLogger.Warn("sync stored records that do not match their key, which one that does replaces when it arrives; the debug log names each",
			zap.Int("stored", r.unmatched), zap.Int("replaced", r.replaced))
	}
	return r.reindexReplaced()
}

// reindexReplaced reindexes each Dataset whose master branch tip is a replaced Commit or names a replaced
// DatasetRevision, or one naming replaced content.
func (r *syncReceiver[T]) reindexReplaced() error {
	if len(r.replacedCommits)+len(r.replacedRevisions)+len(r.replacedGraphs) == 0 {
		return nil
	}
	return r.db.View(func(tx *bbolt.Tx) error {
		datasets, commits, revisions := tx.Bucket(keyDatasets), tx.Bucket(keyCommits), tx.Bucket(keyDatasetRevisions)
		if datasets == nil || commits == nil {
			return nil
		}
		return datasets.ForEach(func(k, _ []byte) error {
			dataset := datasets.Bucket(k)
			if dataset == nil || len(k) != len(uuid.UUID{}) {
				return nil
			}
			tip := getBranchCommitRef(dataset, DefaultBranch)
			if len(tip) != len(Hash{}) {
				return nil
			}
			_, replaced := r.replacedCommits[BytesToHash(tip)]
			if commit := commits.Bucket(tip); !replaced && commit != nil {
				if v := commit.Get(iDToPrefixedKey(uuid.UUID(k), commitDsPrefix)); len(v) >= len(Hash{}) {
					_, replaced = r.replacedRevisions[BytesToHash(v[:len(Hash{})])]
					if !replaced && revisions != nil {
						replaced = r.namesReplacedGraph(revisions.Bucket(v[:len(Hash{})]))
					}
				}
			}
			if replaced {
				r.reindex(uuid.UUID(k))
			}
			return nil
		})
	})
}

func (r *syncReceiver[T]) namesReplacedGraph(revision *bbolt.Bucket) bool {
	if revision == nil || len(r.replacedGraphs) == 0 {
		return false
	}
	return revision.ForEach(func(_, v []byte) error {
		if _, replaced := r.replacedGraphs[BytesToHash(v)]; replaced {
			return errBreakFor
		}
		return nil
	}) != nil
}

// applyHeld stores the held entries in batches, as every record they may name is stored by now, then drops them.
func (r *syncReceiver[T]) applyHeld() error {
	var zero T
	for next := make([]byte, 8); next != nil; {
		if err := r.db.Update(func(tx *bbolt.Tx) error {
			var held *bbolt.Bucket
			if holds := tx.Bucket(keySyncHeld); holds != nil {
				held = holds.Bucket(r.holdID)
			}
			if held == nil {
				next = nil
				return dropSyncHold(tx, r.holdID)
			}
			c := held.Cursor()
			k, v := c.Seek(next)
			for size := 0; k != nil && size < syncBatchBytes; k, v = c.Next() {
				bd := zero.ProtoReflect().New().Interface().(T)
				if err := proto.Unmarshal(v, bd); err != nil {
					return err
				}
				if err := r.apply(tx, bd); err != nil {
					return err
				}
				size += syncEntryOverhead + len(v)
			}
			if next = bytes.Clone(k); next == nil {
				return dropSyncHold(tx, r.holdID)
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

// discard drops the entries a sync that does not finish holds.
func (r *syncReceiver[T]) discard() {
	if r == nil || r.holdID == nil {
		return
	}
	id := r.holdID
	r.holdID = nil
	if err := r.db.Update(func(tx *bbolt.Tx) error { return dropSyncHold(tx, id) }); err != nil {
		GlobalLogger.Warn("sync could not drop the entries it held", zap.Error(err))
	}
	liveSyncHolds.Delete(string(id))
}

// checkSyncedRecord refuses a DatasetRevision or Commit with an entry none holds; otherwise it reports whether the record matches key.
func checkSyncedRecord(tx *bbolt.Tx, bucketName string, key []byte, entries map[string][]byte) (bool, error) {
	if bucketName == "dsr" {
		record := newDatasetRevisionRecord()
		for k, v := range entries {
			if !record.add([]byte(k), v) || len(k) == 1 && len(v) != len(Hash{}) {
				return false, fmt.Errorf("%w: DatasetRevision %x has an invalid entry %x", errSyncedRecordInvalid, key, k)
			}
		}
		actual, err := record.hash()
		return err == nil && bytes.Equal(actual[:], key) && directImportsMatch(tx, record), nil
	}
	var record commitRecord
	for k, v := range entries {
		known, err := record.add([]byte(k), v)
		if err == nil && !known {
			err = fmt.Errorf("unknown entry %x", k)
		}
		if err != nil {
			return false, fmt.Errorf("%w: Commit %x: %w", errSyncedRecordInvalid, key, err)
		}
	}
	actual, err := record.hash()
	return err == nil && bytes.Equal(actual[:], key), nil
}

// directImportsMatch reports whether each direct import names a Dataset among the flat imports whose
// DatasetRevision, where stored, has the flat import's revision as its default, as a commit writes them.
func directImportsMatch(tx *bbolt.Tx, record datasetRevisionRecord) bool {
	revisions := tx.Bucket(keyDatasetRevisions)
	for id, revision := range record.direct {
		defaultNGR, ok := record.flat[id]
		if !ok {
			return false
		}
		if revisions == nil {
			continue
		}
		if imported := revisions.Bucket(revision[:]); imported != nil && !bytes.Equal(imported.Get([]byte{dsPrefix}), defaultNGR[:]) {
			return false
		}
	}
	return true
}

// syncedRecordMatches reports whether a DatasetRevision's or Commit's entries match key under the current rule.
func syncedRecordMatches(tx *bbolt.Tx, bucketName string, key []byte, entries map[string][]byte) bool {
	matches, err := checkSyncedRecord(tx, bucketName, key, entries)
	return err == nil && matches
}
