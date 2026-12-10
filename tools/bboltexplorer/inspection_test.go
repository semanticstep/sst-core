// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/semanticstep/sst-core/bboltproto"
	"github.com/semanticstep/sst-core/sst"
	"github.com/stretchr/testify/require"
	"go.etcd.io/bbolt"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
)

func TestFocusedNamedGraphIRIFromOlderInspectionServer(t *testing.T) {
	iri := "urn:example:" + strings.Repeat("x", 5000)
	value := append([]byte("SST-1.0\x00"), binary.AppendUvarint(nil, uint64(len(iri)))...)
	value = append(value, iri...)
	hash := bytes.Repeat([]byte{1}, 32)
	var calls int
	s := &explorerServer{isRemote: true, source: "test:443", inspect: func(_ context.Context, _ string, request proto.Message) (proto.Message, error) {
		calls++
		switch request := request.(type) {
		case *bboltproto.ReadBucketRequest:
			return &bboltproto.ReadBucketReply{TransactionId: 7, Entries: []*bboltproto.InspectionEntry{{Key: hash, ValuePreview: value[:4096], ValueSize: int64(len(value))}}}, nil
		case *bboltproto.ReadValueRequest:
			require.EqualValues(t, 7, request.ExpectedTransactionId)
			require.LessOrEqual(t, request.Limit, int32((64<<10)+18))
			return &bboltproto.ReadValueReply{TransactionId: 7, Data: value, TotalSize: int64(len(value))}, nil
		default:
			return nil, errors.New("unexpected request")
		}
	}}
	response := inspectionHTTPRequest(t, s, "/api/bucket?path=bmdy&focus="+encode(hash), http.StatusOK)
	var page bucketPage
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &page))
	require.Equal(t, iri, page.Entries[0].NamedGraphIRI)
	require.Equal(t, 2, calls)
}

func TestDatasetReferenceFromOlderInspectionServer(t *testing.T) {
	hash := sst.Hash{1, 2, 3}
	path := [][]byte{[]byte("ds"), make([]byte, 16)}
	for _, test := range []struct {
		key  []byte
		kind string
		name string
	}{
		{append([]byte{0}, []byte("master")...), "branch", "master"},
		{append([]byte{2}, hash[:]...), "unnamed", ""},
		{[]byte{3}, "dataset_iri", ""},
		{[]byte{4}, "unknown", ""},
	} {
		t.Run(test.kind, func(t *testing.T) {
			entry := inspectionBrowserEntry(&bboltproto.InspectionEntry{Key: test.key, ValuePreview: hash[:]}, path)
			require.NotNil(t, entry.Summary)
			require.Equal(t, test.kind, entry.Summary.ReferenceType)
			require.Equal(t, test.name, entry.Summary.ReferenceName)
			if test.kind == "branch" || test.kind == "unnamed" {
				require.True(t, entry.Summary.DetailsPending)
				require.Equal(t, hash.String(), entry.Summary.ReferencedCommit)
			}
		})
	}
	entry := inspectionBrowserEntry(&bboltproto.InspectionEntry{
		Key: []byte{0, 'x'}, Summary: &bboltproto.InspectionSummary{ReferenceType: "branch", ReferenceName: "x", Message: "Known message"},
	}, path)
	require.Equal(t, "Known message", entry.Summary.Message)
	require.False(t, entry.Summary.DetailsPending)
}

func TestCommitDetailsDecodedWithoutRemoteSummaries(t *testing.T) {
	entry := inspectionBrowserEntry(&bboltproto.InspectionEntry{Key: []byte("message"), ValuePreview: []byte("Update equipment")}, [][]byte{[]byte("c"), make([]byte, 32)})
	require.Equal(t, "Commit message", entry.Meaning)
	require.NotNil(t, entry.Summary)
	require.Equal(t, "Update equipment", entry.Summary.Message)
}

func TestInspectionConnectionReuseAndSourceChange(t *testing.T) {
	s := &explorerServer{source: "localhost:5582", isRemote: true}
	t.Cleanup(s.closeSource)
	first, err := s.inspectionConnection()
	require.NoError(t, err)
	connections := make(chan *grpc.ClientConn, 16)
	for range 16 {
		go func() {
			s.mu.RLock()
			defer s.mu.RUnlock()
			conn, err := s.inspectionConnection()
			if err != nil {
				connections <- nil
				return
			}
			connections <- conn
		}()
	}
	for range 16 {
		require.Same(t, first, <-connections)
	}
	s.closeSource()
	require.Equal(t, connectivity.Shutdown, first.GetState())
	s.source = "localhost:5583"
	second, err := s.inspectionConnection()
	require.NoError(t, err)
	require.NotSame(t, first, second)
	require.Equal(t, "localhost:5583", second.Target())
}

func TestLocalInspectionCacheFollowsDatabaseHandle(t *testing.T) {
	open := func(name string) *bbolt.DB {
		t.Helper()
		db, err := bbolt.Open(filepath.Join(t.TempDir(), "test.db"), 0o600, nil)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, db.Close()) })
		require.NoError(t, db.Update(func(tx *bbolt.Tx) error {
			bucket, err := tx.CreateBucket([]byte("c"))
			if err != nil {
				return err
			}
			_, err = bucket.CreateBucket([]byte(name))
			return err
		}))
		return db
	}
	first, second := open("first"), open("second")
	s := newExplorerServer(first, first.Path())
	request := &bboltproto.ReadBucketRequest{Path: [][]byte{[]byte("c")}, SortCommitsByTime: true}
	message, err := s.inspectSource(context.Background(), request)
	require.NoError(t, err)
	require.Equal(t, "first", string(message.(*bboltproto.ReadBucketReply).Entries[0].Key))
	previous := s.localInspector
	s.db = second
	message, err = s.inspectSource(context.Background(), request)
	require.NoError(t, err)
	require.NotSame(t, previous, s.localInspector)
	require.Equal(t, "second", string(message.(*bboltproto.ReadBucketReply).Entries[0].Key))
}

func inspectionHTTPRequest(t *testing.T, s *explorerServer, target string, code int) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
	require.Equal(t, code, w.Code, w.Body.String())
	return w
}

func TestRemoteInspectionHTTP(t *testing.T) {
	root := t.TempDir()
	hash := sst.Hash{1, 2, 3}
	value := bytes.Repeat([]byte{0, 1, 255}, 50000)
	for _, name := range []string{"default", "target"} {
		repo, err := sst.CreateLocalRepository(filepath.Join(root, name), "test@example.com", name, true)
		require.NoError(t, err)
		require.NoError(t, repo.(interface{ DB() *bbolt.DB }).DB().Update(func(tx *bbolt.Tx) error {
			bucket, err := tx.CreateBucket([]byte("inspection"))
			if err != nil {
				return err
			}
			if err := bucket.Put(hash[:], value); err != nil {
				return err
			}
			if err := bucket.Put([]byte("entry-name"), []byte(name)); err != nil {
				return err
			}
			child, err := bucket.CreateBucket([]byte("nested"))
			if err != nil {
				return err
			}
			return child.Put([]byte("reference"), hash[:])
		}))
		require.NoError(t, repo.Close())
	}
	server, err := sst.NewSuperServer(&sst.RepositoryServerConfig{RepoDir: root, DeriveInfo: &sst.SSTDeriveInfo{}})
	require.NoError(t, err)
	listener := bufconn.Listen(1 << 20)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.GracefulStopAndClose(); _ = listener.Close() })
	conn, err := grpc.NewClient("passthrough:///inspection-http-test",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	client := bboltproto.NewRepositoryInspectionServiceClient(conn)
	s := &explorerServer{source: "server.test:443#target", mode: "remote", isRemote: true}
	s.inspect = func(ctx context.Context, target string, request proto.Message) (proto.Message, error) {
		require.Equal(t, s.source, target)
		_, entry, _ := strings.Cut(target, "#")
		_, bounded := ctx.Deadline()
		require.True(t, bounded)
		switch request := request.(type) {
		case *bboltproto.ReadBucketRequest:
			request.RepoName = entry
			return client.ReadBucket(ctx, request)
		case *bboltproto.ReadValueRequest:
			request.RepoName = entry
			return client.ReadValue(ctx, request)
		case *bboltproto.FindHashReferencesRequest:
			request.RepoName = entry
			return client.FindHashReferences(ctx, request)
		default:
			t.Fatalf("unexpected inspection request %T", request)
			return nil, nil
		}
	}
	// Open the Entry before the byte comparison to isolate inspection from startup.
	_, err = client.ReadBucket(context.Background(), &bboltproto.ReadBucketRequest{RepoName: "target"})
	require.NoError(t, err)
	dbPath := filepath.Join(root, "target", "bbolt.db")
	before, err := os.ReadFile(dbPath)
	require.NoError(t, err)
	var overview databaseOverview
	require.NoError(t, json.Unmarshal(inspectionHTTPRequest(t, s, "/api/overview", http.StatusOK).Body.Bytes(), &overview))
	require.True(t, overview.RawBuckets)
	require.True(t, overview.RawOnly)
	require.NotEmpty(t, overview.TransactionID)
	query := url.Values{"source": {s.source}, "path": {encode([]byte("inspection"))}, "limit": {"1"}}
	var first bucketPage
	require.NoError(t, json.Unmarshal(inspectionHTTPRequest(t, s, "/api/bucket?"+query.Encode(), http.StatusOK).Body.Bytes(), &first))
	require.Len(t, first.Entries, 1)
	require.Equal(t, hashText(hash[:]), first.Entries[0].Key)
	require.Equal(t, hash.String(), first.Entries[0].FullHash)
	require.Equal(t, encode(hash[:]), first.Entries[0].Raw)
	require.True(t, first.Entries[0].ValueTruncated)
	require.NotEmpty(t, first.Entries[0].RawValue)
	query.Set("after", first.NextAfter)
	query.Set("tx", first.TransactionID)
	var second bucketPage
	require.NoError(t, json.Unmarshal(inspectionHTTPRequest(t, s, "/api/bucket?"+query.Encode(), http.StatusOK).Body.Bytes(), &second))
	require.Equal(t, "entry-name", second.Entries[0].Key)
	query.Del("after")
	query.Set("focusText", hash.String())
	query.Set("focusFormat", "hash")
	var focused bucketPage
	require.NoError(t, json.Unmarshal(inspectionHTTPRequest(t, s, "/api/bucket?"+query.Encode(), http.StatusOK).Body.Bytes(), &focused))
	require.Len(t, focused.Entries, 1)
	require.Equal(t, first.Entries, focused.Entries)
	query.Del("focusText")
	query.Del("focusFormat")
	query.Set("key", encode(hash[:]))
	preview := inspectionHTTPRequest(t, s, "/api/value?"+query.Encode(), http.StatusOK)
	var raw struct {
		Data          []byte `json:"data"`
		TotalSize     int64  `json:"totalSize"`
		NextOffset    int64  `json:"nextOffset"`
		TransactionID string `json:"transactionId"`
	}
	require.NoError(t, json.Unmarshal(preview.Body.Bytes(), &raw))
	require.Len(t, raw.Data, 64<<10)
	require.EqualValues(t, len(value), raw.TotalSize)
	require.Equal(t, first.TransactionID, raw.TransactionID)
	query.Set("download", "1")
	download := inspectionHTTPRequest(t, s, "/api/value?"+query.Encode(), http.StatusOK)
	require.Equal(t, value, download.Body.Bytes())
	require.Equal(t, strconv.Itoa(len(value)), download.Header().Get("Content-Length"))
	require.Equal(t, "application/octet-stream", download.Header().Get("Content-Type"))
	query.Set("hash", hash.String())
	var matches struct {
		Matches []inspectionReference `json:"matches"`
	}
	require.NoError(t, json.Unmarshal(inspectionHTTPRequest(t, s, "/api/references?"+query.Encode(), http.StatusOK).Body.Bytes(), &matches))
	require.Len(t, matches.Matches, 1)
	require.Equal(t, "reference", matches.Matches[0].Entry.Key)
	query.Set("source", "server.test:443#default")
	for _, endpoint := range []string{"bucket", "value", "references"} {
		inspectionHTTPRequest(t, s, "/api/"+endpoint+"?"+query.Encode(), http.StatusConflict)
	}
	for _, endpoint := range []string{"datasets", "graph"} {
		inspectionHTTPRequest(t, s, "/api/"+endpoint, http.StatusNotImplemented)
	}
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/integrity", strings.NewReader(`{}`)))
	require.Equal(t, http.StatusNotImplemented, w.Code)
	after, err := os.ReadFile(dbPath)
	require.NoError(t, err)
	require.Equal(t, before, after)
	require.NoDirExists(t, filepath.Join(root, "target", ".sst-maintenance"))
}

func TestRemoteInspectionErrorsAndValidation(t *testing.T) {
	for _, tc := range []struct {
		code codes.Code
		http int
	}{
		{codes.Unimplemented, http.StatusNotImplemented},
		{codes.PermissionDenied, http.StatusForbidden},
		{codes.Unauthenticated, http.StatusUnauthorized},
		{codes.Aborted, http.StatusConflict},
		{codes.NotFound, http.StatusNotFound},
	} {
		t.Run(tc.code.String(), func(t *testing.T) {
			s := &explorerServer{source: "server.test:443", isRemote: true, inspect: func(context.Context, string, proto.Message) (proto.Message, error) {
				return nil, status.Error(tc.code, "inspection unavailable")
			}}
			inspectionHTTPRequest(t, s, "/api/overview", tc.http)
			inspectionHTTPRequest(t, s, "/api/bucket", tc.http)
		})
	}
	s := &explorerServer{source: "server.test:443", isRemote: true, inspect: func(context.Context, string, proto.Message) (proto.Message, error) {
		t.Fatal("invalid query reached RPC")
		return nil, nil
	}}
	for _, target := range []string{"/api/bucket?tx=bad", "/api/bucket?focusText=invalid&focusFormat=hex", "/api/value", "/api/references?hash=bad"} {
		inspectionHTTPRequest(t, s, target, http.StatusBadRequest)
	}
	for _, format := range []string{"hash", "uuid", "hex", "base64", "text"} {
		text := map[string]string{"hash": (sst.Hash{1}).String(), "uuid": "e1dd6f58-4d13-4a2c-a1c3-60197cb0d721", "hex": "00ff", "base64": "AP8=", "text": "hello"}[format]
		key, err := decodeInspectionKey(text, format)
		require.NoError(t, err)
		require.NotEmpty(t, key)
	}
}

func TestRemoteInspectionSummaryCompatibility(t *testing.T) {
	for _, supported := range []bool{false, true} {
		calls := 0
		s := &explorerServer{source: "server.test:443", isRemote: true}
		s.inspect = func(_ context.Context, _ string, message proto.Message) (proto.Message, error) {
			calls++
			request := message.(*bboltproto.ReadBucketRequest)
			require.True(t, request.IncludeSummaries)
			require.True(t, request.SortCommitsByTime)
			entry := &bboltproto.InspectionEntry{Key: make([]byte, 32), IsBucket: true}
			if supported {
				entry.Summary = &bboltproto.InspectionSummary{Message: "Update equipment", Author: "alice@example.com"}
			}
			return &bboltproto.ReadBucketReply{Entries: []*bboltproto.InspectionEntry{entry}, TransactionId: 7, SummariesIncluded: supported, CommitsTimeSorted: supported}, nil
		}
		var page bucketPage
		require.NoError(t, json.Unmarshal(inspectionHTTPRequest(t, s, "/api/bucket?path="+encode([]byte("c")), http.StatusOK).Body.Bytes(), &page))
		require.Equal(t, 1, calls)
		if supported {
			require.Empty(t, page.SummaryNotice)
			require.Equal(t, "Update equipment", page.Entries[0].Summary.Message)
		} else {
			require.NotEmpty(t, page.SummaryNotice)
			require.Nil(t, page.Entries[0].Summary)
		}
	}
}

type inspectionOverviewRepository struct {
	sst.Repository
	info sst.RepositoryInfo
	err  error
}

func (r inspectionOverviewRepository) Info(context.Context, string) (sst.RepositoryInfo, error) {
	return r.info, r.err
}

func TestRemoteInspectionOverviewCompatibility(t *testing.T) {
	for _, code := range []codes.Code{codes.Unimplemented, codes.PermissionDenied} {
		s := &explorerServer{
			source: "server.test:443", isRemote: true,
			repo: inspectionOverviewRepository{info: sst.RepositoryInfo{NumberOfDatasets: 3}},
			inspect: func(context.Context, string, proto.Message) (proto.Message, error) {
				return nil, status.Error(code, "raw inspection unavailable")
			},
		}
		var overview databaseOverview
		require.NoError(t, json.Unmarshal(inspectionHTTPRequest(t, s, "/api/overview", http.StatusOK).Body.Bytes(), &overview))
		require.False(t, overview.RawBuckets)
		require.False(t, overview.RawOnly)
		require.EqualValues(t, 3, overview.Datasets)
		require.NotEmpty(t, overview.Warnings)
	}
	s := &explorerServer{
		source: "server.test:443", isRemote: true,
		repo: inspectionOverviewRepository{err: status.Error(codes.FailedPrecondition, "invalid history")},
		inspect: func(context.Context, string, proto.Message) (proto.Message, error) {
			return &bboltproto.ReadBucketReply{TransactionId: 7}, nil
		},
	}
	var overview databaseOverview
	require.NoError(t, json.Unmarshal(inspectionHTTPRequest(t, s, "/api/overview", http.StatusOK).Body.Bytes(), &overview))
	require.True(t, overview.RawOnly)
	require.True(t, overview.RawBuckets)
	require.NotEmpty(t, overview.Warnings)
}

func TestRemoteInspectionRejectsBrokenDownloads(t *testing.T) {
	for _, broken := range []string{"offset", "transaction", "size", "rpc"} {
		t.Run(broken, func(t *testing.T) {
			s := &explorerServer{source: "server.test:443", isRemote: true}
			s.inspect = func(_ context.Context, _ string, message proto.Message) (proto.Message, error) {
				request := message.(*bboltproto.ReadValueRequest)
				if request.Offset == 0 {
					return &bboltproto.ReadValueReply{Data: []byte("abc"), TotalSize: 6, NextOffset: 3, TransactionId: 7}, nil
				}
				require.EqualValues(t, 7, request.ExpectedTransactionId)
				reply := &bboltproto.ReadValueReply{Data: []byte("def"), TotalSize: 6, TransactionId: 7}
				switch broken {
				case "offset":
					reply.NextOffset = 4
				case "transaction":
					reply.TransactionId = 8
				case "size":
					reply.TotalSize = 7
				case "rpc":
					return nil, status.Error(codes.Aborted, "Repository changed")
				}
				return reply, nil
			}
			// A real HTTP response must expose the interrupted body as an error.
			httpServer := httptest.NewServer(s.routes())
			defer httpServer.Close()
			response, err := http.Get(httpServer.URL + "/api/value?path=" + encode([]byte("c")) + "&key=" + encode([]byte("key")) + "&download=1")
			require.NoError(t, err)
			defer response.Body.Close()
			data, err := io.ReadAll(response.Body)
			require.ErrorIs(t, err, io.ErrUnexpectedEOF)
			require.Equal(t, "abc", string(data))
		})
	}
}

func TestInspectionDownloadUsesSSTExtensionForNamedGraphs(t *testing.T) {
	hash := sst.Hash{1, 2, 3}
	for _, bucket := range []string{"ngr", "c"} {
		t.Run(bucket, func(t *testing.T) {
			s := &explorerServer{source: "server.test:443", isRemote: true}
			s.inspect = func(_ context.Context, _ string, message proto.Message) (proto.Message, error) {
				request := message.(*bboltproto.ReadValueRequest)
				if request.Offset == 0 {
					return &bboltproto.ReadValueReply{Data: []byte("abc"), TotalSize: 6, NextOffset: 3, TransactionId: 7}, nil
				}
				require.EqualValues(t, 7, request.ExpectedTransactionId)
				return &bboltproto.ReadValueReply{Data: []byte("def"), TotalSize: 6, TransactionId: 7}, nil
			}
			response := inspectionHTTPRequest(t, s, "/api/value?path="+encode([]byte(bucket))+"&key="+encode(hash[:])+"&download=1", http.StatusOK)
			require.Equal(t, "abcdef", response.Body.String())
			require.Equal(t, "6", response.Header().Get("Content-Length"))
			filename := "sst-record.bin"
			if bucket == "ngr" {
				filename = fullHashText(hash[:]) + ".sst"
			}
			require.Equal(t, `attachment; filename="`+filename+`"`, response.Header().Get("Content-Disposition"))
		})
	}
}

func TestNamedGraphDownloadNameFollowsIRI(t *testing.T) {
	iri := "http://ontology.semanticstep.net/lci"
	filename := "aHR0cDovL29udG9sb2d5LnNlbWFudGljc3RlcC5uZXQvbGNp.sst"
	_, err := os.Stat(filepath.Join("..", "..", "vocabularies", "dict", filename))
	require.NoError(t, err)
	header := append([]byte("SST-1.0\x00"), binary.AppendUvarint(nil, uint64(len(iri)))...)
	header = append(header, iri...)
	var filenames []string
	for _, revision := range []byte{1, 2} {
		hash := sst.Hash{revision}
		content := append(bytes.Clone(header), revision)
		s := &explorerServer{source: "server.test:443", isRemote: true}
		s.inspect = func(context.Context, string, proto.Message) (proto.Message, error) {
			return &bboltproto.ReadValueReply{Data: content, TotalSize: int64(len(content)), TransactionId: 7}, nil
		}
		response := inspectionHTTPRequest(t, s, "/api/value?path=bmdy&key="+encode(hash[:])+"&download=1", http.StatusOK)
		require.Equal(t, content, response.Body.Bytes())
		filenames = append(filenames, response.Header().Get("Content-Disposition"))
	}
	require.Equal(t, filenames[0], filenames[1])
	require.Equal(t, `attachment; filename="`+filename+`"`, filenames[0])
}
