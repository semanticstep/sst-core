// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/semanticstep/sst-core/bboltproto"
	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/sstauth"
	"github.com/google/uuid"
	"golang.org/x/oauth2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/oauth"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

type batchUpgradeRequest struct {
	ID                  string   `json:"id"`
	Profiles            []string `json:"profiles"`
	MaxRewriteBytes     int64    `json:"maxRewriteBytes"`
	DrainTimeoutSeconds int64    `json:"drainTimeoutSeconds"`
	Branch              string   `json:"branch"`
	AllowSnapshot       bool     `json:"allowSnapshot"`
	SnapshotTargets     []string `json:"snapshotTargets"`
}

type batchUpgradeTarget struct {
	Profile string          `json:"profile"`
	Entry   string          `json:"entry"`
	URL     string          `json:"url"`
	State   string          `json:"state"`
	Error   string          `json:"error,omitempty"`
	Plan    json.RawMessage `json:"plan,omitempty"`
	Job     json.RawMessage `json:"job,omitempty"`
	job     *bboltproto.RepositoryUpgradeStatus
	plan    *bboltproto.RepositoryUpgradePlan
}

type batchUpgradeReport struct {
	ID                  string                `json:"id"`
	State               string                `json:"state"`
	Profiles            []string              `json:"profiles"`
	MaxRewriteBytes     int64                 `json:"maxRewriteBytes"`
	DrainTimeoutSeconds int64                 `json:"drainTimeoutSeconds"`
	Branch              string                `json:"branch"`
	SnapshotApproved    bool                  `json:"snapshotApproved"`
	SnapshotTargets     []string              `json:"snapshotTargets,omitempty"`
	Targets             []*batchUpgradeTarget `json:"targets"`
	Error               string                `json:"error,omitempty"`
	UpdatedAt           time.Time             `json:"updatedAt"`
	options             explorerUpgradeRequest
	selectedProfiles    []remoteProfile
	ctx                 context.Context
	cancel              context.CancelFunc
	list                batchEntryList
	call                upgradeCall
}

type batchEntryList func(context.Context, string) ([]string, error)

// The Explorer owns the queue independently of individual browser requests.
// Only remote jobs survive an Explorer restart; a fresh plan discovers them.
type batchUpgradeOwner struct {
	mu           sync.Mutex
	current      *batchUpgradeReport
	closed       bool
	wg           sync.WaitGroup
	list         batchEntryList
	call         upgradeCall
	pollInterval time.Duration
}

func (s *explorerServer) handleBatchUpgrade(w http.ResponseWriter, r *http.Request, action string) {
	w.Header().Set("Cache-Control", "no-store")
	if !validateUpgradeRequest(w, r) {
		return
	}
	var request batchUpgradeRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid batch upgrade request"))
		return
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		writeError(w, http.StatusBadRequest, errors.New("a single batch upgrade request is required"))
		return
	}
	if request.MaxRewriteBytes < 0 || request.DrainTimeoutSeconds < 0 || request.DrainTimeoutSeconds > 86400 {
		writeError(w, http.StatusBadRequest, errors.New("invalid rewrite limit or drain timeout"))
		return
	}
	if request.AllowSnapshot && action != "start" {
		writeError(w, http.StatusBadRequest, errors.New("snapshot confirmation applies only to starting a reviewed batch"))
		return
	}
	if action == "plan" {
		profiles, err := s.batchProfiles(request.Profiles)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		// Obtain the shared refreshable provider before taking the queue lock.
		ctx := s.remoteContext()
		s.beginBatchPlan(ctx, w, profiles, request)
		return
	}
	owner := &s.batchUpgrades
	owner.mu.Lock()
	defer owner.mu.Unlock()
	batch := owner.current
	if batch == nil || request.ID != "" && batch.ID != request.ID {
		writeError(w, http.StatusNotFound, errors.New("batch upgrade was not found; check the configured Repositories first"))
		return
	}
	switch action {
	case "start":
		if request.ID == "" {
			writeError(w, http.StatusBadRequest, errors.New("the reviewed batch ID is required"))
			return
		}
		if owner.closed || batch.State != "planned" {
			writeError(w, http.StatusConflict, errors.New("only a checked, inactive batch can be started"))
			return
		}
		selectedSnapshots := make(map[string]bool)
		if len(request.SnapshotTargets) != 0 && !request.AllowSnapshot {
			writeError(w, http.StatusBadRequest, errors.New("selected Snapshot targets require explicit confirmation"))
			return
		}
		if request.AllowSnapshot {
			eligible := make(map[string]bool)
			for _, target := range batch.Targets {
				if target.State == "snapshot_ready" {
					eligible[target.URL] = true
				}
			}
			// Older clients explicitly approved all reviewed Snapshot targets.
			if request.SnapshotTargets == nil {
				selectedSnapshots = eligible
			} else {
				for _, targetURL := range request.SnapshotTargets {
					if !eligible[targetURL] {
						writeError(w, http.StatusBadRequest, errors.New("a selected Snapshot target is not eligible in the reviewed batch"))
						return
					}
					selectedSnapshots[targetURL] = true
				}
			}
			if len(selectedSnapshots) == 0 {
				writeError(w, http.StatusBadRequest, errors.New("select at least one reviewed Snapshot target before confirming"))
				return
			}
		}
		ready := false
		for _, target := range batch.Targets {
			if target.State == "ready" || target.State == "snapshot_ready" && selectedSnapshots[target.URL] {
				if target.State == "snapshot_ready" {
					batch.SnapshotTargets = append(batch.SnapshotTargets, target.URL)
				}
				target.State = "queued"
				ready = true
			}
		}
		if !ready {
			writeError(w, http.StatusConflict, errors.New("this batch has no ready Repositories; Snapshot targets require explicit confirmation"))
			return
		}
		batch.SnapshotApproved = request.AllowSnapshot
		batch.State, batch.UpdatedAt = "running", time.Now()
		owner.wg.Add(1)
		go s.runBatchUpgrade(batch)
	case "status":
	default:
		writeError(w, http.StatusBadRequest, errors.New("unknown batch upgrade action"))
		return
	}
	writeJSON(w, batch)
}

func (s *explorerServer) batchProfiles(names []string) ([]remoteProfile, error) {
	if s.configError != "" {
		return nil, errors.New(s.configError)
	}
	if len(s.profiles) == 0 {
		return nil, errors.New("no Remote Repository profiles are configured")
	}
	wanted := make(map[string]bool, len(names))
	for _, name := range names {
		if name == "" {
			return nil, errors.New("a Remote Repository profile name cannot be empty")
		}
		wanted[name] = true
	}
	seenNames := make(map[string]bool, len(s.profiles))
	var profiles []remoteProfile
	for _, profile := range s.profiles {
		if seenNames[profile.Name] {
			return nil, fmt.Errorf("remote Repository profile name %q is duplicated", profile.Name)
		}
		seenNames[profile.Name] = true
		if len(names) != 0 && !wanted[profile.Name] {
			continue
		}
		if profile.Type != "regular" && profile.Type != "super" || strings.TrimSpace(profile.URL) == "" {
			return nil, fmt.Errorf("remote Repository profile %q is invalid", profile.Name)
		}
		if profile.Type == "super" && strings.Contains(profile.URL, "#") {
			return nil, fmt.Errorf("SuperRepository profile %q must not select an individual Repository Entry", profile.Name)
		}
		profiles = append(profiles, profile)
		delete(wanted, profile.Name)
	}
	if len(wanted) != 0 {
		return nil, errors.New("a selected Remote Repository profile was not found")
	}
	return profiles, nil
}

func (s *explorerServer) beginBatchPlan(parent context.Context, w http.ResponseWriter, profiles []remoteProfile, request batchUpgradeRequest) {
	owner := &s.batchUpgrades
	owner.mu.Lock()
	defer owner.mu.Unlock()
	if owner.closed || owner.current != nil && (owner.current.State == "planning" || owner.current.State == "running") {
		writeError(w, http.StatusConflict, errors.New("another batch is active; resume its status before checking again"))
		return
	}
	if owner.current != nil {
		owner.current.cancel()
	}
	ctx, cancel := context.WithCancel(parent)
	if request.MaxRewriteBytes == 0 {
		request.MaxRewriteBytes = 512 << 20
	}
	if request.DrainTimeoutSeconds == 0 {
		request.DrainTimeoutSeconds = 30
	}
	if request.Branch == "" {
		request.Branch = sst.DefaultBranch
	}
	names := make([]string, 0, len(profiles))
	for _, profile := range profiles {
		names = append(names, profile.Name)
	}
	batch := &batchUpgradeReport{
		ID: uuid.NewString(), State: "planning", Targets: []*batchUpgradeTarget{}, UpdatedAt: time.Now(),
		Profiles: names, MaxRewriteBytes: request.MaxRewriteBytes, DrainTimeoutSeconds: request.DrainTimeoutSeconds, Branch: request.Branch,
		options:          explorerUpgradeRequest{MaxRewriteBytes: request.MaxRewriteBytes, DrainTimeoutSeconds: request.DrainTimeoutSeconds, Branch: request.Branch},
		selectedProfiles: profiles, ctx: ctx, cancel: cancel, list: owner.list, call: owner.call,
	}
	if batch.list == nil {
		batch.list = listBatchEntries
	}
	if batch.call == nil {
		batch.call = callUpgradeRPC
	}
	owner.current = batch
	owner.wg.Add(1)
	go s.planBatchUpgrade(batch)
	writeJSON(w, batch)
}

func listBatchEntries(ctx context.Context, address string) ([]string, error) {
	var opts []grpc.CallOption
	if provider, ok := sstauth.AuthProviderFromContext(ctx).(sstauth.Provider); ok {
		token, err := provider.Oauth2Token()
		if err != nil {
			return nil, status.Error(codes.Unauthenticated, "Remote authentication failed; check .env.sst-cli credentials and connectivity")
		}
		opts = append(opts, grpc.PerRPCCredentials(oauth.TokenSource{TokenSource: oauth2.StaticTokenSource(token)}))
	}
	conn, err := grpc.NewClient(address, grpc.WithTransportCredentials(credentials.NewTLS(nil)), grpc.WithDisableServiceConfig())
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	reply, err := bboltproto.NewRepoManagerServiceClient(conn).ListRepos(ctx, &bboltproto.ListReposRequest{}, opts...)
	if err != nil {
		return nil, err
	}
	return reply.GetNames(), nil
}

func batchTargetKey(remoteURL string) string {
	address, entry, _ := strings.Cut(remoteURL, "#")
	if entry == "" {
		entry = "default"
	}
	return strings.TrimSpace(address) + "#" + entry
}

func (s *explorerServer) updateBatch(batch *batchUpgradeReport, update func()) {
	s.batchUpgrades.mu.Lock()
	defer s.batchUpgrades.mu.Unlock()
	update()
	batch.UpdatedAt = time.Now()
}

func (s *explorerServer) planBatchUpgrade(batch *batchUpgradeReport) {
	defer s.batchUpgrades.wg.Done()
	seen := make(map[string]bool)
	for _, profile := range batch.selectedProfiles {
		if batch.ctx.Err() != nil {
			s.interruptBatch(batch, nil, "Explorer stopped while checking Repositories")
			return
		}
		entries := []string{""}
		if profile.Type == "super" {
			ctx, cancel := context.WithTimeout(batch.ctx, 30*time.Second)
			var err error
			entries, err = batch.list(ctx, profile.URL)
			cancel()
			if err != nil {
				s.updateBatch(batch, func() {
					batch.Targets = append(batch.Targets, &batchUpgradeTarget{Profile: profile.Name, URL: profile.URL, State: "blocked", Error: "Cannot discover Repository Entries: " + err.Error()})
				})
				continue
			}
			sort.Strings(entries)
			if len(entries) == 0 {
				s.updateBatch(batch, func() {
					batch.Targets = append(batch.Targets, &batchUpgradeTarget{Profile: profile.Name, URL: profile.URL, State: "blocked", Error: "The SuperRepository returned no Repository Entries"})
				})
			}
		}
		for _, entry := range entries {
			remoteURL := profile.URL
			if profile.Type == "super" {
				remoteURL += "#" + entry
			} else {
				_, entry, _ = strings.Cut(remoteURL, "#")
			}
			key := batchTargetKey(remoteURL)
			if seen[key] {
				continue
			}
			seen[key] = true
			target := &batchUpgradeTarget{Profile: profile.Name, Entry: entry, URL: remoteURL, State: "checking"}
			s.updateBatch(batch, func() { batch.Targets = append(batch.Targets, target) })
			s.checkBatchTarget(batch, target)
			if batch.ctx.Err() != nil {
				s.interruptBatch(batch, nil, "Explorer stopped while checking Repositories")
				return
			}
		}
	}
	if batch.ctx.Err() != nil {
		s.interruptBatch(batch, nil, "Explorer stopped while checking Repositories")
		return
	}
	s.updateBatch(batch, func() { batch.State = "planned" })
}

func (s *explorerServer) batchCall(batch *batchUpgradeReport, target *batchUpgradeTarget, action, jobID string) (proto.Message, error) {
	timeout := 30 * time.Second
	if action == "plan" {
		timeout = 2 * time.Minute
	}
	ctx, cancel := context.WithTimeout(batch.ctx, timeout)
	defer cancel()
	request := batch.options
	request.JobID = jobID
	if action == "start" && target.plan.GetStrategy() == "snapshot" {
		if !batch.SnapshotApproved || !slices.Contains(batch.SnapshotTargets, target.URL) || target.plan.GetSnapshotPlanHash() == "" {
			return nil, status.Error(codes.FailedPrecondition, "snapshot activation requires the reviewed plan and explicit confirmation")
		}
		request.AllowSnapshot = true
		request.Branch = target.plan.GetSnapshotBranch()
		request.SnapshotPlanHash = target.plan.GetSnapshotPlanHash()
	}
	return batch.call(ctx, action, target.URL, request)
}

func batchReportJSON(message proto.Message) json.RawMessage {
	data, _ := (protojson.MarshalOptions{EmitUnpopulated: true}).Marshal(message)
	return data
}

func (s *explorerServer) saveBatchJob(batch *batchUpgradeReport, target *batchUpgradeTarget, job *bboltproto.RepositoryUpgradeStatus) {
	s.updateBatch(batch, func() {
		target.job = job
		target.Job = batchReportJSON(job)
	})
	// Keep the ordinary Repository browser consistent with jobs run by the queue.
	s.mu.Lock()
	if s.isRemote && batchTargetKey(s.source) == batchTargetKey(target.URL) {
		s.upgradeJobID = job.GetJobId()
		s.upgradePending = job.GetState() == "running" || job.GetState() == "failed" && (job.GetCommitted() || job.GetIndexRebuildRequired())
		if job.GetState() == "running" || job.GetCommitted() {
			s.cachedGraph, s.info = nil, nil
		}
	}
	s.mu.Unlock()
}

func (s *explorerServer) checkBatchTarget(batch *batchUpgradeReport, target *batchUpgradeTarget) {
	message, err := s.batchCall(batch, target, "status", "")
	if err == nil {
		job, ok := message.(*bboltproto.RepositoryUpgradeStatus)
		if !ok || job == nil || job.GetJobId() == "" {
			s.blockBatchTarget(batch, target, "Invalid upgrade status returned by the server")
			return
		}
		if job.GetState() != "running" && job.GetState() != "failed" && job.GetState() != "completed" {
			s.blockBatchTarget(batch, target, "The server returned an unknown upgrade job state")
			return
		}
		s.saveBatchJob(batch, target, job)
		if job.GetState() == "running" || job.GetIndexRebuildRequired() || job.GetState() == "failed" && job.GetCommitted() {
			s.updateBatch(batch, func() { target.State = "ready" })
			return
		}
	} else if status.Code(err) != codes.NotFound && !errors.Is(err, sst.ErrRepositoryUpgradeJobNotFound) {
		s.blockBatchTarget(batch, target, "Cannot inspect the latest upgrade job: "+err.Error())
		return
	}
	message, err = s.batchCall(batch, target, "plan", "")
	if err != nil {
		s.blockBatchTarget(batch, target, err.Error())
		return
	}
	plan, ok := message.(*bboltproto.RepositoryUpgradePlan)
	if !ok || plan == nil {
		s.blockBatchTarget(batch, target, "Invalid upgrade plan returned by the server")
		return
	}
	s.updateBatch(batch, func() {
		target.plan = plan
		target.Plan = batchReportJSON(plan)
		switch {
		case plan.GetStrategy() == "snapshot":
			if plan.GetSnapshotPlanHash() == "" || plan.GetSnapshotBranch() != batch.Branch || len(plan.GetSnapshotConflicts()) != 0 {
				target.State, target.Error = "blocked", "This server did not provide a current Snapshot plan Hash and matching Branch without revision conflicts; review this Repository separately or update the server"
			} else {
				target.State = "snapshot_ready"
			}
		case plan.GetStrategy() != "" && plan.GetStrategy() != "history":
			target.State, target.Error = "blocked", "The server returned an unsupported upgrade strategy"
		case !plan.GetNeedsUpgrade():
			target.State = "current"
		default:
			target.State = "ready"
		}
	})
}

func (s *explorerServer) blockBatchTarget(batch *batchUpgradeReport, target *batchUpgradeTarget, message string) {
	s.updateBatch(batch, func() { target.State, target.Error = "blocked", message })
}

func (s *explorerServer) interruptBatch(batch *batchUpgradeReport, target *batchUpgradeTarget, message string) {
	s.updateBatch(batch, func() {
		batch.State, batch.Error = "interrupted", message
		if target != nil {
			target.State, target.Error = "unknown", message
		}
	})
}

func batchStartRejected(err error) bool {
	return slices.Contains([]codes.Code{
		codes.PermissionDenied, codes.Unauthenticated, codes.NotFound, codes.InvalidArgument,
		codes.FailedPrecondition, codes.ResourceExhausted, codes.Unimplemented, codes.AlreadyExists,
	}, status.Code(err))
}

func (s *explorerServer) runBatchUpgrade(batch *batchUpgradeReport) {
	defer s.batchUpgrades.wg.Done()
	for _, target := range batch.Targets {
		if target.State != "queued" {
			continue
		}
		if batch.ctx.Err() != nil {
			s.interruptBatch(batch, nil, "Explorer stopped; check remote job status before retrying")
			return
		}
		s.updateBatch(batch, func() { target.State = "running" })
		job := target.job
		if job == nil || job.GetState() != "running" {
			var browserMarked, previousPending bool
			var previousJobID string
			s.mu.Lock()
			if s.isRemote && batchTargetKey(s.source) == batchTargetKey(target.URL) {
				browserMarked, previousPending, previousJobID = true, s.upgradePending, s.upgradeJobID
				s.cachedGraph, s.info, s.upgradePending = nil, nil, true
			}
			s.mu.Unlock()
			message, err := s.batchCall(batch, target, "start", "")
			if err != nil {
				if batchStartRejected(err) {
					s.mu.Lock()
					if browserMarked && s.isRemote && batchTargetKey(s.source) == batchTargetKey(target.URL) && s.upgradeJobID == previousJobID {
						s.upgradePending = previousPending
					}
					s.mu.Unlock()
					s.updateBatch(batch, func() { target.State, target.Error = "failed", err.Error() })
					continue
				}
				s.interruptBatch(batch, target, "Start result is uncertain; check the latest remote job before retrying: "+err.Error())
				return
			}
			var ok bool
			job, ok = message.(*bboltproto.RepositoryUpgradeStatus)
			if !ok || job == nil || job.GetJobId() == "" {
				s.interruptBatch(batch, target, "The server did not return a usable Job ID; check the latest remote job before retrying")
				return
			}
			s.saveBatchJob(batch, target, job)
		}
		if !s.waitBatchJob(batch, target, job) {
			return
		}
	}
	s.updateBatch(batch, func() {
		batch.State = "completed"
		for _, target := range batch.Targets {
			if target.State == "failed" || target.State == "blocked" || target.State == "unknown" || target.State == "snapshot_ready" {
				batch.State = "completed_with_errors"
				break
			}
		}
	})
}

func (s *explorerServer) waitBatchJob(batch *batchUpgradeReport, target *batchUpgradeTarget, job *bboltproto.RepositoryUpgradeStatus) bool {
	interval := s.batchUpgrades.pollInterval
	if interval <= 0 {
		interval = time.Second
	}
	for job.GetState() == "running" {
		timer := time.NewTimer(interval)
		select {
		case <-batch.ctx.Done():
			timer.Stop()
			s.interruptBatch(batch, target, "Explorer stopped; the accepted remote job continues. Check its status before retrying")
			return false
		case <-timer.C:
		}
		message, err := s.batchCall(batch, target, "status", job.GetJobId())
		if err != nil {
			s.interruptBatch(batch, target, "Cannot monitor the accepted remote job; check its status before retrying: "+err.Error())
			return false
		}
		next, ok := message.(*bboltproto.RepositoryUpgradeStatus)
		if !ok || next == nil || next.GetJobId() != job.GetJobId() {
			s.interruptBatch(batch, target, "The server returned a different upgrade job; check the recorded Job ID before retrying")
			return false
		}
		job = next
		s.saveBatchJob(batch, target, job)
	}
	switch job.GetState() {
	case "completed":
		s.updateBatch(batch, func() {
			target.State = "completed"
			if job.GetIndexRebuildRequired() {
				target.State, target.Error = "failed", "History upgrade completed, but the application must register its index handler to rebuild the search index"
			}
		})
	case "failed":
		s.updateBatch(batch, func() { target.State, target.Error = "failed", job.GetError() })
	default:
		s.interruptBatch(batch, target, "The server returned an unknown upgrade job state; check its status before retrying")
		return false
	}
	return true
}

func (s *explorerServer) closeBatchUpgrades() {
	owner := &s.batchUpgrades
	owner.mu.Lock()
	owner.closed = true
	if owner.current != nil {
		owner.current.cancel()
	}
	owner.mu.Unlock()
	owner.wg.Wait()
}
