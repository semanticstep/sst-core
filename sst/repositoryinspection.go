// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bytes"
	"context"
	"encoding/json"
	"time"

	"github.com/semanticstep/sst-core/bboltproto"
	"go.etcd.io/bbolt"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

const (
	inspectionPreviewBytes = 4096
	inspectionPageBytes    = 1 << 20
	inspectionMaxKeyBytes  = 32768
	inspectionScanEntries  = 10000
	inspectionScanBytes    = 8 << 20
)

type repositoryInspectionService struct {
	bboltproto.UnimplementedRepositoryInspectionServiceServer
	lookup      maintenanceRepositoryLookup
	commitOrder inspectionCommitOrder
	db          *bbolt.DB
}

// NewRepositoryInspector provides read-only inspection of an already-open BBolt
// database through the existing protocol interface, without starting a server.
// The caller owns the database and must keep it open while using the inspector.
// The inspector never writes to or closes the database. Callers exposing it over
// a network must enforce access control, as Repository servers do for the RPCs.
func NewRepositoryInspector(db *bbolt.DB) bboltproto.RepositoryInspectionServiceServer {
	return &repositoryInspectionService{db: db}
}

type inspectionScanCursor struct {
	Hash          []byte   `json:"hash"`
	Scope         [][]byte `json:"scope"`
	After         [][]byte `json:"after"`
	TransactionID uint64   `json:"transaction_id"`
}

func validateInspectionPath(path [][]byte) error {
	if len(path) > 64 {
		return status.Error(codes.InvalidArgument, "Bucket path exceeds 64 components")
	}
	var size int
	for _, part := range path {
		if len(part) == 0 || len(part) > inspectionMaxKeyBytes {
			return status.Error(codes.InvalidArgument, "Bucket path contains an invalid key")
		}
		size += len(part)
	}
	if size > 64<<10 {
		return status.Error(codes.InvalidArgument, "Bucket path exceeds 64 KiB")
	}
	return nil
}

func inspectionPageLimit(limit int32) (int, error) {
	if limit < 0 || limit > 500 {
		return 0, status.Error(codes.InvalidArgument, "page limit must be between 1 and 500, or zero for 100")
	}
	if limit == 0 {
		limit = 100
	}
	return int(limit), nil
}

// Each operation shares the Repository's handle and lifecycle admission. The
// deadline bounds the lifetime of the read transaction, including Hash scans.
func (s *repositoryInspectionService) view(ctx context.Context, name string, expectedID uint64, read func(context.Context, *bbolt.Tx) error) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	db := s.db
	if db != nil {
		if name != "" {
			return wrapError(status.Error(codes.InvalidArgument, "a database inspector does not accept a Repository Entry name"))
		}
	} else {
		if s.lookup == nil {
			return wrapError(status.Error(codes.FailedPrecondition, "inspection database is unavailable"))
		}
		repo, err := s.lookup(ctx, name)
		if err != nil {
			return upgradeRPCError(err)
		}
		r, ok := repo.(*localFullRepository)
		if !ok {
			return status.Error(codes.Unimplemented, "BBolt inspection requires a Local Full Repository")
		}
		if err := r.enter(); err != nil {
			return upgradeRPCError(err)
		}
		defer r.leave()
		db = r.db
	}
	return db.View(func(tx *bbolt.Tx) error {
		if err := ctx.Err(); err != nil {
			return status.FromContextError(err).Err()
		}
		if expectedID != 0 && uint64(tx.ID()) != expectedID {
			return status.Error(codes.Aborted, "Repository changed; reload the page or restart the export")
		}
		return read(ctx, tx)
	})
}

func inspectionBucket(tx *bbolt.Tx, path [][]byte) (*bbolt.Bucket, error) {
	var bucket *bbolt.Bucket
	for i, part := range path {
		if i == 0 {
			bucket = tx.Bucket(part)
		} else {
			bucket = bucket.Bucket(part)
		}
		if bucket == nil {
			return nil, status.Error(codes.NotFound, "Bucket not found")
		}
	}
	return bucket, nil
}

func inspectionEntry(key, value []byte, child *bbolt.Bucket) *bboltproto.InspectionEntry {
	entry := &bboltproto.InspectionEntry{
		Key: bytes.Clone(key), IsBucket: child != nil, ValueSize: int64(len(value)),
		ValuePreview: bytes.Clone(value[:min(len(value), inspectionPreviewBytes)]),
	}
	if child != nil {
		entry.Sequence = child.Sequence()
	}
	return entry
}

func (s *repositoryInspectionService) ReadBucket(ctx context.Context, request *bboltproto.ReadBucketRequest) (*bboltproto.ReadBucketReply, error) {
	if err := validateInspectionPath(request.GetPath()); err != nil {
		return nil, err
	}
	limit, err := inspectionPageLimit(request.GetLimit())
	if err != nil {
		return nil, err
	}
	if len(request.GetAfter()) > inspectionMaxKeyBytes || len(request.GetFocus()) > inspectionMaxKeyBytes || len(request.GetAfter()) != 0 && len(request.GetFocus()) != 0 {
		return nil, status.Error(codes.InvalidArgument, "invalid page cursor or focus key")
	}
	if request.GetSortCommitsByTime() && (len(request.GetPath()) != 1 || string(request.GetPath()[0]) != "c" || request.GetReverse()) {
		return nil, status.Error(codes.InvalidArgument, "Commit time ordering requires the c Bucket")
	}
	reply := &bboltproto.ReadBucketReply{}
	err = s.view(ctx, request.GetRepoName(), request.GetExpectedTransactionId(), func(ctx context.Context, tx *bbolt.Tx) error {
		reply.TransactionId, reply.DatabaseSize = uint64(tx.ID()), tx.Size()
		reply.PageSize = int32(tx.DB().Info().PageSize)
		stats := tx.DB().Stats()
		reply.FreePages, reply.PendingPages = int64(stats.FreePageN), int64(stats.PendingPageN)
		bucket, err := inspectionBucket(tx, request.GetPath())
		if err != nil {
			return err
		}
		cursor := tx.Cursor()
		child := tx.Bucket
		if bucket != nil {
			reply.Sequence = bucket.Sequence()
			cursor, child = bucket.Cursor(), bucket.Bucket
		}
		summaryBudget := inspectionSummaryPageBudget
		reply.SummariesIncluded = request.GetIncludeSummaries()
		reply.Reversed = request.GetReverse()
		reply.CommitsTimeSorted = request.GetSortCommitsByTime()
		if len(request.GetPath()) == 2 {
			reply.DatasetIri = readInspectionDatasetIRI(string(request.GetPath()[0]), request.GetPath()[1], bucket)
		}
		readEntry := func(key, value []byte) *bboltproto.InspectionEntry {
			nested := child(key)
			entry := inspectionEntry(key, value, nested)
			if request.GetIncludeSummaries() && len(request.GetPath()) == 1 {
				if string(request.GetPath()[0]) == "ngr" && nested == nil {
					entry.Summary = &bboltproto.InspectionSummary{NamedGraphIri: readInspectionNamedGraphIRI(value)}
				} else {
					entry.Summary = readInspectionSummary(ctx, string(request.GetPath()[0]), key, nested, &summaryBudget)
				}
			}
			if request.GetIncludeSummaries() && len(request.GetPath()) == 2 && string(request.GetPath()[0]) == "ds" && nested == nil {
				entry.Summary = readInspectionDatasetReference(ctx, bucket, key, value)
			}
			return entry
		}
		key, value := cursor.First()
		next := cursor.Next
		if request.GetReverse() {
			key, value = cursor.Last()
			next = cursor.Prev
		}
		if len(request.GetFocus()) != 0 {
			key, value = cursor.Seek(request.GetFocus())
			if !bytes.Equal(key, request.GetFocus()) {
				return status.Error(codes.NotFound, "entry not found")
			}
			reply.Entries = append(reply.Entries, readEntry(key, value))
			return nil
		}
		if request.GetSortCommitsByTime() {
			ordered, err := s.commitOrder.after(ctx, bucket, request.GetAfter())
			if err != nil {
				if ctx.Err() != nil {
					return status.FromContextError(ctx.Err()).Err()
				}
				return status.Error(codes.FailedPrecondition, err.Error())
			}
			position := 0
			next = func() ([]byte, []byte) {
				if position == len(ordered) {
					return nil, nil
				}
				key := ordered[position].key
				position++
				return key, bucket.Get(key)
			}
			key, value = next()
		} else if len(request.GetAfter()) != 0 {
			key, value = cursor.Seek(request.GetAfter())
			if request.GetReverse() {
				if key == nil {
					key, value = cursor.Last()
				} else {
					key, value = cursor.Prev()
				}
			} else if bytes.Equal(key, request.GetAfter()) {
				key, value = cursor.Next()
			}
		}
		var size int
		for ; key != nil; key, value = next() {
			if err := ctx.Err(); err != nil {
				return status.FromContextError(err).Err()
			}
			if len(reply.Entries) == limit {
				reply.NextAfter = bytes.Clone(reply.Entries[len(reply.Entries)-1].Key)
				break
			}
			entry := readEntry(key, value)
			entrySize := proto.Size(entry) + 16
			if size+entrySize > inspectionPageBytes {
				reply.NextAfter = bytes.Clone(reply.Entries[len(reply.Entries)-1].Key)
				break
			}
			reply.Entries = append(reply.Entries, entry)
			size += entrySize
		}
		return nil
	})
	return reply, err
}

func (s *repositoryInspectionService) ReadValue(ctx context.Context, request *bboltproto.ReadValueRequest) (*bboltproto.ReadValueReply, error) {
	if err := validateInspectionPath(request.GetPath()); err != nil {
		return nil, err
	}
	if len(request.GetPath()) == 0 || len(request.GetKey()) == 0 || len(request.GetKey()) > inspectionMaxKeyBytes || request.GetOffset() < 0 || request.GetLimit() < 0 || request.GetLimit() > 1<<20 {
		return nil, status.Error(codes.InvalidArgument, "invalid value path, key, offset, or limit")
	}
	limit := request.GetLimit()
	if limit == 0 {
		limit = 64 << 10
	}
	reply := &bboltproto.ReadValueReply{}
	err := s.view(ctx, request.GetRepoName(), request.GetExpectedTransactionId(), func(_ context.Context, tx *bbolt.Tx) error {
		bucket, err := inspectionBucket(tx, request.GetPath())
		if err != nil {
			return err
		}
		key, value := bucket.Cursor().Seek(request.GetKey())
		if !bytes.Equal(key, request.GetKey()) {
			return status.Error(codes.NotFound, "value not found")
		}
		if bucket.Bucket(key) != nil {
			return status.Error(codes.FailedPrecondition, "key identifies a Bucket, not a value")
		}
		reply.TotalSize, reply.TransactionId = int64(len(value)), uint64(tx.ID())
		if request.GetOffset() > reply.TotalSize {
			return status.Error(codes.OutOfRange, "offset exceeds value size")
		}
		offset := int(request.GetOffset())
		end := offset + min(len(value)-offset, int(limit))
		reply.Data = bytes.Clone(value[offset:end])
		if end < len(value) {
			reply.NextOffset = int64(end)
		}
		return nil
	})
	return reply, err
}

func inspectionPathPrefix(path, prefix [][]byte) bool {
	if len(path) < len(prefix) {
		return false
	}
	for i := range prefix {
		if !bytes.Equal(path[i], prefix[i]) {
			return false
		}
	}
	return true
}

func cloneInspectionPath(path [][]byte) [][]byte {
	result := make([][]byte, len(path))
	for i, part := range path {
		result[i] = bytes.Clone(part)
	}
	return result
}

// Values can be large. Check cancellation between bounded windows and retain
// enough overlap to match binary or Base58 Hashes across window boundaries.
func inspectionHashMatch(ctx context.Context, value, hash, text []byte) (bool, error) {
	for offset := 0; offset < len(value); offset += 64 << 10 {
		if err := ctx.Err(); err != nil {
			return false, status.FromContextError(err).Err()
		}
		window := value[offset:min(len(value), offset+(64<<10)+len(text)-1)]
		if bytes.Contains(window, hash) || bytes.Contains(window, text) {
			return true, nil
		}
	}
	return false, nil
}

func (s *repositoryInspectionService) FindHashReferences(ctx context.Context, request *bboltproto.FindHashReferencesRequest) (*bboltproto.FindHashReferencesReply, error) {
	if err := validateInspectionPath(request.GetPath()); err != nil {
		return nil, err
	}
	limit, err := inspectionPageLimit(request.GetLimit())
	if err != nil {
		return nil, err
	}
	if len(request.GetHash()) != len(Hash{}) || len(request.GetCursor()) > 256<<10 {
		return nil, status.Error(codes.InvalidArgument, "a 32-byte Hash and a valid scan cursor are required")
	}
	var after [][]byte
	expectedID := request.GetExpectedTransactionId()
	if len(request.GetCursor()) != 0 {
		var cursor inspectionScanCursor
		if err := json.Unmarshal(request.GetCursor(), &cursor); err != nil || len(cursor.After) < 2 || cursor.TransactionID == 0 {
			return nil, status.Error(codes.InvalidArgument, "invalid Hash scan cursor")
		}
		if !bytes.Equal(cursor.Hash, request.GetHash()) || len(cursor.Scope) != len(request.GetPath()) || !inspectionPathPrefix(cursor.Scope, request.GetPath()) || expectedID != 0 && expectedID != cursor.TransactionID {
			return nil, status.Error(codes.InvalidArgument, "Hash scan cursor belongs to a different query or transaction")
		}
		after, expectedID = cursor.After, cursor.TransactionID
		if err := validateInspectionPath(after[:len(after)-1]); err != nil {
			return nil, err
		}
		if key := after[len(after)-1]; len(key) == 0 || len(key) > inspectionMaxKeyBytes {
			return nil, status.Error(codes.InvalidArgument, "invalid Hash scan cursor key")
		}
	}
	scopes := [][][]byte{{[]byte("c")}, {[]byte("ds")}, {[]byte("dsr")}, {[]byte("log")}}
	if len(request.GetPath()) != 0 {
		scopes = [][][]byte{request.GetPath()}
	}
	if len(after) != 0 {
		valid := false
		for _, scope := range scopes {
			valid = valid || len(after) > len(scope) && inspectionPathPrefix(after, scope)
		}
		if !valid {
			return nil, status.Error(codes.InvalidArgument, "scan cursor does not belong to the requested scope")
		}
	}
	reply := &bboltproto.FindHashReferencesReply{}
	text := []byte(BytesToHash(request.GetHash()).String())
	err = s.view(ctx, request.GetRepoName(), expectedID, func(ctx context.Context, tx *bbolt.Tx) error {
		reply.TransactionId = uint64(tx.ID())
		var last [][]byte
		var scannedBytes, replyBytes int
		var walk func([][]byte, *bbolt.Bucket, [][]byte) (bool, error)
		walk = func(path [][]byte, bucket *bbolt.Bucket, resume [][]byte) (bool, error) {
			if err := validateInspectionPath(path); err != nil {
				return false, status.Error(codes.ResourceExhausted, "Hash scan exceeds maximum Bucket path size")
			}
			cursor := bucket.Cursor()
			key, value := cursor.First()
			if len(resume) != 0 {
				key, value = cursor.Seek(resume[0])
			}
			for ; key != nil; key, value = cursor.Next() {
				if err := ctx.Err(); err != nil {
					return false, status.FromContextError(err).Err()
				}
				matchedCursor := len(resume) != 0 && bytes.Equal(key, resume[0])
				if matchedCursor && len(resume) == 1 {
					continue
				}
				if child := bucket.Bucket(key); child != nil {
					if len(path) >= 64 {
						return false, status.Error(codes.ResourceExhausted, "Hash scan exceeds maximum Bucket depth")
					}
					var suffix [][]byte
					if matchedCursor {
						suffix = resume[1:]
					}
					stop, err := walk(append(cloneInspectionPath(path), bytes.Clone(key)), child, suffix)
					if err != nil || stop {
						return stop, err
					}
					continue
				}
				matched, err := inspectionHashMatch(ctx, value, request.GetHash(), text)
				if err != nil {
					return false, err
				}
				reply.ScannedEntries++
				scannedBytes += len(value)
				last = append(cloneInspectionPath(path), bytes.Clone(key))
				if matched {
					reply.Matches = append(reply.Matches, &bboltproto.HashReferenceMatch{Path: cloneInspectionPath(path), Entry: inspectionEntry(key, value, nil)})
					replyBytes += len(key) + min(len(value), inspectionPreviewBytes) + 128
					for _, part := range path {
						replyBytes += len(part)
					}
				}
				if len(reply.Matches) >= limit || reply.ScannedEntries >= inspectionScanEntries || scannedBytes >= inspectionScanBytes || replyBytes >= inspectionPageBytes-(128<<10) {
					return true, nil
				}
			}
			return false, nil
		}
		for _, scope := range scopes {
			if len(after) != 0 && bytes.Compare(scope[0], after[0]) < 0 {
				continue
			}
			bucket, err := inspectionBucket(tx, scope)
			if status.Code(err) == codes.NotFound && len(request.GetPath()) == 0 {
				continue
			}
			if err != nil {
				return err
			}
			var resume [][]byte
			if inspectionPathPrefix(after, scope) {
				resume = after[len(scope):]
			}
			stop, err := walk(scope, bucket, resume)
			if err != nil {
				return err
			}
			if stop {
				reply.NextCursor, err = json.Marshal(inspectionScanCursor{Hash: request.GetHash(), Scope: request.GetPath(), After: last, TransactionID: uint64(tx.ID())})
				return err
			}
		}
		return nil
	})
	return reply, err
}
