// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

// Package repositorymigrate migrates legacy Branch Snapshots into new
// Repositories and upgrades full Repository history in place locally or remotely.
package repositorymigrate

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/semanticstep/sst-core/sst"
	"github.com/google/uuid"
	"go.etcd.io/bbolt"
)

const (
	bboltFileName = "bbolt.db"
	hashSize      = 32
)

var (
	keyNamedGraphRevisions = []byte("ngr")
	keyDatasetRevisions    = []byte("dsr")
	keyCommits             = []byte("c")
	keyDatasets            = []byte("ds")
	commitKeyAuthor        = []byte("author")
	commitKeyMessage       = []byte("message")
)

type snapshotOptions struct {
	source      string
	destination string
	branch      string
	author      string
	name        string
	message     string
	revisions   revisionSelections
	progress    bool
}

type progressEvent struct {
	Percent int    `json:"percent"`
	Message string `json:"message"`
	Current int    `json:"current,omitempty"`
	Total   int    `json:"total,omitempty"`
	Unit    string `json:"unit,omitempty"`
}

type progressReporter struct {
	enabled bool
	writer  io.Writer
}

func (p progressReporter) report(percent int, message string) {
	if p.enabled {
		_ = json.NewEncoder(p.writer).Encode(progressEvent{Percent: percent, Message: message})
	}
}

func (p progressReporter) reportWork(current, total int, unit, message string) {
	percent := 0
	if total > 0 {
		percent = current * 100 / total
	}
	if p.enabled {
		_ = json.NewEncoder(p.writer).Encode(progressEvent{
			Percent: percent, Message: message, Current: current, Total: total, Unit: unit,
		})
	}
}

type revisionSelections map[sst.IRI]sst.Hash

func (s revisionSelections) String() string { return fmt.Sprint(map[sst.IRI]sst.Hash(s)) }
func (s revisionSelections) Set(value string) error {
	iri, hashText, ok := strings.Cut(value, "=")
	if !ok || iri == "" || hashText == "" {
		return errors.New("revision selection must use <NamedGraph IRI>=<Revision Hash>")
	}
	hash, err := sst.StringToHash(hashText)
	if err != nil {
		return fmt.Errorf("invalid revision selection Hash: %w", err)
	}
	s[sst.IRI(iri)] = hash
	return nil
}

type snapshotConflict struct {
	NamedGraphIRI string                     `json:"namedGraphIRI"`
	Revisions     []snapshotConflictRevision `json:"revisions"`
}

type snapshotConflictRevision struct {
	Hash       string                      `json:"hash"`
	Sources    []namedGraphSource          `json:"sources"`
	CreatedBy  *revisionCommitInfo         `json:"createdBy,omitempty"`
	Comparison *snapshotRevisionComparison `json:"comparison,omitempty"`
}

type revisionCommitInfo struct {
	Hash    string `json:"hash"`
	Author  string `json:"author,omitempty"`
	Date    string `json:"date,omitempty"`
	Message string `json:"message,omitempty"`
}

type snapshotRevisionComparison struct {
	ComparedTo string               `json:"comparedTo"`
	Added      int                  `json:"added"`
	Removed    int                  `json:"removed"`
	Samples    []snapshotTripleDiff `json:"samples,omitempty"`
}

type snapshotTripleDiff struct {
	Change    string `json:"change"`
	Subject   string `json:"subject"`
	Predicate string `json:"predicate"`
	Object    string `json:"object"`
}

type legacyNamedGraph struct {
	hash      sst.Hash
	id        uuid.UUID
	iri       sst.IRI
	imports   []uuid.UUID
	data      []byte
	sources   []namedGraphSource
	createdBy *revisionCommitInfo
}

type analyzedNamedGraphRevision struct {
	entry legacyNamedGraph
	graph sst.NamedGraph
}

type namedGraphSource struct {
	DatasetID  uuid.UUID `json:"datasetID"`
	DatasetIRI sst.IRI   `json:"datasetIRI"`
	Relation   string    `json:"relation"`
	CommitHash string    `json:"commitHash"`
}

type snapshot struct {
	datasets    int
	namedGraphs []legacyNamedGraph
	snapshots   []datasetSnapshot
}

type datasetSnapshot struct {
	id     uuid.UUID
	iri    sst.IRI
	graphs []int // Revisions from this Dataset's own Branch tip, not other Branches.
}

// Run executes the Repository migration command with the supplied arguments.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		printUsage(stdout)
		return nil
	}
	if args[0] == "analyze" {
		return analyzeCommand(ctx, args[1:], stdout, stderr)
	}
	if args[0] == "upgrade" {
		return upgradeCommand(ctx, args[1:], stdout, stderr)
	}
	if args[0] != "snapshot" {
		printUsage(stderr)
		return fmt.Errorf("unknown command %q", args[0])
	}

	flags := flag.NewFlagSet("snapshot", flag.ContinueOnError)
	flags.SetOutput(stderr)
	options := snapshotOptions{}
	options.revisions = revisionSelections{}
	flags.StringVar(&options.source, "source", "", "legacy Repository directory or bbolt.db path")
	flags.StringVar(&options.destination, "destination", "", "new Repository directory")
	flags.StringVar(&options.branch, "branch", sst.DefaultBranch, "Branch snapshot to migrate")
	flags.StringVar(&options.author, "author", "migration@example.com", "author email for the new Repository")
	flags.StringVar(&options.name, "name", "Repository migration", "author name for the new Repository")
	flags.StringVar(&options.message, "message", "Snapshot migrated from a legacy SST Repository", "new Commit message")
	flags.BoolVar(&options.progress, "progress", false, "write JSON progress events to standard error")
	flags.Var(options.revisions, "revision", "Obsolete: Snapshot migration now preserves each Dataset's revisions")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected positional arguments: %v", flags.Args())
	}
	if options.source == "" {
		return errors.New("--source is required")
	}
	if options.destination == "" {
		return errors.New("--destination is required")
	}
	if options.branch == "" {
		return errors.New("--branch must not be empty")
	}

	return migrateSnapshot(ctx, options, stdout, progressReporter{enabled: options.progress, writer: stderr})
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  repositorymigrate analyze --source <legacy-repository> [options]")
	fmt.Fprintln(w, "  repositorymigrate snapshot --source <legacy-repository> --destination <new-repository> [options]")
	fmt.Fprintln(w, "  repositorymigrate upgrade <plan|start|status> (--local <directory> | --server <address>) [options]")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "snapshot opens the source read-only and creates a new destination without Commit history.")
	fmt.Fprintln(w, "upgrade converts complete history in place, locally or on a Repository server.")
}

func migrateSnapshot(
	ctx context.Context,
	options snapshotOptions,
	output io.Writer,
	progress progressReporter,
) (returnErr error) {
	started := time.Now()
	progress.report(0, "Planning migration work")
	sourceDBPath, destination, err := validatePaths(options.source, options.destination)
	if err != nil {
		return err
	}

	fmt.Fprintf(output, "Reading Branch %q from %s\n", options.branch, sourceDBPath)
	if len(options.revisions) != 0 {
		return errors.New("revision overrides are no longer supported; each Dataset retains its own NamedGraph revisions")
	}
	legacy, err := readSnapshot(ctx, sourceDBPath, options.branch, false)
	if err != nil {
		return err
	}
	fmt.Fprintf(output, "Collected %d Datasets and %d NamedGraphs\n", legacy.datasets, len(legacy.namedGraphs))
	totalWork := len(legacy.snapshots) + 2
	progress.reportWork(0, totalWork, "work items", "Branch Snapshot collected")

	repo, err := sst.CreateLocalRepository(destination, options.author, options.name, true)
	if err != nil {
		return fmt.Errorf("create destination Repository: %w", err)
	}
	defer func() {
		if repo != nil {
			if closeErr := repo.Close(); returnErr == nil {
				returnErr = closeErr
			}
		}
	}()
	commits := make(map[sst.IRI]sst.Hash, len(legacy.snapshots))
	expected := make(map[sst.IRI]map[sst.IRI]sst.Hash, len(legacy.snapshots))
	for i, snapshot := range legacy.snapshots {
		commit, revisions, err := writeDatasetSnapshot(ctx, repo, legacy, snapshot, options.message)
		if err != nil {
			return err
		}
		commits[snapshot.iri], expected[snapshot.iri] = commit, revisions
		progress.reportWork(i+1, len(legacy.snapshots)+2, "Dataset Snapshots", "Writing independent Dataset Snapshots")
	}
	// Do not let an imported revision decide the current Branch of its Dataset.
	// Set each selected Branch only after all dependency contexts are stored.
	for _, snapshot := range legacy.snapshots {
		dataset, err := repo.Dataset(ctx, snapshot.iri)
		if err != nil {
			return err
		}
		if err := dataset.SetBranchCommit(ctx, commits[snapshot.iri], options.branch); err != nil {
			return err
		}
	}

	report, err := repo.CheckIntegrity(ctx, sst.RepositoryIntegrityOptions{Level: sst.RepositoryIntegrityCore})
	if err != nil {
		return fmt.Errorf("check destination Repository integrity: %w", err)
	}
	if !report.Valid {
		return fmt.Errorf("destination Repository failed integrity check with %d reported issues", len(report.Issues))
	}
	if err := repo.Close(); err != nil {
		return fmt.Errorf("close destination Repository before API verification: %w", err)
	}
	repo = nil
	verification, err := verifyMigratedDatasetSnapshots(ctx, destination, options.branch, commits, expected)
	if err != nil {
		return fmt.Errorf("verify migrated Repository: %w", err)
	}
	progress.reportWork(totalWork, totalWork, "work items", "Migration and API validation completed")

	fmt.Fprintln(output, "Snapshot migration completed successfully")
	fmt.Fprintf(output, "  Destination: %s\n", destination)
	fmt.Fprintf(output, "  Snapshot Commits: %d\n", report.Commits)
	fmt.Fprintf(output, "  Datasets:    %d\n", len(commits))
	fmt.Fprintf(output, "  NamedGraphs: %d\n", report.NamedGraphRevisions)
	fmt.Fprintln(output, "  Verification:")
	fmt.Fprintln(output, "    Storage valid: passed (core integrity)")
	fmt.Fprintf(output, "    API readable:  passed (%d Datasets, %d Branches, %d history entries)\n",
		verification.DatasetsChecked, verification.BranchesChecked, verification.HistoryEntries)
	fmt.Fprintf(output, "    API writable:  passed (temporary-copy Commit %s)\n", verification.WritableCommit)
	fmt.Fprintf(output, "  Duration:    %s\n", time.Since(started).Round(time.Millisecond))
	return nil
}

func writeDatasetSnapshot(ctx context.Context, repo sst.Repository, source snapshot, selected datasetSnapshot, message string) (sst.Hash, map[sst.IRI]sst.Hash, error) {
	subjects := sst.OpenStage(sst.SubjectTriplexMode)
	defer closeMigrationStage(subjects)
	entries := make([]legacyNamedGraph, 0, len(selected.graphs))
	for _, index := range selected.graphs {
		entries = append(entries, source.namedGraphs[index])
	}
	// This Stage contains exactly one DatasetRevision's dependency closure.
	// A different Dataset can retain another revision of the same NamedGraph.
	if err := loadLegacyNamedGraphs(ctx, subjects, entries, func(int, int) {}); err != nil {
		return sst.HashNil(), nil, err
	}
	stage := repo.OpenStage(sst.DefaultTriplexMode)
	defer closeMigrationStage(stage)
	if _, err := stage.MoveAndMerge(ctx, subjects); err != nil {
		return sst.HashNil(), nil, err
	}
	// Fresh, unnamed Commits have no original history or current Branch parents.
	commit, _, err := stage.Commit(ctx, message, "")
	if err != nil {
		return sst.HashNil(), nil, err
	}
	revisions := make(map[sst.IRI]sst.Hash, len(entries))
	for _, entry := range entries {
		graph := stage.NamedGraph(entry.iri)
		if graph == nil {
			return sst.HashNil(), nil, fmt.Errorf("missing prepared Snapshot NamedGraph %s", entry.iri)
		}
		revisions[entry.iri] = graph.Info().NamedGraphRevision
	}
	return commit, revisions, nil
}

func validateDatasetSnapshot(ctx context.Context, root uuid.UUID, members map[uuid.UUID]int, graphs []legacyNamedGraph) error {
	visited := make(map[uuid.UUID]byte)
	var visit func(uuid.UUID) error
	visit = func(id uuid.UUID) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if visited[id] == 1 {
			return fmt.Errorf("Dataset %s has cyclic imports", root)
		}
		if visited[id] == 2 {
			return nil
		}
		index, exists := members[id]
		if !exists {
			return fmt.Errorf("Dataset %s is missing imported NamedGraph %s", root, id)
		}
		visited[id] = 1
		for _, imported := range graphs[index].imports {
			if err := visit(imported); err != nil {
				return err
			}
		}
		visited[id] = 2
		return nil
	}
	if err := visit(root); err != nil {
		return err
	}
	if len(visited) != len(members) {
		return fmt.Errorf("Dataset %s has NamedGraphs outside its import closure", root)
	}
	return nil
}

func closeMigrationStage(stage sst.Stage) (warning string) {
	if stage == nil || !stage.IsValid() {
		return ""
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			warning = fmt.Sprint(recovered)
		}
	}()
	stage.Close()
	return ""
}

func analyzeCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("analyze", flag.ContinueOnError)
	flags.SetOutput(stderr)
	var source, branch string
	var showProgress bool
	flags.StringVar(&source, "source", "", "legacy Repository directory or bbolt.db path")
	flags.StringVar(&branch, "branch", sst.DefaultBranch, "Branch snapshot to analyze")
	flags.BoolVar(&showProgress, "progress", false, "write JSON progress events to standard error")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if source == "" {
		return errors.New("--source is required")
	}
	sourceDBPath, _, err := validateSourcePath(source)
	if err != nil {
		return err
	}
	progress := progressReporter{enabled: showProgress, writer: stderr}
	progress.report(0, "Planning BBolt analysis")
	snapshot, err := readSnapshot(ctx, sourceDBPath, branch, true)
	if err != nil {
		return err
	}
	inventory, err := inspectBBoltEntries(ctx, sourceDBPath, func(current, total int, inventory bboltInventory) {
		progress.reportWork(current, total+len(snapshot.namedGraphs), "BBolt entries", fmt.Sprintf(
			"Inspecting BBolt entries (%d/%d; %d Buckets, %d key-value pairs)",
			current, total, inventory.Buckets, inventory.KeyValues,
		))
	})
	if err != nil {
		return err
	}
	baseWork := inventory.Buckets + inventory.KeyValues
	totalWork := baseWork + len(snapshot.namedGraphs)
	conflicts, err := findSnapshotConflicts(ctx, snapshot.namedGraphs, func(done, total int) {
		progress.reportWork(baseWork+done, totalWork, "BBolt entries and revisions", fmt.Sprintf(
			"Comparing NamedGraphRevisions (%d/%d)", done, total,
		))
	})
	if err != nil {
		return err
	}
	progress.reportWork(totalWork, totalWork, "BBolt entries and revisions", "Analysis completed")
	return json.NewEncoder(stdout).Encode(conflicts)
}

func validatePaths(source, destination string) (string, string, error) {
	sourcePath, info, err := validateSourcePath(source)
	if err != nil {
		return "", "", err
	}
	_ = info

	destinationPath, err := filepath.Abs(destination)
	if err != nil {
		return "", "", fmt.Errorf("resolve destination path: %w", err)
	}
	if _, err := os.Stat(destinationPath); err == nil {
		return "", "", fmt.Errorf("destination already exists: %s", destinationPath)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", "", fmt.Errorf("inspect destination: %w", err)
	}
	if filepath.Clean(sourcePath) == filepath.Join(filepath.Clean(destinationPath), bboltFileName) {
		return "", "", errors.New("source and destination refer to the same Repository")
	}
	return sourcePath, destinationPath, nil
}

func validateSourcePath(source string) (string, os.FileInfo, error) {
	sourcePath, err := filepath.Abs(source)
	if err != nil {
		return "", nil, fmt.Errorf("resolve source path: %w", err)
	}
	info, err := os.Stat(sourcePath)
	if err != nil {
		return "", nil, fmt.Errorf("inspect source: %w", err)
	}
	if info.IsDir() {
		sourcePath = filepath.Join(sourcePath, bboltFileName)
		info, err = os.Stat(sourcePath)
		if err != nil {
			return "", nil, fmt.Errorf("inspect source database: %w", err)
		}
	}
	if !info.Mode().IsRegular() {
		return "", nil, fmt.Errorf("source database is not a regular file: %s", sourcePath)
	}
	return sourcePath, info, nil
}

type bboltInventory struct {
	Buckets   int
	KeyValues int
}

func inspectBBoltEntries(
	ctx context.Context,
	sourceDBPath string,
	progress func(current, total int, inventory bboltInventory),
) (bboltInventory, error) {
	db, err := bbolt.Open(sourceDBPath, 0o444, &bbolt.Options{ReadOnly: true, FreelistType: bbolt.FreelistMapType})
	if err != nil {
		return bboltInventory{}, fmt.Errorf("open source database for inspection: %w", err)
	}
	defer db.Close()

	var inventory bboltInventory
	if err := db.View(func(tx *bbolt.Tx) error {
		return tx.ForEach(func(_ []byte, bucket *bbolt.Bucket) error {
			inventory.Buckets++
			return countBBoltBucket(bucket, &inventory)
		})
	}); err != nil {
		return bboltInventory{}, fmt.Errorf("count BBolt entries: %w", err)
	}
	total := inventory.Buckets + inventory.KeyValues
	reportEvery := max(total/100, 1)
	current := 0
	if err := db.View(func(tx *bbolt.Tx) error {
		return tx.ForEach(func(_ []byte, bucket *bbolt.Bucket) error {
			current++
			if current%reportEvery == 0 || current == total {
				progress(current, total, inventory)
			}
			return inspectBBoltBucket(ctx, bucket, &current, total, reportEvery, inventory, progress)
		})
	}); err != nil {
		return bboltInventory{}, fmt.Errorf("inspect BBolt entries: %w", err)
	}
	if current != total {
		return bboltInventory{}, fmt.Errorf("BBolt entry count changed during inspection: planned %d, inspected %d", total, current)
	}
	progress(current, total, inventory)
	return inventory, nil
}

func countBBoltBucket(bucket *bbolt.Bucket, inventory *bboltInventory) error {
	return bucket.ForEach(func(key, value []byte) error {
		if value != nil {
			inventory.KeyValues++
			return nil
		}
		child := bucket.Bucket(key)
		if child == nil {
			return fmt.Errorf("nested BBolt Bucket %x was not found", key)
		}
		inventory.Buckets++
		return countBBoltBucket(child, inventory)
	})
}

func inspectBBoltBucket(
	ctx context.Context,
	bucket *bbolt.Bucket,
	current *int,
	total, reportEvery int,
	inventory bboltInventory,
	progress func(current, total int, inventory bboltInventory),
) error {
	return bucket.ForEach(func(key, value []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		*current++
		if *current%reportEvery == 0 || *current == total {
			progress(*current, total, inventory)
		}
		if value != nil {
			return nil
		}
		child := bucket.Bucket(key)
		if child == nil {
			return fmt.Errorf("nested BBolt Bucket %x was not found", key)
		}
		return inspectBBoltBucket(ctx, child, current, total, reportEvery, inventory, progress)
	})
}

func readSnapshot(ctx context.Context, sourceDBPath, branch string, includeCreationCommits bool) (snapshot, error) {
	db, err := bbolt.Open(sourceDBPath, 0o444, &bbolt.Options{
		ReadOnly:     true,
		FreelistType: bbolt.FreelistMapType,
		Timeout:      2 * time.Second,
	})
	if err != nil {
		return snapshot{}, fmt.Errorf("open source database read-only: %w", err)
	}
	defer db.Close()

	result := snapshot{}
	seen := make(map[sst.Hash]int)
	err = db.View(func(tx *bbolt.Tx) error {
		datasets := tx.Bucket(keyDatasets)
		commits := tx.Bucket(keyCommits)
		datasetRevisions := tx.Bucket(keyDatasetRevisions)
		namedGraphRevisions := tx.Bucket(keyNamedGraphRevisions)
		if datasets == nil || commits == nil || datasetRevisions == nil || namedGraphRevisions == nil {
			return errors.New("source is missing one or more required buckets: ds, c, dsr, ngr")
		}

		if err := datasets.ForEach(func(datasetID, _ []byte) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if len(datasetID) != len(uuid.UUID{}) {
				return fmt.Errorf("invalid Dataset key length %d", len(datasetID))
			}
			datasetBucket := datasets.Bucket(datasetID)
			if datasetBucket == nil {
				return fmt.Errorf("Dataset %s is not stored as a bucket", uuid.UUID(datasetID))
			}
			id, err := uuid.FromBytes(datasetID)
			if err != nil {
				return fmt.Errorf("invalid Dataset UUID: %w", err)
			}
			datasetIRI := sst.IRI(id.URN())
			if id.Version() == 5 {
				datasetIRI = sst.IRI(string(datasetBucket.Get([]byte{3})))
			}
			branchKey := append([]byte{0}, []byte(branch)...)
			commitHash := datasetBucket.Get(branchKey)
			if commitHash == nil {
				return nil
			}
			if len(commitHash) != hashSize {
				return fmt.Errorf("Dataset %s Branch %q has an invalid Commit Hash", uuid.UUID(datasetID), branch)
			}
			commitBucket := commits.Bucket(commitHash)
			if commitBucket == nil {
				return fmt.Errorf("Commit %s for Dataset %s was not found", sst.BytesToHash(commitHash), uuid.UUID(datasetID))
			}
			datasetKey := append([]byte{0}, datasetID...)
			datasetRevisionValue := commitBucket.Get(datasetKey)
			if len(datasetRevisionValue) < hashSize {
				return fmt.Errorf("Commit %s has no valid DatasetRevision for Dataset %s", sst.BytesToHash(commitHash), uuid.UUID(datasetID))
			}
			datasetRevision := datasetRevisions.Bucket(datasetRevisionValue[:hashSize])
			if datasetRevision == nil {
				return fmt.Errorf("DatasetRevision %s was not found", sst.BytesToHash(datasetRevisionValue[:hashSize]))
			}
			defaultHash := datasetRevision.Get([]byte{0})
			if len(defaultHash) != hashSize {
				return fmt.Errorf("Dataset %s contains an invalid default NamedGraphRevision Hash", id)
			}
			// Old Branches can retain deletion Commits. HashNil has no SST body,
			// so this Dataset contributes no current data to the Snapshot.
			if sst.BytesToHash(defaultHash).IsNil() {
				return nil
			}
			result.datasets++
			result.snapshots = append(result.snapshots, datasetSnapshot{id: id, iri: datasetIRI})
			selected := &result.snapshots[len(result.snapshots)-1]
			members := make(map[uuid.UUID]int)

			if err := datasetRevision.ForEach(func(key, value []byte) error {
				isDefault := len(key) == 1 && key[0] == 0
				isNamedGraph := len(key) == len(uuid.UUID{})+1 && key[0] == 1
				if !isDefault && !isNamedGraph {
					return nil
				}
				if len(value) != hashSize {
					return fmt.Errorf("DatasetRevision contains an invalid NamedGraphRevision Hash")
				}
				hash := sst.BytesToHash(value)
				// A deleted import is not a missing SST. Other live Datasets may
				// still import an older real revision, which must remain included.
				if hash.IsNil() {
					return nil
				}
				relation := "imported/referenced NamedGraph"
				if isDefault {
					relation = "default NamedGraph"
				}
				graphID := id
				if !isDefault {
					graphID = uuid.UUID(key[1:])
				}
				add := func(index int) error {
					if result.namedGraphs[index].id != graphID {
						return fmt.Errorf("Snapshot NamedGraph identity does not match %s", graphID)
					}
					if isDefault && result.namedGraphs[index].iri != datasetIRI {
						return fmt.Errorf("Snapshot default NamedGraph does not match Dataset %s", datasetIRI)
					}
					if previous, exists := members[graphID]; exists {
						if previous != index {
							return fmt.Errorf("Dataset %s contains different revisions of NamedGraph %s", id, graphID)
						}
						return nil
					}
					members[graphID] = index
					selected.graphs = append(selected.graphs, index)
					return nil
				}
				source := namedGraphSource{
					DatasetID: id, DatasetIRI: datasetIRI, Relation: relation,
					CommitHash: sst.BytesToHash(commitHash).String(),
				}
				if index, ok := seen[hash]; ok {
					result.namedGraphs[index].sources = append(result.namedGraphs[index].sources, source)
					return add(index)
				}
				data := namedGraphRevisions.Get(value)
				if data == nil {
					return fmt.Errorf("NamedGraphRevision %s was not found", hash)
				}
				if sha256.Sum256(data) != hash {
					return fmt.Errorf("NamedGraphRevision %s has a mismatched content Hash", hash)
				}
				entry := legacyNamedGraph{
					hash:    hash,
					data:    append([]byte(nil), data...),
					sources: []namedGraphSource{source},
				}
				graph, err := readLegacySubjectGraph(entry)
				if err != nil {
					return err
				}
				entry.id, entry.iri = graph.ID(), graph.IRI()
				for _, imported := range graph.DirectImports() {
					entry.imports = append(entry.imports, imported.ID())
				}
				_ = closeMigrationStage(graph.Stage())
				seen[hash] = len(result.namedGraphs)
				result.namedGraphs = append(result.namedGraphs, entry)
				return add(seen[hash])
			}); err != nil {
				return err
			}
			return validateDatasetSnapshot(ctx, id, members, result.namedGraphs)
		}); err != nil {
			return err
		}
		// Creation metadata is only for the optional analysis report. Ordinary
		// Snapshot planning/copying must not scan the discarded Commit history.
		if !includeCreationCommits {
			return nil
		}
		creationCommits, err := findRevisionCreationCommits(commits, datasetRevisions, seen)
		if err != nil {
			return err
		}
		for hash, index := range seen {
			result.namedGraphs[index].createdBy = creationCommits[hash]
		}
		return nil
	})
	if err != nil {
		return snapshot{}, fmt.Errorf("read source Snapshot: %w", err)
	}
	if result.datasets == 0 {
		return snapshot{}, fmt.Errorf("no Datasets have Branch %q", branch)
	}
	if len(result.namedGraphs) == 0 {
		return snapshot{}, fmt.Errorf("Branch %q contains no NamedGraphs", branch)
	}
	return result, nil
}

func findRevisionCreationCommits(
	commits, datasetRevisions *bbolt.Bucket,
	revisions map[sst.Hash]int,
) (map[sst.Hash]*revisionCommitInfo, error) {
	created := make(map[sst.Hash]*revisionCommitInfo, len(revisions))
	createdAsDefault := make(map[sst.Hash]bool, len(revisions))
	err := commits.ForEach(func(commitHash, _ []byte) error {
		if len(commitHash) != hashSize {
			return nil
		}
		commitBucket := commits.Bucket(commitHash)
		if commitBucket == nil {
			return nil
		}
		info := revisionCommitDetails(commitHash, commitBucket)
		return commitBucket.ForEach(func(key, value []byte) error {
			if len(key) != len(uuid.UUID{})+1 || key[0] != 0 || len(value) < hashSize {
				return nil
			}
			datasetRevision := datasetRevisions.Bucket(value[:hashSize])
			if datasetRevision == nil {
				return nil
			}
			return datasetRevision.ForEach(func(revisionKey, revisionValue []byte) error {
				isDefault := len(revisionKey) == 1 && revisionKey[0] == 0
				isNamedGraph := len(revisionKey) == len(uuid.UUID{})+1 && revisionKey[0] == 1
				if !isDefault && !isNamedGraph {
					return nil
				}
				if len(revisionValue) != hashSize {
					return nil
				}
				revision := sst.BytesToHash(revisionValue)
				if _, wanted := revisions[revision]; !wanted {
					return nil
				}
				previous := created[revision]
				if previous == nil || isDefault && !createdAsDefault[revision] ||
					isDefault == createdAsDefault[revision] && commitInfoEarlier(info, previous) {
					copyInfo := info
					created[revision] = &copyInfo
					createdAsDefault[revision] = isDefault
				}
				return nil
			})
		})
	})
	return created, err
}

func revisionCommitDetails(hash []byte, bucket *bbolt.Bucket) revisionCommitInfo {
	info := revisionCommitInfo{Hash: sst.BytesToHash(hash).String(), Message: string(bucket.Get(commitKeyMessage))}
	author := bucket.Get(commitKeyAuthor)
	if len(author) > 8 {
		info.Author = string(author[:len(author)-8])
		info.Date = time.Unix(int64(binary.BigEndian.Uint64(author[len(author)-8:])), 0).UTC().Format(time.RFC3339)
	}
	return info
}

func commitInfoEarlier(candidate revisionCommitInfo, existing *revisionCommitInfo) bool {
	if existing.Date == "" {
		return candidate.Date != "" || candidate.Hash < existing.Hash
	}
	if candidate.Date == "" {
		return false
	}
	return candidate.Date < existing.Date || candidate.Date == existing.Date && candidate.Hash < existing.Hash
}

func loadLegacyNamedGraphs(
	ctx context.Context,
	target sst.Stage,
	entries []legacyNamedGraph,
	progress func(done, total int),
) error {
	graphRevisions := make(map[sst.IRI]legacyNamedGraph, len(entries))
	// Merge similarly sized Stages first. Accumulating one graph at a time
	// repeatedly rebuilds the indexes of the entire Snapshot.
	var pending []sst.Stage
	defer func() {
		for _, stage := range pending {
			_ = closeMigrationStage(stage)
		}
	}()
	for index, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		graph, err := readLegacySubjectGraph(entry)
		if err != nil {
			return err
		}
		if previous, ok := graphRevisions[graph.IRI()]; ok && previous.hash != entry.hash {
			graph.Stage().Close()
			return namedGraphRevisionConflictError(graph.IRI(), previous, entry)
		}
		graphRevisions[graph.IRI()] = entry
		incoming := graph.Stage()
		for level := 0; ; level++ {
			if level == len(pending) {
				pending = append(pending, nil)
			}
			if pending[level] == nil {
				pending[level] = incoming
				break
			}
			combined := pending[level]
			pending[level] = nil
			if _, err := combined.MoveAndMerge(ctx, incoming); err != nil {
				_ = closeMigrationStage(incoming)
				_ = closeMigrationStage(combined)
				return fmt.Errorf("merge NamedGraphRevision %s: %w", entry.hash, err)
			}
			incoming = combined
		}
		progress(index+1, len(entries))
	}
	for level := len(pending) - 1; level >= 0; level-- {
		if pending[level] == nil {
			continue
		}
		if _, err := target.MoveAndMerge(ctx, pending[level]); err != nil {
			return fmt.Errorf("merge Snapshot group: %w", err)
		}
		pending[level] = nil
	}
	return nil
}

func findSnapshotConflicts(
	ctx context.Context,
	entries []legacyNamedGraph,
	progress func(done, total int),
) ([]snapshotConflict, error) {
	byIRI := make(map[sst.IRI][]analyzedNamedGraphRevision)
	var opened []sst.NamedGraph
	defer func() {
		for _, graph := range opened {
			_ = closeMigrationStage(graph.Stage())
		}
	}()
	for index, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		graph, err := readLegacyNamedGraph(entry)
		if err != nil {
			return nil, err
		}
		iri := graph.IRI()
		opened = append(opened, graph)
		byIRI[iri] = append(byIRI[iri], analyzedNamedGraphRevision{entry: entry, graph: graph})
		progress(index+1, len(entries))
	}
	iris := make([]string, 0, len(byIRI))
	for iri, revisions := range byIRI {
		if len(revisions) > 1 {
			iris = append(iris, iri.String())
		}
	}
	sort.Strings(iris)
	conflicts := make([]snapshotConflict, 0, len(iris))
	for _, iriText := range iris {
		conflict := snapshotConflict{NamedGraphIRI: iriText}
		revisions := byIRI[sst.IRI(iriText)]
		for index, revision := range revisions {
			otherIndex := 0
			if index == 0 {
				otherIndex = 1
			}
			comparison, err := compareNamedGraphRevisions(revisions[otherIndex], revision)
			if err != nil {
				return nil, err
			}
			conflict.Revisions = append(conflict.Revisions, snapshotConflictRevision{
				Hash: revision.entry.hash.String(), Sources: revision.entry.sources,
				CreatedBy: revision.entry.createdBy, Comparison: comparison,
			})
		}
		conflicts = append(conflicts, conflict)
	}
	return conflicts, nil
}

func compareNamedGraphRevisions(from, to analyzedNamedGraphRevision) (*snapshotRevisionComparison, error) {
	differences, err := from.graph.Diff(to.graph)
	if err != nil {
		return nil, fmt.Errorf("compare NamedGraphRevisions %s and %s: %w", from.entry.hash, to.entry.hash, err)
	}
	comparison := &snapshotRevisionComparison{ComparedTo: from.entry.hash.String()}
	var subject, predicate string
	for _, difference := range differences {
		if difference.Sub != "" {
			subject = difference.Sub
		}
		if difference.Pred != "" {
			predicate = difference.Pred
		}
		change := ""
		switch difference.Flag {
		case sst.TripleAdded:
			comparison.Added++
			change = "added"
		case sst.TripleRemoved:
			comparison.Removed++
			change = "removed"
		case sst.TripleEqual:
			continue
		}
		if len(comparison.Samples) < 12 {
			comparison.Samples = append(comparison.Samples, snapshotTripleDiff{
				Change: change, Subject: subject, Predicate: predicate, Object: difference.Obj,
			})
		}
	}
	return comparison, nil
}

func namedGraphRevisionConflictError(iri sst.IRI, first, second legacyNamedGraph) error {
	var message strings.Builder
	fmt.Fprintf(&message, "cannot create one Repository Snapshot because NamedGraph %s has conflicting revisions", iri)
	fmt.Fprintf(&message, "\nRevision %s is used by:%s", first.hash, formatNamedGraphSources(first.sources))
	fmt.Fprintf(&message, "\nRevision %s is used by:%s", second.hash, formatNamedGraphSources(second.sources))
	message.WriteString("\nA Stage can contain only one revision of a NamedGraph IRI; the selected Branches do not form one compatible Snapshot")
	return errors.New(message.String())
}

func formatNamedGraphSources(sources []namedGraphSource) string {
	if len(sources) == 0 {
		return "\n  - an unknown Dataset"
	}
	var message strings.Builder
	for _, source := range sources {
		iri := source.DatasetIRI
		if iri == "" {
			iri = sst.IRI(source.DatasetID.URN())
		}
		fmt.Fprintf(&message, "\n  - Dataset %s (%s), as its %s", iri, source.DatasetID, source.Relation)
	}
	return message.String()
}

func readLegacyNamedGraph(entry legacyNamedGraph) (graph sst.NamedGraph, returnErr error) {
	graph, legacyErr := readNamedGraph(entry.data, sst.SstReadOld)
	if legacyErr == nil {
		return graph, nil
	}
	graph, currentErr := readNamedGraph(entry.data, sst.ReadLegacySST)
	if currentErr == nil {
		return graph, nil
	}
	return nil, fmt.Errorf(
		"read NamedGraphRevision %s as legacy format (%w) or current format (%w)",
		entry.hash,
		legacyErr,
		currentErr,
	)
}

// Keep only canonical Subject Triples while assembling the Snapshot. Repeatedly
// merging shared vocabulary nodes with large reciprocal indexes is quadratic.
// Moving the completed Snapshot to the destination Stage rebuilds those indexes.
func readLegacySubjectGraph(entry legacyNamedGraph) (sst.NamedGraph, error) {
	graph, legacyErr := readNamedGraphInMode(entry.data, sst.SstReadOld, sst.SubjectTriplexMode)
	if legacyErr == nil {
		return graph, nil
	}
	graph, currentErr := readNamedGraphInMode(entry.data, sst.ReadLegacySST, sst.SubjectTriplexMode)
	if currentErr == nil {
		return graph, nil
	}
	return nil, fmt.Errorf("read Subject Triples of NamedGraphRevision %s as legacy format (%w) or current format (%w)", entry.hash, legacyErr, currentErr)
}

func readNamedGraph(
	data []byte,
	reader func(*bufio.Reader, sst.TriplexMode) (sst.NamedGraph, error),
) (graph sst.NamedGraph, returnErr error) {
	graph, fullErr := readNamedGraphInMode(data, reader, sst.DefaultTriplexMode)
	if fullErr == nil {
		return graph, nil
	}
	// Some legacy dictionaries undercount the slots needed for reciprocal
	// indexes. Read the canonical Subject Triples without those indexes, then
	// rebuild them in a separate Stage before merging into the full Snapshot.
	graph, subjectErr := readNamedGraphInMode(data, reader, sst.SubjectTriplexMode)
	if subjectErr != nil {
		return nil, fmt.Errorf("full Triplexes (%w), Subject Triplexes (%w)", fullErr, subjectErr)
	}
	iri := graph.IRI()
	rebuilt := sst.OpenStage(sst.DefaultTriplexMode)
	if _, err := rebuilt.MoveAndMerge(context.Background(), graph.Stage()); err != nil {
		_ = closeMigrationStage(graph.Stage())
		_ = closeMigrationStage(rebuilt)
		return nil, fmt.Errorf("rebuild reciprocal Triplexes: %w", err)
	}
	return rebuilt.NamedGraph(iri), nil
}

func readNamedGraphInMode(
	data []byte,
	reader func(*bufio.Reader, sst.TriplexMode) (sst.NamedGraph, error),
	mode sst.TriplexMode,
) (graph sst.NamedGraph, returnErr error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			returnErr = fmt.Errorf("%v", recovered)
		}
	}()
	graph, err := reader(bufio.NewReader(bytes.NewReader(data)), mode)
	if err != nil {
		return nil, err
	}
	return graph, nil
}
