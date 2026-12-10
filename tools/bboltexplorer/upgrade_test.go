// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/semanticstep/sst-core/bboltproto"
	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/sstauth"
	"github.com/stretchr/testify/require"
	"go.etcd.io/bbolt"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func upgradeTestExplorer() *explorerServer {
	return &explorerServer{profiles: []remoteProfile{{Name: "server", Type: "super", URL: "example.test:443"}, {Name: "single", Type: "regular", URL: "single.test:443"}}, mode: "remote", isRemote: true, source: "example.test:443#parts", selection: sourceRequest{Mode: "remote", Profile: "server", Entry: "parts"}, cachedGraph: &relationshipGraph{}, info: &sst.RepositoryInfo{}}
}

func upgradeHTTPRequest(t *testing.T, s *explorerServer, action string, body any, call upgradeCall) *httptest.ResponseRecorder {
	t.Helper()
	data, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/api/upgrade/"+action, bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://example.com")
	w := httptest.NewRecorder()
	s.handleUpgrade(w, req, action, call)
	return w
}

func TestExplorerUpgradeLifecycle(t *testing.T) {
	s := upgradeTestExplorer()
	input := explorerUpgradeRequest{sourceRequest: sourceRequest{Mode: "remote", Profile: "server", Entry: "parts"}, MaxRewriteBytes: 512 << 20, DrainTimeoutSeconds: 30}
	var auth sstauth.AuthProvider
	call := func(ctx context.Context, action, target string, request explorerUpgradeRequest) (proto.Message, error) {
		require.Equal(t, "example.test:443#parts", target)
		require.Equal(t, input.MaxRewriteBytes, request.MaxRewriteBytes)
		deadline, ok := ctx.Deadline()
		require.True(t, ok)
		require.True(t, deadline.After(time.Now()))
		provider := sstauth.AuthProviderFromContext(ctx)
		require.NotNil(t, provider)
		if auth != nil {
			require.Same(t, auth, provider)
		}
		auth = provider
		switch action {
		case "plan":
			return &bboltproto.RepositoryUpgradePlan{NeedsUpgrade: true, NamedGraphRevisions: 7, LegacyNamedGraphRevisions: 6, Commits: 9}, nil
		case "start":
			return &bboltproto.RepositoryUpgradeStatus{JobId: "job-1", State: "running", Phase: "queued"}, nil
		default:
			return &bboltproto.RepositoryUpgradeStatus{JobId: "job-1", State: "completed", Phase: "completed", Committed: true, BackupPath: "/server/backup.db", HashMappingPath: "/server/hash-mapping.csv"}, nil
		}
	}
	plan := upgradeHTTPRequest(t, s, "plan", input, call)
	require.Equal(t, http.StatusOK, plan.Code)
	require.Contains(t, plan.Body.String(), `"needsUpgrade":true`)
	require.NotNil(t, s.cachedGraph)
	start := upgradeHTTPRequest(t, s, "start", input, call)
	require.Equal(t, http.StatusOK, start.Code)
	require.True(t, s.upgradePending)
	require.Nil(t, s.cachedGraph)
	require.Nil(t, s.info)
	statusResponse := httptest.NewRecorder()
	s.sourceStatus(statusResponse, httptest.NewRequest("GET", "/api/source", nil))
	require.Contains(t, statusResponse.Body.String(), `"upgradePending":true`)
	// A browser refresh can resume using the existing profile/Entry without
	// opening a business connection, even while the target is unavailable.
	require.Contains(t, statusResponse.Body.String(), `"profile":"server"`)
	input.JobID = "job-1"
	finished := upgradeHTTPRequest(t, s, "status", input, call)
	require.Equal(t, http.StatusOK, finished.Code)
	require.False(t, s.upgradePending)
	require.Contains(t, finished.Body.String(), "/server/hash-mapping.csv")
	require.Equal(t, "no-store", finished.Header().Get("Cache-Control"))
}

func TestExplorerUpgradeTargetDoesNotFollowSourceChanges(t *testing.T) {
	s := upgradeTestExplorer()
	input := explorerUpgradeRequest{sourceRequest: sourceRequest{Mode: "remote", Profile: "server", Entry: "parts"}}
	cache := s.cachedGraph
	w := upgradeHTTPRequest(t, s, "start", input, func(_ context.Context, _ string, target string, _ explorerUpgradeRequest) (proto.Message, error) {
		require.Equal(t, "example.test:443#parts", target)
		// Simulate another browser changing the Explorer's selected Entry while
		// this request is in flight. Its cache and maintenance flag stay intact.
		s.mu.Lock()
		s.source = "example.test:443#other"
		s.mu.Unlock()
		return &bboltproto.RepositoryUpgradeStatus{JobId: "old-target-job", State: "running"}, nil
	})
	require.Equal(t, http.StatusOK, w.Code)
	require.False(t, s.upgradePending)
	require.Same(t, cache, s.cachedGraph)
}

func TestExplorerUpgradeValidation(t *testing.T) {
	for _, input := range []explorerUpgradeRequest{
		{sourceRequest: sourceRequest{Mode: "local", Profile: "server", Entry: "parts"}},
		{sourceRequest: sourceRequest{Mode: "remote", Profile: "unknown", Entry: "parts"}},
		{sourceRequest: sourceRequest{Mode: "remote", Profile: "server"}},
		{sourceRequest: sourceRequest{Mode: "remote", Profile: "single", Entry: "override"}},
		{sourceRequest: sourceRequest{Mode: "remote", Profile: "server", Entry: "parts"}, MaxRewriteBytes: -1},
	} {
		w := upgradeHTTPRequest(t, upgradeTestExplorer(), "start", input, func(context.Context, string, string, explorerUpgradeRequest) (proto.Message, error) {
			t.Fatal("invalid target reached the RPC")
			return nil, nil
		})
		require.Equal(t, http.StatusBadRequest, w.Code)
	}
	for _, action := range []string{"plan", "start", "status"} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/upgrade/"+action, bytes.NewBufferString(`{"mode":"local"}`))
		req.Header.Set("Content-Type", "application/json")
		upgradeTestExplorer().routes().ServeHTTP(w, req)
		require.Equal(t, http.StatusBadRequest, w.Code)
	}
}

func TestExplorerUpgradeRejectsCrossOriginMutation(t *testing.T) {
	for _, origin := range []string{"https://other.example", "null"} {
		req := httptest.NewRequest(http.MethodPost, "/api/upgrade/start", bytes.NewBufferString(`{"mode":"remote","profile":"server","entry":"parts"}`))
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		upgradeTestExplorer().routes().ServeHTTP(w, req)
		require.Equal(t, http.StatusForbidden, w.Code)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/upgrade/start", bytes.NewBufferString(`{}`))
	req.Header.Set("Content-Type", "text/plain")
	w := httptest.NewRecorder()
	upgradeTestExplorer().routes().ServeHTTP(w, req)
	require.Equal(t, http.StatusUnsupportedMediaType, w.Code)
}

func TestExplorerUpgradeErrors(t *testing.T) {
	for grpcCode, httpCode := range map[codes.Code]int{codes.PermissionDenied: 403, codes.Unauthenticated: 401, codes.NotFound: 404, codes.Unavailable: 503, codes.Unimplemented: 501} {
		input := explorerUpgradeRequest{sourceRequest: sourceRequest{Mode: "remote", Profile: "server", Entry: "parts"}}
		w := upgradeHTTPRequest(t, upgradeTestExplorer(), "status", input, func(context.Context, string, string, explorerUpgradeRequest) (proto.Message, error) {
			return nil, status.Error(grpcCode, "test failure")
		})
		require.Equal(t, httpCode, w.Code)
		if grpcCode == codes.Unimplemented {
			require.Contains(t, w.Body.String(), "test failure")
			require.Contains(t, w.Body.String(), "RepositoryMaintenanceService")
		}
	}
}

func TestExplorerLocalUpgradeReportsLegacyLogReason(t *testing.T) {
	dir := createExplorerLocalUpgradeRepository(t)
	db, err := bbolt.Open(filepath.Join(dir, "bbolt.db"), 0o600, nil)
	require.NoError(t, err)
	require.NoError(t, db.Update(func(tx *bbolt.Tx) error {
		b, err := tx.CreateBucket([]byte("dl"))
		if err != nil {
			return err
		}
		return b.Put([]byte("historical-entry"), []byte("old-format"))
	}))
	require.NoError(t, db.Close())
	s := &explorerServer{}
	defer s.close()
	input := explorerUpgradeRequest{sourceRequest: sourceRequest{Mode: "local", Path: dir}}
	w := upgradeHTTPRequest(t, s, "plan", input, localUpgradeMustNotCallRPC(t))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var response map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
	require.Equal(t, "snapshot", response["strategy"])
	require.Equal(t, true, response["requiresConfirmation"])
	require.Contains(t, response["reason"], "legacy BBolt Repository data")
	require.Contains(t, response["reason"], "Dataset log bucket \"dl\"")
	require.NotContains(t, response["reason"], "requires a Local Full Repository")
	db, err = bbolt.Open(filepath.Join(dir, "bbolt.db"), 0o600, nil)
	require.NoError(t, err)
	defer db.Close()
	require.NoError(t, db.View(func(tx *bbolt.Tx) error {
		require.Equal(t, []byte("old-format"), tx.Bucket([]byte("dl")).Get([]byte("historical-entry")))
		require.Nil(t, tx.Bucket([]byte("sst_maintenance")), "pre-check must not start an upgrade job")
		return nil
	}))
}

func TestExplorerUpgradeRecoveryStatus(t *testing.T) {
	s := upgradeTestExplorer()
	input := explorerUpgradeRequest{sourceRequest: sourceRequest{Mode: "remote", Profile: "server", Entry: "parts"}}
	failed := &bboltproto.RepositoryUpgradeStatus{JobId: "failed-job", State: "failed", Phase: "indexing", Committed: true, IndexRebuildRequired: true, Error: "index rebuild failed"}
	w := upgradeHTTPRequest(t, s, "status", input, func(context.Context, string, string, explorerUpgradeRequest) (proto.Message, error) {
		return failed, nil
	})
	require.Equal(t, 200, w.Code)
	require.True(t, s.upgradePending)
	require.Contains(t, w.Body.String(), `"indexRebuildRequired":true`)
	completed := &bboltproto.RepositoryUpgradeStatus{JobId: "retry-job", State: "completed", Committed: true}
	w = upgradeHTTPRequest(t, s, "status", input, func(context.Context, string, string, explorerUpgradeRequest) (proto.Message, error) {
		return completed, nil
	})
	require.Equal(t, 200, w.Code)
	require.False(t, s.upgradePending)
	// Looking up an older failed job must not mark the active connection as
	// paused again after the retry has already completed.
	input.JobID = "failed-job"
	w = upgradeHTTPRequest(t, s, "status", input, func(context.Context, string, string, explorerUpgradeRequest) (proto.Message, error) {
		return failed, nil
	})
	require.Equal(t, 200, w.Code)
	require.False(t, s.upgradePending)
}

func createExplorerLocalUpgradeRepository(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "repo")
	repo, err := sst.CreateLocalRepository(dir, "local@example.test", "Local", true)
	require.NoError(t, err)
	st := repo.OpenStage(sst.DefaultTriplexMode)
	g := st.CreateNamedGraph(sst.IRI("urn:uuid:60000000-0000-4000-8000-000000001624"))
	g.CreateIRINode("n").AddStatement(g.CreateIRINode("p"), sst.String("local"))
	_, _, err = st.Commit(context.Background(), "local fixture", sst.DefaultBranch)
	require.NoError(t, err)
	st.Close()
	require.NoError(t, repo.Close())
	return dir
}

func localUpgradeMustNotCallRPC(t *testing.T) upgradeCall {
	t.Helper()
	return func(context.Context, string, string, explorerUpgradeRequest) (proto.Message, error) {
		t.Fatal("local upgrade invoked the remote service")
		return nil, nil
	}
}

func TestExplorerLocalUpgradeRestoresBrowser(t *testing.T) {
	dir := createExplorerLocalUpgradeRepository(t)
	s := &explorerServer{}
	defer s.close()
	data, _ := json.Marshal(sourceRequest{Mode: "local", Path: dir})
	opened := httptest.NewRecorder()
	s.routes().ServeHTTP(opened, httptest.NewRequest(http.MethodPost, "/api/source", bytes.NewReader(data)))
	require.Equal(t, 200, opened.Code, opened.Body.String())
	require.NotNil(t, s.db)
	reader := s.db
	input := explorerUpgradeRequest{sourceRequest: sourceRequest{Mode: "local", Path: dir}}
	plan := upgradeHTTPRequest(t, s, "plan", input, localUpgradeMustNotCallRPC(t))
	require.Equal(t, 200, plan.Code, plan.Body.String())
	require.NotNil(t, s.db)
	require.NotSame(t, reader, s.db)
	started := upgradeHTTPRequest(t, s, "start", input, localUpgradeMustNotCallRPC(t))
	require.Equal(t, 200, started.Code, started.Body.String())
	var job map[string]any
	require.NoError(t, json.Unmarshal(started.Body.Bytes(), &job))
	input.JobID = job["jobId"].(string)
	require.Eventually(t, func() bool {
		w := upgradeHTTPRequest(t, s, "status", input, localUpgradeMustNotCallRPC(t))
		require.Equal(t, 200, w.Code, w.Body.String())
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &job))
		return job["state"] != "running"
	}, 5*time.Second, 20*time.Millisecond)
	require.Equal(t, "completed", job["state"])
	s.mu.RLock()
	readerReady, pending := s.db != nil, s.upgradePending
	s.mu.RUnlock()
	require.True(t, readerReady)
	require.False(t, pending)
	w := httptest.NewRecorder()
	s.overview(w, httptest.NewRequest(http.MethodGet, "/api/overview", nil))
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"rawBuckets":true`)
}

func TestExplorerLocalUpgradeSurvivesPageDisconnect(t *testing.T) {
	dir := createExplorerLocalUpgradeRepository(t)
	s := &explorerServer{}
	defer s.close()
	ctx, cancel := context.WithCancel(context.Background())
	data, _ := json.Marshal(explorerUpgradeRequest{sourceRequest: sourceRequest{Mode: "local", Path: dir}})
	req := httptest.NewRequest(http.MethodPost, "/api/upgrade/start", bytes.NewReader(data)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.handleUpgrade(w, req, "start", localUpgradeMustNotCallRPC(t))
	require.Equal(t, 200, w.Code, w.Body.String())
	var job map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &job))
	cancel()
	s.closeSource()
	input := explorerUpgradeRequest{sourceRequest: sourceRequest{Mode: "local", Path: dir}, JobID: job["jobId"].(string)}
	require.Eventually(t, func() bool {
		w := upgradeHTTPRequest(t, s, "status", input, localUpgradeMustNotCallRPC(t))
		require.Equal(t, 200, w.Code, w.Body.String())
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &job))
		return job["state"] != "running"
	}, 5*time.Second, 20*time.Millisecond)
	require.Equal(t, "completed", job["state"])
}

func TestExplorerLocalUpgradeLeavesOtherSourceOpen(t *testing.T) {
	dir, other := createExplorerLocalUpgradeRepository(t), createExplorerLocalUpgradeRepository(t)
	db, err := bbolt.Open(filepath.Join(other, "bbolt.db"), 0o400, &bbolt.Options{ReadOnly: true})
	require.NoError(t, err)
	s := newExplorerServer(db, filepath.Join(other, "bbolt.db"))
	defer s.close()
	input := explorerUpgradeRequest{sourceRequest: sourceRequest{Mode: "local", Path: dir}}
	w := upgradeHTTPRequest(t, s, "plan", input, localUpgradeMustNotCallRPC(t))
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Same(t, db, s.db)
	require.NoError(t, db.View(func(*bbolt.Tx) error { return nil }))
}
