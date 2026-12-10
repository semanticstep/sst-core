// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package repositorymigrate

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"testing"
	"time"

	"github.com/semanticstep/sst-core/bboltproto"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type batchTestManager struct {
	names []string
	err   error
}

func (m batchTestManager) ListRepos(context.Context, *bboltproto.ListReposRequest, ...grpc.CallOption) (*bboltproto.ListReposReply, error) {
	return &bboltproto.ListReposReply{Names: m.names}, m.err
}

type batchTestClient struct {
	plan  func(context.Context, *bboltproto.PlanRepositoryUpgradeRequest) (*bboltproto.RepositoryUpgradePlan, error)
	start func(context.Context, *bboltproto.StartRepositoryUpgradeRequest) (*bboltproto.RepositoryUpgradeStatus, error)
	get   func(context.Context, *bboltproto.GetRepositoryUpgradeStatusRequest) (*bboltproto.RepositoryUpgradeStatus, error)
}

func (c batchTestClient) PlanUpgrade(ctx context.Context, request *bboltproto.PlanRepositoryUpgradeRequest, _ ...grpc.CallOption) (*bboltproto.RepositoryUpgradePlan, error) {
	return c.plan(ctx, request)
}

func (c batchTestClient) StartUpgrade(ctx context.Context, request *bboltproto.StartRepositoryUpgradeRequest, _ ...grpc.CallOption) (*bboltproto.RepositoryUpgradeStatus, error) {
	return c.start(ctx, request)
}

func (c batchTestClient) GetUpgradeStatus(ctx context.Context, request *bboltproto.GetRepositoryUpgradeStatusRequest, _ ...grpc.CallOption) (*bboltproto.RepositoryUpgradeStatus, error) {
	return c.get(ctx, request)
}

func batchTestRunner(client batchTestClient, output io.Writer) batchUpgradeRunner {
	return batchUpgradeRunner{client: client, timeout: time.Second, pollInterval: time.Millisecond, output: output}
}

func batchTestReports(t *testing.T, output *bytes.Buffer) []map[string]any {
	t.Helper()
	decoder := json.NewDecoder(output)
	var reports []map[string]any
	for {
		var report map[string]any
		err := decoder.Decode(&report)
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		reports = append(reports, report)
	}
	return reports
}

func TestBatchUpgradePlansAndRunsEntriesIndependently(t *testing.T) {
	t.Parallel()
	var calls []string
	client := batchTestClient{
		get: func(ctx context.Context, request *bboltproto.GetRepositoryUpgradeStatusRequest) (*bboltproto.RepositoryUpgradeStatus, error) {
			_, hasDeadline := ctx.Deadline()
			require.True(t, hasDeadline)
			calls = append(calls, "status:"+request.GetRepoName())
			if request.GetRepoName() == "b-denied" {
				return nil, status.Error(codes.PermissionDenied, "target Admin required")
			}
			if request.GetJobId() == "" {
				return nil, status.Error(codes.NotFound, "no previous job")
			}
			return &bboltproto.RepositoryUpgradeStatus{JobId: request.GetJobId(), State: "completed", Committed: true}, nil
		},
		plan: func(_ context.Context, request *bboltproto.PlanRepositoryUpgradeRequest) (*bboltproto.RepositoryUpgradePlan, error) {
			calls = append(calls, "plan:"+request.GetRepoName())
			require.False(t, request.GetOptions().GetAllowSnapshot())
			switch request.GetRepoName() {
			case "a-current":
				return &bboltproto.RepositoryUpgradePlan{Strategy: "history"}, nil
			case "d-snapshot":
				return &bboltproto.RepositoryUpgradePlan{Strategy: "snapshot", NeedsUpgrade: true}, nil
			default:
				return &bboltproto.RepositoryUpgradePlan{Strategy: "history", NeedsUpgrade: true}, nil
			}
		},
		start: func(_ context.Context, request *bboltproto.StartRepositoryUpgradeRequest) (*bboltproto.RepositoryUpgradeStatus, error) {
			calls = append(calls, "start:"+request.GetRepoName())
			return &bboltproto.RepositoryUpgradeStatus{JobId: "accepted", State: "running", Phase: "queued"}, nil
		},
	}
	var output bytes.Buffer
	err := batchTestRunner(client, &output).run(context.Background(), "start", batchTestManager{names: []string{"d-snapshot", "c-upgrade", "a-current", "b-denied", "c-upgrade"}}, &bboltproto.RepositoryUpgradeOptions{}, false)
	require.ErrorContains(t, err, "1 failed, 1 blocked")
	require.Equal(t, []string{
		"status:a-current", "plan:a-current", "status:b-denied", "status:c-upgrade", "plan:c-upgrade", "start:c-upgrade", "status:c-upgrade", "status:d-snapshot", "plan:d-snapshot",
	}, calls)
	reports := batchTestReports(t, &output)
	last := reports[len(reports)-1]
	require.Equal(t, "completed_with_errors", last["state"])
	summary := last["summary"].(map[string]any)
	require.Equal(t, float64(4), summary["total"])
	require.Equal(t, float64(1), summary["current"])
	require.Equal(t, float64(1), summary["completed"])
	require.Equal(t, float64(0), summary["notStarted"])
}

func TestBatchUpgradeResumesRunningAndRecoversPublishedFailures(t *testing.T) {
	t.Parallel()
	var calls []string
	client := batchTestClient{
		get: func(_ context.Context, request *bboltproto.GetRepositoryUpgradeStatusRequest) (*bboltproto.RepositoryUpgradeStatus, error) {
			calls = append(calls, "status:"+request.GetRepoName()+":"+request.GetJobId())
			if request.GetJobId() != "" {
				return &bboltproto.RepositoryUpgradeStatus{JobId: request.GetJobId(), State: "completed"}, nil
			}
			if request.GetRepoName() == "a-running" {
				return &bboltproto.RepositoryUpgradeStatus{JobId: "already-running", State: "running"}, nil
			}
			return &bboltproto.RepositoryUpgradeStatus{JobId: "published-failure", State: "failed", Committed: true, IndexRebuildRequired: true}, nil
		},
		plan: func(context.Context, *bboltproto.PlanRepositoryUpgradeRequest) (*bboltproto.RepositoryUpgradePlan, error) {
			t.Fatal("running and recovery jobs must not depend on a new encoding plan")
			return nil, nil
		},
		start: func(_ context.Context, request *bboltproto.StartRepositoryUpgradeRequest) (*bboltproto.RepositoryUpgradeStatus, error) {
			calls = append(calls, "start:"+request.GetRepoName())
			return &bboltproto.RepositoryUpgradeStatus{JobId: "recovery", State: "running"}, nil
		},
	}
	var output bytes.Buffer
	err := batchTestRunner(client, &output).run(context.Background(), "start", batchTestManager{names: []string{"a-running", "b-recover"}}, &bboltproto.RepositoryUpgradeOptions{}, false)
	require.NoError(t, err)
	require.Equal(t, []string{"status:a-running:", "status:a-running:already-running", "status:b-recover:", "start:b-recover", "status:b-recover:recovery"}, calls)
	reports := batchTestReports(t, &output)
	require.Equal(t, "completed", reports[len(reports)-1]["state"])
}

func TestBatchUpgradeStopsAfterAmbiguousStartOrMonitoringFailure(t *testing.T) {
	t.Parallel()
	for _, failedStart := range []bool{true, false} {
		t.Run(map[bool]string{true: "start", false: "poll"}[failedStart], func(t *testing.T) {
			started := 0
			client := batchTestClient{
				get: func(_ context.Context, request *bboltproto.GetRepositoryUpgradeStatusRequest) (*bboltproto.RepositoryUpgradeStatus, error) {
					require.Equal(t, "a-first", request.GetRepoName(), "later Entries must remain untouched")
					if request.GetJobId() == "" {
						return nil, status.Error(codes.NotFound, "no job")
					}
					return nil, status.Error(codes.Unavailable, "lost connection")
				},
				plan: func(context.Context, *bboltproto.PlanRepositoryUpgradeRequest) (*bboltproto.RepositoryUpgradePlan, error) {
					return &bboltproto.RepositoryUpgradePlan{NeedsUpgrade: true}, nil
				},
				start: func(context.Context, *bboltproto.StartRepositoryUpgradeRequest) (*bboltproto.RepositoryUpgradeStatus, error) {
					started++
					if failedStart {
						return nil, status.Error(codes.DeadlineExceeded, "lost acknowledgement")
					}
					return &bboltproto.RepositoryUpgradeStatus{JobId: "accepted-job", State: "running"}, nil
				},
			}
			var output bytes.Buffer
			err := batchTestRunner(client, &output).run(context.Background(), "start", batchTestManager{names: []string{"a-first", "b-next"}}, &bboltproto.RepositoryUpgradeOptions{}, false)
			require.ErrorContains(t, err, "1 unknown, 1 not started")
			require.Equal(t, 1, started)
			reports := batchTestReports(t, &output)
			require.Equal(t, "interrupted", reports[len(reports)-1]["state"])
			if !failedStart {
				lastTarget := reports[len(reports)-2]
				require.Equal(t, "accepted-job", lastTarget["job"].(map[string]any)["jobId"])
			}
		})
	}
}

func TestBatchUpgradePlanIsReadOnlyAndReportsRecovery(t *testing.T) {
	t.Parallel()
	client := batchTestClient{
		get: func(_ context.Context, request *bboltproto.GetRepositoryUpgradeStatusRequest) (*bboltproto.RepositoryUpgradeStatus, error) {
			if request.GetRepoName() == "recover" {
				return &bboltproto.RepositoryUpgradeStatus{JobId: "failed", State: "failed", Committed: true}, nil
			}
			return nil, status.Error(codes.NotFound, "no job")
		},
		plan: func(context.Context, *bboltproto.PlanRepositoryUpgradeRequest) (*bboltproto.RepositoryUpgradePlan, error) {
			return &bboltproto.RepositoryUpgradePlan{Strategy: "history", NeedsUpgrade: true}, nil
		},
		start: func(context.Context, *bboltproto.StartRepositoryUpgradeRequest) (*bboltproto.RepositoryUpgradeStatus, error) {
			t.Fatal("plan must not start a job")
			return nil, nil
		},
	}
	var output bytes.Buffer
	err := batchTestRunner(client, &output).run(context.Background(), "plan", batchTestManager{names: []string{"new", "recover"}}, &bboltproto.RepositoryUpgradeOptions{}, false)
	require.NoError(t, err)
	reports := batchTestReports(t, &output)
	require.Equal(t, "planned", reports[len(reports)-1]["state"])
	require.Equal(t, float64(2), reports[len(reports)-1]["summary"].(map[string]any)["ready"])
}

func TestBatchUpgradeStatusHandlesMissingAndFailedJobs(t *testing.T) {
	t.Parallel()
	client := batchTestClient{get: func(_ context.Context, request *bboltproto.GetRepositoryUpgradeStatusRequest) (*bboltproto.RepositoryUpgradeStatus, error) {
		if request.GetRepoName() == "default" {
			return nil, status.Error(codes.NotFound, "no job")
		}
		return &bboltproto.RepositoryUpgradeStatus{JobId: "failed-job", State: "failed", Error: "verification failed"}, nil
	}}
	var output bytes.Buffer
	err := batchTestRunner(client, &output).run(context.Background(), "status", batchTestManager{names: []string{"", "default", "parts"}}, &bboltproto.RepositoryUpgradeOptions{}, false)
	require.ErrorContains(t, err, "1 failed")
	reports := batchTestReports(t, &output)
	summary := reports[len(reports)-1]["summary"].(map[string]any)
	require.Equal(t, float64(2), summary["total"])
	require.Equal(t, float64(1), summary["noJob"])
}

func TestBatchUpgradeRequiresDiscoveryPermission(t *testing.T) {
	t.Parallel()
	err := batchTestRunner(batchTestClient{}, io.Discard).run(context.Background(), "start", batchTestManager{err: status.Error(codes.PermissionDenied, "super role required")}, &bboltproto.RepositoryUpgradeOptions{}, false)
	require.ErrorContains(t, err, "discover SuperRepository Entries")
	require.Equal(t, codes.PermissionDenied, status.Code(err))
}

func TestBatchUpgradeRejectsEmptyDiscovery(t *testing.T) {
	t.Parallel()
	err := batchTestRunner(batchTestClient{}, io.Discard).run(context.Background(), "start", batchTestManager{}, &bboltproto.RepositoryUpgradeOptions{}, false)
	require.ErrorContains(t, err, "server returned no Entries")
}

func TestBatchUpgradeCompletedJobWithPendingIndexNeedsAttention(t *testing.T) {
	t.Parallel()
	client := batchTestClient{get: func(context.Context, *bboltproto.GetRepositoryUpgradeStatusRequest) (*bboltproto.RepositoryUpgradeStatus, error) {
		return &bboltproto.RepositoryUpgradeStatus{JobId: "completed-job", State: "completed", Committed: true, IndexRebuildRequired: true}, nil
	}}
	var output bytes.Buffer
	err := batchTestRunner(client, &output).run(context.Background(), "status", batchTestManager{names: []string{"default"}}, &bboltproto.RepositoryUpgradeOptions{}, false)
	require.ErrorContains(t, err, "1 requiring index recovery")
	reports := batchTestReports(t, &output)
	require.Equal(t, "attention", reports[len(reports)-2]["state"])
	require.Equal(t, "completed_with_errors", reports[len(reports)-1]["state"])
	require.Equal(t, float64(1), reports[len(reports)-1]["summary"].(map[string]any)["attention"])
}

func TestBatchUpgradeRejectsIncompatibleFlagsBeforeConnecting(t *testing.T) {
	t.Parallel()
	for _, flags := range [][]string{
		{"--repo", "parts"},
		{"--repo="},
		{"--job", "job"},
		{"--local", "unused"},
		{"--allow-snapshot"},
		{"--snapshot-plan-hash", "hash"},
		{"--destination", "unused"},
	} {
		args := append([]string{"upgrade", "start", "--server", "unused.test:443", "--all-repos"}, flags...)
		err := Run(context.Background(), args, io.Discard, io.Discard)
		require.ErrorContains(t, err, "--all-repos cannot be combined")
	}
	err := Run(context.Background(), []string{"upgrade", "plan", "--all-repos"}, io.Discard, io.Discard)
	require.ErrorContains(t, err, "--all-repos requires --server")
}
