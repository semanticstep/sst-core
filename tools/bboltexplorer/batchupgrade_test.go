// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/semanticstep/sst-core/bboltproto"
	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/sstauth"
	"github.com/stretchr/testify/require"
	"go.etcd.io/bbolt"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
)

func batchHTTPRequest(t *testing.T, s *explorerServer, action string, input any, expectedCode int) batchUpgradeReport {
	t.Helper()
	data, err := json.Marshal(input)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/api/upgrades/"+action, bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://example.com")
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, req)
	require.Equal(t, expectedCode, w.Code, w.Body.String())
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	var report batchUpgradeReport
	if expectedCode == http.StatusOK {
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &report))
	}
	return report
}

func awaitBatchState(t *testing.T, s *explorerServer, state string) batchUpgradeReport {
	t.Helper()
	var report batchUpgradeReport
	require.Eventually(t, func() bool {
		s.batchUpgrades.mu.Lock()
		defer s.batchUpgrades.mu.Unlock()
		if s.batchUpgrades.current == nil || s.batchUpgrades.current.State != state {
			return false
		}
		data, err := json.Marshal(s.batchUpgrades.current)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(data, &report))
		return true
	}, 5*time.Second, 5*time.Millisecond)
	return report
}

func newBatchTestExplorer(t *testing.T, profiles []remoteProfile, call upgradeCall) *explorerServer {
	t.Helper()
	s := &explorerServer{profiles: profiles}
	s.batchUpgrades.call = call
	s.batchUpgrades.pollInterval = time.Millisecond
	t.Cleanup(s.close)
	return s
}

func TestBatchCheckMigratesLegacyMaintenanceOnUpdatedServer(t *testing.T) {
	root := t.TempDir()
	entries := []string{"default", "target"}
	for _, entry := range entries {
		repo, err := sst.CreateLocalRepository(filepath.Join(root, entry), "test@example.com", entry, true)
		require.NoError(t, err)
		db := repo.(interface{ DB() *bbolt.DB }).DB()
		job := sst.RepositoryUpgradeStatus{JobID: "previous-" + entry, State: "completed", Phase: "completed"}
		data, err := json.Marshal(job)
		require.NoError(t, err)
		require.NoError(t, db.Update(func(tx *bbolt.Tx) error {
			legacy, err := tx.CreateBucket([]byte("sst_maintenance"))
			if err != nil {
				return err
			}
			if err := legacy.Put([]byte(job.JobID), data); err != nil {
				return err
			}
			return legacy.Put([]byte("latest"), []byte(job.JobID))
		}))
		require.NoError(t, repo.Close())
	}
	server, err := sst.NewSuperServer(&sst.RepositoryServerConfig{RepoDir: root, DeriveInfo: &sst.SSTDeriveInfo{}})
	require.NoError(t, err)
	listener := bufconn.Listen(1 << 20)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.GracefulStopAndClose(); _ = listener.Close() })
	conn, err := grpc.NewClient("passthrough:///batch-maintenance-test",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	client := bboltproto.NewRepositoryMaintenanceServiceClient(conn)
	explorer := newBatchTestExplorer(t, []remoteProfile{{Name: "deployed", Type: "super", URL: "deployed.test:443"}},
		func(ctx context.Context, action, target string, _ explorerUpgradeRequest) (proto.Message, error) {
			_, entry, _ := strings.Cut(target, "#")
			switch action {
			case "status":
				return client.GetUpgradeStatus(ctx, &bboltproto.GetRepositoryUpgradeStatusRequest{RepoName: entry})
			case "plan":
				return client.PlanUpgrade(ctx, &bboltproto.PlanRepositoryUpgradeRequest{RepoName: entry})
			default:
				t.Errorf("unexpected upgrade action %q during Check All", action)
				return nil, status.Error(codes.Unimplemented, action)
			}
		})
	explorer.batchUpgrades.list = func(ctx context.Context, _ string) ([]string, error) {
		reply, err := bboltproto.NewRepoManagerServiceClient(conn).ListRepos(ctx, &bboltproto.ListReposRequest{})
		return reply.GetNames(), err
	}
	batchHTTPRequest(t, explorer, "plan", batchUpgradeRequest{}, http.StatusOK)
	checked := awaitBatchState(t, explorer, "planned")
	require.Len(t, checked.Targets, len(entries))
	for _, target := range checked.Targets {
		require.Equal(t, "current", target.State, target.Error)
		require.Contains(t, string(target.Job), "previous-"+target.Entry)
	}
	require.NoError(t, server.GracefulStopAndClose())
	for _, entry := range entries {
		db, err := bbolt.Open(filepath.Join(root, entry, "bbolt.db"), 0o600, nil)
		require.NoError(t, err)
		require.NoError(t, db.View(func(tx *bbolt.Tx) error {
			require.Nil(t, tx.Bucket([]byte("sst_maintenance")))
			return nil
		}))
		require.NoError(t, db.Close())
		state, err := bbolt.Open(filepath.Join(root, entry, ".sst-maintenance", "state.db"), 0o600, nil)
		require.NoError(t, err)
		require.NoError(t, state.View(func(tx *bbolt.Tx) error {
			jobs := tx.Bucket([]byte("jobs"))
			require.NotNil(t, jobs)
			require.Equal(t, "previous-"+entry, string(jobs.Get([]byte("latest"))))
			require.NotEmpty(t, jobs.Get([]byte("previous-"+entry)))
			return nil
		}))
		require.NoError(t, state.Close())
	}
}

func TestBatchUpgradeDiscoveryPermissionsAndSnapshot(t *testing.T) {
	var calls []string
	s := newBatchTestExplorer(t, []remoteProfile{
		{Name: "super", Type: "super", URL: "server.test:443"},
		{Name: "default-alias", Type: "regular", URL: "server.test:443"},
		{Name: "legacy", Type: "regular", URL: "legacy.test:443"},
	}, func(ctx context.Context, action, target string, request explorerUpgradeRequest) (proto.Message, error) {
		require.NotNil(t, sstauth.AuthProviderFromContext(ctx))
		_, hasDeadline := ctx.Deadline()
		require.True(t, hasDeadline)
		require.EqualValues(t, 700<<20, request.MaxRewriteBytes)
		require.False(t, request.AllowSnapshot)
		calls = append(calls, action+" "+target)
		switch action {
		case "status":
			return nil, status.Error(codes.NotFound, "no previous job")
		case "plan":
			switch target {
			case "server.test:443#default":
				return &bboltproto.RepositoryUpgradePlan{Strategy: "history"}, nil
			case "server.test:443#repoA":
				return &bboltproto.RepositoryUpgradePlan{Strategy: "history", NeedsUpgrade: true}, nil
			case "server.test:443#repoB":
				return nil, status.Error(codes.PermissionDenied, "Admin required")
			default:
				return &bboltproto.RepositoryUpgradePlan{Strategy: "snapshot", NeedsUpgrade: true}, nil
			}
		case "start":
			require.Equal(t, "server.test:443#repoA", target)
			return &bboltproto.RepositoryUpgradeStatus{JobId: "job-a", State: "completed", Committed: true, HashMappingPath: "/server/mapping.csv"}, nil
		default:
			t.Fatalf("unexpected action %s", action)
			return nil, nil
		}
	})
	var listCalls int
	s.batchUpgrades.list = func(ctx context.Context, address string) ([]string, error) {
		listCalls++
		require.Equal(t, "server.test:443", address)
		require.NotNil(t, sstauth.AuthProviderFromContext(ctx))
		return []string{"repoB", "default", "repoA", "repoA"}, nil
	}
	batchHTTPRequest(t, s, "plan", batchUpgradeRequest{MaxRewriteBytes: 700 << 20}, http.StatusOK)
	plan := awaitBatchState(t, s, "planned")
	require.Equal(t, 1, listCalls)
	require.Equal(t, []string{"super", "default-alias", "legacy"}, plan.Profiles)
	require.EqualValues(t, 700<<20, plan.MaxRewriteBytes)
	require.EqualValues(t, 30, plan.DrainTimeoutSeconds)
	require.Len(t, plan.Targets, 4)
	require.Equal(t, "current", plan.Targets[0].State)
	require.Equal(t, "ready", plan.Targets[1].State)
	require.Equal(t, "blocked", plan.Targets[2].State)
	require.Contains(t, plan.Targets[2].Error, "Admin required")
	require.Contains(t, plan.Targets[3].Error, "Snapshot")
	batchHTTPRequest(t, s, "start", batchUpgradeRequest{ID: plan.ID, MaxRewriteBytes: 1}, http.StatusOK)
	completed := awaitBatchState(t, s, "completed_with_errors")
	require.Equal(t, "completed", completed.Targets[1].State)
	require.Contains(t, string(completed.Targets[1].Job), `"hashMappingPath":"/server/mapping.csv"`)
	require.NotContains(t, strings.Join(calls, "\n"), "plan server.test:443\n")
	latest := batchHTTPRequest(t, s, "status", batchUpgradeRequest{}, http.StatusOK)
	require.Equal(t, completed.ID, latest.ID)
}

func TestBatchUpgradeSnapshotRequiresReviewedConfirmation(t *testing.T) {
	var starts int
	s := newBatchTestExplorer(t, []remoteProfile{{Name: "legacy", Type: "regular", URL: "legacy.test:443"}}, func(_ context.Context, action, _ string, request explorerUpgradeRequest) (proto.Message, error) {
		switch action {
		case "status":
			return nil, status.Error(codes.NotFound, "no previous job")
		case "plan":
			require.Equal(t, "release", request.Branch)
			require.False(t, request.AllowSnapshot)
			return &bboltproto.RepositoryUpgradePlan{
				Strategy: "snapshot", NeedsUpgrade: true, SnapshotBranch: "release",
				SnapshotPlanHash: "reviewed-hash", SnapshotLosses: []string{"old Commit history", "other Branches"},
			}, nil
		case "start":
			starts++
			require.True(t, request.AllowSnapshot)
			require.Equal(t, "reviewed-hash", request.SnapshotPlanHash)
			require.Equal(t, "release", request.Branch)
			return &bboltproto.RepositoryUpgradeStatus{JobId: "snapshot-job", State: "completed", Committed: true}, nil
		default:
			t.Fatalf("unexpected action %s", action)
			return nil, nil
		}
	})
	batchHTTPRequest(t, s, "plan", batchUpgradeRequest{Branch: "release"}, http.StatusOK)
	plan := awaitBatchState(t, s, "planned")
	require.Equal(t, "snapshot_ready", plan.Targets[0].State)
	require.False(t, plan.SnapshotApproved)
	batchHTTPRequest(t, s, "start", batchUpgradeRequest{ID: plan.ID}, http.StatusConflict)
	require.Zero(t, starts)
	batchHTTPRequest(t, s, "start", batchUpgradeRequest{ID: plan.ID, AllowSnapshot: true, Branch: "unreviewed"}, http.StatusOK)
	finished := awaitBatchState(t, s, "completed")
	require.True(t, finished.SnapshotApproved)
	require.Equal(t, "completed", finished.Targets[0].State)
	require.Equal(t, 1, starts)
}

func TestBatchUpgradeLeavesUnconfirmedSnapshotsAndReportsStalePlans(t *testing.T) {
	for _, approve := range []bool{false, true} {
		t.Run(map[bool]string{false: "history only", true: "stale Snapshot"}[approve], func(t *testing.T) {
			var starts []string
			s := newBatchTestExplorer(t, []remoteProfile{
				{Name: "history", Type: "regular", URL: "history.test:443"},
				{Name: "snapshot", Type: "regular", URL: "snapshot.test:443"},
			}, func(_ context.Context, action, target string, request explorerUpgradeRequest) (proto.Message, error) {
				switch action {
				case "status":
					return nil, status.Error(codes.NotFound, "no previous job")
				case "plan":
					if target == "snapshot.test:443" {
						return &bboltproto.RepositoryUpgradePlan{Strategy: "snapshot", NeedsUpgrade: true, SnapshotPlanHash: "checked", SnapshotBranch: "master"}, nil
					}
					return &bboltproto.RepositoryUpgradePlan{Strategy: "history", NeedsUpgrade: true}, nil
				case "start":
					starts = append(starts, target)
					if target == "snapshot.test:443" {
						require.True(t, request.AllowSnapshot)
						require.Equal(t, "checked", request.SnapshotPlanHash)
						return nil, status.Error(codes.FailedPrecondition, "Snapshot plan changed")
					}
					require.False(t, request.AllowSnapshot)
					return &bboltproto.RepositoryUpgradeStatus{JobId: "history", State: "completed"}, nil
				default:
					t.Fatalf("unexpected action %s", action)
					return nil, nil
				}
			})
			batchHTTPRequest(t, s, "plan", batchUpgradeRequest{}, http.StatusOK)
			plan := awaitBatchState(t, s, "planned")
			batchHTTPRequest(t, s, "start", batchUpgradeRequest{ID: plan.ID, AllowSnapshot: approve}, http.StatusOK)
			finished := awaitBatchState(t, s, "completed_with_errors")
			require.Equal(t, "completed", finished.Targets[0].State)
			if approve {
				require.Equal(t, []string{"history.test:443", "snapshot.test:443"}, starts)
				require.Equal(t, "failed", finished.Targets[1].State)
				require.Contains(t, finished.Targets[1].Error, "plan changed")
			} else {
				require.Equal(t, []string{"history.test:443"}, starts)
				require.Equal(t, "snapshot_ready", finished.Targets[1].State)
			}
		})
	}
}

func TestBatchUpgradeSelectsOnlyReviewedSnapshotTargets(t *testing.T) {
	var starts []string
	s := newBatchTestExplorer(t, []remoteProfile{
		{Name: "history", Type: "regular", URL: "history.test:443"},
		{Name: "alice", Type: "regular", URL: "server.test:443#alice"},
		{Name: "bob", Type: "regular", URL: "server.test:443#bob"},
	}, func(_ context.Context, action, target string, request explorerUpgradeRequest) (proto.Message, error) {
		switch action {
		case "status":
			return nil, status.Error(codes.NotFound, "no previous job")
		case "plan":
			if target == "history.test:443" {
				return &bboltproto.RepositoryUpgradePlan{Strategy: "history", NeedsUpgrade: true}, nil
			}
			return &bboltproto.RepositoryUpgradePlan{Strategy: "snapshot", NeedsUpgrade: true, SnapshotBranch: "master", SnapshotPlanHash: target + "-hash"}, nil
		case "start":
			starts = append(starts, target)
			if target == "history.test:443" {
				require.False(t, request.AllowSnapshot)
			} else {
				require.Equal(t, "server.test:443#alice", target)
				require.True(t, request.AllowSnapshot)
				require.Equal(t, target+"-hash", request.SnapshotPlanHash)
			}
			return &bboltproto.RepositoryUpgradeStatus{JobId: target, State: "completed", Committed: true}, nil
		default:
			t.Fatalf("unexpected action %s", action)
			return nil, nil
		}
	})
	batchHTTPRequest(t, s, "plan", batchUpgradeRequest{}, http.StatusOK)
	plan := awaitBatchState(t, s, "planned")
	for _, request := range []batchUpgradeRequest{
		{ID: plan.ID, SnapshotTargets: []string{"server.test:443#alice"}},
		{ID: plan.ID, AllowSnapshot: true, SnapshotTargets: []string{}},
		{ID: plan.ID, AllowSnapshot: true, SnapshotTargets: []string{"unknown.test:443"}},
		{ID: plan.ID, AllowSnapshot: true, SnapshotTargets: []string{"history.test:443"}},
	} {
		batchHTTPRequest(t, s, "start", request, http.StatusBadRequest)
		require.Empty(t, starts)
		unchanged := batchHTTPRequest(t, s, "status", batchUpgradeRequest{ID: plan.ID}, http.StatusOK)
		require.Equal(t, "planned", unchanged.State)
		require.Equal(t, "ready", unchanged.Targets[0].State)
		require.Equal(t, "snapshot_ready", unchanged.Targets[1].State)
		require.Empty(t, unchanged.SnapshotTargets)
	}
	batchHTTPRequest(t, s, "start", batchUpgradeRequest{
		ID: plan.ID, AllowSnapshot: true, SnapshotTargets: []string{"server.test:443#alice"},
	}, http.StatusOK)
	finished := awaitBatchState(t, s, "completed_with_errors")
	require.Equal(t, []string{"history.test:443", "server.test:443#alice"}, starts)
	require.Equal(t, []string{"server.test:443#alice"}, finished.SnapshotTargets)
	require.True(t, finished.SnapshotApproved)
	require.Equal(t, "completed", finished.Targets[0].State)
	require.Equal(t, "completed", finished.Targets[1].State)
	require.Equal(t, "snapshot_ready", finished.Targets[2].State)
	require.Empty(t, finished.Targets[2].Job)
}

func TestBatchUpgradeResumesRunningAndRecoverySequentially(t *testing.T) {
	firstPolled := make(chan struct{})
	finishFirst := make(chan struct{})
	var mu sync.Mutex
	var starts []string
	s := newBatchTestExplorer(t, []remoteProfile{{Name: "super", Type: "super", URL: "server.test:443"}}, func(ctx context.Context, action, target string, request explorerUpgradeRequest) (proto.Message, error) {
		switch {
		case action == "status" && request.JobID == "" && strings.HasSuffix(target, "#a"):
			return &bboltproto.RepositoryUpgradeStatus{JobId: "existing-a", State: "running", Phase: "preparing"}, nil
		case action == "status" && request.JobID == "" && strings.HasSuffix(target, "#b"):
			return &bboltproto.RepositoryUpgradeStatus{JobId: "failed-b", State: "failed", Committed: true, IndexRebuildRequired: true}, nil
		case action == "status" && request.JobID == "existing-a":
			close(firstPolled)
			select {
			case <-finishFirst:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return &bboltproto.RepositoryUpgradeStatus{JobId: "existing-a", State: "completed", Committed: true}, nil
		case action == "start":
			mu.Lock()
			starts = append(starts, target)
			mu.Unlock()
			require.Equal(t, "server.test:443#b", target)
			require.False(t, request.AllowSnapshot)
			return &bboltproto.RepositoryUpgradeStatus{JobId: "recovery-b", State: "completed", Committed: true}, nil
		default:
			t.Fatalf("unexpected %s %s %s", action, target, request.JobID)
			return nil, nil
		}
	})
	s.batchUpgrades.list = func(context.Context, string) ([]string, error) { return []string{"b", "a"}, nil }
	batchHTTPRequest(t, s, "plan", batchUpgradeRequest{}, http.StatusOK)
	plan := awaitBatchState(t, s, "planned")
	require.Equal(t, "ready", plan.Targets[0].State)
	require.Equal(t, "ready", plan.Targets[1].State)
	batchHTTPRequest(t, s, "start", batchUpgradeRequest{ID: plan.ID}, http.StatusOK)
	select {
	case <-firstPolled:
	case <-time.After(5 * time.Second):
		t.Fatal("existing job was not monitored")
	}
	mu.Lock()
	require.Empty(t, starts)
	mu.Unlock()
	batchHTTPRequest(t, s, "plan", batchUpgradeRequest{}, http.StatusConflict)
	batchHTTPRequest(t, s, "start", batchUpgradeRequest{ID: plan.ID}, http.StatusConflict)
	close(finishFirst)
	completed := awaitBatchState(t, s, "completed")
	require.Equal(t, "completed", completed.Targets[0].State)
	require.Equal(t, "completed", completed.Targets[1].State)
	mu.Lock()
	require.Equal(t, []string{"server.test:443#b"}, starts)
	mu.Unlock()
}

func TestBatchUpgradeUnknownStartStopsQueueAndRecheckFindsJob(t *testing.T) {
	var started bool
	var startCalls int
	s := newBatchTestExplorer(t, []remoteProfile{{Name: "super", Type: "super", URL: "server.test:443"}}, func(_ context.Context, action, target string, _ explorerUpgradeRequest) (proto.Message, error) {
		switch action {
		case "status":
			if started && strings.HasSuffix(target, "#a") {
				return &bboltproto.RepositoryUpgradeStatus{JobId: "accepted-a", State: "completed", Committed: true}, nil
			}
			return nil, status.Error(codes.NotFound, "no previous job")
		case "plan":
			return &bboltproto.RepositoryUpgradePlan{Strategy: "history", NeedsUpgrade: !started}, nil
		case "start":
			startCalls++
			started = true
			return nil, status.Error(codes.Unavailable, "connection lost after send")
		default:
			return nil, nil
		}
	})
	s.batchUpgrades.list = func(context.Context, string) ([]string, error) { return []string{"a", "b"}, nil }
	batchHTTPRequest(t, s, "plan", batchUpgradeRequest{}, http.StatusOK)
	plan := awaitBatchState(t, s, "planned")
	batchHTTPRequest(t, s, "start", batchUpgradeRequest{ID: plan.ID}, http.StatusOK)
	interrupted := awaitBatchState(t, s, "interrupted")
	require.Equal(t, "unknown", interrupted.Targets[0].State)
	require.Equal(t, "queued", interrupted.Targets[1].State)
	require.Equal(t, 1, startCalls)
	batchHTTPRequest(t, s, "plan", batchUpgradeRequest{}, http.StatusOK)
	checked := awaitBatchState(t, s, "planned")
	require.Equal(t, "current", checked.Targets[0].State)
	require.Contains(t, string(checked.Targets[0].Job), "accepted-a")
	require.Equal(t, 1, startCalls)
}

func TestBatchUpgradePollingFailurePreservesJobAndContinuesAfterBrowserDisconnect(t *testing.T) {
	s := newBatchTestExplorer(t, []remoteProfile{{Name: "single", Type: "regular", URL: "single.test:443"}}, func(_ context.Context, action, _ string, request explorerUpgradeRequest) (proto.Message, error) {
		switch action {
		case "status":
			if request.JobID != "" {
				return nil, status.Error(codes.DeadlineExceeded, "status unavailable")
			}
			return nil, status.Error(codes.NotFound, "no previous job")
		case "plan":
			return &bboltproto.RepositoryUpgradePlan{NeedsUpgrade: true}, nil
		case "start":
			return &bboltproto.RepositoryUpgradeStatus{JobId: "saved-job", State: "running"}, nil
		default:
			return nil, nil
		}
	})
	data := []byte(`{"profiles":["single"]}`)
	req := httptest.NewRequest(http.MethodPost, "/api/upgrades/plan", bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/json")
	ctx, cancel := context.WithCancel(req.Context())
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, req.WithContext(ctx))
	cancel()
	require.Equal(t, http.StatusOK, w.Code)
	plan := awaitBatchState(t, s, "planned")
	batchHTTPRequest(t, s, "start", batchUpgradeRequest{ID: plan.ID}, http.StatusOK)
	interrupted := awaitBatchState(t, s, "interrupted")
	require.Equal(t, "unknown", interrupted.Targets[0].State)
	require.Contains(t, string(interrupted.Targets[0].Job), "saved-job")
	require.Contains(t, interrupted.Error, "Cannot monitor")
}

func TestBatchUpgradeValidationAndDiscoveryFailure(t *testing.T) {
	s := newBatchTestExplorer(t, []remoteProfile{{Name: "super", Type: "super", URL: "server.test:443"}}, func(context.Context, string, string, explorerUpgradeRequest) (proto.Message, error) {
		t.Fatal("undiscovered target reached upgrade RPC")
		return nil, nil
	})
	s.batchUpgrades.list = func(context.Context, string) ([]string, error) {
		return nil, status.Error(codes.PermissionDenied, "SuperAdmin required for listing")
	}
	batchHTTPRequest(t, s, "status", batchUpgradeRequest{}, http.StatusNotFound)
	batchHTTPRequest(t, s, "plan", batchUpgradeRequest{Profiles: []string{"missing"}}, http.StatusBadRequest)
	batchHTTPRequest(t, s, "plan", batchUpgradeRequest{MaxRewriteBytes: -1}, http.StatusBadRequest)
	batchHTTPRequest(t, s, "plan", batchUpgradeRequest{}, http.StatusOK)
	plan := awaitBatchState(t, s, "planned")
	require.Len(t, plan.Targets, 1)
	require.Equal(t, "blocked", plan.Targets[0].State)
	require.Contains(t, plan.Targets[0].Error, "discover")
	batchHTTPRequest(t, s, "start", batchUpgradeRequest{ID: plan.ID}, http.StatusConflict)
	batchHTTPRequest(t, s, "start", batchUpgradeRequest{ID: "other"}, http.StatusNotFound)
	for _, action := range []string{"plan", "start", "status"} {
		req := httptest.NewRequest(http.MethodPost, "/api/upgrades/"+action, bytes.NewBufferString(`{}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "https://other.example")
		w := httptest.NewRecorder()
		s.routes().ServeHTTP(w, req)
		require.Equal(t, http.StatusForbidden, w.Code)
	}
	for _, body := range []string{`{"url":"unconfigured.test:443"}`, `{} {}`, `{"allowSnapshot":true}`} {
		req := httptest.NewRequest(http.MethodPost, "/api/upgrades/plan", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.routes().ServeHTTP(w, req)
		require.Equal(t, http.StatusBadRequest, w.Code)
	}
}

func TestBatchUpgradeRegularEntryAndRejectedStartRestoreBrowser(t *testing.T) {
	for _, previousPending := range []bool{false, true} {
		t.Run(map[bool]string{false: "available", true: "maintenance"}[previousPending], func(t *testing.T) {
			s := newBatchTestExplorer(t, []remoteProfile{{Name: "entry", Type: "regular", URL: "server.test:443#parts"}}, func(_ context.Context, action, target string, _ explorerUpgradeRequest) (proto.Message, error) {
				require.Equal(t, "server.test:443#parts", target)
				switch action {
				case "status":
					return nil, status.Error(codes.NotFound, "no previous job")
				case "plan":
					return &bboltproto.RepositoryUpgradePlan{NeedsUpgrade: true}, nil
				default:
					return nil, status.Error(codes.PermissionDenied, "permission revoked")
				}
			})
			s.source, s.isRemote, s.upgradePending, s.upgradeJobID = "server.test:443#parts", true, previousPending, "previous-job"
			batchHTTPRequest(t, s, "plan", batchUpgradeRequest{}, http.StatusOK)
			plan := awaitBatchState(t, s, "planned")
			require.Equal(t, "parts", plan.Targets[0].Entry)
			batchHTTPRequest(t, s, "start", batchUpgradeRequest{ID: plan.ID}, http.StatusOK)
			completed := awaitBatchState(t, s, "completed_with_errors")
			require.Equal(t, "failed", completed.Targets[0].State)
			s.mu.RLock()
			require.Equal(t, previousPending, s.upgradePending)
			s.mu.RUnlock()
		})
	}
}

func TestBatchUpgradeShutdownStopsQueueButLeavesRemoteJob(t *testing.T) {
	started := make(chan struct{})
	s := newBatchTestExplorer(t, []remoteProfile{{Name: "single", Type: "regular", URL: "server.test:443"}}, func(ctx context.Context, action, _ string, request explorerUpgradeRequest) (proto.Message, error) {
		switch action {
		case "status":
			if request.JobID != "" {
				close(started)
				<-ctx.Done()
				return nil, ctx.Err()
			}
			return nil, status.Error(codes.NotFound, "no previous job")
		case "plan":
			return &bboltproto.RepositoryUpgradePlan{NeedsUpgrade: true}, nil
		default:
			return &bboltproto.RepositoryUpgradeStatus{JobId: "remote-job", State: "running"}, nil
		}
	})
	batchHTTPRequest(t, s, "plan", batchUpgradeRequest{}, http.StatusOK)
	plan := awaitBatchState(t, s, "planned")
	batchHTTPRequest(t, s, "start", batchUpgradeRequest{ID: plan.ID}, http.StatusOK)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("accepted job was not monitored")
	}
	s.closeBatchUpgrades()
	interrupted := awaitBatchState(t, s, "interrupted")
	require.Equal(t, "unknown", interrupted.Targets[0].State)
	require.Contains(t, string(interrupted.Targets[0].Job), "remote-job")
	batchHTTPRequest(t, s, "plan", batchUpgradeRequest{}, http.StatusConflict)
}
