// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/semanticstep/sst-core/bboltproto"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.etcd.io/bbolt"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// storedSyncRecords returns repo's DatasetRevisions and Commits as sync sends them, an entry per message.
func storedSyncRecords(t *testing.T, repo Repository, top []byte, name string) [][]*bboltproto.SyncFromBucketData {
	var records [][]*bboltproto.SyncFromBucketData
	require.NoError(t, repo.(*localFullRepository).db.View(func(tx *bbolt.Tx) error {
		return tx.Bucket(top).ForEach(func(k, _ []byte) error {
			var record []*bboltproto.SyncFromBucketData
			err := tx.Bucket(top).Bucket(k).ForEach(func(sk, sv []byte) error {
				record = append(record, &bboltproto.SyncFromBucketData{
					BucketName: name, Key: bytes.Clone(k), IsBucket: true, SubKey: bytes.Clone(sk), SubValue: bytes.Clone(sv),
				})
				return nil
			})
			records = append(records, record)
			return err
		})
	}))
	return records
}

func changedSyncRecord(record []*bboltproto.SyncFromBucketData, change func(*bboltproto.SyncFromBucketData)) []*bboltproto.SyncFromBucketData {
	changed := make([]*bboltproto.SyncFromBucketData, len(record))
	for i, entry := range record {
		changed[i] = &bboltproto.SyncFromBucketData{
			BucketName: entry.BucketName, Key: entry.Key, IsBucket: true, SubKey: entry.SubKey, SubValue: bytes.Clone(entry.SubValue),
		}
		change(changed[i])
	}
	return changed
}

// syncRecordsTo sends records to r's server in one SyncFrom stream.
func syncRecordsTo(t *testing.T, r *remoteRepository, records ...[]*bboltproto.SyncFromBucketData) error {
	stream, err := r.dsClient.SyncFrom(context.Background())
	require.NoError(t, err)
	requests := []*bboltproto.SyncFromRequest{{Data: &bboltproto.SyncFromRequest_Metadata{Metadata: &bboltproto.SyncFromMetadata{}}}}
	for _, record := range records {
		for _, entry := range record {
			requests = append(requests, &bboltproto.SyncFromRequest{Data: &bboltproto.SyncFromRequest_BucketData{BucketData: entry}})
		}
	}
	for _, request := range requests {
		if err := stream.Send(request); err != nil {
			break
		}
	}
	_, err = stream.CloseAndRecv()
	return err
}

func TestSyncFromStoresDatasetRevisionsAndCommitsSoThatContentMatchingItsKeyWins(t *testing.T) {
	ctx := context.Background()
	local := createLocalFullRepository(t)
	stage := local.OpenStage(DefaultTriplexMode)
	importing := stage.CreateNamedGraph(IRI("urn:uuid:" + uuid.NewString()))
	imported := stage.CreateNamedGraph(IRI("urn:uuid:" + uuid.NewString()))
	require.NoError(t, importing.AddImport(imported))
	importing.CreateIRINode("a").AddStatement(importing.CreateIRINode("p"), String("a"))
	imported.CreateIRINode("b").AddStatement(imported.CreateIRINode("p"), String("b"))
	_, _, err := stage.Commit(ctx, "import", DefaultBranch)
	require.NoError(t, err)

	datasetRevisions := storedSyncRecords(t, local, keyDatasetRevisions, "dsr")
	commits := storedSyncRecords(t, local, keyCommits, "c")
	require.Len(t, datasetRevisions, 2)
	require.Len(t, commits, 1)
	isDirectImport := func(entry *bboltproto.SyncFromBucketData) bool {
		return len(entry.SubKey) == len(uuid.UUID{})+1 && entry.SubKey[0] == dsPrefix
	}
	importingIndex := slices.IndexFunc(datasetRevisions, func(record []*bboltproto.SyncFromBucketData) bool {
		return slices.ContainsFunc(record, isDirectImport)
	})
	require.GreaterOrEqual(t, importingIndex, 0)
	importingRevision := datasetRevisions[importingIndex]
	forgedCommit := changedSyncRecord(commits[0], func(entry *bboltproto.SyncFromBucketData) {
		if bytes.Equal(entry.SubKey, commitKeyMessage) {
			entry.SubValue = []byte("another message")
		}
	})
	forgedRevision := changedSyncRecord(importingRevision, func(entry *bboltproto.SyncFromBucketData) {
		if entry.SubKey[0] == ngPrefix && len(entry.SubKey) > 1 {
			entry.SubValue[0] ^= 1
		}
	})

	r, _ := dialLargeCommitRepository(t, serveLargeGraphRepository(t, largeGraphServerConfig(t)))
	pulled := func(t *testing.T) (map[string][]byte, map[string][]byte) {
		t.Helper()
		back := createLocalFullRepository(t)
		require.NoError(t, back.SyncFrom(ctx, r))
		entries := func(records [][]*bboltproto.SyncFromBucketData, key []byte) map[string][]byte {
			found := map[string][]byte{}
			for _, record := range records {
				if bytes.Equal(record[0].Key, key) {
					for _, entry := range record {
						found[string(entry.SubKey)] = entry.SubValue
					}
				}
			}
			return found
		}
		return entries(storedSyncRecords(t, back, keyCommits, "c"), commits[0][0].Key),
			entries(storedSyncRecords(t, back, keyDatasetRevisions, "dsr"), importingRevision[0].Key)
	}

	t.Run("a Commit with an entry no Commit holds", func(t *testing.T) {
		extra := append(slices.Clone(commits[0]), &bboltproto.SyncFromBucketData{
			BucketName: "c", Key: commits[0][0].Key, IsBucket: true, SubKey: []byte("extra"), SubValue: []byte("x"),
		})
		id := uuid.New()
		branch := &bboltproto.SyncFromBucketData{
			BucketName: "ds", Key: id[:], IsBucket: true, SubKey: bytesToRefKey([]byte(DefaultBranch), refBranchPrefix), SubValue: commits[0][0].Key,
		}
		require.Equal(t, codes.InvalidArgument, status.Code(syncRecordsTo(t, r, []*bboltproto.SyncFromBucketData{branch}, extra)))
		require.Zero(t, runningSyncHolds(), "a refused sync drops what it held")
	})

	require.NoError(t, syncRecordsTo(t, r, forgedRevision, forgedCommit), "records not matching their key are stored")
	commit, revision := pulled(t)
	require.Equal(t, []byte("another message"), commit[string(commitKeyMessage)])

	require.NoError(t, syncRecordsTo(t, r, append(datasetRevisions, commits...)...))
	commit, revision = pulled(t)
	require.Equal(t, []byte("import"), commit[string(commitKeyMessage)], "the matching Commit replaces the stored one")
	for _, entry := range importingRevision {
		require.Equal(t, entry.SubValue, revision[string(entry.SubKey)], "the matching DatasetRevision replaces the stored one")
	}

	require.NoError(t, syncRecordsTo(t, r, forgedRevision, forgedCommit))
	added := append(slices.Clone(commits[0]), &bboltproto.SyncFromBucketData{
		BucketName: "c", Key: commits[0][0].Key, IsBucket: true,
		SubKey: iDToPrefixedKey(uuid.New(), commitDsPrefix), SubValue: bytes.Clone(importingRevision[0].Key),
	})
	require.NoError(t, syncRecordsTo(t, r, added))
	otherDirectImport := changedSyncRecord(importingRevision, func(entry *bboltproto.SyncFromBucketData) {
		if isDirectImport(entry) {
			entry.SubValue[0] ^= 1
		}
	})
	require.NoError(t, syncRecordsTo(t, r, otherDirectImport))
	pulledCommit, pulledRevision := pulled(t)
	require.Equal(t, commit, pulledCommit, "a stored Commit matching its key stays as it is")
	require.Equal(t, revision, pulledRevision, "a stored DatasetRevision matching its key stays as it is")
}

func TestSyncFromRemoteRefusesAnInvalidRecord(t *testing.T) {
	ctx := context.Background()
	config := largeGraphServerConfig(t)
	source, err := CreateLocalRepository(config.RepoDir, "default@semanticstep.net", "default", true)
	require.NoError(t, err)
	stage := source.OpenStage(DefaultTriplexMode)
	graph := stage.CreateNamedGraph(IRI("urn:uuid:" + uuid.NewString()))
	graph.CreateIRINode("a").AddStatement(graph.CreateIRINode("p"), String("a"))
	_, _, err = stage.Commit(ctx, "commit", DefaultBranch)
	require.NoError(t, err)
	commits := storedSyncRecords(t, source, keyCommits, "c")
	require.NoError(t, source.(*localFullRepository).db.Update(func(tx *bbolt.Tx) error {
		return tx.Bucket(keyCommits).Bucket(commits[0][0].Key).Put([]byte("extra"), []byte("x"))
	}))
	require.NoError(t, source.Close())

	remote, _ := dialLargeCommitRepository(t, serveLargeGraphRepository(t, config))
	local := createLocalFullRepository(t)
	require.ErrorIs(t, local.SyncFrom(ctx, remote), errSyncedRecordInvalid)
	require.Zero(t, runningSyncHolds(), "a refused sync drops what it held")
	require.False(t, holdsSyncEntries(t, local.(*localFullRepository).db))
}

func runningSyncHolds() int {
	n := 0
	liveSyncHolds.Range(func(_, _ any) bool {
		n++
		return true
	})
	return n
}

func syncTestDB(t *testing.T) *bbolt.DB {
	db, err := bbolt.Open(filepath.Join(t.TempDir(), "sync.db"), 0o600, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func syncRecordEntries(name string, key Hash, entries ...[2][]byte) []*bboltproto.SyncFromBucketData {
	record := make([]*bboltproto.SyncFromBucketData, len(entries))
	for i, entry := range entries {
		record[i] = &bboltproto.SyncFromBucketData{BucketName: name, Key: bytes.Clone(key[:]), IsBucket: true, SubKey: entry[0], SubValue: entry[1]}
	}
	return record
}

func commitEntries(datasets []commitHashDataset, author string, unixTime int64, message string) [][2][]byte {
	var entries [][2][]byte
	for _, dataset := range datasets {
		value := bytes.Clone(dataset.revision[:])
		for _, parent := range dataset.parents {
			value = append(value, parent[:]...)
		}
		entries = append(entries, [2][]byte{iDToPrefixedKey(dataset.id, commitDsPrefix), value})
	}
	authorValue := binary.BigEndian.AppendUint64([]byte(author), uint64(unixTime))
	return append(entries, [2][]byte{commitKeyAuthor, authorValue}, [2][]byte{commitKeyMessage, []byte(message)})
}

func storeRecord(t *testing.T, db *bbolt.DB, record []*bboltproto.SyncFromBucketData) {
	t.Helper()
	require.NoError(t, db.Update(func(tx *bbolt.Tx) error {
		top := keyCommits
		if record[0].BucketName == "dsr" {
			top = keyDatasetRevisions
		}
		bucket, err := tx.CreateBucketIfNotExists(top)
		require.NoError(t, err)
		sub, err := bucket.CreateBucketIfNotExists(record[0].Key)
		require.NoError(t, err)
		for _, entry := range record {
			require.NoError(t, sub.Put(entry.SubKey, entry.SubValue))
		}
		return nil
	}))
}

func newTestSyncReceiver(db *bbolt.DB) *syncReceiver[*bboltproto.SyncFromBucketData] {
	return newSyncReceiver(db, func(tx *bbolt.Tx, bd *bboltproto.SyncFromBucketData) error {
		var reindexID uuid.UUID
		return applySyncedEntry(tx, bd, nil, map[string]bool{}, nil, "", &reindexID)
	}, func(uuid.UUID) {})
}

// syncRecords sends records through a receiver into db, returning it with what finish reports.
func syncRecords(db *bbolt.DB, records ...[]*bboltproto.SyncFromBucketData) (*syncReceiver[*bboltproto.SyncFromBucketData], error) {
	receiver := newTestSyncReceiver(db)
	for _, record := range records {
		for _, bd := range record {
			if err := receiver.receive(bd); err != nil {
				return receiver, err
			}
		}
	}
	return receiver, receiver.finish()
}

func storedEntries(t *testing.T, db *bbolt.DB, top []byte, key []byte) map[string]string {
	t.Helper()
	entries := map[string]string{}
	require.NoError(t, db.View(func(tx *bbolt.Tx) error {
		if bucket := tx.Bucket(top); bucket != nil && bucket.Bucket(key) != nil {
			return bucket.Bucket(key).ForEach(func(k, v []byte) error {
				entries[string(k)] = string(v)
				return nil
			})
		}
		return nil
	}))
	return entries
}

func recordEntries(record []*bboltproto.SyncFromBucketData) map[string]string {
	entries := map[string]string{}
	for _, entry := range record {
		entries[string(entry.SubKey)] = string(entry.SubValue)
	}
	return entries
}

func TestSyncReceiverStoresRecordsSoThatContentMatchingItsKeyWins(t *testing.T) {
	datasets := []commitHashDataset{{id: uuid.New(), revision: Hash{1}, parents: []Hash{{2}}}}
	key := computeCommitHash(slices.Clone(datasets), nil, "a", 1, "m")
	matching := syncRecordEntries("c", key, commitEntries(datasets, "a", 1, "m")...)
	forged := syncRecordEntries("c", key, commitEntries([]commitHashDataset{{id: datasets[0].id, revision: Hash{3}}}, "a", 1, "forged")...)
	other := uuid.New()
	extra := syncRecordEntries("c", key, [2][]byte{iDToPrefixedKey(other, commitDsPrefix), make([]byte, 32)})

	t.Run("one matching its key", func(t *testing.T) {
		db := syncTestDB(t)
		receiver, err := syncRecords(db, matching)
		require.NoError(t, err)
		require.Equal(t, recordEntries(matching), storedEntries(t, db, keyCommits, key[:]))
		require.Zero(t, receiver.unmatched)
	})
	t.Run("one not matching its key", func(t *testing.T) {
		db := syncTestDB(t)
		receiver, err := syncRecords(db, forged)
		require.NoError(t, err)
		require.Equal(t, recordEntries(forged), storedEntries(t, db, keyCommits, key[:]))
		require.Equal(t, 1, receiver.unmatched)
	})
	t.Run("a matching one after one that does not match", func(t *testing.T) {
		db := syncTestDB(t)
		_, err := syncRecords(db, append(slices.Clone(forged), extra...))
		require.NoError(t, err)
		receiver, err := syncRecords(db, matching)
		require.NoError(t, err)
		require.Equal(t, recordEntries(matching), storedEntries(t, db, keyCommits, key[:]), "replaced, with no entry of the other left")
		require.Equal(t, 1, receiver.replaced)
	})
	t.Run("a matching one after a stored one holding it and more", func(t *testing.T) {
		db := syncTestDB(t)
		storeRecord(t, db, append(slices.Clone(matching), extra...))
		receiver, err := syncRecords(db, matching)
		require.NoError(t, err)
		require.Equal(t, recordEntries(matching), storedEntries(t, db, keyCommits, key[:]), "the entry its key does not cover goes")
		require.Equal(t, 1, receiver.replaced)
	})
	t.Run("one that does not match after a matching one", func(t *testing.T) {
		db := syncTestDB(t)
		_, err := syncRecords(db, matching)
		require.NoError(t, err)
		_, err = syncRecords(db, forged, extra)
		require.NoError(t, err)
		require.Equal(t, recordEntries(matching), storedEntries(t, db, keyCommits, key[:]))
	})
	t.Run("a 2024 reason added to a matching one", func(t *testing.T) {
		db := syncTestDB(t)
		_, err := syncRecords(db, matching)
		require.NoError(t, err)
		_, err = syncRecords(db, append(slices.Clone(matching), syncRecordEntries("c", key, [2][]byte{commitKeyReason, []byte("r")})...))
		require.NoError(t, err)
		require.Equal(t, recordEntries(matching), storedEntries(t, db, keyCommits, key[:]))
	})
	t.Run("two that do not match", func(t *testing.T) {
		db := syncTestDB(t)
		_, err := syncRecords(db, forged)
		require.NoError(t, err)
		_, err = syncRecords(db, matching, extra)
		require.NoError(t, err)
		want := recordEntries(forged)
		want[string(iDToPrefixedKey(other, commitDsPrefix))] = string(make([]byte, 32))
		require.Equal(t, want, storedEntries(t, db, keyCommits, key[:]), "entries are added and stored ones kept")
	})
	t.Run("a DatasetRevision's direct import added to a matching one", func(t *testing.T) {
		db := syncTestDB(t)
		defaultNGR, importedNGR := Hash{4}, Hash{5}
		importedID := uuid.New()
		revisionKey := computeDatasetRevisionHash(defaultNGR, map[uuid.UUID]Hash{importedID: importedNGR})
		revision := syncRecordEntries("dsr", revisionKey, [2][]byte{{dsPrefix}, defaultNGR[:]}, [2][]byte{iDToPrefixedKey(importedID, ngPrefix), importedNGR[:]})
		direct := syncRecordEntries("dsr", revisionKey, [2][]byte{iDToPrefixedKey(importedID, dsPrefix), make([]byte, 32)})
		_, err := syncRecords(db, revision)
		require.NoError(t, err)
		_, err = syncRecords(db, direct)
		require.NoError(t, err)
		require.Len(t, storedEntries(t, db, keyDatasetRevisions, revisionKey[:]), 3, "its key does not cover direct imports")
	})
}

func TestSyncReceiverRefusesInvalidRecords(t *testing.T) {
	datasets := []commitHashDataset{{id: uuid.New(), revision: Hash{1}}}
	for name, record := range map[string][]*bboltproto.SyncFromBucketData{
		"a Commit with an entry no Commit holds": syncRecordEntries("c", Hash{1}, append(commitEntries(datasets, "a", 1, "m"), [2][]byte{[]byte("extra"), {1}})...),
		"a DatasetRevision with a short default": syncRecordEntries("dsr", Hash{4}, [2][]byte{{dsPrefix}, {1}}),
		"a Dataset entry under a short key": {{BucketName: "ds", Key: []byte{1, 2, 3}, IsBucket: true, SubKey: []byte{0}, SubValue: []byte("x")}},
	} {
		t.Run(name, func(t *testing.T) {
			receiver, err := syncRecords(syncTestDB(t), record)
			receiver.discard()
			require.ErrorIs(t, err, errSyncedRecordInvalid)
			require.Zero(t, runningSyncHolds(), "a refused sync drops what it held")
		})
	}
	t.Run("Commits without a message or an author, as earlier commits wrote them", func(t *testing.T) {
		for _, made := range []struct{ author, message string }{{"a", ""}, {"", "m"}} {
			key := computeCommitHash(slices.Clone(datasets), nil, made.author, 1, made.message)
			record := syncRecordEntries("c", key, commitEntries(datasets, made.author, 1, made.message)...)
			db := syncTestDB(t)
			receiver, err := syncRecords(db, record)
			require.NoError(t, err)
			require.Equal(t, recordEntries(record), storedEntries(t, db, keyCommits, key[:]))
			require.Zero(t, receiver.unmatched, "they match their key")
		}
	})
	t.Run("a stored Commit without a message, sent again", func(t *testing.T) {
		db := syncTestDB(t)
		record := syncRecordEntries("c", Hash{5}, commitEntries(datasets, "a", 1, "")...)
		storeRecord(t, db, record)
		_, err := syncRecords(db, record)
		require.NoError(t, err)
	})
	t.Run("a Commit made in 2024, with a reason and no Dataset or message", func(t *testing.T) {
		author := binary.BigEndian.AppendUint64([]byte("a"), 1)
		receiver, err := syncRecords(syncTestDB(t), syncRecordEntries("c", Hash{6}, [2][]byte{commitKeyAuthor, author}, [2][]byte{commitKeyReason, []byte("create")}))
		require.NoError(t, err)
		require.Equal(t, 1, receiver.unmatched)
	})
}

func TestSyncReceiverJoinsARecordSentInParts(t *testing.T) {
	db := syncTestDB(t)
	datasets := []commitHashDataset{{id: uuid.New(), revision: Hash{1}}}
	first := syncRecordEntries("c", computeCommitHash(slices.Clone(datasets), nil, "a", 1, "first"), commitEntries(datasets, "a", 1, "first")...)
	second := syncRecordEntries("c", computeCommitHash(slices.Clone(datasets), nil, "a", 2, "second"), commitEntries(datasets, "a", 2, "second")...)
	receiver, err := syncRecords(db, []*bboltproto.SyncFromBucketData{
		first[0], {BucketName: "c", Key: first[0].Key}, first[1], first[2], second[0], second[1], second[2],
	})
	require.NoError(t, err)
	for _, record := range [][]*bboltproto.SyncFromBucketData{first, second} {
		require.Equal(t, recordEntries(record), storedEntries(t, db, keyCommits, record[0].Key))
	}
	require.Zero(t, receiver.unmatched+receiver.replaced, "entries in a row make one record, a bare key between them none")
}

type ngrRecorder struct {
	syncObjectWriter
	keys []Hash
}

func (w *ngrRecorder) writeNGR(key, _ []byte) error {
	w.keys = append(w.keys, BytesToHash(key))
	return nil
}

func TestSyncNGRFromDSRSkipsMissingRevisions(t *testing.T) {
	db := syncTestDB(t)
	stored, missing := Hash{1}, Hash{2}
	recorder := &ngrRecorder{}
	require.NoError(t, db.Update(func(tx *bbolt.Tx) error {
		ngr, err := tx.CreateBucket(keyNamedGraphRevisions)
		require.NoError(t, err)
		require.NoError(t, ngr.Put(stored[:], []byte("content")))
		dsr, err := tx.CreateBucket(keyDatasetRevisions)
		require.NoError(t, err)
		revision, err := dsr.CreateBucket([]byte("revision"))
		require.NoError(t, err)
		require.NoError(t, revision.Put([]byte{dsPrefix}, stored[:]))
		require.NoError(t, revision.Put(iDToPrefixedKey(uuid.New(), ngPrefix), missing[:]))
		require.NoError(t, revision.Put(iDToPrefixedKey(uuid.New(), ngPrefix), emptyHash[:]))
		return syncNGRFromDSR(ngr, revision, recorder)
	}))
	require.ElementsMatch(t, []Hash{stored, emptyHash}, recorder.keys)
}

// A full sync sends every Dataset entry, branches included, before any Commit.
func TestSyncReceiverStoresBranchesOnlyOnceEveryRecordIsStored(t *testing.T) {
	datasets := []commitHashDataset{{id: uuid.New(), revision: Hash{1}}}
	branch := &bboltproto.SyncFromBucketData{
		BucketName: "ds", Key: datasets[0].id[:], IsBucket: true, SubKey: bytesToRefKey([]byte(DefaultBranch), refBranchPrefix),
	}
	storedBranch := func(db *bbolt.DB) bool {
		return len(storedEntries(t, db, keyDatasets, datasets[0].id[:])) > 0
	}

	key := computeCommitHash(slices.Clone(datasets), nil, "a", 1, "m")
	branch.SubValue = key[:]
	db := syncTestDB(t)
	_, err := syncRecords(db, []*bboltproto.SyncFromBucketData{branch}, syncRecordEntries("c", key, commitEntries(datasets, "a", 1, "m")...))
	require.NoError(t, err)
	require.True(t, storedBranch(db))

	require.False(t, holdsSyncEntries(t, db))

	db = syncTestDB(t)
	receiver := newTestSyncReceiver(db)
	require.NoError(t, receiver.receive(branch))
	require.NoError(t, receiver.write())
	for _, bd := range syncRecordEntries("c", key, append(commitEntries(datasets, "a", 1, "m"), [2][]byte{[]byte("extra"), {1}})...) {
		require.NoError(t, receiver.receive(bd))
	}
	require.ErrorIs(t, receiver.finish(), errSyncedRecordInvalid)
	require.False(t, storedBranch(db), "no branch is stored when a record is refused")
	receiver.discard()
	require.False(t, holdsSyncEntries(t, db))
}

func holdsSyncEntries(t *testing.T, db *bbolt.DB) bool {
	t.Helper()
	var holds bool
	require.NoError(t, db.View(func(tx *bbolt.Tx) error {
		holds = tx.Bucket(keySyncHeld) != nil
		return nil
	}))
	return holds
}

func TestSyncReceiverDropsOnlyEntriesNoRunningSyncHolds(t *testing.T) {
	db := syncTestDB(t)
	abandoned := uuid.New()
	require.NoError(t, db.Update(func(tx *bbolt.Tx) error {
		holds, err := tx.CreateBucket(keySyncHeld)
		if err != nil {
			return err
		}
		held, err := holds.CreateBucket(abandoned[:])
		if err != nil {
			return err
		}
		return held.Put([]byte{0}, []byte{1})
	}))
	branch := func(id uuid.UUID) *bboltproto.SyncFromBucketData {
		return &bboltproto.SyncFromBucketData{
			BucketName: "ds", Key: id[:], IsBucket: true, SubKey: bytesToRefKey([]byte(DefaultBranch), refBranchPrefix), SubValue: make([]byte, 32),
		}
	}
	running := func(id uuid.UUID) *syncReceiver[*bboltproto.SyncFromBucketData] {
		receiver := newTestSyncReceiver(db)
		require.NoError(t, receiver.receive(branch(id)))
		require.NoError(t, receiver.write())
		return receiver
	}
	heldBy := func() map[string]bool {
		held := map[string]bool{}
		require.NoError(t, db.View(func(tx *bbolt.Tx) error {
			return tx.Bucket(keySyncHeld).ForEach(func(k, _ []byte) error {
				held[string(k)] = true
				return nil
			})
		}))
		return held
	}

	first, second := uuid.New(), uuid.New()
	a := running(first)
	b := running(second)
	require.Equal(t, map[string]bool{string(a.holdID): true, string(b.holdID): true}, heldBy())

	require.NoError(t, a.finish())
	require.NotEmpty(t, storedEntries(t, db, keyDatasets, first[:]))
	require.Empty(t, storedEntries(t, db, keyDatasets, second[:]))
	require.Equal(t, map[string]bool{string(b.holdID): true}, heldBy())

	b.discard()
	require.Empty(t, storedEntries(t, db, keyDatasets, second[:]))
	require.False(t, holdsSyncEntries(t, db))
}

func TestSyncReceiverStoresMoreHeldEntriesThanABatch(t *testing.T) {
	db := syncTestDB(t)
	var entries []*bboltproto.SyncFromBucketData
	for range 2 * syncBatchBytes / (1 << 20) {
		id := uuid.New()
		entries = append(entries, &bboltproto.SyncFromBucketData{
			BucketName: "ds", Key: id[:], IsBucket: true, SubKey: []byte{dsIRIPrefix}, SubValue: make([]byte, 1<<20),
		})
	}
	_, err := syncRecords(db, entries)
	require.NoError(t, err)
	for _, entry := range entries {
		require.Len(t, storedEntries(t, db, keyDatasets, entry.Key), 1)
	}
	require.False(t, holdsSyncEntries(t, db))
}

// syncedDatasetRevision is a DatasetRevision record matching its key, importing the given NamedGraph revisions.
func syncedDatasetRevision(defaultNGR Hash, flat map[uuid.UUID]Hash, direct map[uuid.UUID]Hash) (Hash, []*bboltproto.SyncFromBucketData) {
	key := computeDatasetRevisionHash(defaultNGR, flat)
	entries := [][2][]byte{{{dsPrefix}, bytes.Clone(defaultNGR[:])}}
	for id, revision := range flat {
		entries = append(entries, [2][]byte{iDToPrefixedKey(id, ngPrefix), bytes.Clone(revision[:])})
	}
	for id, revision := range direct {
		entries = append(entries, [2][]byte{iDToPrefixedKey(id, dsPrefix), bytes.Clone(revision[:])})
	}
	return key, syncRecordEntries("dsr", key, entries...)
}

func TestSyncReceiverTakesOnlyDirectImportsAsACommitWritesThem(t *testing.T) {
	imported, unrelated := uuid.New(), uuid.New()
	importedKey, importedRevision := syncedDatasetRevision(Hash{7}, nil, nil)
	otherKey, otherRevision := syncedDatasetRevision(Hash{8}, nil, nil)
	flat := map[uuid.UUID]Hash{imported: {7}}
	key, withoutDirect := syncedDatasetRevision(Hash{1}, flat, nil)
	_, withDirect := syncedDatasetRevision(Hash{1}, flat, map[uuid.UUID]Hash{imported: importedKey})
	directOf := func(id uuid.UUID, revision Hash) []*bboltproto.SyncFromBucketData {
		return append(slices.Clone(withoutDirect), syncRecordEntries("dsr", key, [2][]byte{iDToPrefixedKey(id, dsPrefix), bytes.Clone(revision[:])})...)
	}

	for name, test := range map[string]struct {
		addition []*bboltproto.SyncFromBucketData
		taken    bool
	}{
		"one naming the flat import's DatasetRevision": {withDirect, true},
		"one naming a Dataset not imported":            {directOf(unrelated, Hash{9}), false},
		"one naming another DatasetRevision":           {directOf(imported, otherKey), false},
	} {
		t.Run(name, func(t *testing.T) {
			db := syncTestDB(t)
			_, err := syncRecords(db, importedRevision, otherRevision, withoutDirect)
			require.NoError(t, err)
			_, err = syncRecords(db, test.addition)
			require.NoError(t, err)
			want := withoutDirect
			if test.taken {
				want = test.addition
			}
			require.Equal(t, recordEntries(want), storedEntries(t, db, keyDatasetRevisions, key[:]))

			db = syncTestDB(t)
			receiver, err := syncRecords(db, importedRevision, otherRevision, test.addition)
			require.NoError(t, err)
			require.Equal(t, !test.taken, receiver.unmatched == 1, "a new one is counted as not matching its key")
		})
	}
}

func TestSyncReceiverReindexesDatasetsUnderAReplacedRecord(t *testing.T) {
	id := uuid.New()
	graph := []byte("graph")
	graphKey := Hash(sha256.Sum256(graph))
	revisionKey, revision := syncedDatasetRevision(graphKey, nil, nil)
	forgedRevision := changedSyncRecord(revision, func(entry *bboltproto.SyncFromBucketData) { entry.SubValue[0] ^= 1 })
	datasets := []commitHashDataset{{id: id, revision: revisionKey}}
	commitKey := computeCommitHash(slices.Clone(datasets), nil, "a", 1, "m")
	commit := syncRecordEntries("c", commitKey, commitEntries(datasets, "a", 1, "m")...)
	forgedCommit := syncRecordEntries("c", commitKey, commitEntries(datasets, "a", 1, "forged")...)
	master := &bboltproto.SyncFromBucketData{
		BucketName: "ds", Key: id[:], IsBucket: true, SubKey: bytesToRefKey([]byte(DefaultBranch), refBranchPrefix), SubValue: commitKey[:],
	}

	for name, records := range map[string][2][][]*bboltproto.SyncFromBucketData{
		"a Commit":          {{revision, forgedCommit}, {commit}},
		"a DatasetRevision": {{forgedRevision, commit}, {revision}},
	} {
		t.Run(name, func(t *testing.T) {
			db := syncTestDB(t)
			_, err := syncRecords(db, append(records[0], []*bboltproto.SyncFromBucketData{master})...)
			require.NoError(t, err)
			var reindexed []uuid.UUID
			receiver := newTestSyncReceiver(db)
			receiver.reindex = func(id uuid.UUID) { reindexed = append(reindexed, id) }
			for _, record := range records[1] {
				for _, bd := range record {
					require.NoError(t, receiver.receive(bd))
				}
			}
			require.NoError(t, receiver.finish())
			require.Equal(t, []uuid.UUID{id}, reindexed)
		})
	}
	t.Run("a NamedGraphRevision", func(t *testing.T) {
		db := syncTestDB(t)
		putNamedGraphRevision(t, db, graphKey, []byte("forged"))
		_, err := syncRecords(db, revision, commit, []*bboltproto.SyncFromBucketData{master})
		require.NoError(t, err)
		var reindexed []uuid.UUID
		receiver := newTestSyncReceiver(db)
		receiver.reindex = func(id uuid.UUID) { reindexed = append(reindexed, id) }
		require.NoError(t, receiver.receive(&bboltproto.SyncFromBucketData{BucketName: "ngr", Key: graphKey[:], Value: graph}))
		require.NoError(t, receiver.finish())
		require.Equal(t, []uuid.UUID{id}, reindexed)
	})
}

func putNamedGraphRevision(t *testing.T, db *bbolt.DB, key Hash, content []byte) {
	t.Helper()
	require.NoError(t, db.Update(func(tx *bbolt.Tx) error {
		revisions, err := tx.CreateBucketIfNotExists(keyNamedGraphRevisions)
		if err != nil {
			return err
		}
		return revisions.Put(key[:], content)
	}))
}

func storedNamedGraphRevision(t *testing.T, db *bbolt.DB, key Hash) string {
	t.Helper()
	var content string
	require.NoError(t, db.View(func(tx *bbolt.Tx) error {
		content = string(tx.Bucket(keyNamedGraphRevisions).Get(key[:]))
		return nil
	}))
	return content
}

func TestSyncReceiverReplacesContentNotMatchingItsKey(t *testing.T) {
	db := syncTestDB(t)
	content := []byte("content")
	key := Hash(sha256.Sum256(content))
	putNamedGraphRevision(t, db, key, []byte("forged"))
	revision := func(content []byte) []*bboltproto.SyncFromBucketData {
		return []*bboltproto.SyncFromBucketData{{BucketName: "ngr", Key: key[:], Value: content}}
	}

	receiver, err := syncRecords(db, revision([]byte("other")))
	require.NoError(t, err)
	require.Equal(t, "forged", storedNamedGraphRevision(t, db, key), "content not matching its key replaces nothing")
	require.Zero(t, receiver.replaced)

	receiver, err = syncRecords(db, revision(content))
	require.NoError(t, err)
	require.Equal(t, string(content), storedNamedGraphRevision(t, db, key))
	require.Equal(t, 1, receiver.replaced)
}

func TestSyncFromRemoteReplacesALocalRecordNotMatchingItsKey(t *testing.T) {
	ctx := context.Background()
	config := largeGraphServerConfig(t)
	source, err := CreateLocalRepository(config.RepoDir, "default@semanticstep.net", "default", true)
	require.NoError(t, err)
	stage := source.OpenStage(DefaultTriplexMode)
	graph := stage.CreateNamedGraph(IRI("urn:uuid:" + uuid.NewString()))
	graph.CreateIRINode("a").AddStatement(graph.CreateIRINode("p"), String("a"))
	_, _, err = stage.Commit(ctx, "commit", DefaultBranch)
	require.NoError(t, err)
	commits := storedSyncRecords(t, source, keyCommits, "c")
	require.NoError(t, source.Close())

	local := createLocalFullRepository(t)
	storeRecord(t, local.(*localFullRepository).db, changedSyncRecord(commits[0], func(entry *bboltproto.SyncFromBucketData) {
		if bytes.Equal(entry.SubKey, commitKeyMessage) {
			entry.SubValue = []byte("forged")
		}
	}))
	remote, _ := dialLargeCommitRepository(t, serveLargeGraphRepository(t, config))
	require.NoError(t, local.SyncFrom(ctx, remote))
	require.Equal(t, recordEntries(commits[0]), storedEntries(t, local.(*localFullRepository).db, keyCommits, commits[0][0].Key))
}

func TestSyncFromLocalChecksRecordsAsASyncFromRemoteDoes(t *testing.T) {
	ctx := context.Background()
	ngIRI := IRI("urn:uuid:" + uuid.NewString())
	newSource := func(t *testing.T) (*localFullRepository, []*bboltproto.SyncFromBucketData) {
		source := createLocalFullRepository(t).(*localFullRepository)
		stage := source.OpenStage(DefaultTriplexMode)
		graph := stage.CreateNamedGraph(ngIRI)
		graph.CreateIRINode("a").AddStatement(graph.CreateIRINode("p"), String("a"))
		_, _, err := stage.Commit(ctx, "commit", DefaultBranch)
		require.NoError(t, err)
		return source, storedSyncRecords(t, source, keyCommits, "c")[0]
	}
	forged := func(commit []*bboltproto.SyncFromBucketData) []*bboltproto.SyncFromBucketData {
		return changedSyncRecord(commit, func(entry *bboltproto.SyncFromBucketData) {
			if bytes.Equal(entry.SubKey, commitKeyMessage) {
				entry.SubValue = []byte("forged")
			}
		})
	}

	for name, options := range map[string][]SyncOption{"every Dataset": nil, "one Dataset": {WithDatasetIRIs(ngIRI)}} {
		t.Run(name, func(t *testing.T) {
			t.Run("refuses a source's invalid record", func(t *testing.T) {
				source, commit := newSource(t)
				storeRecord(t, source.db, syncRecordEntries("c", BytesToHash(commit[0].Key), [2][]byte{[]byte("extra"), []byte("x")}))
				target := createLocalFullRepository(t).(*localFullRepository)
				require.ErrorIs(t, target.SyncFrom(ctx, source, options...), errSyncedRecordInvalid)
				require.Zero(t, runningSyncHolds(), "a refused sync drops what it held")
				datasetKey := commit[slices.IndexFunc(commit, func(entry *bboltproto.SyncFromBucketData) bool { return entry.SubKey[0] == commitDsPrefix })].SubKey
				require.Empty(t, storedEntries(t, target.db, keyDatasets, datasetKey[1:]), "no branch names the refused record")
			})
			t.Run("replaces a target's record not matching its key", func(t *testing.T) {
				source, commit := newSource(t)
				target := createLocalFullRepository(t).(*localFullRepository)
				storeRecord(t, target.db, forged(commit))
				require.NoError(t, target.SyncFrom(ctx, source, options...))
				require.Equal(t, recordEntries(commit), storedEntries(t, target.db, keyCommits, commit[0].Key))
			})
			t.Run("replaces a target's record holding more than its key covers", func(t *testing.T) {
				source, commit := newSource(t)
				target := createLocalFullRepository(t).(*localFullRepository)
				extra := uuid.New()
				storeRecord(t, target.db, append(slices.Clone(commit), syncRecordEntries("c", BytesToHash(commit[0].Key),
					[2][]byte{iDToPrefixedKey(extra, commitDsPrefix), make([]byte, 32)})...))
				require.NoError(t, target.SyncFrom(ctx, source, options...))
				require.Equal(t, recordEntries(commit), storedEntries(t, target.db, keyCommits, commit[0].Key))
			})
			t.Run("keeps a target's record matching its key", func(t *testing.T) {
				source, commit := newSource(t)
				target := createLocalFullRepository(t).(*localFullRepository)
				storeRecord(t, target.db, commit)
				storeRecord(t, source.db, append(forged(commit), syncRecordEntries("c", BytesToHash(commit[0].Key), [2][]byte{commitKeyReason, []byte("r")})...))
				require.NoError(t, target.SyncFrom(ctx, source, options...))
				require.Equal(t, recordEntries(commit), storedEntries(t, target.db, keyCommits, commit[0].Key))
			})
		})
	}
}

func TestCommitReplacesStoredRecordsNotMatchingTheirKey(t *testing.T) {
	ctx := context.Background()
	ngIRI := IRI("urn:uuid:" + uuid.NewString())
	commitIn := func(r *localFullRepository) Hash {
		r.config.timeNow = func() time.Time { return time.Unix(1750000000, 0) }
		st := r.OpenStage(DefaultTriplexMode)
		ng := st.CreateNamedGraph(ngIRI)
		ng.CreateIRINode("a").AddStatement(ng.CreateIRINode("p"), String("a"))
		key, _, err := st.Commit(ctx, "commit", DefaultBranch)
		require.NoError(t, err)
		return key
	}
	open := func() *localFullRepository {
		repo, err := CreateLocalRepository(filepath.Join(t.TempDir(), "repo"), "default@semanticstep.net", "default", true)
		require.NoError(t, err)
		t.Cleanup(func() { _ = repo.Close() })
		return repo.(*localFullRepository)
	}
	original := open()
	key := commitIn(original)
	commits := storedSyncRecords(t, original, keyCommits, "c")
	revisions := storedSyncRecords(t, original, keyDatasetRevisions, "dsr")

	squatted := open()
	storeRecord(t, squatted.db, append(changedSyncRecord(commits[0], func(entry *bboltproto.SyncFromBucketData) {
		if bytes.Equal(entry.SubKey, commitKeyMessage) {
			entry.SubValue = []byte("forged")
		}
	}), syncRecordEntries("c", key, [2][]byte{iDToPrefixedKey(uuid.New(), commitDsPrefix), make([]byte, 32)})...))
	storeRecord(t, squatted.db, append(slices.Clone(revisions[0]),
		syncRecordEntries("dsr", BytesToHash(revisions[0][0].Key), [2][]byte{iDToPrefixedKey(uuid.New(), ngPrefix), make([]byte, 32)})...))
	require.Equal(t, key, commitIn(squatted))
	require.Equal(t, recordEntries(commits[0]), storedEntries(t, squatted.db, keyCommits, key[:]))
	require.Equal(t, recordEntries(revisions[0]), storedEntries(t, squatted.db, keyDatasetRevisions, revisions[0][0].Key))
	log, err := squatted.Log(ctx, nil, nil)
	require.NoError(t, err)
	require.True(t, slices.ContainsFunc(log, func(entry RepositoryLogEntry) bool { return entry.Fields["commit_id"] == key.String() }),
		"the commit is logged")
}
