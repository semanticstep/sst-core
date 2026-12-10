// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/semanticstep/sst-core/bboltproto"
	"github.com/semanticstep/sst-core/sst"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	ttlWorkerArgument    = "--sst-explorer-ttl-worker="
	ttlMaxSSTBytes       = 64 << 20
	ttlMaxOutputBytes    = 64 << 20
	ttlPreviewBytes      = 1 << 20
	ttlPreviewLines      = 2000
	ttlTruncatedExitCode = 23
)

var errTTLLimit = errors.New("Turtle output limit reached")

type ttlResult struct {
	Phase         string `json:"phase"`
	Text          string `json:"text,omitempty"`
	IRI           string `json:"iri,omitempty"`
	TransactionID string `json:"transactionId,omitempty"`
	Filename      string `json:"filename,omitempty"`
	Truncated     bool   `json:"truncated,omitempty"`
	Cached        bool   `json:"cached,omitempty"`
	Received      int64  `json:"received,omitempty"`
	Total         int64  `json:"total,omitempty"`
	Status        int    `json:"status,omitempty"`
	Error         string `json:"error,omitempty"`
}

type ttlState struct {
	mu       sync.Mutex
	done     chan struct{}
	cancel   context.CancelFunc
	cache    *ttlResult
	cacheKey string
}

func (s *ttlState) acquire(ctx context.Context, cancel context.CancelFunc) (func(), error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		s.mu.Lock()
		if s.done == nil {
			s.done, s.cancel = make(chan struct{}), cancel
			s.mu.Unlock()
			return func() { s.mu.Lock(); close(s.done); s.done, s.cancel = nil, nil; s.mu.Unlock() }, nil
		}
		done := s.done
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-done:
		}
	}
}

func (s *ttlState) stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		s.cancel()
	}
	s.cache, s.cacheKey = nil, ""
}

// The private worker entry also works in a Go test executable. No Repository,
// HTTP server, or credentials are opened in this process; only stdin is read.
func init() {
	if len(os.Args) != 2 || !strings.HasPrefix(os.Args[1], ttlWorkerArgument) {
		return
	}
	mode := strings.TrimPrefix(os.Args[1], ttlWorkerArgument)
	if mode != "preview" && mode != "download" {
		os.Exit(1)
	}
	runtime.GOMAXPROCS(2)
	debug.SetMemoryLimit(256 << 20)
	err := writeTurtle(os.Stdin, os.Stdout, mode == "preview")
	if errors.Is(err, errTTLLimit) && mode == "preview" {
		os.Exit(ttlTruncatedExitCode)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

type ttlWriter struct {
	writer           io.Writer
	remaining, lines int
	limited          bool
}

func (w *ttlWriter) Write(p []byte) (int, error) {
	n := min(len(p), w.remaining)
	if w.lines > 0 {
		for index, value := range p[:n] {
			if value == '\n' {
				w.lines--
				if w.lines == 0 {
					n = index + 1
					break
				}
			}
		}
	} else if w.limited {
		n = 0
	}
	written, err := w.writer.Write(p[:n])
	w.remaining -= written
	if err != nil {
		return written, err
	}
	if n < len(p) {
		return written, errTTLLimit
	}
	return written, nil
}

func writeTurtle(r io.Reader, w io.Writer, preview bool) (err error) {
	defer func() {
		if value := recover(); value != nil {
			err = fmt.Errorf("cannot decode SST: %v", value)
		}
	}()
	graph, err := sst.SstRead(bufio.NewReader(io.LimitReader(r, ttlMaxSSTBytes+1)), sst.SubjectTriplexMode)
	if err != nil {
		return fmt.Errorf("cannot decode SST for Turtle conversion: %w", err)
	}
	defer graph.Stage().Close()
	output := &ttlWriter{writer: w, remaining: ttlMaxOutputBytes}
	if preview {
		output.remaining, output.lines, output.limited = ttlPreviewBytes, ttlPreviewLines, true
	}
	return graph.RdfWrite(output, sst.RdfFormatTurtle)
}

type ttlBuffer struct {
	bytes.Buffer
	limit   int
	discard bool
}

func (b *ttlBuffer) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.Len() {
		if !b.discard {
			return 0, errTTLLimit
		}
		_, _ = b.Buffer.Write(p[:max(0, b.limit-b.Len())])
		return len(p), nil
	}
	return b.Buffer.Write(p)
}

func renderTurtle(ctx context.Context, input []byte, preview bool) ([]byte, bool, error) {
	path, err := os.Executable()
	if err != nil {
		return nil, false, err
	}
	mode, limit := "download", ttlMaxOutputBytes
	if preview {
		mode, limit = "preview", ttlPreviewBytes
	}
	command := exec.CommandContext(ctx, path, ttlWorkerArgument+mode)
	configureTTLWorker(command)
	command.WaitDelay = 2 * time.Second
	inputPipe, err := command.StdinPipe()
	if err != nil {
		return nil, false, err
	}
	defer inputPipe.Close()
	output, stderr := &ttlBuffer{limit: limit}, &ttlBuffer{limit: 8192, discard: true}
	command.Stdout, command.Stderr = output, stderr
	if err := command.Start(); err != nil {
		return nil, false, err
	}
	cleanup, err := limitTTLWorker(command.Process)
	if err != nil {
		_ = command.Process.Kill()
		_ = command.Wait()
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return nil, false, err
	}
	defer cleanup()
	_, inputErr := io.Copy(inputPipe, bytes.NewReader(input))
	_ = inputPipe.Close()
	err = command.Wait()
	if ctx.Err() != nil {
		return nil, false, ctx.Err()
	}
	var exit *exec.ExitError
	truncated := preview && errors.As(err, &exit) && exit.ExitCode() == ttlTruncatedExitCode
	if err != nil && !truncated {
		message := strings.TrimSpace(stderr.String())
		if message == "" {
			message = "Turtle conversion stopped or exceeded its resource limit"
		}
		return nil, false, fmt.Errorf("%s", message)
	}
	if inputErr != nil {
		return nil, false, inputErr
	}
	data := output.Bytes()
	if truncated {
		for count := 0; count < utf8.UTFMax && len(data) > 0 && !utf8.Valid(data); count++ {
			data = data[:len(data)-1]
		}
	}
	if !utf8.Valid(data) {
		return nil, false, errors.New("Turtle conversion produced invalid UTF-8")
	}
	return data, truncated, nil
}

func (s *explorerServer) ttlChunk(ctx context.Context, source string, generation uint64, request *bboltproto.ReadValueRequest) (*bboltproto.ReadValueReply, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.source != source || s.sourceGeneration != generation || !s.isRemote && s.db == nil {
		return nil, status.Error(codes.Aborted, "Repository selection changed; reopen the value")
	}
	message, err := s.inspectSource(ctx, request)
	if err != nil {
		return nil, err
	}
	reply, ok := message.(*bboltproto.ReadValueReply)
	if !ok || reply == nil {
		return nil, errors.New("invalid SST value response")
	}
	return reply, nil
}

func (s *explorerServer) turtleValue(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	path, tx, err := inspectionQuery(r)
	key, keyErr := decodeOptional(r.URL.Query().Get("key"))
	if errors.Join(err, keyErr) != nil || len(path) != 1 || string(path[0]) != "ngr" || len(key) != 32 {
		writeError(w, http.StatusBadRequest, errors.New("Turtle preview requires an ngr value identified by its complete Hash"))
		return
	}
	source := r.URL.Query().Get("source")
	s.mu.RLock()
	valid := source != "" && s.source == source && (s.isRemote || s.db != nil)
	generation := s.sourceGeneration
	s.mu.RUnlock()
	if !valid {
		writeError(w, http.StatusConflict, errors.New("Repository selection changed; reopen the value"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	preview := r.URL.Query().Get("download") != "1"
	emit := func(event ttlResult) error {
		if !preview {
			return nil
		}
		w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
		if err := json.NewEncoder(w).Encode(event); err != nil {
			cancel()
			return err
		}
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		return nil
	}
	fail := func(err error) {
		code := http.StatusUnprocessableEntity
		switch status.Code(err) {
		case codes.InvalidArgument:
			code = http.StatusBadRequest
		case codes.NotFound:
			code = http.StatusNotFound
		case codes.Unauthenticated:
			code = http.StatusUnauthorized
		case codes.PermissionDenied:
			code = http.StatusForbidden
		case codes.Aborted, codes.FailedPrecondition:
			code = http.StatusConflict
		case codes.ResourceExhausted:
			code = http.StatusRequestEntityTooLarge
		case codes.Unavailable:
			code = http.StatusServiceUnavailable
		case codes.DeadlineExceeded:
			code = http.StatusGatewayTimeout
		}
		if errors.Is(err, context.DeadlineExceeded) {
			code = http.StatusGatewayTimeout
		}
		if preview {
			_ = emit(ttlResult{Phase: "error", Error: err.Error(), Status: code})
		} else {
			writeError(w, code, err)
		}
	}
	if err := emit(ttlResult{Phase: "waiting"}); err != nil {
		return
	}
	release, err := s.ttl.acquire(ctx, cancel)
	if err != nil {
		fail(err)
		return
	}
	defer release()
	request := &bboltproto.ReadValueRequest{Path: path, Key: key, ExpectedTransactionId: tx, Limit: 64 << 10}
	var content bytes.Buffer
	var total int64
	var cacheKey string
	for {
		reply, err := s.ttlChunk(ctx, source, generation, request)
		if err != nil {
			fail(err)
			return
		}
		end := request.Offset + int64(len(reply.Data))
		if reply.TransactionId == 0 || request.ExpectedTransactionId != 0 && reply.TransactionId != request.ExpectedTransactionId || reply.TotalSize < end || len(reply.Data) > int(request.Limit) || request.Offset > 0 && reply.TotalSize != total || !(reply.NextOffset == 0 && end == reply.TotalSize || reply.NextOffset == end && end > request.Offset && end < reply.TotalSize) {
			fail(errors.New("invalid or inconsistent SST value response"))
			return
		}
		if reply.TotalSize > ttlMaxSSTBytes {
			fail(status.Error(codes.ResourceExhausted, "SST exceeds the 64 MiB online preview limit; download the SST file instead"))
			return
		}
		if request.Offset == 0 {
			total, request.ExpectedTransactionId = reply.TotalSize, reply.TransactionId
			cacheKey = fmt.Sprintf("%d/%s/%d/%s", generation, source, reply.TransactionId, encode(key))
			// A fresh read above enforces remote RBAC even on a cache hit.
			s.ttl.mu.Lock()
			cached := s.ttl.cache
			if !preview || cacheKey != s.ttl.cacheKey {
				cached = nil
			}
			s.ttl.mu.Unlock()
			if cached != nil {
				if ctx.Err() != nil {
					fail(ctx.Err())
					return
				}
				result := *cached
				result.Cached = true
				_ = emit(result)
				return
			}
			content.Grow(int(total))
		}
		_, _ = content.Write(reply.Data)
		if err := emit(ttlResult{Phase: "reading", Received: end, Total: total}); err != nil {
			return
		}
		if reply.NextOffset == 0 {
			break
		}
		request.Offset = reply.NextOffset
		request.Limit = 1 << 20
	}
	sum := sha256.Sum256(content.Bytes())
	if !bytes.Equal(sum[:], key) {
		fail(status.Error(codes.FailedPrecondition, "NamedGraphRevision bytes do not match its Hash"))
		return
	}
	iri := inspectionNamedGraphIRI(content.Bytes())
	if iri == "" {
		fail(errors.New("SST header does not contain a valid NamedGraph IRI"))
		return
	}
	if err := emit(ttlResult{Phase: "converting", Total: total}); err != nil {
		return
	}
	output, truncated, err := renderTurtle(ctx, content.Bytes(), preview)
	if err != nil {
		fail(err)
		return
	}
	if ctx.Err() != nil {
		fail(ctx.Err())
		return
	}
	filename := base64.RawURLEncoding.EncodeToString([]byte(iri)) + ".ttl"
	if preview {
		result := ttlResult{Phase: "complete", Text: string(output), IRI: iri, TransactionID: strconv.FormatUint(request.ExpectedTransactionId, 10), Filename: filename, Truncated: truncated}
		s.ttl.mu.Lock()
		if ctx.Err() == nil {
			s.ttl.cache, s.ttl.cacheKey = &result, cacheKey
		}
		s.ttl.mu.Unlock()
		_ = emit(result)
	} else {
		w.Header().Set("Content-Type", "text/turtle; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
		w.Header().Set("Content-Length", strconv.Itoa(len(output)))
		_, _ = w.Write(output)
	}
}
