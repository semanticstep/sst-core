// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/semanticstep/sst-core/bboltproto"
	"github.com/semanticstep/sst-core/sst"
	"github.com/stretchr/testify/require"
	"go.etcd.io/bbolt"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func ttlFixture(t *testing.T, text string) ([]byte, []byte) {
	t.Helper()
	stage := sst.OpenStage(sst.SubjectTriplexMode)
	defer stage.Close()
	graph := stage.CreateNamedGraph(sst.IRI("https://example.com/ttl/graph"))
	graph.CreateIRINode("part1").AddStatement(sst.IRI("http://www.w3.org/2000/01/rdf-schema#label"), sst.String(text))
	var content bytes.Buffer
	require.NoError(t, graph.SstWrite(&content))
	hash := sha256.Sum256(content.Bytes())
	return content.Bytes(), hash[:]
}

func ttlEvents(t *testing.T, response *httptest.ResponseRecorder) []ttlResult {
	t.Helper()
	var events []ttlResult
	decoder := json.NewDecoder(response.Body)
	for {
		var event ttlResult
		err := decoder.Decode(&event)
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		events = append(events, event)
	}
	require.NotEmpty(t, events)
	return events
}

func TestTurtleWorkerExportsValidTTLAndReportsTruncation(t *testing.T) {
	content, _ := ttlFixture(t, "A quote: \" and <script>\n中文")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	output, truncated, err := renderTurtle(ctx, content, true)
	require.NoError(t, err)
	require.False(t, truncated)
	require.Contains(t, string(output), "part1")
	graph, err := sst.RdfRead(bufio.NewReader(bytes.NewReader(output)), sst.RdfFormatTurtle, sst.StrictHandler, sst.SubjectTriplexMode)
	require.NoError(t, err)
	defer graph.Close()
	require.NotNil(t, graph.NamedGraph(sst.IRI("https://example.com/ttl/graph")))
	large, _ := ttlFixture(t, strings.Repeat("long text 中文 ", 120000))
	fragment, truncated, err := renderTurtle(ctx, large, true)
	require.NoError(t, err)
	require.True(t, truncated)
	require.LessOrEqual(t, len(fragment), ttlPreviewBytes)
	complete, truncated, err := renderTurtle(ctx, large, false)
	require.NoError(t, err)
	require.False(t, truncated)
	require.Greater(t, len(complete), len(fragment))
	_, _, err = renderTurtle(ctx, []byte("invalid SST"), true)
	require.ErrorContains(t, err, "cannot decode SST")
	cancel()
	_, _, err = renderTurtle(ctx, content, true)
	require.ErrorIs(t, err, context.Canceled)
}

func TestTurtleLocalPreviewDownloadAndCacheAreReadOnly(t *testing.T) {
	content, hash := ttlFixture(t, "Preview me")
	path := filepath.Join(t.TempDir(), "bbolt.db")
	db, err := bbolt.Open(path, 0o600, nil)
	require.NoError(t, err)
	require.NoError(t, db.Update(func(tx *bbolt.Tx) error {
		bucket, err := tx.CreateBucket([]byte("ngr"))
		if err != nil {
			return err
		}
		return bucket.Put(hash, content)
	}))
	require.NoError(t, db.Close())
	db, err = bbolt.Open(path, 0o400, &bbolt.Options{ReadOnly: true})
	require.NoError(t, err)
	s := newExplorerServer(db, path)
	t.Cleanup(s.close)
	before, err := os.ReadFile(path)
	require.NoError(t, err)
	query := "/api/ttl?path=bmdy&key=" + encode(hash) + "&source=" + url.QueryEscape(path)
	response := inspectionHTTPRequest(t, s, query, http.StatusOK)
	events := ttlEvents(t, response)
	result := events[len(events)-1]
	require.Equal(t, "complete", result.Phase)
	require.Contains(t, result.Text, "Preview me")
	require.Equal(t, base64.RawURLEncoding.EncodeToString([]byte(result.IRI))+".ttl", result.Filename)
	response = inspectionHTTPRequest(t, s, query, http.StatusOK)
	events = ttlEvents(t, response)
	require.True(t, events[len(events)-1].Cached)
	response = inspectionHTTPRequest(t, s, query+"&download=1", http.StatusOK)
	require.Equal(t, "text/turtle; charset=utf-8", response.Header().Get("Content-Type"))
	require.Equal(t, `attachment; filename="`+result.Filename+`"`, response.Header().Get("Content-Disposition"))
	require.Equal(t, result.Text, response.Body.String())
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, before, after)
}

func TestRemoteTurtleReadsCompleteSnapshotAndRechecksPermissions(t *testing.T) {
	content, hash := ttlFixture(t, strings.Repeat("data ", 18000))
	s := &explorerServer{source: "test:443", isRemote: true}
	var calls int
	denied := false
	s.inspect = func(_ context.Context, _ string, message proto.Message) (proto.Message, error) {
		calls++
		if denied {
			return nil, status.Error(codes.PermissionDenied, "Admin required")
		}
		request := message.(*bboltproto.ReadValueRequest)
		if request.Offset != 0 {
			require.EqualValues(t, 7, request.ExpectedTransactionId)
		}
		end := min(int64(len(content)), request.Offset+int64(request.Limit))
		reply := &bboltproto.ReadValueReply{Data: content[request.Offset:end], TotalSize: int64(len(content)), TransactionId: 7}
		if end < int64(len(content)) {
			reply.NextOffset = end
		}
		return reply, nil
	}
	query := "/api/ttl?path=bmdy&source=test:443&key=" + encode(hash)
	events := ttlEvents(t, inspectionHTTPRequest(t, s, query, http.StatusOK))
	require.Equal(t, "complete", events[len(events)-1].Phase)
	require.Greater(t, calls, 1)
	previous := calls
	events = ttlEvents(t, inspectionHTTPRequest(t, s, query, http.StatusOK))
	require.True(t, events[len(events)-1].Cached)
	require.Equal(t, previous+1, calls)
	denied = true
	events = ttlEvents(t, inspectionHTTPRequest(t, s, query, http.StatusOK))
	require.Equal(t, "error", events[len(events)-1].Phase)
	require.Equal(t, http.StatusForbidden, events[len(events)-1].Status)
}

func TestTurtleRejectsBrokenChunksAndWrongHash(t *testing.T) {
	content, hash := ttlFixture(t, "test")
	for _, failure := range []string{"hash", "transaction", "offset", "size"} {
		t.Run(failure, func(t *testing.T) {
			s := &explorerServer{source: "test:443", isRemote: true}
			s.inspect = func(_ context.Context, _ string, message proto.Message) (proto.Message, error) {
				reply := &bboltproto.ReadValueReply{Data: bytes.Clone(content), TotalSize: int64(len(content)), TransactionId: 7}
				switch failure {
				case "hash":
					reply.Data[len(reply.Data)-1] ^= 1
				case "transaction":
					reply.TransactionId = 8
				case "offset":
					reply.NextOffset = 1
				case "size":
					reply.TotalSize = ttlMaxSSTBytes + 1
					reply.NextOffset = int64(len(reply.Data))
				}
				return reply, nil
			}
			events := ttlEvents(t, inspectionHTTPRequest(t, s, "/api/ttl?path=bmdy&source=test:443&tx=7&key="+encode(hash), http.StatusOK))
			require.Equal(t, "error", events[len(events)-1].Phase)
			require.Nil(t, s.ttl.cache)
		})
	}
}

func TestTurtleCancellationAndSourceChange(t *testing.T) {
	content, hash := ttlFixture(t, "test")
	s := &explorerServer{source: "test:443", isRemote: true}
	started := make(chan struct{})
	s.inspect = func(ctx context.Context, _ string, _ proto.Message) (proto.Message, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.routes().ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/ttl?path=bmdy&source=test:443&key="+encode(hash), nil).WithContext(ctx))
	}()
	<-started
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("cancelled read did not stop")
	}
	s.inspect = func(context.Context, string, proto.Message) (proto.Message, error) {
		return &bboltproto.ReadValueReply{Data: content, TotalSize: int64(len(content)), TransactionId: 7}, nil
	}
	s.mu.Lock()
	s.sourceGeneration++
	s.mu.Unlock()
	_, err := s.ttlChunk(context.Background(), s.source, 0, &bboltproto.ReadValueRequest{})
	require.Equal(t, codes.Aborted, status.Code(err))
	inspectionHTTPRequest(t, s, "/api/ttl?path=Yw&source=test:443&key="+encode(hash), http.StatusBadRequest)
	inspectionHTTPRequest(t, s, "/api/ttl?path=bmdy&source=other:443&key="+encode(hash), http.StatusConflict)
}
