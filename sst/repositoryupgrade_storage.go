// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"strings"

	"github.com/google/uuid"
	"go.etcd.io/bbolt"
)

var upgradeCoreBuckets = [][]byte{keyNamedGraphRevisions, keyDatasetRevisions, keyCommits, keyDatasets, []byte("log")}

func normalizeUpgradeSST(data []byte) ([]byte, bool, error) {
	gc := graphReadingContext{migration: &legacySSTReadState{}}
	graph, err := readSstGraph(bufio.NewReader(bytes.NewReader(data)), SubjectTriplexMode, &gc)
	if err != nil {
		return nil, false, err
	}
	defer graph.Stage().Close()
	if !gc.migration.literalSlots {
		return data, false, nil
	}
	var out bytes.Buffer
	if err := graph.SstWrite(&out); err != nil {
		return nil, false, err
	}
	return out.Bytes(), true, nil
}

// upgradePlanTx uses one consistent read snapshot. SST bodies are decoded one at
// a time; neither a Stage containing the whole Repository nor all history is loaded.
func upgradePlanTx(ctx context.Context, tx *bbolt.Tx) (RepositoryUpgradePlan, error) {
	p := RepositoryUpgradePlan{TargetEncoding: "collection-literal-slots-N", Strategy: "history"}
	// Recognize old schemas before applying current integrity rules. Otherwise
	// legitimate historical metadata would hide the supported Snapshot path.
	if err := CheckRepositoryUpgradeHistoryFormat(ctx, tx); err != nil {
		return p, err
	}
	collector := &integrityCollector{maxIssues: 8}
	// NGR validation is performed below while detecting old slots, avoiding a
	// second decode of every SST body during the preflight scan.
	ngr, dsr, commits, datasets := tx.Bucket(keyNamedGraphRevisions), tx.Bucket(keyDatasetRevisions), tx.Bucket(keyCommits), tx.Bucket(keyDatasets)
	present := 0
	for _, b := range []*bbolt.Bucket{ngr, dsr, commits, datasets} {
		if b != nil {
			present++
		}
	}
	if present != 0 && present != 4 {
		return p, wrapError(fmt.Errorf("%w: incomplete Repository core buckets", ErrInvalidRepositoryUpgrade))
	}
	for _, name := range upgradeCoreBuckets {
		b := tx.Bucket(name)
		if b == nil {
			continue
		}
		if err := walkUpgradeBucket(ctx, b, func(k, v []byte) error {
			p.EstimatedRewriteBytes += int64(len(k) + len(v))
			return nil
		}); err != nil {
			return p, err
		}
	}
	if ngr != nil {
		err := ngr.ForEach(func(k, v []byte) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			p.NamedGraphRevisions++
			if len(k) != len(Hash{}) || v == nil || sha256.Sum256(v) != BytesToHash(k) {
				return wrapError(fmt.Errorf("%w: invalid NamedGraphRevision %x", ErrInvalidRepositoryUpgrade, k))
			}
			updated, changed, err := normalizeUpgradeSST(v)
			if err != nil {
				return err
			}
			if changed {
				p.LegacyNamedGraphRevisions++
				p.EstimatedRewriteBytes += int64(len(updated) - len(v))
			}
			return nil
		})
		if err != nil {
			return p, err
		}
	}
	for _, check := range []func() error{
		func() error { return checkDatasetRevisions(ctx, ngr, dsr, collector) },
		func() error { return checkCommits(ctx, dsr, commits, collector) },
		func() error { return checkDatasetReferences(ctx, dsr, commits, datasets, collector) },
		func() error { return checkOrphanRevisions(ctx, ngr, dsr, commits, collector) },
	} {
		if err := check(); err != nil {
			return p, err
		}
	}
	if report := collector.finish(); !report.Valid {
		return p, wrapError(fmt.Errorf("%w: %v", ErrInvalidRepositoryUpgrade, report.Issues))
	} else {
		p.DatasetRevisions, p.Commits, p.Datasets = int64(report.DatasetRevisions), int64(report.Commits), int64(report.Datasets)
	}
	p.NeedsUpgrade = p.LegacyNamedGraphRevisions != 0
	return p, nil
}

func walkUpgradeBucket(ctx context.Context, b *bbolt.Bucket, visit func([]byte, []byte) error) error {
	return b.ForEach(func(k, v []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := visit(k, v); err != nil {
			return err
		}
		if v == nil {
			return walkUpgradeBucket(ctx, b.Bucket(k), visit)
		}
		return nil
	})
}

func upgradeMapBucket(kind string) []byte { return []byte("map_" + kind) }

func upgradeMapped(tx *bbolt.Tx, kind string, old Hash) (Hash, error) {
	if old == emptyHash {
		return old, nil
	}
	b := tx.Bucket(upgradeMapBucket(kind))
	if b != nil {
		if mapped := b.Get(old[:]); len(mapped) == len(Hash{}) {
			return BytesToHash(mapped), nil
		}
	}
	return zeroHash, wrapError(fmt.Errorf("%w: missing %s mapping for %s", ErrInvalidRepositoryUpgrade, kind, old))
}

// prepareUpgrade creates an on-disk work database, not a replacement Repository.
// The live database remains untouched until publishUpgrade's single transaction.
func prepareUpgrade(ctx context.Context, source, work *bbolt.DB, progress func(int64)) (uint64, error) {
	var sourceID uint64
	err := source.View(func(src *bbolt.Tx) error {
		sourceID = uint64(src.ID())
		for _, name := range upgradeCoreBuckets {
			if err := work.Update(func(dst *bbolt.Tx) error {
				if src.Bucket(name) == nil {
					return nil
				}
				_, err := dst.CreateBucket(name)
				return err
			}); err != nil {
				return err
			}
		}
		if err := work.Update(func(dst *bbolt.Tx) error {
			for _, kind := range []string{"ngr", "dsr", "c"} {
				if _, err := dst.CreateBucket(upgradeMapBucket(kind)); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
		processed := int64(0)
		if b := src.Bucket(keyNamedGraphRevisions); b != nil {
			if err := b.ForEach(func(k, v []byte) error {
				if err := ctx.Err(); err != nil {
					return err
				}
				data, _, err := normalizeUpgradeSST(v)
				if err != nil {
					return err
				}
				h := sha256.Sum256(data)
				if err := work.Update(func(dst *bbolt.Tx) error {
					if err := dst.Bucket(keyNamedGraphRevisions).Put(h[:], data); err != nil {
						return err
					}
					return dst.Bucket(upgradeMapBucket("ngr")).Put(k, h[:])
				}); err != nil {
					return err
				}
				processed++
				progress(processed)
				return nil
			}); err != nil {
				return err
			}
		}
		return work.Update(func(dst *bbolt.Tx) error {
			builder := upgradeHistoryBuilder{ctx: ctx, src: src, dst: dst, active: make(map[string]bool), progress: func() { processed++; progress(processed) }}
			for _, kind := range []string{"dsr", "c"} {
				if b := src.Bucket([]byte(kind)); b != nil {
					if err := b.ForEach(func(k, _ []byte) error { _, err := builder.revision(kind, BytesToHash(k)); return err }); err != nil {
						return err
					}
				}
			}
			if b := src.Bucket(keyDatasets); b != nil {
				if err := copyUpgradeBucket(ctx, b, dst.Bucket(keyDatasets), func(k, v []byte) ([]byte, []byte, error) {
					if v == nil || len(k) == 1 && k[0] == dsIRIPrefix {
						return k, v, nil
					}
					if len(k) == 0 || len(v) != len(Hash{}) {
						return nil, nil, wrapError(fmt.Errorf("%w: invalid Dataset reference", ErrInvalidRepositoryUpgrade))
					}
					mapped, err := upgradeMapped(dst, "c", BytesToHash(v))
					if k[0] == byte(refUnnamedCommitPrefix) {
						k = bytesToRefKey(mapped[:], refUnnamedCommitPrefix)
					}
					return k, mapped[:], err
				}); err != nil {
					return err
				}
			}
			if b := src.Bucket([]byte("log")); b != nil {
				return copyUpgradeBucket(ctx, b, dst.Bucket([]byte("log")), func(k, v []byte) ([]byte, []byte, error) {
					if len(v) != 0 && (bytes.Equal(k, []byte("commit_id")) || bytes.Equal(k, []byte("ds_revision")) || strings.HasPrefix(string(k), "ds_revision_")) {
						old, err := StringToHash(string(v))
						if err != nil {
							return nil, nil, err
						}
						kind := "c"
						if bytes.Equal(k, []byte("ds_revision")) || strings.HasPrefix(string(k), "ds_revision_") {
							kind = "dsr"
						}
						mapped, err := upgradeMapped(dst, kind, old)
						return k, []byte(mapped.String()), err
					}
					return k, v, nil
				})
			}
			return nil
		})
	})
	return sourceID, err
}

type upgradeHistoryBuilder struct {
	ctx      context.Context
	src, dst *bbolt.Tx
	active   map[string]bool
	progress func()
}

func (b *upgradeHistoryBuilder) revision(kind string, old Hash) (Hash, error) {
	if err := b.ctx.Err(); err != nil {
		return zeroHash, err
	}
	mappings := b.dst.Bucket(upgradeMapBucket(kind))
	if value := mappings.Get(old[:]); value != nil {
		return BytesToHash(value), nil
	}
	activeKey := kind + string(old[:])
	if b.active[activeKey] {
		return zeroHash, wrapError(fmt.Errorf("%w: cyclic %s dependency at %s", ErrInvalidRepositoryUpgrade, kind, old))
	}
	b.active[activeKey] = true
	defer delete(b.active, activeKey)
	parent := b.src.Bucket([]byte(kind))
	if parent == nil || parent.Bucket(old[:]) == nil {
		return zeroHash, wrapError(fmt.Errorf("%w: missing %s %s", ErrInvalidRepositoryUpgrade, kind, old))
	}
	entries := make(map[string][]byte)
	var datasets []commitHashDataset
	var contexts []commitHashContext
	var defaultNGR Hash
	flat := make(map[uuid.UUID]Hash)
	err := parent.Bucket(old[:]).ForEach(func(k, v []byte) error {
		if v == nil {
			return wrapError(fmt.Errorf("%w: nested history bucket", ErrInvalidRepositoryUpgrade))
		}
		value := bytes.Clone(v)
		if kind == "dsr" {
			dependency := "ngr"
			if len(k) == 17 && k[0] == dsPrefix {
				dependency = "dsr"
			}
			var h Hash
			var err error
			if dependency == "dsr" {
				h, err = b.revision("dsr", BytesToHash(v))
			} else {
				h, err = upgradeMapped(b.dst, "ngr", BytesToHash(v))
			}
			if err != nil {
				return err
			}
			value = bytes.Clone(h[:])
			if len(k) == 1 {
				defaultNGR = h
			} else if k[0] == ngPrefix {
				flat[uuid.UUID(k[1:])] = h
			}
		} else if len(k) == 17 {
			var ds commitHashDataset
			var imported commitHashContext
			ds.id, imported.id = uuid.UUID(k[1:]), uuid.UUID(k[1:])
			for offset := 0; offset < len(v); offset += len(Hash{}) {
				var h Hash
				var err error
				if k[0] == commitDsPrefix && offset == 0 {
					h, err = b.revision("dsr", BytesToHash(v[:32]))
					ds.revision = h
				} else {
					h, err = b.revision("c", BytesToHash(v[offset:offset+32]))
					if k[0] == commitDsPrefix {
						ds.parents = append(ds.parents, h)
					} else {
						imported.commits = append(imported.commits, h)
					}
				}
				if err != nil {
					return err
				}
				copy(value[offset:], h[:])
			}
			if k[0] == commitDsPrefix {
				datasets = append(datasets, ds)
			} else {
				contexts = append(contexts, imported)
			}
		}
		entries[string(k)] = value
		return nil
	})
	if err != nil {
		return zeroHash, err
	}
	var updated Hash
	if kind == "dsr" {
		updated = computeDatasetRevisionHash(defaultNGR, flat)
	} else {
		author := entries[string(commitKeyAuthor)]
		updated = computeCommitHash(datasets, contexts, string(author[:len(author)-8]), int64(binary.BigEndian.Uint64(author[len(author)-8:])), string(entries[string(commitKeyMessage)]))
		// Mapping can change lexical Hash order. Persist the same canonical
		// parent/context order that computeCommitHash has just sorted.
		for _, dataset := range datasets {
			value := bytes.Clone(dataset.revision[:])
			for _, parent := range dataset.parents {
				value = append(value, parent[:]...)
			}
			entries[string(iDToPrefixedKey(dataset.id, commitDsPrefix))] = value
		}
		for _, imported := range contexts {
			var value []byte
			for _, commit := range imported.commits {
				value = append(value, commit[:]...)
			}
			entries[string(iDToPrefixedKey(imported.id, commitImportedNGPrefix))] = value
		}
	}
	out, err := b.dst.Bucket([]byte(kind)).CreateBucketIfNotExists(updated[:])
	if err != nil {
		return zeroHash, err
	}
	for k, v := range entries {
		if previous := out.Get([]byte(k)); previous != nil && !bytes.Equal(previous, v) {
			return zeroHash, wrapError(fmt.Errorf("%w: conflicting normalized %s %s", ErrInvalidRepositoryUpgrade, kind, updated))
		}
		if err := out.Put([]byte(k), v); err != nil {
			return zeroHash, err
		}
	}
	if err := mappings.Put(old[:], updated[:]); err != nil {
		return zeroHash, err
	}
	b.progress()
	return updated, nil
}

func copyUpgradeBucket(ctx context.Context, from, to *bbolt.Bucket, transform func([]byte, []byte) ([]byte, []byte, error)) error {
	if err := to.SetSequence(from.Sequence()); err != nil {
		return err
	}
	return from.ForEach(func(k, v []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		key, value := k, v
		if transform != nil {
			var err error
			key, value, err = transform(k, v)
			if err != nil {
				return err
			}
		}
		if v != nil {
			return to.Put(key, value)
		}
		child, err := to.CreateBucketIfNotExists(key)
		if err != nil {
			return err
		}
		return copyUpgradeBucket(ctx, from.Bucket(k), child, transform)
	})
}

// publishUpgrade writes new objects and references before removing obsolete keys.
// The target key sets, not the old/new maps, decide deletions: several old
// revisions can normalize to one Hash that must remain alive.
func publishUpgrade(ctx context.Context, live, work *bbolt.Tx, checkpoint func(string) error) error {
	for _, name := range upgradeCoreBuckets {
		prepared := work.Bucket(name)
		if prepared == nil {
			continue
		}
		destination, err := live.CreateBucketIfNotExists(name)
		if err != nil {
			return err
		}
		// Rebuild entries under retained keys too (e.g. unnamed refs). All
		// removals are still private to this transaction until commit.
		if err := prepared.ForEach(func(k, v []byte) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if v != nil {
				return destination.Put(k, v)
			}
			out, err := destination.CreateBucketIfNotExists(k)
			if err != nil {
				return err
			}
			if err := copyUpgradeBucket(ctx, prepared.Bucket(k), out, nil); err != nil {
				return err
			}
			var obsolete [][]byte
			if err := out.ForEach(func(subKey, _ []byte) error {
				if prepared.Bucket(k).Get(subKey) == nil {
					obsolete = append(obsolete, bytes.Clone(subKey))
				}
				return nil
			}); err != nil {
				return err
			}
			for _, key := range obsolete {
				if err := out.Delete(key); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
		if err := destination.SetSequence(prepared.Sequence()); err != nil {
			return err
		}
		if err := checkpoint("written-" + string(name)); err != nil {
			return err
		}
	}
	for _, name := range upgradeCoreBuckets {
		destination, prepared := live.Bucket(name), work.Bucket(name)
		if destination == nil || prepared == nil {
			continue
		}
		var obsolete [][]byte
		if err := destination.ForEach(func(k, v []byte) error {
			if prepared.Get(k) == nil && prepared.Bucket(k) == nil {
				obsolete = append(obsolete, bytes.Clone(k))
			}
			return nil
		}); err != nil {
			return err
		}
		for _, key := range obsolete {
			var err error
			if destination.Bucket(key) != nil {
				err = destination.DeleteBucket(key)
			} else {
				err = destination.Delete(key)
			}
			if err != nil {
				return err
			}
		}
	}
	if err := checkpoint("references-updated"); err != nil {
		return err
	}
	collector := &integrityCollector{maxIssues: 8}
	if err := checkSSTBuckets(ctx, live, collector); err != nil {
		return err
	}
	if report := collector.finish(); !report.Valid {
		return wrapError(fmt.Errorf("%w: migrated data failed validation: %v", ErrInvalidRepositoryUpgrade, report.Issues))
	}
	return checkpoint("before-commit")
}

// Reject Stages holding superseded identities, including requests from remote
// clients. They must Checkout again rather than silently losing their ancestry.
func (r *localFullRepository) checkUpgradeStage(stage *stage) error {
	return r.upgradeStore(false, func(tx *bbolt.Tx) error {
		ledger := tx.Bucket(upgradeJobsBucket)
		if ledger == nil {
			return nil
		}
		// Resolve the three ledgers once, even for Stages with many imports.
		retired := [3]*bbolt.Bucket{ledger.Bucket([]byte("retired_ngr")), ledger.Bucket([]byte("retired_dsr")), ledger.Bucket([]byte("retired_c"))}
		for _, graph := range stage.localGraphs {
			for i, hashes := range [3][]Hash{graph.checkedOutNGRevisions, graph.checkedOutDSRevisions, graph.checkedOutCommits} {
				b := retired[i]
				if b == nil {
					continue
				}
				for _, h := range hashes {
					if b.Get(h[:]) != nil {
						return wrapError(ErrStageExpired)
					}
				}
			}
		}
		return nil
	})
}

func writeUpgradeMappings(work *bbolt.DB, output io.Writer) error {
	return work.View(func(tx *bbolt.Tx) error {
		key, _ := tx.Bucket(upgradeMapBucket("c")).Cursor().First()
		scoped := len(key) == len(Hash{})+len(uuid.UUID{})
		for _, kind := range []string{"ngr", "dsr", "c"} {
			if err := tx.Bucket(upgradeMapBucket(kind)).ForEach(func(k, v []byte) error {
				if scoped {
					dataset := ""
					if kind == "c" {
						dataset = uuid.UUID(k[len(Hash{}):]).String()
					}
					_, err := fmt.Fprintf(output, "%s,%s,%s,%s\n", kind, BytesToHash(k[:len(Hash{})]), BytesToHash(v), dataset)
					return err
				}
				_, err := fmt.Fprintf(output, "%s,%s,%s\n", kind, BytesToHash(k), BytesToHash(v))
				return err
			}); err != nil {
				return err
			}
		}
		return nil
	})
}
