// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package repositorymigrate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/semanticstep/sst-core/bboltproto"
	"github.com/semanticstep/sst-core/sst"
	"go.etcd.io/bbolt"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// LocalUpgradeDirectory validates an existing Repository and resolves aliases.
// Opening a missing BBolt file must never create an empty migration target.
func LocalUpgradeDirectory(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", fmt.Errorf("a local Repository directory is required")
	}
	dir, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("local upgrade requires a Repository directory")
	}
	info, err = os.Stat(filepath.Join(dir, bboltFileName))
	if err != nil {
		return "", fmt.Errorf("existing bbolt.db is required: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("bbolt.db must be a regular file")
	}
	if info.Size() == 0 {
		return "", fmt.Errorf("bbolt.db is empty; an existing Local Full Repository is required")
	}
	return dir, nil
}

// OpenLocalUpgradeRepository obtains exclusive access without waiting forever
// for another application. The caller owns the handle and any background job.
func OpenLocalUpgradeRepository(path string) (sst.Repository, error) {
	dir, err := LocalUpgradeDirectory(path)
	if err != nil {
		return nil, err
	}
	repo, err := sst.OpenLocalRepository(dir, "repositorymigrate@localhost", "Repository Upgrade")
	if errors.Is(err, bbolt.ErrTimeout) {
		return nil, fmt.Errorf("local Repository is in use; close other applications using it and retry: %w", err)
	}
	return repo, err
}

// CallLocalUpgrade shares the remote report schema with the CLI and Explorer.
// A successful Start returns a job; callers must keep the Repository open until
// it completes. Repository.Close cancels and drains an unfinished job.
func CallLocalUpgrade(ctx context.Context, repo sst.Repository, action string, options sst.RepositoryUpgradeOptions, jobID string) (proto.Message, error) {
	switch action {
	case "plan":
		plan, err := sst.PlanRepositoryUpgrade(ctx, repo, options)
		if err != nil {
			return nil, err
		}
		return localUpgradePlan(plan), nil
	case "start":
		job, err := sst.StartRepositoryUpgrade(ctx, repo, options)
		if err != nil {
			return nil, err
		}
		return localUpgradeStatus(job), nil
	case "status":
		job, err := sst.GetRepositoryUpgradeStatus(ctx, repo, jobID)
		if err != nil {
			return nil, err
		}
		return localUpgradeStatus(job), nil
	default:
		return nil, fmt.Errorf("unknown upgrade action %q", action)
	}
}

func localUpgradePlan(p sst.RepositoryUpgradePlan) *bboltproto.RepositoryUpgradePlan {
	result := &bboltproto.RepositoryUpgradePlan{TargetEncoding: p.TargetEncoding, NeedsUpgrade: p.NeedsUpgrade, NamedGraphRevisions: p.NamedGraphRevisions, LegacyNamedGraphRevisions: p.LegacyNamedGraphRevisions, DatasetRevisions: p.DatasetRevisions, Commits: p.Commits, Datasets: p.Datasets, EstimatedRewriteBytes: p.EstimatedRewriteBytes, Strategy: p.Strategy, SnapshotBranch: p.SnapshotBranch, SnapshotPlanHash: p.SnapshotPlanHash, SnapshotLosses: p.SnapshotLosses}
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

func localUpgradeStatus(s sst.RepositoryUpgradeStatus) *bboltproto.RepositoryUpgradeStatus {
	return &bboltproto.RepositoryUpgradeStatus{JobId: s.JobID, State: s.State, Phase: s.Phase, CreatedAt: timestamppb.New(s.CreatedAt), UpdatedAt: timestamppb.New(s.UpdatedAt), Plan: localUpgradePlan(s.Plan), Processed: s.Processed, BackupPath: s.BackupPath, HashMappingPath: s.HashMappingPath, Error: s.Error, Committed: s.Committed, IndexRebuildRequired: s.IndexRebuildRequired, SnapshotPath: s.SnapshotPath}
}

func localUpgradeCommand(ctx context.Context, path, action, jobID string, options sst.RepositoryUpgradeOptions, wait bool, stdout, stderr io.Writer) (returnErr error) {
	repo, err := OpenLocalUpgradeRepository(path)
	if err != nil {
		return err
	}
	defer func() {
		if err := repo.Close(); returnErr == nil {
			returnErr = err
		}
	}()
	report, err := CallLocalUpgrade(ctx, repo, action, options, jobID)
	if err != nil {
		return err
	}
	if err := printUpgradeReport(stdout, report); err != nil {
		return err
	}
	job, ok := report.(*bboltproto.RepositoryUpgradeStatus)
	if !ok {
		return nil
	}
	// A local process owns the worker. Exiting after an acknowledgement would
	// cancel the job immediately, unlike a client of a persistent remote server.
	if action == "start" {
		wait = true
		fmt.Fprintln(stderr, "Local upgrade runs in this process; waiting for completion.")
	}
	if !wait {
		return upgradeJobResult(job)
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for job.GetState() == "running" {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
		report, err := CallLocalUpgrade(ctx, repo, "status", options, job.GetJobId())
		if err != nil {
			return err
		}
		next := report.(*bboltproto.RepositoryUpgradeStatus)
		if next.GetPhase() != job.GetPhase() || next.GetState() != job.GetState() {
			if err := printUpgradeReport(stdout, next); err != nil {
				return err
			}
		}
		job = next
	}
	return upgradeJobResult(job)
}
