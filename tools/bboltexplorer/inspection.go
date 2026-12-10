// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/semanticstep/sst-core/bboltproto"
	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/sstauth"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/oauth"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

type inspectionCall func(context.Context, string, proto.Message) (proto.Message, error)

// Only the SST header is needed for labels and filenames in older-server replies.
func inspectionNamedGraphIRI(value []byte) string {
	const magic = "SST-1.0\x00"
	if !bytes.HasPrefix(value, []byte(magic)) {
		return ""
	}
	length, size := binary.Uvarint(value[len(magic):])
	if size <= 0 || length > 64<<10 || length > uint64(len(value)-len(magic)-size) {
		return ""
	}
	iri := value[len(magic)+size : len(magic)+size+int(length)]
	if !utf8.Valid(iri) {
		return ""
	}
	return string(iri)
}

// The source read lock keeps the borrowed database open throughout each call.
func (s *explorerServer) inspectSource(ctx context.Context, request proto.Message) (proto.Message, error) {
	if s.isRemote {
		return s.inspectRemote(ctx, request)
	}
	s.inspectionMu.Lock()
	if s.localInspector == nil || s.localInspectorDB != s.db {
		s.localInspector = sst.NewRepositoryInspector(s.db)
		s.localInspectorDB = s.db
	}
	inspector := s.localInspector
	s.inspectionMu.Unlock()
	switch request := request.(type) {
	case *bboltproto.ReadBucketRequest:
		return inspector.ReadBucket(ctx, request)
	case *bboltproto.ReadValueRequest:
		return inspector.ReadValue(ctx, request)
	case *bboltproto.FindHashReferencesRequest:
		return inspector.FindHashReferences(ctx, request)
	default:
		return nil, status.Error(codes.InvalidArgument, "unknown inspection request")
	}
}

func callInspectionRPC(ctx context.Context, target string, request proto.Message) (proto.Message, error) {
	address, _, _ := strings.Cut(target, "#")
	conn, err := grpc.NewClient(address, grpc.WithTransportCredentials(credentials.NewTLS(nil)), grpc.WithDisableServiceConfig())
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	return invokeInspectionRPC(ctx, conn, target, request)
}

func invokeInspectionRPC(ctx context.Context, conn *grpc.ClientConn, target string, request proto.Message) (proto.Message, error) {
	_, entry, _ := strings.Cut(target, "#")
	var options []grpc.CallOption
	if provider, ok := sstauth.AuthProviderFromContext(ctx).(sstauth.Provider); ok {
		token, err := provider.Oauth2Token()
		if err != nil {
			return nil, status.Error(codes.Unauthenticated, "Remote authentication failed; check .env.sst-cli")
		}
		options = append(options, grpc.PerRPCCredentials(oauth.NewOauthAccess(token)))
	}
	client := bboltproto.NewRepositoryInspectionServiceClient(conn)
	switch message := request.(type) {
	case *bboltproto.ReadBucketRequest:
		message.RepoName = entry
		return client.ReadBucket(ctx, message, options...)
	case *bboltproto.ReadValueRequest:
		message.RepoName = entry
		return client.ReadValue(ctx, message, options...)
	case *bboltproto.FindHashReferencesRequest:
		message.RepoName = entry
		return client.FindHashReferences(ctx, message, options...)
	default:
		return nil, status.Error(codes.InvalidArgument, "unknown inspection request")
	}
}

// The source lock keeps this connection bound to the selected Repository.
// gRPC multiplexes concurrent reads and reconnects after transport failures.
func (s *explorerServer) inspectionConnection() (*grpc.ClientConn, error) {
	s.inspectionMu.Lock()
	defer s.inspectionMu.Unlock()
	if s.inspectionConn == nil {
		address, _, _ := strings.Cut(s.source, "#")
		conn, err := grpc.NewClient(address, grpc.WithTransportCredentials(credentials.NewTLS(nil)), grpc.WithDisableServiceConfig())
		if err != nil {
			return nil, err
		}
		s.inspectionConn = conn
	}
	return s.inspectionConn, nil
}

// Caller holds the source read lock, keeping all chunks bound to one target.
func (s *explorerServer) inspectRemote(ctx context.Context, request proto.Message) (proto.Message, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if s.ctx != nil {
		if provider := sstauth.AuthProviderFromContext(s.ctx); provider != nil {
			ctx = sstauth.ContextWithAuthProvider(ctx, provider)
		}
	}
	if s.inspect != nil {
		return s.inspect(ctx, s.source, request)
	}
	conn, err := s.inspectionConnection()
	if err != nil {
		return nil, err
	}
	return invokeInspectionRPC(ctx, conn, s.source, request)
}

func writeInspectionError(w http.ResponseWriter, err error) {
	code := http.StatusBadGateway
	switch status.Code(err) {
	case codes.InvalidArgument, codes.OutOfRange:
		code = http.StatusBadRequest
	case codes.NotFound:
		code = http.StatusNotFound
	case codes.Unauthenticated:
		code = http.StatusUnauthorized
	case codes.PermissionDenied:
		code = http.StatusForbidden
	case codes.Aborted, codes.FailedPrecondition:
		code = http.StatusConflict
	case codes.Unavailable:
		code = http.StatusServiceUnavailable
	case codes.DeadlineExceeded:
		code = http.StatusGatewayTimeout
	case codes.ResourceExhausted:
		code = http.StatusRequestEntityTooLarge
	case codes.Unimplemented:
		writeError(w, http.StatusNotImplemented, errors.New("remote BBolt inspection requires a server with RepositoryInspectionService"))
		return
	}
	writeError(w, code, err)
}

func inspectionBrowserEntry(entry *bboltproto.InspectionEntry, path [][]byte) browserEntry {
	result := entryFor(entry.GetKey(), entry.GetValuePreview(), entry.GetIsBucket(), path)
	result.ValueSize = int(entry.GetValueSize())
	result.RawValue = base64.StdEncoding.EncodeToString(entry.GetValuePreview())
	result.ValueTruncated = int64(len(entry.GetValuePreview())) < entry.GetValueSize()
	if entry.GetSummary() != nil {
		result.Summary = summaryForBrowser(entry.GetSummary())
	}
	if len(path) == 2 && string(path[0]) == "ds" && !entry.GetIsBucket() && (result.Summary == nil || result.Summary.GetReferenceType() == "") {
		// Older servers can provide object summaries without Dataset reference
		// summaries. Classify existing keys locally; Commit details load later.
		summary := &bboltproto.InspectionSummary{ReferenceType: "unknown", Message: "Unrecognized Dataset record"}
		key, value := entry.GetKey(), entry.GetValuePreview()
		switch {
		case len(key) == 1 && key[0] == 3:
			summary.ReferenceType = "dataset_iri"
		case len(key) > 1 && key[0] == 0:
			summary.ReferenceType, summary.ReferenceName = "branch", string(key[1:])
		case len(key) == 33 && key[0] == 2:
			summary.ReferenceType = "unnamed"
			value = key[1:]
		}
		if summary.ReferenceType == "branch" || summary.ReferenceType == "unnamed" {
			summary.Message = "Commit details unavailable"
			if len(value) == 32 {
				summary.ReferencedCommit = bytes.Clone(value)
			} else {
				summary.Message = "Invalid Commit reference"
			}
		}
		result.Summary = summaryForBrowser(summary)
		result.Summary.DetailsPending = len(summary.ReferencedCommit) == 32
	}
	if iri := entry.GetSummary().GetNamedGraphIri(); iri != "" {
		result.NamedGraphIRI, result.Interpretation = iri, iri
	}
	return result
}

func inspectionQuery(r *http.Request) ([][]byte, uint64, error) {
	path, err := decodePath(r.URL.Query()["path"])
	if err != nil {
		return nil, 0, err
	}
	var transactionID uint64
	if text := r.URL.Query().Get("tx"); text != "" {
		transactionID, err = strconv.ParseUint(text, 10, 64)
	}
	return path, transactionID, err
}

func (s *explorerServer) checkInspectionSource(w http.ResponseWriter, r *http.Request) bool {
	if !s.isRemote || s.source == "" {
		writeError(w, http.StatusNotImplemented, errors.New("this operation requires a Remote Repository with BBolt inspection"))
		return false
	}
	if source := r.URL.Query().Get("source"); source != "" && source != s.source {
		writeError(w, http.StatusConflict, errors.New("Repository selection changed; reload the inspection"))
		return false
	}
	return true
}

func (s *explorerServer) inspectionBucketPage(w http.ResponseWriter, r *http.Request) {
	if s.isRemote && !s.checkInspectionSource(w, r) {
		return
	}
	path, transactionID, err := inspectionQuery(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	limit, err := pageLimit(r.URL.Query().Get("limit"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	after, afterErr := decodeOptional(r.URL.Query().Get("after"))
	focus, focusErr := decodeOptional(r.URL.Query().Get("focus"))
	if text := r.URL.Query().Get("focusText"); text != "" {
		focus, focusErr = decodeInspectionKey(text, r.URL.Query().Get("focusFormat"))
	}
	if err := errors.Join(afterErr, focusErr); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	started := time.Now()
	includeSummaries := len(path) == 1 && (string(path[0]) == "c" || string(path[0]) == "ds" || string(path[0]) == "dsr" || string(path[0]) == "log" || string(path[0]) == "ngr") || len(path) == 2 && (string(path[0]) == "ds" || string(path[0]) == "dsr")
	reverse := len(path) == 1 && string(path[0]) == "log"
	sortCommits := len(path) == 1 && string(path[0]) == "c"
	message, err := s.inspectSource(r.Context(), &bboltproto.ReadBucketRequest{Path: path, After: after, Focus: focus, Limit: int32(limit), ExpectedTransactionId: transactionID, IncludeSummaries: includeSummaries, Reverse: reverse, SortCommitsByTime: sortCommits})
	w.Header().Set("Server-Timing", fmt.Sprintf("inspection;dur=%.1f", float64(time.Since(started).Microseconds())/1000))
	if err != nil {
		writeInspectionError(w, err)
		return
	}
	reply, ok := message.(*bboltproto.ReadBucketReply)
	if !ok || reply == nil {
		writeError(w, http.StatusBadGateway, errors.New("invalid Bucket inspection response"))
		return
	}
	result := bucketPage{Path: displayPath(path), Entries: make([]browserEntry, 0, len(reply.GetEntries())), NextAfter: encode(reply.GetNextAfter()), TransactionID: strconv.FormatUint(reply.GetTransactionId(), 10)}
	result.DatasetIRI = reply.GetDatasetIri()
	if includeSummaries && !reply.GetSummariesIncluded() {
		result.SummaryNotice = "Object summaries require an updated Repository server."
	}
	if reverse && !reply.GetReversed() {
		result.SummaryNotice = "Descending log pagination requires an updated Repository server."
	}
	if sortCommits && !reply.GetCommitsTimeSorted() {
		result.SummaryNotice = "Commit time ordering requires an updated Repository server."
	}
	for _, entry := range reply.GetEntries() {
		browserEntry := inspectionBrowserEntry(entry, path)
		if !s.isRemote && len(path) == 1 && string(path[0]) == "c" && browserEntry.Summary != nil && browserEntry.Summary.Message != "" {
			browserEntry.Interpretation += " — " + browserEntry.Summary.Message
		}
		result.Entries = append(result.Entries, browserEntry)
	}
	// A focused header lookup also supports older inspection servers whose
	// previews may end before a long NamedGraph IRI.
	if len(path) == 1 && string(path[0]) == "ngr" && len(focus) == 32 && len(result.Entries) == 1 {
		entry := &result.Entries[0]
		if entry.NamedGraphIRI == "" && entry.ValueSize > 4096 && entry.Kind == "value" {
			message, err := s.inspectSource(r.Context(), &bboltproto.ReadValueRequest{
				Path: path, Key: focus, Limit: (64 << 10) + 18, ExpectedTransactionId: reply.GetTransactionId(),
			})
			if header, ok := message.(*bboltproto.ReadValueReply); err == nil && ok && header.GetTransactionId() == reply.GetTransactionId() {
				entry.NamedGraphIRI = inspectionNamedGraphIRI(header.GetData())
			}
		}
	}
	writeJSON(w, result)
}

func decodeInspectionKey(text, format string) ([]byte, error) {
	switch format {
	case "hash":
		hash, err := sst.StringToHash(strings.TrimSpace(text))
		return hash[:], err
	case "uuid":
		id, err := uuid.Parse(strings.TrimSpace(text))
		return id[:], err
	case "hex":
		return hex.DecodeString(strings.TrimPrefix(strings.TrimSpace(text), "0x"))
	case "base64":
		return base64.StdEncoding.DecodeString(strings.TrimSpace(text))
	case "text":
		return []byte(text), nil
	default:
		return nil, errors.New("unknown key format")
	}
}

func (s *explorerServer) inspectionValue(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	w.Header().Set("Cache-Control", "no-store")
	if !s.requireSource(w) {
		return
	}
	if source := r.URL.Query().Get("source"); source != "" && source != s.source {
		writeError(w, http.StatusConflict, errors.New("Repository selection changed; reopen the value"))
		return
	}
	path, transactionID, err := inspectionQuery(r)
	key, keyErr := decodeOptional(r.URL.Query().Get("key"))
	if err := errors.Join(err, keyErr); err != nil || len(path) == 0 || len(key) == 0 {
		writeError(w, http.StatusBadRequest, errors.New("a valid Bucket path and key are required"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	request := &bboltproto.ReadValueRequest{Path: path, Key: key, ExpectedTransactionId: transactionID}
	var offset int64
	var totalSize int64
	for {
		message, err := s.inspectSource(ctx, request)
		if err != nil {
			if offset == 0 {
				writeInspectionError(w, err)
			}
			return
		}
		reply, ok := message.(*bboltproto.ReadValueReply)
		valid := ok && reply != nil && reply.GetTransactionId() != 0 && reply.GetTotalSize() >= offset
		if valid {
			end := offset + int64(len(reply.GetData()))
			valid = end <= reply.GetTotalSize() && len(reply.GetData()) <= 64<<10 &&
				(request.ExpectedTransactionId == 0 || reply.GetTransactionId() == request.ExpectedTransactionId) &&
				(offset == 0 || reply.GetTotalSize() == totalSize) &&
				(reply.GetNextOffset() == 0 && end == reply.GetTotalSize() || reply.GetNextOffset() == end && end > offset && end < reply.GetTotalSize())
		}
		if !valid {
			if offset == 0 {
				writeError(w, http.StatusBadGateway, errors.New("invalid value inspection response"))
			}
			return
		}
		if r.URL.Query().Get("download") != "1" {
			writeJSON(w, map[string]any{"data": base64.StdEncoding.EncodeToString(reply.GetData()), "totalSize": reply.GetTotalSize(), "nextOffset": reply.GetNextOffset(), "transactionId": strconv.FormatUint(reply.GetTransactionId(), 10)})
			return
		}
		if offset == 0 {
			totalSize = reply.GetTotalSize()
			w.Header().Set("Content-Type", "application/octet-stream")
			filename := "sst-record.bin"
			if len(path) == 1 && string(path[0]) == "ngr" {
				filename = "namedgraph.sst"
				if len(key) == 32 {
					filename = fullHashText(key) + ".sst"
				}
				if iri := inspectionNamedGraphIRI(reply.GetData()); iri != "" {
					filename = base64.RawURLEncoding.EncodeToString([]byte(iri)) + ".sst"
				}
			}
			w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
			w.Header().Set("Content-Length", strconv.FormatInt(reply.GetTotalSize(), 10))
			request.ExpectedTransactionId = reply.GetTransactionId()
		}
		if _, err := w.Write(reply.GetData()); err != nil {
			return
		}
		if reply.GetNextOffset() == 0 {
			return
		}
		offset, request.Offset = reply.GetNextOffset(), reply.GetNextOffset()
	}
}

type inspectionReference struct {
	Path  []pathPart   `json:"path"`
	Entry browserEntry `json:"entry"`
}

func (s *explorerServer) inspectionReferences(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	w.Header().Set("Cache-Control", "no-store")
	if !s.checkInspectionSource(w, r) {
		return
	}
	path, transactionID, err := inspectionQuery(r)
	hash, hashErr := sst.StringToHash(r.URL.Query().Get("hash"))
	cursor, cursorErr := decodeOptional(r.URL.Query().Get("cursor"))
	if err := errors.Join(err, hashErr, cursorErr); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("invalid Hash inspection request: %w", err))
		return
	}
	message, err := s.inspectRemote(r.Context(), &bboltproto.FindHashReferencesRequest{Path: path, Hash: hash[:], Cursor: cursor, ExpectedTransactionId: transactionID})
	if err != nil {
		writeInspectionError(w, err)
		return
	}
	reply, ok := message.(*bboltproto.FindHashReferencesReply)
	if !ok || reply == nil {
		writeError(w, http.StatusBadGateway, errors.New("invalid Hash inspection response"))
		return
	}
	matches := make([]inspectionReference, 0, len(reply.GetMatches()))
	for _, match := range reply.GetMatches() {
		matches = append(matches, inspectionReference{Path: displayPath(match.GetPath()), Entry: inspectionBrowserEntry(match.GetEntry(), match.GetPath())})
	}
	writeJSON(w, map[string]any{"matches": matches, "nextCursor": encode(reply.GetNextCursor()), "scannedEntries": reply.GetScannedEntries(), "transactionId": strconv.FormatUint(reply.GetTransactionId(), 10)})
}

func (s *explorerServer) remoteOverview(w http.ResponseWriter, r *http.Request) {
	result := databaseOverview{Mode: "remote", Path: s.source, Buckets: []browserEntry{}, RawOnly: s.repo == nil, Warnings: append([]string(nil), s.warnings...)}
	message, inspectionErr := s.inspectRemote(r.Context(), &bboltproto.ReadBucketRequest{})
	if inspectionErr == nil {
		reply, ok := message.(*bboltproto.ReadBucketReply)
		if !ok || reply == nil {
			writeError(w, http.StatusBadGateway, errors.New("invalid Bucket inspection response"))
			return
		}
		result.RawBuckets, result.Size = true, reply.GetDatabaseSize()
		result.PageSize, result.FreePages, result.PendingPages = int(reply.GetPageSize()), int(reply.GetFreePages()), int(reply.GetPendingPages())
		result.TransactionID, result.NextAfter = strconv.FormatUint(reply.GetTransactionId(), 10), encode(reply.GetNextAfter())
		for _, entry := range reply.GetEntries() {
			result.Buckets = append(result.Buckets, inspectionBrowserEntry(entry, nil))
		}
	} else if s.repo == nil {
		writeInspectionError(w, inspectionErr)
		return
	} else {
		result.Warnings = append(result.Warnings, "Raw BBolt inspection is unavailable: "+inspectionErr.Error()+". An updated server and Admin access are required.")
	}
	if s.repo != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		if s.ctx != nil {
			if provider := sstauth.AuthProviderFromContext(s.ctx); provider != nil {
				ctx = sstauth.ContextWithAuthProvider(ctx, provider)
			}
		}
		info, err := s.repo.Info(ctx, "")
		if err != nil && !result.RawBuckets {
			writeError(w, http.StatusBadGateway, err)
			return
		}
		if err == nil {
			result.Size, result.Datasets, result.Commits, result.Revisions = info.MasterDBSize, info.NumberOfDatasets, info.NumberOfCommits, info.NumberOfDatasetRevisions
		} else {
			result.RawOnly = true
			result.Warnings = append(result.Warnings, "Repository statistics are unavailable: "+err.Error())
		}
	}
	writeJSON(w, result)
}
