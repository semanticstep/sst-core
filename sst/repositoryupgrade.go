// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/semanticstep/sst-core/sstauth"
	"github.com/google/uuid"
	"go.etcd.io/bbolt"
)

var (
	ErrRepositoryMaintenance        = errors.New("Repository is undergoing maintenance; retry after completion and Checkout again")
	ErrInvalidRepositoryUpgrade     = errors.New("invalid Repository upgrade")
	ErrRepositoryUpgradeLimit       = errors.New("Repository upgrade exceeds the configured rewrite limit")
	ErrRepositoryUpgradeJobNotFound = errors.New("Repository upgrade job not found")
	// ErrRepositoryUpgradeHistoryUnsupported identifies a known old history schema,
	// rather than a permission, integrity, capacity, or availability failure.
	ErrRepositoryUpgradeHistoryUnsupported = fmt.Errorf("%w: legacy BBolt Repository data is not supported for history-preserving upgrade", ErrNotSupported)
)

const repositoryMaintenanceDirectory = ".sst-maintenance"

// RepositoryUpgradeOptions controls an in-place Collection Literal slot upgrade.
// MaxRewriteBytes bounds serialized core data written by the single transaction,
// not peak BBolt memory or required disk space. Zero selects 512 MiB.
// AllowSnapshot permits an alternative only for a known unsupported history
// schema. Activation also requires the reviewed SnapshotPlanHash; SnapshotBranch
// defaults to DefaultBranch. Each Dataset retains its own dependency revisions.
type RepositoryUpgradeOptions struct {
	MaxRewriteBytes     int64             `json:"max_rewrite_bytes"`
	DrainTimeoutSeconds int64             `json:"drain_timeout_seconds"`
	AllowSnapshot       bool              `json:"allow_snapshot"`
	SnapshotBranch      string            `json:"snapshot_branch,omitempty"`
	SnapshotRevisions   map[string]string `json:"snapshot_revisions,omitempty"` // Legacy overrides are rejected for Snapshot activation.
	SnapshotPlanHash    string            `json:"snapshot_plan_hash,omitempty"`
}

func (o RepositoryUpgradeOptions) defaults() (RepositoryUpgradeOptions, error) {
	if o.MaxRewriteBytes < 0 || o.DrainTimeoutSeconds < 0 || o.DrainTimeoutSeconds > 86400 {
		return o, wrapError(fmt.Errorf("%w: invalid rewrite limit or drain timeout", ErrInvalidRepositoryUpgrade))
	}
	if o.MaxRewriteBytes == 0 {
		o.MaxRewriteBytes = 512 << 20
	}
	if o.DrainTimeoutSeconds == 0 {
		o.DrainTimeoutSeconds = 30
	}
	if o.SnapshotBranch == "" {
		o.SnapshotBranch = DefaultBranch
	}
	// The worker outlives its caller; retain an independent copy of its choices.
	if o.SnapshotRevisions != nil {
		choices := make(map[string]string, len(o.SnapshotRevisions))
		for iri, hash := range o.SnapshotRevisions {
			choices[iri] = hash
		}
		o.SnapshotRevisions = choices
	}
	return o, nil
}

// RepositoryUpgradePlan describes the complete history, not just Branch tips.
type RepositoryUpgradePlan struct {
	TargetEncoding            string                       `json:"target_encoding"`
	NeedsUpgrade              bool                         `json:"needs_upgrade"`
	NamedGraphRevisions       int64                        `json:"named_graph_revisions"`
	LegacyNamedGraphRevisions int64                        `json:"legacy_named_graph_revisions"`
	DatasetRevisions          int64                        `json:"dataset_revisions"`
	Commits                   int64                        `json:"commits"`
	Datasets                  int64                        `json:"datasets"`
	EstimatedRewriteBytes     int64                        `json:"estimated_rewrite_bytes"`
	Strategy                  string                       `json:"strategy,omitempty"`
	SnapshotBranch            string                       `json:"snapshot_branch,omitempty"`
	SnapshotLosses            []string                     `json:"snapshot_losses,omitempty"`
	SnapshotConflicts         []RepositorySnapshotConflict `json:"snapshot_conflicts,omitempty"`
	SnapshotPlanHash          string                       `json:"snapshot_plan_hash,omitempty"`
}

// RepositoryUpgradeStatus is a durable maintenance job report. HashMappingPath
// names a server-local CSV (kind,old_hash,new_hash), including identity mappings.
// Snapshot rows have a fourth dataset_id column, populated for Commit mappings
// because one source Commit can produce several Dataset Snapshot Commits.
// Existing clients must discard old Stages and Checkout again after Committed.
type RepositoryUpgradeStatus struct {
	JobID                string                `json:"job_id"`
	State                string                `json:"state"`
	Phase                string                `json:"phase"`
	CreatedAt            time.Time             `json:"created_at"`
	UpdatedAt            time.Time             `json:"updated_at"`
	Plan                 RepositoryUpgradePlan `json:"plan"`
	Processed            int64                 `json:"processed"`
	BackupPath           string                `json:"backup_path,omitempty"`
	HashMappingPath      string                `json:"hash_mapping_path,omitempty"`
	Error                string                `json:"error,omitempty"`
	Committed            bool                  `json:"committed"`
	IndexRebuildRequired bool                  `json:"index_rebuild_required"`
	SnapshotPath         string                `json:"snapshot_path,omitempty"`
}

type repositoryUpgradeControl struct {
	mu               sync.Mutex
	storeMu          sync.Mutex
	wg               sync.WaitGroup
	readers          sync.WaitGroup // status reads survive maintenance, but must finish before Close
	rpc              sync.RWMutex
	requested        bool
	running          bool
	recoveryRequired bool
	current          RepositoryUpgradeStatus
	cancel           context.CancelFunc
	fault            func(string) error
}

// PlanRepositoryUpgrade inspects a consistent snapshot without changing data.
// Local Full and Remote Repositories are supported.
func PlanRepositoryUpgrade(ctx context.Context, repo Repository, options RepositoryUpgradeOptions) (RepositoryUpgradePlan, error) {
	if _, err := options.defaults(); err != nil {
		return RepositoryUpgradePlan{}, err
	}
	switch r := repo.(type) {
	case *localFullRepository:
		if err := r.enter(); err != nil {
			return RepositoryUpgradePlan{}, err
		}
		defer r.leave()
		var plan RepositoryUpgradePlan
		err := r.db.View(func(tx *bbolt.Tx) error {
			var err error
			plan, err = planUpgradeWithSnapshotTx(ctx, tx, options)
			return err
		})
		return plan, err
	case *remoteRepository:
		return r.planRepositoryUpgrade(ctx, options)
	default:
		return RepositoryUpgradePlan{}, wrapError(fmt.Errorf("%w: Repository upgrade requires a Local Full Repository or its Remote API", ErrNotSupported))
	}
}

// StartRepositoryUpgrade starts a server-local background job. The request's
// cancellation does not cancel a started job; Repository.Close cancels and waits
// for it. No production data is published before the final BBolt transaction.
func StartRepositoryUpgrade(ctx context.Context, repo Repository, options RepositoryUpgradeOptions) (RepositoryUpgradeStatus, error) {
	options, err := options.defaults()
	if err != nil {
		return RepositoryUpgradeStatus{}, err
	}
	if err := ctx.Err(); err != nil {
		return RepositoryUpgradeStatus{}, err
	}
	switch r := repo.(type) {
	case *localFullRepository:
		return r.startRepositoryUpgrade(options)
	case *remoteRepository:
		return r.startRepositoryUpgrade(ctx, options)
	default:
		return RepositoryUpgradeStatus{}, wrapError(fmt.Errorf("%w: Repository upgrade requires a Local Full Repository or its Remote API", ErrNotSupported))
	}
}

// GetRepositoryUpgradeStatus returns a job report, including while its target
// Repository is in maintenance. Job IDs are scoped to the requested Repository.
func GetRepositoryUpgradeStatus(ctx context.Context, repo Repository, jobID string) (RepositoryUpgradeStatus, error) {
	if err := ctx.Err(); err != nil {
		return RepositoryUpgradeStatus{}, err
	}
	switch r := repo.(type) {
	case *localFullRepository:
		u := &r.upgrade
		u.mu.Lock()
		if state(r.state.Load()) == stateClosed || state(r.state.Load()) == stateClosing {
			u.mu.Unlock()
			return RepositoryUpgradeStatus{}, ErrRepoClosed
		}
		if u.current.JobID != "" && (jobID == "" || jobID == u.current.JobID) {
			current := u.current
			u.mu.Unlock()
			return current, nil
		}
		// Historical reports are read from the external maintenance store.
		u.readers.Add(1)
		u.mu.Unlock()
		defer u.readers.Done()
		return r.readUpgradeStatus(jobID)
	case *remoteRepository:
		return r.getRepositoryUpgradeStatus(ctx, jobID)
	default:
		return RepositoryUpgradeStatus{}, wrapError(fmt.Errorf("%w: Repository upgrade requires a Local Full Repository or its Remote API", ErrNotSupported))
	}
}

func (r *localFullRepository) startRepositoryUpgrade(options RepositoryUpgradeOptions) (RepositoryUpgradeStatus, error) {
	u := &r.upgrade
	u.mu.Lock()
	defer u.mu.Unlock()
	r.stateControl.mu.Lock()
	s := state(r.state.Load())
	if u.running || s == stateClosed || s == stateClosing {
		r.stateControl.mu.Unlock()
		if u.running {
			return RepositoryUpgradeStatus{}, ErrRepositoryMaintenance
		}
		return RepositoryUpgradeStatus{}, ErrRepoClosed
	}
	if !r.accessRightCanWrite() {
		r.stateControl.mu.Unlock()
		return RepositoryUpgradeStatus{}, wrapError(fmt.Errorf("%w: Repository upgrade requires write access", ErrNotSupported))
	}
	r.stateControl.mu.Unlock()
	if u.recoveryRequired {
		committed, err := r.resolveUpgradePublication()
		if err != nil {
			return RepositoryUpgradeStatus{}, err
		}
		u.current.Committed = u.current.Committed || committed
		if err := r.saveUpgradeStatus(u.current); err != nil {
			return RepositoryUpgradeStatus{}, err
		}
		u.recoveryRequired = false
	}
	now := time.Now().UTC()
	status := RepositoryUpgradeStatus{
		JobID: uuid.NewString(), State: "running", Phase: "queued", CreatedAt: now, UpdatedAt: now,
		IndexRebuildRequired: s == stateMaintenance || u.current.IndexRebuildRequired,
	}
	if err := r.saveUpgradeStatus(status); err != nil {
		return RepositoryUpgradeStatus{}, err
	}
	jobCtx, cancel := context.WithCancel(context.Background())
	u.requested, u.running, u.current, u.cancel = true, true, status, cancel
	u.wg.Add(1)
	go func() {
		defer u.wg.Done()
		err := r.executeRepositoryUpgrade(jobCtx, options)
		u.mu.Lock()
		defer u.mu.Unlock()
		cancel()
		u.current.UpdatedAt = time.Now().UTC()
		if err != nil {
			u.current.State, u.current.Error = "failed", err.Error()
		} else {
			u.current.State, u.current.Phase = "completed", "completed"
		}
		if saveErr := r.saveUpgradeStatus(u.current); saveErr != nil {
			u.current.State, u.current.Error = "failed", fmt.Sprintf("%v; persisting final job report: %v", err, saveErr)
			u.recoveryRequired = true
		}
		u.running, u.cancel = false, nil
		// A post-commit validation/index failure stays unavailable. Starting a
		// new job is the explicit retry path; a plain request cannot reopen it.
		if !u.recoveryRequired && (err == nil || !u.current.Committed && !u.current.IndexRebuildRequired) {
			u.requested = false
			r.stateControl.mu.Lock()
			r.state.CompareAndSwap(int32(stateMaintenance), int32(stateOpen))
			r.stateControl.mu.Unlock()
		}
	}()
	return status, nil
}

func (r *localFullRepository) accessRightCanWrite() bool {
	return sstauth.HasAccess(r.accessRight, sstauth.AccessMode_ReadWrite)
}

func (r *localFullRepository) repositoryUpgradeRequested() bool {
	r.upgrade.mu.Lock()
	defer r.upgrade.mu.Unlock()
	return r.upgrade.requested
}

func (r *localFullRepository) upgradePhase(phase string, sourceID uint64) (uint64, error) {
	u := &r.upgrade
	u.mu.Lock()
	defer u.mu.Unlock()
	u.current.Phase, u.current.UpdatedAt = phase, time.Now().UTC()
	var id uint64
	err := r.db.View(func(tx *bbolt.Tx) error {
		if sourceID != 0 && uint64(tx.ID()) != sourceID {
			return wrapError(fmt.Errorf("%w: Repository changed outside maintenance", ErrConcurrentModification))
		}
		id = uint64(tx.ID())
		return nil
	})
	if err == nil {
		err = r.saveUpgradeStatus(u.current)
	}
	return id, err
}

func (r *localFullRepository) upgradeProgress(processed int64) {
	// Do not write the live DB here: preparation holds its read transaction,
	// and a writer needing an mmap resize would deadlock against that reader.
	r.upgrade.mu.Lock()
	r.upgrade.current.Processed, r.upgrade.current.UpdatedAt = processed, time.Now().UTC()
	r.upgrade.mu.Unlock()
}

func (r *localFullRepository) executeRepositoryUpgrade(ctx context.Context, options RepositoryUpgradeOptions) (returnErr error) {
	defer func() {
		if p := recover(); p != nil {
			returnErr = wrapError(fmt.Errorf("%w: %v", ErrInvalidRepositoryUpgrade, p))
		}
	}()
	u := &r.upgrade
	drainCtx, cancel := context.WithTimeout(ctx, time.Duration(options.DrainTimeoutSeconds)*time.Second)
	defer cancel()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for !u.rpc.TryLock() {
		select {
		case <-drainCtx.Done():
			return drainCtx.Err()
		case <-ticker.C:
		}
	}
	defer u.rpc.Unlock()
	r.stateControl.mu.Lock()
	if state(r.state.Load()) == stateClosing {
		r.stateControl.mu.Unlock()
		return context.Canceled
	}
	r.state.Store(int32(stateMaintenance))
	r.stateControl.mu.Unlock()
	// RPC admission is closed before waiting, so streams that access DB()
	// directly and ordinary Repository methods are both fully drained.
	// Poll the admission count instead of abandoning a WaitGroup.Wait goroutine
	// on timeout: reopening while that waiter returns would race with new Adds.
	for r.active.Load() != 0 {
		select {
		case <-ticker.C:
		case <-drainCtx.Done():
			return drainCtx.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := r.upgradePhase("planning", 0); err != nil {
		return err
	}
	var plan RepositoryUpgradePlan
	if err := r.db.View(func(tx *bbolt.Tx) error {
		var err error
		plan, err = planUpgradeWithSnapshotTx(ctx, tx, options)
		return err
	}); err != nil {
		return err
	}
	if plan.Strategy == "snapshot" {
		if err := validateSnapshotUpgradeChoice(plan, options); err != nil {
			return err
		}
	}
	u.mu.Lock()
	u.current.Plan = plan
	recovering := u.current.IndexRebuildRequired
	u.mu.Unlock()
	canRebuildIndex := r.config.deriveInfo != nil && !r.config.deriveInfo.isEmpty()
	if !plan.NeedsUpgrade && (!recovering || !canRebuildIndex) {
		return nil
	}
	if plan.EstimatedRewriteBytes > options.MaxRewriteBytes {
		return wrapError(fmt.Errorf("%w: estimated %d bytes, limit %d", ErrRepositoryUpgradeLimit, plan.EstimatedRewriteBytes, options.MaxRewriteBytes))
	}
	jobDir := r.upgradeDirectory()
	if err := os.MkdirAll(jobDir, 0o700); err != nil {
		return err
	}
	u.mu.Lock()
	u.current.BackupPath, u.current.HashMappingPath = filepath.Join(jobDir, "backup.db"), filepath.Join(jobDir, "hash-mapping.csv")
	backupPath, mappingPath := u.current.BackupPath, u.current.HashMappingPath
	u.mu.Unlock()
	if _, err := r.upgradePhase("backup", 0); err != nil {
		return err
	}
	if err := backupUpgrade(ctx, r.db, backupPath); err != nil {
		return err
	}
	if err := r.upgradeStore(false, func(tx *bbolt.Tx) error {
		info, err := os.Stat(tx.DB().Path())
		if err != nil {
			return err
		}
		// Preserve the mapping size so a restored state.db can be opened
		// read-only on Windows without extending a compact snapshot.
		return backupUpgradeTx(ctx, tx, filepath.Join(jobDir, "state-backup.db"), info.Size())
	}); err != nil {
		return err
	}
	if _, err := r.upgradePhase("preparing", 0); err != nil {
		return err
	}
	workPath := filepath.Join(jobDir, "prepared.db")
	// Scratch data is never resumed after a crash. Avoid an fsync for every
	// prepared SST body; the backup, CSV, and final live transaction are durable.
	work, err := bbolt.Open(workPath, 0o600, &bbolt.Options{NoSync: true, NoFreelistSync: true, FreelistType: bbolt.FreelistMapType})
	if err != nil {
		return err
	}
	defer func() { _ = work.Close(); _ = os.Remove(workPath) }()
	var sourceID uint64
	if plan.Strategy == "snapshot" {
		snapshotPath := filepath.Join(jobDir, "snapshot")
		sourceID, err = prepareSnapshotUpgrade(ctx, r.db, work, snapshotPath, plan, options, r.upgradeProgress)
		if err == nil {
			u.mu.Lock()
			u.current.SnapshotPath = snapshotPath
			u.mu.Unlock()
		}
	} else {
		sourceID, err = prepareUpgrade(ctx, r.db, work, r.upgradeProgress)
	}
	if err != nil {
		return err
	}
	mapFile, err := os.OpenFile(mappingPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	mapErr := writeUpgradeMappings(work, mapFile)
	if mapErr == nil {
		mapErr = mapFile.Sync()
	}
	closeErr := mapFile.Close()
	if mapErr != nil {
		return mapErr
	}
	if closeErr != nil {
		return closeErr
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Index files are outside BBolt. Remove their descriptor before publishing,
	// so a restart can never load an index still referring to the old Hashes.
	hadIndex := r.bleveIndex != nil
	indexDir := filepath.Join(r.config.repositoryDir, indexBleveDir)
	indexInfoPath := filepath.Join(indexDir, bleveInfoName)
	_, indexStatErr := os.Stat(indexDir)
	if indexStatErr != nil && !errors.Is(indexStatErr, os.ErrNotExist) {
		return indexStatErr
	}
	storedDescriptor, descriptorErr := os.ReadFile(indexInfoPath)
	if descriptorErr != nil && !errors.Is(descriptorErr, os.ErrNotExist) {
		return descriptorErr
	}
	descriptorMode := os.FileMode(0o600)
	if descriptorErr == nil {
		info, err := os.Stat(indexInfoPath)
		if err != nil {
			return err
		}
		descriptorMode = info.Mode().Perm()
	}
	needsStoredIndex := hadIndex || indexStatErr == nil || recovering
	defer func() {
		u.mu.Lock()
		committed := u.current.Committed
		needsIndex := u.current.IndexRebuildRequired
		recoveryRequired := u.recoveryRequired
		u.mu.Unlock()
		if returnErr != nil && !committed && needsIndex && !recoveryRequired {
			var restoreErr error
			if !hadIndex && descriptorErr == nil && !recovering {
				// The unopened index was never modified. Restore its descriptor
				// when the data transaction rolled back, without a derive handler.
				restoreErr = os.WriteFile(indexInfoPath, storedDescriptor, descriptorMode)
			} else if canRebuildIndex {
				restoreErr = r.rebuildUpgradeIndex()
			} else {
				return
			}
			if restoreErr != nil {
				returnErr = fmt.Errorf("%w; restoring index: %w", returnErr, restoreErr)
			} else {
				u.mu.Lock()
				u.current.IndexRebuildRequired = false
				u.mu.Unlock()
			}
		}
	}()
	if needsStoredIndex {
		// Leave the usable index and updater intact if invalidation fails.
		if err := os.Remove(indexInfoPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		u.mu.Lock()
		u.current.IndexRebuildRequired = true
		u.mu.Unlock()
	}
	if r.config.bleveIndexUpdater != nil {
		r.config.bleveIndexUpdater.close()
		r.config.bleveIndexUpdater = nil
	}
	if hadIndex {
		closeErr := r.bleveIndex.Close()
		r.bleveIndex = nil
		if closeErr != nil {
			return closeErr
		}
	}
	applyingID, err := r.upgradePhase("applying", sourceID)
	if err != nil {
		return err
	}
	checkpoint := func(phase string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if u.fault != nil {
			return u.fault(phase)
		}
		return nil
	}
	// Flush the external publication intent before the live transaction commits.
	// Keep business admission closed until that intent has been resolved.
	u.mu.Lock()
	publishedStatus := u.current
	u.mu.Unlock()
	publishedStatus.Committed, publishedStatus.Phase = true, "verifying"
	if r.quota != nil {
		r.quota.writeMu.Lock()
		defer r.quota.writeMu.Unlock()
	}
	u.mu.Lock()
	u.recoveryRequired = true
	u.mu.Unlock()
	err = work.View(func(prepared *bbolt.Tx) error {
		return r.db.Update(func(live *bbolt.Tx) error {
			if uint64(live.ID()) != applyingID+1 {
				return wrapError(ErrConcurrentModification)
			}
			preSize := live.Size()
			if err := r.prepareUpgradePublication(ctx, live, prepared, plan.Strategy == "snapshot"); err != nil {
				return err
			}
			publish := publishUpgrade
			if plan.Strategy == "snapshot" {
				publish = publishSnapshotUpgrade
			}
			if err := publish(ctx, live, prepared, checkpoint); err != nil {
				return err
			}
			if err := r.checkQuota(ctx, live.Size()-preSize, 0); err != nil {
				return err
			}
			return r.markUpgradePublication(ctx, live, publishedStatus)
		})
	})
	committed, recoveryErr := r.resolveUpgradePublication()
	if err == nil && recoveryErr == nil && !committed {
		recoveryErr = wrapError(fmt.Errorf("%w: upgrade publication journal is missing", ErrInvalidRepositoryUpgrade))
	}
	u.mu.Lock()
	u.current.Committed = committed
	u.recoveryRequired = recoveryErr != nil
	u.mu.Unlock()
	if err != nil || recoveryErr != nil {
		return errors.Join(err, recoveryErr)
	}
	if err := checkpoint("published"); err != nil {
		return err
	}
	if _, err := r.upgradePhase("verifying", 0); err != nil {
		return err
	}
	report, err := checkLocalFullRepositoryIntegrity(ctx, r.db, r.config.repositoryDir, nil, RepositoryIntegrityOptions{Level: RepositoryIntegrityCore, MaxIssues: 8})
	if err != nil {
		return err
	}
	if !report.Valid {
		return wrapError(fmt.Errorf("%w: %v", ErrInvalidRepositoryUpgrade, report.Issues))
	}
	// A local tool may not have the application's derive functions. Keep the
	// durable flag and missing descriptor until RegisterIndexHandler rebuilds
	// the index, rather than reopening an index containing retired Hashes.
	if needsStoredIndex && canRebuildIndex {
		if _, err := r.upgradePhase("indexing", 0); err != nil {
			return err
		}
		if err := r.rebuildUpgradeIndex(); err != nil {
			return err
		}
		u.mu.Lock()
		u.current.IndexRebuildRequired = false
		u.mu.Unlock()
	}
	return nil
}

func (r *localFullRepository) upgradeDirectory() string {
	root := filepath.Join(r.config.repositoryDir, repositoryMaintenanceDirectory)
	if super, ok := r.sr.(*localSuperRepository); ok {
		root = filepath.Join(super.rootDir, repositoryMaintenanceDirectory, filepath.Base(r.config.repositoryDir))
	}
	return filepath.Join(root, r.upgrade.current.JobID)
}

type upgradeBackupWriter struct {
	ctx  context.Context
	file *os.File
}

func (w upgradeBackupWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	return w.file.Write(p)
}

func backupUpgrade(ctx context.Context, db *bbolt.DB, path string) error {
	return db.View(func(tx *bbolt.Tx) error { return backupUpgradeTx(ctx, tx, path, 0) })
}

func backupUpgradeTx(ctx context.Context, tx *bbolt.Tx, path string, minimumSize int64) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	written, err := tx.WriteTo(upgradeBackupWriter{ctx: ctx, file: f})
	if err == nil && written < minimumSize {
		err = f.Truncate(minimumSize)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}

// A private view permits index construction while the public Repository remains
// unavailable. It shares the existing DB handle and must never be closed.
func (r *localFullRepository) rebuildUpgradeIndex() error {
	if r.config.deriveInfo == nil || r.config.deriveInfo.isEmpty() {
		return nil
	}
	view := r.upgradeReadView()
	view.config.bleveIndexUpdater = nil
	view.state.Store(int32(stateOpen))
	if err := view.buildBleveIndex(); err != nil {
		if view.config.bleveIndexUpdater != nil {
			view.config.bleveIndexUpdater.close()
		}
		return err
	}
	r.bleveIndex, r.config.bleveIndexUpdater = view.bleveIndex, view.config.bleveIndexUpdater
	// Future constraints execute against the public Repository's lifecycle.
	r.config.preCommitCondition = func(stage Stage) (postCommitNotifier, error) {
		return stagePreCommitChecks(r, stage)
	}
	return nil
}

// recoverRepositoryUpgrade handles crashes on either side of the atomic commit.
// A pre-commit interruption left history unchanged. A committed interruption is
// checked before opening; the missing index descriptor forces normal rebuilding.
func (r *localFullRepository) recoverRepositoryUpgrade() error {
	if err := r.migrateUpgradeJournal(); err != nil {
		return err
	}
	if _, err := r.resolveUpgradePublication(); err != nil {
		return err
	}
	status, err := r.readUpgradeStatus("")
	if errors.Is(err, ErrRepositoryUpgradeJobNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if status.State == "completed" && status.IndexRebuildRequired {
		// Core verification already completed. Status-only local opens must not
		// rescan all history just because application-specific indexing is pending.
		if err := os.Remove(filepath.Join(r.config.repositoryDir, indexBleveDir, bleveInfoName)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		r.upgrade.current = status
		return nil
	}
	if status.State == "running" || status.Committed && status.IndexRebuildRequired {
		if status.Committed {
			report, err := checkLocalFullRepositoryIntegrity(context.Background(), r.db, r.config.repositoryDir, nil, RepositoryIntegrityOptions{Level: RepositoryIntegrityCore, MaxIssues: 8})
			if err != nil {
				return err
			}
			if !report.Valid {
				return wrapError(fmt.Errorf("%w: recovery validation: %v", ErrInvalidRepositoryUpgrade, report.Issues))
			}
			if status.IndexRebuildRequired {
				if err := os.Remove(filepath.Join(r.config.repositoryDir, indexBleveDir, bleveInfoName)); err != nil && !errors.Is(err, os.ErrNotExist) {
					return err
				}
			}
		}
		if status.State != "completed" {
			status.State, status.Error, status.UpdatedAt = "failed", "upgrade interrupted; atomic data recovered; retry the upgrade to finish verification", time.Now().UTC()
			if err := r.saveUpgradeStatus(status); err != nil {
				return err
			}
		}
	}
	r.upgrade.current = status
	return nil
}

func (r *localFullRepository) finishUpgradeIndexRecovery() error {
	u := &r.upgrade
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.running || u.current.JobID == "" || !u.current.IndexRebuildRequired {
		return nil
	}
	completed := u.current
	completed.IndexRebuildRequired = false
	completed.UpdatedAt = time.Now().UTC()
	if err := r.saveUpgradeStatus(completed); err != nil {
		return err
	}
	u.current = completed
	return nil
}
