// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"

	"github.com/google/uuid"
	"go.etcd.io/bbolt"
)

// RepositorySnapshotConflict describes choices returned by older servers.
// Current Snapshot migration preserves each Dataset's revisions independently.
type RepositorySnapshotConflict struct {
	NamedGraphIRI string                       `json:"named_graph_iri"`
	Revisions     []RepositorySnapshotRevision `json:"revisions"`
}

// RepositorySnapshotRevision identifies a candidate and its referencing Dataset tips.
type RepositorySnapshotRevision struct {
	Hash    string                     `json:"hash"`
	Sources []RepositorySnapshotSource `json:"sources"`
}

// RepositorySnapshotSource explains which Dataset Branch requires a candidate revision.
type RepositorySnapshotSource struct {
	DatasetIRI string `json:"dataset_iri"`
	CommitHash string `json:"commit_hash"`
	Relation   string `json:"relation"`
}

type snapshotUpgradeGraph struct {
	hash    Hash
	id      uuid.UUID
	iri     IRI
	data    []byte // Owned by the source read transaction, which stays open during preparation.
	imports []uuid.UUID
}

type snapshotUpgradeTip struct {
	id       uuid.UUID
	commit   Hash
	revision Hash
	graphs   []int // Indexes into snapshotUpgradeData.graphs, scoped to this DatasetRevision.
}

type snapshotUpgradeData struct {
	graphs []snapshotUpgradeGraph
	tips   []snapshotUpgradeTip
	plan   RepositoryUpgradePlan
}

func planUpgradeWithSnapshotTx(ctx context.Context, tx *bbolt.Tx, options RepositoryUpgradeOptions) (RepositoryUpgradePlan, error) {
	plan, err := upgradePlanTx(ctx, tx)
	if !errors.Is(err, ErrRepositoryUpgradeHistoryUnsupported) || !options.AllowSnapshot {
		return plan, err
	}
	snapshot, err := readSnapshotUpgradeTx(ctx, tx, options.SnapshotBranch)
	return snapshot.plan, err
}

// Only a recognized unsupported schema selects this path. Errors reading its
// current data still abort; Snapshot is never an integrity-repair fallback.
func readSnapshotUpgradeTx(ctx context.Context, tx *bbolt.Tx, branch string) (snapshotUpgradeData, error) {
	if branch == "" {
		branch = DefaultBranch
	}
	result := snapshotUpgradeData{plan: RepositoryUpgradePlan{
		TargetEncoding: "collection-literal-slots-N", Strategy: "snapshot", NeedsUpgrade: true,
		SnapshotBranch: branch,
		SnapshotLosses: []string{"Commit history", "other Branches", "Repository Logs", "search indexes"},
	}}
	datasets, commits, revisions, graphs := tx.Bucket(keyDatasets), tx.Bucket(keyCommits), tx.Bucket(keyDatasetRevisions), tx.Bucket(keyNamedGraphRevisions)
	if datasets == nil || commits == nil || revisions == nil || graphs == nil {
		return result, wrapError(fmt.Errorf("%w: incomplete Snapshot core buckets", ErrInvalidRepositoryUpgrade))
	}
	seen := make(map[Hash]int)
	datasetRevisions := make(map[Hash]struct{})
	fingerprint := sha256.New()
	// Old global-merge plans must not authorize the new per-Dataset operation.
	_, _ = fingerprint.Write([]byte("sst-per-dataset-snapshot-v1\x00"))
	_, _ = fingerprint.Write([]byte(branch))
	err := datasets.ForEach(func(key, value []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		id, err := uuid.FromBytes(key)
		if err != nil || value != nil {
			return wrapError(fmt.Errorf("%w: invalid Dataset in Snapshot", ErrInvalidRepositoryUpgrade))
		}
		dataset := datasets.Bucket(key)
		tip := dataset.Get(append([]byte{byte(refBranchPrefix)}, []byte(branch)...))
		if tip == nil {
			return nil
		}
		if len(tip) != len(Hash{}) || commits.Bucket(tip) == nil {
			return wrapError(fmt.Errorf("%w: missing Snapshot Commit for %s", ErrInvalidRepositoryUpgrade, id))
		}
		entry := commits.Bucket(tip).Get(iDToPrefixedKey(id, commitDsPrefix))
		if len(entry) < len(Hash{}) || revisions.Bucket(entry[:len(Hash{})]) == nil {
			return wrapError(fmt.Errorf("%w: missing Snapshot DatasetRevision for %s", ErrInvalidRepositoryUpgrade, id))
		}
		revision := revisions.Bucket(entry[:len(Hash{})])
		defaultHash := revision.Get([]byte{dsPrefix})
		if len(defaultHash) != len(Hash{}) {
			return wrapError(fmt.Errorf("%w: invalid Snapshot default NamedGraphRevision for %s", ErrInvalidRepositoryUpgrade, id))
		}
		_, _ = fingerprint.Write(key)
		_, _ = fingerprint.Write(tip)
		_, _ = fingerprint.Write(entry[:len(Hash{})])
		// Old Branch tips may point to deletion Commits. HashNil is a tombstone,
		// not an SST body; exclude that Dataset but keep it in the plan fingerprint.
		if BytesToHash(defaultHash).IsNil() {
			return nil
		}
		result.tips = append(result.tips, snapshotUpgradeTip{id: id, commit: BytesToHash(tip), revision: BytesToHash(entry[:len(Hash{})])})
		selected := &result.tips[len(result.tips)-1]
		members := make(map[uuid.UUID]int)
		iri := getDatasetIRI(dataset, id)
		if err := revision.ForEach(func(key, hash []byte) error {
			isDefault := len(key) == 1 && key[0] == dsPrefix
			isGraph := len(key) == len(uuid.UUID{})+1 && key[0] == ngPrefix
			if !isDefault && !isGraph {
				return nil
			}
			if len(hash) != len(Hash{}) {
				return wrapError(fmt.Errorf("%w: invalid Snapshot NamedGraphRevision reference", ErrInvalidRepositoryUpgrade))
			}
			_, _ = fingerprint.Write(key)
			_, _ = fingerprint.Write(hash)
			h := BytesToHash(hash)
			// Skip deleted import entries by revision, so an older real revision
			// still imported by another live Dataset remains part of its Snapshot.
			if h.IsNil() {
				return nil
			}
			graphID := id
			if !isDefault {
				graphID = uuid.UUID(key[1:])
			}
			add := func(index int) error {
				graph := result.graphs[index]
				if graph.id != graphID {
					return wrapError(fmt.Errorf("%w: Snapshot NamedGraph identity does not match %s", ErrInvalidRepositoryUpgrade, graphID))
				}
				if isDefault && graph.iri.String() != iri {
					return wrapError(fmt.Errorf("%w: Snapshot default NamedGraph does not match Dataset %s", ErrInvalidRepositoryUpgrade, iri))
				}
				if previous, exists := members[graphID]; exists {
					if previous != index {
						return wrapError(fmt.Errorf("%w: Dataset %s contains different revisions of NamedGraph %s", ErrInvalidRepositoryUpgrade, id, graphID))
					}
					return nil
				}
				members[graphID] = index
				selected.graphs = append(selected.graphs, index)
				return nil
			}
			if index, exists := seen[h]; exists {
				return add(index)
			}
			data := graphs.Get(hash)
			if data == nil {
				return wrapError(fmt.Errorf("%w: missing Snapshot NamedGraphRevision %s", ErrInvalidRepositoryUpgrade, h))
			}
			if sha256.Sum256(data) != h {
				return wrapError(fmt.Errorf("%w: Snapshot NamedGraphRevision %s has a mismatched content Hash", ErrInvalidRepositoryUpgrade, h))
			}
			graph, err := readUpgradeSnapshotGraph(data)
			if err != nil {
				return err
			}
			graphIRI := graph.IRI()
			var imports []uuid.UUID
			for _, imported := range graph.DirectImports() {
				imports = append(imports, imported.ID())
			}
			decodedID := graph.ID()
			graph.Stage().Close()
			seen[h] = len(result.graphs)
			result.graphs = append(result.graphs, snapshotUpgradeGraph{hash: h, id: decodedID, iri: graphIRI, data: data, imports: imports})
			result.plan.EstimatedRewriteBytes += int64(len(data) + len(hash))
			_, _ = fingerprint.Write(hash)
			return add(seen[h])
		}); err != nil {
			return err
		}
		// A conflict across Datasets is valid. A missing or extra dependency
		// inside one Dataset is not: never replace it with another Branch tip.
		return validateSnapshotMembers(ctx, id, members, result.graphs, datasetRevisions)
	})
	if err != nil {
		return result, err
	}
	if len(result.tips) == 0 || len(result.graphs) == 0 {
		return result, wrapError(fmt.Errorf("%w: no readable Datasets on Snapshot Branch %q", ErrInvalidRepositoryUpgrade, branch))
	}
	result.plan.Datasets, result.plan.DatasetRevisions = int64(len(result.tips)), int64(len(datasetRevisions))
	result.plan.Commits = int64(len(result.tips))
	result.plan.NamedGraphRevisions = int64(len(result.graphs))
	result.plan.SnapshotPlanHash = BytesToHash(fingerprint.Sum(nil)).String()
	return result, nil
}

func validateSnapshotUpgradeChoice(plan RepositoryUpgradePlan, options RepositoryUpgradeOptions) error {
	if !options.AllowSnapshot || options.SnapshotPlanHash == "" || options.SnapshotPlanHash != plan.SnapshotPlanHash {
		return wrapError(fmt.Errorf("%w: Snapshot activation requires explicit consent and the current Snapshot plan Hash; run PlanUpgrade again", ErrInvalidRepositoryUpgrade))
	}
	if len(options.SnapshotRevisions) != 0 {
		return wrapError(fmt.Errorf("%w: Snapshot revision overrides are no longer supported; each Dataset retains its own revisions", ErrInvalidRepositoryUpgrade))
	}
	return nil
}

func validateSnapshotMembers(ctx context.Context, root uuid.UUID, members map[uuid.UUID]int, graphs []snapshotUpgradeGraph, revisions map[Hash]struct{}) error {
	visited := make(map[uuid.UUID]byte)
	closures := make(map[uuid.UUID]map[uuid.UUID]Hash)
	var visit func(uuid.UUID) error
	visit = func(id uuid.UUID) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if visited[id] == 1 {
			return wrapError(fmt.Errorf("%w: Dataset %s has cyclic imports", ErrInvalidRepositoryUpgrade, root))
		}
		if visited[id] == 2 {
			return nil
		}
		index, exists := members[id]
		if !exists {
			return wrapError(fmt.Errorf("%w: Dataset %s is missing imported NamedGraph %s", ErrInvalidRepositoryUpgrade, root, id))
		}
		visited[id] = 1
		flat := make(map[uuid.UUID]Hash)
		for _, imported := range graphs[index].imports {
			if err := visit(imported); err != nil {
				return err
			}
			flat[imported] = graphs[members[imported]].hash
			for dependency, hash := range closures[imported] {
				flat[dependency] = hash
			}
		}
		closures[id] = flat
		revisions[computeDatasetRevisionHash(graphs[index].hash, flat)] = struct{}{}
		visited[id] = 2
		return nil
	}
	if err := visit(root); err != nil {
		return err
	}
	if len(visited) != len(members) {
		return wrapError(fmt.Errorf("%w: Dataset %s has NamedGraphs outside its import closure", ErrInvalidRepositoryUpgrade, root))
	}
	return nil
}

func readUpgradeSnapshotGraph(data []byte) (NamedGraph, error) {
	graph, oldErr := readUpgradeSnapshotEncoding(data, true)
	if oldErr == nil {
		return graph, nil
	}
	graph, err := readUpgradeSnapshotEncoding(data, false)
	if err == nil {
		return graph, nil
	}
	return nil, wrapError(fmt.Errorf("%w: Snapshot SST cannot be decoded (legacy: %w; current: %w)", ErrInvalidRepositoryUpgrade, oldErr, err))
}

// Subject-only decoding accepts old dictionaries that under-allocated reverse
// indexes. The destination rebuilds those indexes once after merging all graphs.
func readUpgradeSnapshotEncoding(data []byte, old bool) (graph NamedGraph, err error) {
	st := OpenStage(SubjectTriplexMode)
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("Snapshot SST decoding: %v", p)
		}
		if err != nil {
			st.Close()
			graph = nil
		}
	}()
	r := bufio.NewReader(bytes.NewReader(data))
	iri, err := sstReadGraphURI(r)
	if err != nil {
		return nil, err
	}
	graph = st.CreateNamedGraph(IRI(iri))
	gc := graphReadingContext{migration: &legacySSTReadState{}}
	if err = readHeader(r, st, graph, &gc); err != nil {
		return nil, err
	}
	if err = readDictionary(r, graph, &gc); err != nil {
		return nil, err
	}
	if old {
		err = readContentOld(r, &gc)
	} else {
		err = readContent(r, &gc)
	}
	if err != nil {
		return nil, err
	}
	if _, err := r.ReadByte(); !errors.Is(err, io.EOF) {
		return nil, ErrEOFExpected
	}
	return graph, nil
}

func prepareSnapshotUpgrade(ctx context.Context, source, work *bbolt.DB, path string, plan RepositoryUpgradePlan, options RepositoryUpgradeOptions, progress func(int64)) (uint64, error) {
	var sourceID uint64
	err := source.View(func(tx *bbolt.Tx) (returnErr error) {
		sourceID = uint64(tx.ID())
		data, err := readSnapshotUpgradeTx(ctx, tx, plan.SnapshotBranch)
		if err != nil {
			return err
		}
		if err := validateSnapshotUpgradeChoice(data.plan, options); err != nil {
			return err
		}
		fresh, err := CreateLocalRepository(path, "repository-upgrade@localhost", "Repository Snapshot Upgrade", true)
		if err != nil {
			return err
		}
		defer func() {
			if closeErr := fresh.Close(); returnErr == nil {
				returnErr = closeErr
			}
		}()
		commits := make(map[uuid.UUID]Hash, len(data.tips))
		mapped := make(map[Hash]Hash, len(data.graphs))
		for i, tip := range data.tips {
			commit, revisions, err := commitSnapshotDataset(ctx, fresh, data, tip)
			if err != nil {
				return err
			}
			commits[tip.id] = commit
			for old, updated := range revisions {
				if previous, exists := mapped[old]; exists && previous != updated {
					return wrapError(fmt.Errorf("%w: inconsistent normalized Snapshot revision %s", ErrInvalidRepositoryUpgrade, old))
				}
				mapped[old] = updated
			}
			progress(int64(len(mapped) + 2*(i+1)))
		}
		// Imported Datasets also participate in each Commit. Publish Branch tips
		// only after every independent Snapshot exists, so imports never overwrite
		// the selected state of another Dataset.
		local := fresh.(*localFullRepository)
		if err := local.db.Update(func(dst *bbolt.Tx) error {
			for _, tip := range data.tips {
				b := dst.Bucket(keyDatasets).Bucket(tip.id[:])
				commit := commits[tip.id]
				if err := setBranchCommitRef(b, plan.SnapshotBranch, commit[:]); err != nil {
					return err
				}
				if err := b.Delete(bytesToRefKey(commit[:], refUnnamedCommitPrefix)); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
		if err := verifyPreparedSnapshot(ctx, local, plan.SnapshotBranch, data, commits, mapped); err != nil {
			return err
		}
		return local.db.View(func(prepared *bbolt.Tx) error {
			return work.Update(func(dst *bbolt.Tx) error {
				var size int64
				for _, name := range upgradeCoreBuckets {
					out, err := dst.CreateBucket(name)
					if err != nil {
						return err
					}
					if from := prepared.Bucket(name); from != nil {
						if err := walkUpgradeBucket(ctx, from, func(k, v []byte) error { size += int64(len(k) + len(v)); return nil }); err != nil {
							return err
						}
						if err := copyUpgradeBucket(ctx, from, out, nil); err != nil {
							return err
						}
					}
				}
				if size > options.MaxRewriteBytes {
					return wrapError(ErrRepositoryUpgradeLimit)
				}
				for _, kind := range []string{"ngr", "dsr", "c"} {
					if _, err := dst.CreateBucket(upgradeMapBucket(kind)); err != nil {
						return err
					}
				}
				for old, updated := range mapped {
					if err := dst.Bucket(upgradeMapBucket("ngr")).Put(old[:], updated[:]); err != nil {
						return err
					}
				}
				for _, tip := range data.tips {
					commit := commits[tip.id]
					// One source Commit may split into several Dataset Snapshots.
					// Scope its mapping by Dataset instead of silently overwriting it.
					key := append(bytes.Clone(tip.commit[:]), tip.id[:]...)
					if err := dst.Bucket(upgradeMapBucket("c")).Put(key, commit[:]); err != nil {
						return err
					}
					value := prepared.Bucket(keyCommits).Bucket(commit[:]).Get(iDToPrefixedKey(tip.id, commitDsPrefix))
					if err := dst.Bucket(upgradeMapBucket("dsr")).Put(tip.revision[:], value[:len(Hash{})]); err != nil {
						return err
					}
				}
				return nil
			})
		})
	})
	return sourceID, err
}

func commitSnapshotDataset(ctx context.Context, repo Repository, data snapshotUpgradeData, tip snapshotUpgradeTip) (Hash, map[Hash]Hash, error) {
	subjects := OpenStage(SubjectTriplexMode)
	defer subjects.Close()
	var pending []Stage
	defer func() {
		for _, partial := range pending {
			if partial != nil {
				partial.Close()
			}
		}
	}()
	for _, index := range tip.graphs {
		if err := ctx.Err(); err != nil {
			return zeroHash, nil, err
		}
		graph, err := readUpgradeSnapshotGraph(data.graphs[index].data)
		if err != nil {
			return zeroHash, nil, err
		}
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
				combined.Close()
				incoming.Close()
				return zeroHash, nil, err
			}
			incoming = combined
		}
	}
	for level, partial := range pending {
		if partial != nil {
			if _, err := subjects.MoveAndMerge(ctx, partial); err != nil {
				return zeroHash, nil, err
			}
			pending[level] = nil
		}
	}
	stage := repo.OpenStage(DefaultTriplexMode)
	defer stage.Close()
	if _, err := stage.MoveAndMerge(ctx, subjects); err != nil {
		return zeroHash, nil, err
	}
	// An unnamed, parentless Commit records this exact dependency context.
	// No current Branch from another Snapshot is used as a parent or import.
	commit, _, err := stage.Commit(ctx, "Activate migrated Dataset Snapshot", "")
	if err != nil {
		return zeroHash, nil, err
	}
	mapped := make(map[Hash]Hash, len(tip.graphs))
	for _, index := range tip.graphs {
		entry := data.graphs[index]
		graph := stage.NamedGraph(entry.iri)
		if graph == nil {
			return zeroHash, nil, wrapError(fmt.Errorf("%w: missing prepared Snapshot NamedGraph %s", ErrInvalidRepositoryUpgrade, entry.iri))
		}
		mapped[entry.hash] = graph.(*namedGraph).currentNGRevision()
	}
	return commit, mapped, nil
}

func verifyPreparedSnapshot(ctx context.Context, repo *localFullRepository, branch string, data snapshotUpgradeData, commits map[uuid.UUID]Hash, mapped map[Hash]Hash) error {
	report, err := repo.CheckIntegrity(ctx, RepositoryIntegrityOptions{Level: RepositoryIntegrityCore, MaxIssues: 8})
	if err != nil {
		return err
	}
	if !report.Valid {
		return wrapError(fmt.Errorf("%w: prepared Snapshot: %v", ErrInvalidRepositoryUpgrade, report.Issues))
	}
	for _, tip := range data.tips {
		dataset, err := repo.datasetByID(ctx, tip.id)
		if err != nil {
			return err
		}
		refs, err := dataset.Branches(ctx)
		if err != nil {
			return err
		}
		if refs[branch] != commits[tip.id] {
			return wrapError(ErrInvalidRepositoryUpgrade)
		}
		stage, err := dataset.CheckoutBranch(ctx, branch, DefaultTriplexMode)
		if err != nil {
			return err
		}
		valid := len(stage.NamedGraphs()) == len(tip.graphs)
		for _, index := range tip.graphs {
			entry := data.graphs[index]
			graph := stage.NamedGraph(entry.iri)
			valid = valid && graph != nil && graph.(*namedGraph).currentNGRevision() == mapped[entry.hash]
		}
		stage.Close()
		if !valid {
			return wrapError(fmt.Errorf("%w: Dataset %s Snapshot revisions changed", ErrInvalidRepositoryUpgrade, tip.id))
		}
	}
	return nil
}

// Activation keeps the public Repository object, address, and BBolt handle. The
// complete new core is published in one transaction. The external maintenance
// journal confirms publication before business access resumes.
func publishSnapshotUpgrade(ctx context.Context, live, prepared *bbolt.Tx, checkpoint func(string) error) error {
	// The existing Document Vault and document_info stay attached to this same
	// Repository. Only RDF history and logs are replaced by the prepared core.
	for _, name := range append(append([][]byte{}, upgradeCoreBuckets...), keyDatasetLog) {
		if live.Bucket(name) != nil {
			if err := live.DeleteBucket(name); err != nil {
				return err
			}
		}
		if from := prepared.Bucket(name); from != nil {
			out, err := live.CreateBucket(name)
			if err != nil {
				return err
			}
			if err := copyUpgradeBucket(ctx, from, out, nil); err != nil {
				return err
			}
		}
		if err := checkpoint("written-" + string(name)); err != nil {
			return err
		}
	}
	if err := checkpoint("references-updated"); err != nil {
		return err
	}
	collector := &integrityCollector{maxIssues: 8}
	if err := checkSSTBuckets(ctx, live, collector); err != nil {
		return err
	}
	if !collector.finish().Valid {
		return wrapError(ErrInvalidRepositoryUpgrade)
	}
	return checkpoint("before-commit")
}
