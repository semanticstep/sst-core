// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package repositorymigrate

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/semanticstep/sst-core/sst"
	"go.etcd.io/bbolt"
)

// SnapshotUpgradePlan describes a readable Branch Snapshot offered only after
// identifying an unsupported history schema. Migration still needs explicit consent.
type SnapshotUpgradePlan struct {
	Strategy             string             `json:"strategy"`
	Source               string             `json:"source"`
	Branch               string             `json:"branch"`
	Reason               string             `json:"reason"`
	RequiresConfirmation bool               `json:"requiresConfirmation"`
	Datasets             int                `json:"datasets"`
	NamedGraphRevisions  int                `json:"namedGraphRevisions"`
	Losses               []string           `json:"losses"`
	Conflicts            []snapshotConflict `json:"conflicts"`
}

// CheckLocalHistoryUpgradeSupport checks known incompatible storage read-only.
// In particular it must run before OpenLocalRepository can initialize metadata.
// Success only establishes schema support; the history upgrader validates all objects.
func CheckLocalHistoryUpgradeSupport(ctx context.Context, path string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dir, err := LocalUpgradeDirectory(path)
	if err != nil {
		return err
	}
	db, err := bbolt.Open(filepath.Join(dir, bboltFileName), 0o400, &bbolt.Options{ReadOnly: true, Timeout: 2 * time.Second})
	if err != nil {
		return fmt.Errorf("inspect local Repository (close other applications if it is in use): %w", err)
	}
	defer db.Close()
	return db.View(func(tx *bbolt.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if tx.Bucket([]byte("repository")) != nil {
			return fmt.Errorf("%w: upgrade requires a Local Full Repository", sst.ErrNotSupported)
		}
		present := 0
		for _, key := range [][]byte{keyDatasets, keyCommits, keyDatasetRevisions, keyNamedGraphRevisions} {
			if tx.Bucket(key) != nil {
				present++
			}
		}
		if present != 0 && present != 4 {
			return fmt.Errorf("%w: incomplete core buckets", sst.ErrInvalidRepositoryUpgrade)
		}
		if err := sst.CheckRepositoryUpgradeHistoryFormat(ctx, tx); err != nil {
			if present != 4 {
				return fmt.Errorf("%w: legacy Repository is missing core buckets", sst.ErrInvalidRepositoryUpgrade)
			}
			return err
		}
		return nil
	})
}

// PlanSnapshotUpgrade validates each Dataset's dependency context. It
// never creates a destination, starts an upgrade, or modifies the source.
func PlanSnapshotUpgrade(ctx context.Context, path, branch string) (SnapshotUpgradePlan, error) {
	formatErr := CheckLocalHistoryUpgradeSupport(ctx, path)
	if !sst.IsRepositoryUpgradeHistoryUnsupported(formatErr) {
		if formatErr != nil {
			return SnapshotUpgradePlan{}, formatErr
		}
		return SnapshotUpgradePlan{}, fmt.Errorf("history-preserving upgrade is supported; use upgrade plan first")
	}
	dir, err := LocalUpgradeDirectory(path)
	if err != nil {
		return SnapshotUpgradePlan{}, err
	}
	if branch == "" {
		branch = sst.DefaultBranch
	}
	current, err := readSnapshot(ctx, filepath.Join(dir, bboltFileName), branch, false)
	if err != nil {
		return SnapshotUpgradePlan{}, err
	}
	return SnapshotUpgradePlan{
		Strategy: "snapshot", Source: dir, Branch: branch,
		Reason: formatErr.Error(), RequiresConfirmation: true,
		Datasets: current.datasets, NamedGraphRevisions: len(current.namedGraphs), Conflicts: []snapshotConflict{},
		Losses: []string{"Commit history", "other Branches", "Repository Logs", "search indexes", "Documents"},
	}, nil
}

type snapshotFallbackOptions struct {
	allow    bool
	snapshot snapshotOptions
}

func snapshotFallbackFlags(flags *flag.FlagSet) *snapshotFallbackOptions {
	o := &snapshotFallbackOptions{snapshot: snapshotOptions{revisions: revisionSelections{}}}
	flags.BoolVar(&o.allow, "allow-snapshot", false, "Accept loss of history and other Branches only when the history schema is unsupported")
	flags.StringVar(&o.snapshot.destination, "destination", "", "New Repository directory for an accepted Snapshot fallback")
	flags.StringVar(&o.snapshot.branch, "branch", sst.DefaultBranch, "Branch to inspect or migrate if Snapshot fallback is needed")
	flags.Var(o.snapshot.revisions, "revision", "Obsolete: Snapshot migration now preserves each Dataset's revisions")
	flags.BoolVar(&o.snapshot.progress, "progress", false, "Write Snapshot migration progress as JSON to stderr")
	o.snapshot.author, o.snapshot.name = "repositorymigrate@localhost", "Repository migration"
	o.snapshot.message = "Migrate legacy Repository Branch Snapshot"
	return o
}

func localUpgradeWithFallback(ctx context.Context, path, action, jobID string, options sst.RepositoryUpgradeOptions, wait bool, fallback *snapshotFallbackOptions, stdout, stderr io.Writer) error {
	if action == "status" {
		if err := CheckLocalHistoryUpgradeSupport(ctx, path); err != nil {
			return err
		}
		return localUpgradeCommand(ctx, path, action, jobID, options, wait, stdout, stderr)
	}
	err := CheckLocalHistoryUpgradeSupport(ctx, path)
	if err == nil {
		// Explicit Snapshot consent never overrides a supported history upgrade.
		return localUpgradeCommand(ctx, path, action, jobID, options, wait, stdout, stderr)
	}
	if !sst.IsRepositoryUpgradeHistoryUnsupported(err) {
		return err
	}
	plan, err := PlanSnapshotUpgrade(ctx, path, fallback.snapshot.branch)
	if err != nil {
		return err
	}
	if action == "plan" {
		return json.NewEncoder(stdout).Encode(plan)
	}
	if !fallback.allow {
		return fmt.Errorf("%w; readable Branch %q can be migrated without history. Review 'upgrade plan', then use --allow-snapshot --destination <new-directory>; Commit history, other Branches, Repository Logs, indexes, and Documents are not migrated", sst.ErrRepositoryUpgradeHistoryUnsupported, plan.Branch)
	}
	if fallback.snapshot.destination == "" {
		return errors.New("Snapshot fallback requires --destination <new-directory>; the source is retained")
	}
	optionsSnapshot := fallback.snapshot
	optionsSnapshot.source = path
	fmt.Fprintln(stderr, "History schema is unsupported. Accepted Snapshot fallback: only the selected Branch is migrated; Commit history, other Branches, Repository Logs, indexes, and Documents are not migrated. The source is retained.")
	return migrateSnapshot(ctx, optionsSnapshot, stdout, progressReporter{enabled: optionsSnapshot.progress, writer: stderr})
}
