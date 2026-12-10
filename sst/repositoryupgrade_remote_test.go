// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"context"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/semanticstep/sst-core/bboltproto"
	"github.com/semanticstep/sst-core/sstauth"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

func upgradeTestConnection(t *testing.T, server *grpc.Server) *grpc.ClientConn {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	go func() { _ = server.Serve(listener) }()
	conn, err := grpc.NewClient("passthrough:///upgrade-test", grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }), grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(); server.Stop(); _ = listener.Close() })
	return conn
}

func TestRepositoryUpgradeRemote(t *testing.T) {
	for _, superMode := range []bool{false, true} {
		t.Run(map[bool]string{false: "single", true: "super"}[superMode], func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			var local *localFullRepository
			var server *grpc.Server
			name := ""
			var super *localSuperRepository
			if superMode {
				srv, err := NewSuperServer(&RepositoryServerConfig{RepoDir: filepath.Join(t.TempDir(), "super"), DeriveInfo: deriveInfoPlaceholder})
				require.NoError(t, err)
				super = srv.super.(*localSuperRepository)
				server = srv.Server
				r, err := super.Create(ctx, "target")
				require.NoError(t, err)
				local = r.(*localFullRepository)
				name = "target"
				createUpgradeTestHistory(t, local)
				t.Cleanup(func() { require.NoError(t, super.Close()) })
			} else {
				local, _ = newUpgradeTestRepository(t)
				srv, err := newRepositoryServer(local, &RepositoryServerConfig{})
				require.NoError(t, err)
				server = srv.Server
			}
			conn := upgradeTestConnection(t, server)
			remote := &remoteRepository{cc: conn, repoName: name}
			remote.state.Store(int32(stateOpen))
			plan, err := PlanRepositoryUpgrade(ctx, remote, RepositoryUpgradeOptions{})
			require.NoError(t, err)
			require.True(t, plan.NeedsUpgrade)
			ids, err := local.DatasetIDs(ctx)
			require.NoError(t, err)
			dataset, err := local.datasetByID(ctx, ids[0])
			require.NoError(t, err)
			stale, err := dataset.CheckoutBranch(ctx, DefaultBranch, DefaultTriplexMode)
			require.ErrorIs(t, err, ErrInvalidSST)
			if stale != nil {
				stale.Close()
			}
			stale = checkoutLegacyUpgradeTestStage(t, local, ids[0])
			defer stale.Close()
			graph := stale.NamedGraph(IRI(ids[0].URN()))
			graph.CreateIRINode("after-upgrade").AddStatement(graph.GetIRINodeByFragment("p"), String("new"))
			blocked, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			unblock := func() { once.Do(func() { close(release) }) }
			t.Cleanup(unblock)
			local.upgrade.fault = func(phase string) error {
				if phase == "before-commit" {
					close(blocked)
					<-release
				}
				return nil
			}
			job, err := StartRepositoryUpgrade(ctx, remote, RepositoryUpgradeOptions{})
			require.NoError(t, err)
			select {
			case <-blocked:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			current, err := GetRepositoryUpgradeStatus(ctx, remote, job.JobID)
			require.NoError(t, err)
			require.Equal(t, "running", current.State)
			_, err = StartRepositoryUpgrade(ctx, remote, RepositoryUpgradeOptions{})
			require.Equal(t, codes.Unavailable, status.Code(err))
			datasets := bboltproto.NewDatasetServiceClient(conn)
			_, err = datasets.ListDatasets(ctx, &bboltproto.ListDatasetsRequest{RepoName: name})
			require.Equal(t, codes.Unavailable, status.Code(err))
			syncTo, err := datasets.SyncTo(ctx, &bboltproto.SyncToRequest{Metadata: &bboltproto.SyncToMetadata{RepoName: name}})
			require.NoError(t, err)
			_, err = syncTo.Recv()
			require.Equal(t, codes.Unavailable, status.Code(err))
			for _, open := range []func(context.Context, ...grpc.CallOption) (bboltproto.DatasetService_SyncFromClient, error){
				datasets.SyncFrom, datasets.SyncFromChunked,
			} {
				syncFrom, err := open(ctx)
				require.NoError(t, err)
				require.NoError(t, syncFrom.Send(&bboltproto.SyncFromRequest{Data: &bboltproto.SyncFromRequest_Metadata{
					Metadata: &bboltproto.SyncFromMetadata{RepoName: name},
				}}))
				_, err = syncFrom.CloseAndRecv()
				require.Equal(t, codes.Unavailable, status.Code(err))
			}
			commits := bboltproto.NewCommitServiceClient(conn)
			stream, err := commits.CreateCommitStream(ctx)
			require.NoError(t, err)
			require.NoError(t, stream.Send(&bboltproto.CreateCommitPart{Part: &bboltproto.CreateCommitPart_Request{Request: &bboltproto.CreateCommitRequest{RepoName: name}}}))
			_, err = stream.CloseAndRecv()
			require.Equal(t, codes.Unavailable, status.Code(err))
			if superMode {
				_, err = datasets.ListDatasets(ctx, &bboltproto.ListDatasetsRequest{RepoName: "default"})
				require.NoError(t, err)
				require.ErrorIs(t, super.Delete(ctx, name), ErrRepositoryMaintenance)
			}
			unblock()
			finished := waitUpgradeTest(t, remote, job.JobID)
			require.Equal(t, "completed", finished.State, finished.Error)
			_, err = datasets.ListDatasets(ctx, &bboltproto.ListDatasetsRequest{RepoName: name})
			require.NoError(t, err)
			remote.commitClient = commits
			_, _, err = remote.commitNewVersion(ctx, stale.(*stage), "expired remote Stage", DefaultBranch)
			require.ErrorIs(t, err, ErrStageExpired)
			if superMode {
				names, err := super.List(ctx)
				require.NoError(t, err)
				require.Equal(t, []string{"default", "target"}, names)
				require.FileExists(t, filepath.Join(local.config.repositoryDir, repositoryMaintenanceDirectory, "state.db"))
				require.NoDirExists(t, filepath.Join(local.config.repositoryDir, repositoryMaintenanceDirectory, job.JobID))
			}
		})
	}
}

func TestRepositoryUpgradeDrainsRequests(t *testing.T) {
	r, _ := newUpgradeTestRepository(t)
	lookup := maintenanceRepositoryLookup(func(context.Context, string) (Repository, error) { return r, nil })
	release, err := acquireMaintenanceRPC(context.Background(), lookup, "")
	require.NoError(t, err)
	var once sync.Once
	done := func() { once.Do(release) }
	t.Cleanup(done)
	job, err := StartRepositoryUpgrade(context.Background(), r, RepositoryUpgradeOptions{})
	require.NoError(t, err)
	// Already admitted calls may finish, but no new RPC may start while queued.
	_, err = acquireMaintenanceRPC(context.Background(), lookup, "")
	require.Equal(t, codes.Unavailable, status.Code(err))
	current, err := GetRepositoryUpgradeStatus(context.Background(), r, job.JobID)
	require.NoError(t, err)
	require.Equal(t, "queued", current.Phase)
	done()
	finished := waitUpgradeTest(t, r, job.JobID)
	require.Equal(t, "completed", finished.State, finished.Error)
}

func TestRepositoryUpgradeManagementRoles(t *testing.T) {
	for _, method := range []string{"PlanUpgrade", "StartUpgrade", "GetUpgradeStatus"} {
		fullMethod := "/sst.repository.RepositoryMaintenanceService/" + method
		require.Equal(t, sstauth.AccessMode_Admin, repositoryMethodRoles[fullMethod])
		for _, role := range []string{"ReadOnly", "ReadWrite", "Admin"} {
			principal := &sstauth.Principal{Audience: []string{"test#target"}, Claims: sstauth.KCClaims{ResourceAccess: map[string]struct {
				Roles []string `json:"roles"`
			}{"test#target": {Roles: []string{role}}}}}
			ctx := sstauth.WithPrincipal(context.Background(), principal)
			err := sstauth.CheckRepoAccess(ctx, "test#target", fullMethod, repositoryMethodRoles, "test", false)
			if role == "Admin" {
				require.NoError(t, err)
			} else {
				require.Equal(t, codes.PermissionDenied, status.Code(err))
			}
		}
	}
}

func TestRepositoryUpgradeCloseCancelsJob(t *testing.T) {
	r, _ := newUpgradeTestRepository(t)
	before := upgradeCoreDigest(t, r.db)
	lookup := maintenanceRepositoryLookup(func(context.Context, string) (Repository, error) { return r, nil })
	release, err := acquireMaintenanceRPC(context.Background(), lookup, "")
	require.NoError(t, err)
	var once sync.Once
	done := func() { once.Do(release) }
	defer done()
	job, err := StartRepositoryUpgrade(context.Background(), r, RepositoryUpgradeOptions{})
	require.NoError(t, err)
	closed := make(chan error, 1)
	go func() { closed <- r.Close() }()
	// Close must cancel the job but still wait for the admitted request.
	require.Eventually(t, func() bool { return state(r.state.Load()) == stateClosing }, time.Second, time.Millisecond)
	done()
	select {
	case err := <-closed:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not drain")
	}
	reopened, err := OpenLocalRepository(r.config.repositoryDir, "test@example.com", "test")
	require.NoError(t, err)
	defer reopened.Close()
	status, err := GetRepositoryUpgradeStatus(context.Background(), reopened, job.JobID)
	require.NoError(t, err)
	require.Equal(t, "failed", status.State)
	require.False(t, status.Committed)
	require.Equal(t, before, upgradeCoreDigest(t, reopened.(*localFullRepository).db))
}
