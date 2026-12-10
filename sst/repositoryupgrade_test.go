// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/csv"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/mapping"
	"github.com/blevesearch/bleve/v2/search/query"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.etcd.io/bbolt"
)

type upgradeTestHistory struct {
	root, imported, stable uuid.UUID
	stableNGR              Hash
	commits                []Hash
}

// Build old storage independently of prepareUpgrade: explicit revision records
// and the former wire encoding exercise history that cannot be created by the
// current Commit writer. The fixture contains a fork, merge, detached leaf,
// changed import context, unchanged graph, and repeated Collection members.
func createUpgradeTestHistory(t *testing.T, r *localFullRepository) upgradeTestHistory {
	t.Helper()
	f := upgradeTestHistory{
		root:     uuid.MustParse("10000000-0000-4000-8000-000000001624"),
		imported: uuid.MustParse("20000000-0000-4000-8000-000000001624"),
		stable:   uuid.MustParse("30000000-0000-4000-8000-000000001624"),
	}
	encode := func(id uuid.UUID, value int, legacy bool) []byte {
		st := OpenStage(DefaultTriplexMode)
		defer st.Close()
		g := st.CreateNamedGraph(IRI(id.URN()))
		n, p, m := g.CreateIRINode("n"), g.CreateIRINode("p"), g.CreateIRINode("member")
		m.AddStatement(p, m)
		if legacy {
			n.AddStatement(p, g.CreateCollection(m, IntegerOf(int64(value)), String("text"), m, IntegerOf(int64(value))))
			n.AddStatement(g.CreateIRINode("array"), NewLiteralCollection(IntegerOf(1), IntegerOf(2)))
		} else {
			n.AddStatement(p, m)
		}
		if id == f.root {
			g.AddImport(st.CreateNamedGraph(IRI(f.imported.URN())))
			g.AddImport(st.CreateNamedGraph(IRI(f.stable.URN())))
		}
		var out bytes.Buffer
		require.NoError(t, g.SstWrite(&out))
		if legacy {
			return collectionCodecLegacyFixture(t, out.Bytes())
		}
		return out.Bytes()
	}
	rootBytes := [][]byte{encode(f.root, 1, true), encode(f.root, 2, true), encode(f.root, 3, true), encode(f.root, 4, true)}
	importBytes := [][]byte{encode(f.imported, 10, true), encode(f.imported, 20, true)}
	stableBytes := encode(f.stable, 0, false)
	require.NoError(t, r.db.Update(func(tx *bbolt.Tx) error {
		for _, name := range upgradeCoreBuckets {
			if _, err := tx.CreateBucketIfNotExists(name); err != nil {
				return err
			}
		}
		ngr := func(data []byte) Hash {
			h := sha256.Sum256(data)
			require.NoError(t, tx.Bucket(keyNamedGraphRevisions).Put(h[:], data))
			return h
		}
		dsr := func(defaultNGR Hash, direct map[uuid.UUID]Hash, flat map[uuid.UUID]Hash) Hash {
			h := computeDatasetRevisionHash(defaultNGR, flat)
			b, err := tx.Bucket(keyDatasetRevisions).CreateBucketIfNotExists(h[:])
			require.NoError(t, err)
			require.NoError(t, b.Put([]byte{dsPrefix}, defaultNGR[:]))
			for id, rev := range direct {
				require.NoError(t, b.Put(iDToPrefixedKey(id, dsPrefix), rev[:]))
			}
			for id, rev := range flat {
				require.NoError(t, b.Put(iDToPrefixedKey(id, ngPrefix), rev[:]))
			}
			return h
		}
		commit := func(id uuid.UUID, revision Hash, parents []Hash, contexts []commitHashContext, message string) Hash {
			datasets := []commitHashDataset{{id: id, revision: revision, parents: parents}}
			stamp := int64(1700000000 + len(f.commits))
			h := computeCommitHash(datasets, contexts, "mailto:history@example.com", stamp, message)
			b, err := tx.Bucket(keyCommits).CreateBucket(h[:])
			require.NoError(t, err)
			value := append(bytes.Clone(revision[:]), encodeCommitHashes(datasets[0].parents)...)
			require.NoError(t, b.Put(iDToPrefixedKey(id, commitDsPrefix), value))
			for _, ctx := range contexts {
				require.NoError(t, b.Put(iDToPrefixedKey(ctx.id, commitImportedNGPrefix), encodeCommitHashes(ctx.commits)))
			}
			author := append([]byte("mailto:history@example.com"), make([]byte, 8)...)
			binary.BigEndian.PutUint64(author[len(author)-8:], uint64(stamp))
			require.NoError(t, b.Put(commitKeyAuthor, author))
			require.NoError(t, b.Put(commitKeyMessage, []byte(message)))
			f.commits = append(f.commits, h)
			return h
		}
		f.stableNGR = ngr(stableBytes)
		srev := dsr(f.stableNGR, nil, nil)
		scommit := commit(f.stable, srev, nil, nil, "stable")
		i1, i2 := ngr(importBytes[0]), ngr(importBytes[1])
		ir1, ir2 := dsr(i1, nil, nil), dsr(i2, nil, nil)
		ic1 := commit(f.imported, ir1, nil, nil, "import one")
		ic2 := commit(f.imported, ir2, []Hash{ic1}, nil, "import two")
		var rootNGR, rootDSR []Hash
		for _, body := range rootBytes {
			h := ngr(body)
			rootNGR = append(rootNGR, h)
			rootDSR = append(rootDSR, dsr(h, map[uuid.UUID]Hash{f.imported: ir1, f.stable: srev}, map[uuid.UUID]Hash{f.imported: i1, f.stable: f.stableNGR}))
		}
		context1 := func() []commitHashContext {
			return []commitHashContext{{id: f.imported, commits: []Hash{ic1}}, {id: f.stable, commits: []Hash{scommit}}}
		}
		c1 := commit(f.root, rootDSR[0], nil, context1(), "root one")
		c2 := commit(f.root, rootDSR[1], []Hash{c1}, context1(), "root two")
		c3 := commit(f.root, rootDSR[2], []Hash{c1}, context1(), "feature")
		c4 := commit(f.root, rootDSR[3], []Hash{c2, c3}, context1(), "merge")
		r5 := dsr(rootNGR[3], map[uuid.UUID]Hash{f.imported: ir2, f.stable: srev}, map[uuid.UUID]Hash{f.imported: i2, f.stable: f.stableNGR})
		c5 := commit(f.root, r5, []Hash{c4}, []commitHashContext{{id: f.imported, commits: []Hash{ic2}}, {id: f.stable, commits: []Hash{scommit}}}, "new import")
		detached := commit(f.root, rootDSR[1], []Hash{c1}, context1(), "detached")
		for id, refs := range map[uuid.UUID]map[string]Hash{f.root: {DefaultBranch: c5, "feature": c3, "old": c1}, f.imported: {DefaultBranch: ic2}, f.stable: {DefaultBranch: scommit}} {
			b, err := tx.Bucket(keyDatasets).CreateBucket(id[:])
			require.NoError(t, err)
			for branch, h := range refs {
				require.NoError(t, b.Put(bytesToRefKey([]byte(branch), refBranchPrefix), h[:]))
			}
			if id == f.root {
				require.NoError(t, b.Put(bytesToRefKey(detached[:], refUnnamedCommitPrefix), detached[:]))
			}
		}
		return writeRepositoryLogEntry(tx.Bucket([]byte("log")), map[string]string{"type": "set_branch", "commit_id": c1.String(), "ds_revision": rootDSR[0].String(), "ds_revision_0": r5.String()})
	}))
	return f
}

func newUpgradeTestRepository(t *testing.T) (*localFullRepository, upgradeTestHistory) {
	t.Helper()
	repo, err := CreateLocalRepository(filepath.Join(t.TempDir(), "repo"), "test@example.com", "test", true)
	require.NoError(t, err)
	r := repo.(*localFullRepository)
	t.Cleanup(func() { require.NoError(t, r.Close()) })
	return r, createUpgradeTestHistory(t, r)
}

// Simulate a Stage held by a client that decoded old storage before the upgrade.
// Ordinary checkout must reject that storage after removal of automatic decoding.
func checkoutLegacyUpgradeTestStage(t *testing.T, r *localFullRepository, id uuid.UUID) Stage {
	t.Helper()
	view := r.upgradeReadView()
	dataset, err := view.datasetByID(context.Background(), id)
	require.NoError(t, err)
	st, err := dataset.CheckoutBranch(context.Background(), DefaultBranch, DefaultTriplexMode)
	require.NoError(t, err)
	st.(*stage).repo = r
	return st
}

// Migration must be able to rebuild an old-format index if publication rolls back.
func registerUpgradeTestIndex(t *testing.T, r *localFullRepository) {
	t.Helper()
	r.config.deriveInfo = upgradeTestIndex()
	require.NoError(t, r.rebuildUpgradeIndex())
}

func waitUpgradeTest(t *testing.T, repo Repository, id string) RepositoryUpgradeStatus {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		job, err := GetRepositoryUpgradeStatus(context.Background(), repo, id)
		require.NoError(t, err)
		if job.State != "running" {
			return job
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("upgrade did not finish")
	return RepositoryUpgradeStatus{}
}

func startUpgradeTest(t *testing.T, r Repository, options RepositoryUpgradeOptions) RepositoryUpgradeStatus {
	t.Helper()
	job, err := StartRepositoryUpgrade(context.Background(), r, options)
	require.NoError(t, err)
	return waitUpgradeTest(t, r, job.JobID)
}

// Compare every core entry, including bucket boundaries and sequences; exclude
// job reports, which deliberately persist even when the data transaction fails.
func upgradeCoreDigest(t *testing.T, db *bbolt.DB) Hash {
	t.Helper()
	h := sha256.New()
	var walk func(*bbolt.Bucket)
	write := func(data []byte) {
		var size [8]byte
		binary.BigEndian.PutUint64(size[:], uint64(len(data)))
		h.Write(size[:])
		h.Write(data)
	}
	walk = func(b *bbolt.Bucket) {
		var seq [8]byte
		binary.BigEndian.PutUint64(seq[:], b.Sequence())
		write(seq[:])
		require.NoError(t, b.ForEach(func(k, v []byte) error {
			write(k)
			if v == nil {
				write([]byte{0})
				walk(b.Bucket(k))
			} else {
				write([]byte{1})
				write(v)
			}
			return nil
		}))
		write([]byte{2})
	}
	require.NoError(t, db.View(func(tx *bbolt.Tx) error {
		for _, name := range upgradeCoreBuckets {
			write(name)
			if b := tx.Bucket(name); b != nil {
				walk(b)
			}
		}
		return nil
	}))
	return BytesToHash(h.Sum(nil))
}

func TestRepositoryUpgradeHistory(t *testing.T) {
	r, fixture := newUpgradeTestRepository(t)
	ctx := context.Background()
	plan, err := PlanRepositoryUpgrade(ctx, r, RepositoryUpgradeOptions{})
	require.NoError(t, err)
	require.True(t, plan.NeedsUpgrade)
	require.EqualValues(t, 6, plan.LegacyNamedGraphRevisions)
	require.EqualValues(t, 9, plan.Commits)
	ds, err := r.Dataset(ctx, IRI(fixture.root.URN()))
	require.NoError(t, err)
	stale, err := ds.CheckoutBranch(ctx, DefaultBranch, DefaultTriplexMode)
	require.ErrorIs(t, err, ErrInvalidSST)
	if stale != nil {
		stale.Close()
	}
	stale = checkoutLegacyUpgradeTestStage(t, r, fixture.root)
	defer stale.Close()
	docBytes := []byte("preserve this document")
	doc, err := r.DocumentSet(ctx, "text/plain", bufio.NewReader(bytes.NewReader(docBytes)))
	require.NoError(t, err)
	oldDB := r.db
	job := startUpgradeTest(t, r, RepositoryUpgradeOptions{})
	require.Equal(t, "completed", job.State, job.Error)
	require.True(t, job.Committed)
	require.Same(t, oldDB, r.db)
	require.NoFileExists(t, filepath.Join(filepath.Dir(job.BackupPath), "prepared.db"))
	// BBolt 1.3 on Windows rounds mappings up and cannot extend a read-only
	// compact backup. Open a disposable copy; keep the actual backup untouched.
	backupBytes, err := os.ReadFile(job.BackupPath)
	require.NoError(t, err)
	backupCopy := filepath.Join(t.TempDir(), "verify.db")
	require.NoError(t, os.WriteFile(backupCopy, backupBytes, 0o600))
	backup, err := bbolt.Open(backupCopy, 0o600, nil)
	require.NoError(t, err)
	defer backup.Close()
	require.NoError(t, backup.View(func(tx *bbolt.Tx) error {
		p, err := upgradePlanTx(ctx, tx)
		require.NoError(t, err)
		require.EqualValues(t, 6, p.LegacyNamedGraphRevisions)
		return nil
	}))
	csvBytes, err := os.ReadFile(job.HashMappingPath)
	require.NoError(t, err)
	rows, err := csv.NewReader(bytes.NewReader(csvBytes)).ReadAll()
	require.NoError(t, err)
	maps := map[string]map[Hash]Hash{"ngr": {}, "dsr": {}, "c": {}}
	for _, row := range rows {
		old, err := StringToHash(row[1])
		require.NoError(t, err)
		updated, err := StringToHash(row[2])
		require.NoError(t, err)
		maps[row[0]][old] = updated
	}
	require.Len(t, maps["ngr"], 7)
	require.Len(t, maps["c"], 9)
	require.Equal(t, fixture.stableNGR, maps["ngr"][fixture.stableNGR])
	// Check all historical records, not only Branch tips. Exact metadata stays
	// byte-identical; every parent, imported context, and reference follows CSV.
	require.NoError(t, backup.View(func(old *bbolt.Tx) error {
		return r.db.View(func(updated *bbolt.Tx) error {
			for _, kind := range []string{"ngr", "dsr", "c"} {
				for from, to := range maps[kind] {
					if kind == "ngr" {
						a, err := ReadLegacySST(bufio.NewReader(bytes.NewReader(old.Bucket([]byte(kind)).Get(from[:]))), DefaultTriplexMode)
						require.NoError(t, err)
						b, err := SstRead(bufio.NewReader(bytes.NewReader(updated.Bucket([]byte(kind)).Get(to[:]))), DefaultTriplexMode)
						require.NoError(t, err)
						require.Equal(t, collectionNodeSnapshot(a.GetIRINodeByFragment("n")), collectionNodeSnapshot(b.GetIRINodeByFragment("n")))
						a.Stage().Close()
						b.Stage().Close()
						continue
					}
					a, b := old.Bucket([]byte(kind)).Bucket(from[:]), updated.Bucket([]byte(kind)).Bucket(to[:])
					require.NotNil(t, b)
					require.NoError(t, a.ForEach(func(k, v []byte) error {
						actual := b.Get(k)
						if kind == "c" && (bytes.Equal(k, commitKeyAuthor) || bytes.Equal(k, commitKeyMessage)) {
							require.Equal(t, v, actual)
							return nil
						}
						dependency := "c"
						offset := 0
						if kind == "dsr" {
							dependency = "ngr"
							if len(k) == 17 && k[0] == dsPrefix {
								dependency = "dsr"
							}
						} else if k[0] == commitDsPrefix {
							require.Equal(t, maps["dsr"][BytesToHash(v[:32])], BytesToHash(actual[:32]))
							offset = 32
						}
						var expected, got []Hash
						for i := offset; i < len(v); i += 32 {
							expected = append(expected, maps[dependency][BytesToHash(v[i:i+32])])
							got = append(got, BytesToHash(actual[i:i+32]))
						}
						require.ElementsMatch(t, expected, got)
						return nil
					}))
				}
			}
			require.NoError(t, old.Bucket(keyDatasets).ForEach(func(k, _ []byte) error {
				return old.Bucket(keyDatasets).Bucket(k).ForEach(func(ref, value []byte) error {
					target := ref
					mapped := maps["c"][BytesToHash(value)]
					if ref[0] == byte(refUnnamedCommitPrefix) {
						target = bytesToRefKey(mapped[:], refUnnamedCommitPrefix)
					}
					require.Equal(t, mapped[:], updated.Bucket(keyDatasets).Bucket(k).Get(target))
					return nil
				})
			}))
			return old.Bucket([]byte("log")).ForEach(func(k, _ []byte) error {
				return old.Bucket([]byte("log")).Bucket(k).ForEach(func(field, value []byte) error {
					kind := "dsr"
					if string(field) != "commit_id" && string(field) != "ds_revision" && string(field) != "ds_revision_0" {
						require.Equal(t, value, updated.Bucket([]byte("log")).Bucket(k).Get(field))
						return nil
					}
					if string(field) == "commit_id" {
						kind = "c"
					}
					hash, err := StringToHash(string(value))
					require.NoError(t, err)
					require.Equal(t, maps[kind][hash].String(), string(updated.Bucket([]byte("log")).Bucket(k).Get(field)))
					return nil
				})
			})
		})
	}))
	var output bytes.Buffer
	_, err = r.Document(ctx, doc, &output)
	require.NoError(t, err)
	require.Equal(t, docBytes, output.Bytes())
	report, err := r.CheckIntegrity(ctx, RepositoryIntegrityOptions{})
	require.NoError(t, err)
	require.True(t, report.Valid, "%+v", report.Issues)
	stale.NamedGraph(IRI(fixture.root.URN())).CreateIRINode("new").AddStatement(stale.NamedGraph(IRI(fixture.root.URN())).GetIRINodeByFragment("p"), String("new"))
	_, _, err = stale.Commit(ctx, "stale commit", DefaultBranch)
	require.ErrorIs(t, err, ErrStageExpired)
	before := upgradeCoreDigest(t, r.db)
	noop := startUpgradeTest(t, r, RepositoryUpgradeOptions{})
	require.Equal(t, "completed", noop.State, noop.Error)
	require.False(t, noop.Committed)
	require.Equal(t, before, upgradeCoreDigest(t, r.db))
	commitUpgradeTestCollection(t, r, fixture.root)
	dir := r.config.repositoryDir
	require.NoError(t, r.Close())
	reopened, err := OpenLocalRepository(dir, "test@example.com", "test")
	require.NoError(t, err)
	defer reopened.Close()
	persisted, err := GetRepositoryUpgradeStatus(ctx, reopened, job.JobID)
	require.NoError(t, err)
	require.Equal(t, job, persisted)
}

func TestRepositoryUpgradeRollback(t *testing.T) {
	for _, phase := range []string{"written-ngr", "written-c", "references-updated", "before-commit"} {
		t.Run(phase, func(t *testing.T) {
			r, _ := newUpgradeTestRepository(t)
			before := upgradeCoreDigest(t, r.db)
			r.upgrade.fault = func(at string) error {
				if at == phase {
					return errors.New("injected failure")
				}
				return nil
			}
			job := startUpgradeTest(t, r, RepositoryUpgradeOptions{})
			require.Equal(t, "failed", job.State)
			require.Contains(t, job.Error, "injected failure")
			require.False(t, job.Committed)
			require.Equal(t, before, upgradeCoreDigest(t, r.db))
			_, err := r.Datasets(context.Background())
			require.NoError(t, err)
		})
	}
}

func TestRepositoryUpgradePreflight(t *testing.T) {
	t.Run("unsupported legacy log", func(t *testing.T) {
		r, _ := newUpgradeTestRepository(t)
		require.NoError(t, r.db.Update(func(tx *bbolt.Tx) error {
			b, err := tx.CreateBucketIfNotExists(keyDatasetLog)
			if err != nil {
				return err
			}
			return b.Put([]byte("historical-entry"), []byte("old-format"))
		}))
		before := upgradeCoreDigest(t, r.db)
		_, err := PlanRepositoryUpgrade(context.Background(), r, RepositoryUpgradeOptions{})
		require.ErrorIs(t, err, ErrNotSupported)
		require.ErrorIs(t, err, ErrRepositoryUpgradeHistoryUnsupported)
		// Starting directly must also reject the schema, without a Snapshot fallback.
		job := startUpgradeTest(t, r, RepositoryUpgradeOptions{})
		require.Equal(t, "failed", job.State)
		require.Contains(t, job.Error, "legacy BBolt Repository data")
		require.Contains(t, job.Error, "not supported for history-preserving upgrade")
		require.False(t, job.Committed)
		require.Empty(t, job.BackupPath)
		require.Empty(t, job.HashMappingPath)
		require.Equal(t, before, upgradeCoreDigest(t, r.db))
		require.NoError(t, r.db.View(func(tx *bbolt.Tx) error {
			require.Equal(t, []byte("old-format"), tx.Bucket(keyDatasetLog).Get([]byte("historical-entry")))
			return nil
		}))
	})
	t.Run("limit", func(t *testing.T) {
		r, _ := newUpgradeTestRepository(t)
		before := upgradeCoreDigest(t, r.db)
		job := startUpgradeTest(t, r, RepositoryUpgradeOptions{MaxRewriteBytes: 1})
		require.Equal(t, "failed", job.State)
		require.Contains(t, job.Error, ErrRepositoryUpgradeLimit.Error())
		require.Equal(t, before, upgradeCoreDigest(t, r.db))
	})
	t.Run("corrupt", func(t *testing.T) {
		r, _ := newUpgradeTestRepository(t)
		require.NoError(t, r.db.Update(func(tx *bbolt.Tx) error {
			k, v := tx.Bucket(keyNamedGraphRevisions).Cursor().First()
			data := bytes.Clone(v)
			data[len(data)-1] ^= 1
			return tx.Bucket(keyNamedGraphRevisions).Put(k, data)
		}))
		before := upgradeCoreDigest(t, r.db)
		job := startUpgradeTest(t, r, RepositoryUpgradeOptions{})
		require.Equal(t, "failed", job.State)
		require.False(t, job.Committed)
		require.Equal(t, before, upgradeCoreDigest(t, r.db))
	})
}

func upgradeTestIndex() *SSTDeriveInfo {
	return &SSTDeriveInfo{DerivePackageName: "upgrade-test", DerivePackageVersion: "1", DefaultIndexMapping: func() *mapping.IndexMappingImpl { return bleve.NewIndexMapping() }, DeriveDocuments: func(_ Repository, g NamedGraph) (string, map[string]interface{}, []query.Query, error) {
		return g.ID().String(), map[string]interface{}{"name": g.IRI().String()}, nil, nil
	}}
}

func commitUpgradeTestCollection(t *testing.T, r Repository, id uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	ds, err := r.Dataset(ctx, IRI(id.URN()))
	require.NoError(t, err)
	st, err := ds.CheckoutBranch(ctx, DefaultBranch, DefaultTriplexMode)
	require.NoError(t, err)
	defer st.Close()
	g := st.NamedGraph(IRI(id.URN()))
	first, err := st.IBNodeByVocabulary(rdfFirst)
	require.NoError(t, err)
	owner := g.CreateIRINode("after-upgrade")
	owner.AddStatement(g.GetIRINodeByFragment("p"), g.CreateCollection(first, IntegerOf(123), first, String("test")))
	expected := collectionNodeSnapshot(owner)
	_, _, err = st.Commit(ctx, "use rdf:first as a Collection member", DefaultBranch)
	require.NoError(t, err)
	loaded, err := ds.CheckoutBranch(ctx, DefaultBranch, DefaultTriplexMode)
	require.NoError(t, err)
	defer loaded.Close()
	require.Equal(t, expected, collectionNodeSnapshot(loaded.NamedGraph(IRI(id.URN())).GetIRINodeByFragment("after-upgrade")))
}

func TestRepositoryUpgradeIndex(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprint(fail), func(t *testing.T) {
			r, fixture := newUpgradeTestRepository(t)
			registerUpgradeTestIndex(t, r)
			if fail {
				r.upgrade.fault = func(phase string) error {
					if phase == "before-commit" {
						return errors.New("rollback with index")
					}
					return nil
				}
			}
			job := startUpgradeTest(t, r, RepositoryUpgradeOptions{})
			if fail {
				require.Equal(t, "failed", job.State)
			} else {
				require.Equal(t, "completed", job.State, job.Error)
			}
			require.False(t, job.IndexRebuildRequired)
			require.NotNil(t, r.config.bleveIndexUpdater)
			if fail {
				r.upgrade.fault = nil
				retry := startUpgradeTest(t, r, RepositoryUpgradeOptions{})
				require.Equal(t, "completed", retry.State, retry.Error)
			}
			commitUpgradeTestCollection(t, r, fixture.root)
			FlushBleveIndex(r)
			report, err := r.CheckIntegrity(context.Background(), RepositoryIntegrityOptions{Level: RepositoryIntegrityFull})
			require.NoError(t, err)
			require.True(t, report.Valid, "%+v", report.Issues)
		})
	}
}

func TestRepositoryUpgradeRecovery(t *testing.T) {
	for _, committed := range []bool{false, true} {
		t.Run(fmt.Sprint(committed), func(t *testing.T) {
			r, _ := newUpgradeTestRepository(t)
			job := RepositoryUpgradeStatus{JobID: uuid.NewString(), State: "running", Phase: "applying", Committed: committed, IndexRebuildRequired: committed}
			if committed {
				job = startUpgradeTest(t, r, RepositoryUpgradeOptions{})
				require.Equal(t, "completed", job.State, job.Error)
				job.State = "running"
				job.IndexRebuildRequired = true
			}
			require.NoError(t, r.saveUpgradeStatus(job))
			dir := r.config.repositoryDir
			require.NoError(t, r.Close())
			reopened, err := OpenLocalRepository(dir, "test@example.com", "test")
			require.NoError(t, err)
			defer reopened.Close()
			recovered, err := GetRepositoryUpgradeStatus(context.Background(), reopened, job.JobID)
			require.NoError(t, err)
			require.Equal(t, "failed", recovered.State)
			require.Equal(t, committed, recovered.Committed)
			retry := startUpgradeTest(t, reopened, RepositoryUpgradeOptions{})
			require.Equal(t, "completed", retry.State, retry.Error)
			saved, err := reopened.(*localFullRepository).readUpgradeStatus(retry.JobID)
			require.NoError(t, err)
			require.Equal(t, retry.JobID, saved.JobID)
		})
	}
}

func TestRepositoryUpgradeDrainTimeout(t *testing.T) {
	r, _ := newUpgradeTestRepository(t)
	require.NoError(t, r.enter())
	var released bool
	t.Cleanup(func() {
		if !released {
			r.leave()
		}
	})
	before := upgradeCoreDigest(t, r.db)
	job := startUpgradeTest(t, r, RepositoryUpgradeOptions{DrainTimeoutSeconds: 1})
	require.Equal(t, "failed", job.State)
	require.Contains(t, job.Error, context.DeadlineExceeded.Error())
	require.False(t, job.Committed)
	require.Equal(t, before, upgradeCoreDigest(t, r.db))
	_, err := r.Datasets(context.Background())
	require.NoError(t, err)
	r.leave()
	released = true
	retry := startUpgradeTest(t, r, RepositoryUpgradeOptions{})
	require.Equal(t, "completed", retry.State, retry.Error)
}

func TestRepositoryUpgradePostCommitFailure(t *testing.T) {
	r, _ := newUpgradeTestRepository(t)
	registerUpgradeTestIndex(t, r)
	r.upgrade.fault = func(phase string) error {
		if phase == "published" {
			return errors.New("post-publication failure")
		}
		return nil
	}
	job := startUpgradeTest(t, r, RepositoryUpgradeOptions{})
	require.Equal(t, "failed", job.State)
	require.True(t, job.Committed)
	require.True(t, job.IndexRebuildRequired)
	_, err := r.Datasets(context.Background())
	require.ErrorIs(t, err, ErrRepositoryMaintenance)
	r.upgrade.fault = nil
	retry := startUpgradeTest(t, r, RepositoryUpgradeOptions{})
	require.Equal(t, "completed", retry.State, retry.Error)
	report, err := r.CheckIntegrity(context.Background(), RepositoryIntegrityOptions{Level: RepositoryIntegrityFull})
	require.NoError(t, err)
	require.True(t, report.Valid, "%+v", report.Issues)
}

func TestRepositoryUpgradeUnopenedIndex(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprint(fail), func(t *testing.T) {
			r, _ := newUpgradeTestRepository(t)
			dir := r.config.repositoryDir
			registerUpgradeTestIndex(t, r)
			infoPath := filepath.Join(dir, indexBleveDir, bleveInfoName)
			originalInfo, err := os.ReadFile(infoPath)
			require.NoError(t, err)
			require.NoError(t, r.Close())
			opened, err := OpenLocalRepository(dir, "local@example.test", "Local Upgrade")
			require.NoError(t, err)
			local := opened.(*localFullRepository)
			if fail {
				local.upgrade.fault = func(phase string) error {
					if phase == "before-commit" {
						return errors.New("unopened index rollback")
					}
					return nil
				}
			}
			job := startUpgradeTest(t, local, RepositoryUpgradeOptions{})
			if fail {
				require.Equal(t, "failed", job.State)
				require.False(t, job.Committed)
				require.False(t, job.IndexRebuildRequired)
				restored, err := os.ReadFile(infoPath)
				require.NoError(t, err)
				require.Equal(t, originalInfo, restored)
			} else {
				require.Equal(t, "completed", job.State, job.Error)
				require.True(t, job.Committed)
				require.True(t, job.IndexRebuildRequired)
				require.NoFileExists(t, infoPath)
			}
			require.NoError(t, local.Close())
			reopened, err := OpenLocalRepository(dir, "local@example.test", "Local Upgrade")
			require.NoError(t, err)
			defer reopened.Close()
			if !fail {
				pending, err := GetRepositoryUpgradeStatus(context.Background(), reopened, job.JobID)
				require.NoError(t, err)
				require.Equal(t, "completed", pending.State)
				require.True(t, pending.IndexRebuildRequired)
			}
			if fail {
				retry := startUpgradeTest(t, reopened, RepositoryUpgradeOptions{})
				require.Equal(t, "completed", retry.State, retry.Error)
			}
			require.NoError(t, reopened.RegisterIndexHandler(upgradeTestIndex()))
			latest, err := GetRepositoryUpgradeStatus(context.Background(), reopened, job.JobID)
			require.NoError(t, err)
			require.False(t, latest.IndexRebuildRequired)
			report, err := reopened.CheckIntegrity(context.Background(), RepositoryIntegrityOptions{Level: RepositoryIntegrityFull})
			require.NoError(t, err)
			require.True(t, report.Valid, "%+v", report.Issues)
		})
	}
}
