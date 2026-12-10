// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"context"
	"errors"
	"strings"
	"sync"

	"github.com/semanticstep/sst-core/bboltproto"
	"github.com/semanticstep/sst-core/sstauth"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/oauth"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const upgradeHistoryUnsupportedReason = "REPOSITORY_UPGRADE_HISTORY_UNSUPPORTED"

// IsRepositoryUpgradeHistoryUnsupported recognizes the same narrowly defined
// failure locally and across gRPC. An absent maintenance service is not evidence
// that Commit history must be discarded.
func IsRepositoryUpgradeHistoryUnsupported(err error) bool {
	if errors.Is(err, ErrRepositoryUpgradeHistoryUnsupported) {
		return true
	}
	for _, detail := range status.Convert(err).Details() {
		if info, ok := detail.(*errdetails.ErrorInfo); ok && info.Domain == "sst.repository" && info.Reason == upgradeHistoryUnsupportedReason {
			return true
		}
	}
	return false
}

type maintenanceRepositoryLookup func(context.Context, string) (Repository, error)

type repositoryMaintenanceService struct {
	bboltproto.UnimplementedRepositoryMaintenanceServiceServer
	lookup maintenanceRepositoryLookup
}

func upgradeOptionsFromProto(options *bboltproto.RepositoryUpgradeOptions) RepositoryUpgradeOptions {
	return RepositoryUpgradeOptions{MaxRewriteBytes: options.GetMaxRewriteBytes(), DrainTimeoutSeconds: options.GetDrainTimeoutSeconds(), AllowSnapshot: options.GetAllowSnapshot(), SnapshotBranch: options.GetSnapshotBranch(), SnapshotRevisions: options.GetSnapshotRevisions(), SnapshotPlanHash: options.GetSnapshotPlanHash()}
}

func upgradeOptionsToProto(options RepositoryUpgradeOptions) *bboltproto.RepositoryUpgradeOptions {
	return &bboltproto.RepositoryUpgradeOptions{MaxRewriteBytes: options.MaxRewriteBytes, DrainTimeoutSeconds: options.DrainTimeoutSeconds, AllowSnapshot: options.AllowSnapshot, SnapshotBranch: options.SnapshotBranch, SnapshotRevisions: options.SnapshotRevisions, SnapshotPlanHash: options.SnapshotPlanHash}
}

func upgradePlanToProto(p RepositoryUpgradePlan) *bboltproto.RepositoryUpgradePlan {
	result := &bboltproto.RepositoryUpgradePlan{
		TargetEncoding: p.TargetEncoding, NeedsUpgrade: p.NeedsUpgrade,
		NamedGraphRevisions: p.NamedGraphRevisions, LegacyNamedGraphRevisions: p.LegacyNamedGraphRevisions,
		DatasetRevisions: p.DatasetRevisions, Commits: p.Commits, Datasets: p.Datasets, EstimatedRewriteBytes: p.EstimatedRewriteBytes,
		Strategy: p.Strategy, SnapshotBranch: p.SnapshotBranch, SnapshotLosses: p.SnapshotLosses, SnapshotPlanHash: p.SnapshotPlanHash,
	}
	for _, conflict := range p.SnapshotConflicts {
		c := &bboltproto.RepositorySnapshotConflict{NamedGraphIri: conflict.NamedGraphIRI}
		for _, revision := range conflict.Revisions {
			v := &bboltproto.RepositorySnapshotRevision{Hash: revision.Hash}
			for _, source := range revision.Sources {
				v.Sources = append(v.Sources, &bboltproto.RepositorySnapshotSource{DatasetIri: source.DatasetIRI, CommitHash: source.CommitHash, Relation: source.Relation})
			}
			c.Revisions = append(c.Revisions, v)
		}
		result.SnapshotConflicts = append(result.SnapshotConflicts, c)
	}
	return result
}

func upgradePlanFromProto(p *bboltproto.RepositoryUpgradePlan) RepositoryUpgradePlan {
	result := RepositoryUpgradePlan{
		TargetEncoding: p.GetTargetEncoding(), NeedsUpgrade: p.GetNeedsUpgrade(),
		NamedGraphRevisions: p.GetNamedGraphRevisions(), LegacyNamedGraphRevisions: p.GetLegacyNamedGraphRevisions(),
		DatasetRevisions: p.GetDatasetRevisions(), Commits: p.GetCommits(), Datasets: p.GetDatasets(), EstimatedRewriteBytes: p.GetEstimatedRewriteBytes(),
		Strategy: p.GetStrategy(), SnapshotBranch: p.GetSnapshotBranch(), SnapshotLosses: p.GetSnapshotLosses(), SnapshotPlanHash: p.GetSnapshotPlanHash(),
	}
	for _, conflict := range p.GetSnapshotConflicts() {
		c := RepositorySnapshotConflict{NamedGraphIRI: conflict.GetNamedGraphIri()}
		for _, revision := range conflict.GetRevisions() {
			v := RepositorySnapshotRevision{Hash: revision.GetHash()}
			for _, source := range revision.GetSources() {
				v.Sources = append(v.Sources, RepositorySnapshotSource{DatasetIRI: source.GetDatasetIri(), CommitHash: source.GetCommitHash(), Relation: source.GetRelation()})
			}
			c.Revisions = append(c.Revisions, v)
		}
		result.SnapshotConflicts = append(result.SnapshotConflicts, c)
	}
	return result
}

func upgradeStatusToProto(s RepositoryUpgradeStatus) *bboltproto.RepositoryUpgradeStatus {
	return &bboltproto.RepositoryUpgradeStatus{
		JobId: s.JobID, State: s.State, Phase: s.Phase, CreatedAt: timestamppb.New(s.CreatedAt),
		UpdatedAt: timestamppb.New(s.UpdatedAt), Plan: upgradePlanToProto(s.Plan), Processed: s.Processed,
		BackupPath: s.BackupPath, HashMappingPath: s.HashMappingPath, Error: s.Error, Committed: s.Committed, IndexRebuildRequired: s.IndexRebuildRequired,
		SnapshotPath: s.SnapshotPath,
	}
}

func upgradeStatusFromProto(s *bboltproto.RepositoryUpgradeStatus) RepositoryUpgradeStatus {
	return RepositoryUpgradeStatus{
		JobID: s.GetJobId(), State: s.GetState(), Phase: s.GetPhase(), CreatedAt: s.GetCreatedAt().AsTime(),
		UpdatedAt: s.GetUpdatedAt().AsTime(), Plan: upgradePlanFromProto(s.GetPlan()), Processed: s.GetProcessed(),
		BackupPath: s.GetBackupPath(), HashMappingPath: s.GetHashMappingPath(), Error: s.GetError(), Committed: s.GetCommitted(), IndexRebuildRequired: s.GetIndexRebuildRequired(),
		SnapshotPath: s.GetSnapshotPath(),
	}
}

func upgradeRPCError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrRepositoryUpgradeHistoryUnsupported) {
		report, detailErr := status.New(codes.FailedPrecondition, err.Error()).WithDetails(&errdetails.ErrorInfo{
			Domain: "sst.repository", Reason: upgradeHistoryUnsupportedReason,
		})
		if detailErr == nil {
			return report.Err()
		}
		return status.Error(codes.FailedPrecondition, err.Error())
	}
	code := codes.Internal
	switch {
	case errors.Is(err, ErrRepositoryMaintenance):
		code = codes.Unavailable
	case errors.Is(err, ErrRepositoryUpgradeJobNotFound), errors.Is(err, ErrRepoNotFound), errors.Is(err, ErrRepositoryDoesNotExist):
		code = codes.NotFound
	case errors.Is(err, ErrNotSupported):
		code = codes.Unimplemented
	case errors.Is(err, ErrInvalidRepositoryUpgrade):
		code = codes.FailedPrecondition
	case errors.Is(err, ErrRepositoryUpgradeLimit), errors.Is(err, ErrQuotaExceeded):
		code = codes.ResourceExhausted
	case errors.Is(err, ErrConcurrentModification):
		code = codes.Aborted
	case errors.Is(err, context.Canceled):
		code = codes.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		code = codes.DeadlineExceeded
	}
	return status.Error(code, err.Error())
}

func (s *repositoryMaintenanceService) PlanUpgrade(ctx context.Context, request *bboltproto.PlanRepositoryUpgradeRequest) (*bboltproto.RepositoryUpgradePlan, error) {
	r, err := s.lookup(ctx, request.GetRepoName())
	if err != nil {
		return nil, upgradeRPCError(err)
	}
	options := upgradeOptionsFromProto(request.GetOptions())
	// Planning is read-only; offering the alternative is not consent to activate it.
	options.AllowSnapshot = true
	plan, err := PlanRepositoryUpgrade(ctx, r, options)
	if err != nil {
		return nil, upgradeRPCError(err)
	}
	return upgradePlanToProto(plan), nil
}

func (s *repositoryMaintenanceService) StartUpgrade(ctx context.Context, request *bboltproto.StartRepositoryUpgradeRequest) (*bboltproto.RepositoryUpgradeStatus, error) {
	r, err := s.lookup(ctx, request.GetRepoName())
	if err != nil {
		return nil, upgradeRPCError(err)
	}
	job, err := StartRepositoryUpgrade(ctx, r, upgradeOptionsFromProto(request.GetOptions()))
	if err != nil {
		return nil, upgradeRPCError(err)
	}
	return upgradeStatusToProto(job), nil
}

func (s *repositoryMaintenanceService) GetUpgradeStatus(ctx context.Context, request *bboltproto.GetRepositoryUpgradeStatusRequest) (*bboltproto.RepositoryUpgradeStatus, error) {
	r, err := s.lookup(ctx, request.GetRepoName())
	if err != nil {
		return nil, upgradeRPCError(err)
	}
	job, err := GetRepositoryUpgradeStatus(ctx, r, request.GetJobId())
	if err != nil {
		return nil, upgradeRPCError(err)
	}
	return upgradeStatusToProto(job), nil
}

func maintenanceBusinessMethod(method string) bool {
	for _, prefix := range []string{"/sst.repository.DatasetService/", "/sst.repository.CommitService/", "/sst.repository.RefService/", "/sst.ssquery.IndexService/", "/sst.repository.RepositoryInspectionService/"} {
		if strings.HasPrefix(method, prefix) {
			return true
		}
	}
	return false
}

func maintenanceMessageName(message any) (string, bool) {
	switch m := message.(type) {
	case *bboltproto.CreateCommitPart:
		return sstauth.RepoNameFromRequest(m.GetRequest()), m.GetRequest() != nil
	case *bboltproto.SyncFromRequest:
		return sstauth.RepoNameFromRequest(m.GetMetadata()), m.GetMetadata() != nil
	case *bboltproto.SyncToRequest:
		return sstauth.RepoNameFromRequest(m.GetMetadata()), m.GetMetadata() != nil
	default:
		_, named := message.(interface{ GetRepoName() string })
		return sstauth.RepoNameFromRequest(message), named
	}
}

func acquireMaintenanceRPC(ctx context.Context, lookup maintenanceRepositoryLookup, name string) (func(), error) {
	repo, err := lookup(ctx, name)
	if err != nil {
		return nil, upgradeRPCError(err)
	}
	r, ok := repo.(*localFullRepository)
	if !ok {
		return func() {}, nil
	}
	if r.repositoryUpgradeRequested() || !r.upgrade.rpc.TryRLock() {
		return nil, upgradeRPCError(ErrRepositoryMaintenance)
	}
	if r.repositoryUpgradeRequested() {
		r.upgrade.rpc.RUnlock()
		return nil, upgradeRPCError(ErrRepositoryMaintenance)
	}
	if err := r.enter(); err != nil {
		r.upgrade.rpc.RUnlock()
		return nil, upgradeRPCError(err)
	}
	return func() { r.leave(); r.upgrade.rpc.RUnlock() }, nil
}

func maintenanceUnaryInterceptor(lookup maintenanceRepositoryLookup) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, request any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if !maintenanceBusinessMethod(info.FullMethod) {
			return handler(ctx, request)
		}
		name, _ := maintenanceMessageName(request)
		release, err := acquireMaintenanceRPC(ctx, lookup, name)
		if err != nil {
			return nil, err
		}
		defer release()
		return handler(ctx, request)
	}
}

type maintenanceStream struct {
	grpc.ServerStream
	mu      sync.Mutex
	lookup  maintenanceRepositoryLookup
	release func()
	name    string
	closed  bool
	access  repoAccess
	method  string
}

func (s *maintenanceStream) RecvMsg(message any) error {
	if err := s.ServerStream.RecvMsg(message); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return context.Canceled
	}
	name, named := maintenanceMessageName(message)
	if s.release == nil {
		s.name = name
		if err := s.access.checkStreamAccess(s.Context(), name, s.method); err != nil {
			return err
		}
		release, err := acquireMaintenanceRPC(s.Context(), s.lookup, s.name)
		if err != nil {
			return err
		}
		s.release = release
	} else if named && name != s.name {
		return status.Error(codes.InvalidArgument, "a stream cannot change its Repository Entry")
	}
	return nil
}

func maintenanceStreamInterceptor(lookup maintenanceRepositoryLookup, access repoAccess) grpc.StreamServerInterceptor {
	return func(server any, stream grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		if !maintenanceBusinessMethod(info.FullMethod) {
			return handler(server, stream)
		}
		wrapped := &maintenanceStream{ServerStream: stream, lookup: lookup, access: access, method: info.FullMethod}
		defer func() {
			wrapped.mu.Lock()
			defer wrapped.mu.Unlock()
			wrapped.closed = true
			if wrapped.release != nil {
				wrapped.release()
			}
		}()
		return handler(server, wrapped)
	}
}

func (r *remoteRepository) upgradeClient(ctx context.Context) (bboltproto.RepositoryMaintenanceServiceClient, []grpc.CallOption, error) {
	var opts []grpc.CallOption
	if provider, ok := sstauth.AuthProviderFromContext(ctx).(sstauth.Provider); ok {
		token, err := provider.Oauth2Token()
		if err != nil {
			return nil, nil, err
		}
		opts = append(opts, grpc.PerRPCCredentials(oauth.NewOauthAccess(token)))
	}
	return bboltproto.NewRepositoryMaintenanceServiceClient(r.cc), opts, nil
}

func (r *remoteRepository) planRepositoryUpgrade(ctx context.Context, options RepositoryUpgradeOptions) (RepositoryUpgradePlan, error) {
	if err := r.enter(); err != nil {
		return RepositoryUpgradePlan{}, err
	}
	defer r.leave()
	client, opts, err := r.upgradeClient(ctx)
	if err != nil {
		return RepositoryUpgradePlan{}, err
	}
	p, err := client.PlanUpgrade(ctx, &bboltproto.PlanRepositoryUpgradeRequest{RepoName: r.repoName, Options: upgradeOptionsToProto(options)}, opts...)
	return upgradePlanFromProto(p), err
}

func (r *remoteRepository) startRepositoryUpgrade(ctx context.Context, options RepositoryUpgradeOptions) (RepositoryUpgradeStatus, error) {
	if err := r.enter(); err != nil {
		return RepositoryUpgradeStatus{}, err
	}
	defer r.leave()
	client, opts, err := r.upgradeClient(ctx)
	if err != nil {
		return RepositoryUpgradeStatus{}, err
	}
	job, err := client.StartUpgrade(ctx, &bboltproto.StartRepositoryUpgradeRequest{RepoName: r.repoName, Options: upgradeOptionsToProto(options)}, opts...)
	if err != nil {
		return RepositoryUpgradeStatus{}, err
	}
	return upgradeStatusFromProto(job), nil
}

func (r *remoteRepository) getRepositoryUpgradeStatus(ctx context.Context, id string) (RepositoryUpgradeStatus, error) {
	if err := r.enter(); err != nil {
		return RepositoryUpgradeStatus{}, err
	}
	defer r.leave()
	client, opts, err := r.upgradeClient(ctx)
	if err != nil {
		return RepositoryUpgradeStatus{}, err
	}
	job, err := client.GetUpgradeStatus(ctx, &bboltproto.GetRepositoryUpgradeStatusRequest{RepoName: r.repoName, JobId: id}, opts...)
	if err != nil {
		return RepositoryUpgradeStatus{}, err
	}
	return upgradeStatusFromProto(job), nil
}
