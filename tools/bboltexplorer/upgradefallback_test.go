// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/semanticstep/sst-core/bboltproto"
	"github.com/stretchr/testify/require"
	"go.etcd.io/bbolt"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func explorerSnapshotFallbackFixture(t *testing.T) string {
	t.Helper()
	dir := createExplorerLocalUpgradeRepository(t)
	db, err := bbolt.Open(filepath.Join(dir, "bbolt.db"), 0o600, nil)
	require.NoError(t, err)
	require.NoError(t, db.Update(func(tx *bbolt.Tx) error {
		legacy, err := tx.CreateBucket([]byte("dl"))
		if err != nil {
			return err
		}
		return legacy.Put([]byte("history"), []byte("old format"))
	}))
	require.NoError(t, db.Close())
	return dir
}

func TestExplorerLocalLegacyCreatingCommitOffersSnapshot(t *testing.T) {
	dir := createExplorerLocalUpgradeRepository(t)
	db, err := bbolt.Open(filepath.Join(dir, "bbolt.db"), 0o600, nil)
	require.NoError(t, err)
	require.NoError(t, db.Update(func(tx *bbolt.Tx) error {
		hash, _ := tx.Bucket([]byte("c")).Cursor().First()
		return tx.Bucket([]byte("c")).Bucket(hash).ForEach(func(key, value []byte) error {
			if len(key) == 17 && key[0] == 0 && len(value) >= 32 {
				return tx.Bucket([]byte("dsr")).Bucket(value[:32]).Put([]byte{2}, hash)
			}
			return nil
		})
	}))
	require.NoError(t, db.Close())
	before, err := os.ReadFile(filepath.Join(dir, "bbolt.db"))
	require.NoError(t, err)
	s := &explorerServer{}
	defer s.close()
	w := upgradeHTTPRequest(t, s, "plan", explorerUpgradeRequest{sourceRequest: sourceRequest{Mode: "local", Path: dir}}, localUpgradeMustNotCallRPC(t))
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"strategy":"snapshot"`)
	require.Contains(t, w.Body.String(), "0x02")
	after, err := os.ReadFile(filepath.Join(dir, "bbolt.db"))
	require.NoError(t, err)
	require.Equal(t, before, after, "Snapshot pre-check must not initialize or rewrite legacy storage")
}

func TestExplorerRemoteSnapshotPlanAndActivation(t *testing.T) {
	s := upgradeTestExplorer()
	defer s.close()
	plan := &bboltproto.RepositoryUpgradePlan{Strategy: "snapshot", NeedsUpgrade: true, SnapshotBranch: "master", SnapshotPlanHash: "reviewed-plan", Datasets: 2, NamedGraphRevisions: 3, SnapshotLosses: []string{"Commit history", "other Branches"}}
	input := explorerUpgradeRequest{sourceRequest: sourceRequest{Mode: "remote", Profile: "server", Entry: "parts"}, Branch: "master"}
	w := upgradeHTTPRequest(t, s, "plan", input, func(context.Context, string, string, explorerUpgradeRequest) (proto.Message, error) { return plan, nil })
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), `"strategy":"snapshot"`)
	require.Contains(t, w.Body.String(), `"snapshotPlanHash":"reviewed-plan"`)
	input.AllowSnapshot = true
	w = upgradeHTTPRequest(t, s, "start", input, func(context.Context, string, string, explorerUpgradeRequest) (proto.Message, error) {
		t.Fatal("missing plan Hash reached server")
		return nil, nil
	})
	require.Equal(t, 400, w.Code)
	input.SnapshotPlanHash = plan.SnapshotPlanHash
	w = upgradeHTTPRequest(t, s, "start", input, func(_ context.Context, action, target string, request explorerUpgradeRequest) (proto.Message, error) {
		require.Equal(t, "start", action)
		require.Equal(t, "example.test:443#parts", target)
		require.True(t, request.AllowSnapshot)
		require.Equal(t, plan.SnapshotPlanHash, request.SnapshotPlanHash)
		require.Empty(t, request.SnapshotRevisions)
		return &bboltproto.RepositoryUpgradeStatus{JobId: "snapshot-job", State: "running", Plan: plan}, nil
	})
	require.Equal(t, 200, w.Code)
	require.True(t, s.upgradePending)
	input.AllowSnapshot = false
	w = upgradeHTTPRequest(t, s, "status", input, func(context.Context, string, string, explorerUpgradeRequest) (proto.Message, error) {
		return &bboltproto.RepositoryUpgradeStatus{JobId: "snapshot-job", State: "completed", Committed: true, Plan: plan, SnapshotPath: "/server/maintenance/snapshot", BackupPath: "/server/maintenance/backup.db"}, nil
	})
	require.Equal(t, 200, w.Code)
	require.False(t, s.upgradePending)
	require.Equal(t, "example.test:443#parts", s.source)
	require.Contains(t, w.Body.String(), `"snapshotPath":"/server/maintenance/snapshot"`)
}

func fallbackMigrationRequest(t *testing.T, s *explorerServer, endpoint string, input migrationRequest) *httptest.ResponseRecorder {
	t.Helper()
	data, err := json.Marshal(input)
	require.NoError(t, err)
	r := httptest.NewRequest(http.MethodPost, endpoint, bytes.NewReader(data))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, r)
	return w
}

func TestExplorerSnapshotFallbackLifecyclePinsSource(t *testing.T) {
	dir := explorerSnapshotFallbackFixture(t)
	before, err := os.ReadFile(filepath.Join(dir, "bbolt.db"))
	require.NoError(t, err)
	// The fallback must use the explicitly checked source even when another
	// browser tab has selected an unrelated Remote Repository.
	s := upgradeTestExplorer()
	defer s.close()
	plan := upgradeHTTPRequest(t, s, "plan", explorerUpgradeRequest{sourceRequest: sourceRequest{Mode: "local", Path: dir}}, localUpgradeMustNotCallRPC(t))
	require.Equal(t, 200, plan.Code, plan.Body.String())
	require.Contains(t, plan.Body.String(), `"strategy":"snapshot"`)
	destination := filepath.Join(t.TempDir(), "upgraded")
	input := migrationRequest{Source: dir, UpgradeFallback: true, Destination: destination, Branch: "master"}
	denied := fallbackMigrationRequest(t, s, "/api/migrate", input)
	require.Equal(t, 400, denied.Code, denied.Body.String())
	require.NoDirExists(t, destination)
	analysis := fallbackMigrationRequest(t, s, "/api/migration-analysis", input)
	require.Equal(t, 200, analysis.Code, analysis.Body.String())
	input.AcceptSnapshotLoss = true
	migrated := fallbackMigrationRequest(t, s, "/api/migrate", input)
	require.Equal(t, 200, migrated.Code, migrated.Body.String())
	require.Contains(t, migrated.Body.String(), "Snapshot migration completed successfully")
	require.Contains(t, migrated.Body.String(), "API writable:  passed")
	require.FileExists(t, filepath.Join(destination, "bbolt.db"))
	after, err := os.ReadFile(filepath.Join(dir, "bbolt.db"))
	require.NoError(t, err)
	require.Equal(t, before, after)
	require.Equal(t, "example.test:443#parts", s.source, "validation must not switch the active Repository automatically")
}

func TestExplorerSnapshotFallbackRejectsSupportedHistoryAndCrossOrigin(t *testing.T) {
	s := &explorerServer{}
	defer s.close()
	destination := filepath.Join(t.TempDir(), "must-not-exist")
	input := migrationRequest{Source: createExplorerLocalUpgradeRepository(t), UpgradeFallback: true, AcceptSnapshotLoss: true, Destination: destination}
	w := fallbackMigrationRequest(t, s, "/api/migrate", input)
	require.Equal(t, 400, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "history-preserving upgrade is supported")
	require.NoDirExists(t, destination)
	input.Source = explorerSnapshotFallbackFixture(t)
	invalid := upgradeHTTPRequest(t, s, "plan", explorerUpgradeRequest{sourceRequest: sourceRequest{Mode: "local", Path: input.Source}, MaxRewriteBytes: -1}, localUpgradeMustNotCallRPC(t))
	require.Equal(t, 400, invalid.Code)
	require.NotContains(t, invalid.Body.String(), `"strategy":"snapshot"`)
	data, err := json.Marshal(input)
	require.NoError(t, err)
	for _, endpoint := range []string{"/api/migrate", "/api/migration-analysis"} {
		r := httptest.NewRequest(http.MethodPost, endpoint, bytes.NewReader(data))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", "https://unrelated.example")
		w := httptest.NewRecorder()
		s.routes().ServeHTTP(w, r)
		require.Equal(t, 403, w.Code)
	}
	require.NoDirExists(t, destination)
}

func TestExplorerOldServerRequiresSnapshotCapability(t *testing.T) {
	report, err := status.New(codes.FailedPrecondition, "legacy history schema").WithDetails(&errdetails.ErrorInfo{
		Domain: "sst.repository", Reason: "REPOSITORY_UPGRADE_HISTORY_UNSUPPORTED",
	})
	require.NoError(t, err)
	s := upgradeTestExplorer()
	defer s.close()
	w := upgradeHTTPRequest(t, s, "plan", explorerUpgradeRequest{sourceRequest: sourceRequest{Mode: "remote", Profile: "server", Entry: "parts"}}, func(context.Context, string, string, explorerUpgradeRequest) (proto.Message, error) {
		return nil, report.Err()
	})
	require.Equal(t, 409, w.Code)
	require.Contains(t, w.Body.String(), `"snapshotUpgradeRequired":true`)
	require.Contains(t, w.Body.String(), "Update the server")
	require.Contains(t, w.Body.String(), "Snapshot activation")
}
