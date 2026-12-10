// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package repositorymigrate

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"sort"
	"time"

	"github.com/semanticstep/sst-core/bboltproto"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

type batchRepositoryLister interface {
	ListRepos(context.Context, *bboltproto.ListReposRequest, ...grpc.CallOption) (*bboltproto.ListReposReply, error)
}

type batchUpgradeRunner struct {
	client       bboltproto.RepositoryMaintenanceServiceClient
	timeout      time.Duration
	pollInterval time.Duration
	output       io.Writer
}

type batchUpgradeResult struct {
	repository string
	state      string
	err        string
	plan       *bboltproto.RepositoryUpgradePlan
	job        *bboltproto.RepositoryUpgradeStatus
}

type batchUpgradeSummary struct {
	Total      int `json:"total"`
	Ready      int `json:"ready"`
	Current    int `json:"current"`
	Completed  int `json:"completed"`
	Running    int `json:"running"`
	NoJob      int `json:"noJob"`
	Blocked    int `json:"blocked"`
	Failed     int `json:"failed"`
	Attention  int `json:"attention"`
	Unknown    int `json:"unknown"`
	NotStarted int `json:"notStarted"`
}

// run uses the same authenticated connection for discovery and maintenance.
// Each maintenance RPC still checks the target Repository's own Admin role.
func (b batchUpgradeRunner) run(ctx context.Context, action string, manager batchRepositoryLister, options *bboltproto.RepositoryUpgradeOptions, wait bool) error {
	if options.GetAllowSnapshot() || options.GetSnapshotPlanHash() != "" || len(options.GetSnapshotRevisions()) != 0 {
		return fmt.Errorf("batch upgrade does not accept Snapshot migration")
	}
	callCtx, cancel := context.WithTimeout(ctx, b.timeout)
	listed, err := manager.ListRepos(callCtx, &bboltproto.ListReposRequest{})
	cancel()
	if err != nil {
		return fmt.Errorf("discover SuperRepository Entries: %w", err)
	}
	names := uniqueBatchRepositories(listed.GetNames())
	if len(names) == 0 {
		return fmt.Errorf("discover SuperRepository Entries: server returned no Entries; expected at least default")
	}
	summary := batchUpgradeSummary{Total: len(names), NotStarted: len(names)}
	halted := false
	for _, name := range names {
		if ctx.Err() != nil {
			halted = true
			break
		}
		result, halt := b.repository(ctx, action, name, options, wait)
		if err := b.writeResult(action, result); err != nil {
			return err
		}
		summary.NotStarted--
		summary.add(result.state)
		if halt {
			halted = true
			break
		}
	}
	state := "completed"
	if action == "plan" {
		state = "planned"
	}
	if summary.Running != 0 {
		state = "running"
	}
	failures := summary.Failed + summary.Blocked + summary.Unknown + summary.Attention
	if failures != 0 {
		state = "completed_with_errors"
	}
	if halted {
		state = "interrupted"
	}
	if err := json.NewEncoder(b.output).Encode(map[string]any{"type": "summary", "action": action, "state": state, "summary": summary}); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if failures != 0 || halted {
		return fmt.Errorf("batch upgrade %s: %d failed, %d blocked, %d unknown, %d not started, %d requiring index recovery; inspect the Repository reports before retrying", action, summary.Failed, summary.Blocked, summary.Unknown, summary.NotStarted, summary.Attention)
	}
	return nil
}

func uniqueBatchRepositories(names []string) []string {
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		if name == "" {
			name = "default"
		}
		seen[name] = true
	}
	result := make([]string, 0, len(seen))
	for name := range seen {
		result = append(result, name)
	}
	sort.Strings(result)
	return result
}

func (s *batchUpgradeSummary) add(state string) {
	switch state {
	case "ready":
		s.Ready++
	case "current":
		s.Current++
	case "completed":
		s.Completed++
	case "running":
		s.Running++
	case "no_job":
		s.NoJob++
	case "blocked":
		s.Blocked++
	case "unknown":
		s.Unknown++
	case "attention":
		s.Attention++
	default:
		s.Failed++
	}
}

func (b batchUpgradeRunner) writeResult(action string, result batchUpgradeResult) error {
	report := map[string]any{"type": "repository", "action": action, "repository": result.repository, "state": result.state}
	if result.err != "" {
		report["error"] = result.err
	}
	for name, message := range map[string]proto.Message{"plan": result.plan, "job": result.job} {
		if !message.ProtoReflect().IsValid() {
			continue
		}
		data, err := protojson.Marshal(message)
		if err != nil {
			return err
		}
		report[name] = json.RawMessage(data)
	}
	return json.NewEncoder(b.output).Encode(report)
}

func (b batchUpgradeRunner) repository(ctx context.Context, action, name string, options *bboltproto.RepositoryUpgradeOptions, wait bool) (batchUpgradeResult, bool) {
	result := batchUpgradeResult{repository: name}
	latest, err := b.status(ctx, name, "")
	if err != nil && status.Code(err) != codes.NotFound {
		result.state, result.err = "failed", err.Error()
		if action == "start" && ambiguousBatchStart(err) {
			result.state = "unknown"
			return result, true
		}
		return result, false
	}
	if err == nil && (latest == nil || latest.GetJobId() == "" || latest.GetState() != "running" && latest.GetState() != "completed" && latest.GetState() != "failed") {
		result.state, result.err = "unknown", "server returned an invalid latest job report"
		return result, action == "start"
	}
	result.job = latest
	if action == "status" {
		if latest == nil {
			result.state = "no_job"
			return result, false
		}
		return b.finishJob(ctx, action, result, wait)
	}
	if latest != nil && latest.GetState() == "running" {
		if action == "plan" {
			result.state = "running"
			return result, false
		}
		return b.finishJob(ctx, action, result, true)
	}
	// A failed published transaction can contain current encoding while still
	// needing verification or index recovery. Planning alone would miss that.
	recovery := latest != nil && (latest.GetState() == "failed" && latest.GetCommitted() || latest.GetIndexRebuildRequired())
	if recovery && action == "plan" {
		result.state = "ready"
		return result, false
	}
	if !recovery {
		callCtx, cancel := context.WithTimeout(ctx, b.timeout)
		result.plan, err = b.client.PlanUpgrade(callCtx, &bboltproto.PlanRepositoryUpgradeRequest{RepoName: name, Options: options})
		cancel()
		if err != nil {
			result.state, result.err = "failed", err.Error()
			return result, false
		}
		if result.plan == nil {
			result.state, result.err = "failed", "server returned no upgrade plan"
			return result, false
		}
		if strategy := result.plan.GetStrategy(); strategy != "" && strategy != "history" || len(result.plan.GetSnapshotConflicts()) != 0 {
			result.state, result.err = "blocked", "batch upgrade requires a history-preserving plan; review this Repository separately"
			return result, false
		}
		if !result.plan.GetNeedsUpgrade() {
			result.state = "current"
			return result, false
		}
		if action == "plan" {
			result.state = "ready"
			return result, false
		}
	}
	callCtx, cancel := context.WithTimeout(ctx, b.timeout)
	result.job, err = b.client.StartUpgrade(callCtx, &bboltproto.StartRepositoryUpgradeRequest{RepoName: name, Options: options})
	cancel()
	if err != nil {
		result.state, result.err = "failed", err.Error()
		if ambiguousBatchStart(err) {
			result.state = "unknown"
			result.err += "; the server may have accepted the job; inspect this Repository's latest status before restarting the batch"
			return result, true
		}
		return result, false
	}
	return b.finishJob(ctx, action, result, true)
}

func ambiguousBatchStart(err error) bool {
	return !slices.Contains([]codes.Code{
		codes.PermissionDenied, codes.Unauthenticated, codes.InvalidArgument, codes.FailedPrecondition,
		codes.NotFound, codes.Unimplemented, codes.ResourceExhausted, codes.AlreadyExists,
	}, status.Code(err))
}

func (b batchUpgradeRunner) status(ctx context.Context, name, jobID string) (*bboltproto.RepositoryUpgradeStatus, error) {
	callCtx, cancel := context.WithTimeout(ctx, b.timeout)
	defer cancel()
	return b.client.GetUpgradeStatus(callCtx, &bboltproto.GetRepositoryUpgradeStatusRequest{RepoName: name, JobId: jobID})
}

func (b batchUpgradeRunner) finishJob(ctx context.Context, action string, result batchUpgradeResult, wait bool) (batchUpgradeResult, bool) {
	if result.job == nil || result.job.GetJobId() == "" {
		result.state, result.err = "unknown", "server returned no identifiable upgrade job; inspect the latest Repository status before retrying"
		return result, action == "start"
	}
	if result.job.GetState() == "running" {
		if err := b.writeResult(action, batchUpgradeResult{repository: result.repository, state: "running", job: result.job}); err != nil {
			result.state, result.err = "unknown", err.Error()
			return result, true
		}
	}
	for wait && result.job.GetState() == "running" {
		timer := time.NewTimer(b.pollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			result.state, result.err = "unknown", "monitoring stopped; the server-side job continues: "+ctx.Err().Error()
			return result, true
		case <-timer.C:
		}
		next, err := b.status(ctx, result.repository, result.job.GetJobId())
		if err != nil {
			result.state, result.err = "unknown", "cannot monitor the accepted job; it may still be running: "+err.Error()
			return result, action == "start"
		}
		if next == nil || next.GetJobId() != result.job.GetJobId() {
			result.state, result.err = "unknown", "server returned a different or missing job while monitoring the accepted job"
			return result, action == "start"
		}
		changed := next.GetPhase() != result.job.GetPhase() || next.GetState() != result.job.GetState()
		result.job = next
		if changed && next.GetState() == "running" {
			if err := b.writeResult(action, batchUpgradeResult{repository: result.repository, state: "running", job: next}); err != nil {
				result.state, result.err = "unknown", err.Error()
				return result, true
			}
		}
	}
	result.state = result.job.GetState()
	switch result.state {
	case "completed":
		if result.job.GetIndexRebuildRequired() {
			result.state, result.err = "attention", "history upgrade completed, but the search index still requires recovery; register the application's configured index handler and verify status before declaring completion"
		}
		return result, false
	case "running":
		return result, false
	case "failed":
		result.err = result.job.GetError()
		return result, false
	default:
		result.state, result.err = "unknown", "server returned an unrecognized upgrade job state"
		return result, action == "start"
	}
}
