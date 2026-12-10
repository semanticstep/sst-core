// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/semanticstep/sst-core/bboltproto"
	"github.com/semanticstep/sst-core/sstauth"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.etcd.io/bbolt"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestRepositoryInspectorUsesBorrowedReadOnlyDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "inspection.db")
	db, err := bbolt.Open(path, 0o600, nil)
	require.NoError(t, err)
	hash := Hash{1, 2, 3}
	require.NoError(t, db.Update(func(tx *bbolt.Tx) error {
		bucket, err := tx.CreateBucket([]byte("records"))
		if err != nil {
			return err
		}
		return bucket.Put([]byte("reference"), hash[:])
	}))
	require.NoError(t, db.Close())
	db, err = bbolt.Open(path, 0o400, &bbolt.Options{ReadOnly: true})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	before, err := os.ReadFile(path)
	require.NoError(t, err)
	inspector := NewRepositoryInspector(db)
	ctx := context.Background()
	page, err := inspector.ReadBucket(ctx, &bboltproto.ReadBucketRequest{Path: [][]byte{[]byte("records")}})
	require.NoError(t, err)
	require.Len(t, page.Entries, 1)
	value, err := inspector.ReadValue(ctx, &bboltproto.ReadValueRequest{Path: [][]byte{[]byte("records")}, Key: []byte("reference"), ExpectedTransactionId: page.TransactionId})
	require.NoError(t, err)
	require.Equal(t, hash[:], value.Data)
	matches, err := inspector.FindHashReferences(ctx, &bboltproto.FindHashReferencesRequest{Path: [][]byte{[]byte("records")}, Hash: hash[:], ExpectedTransactionId: page.TransactionId})
	require.NoError(t, err)
	require.Len(t, matches.Matches, 1)
	require.NoError(t, db.View(func(tx *bbolt.Tx) error {
		require.EqualValues(t, page.TransactionId, tx.ID())
		return nil
	}))
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, before, after)
	_, err = inspector.ReadBucket(ctx, &bboltproto.ReadBucketRequest{RepoName: "other"})
	require.Equal(t, codes.InvalidArgument, status.Code(err))
	_, err = NewRepositoryInspector(nil).ReadBucket(ctx, &bboltproto.ReadBucketRequest{})
	require.Equal(t, codes.FailedPrecondition, status.Code(err))
}

func TestRepositoryInspectionDescendingLogPages(t *testing.T) {
	r, client := newInspectionTestRepository(t)
	keyFor := func(number uint64) []byte {
		key := make([]byte, 8)
		binary.BigEndian.PutUint64(key, number)
		return key
	}
	require.NoError(t, r.db.Update(func(tx *bbolt.Tx) error {
		root := tx.Bucket([]byte("log"))
		for _, number := range []uint64{99, 101, 103} {
			_, err := root.CreateBucket(keyFor(number))
			if err != nil {
				return err
			}
		}
		return nil
	}))
	request := &bboltproto.ReadBucketRequest{Path: [][]byte{[]byte("log")}, Reverse: true, Limit: 2}
	first, err := client.ReadBucket(context.Background(), request)
	require.NoError(t, err)
	require.True(t, first.Reversed)
	require.Equal(t, keyFor(103), first.Entries[0].Key)
	require.Equal(t, keyFor(101), first.Entries[1].Key)
	request.After, request.ExpectedTransactionId = first.NextAfter, first.TransactionId
	second, err := client.ReadBucket(context.Background(), request)
	require.NoError(t, err)
	require.Equal(t, keyFor(99), second.Entries[0].Key)
	require.Equal(t, keyFor(0), second.Entries[1].Key)
	require.Empty(t, second.NextAfter)
	for _, number := range []uint64{102, 104, 0} {
		request.After = keyFor(number)
		page, err := client.ReadBucket(context.Background(), request)
		require.NoError(t, err)
		if number == 0 {
			require.Empty(t, page.Entries)
		} else {
			require.Less(t, binary.BigEndian.Uint64(page.Entries[0].Key), number)
		}
	}
}

func TestRepositoryInspectionNamedGraphIRI(t *testing.T) {
	r, client := newInspectionTestRepository(t)
	stage := r.OpenStage(DefaultTriplexMode)
	defer stage.Close()
	iri := "urn:example:" + strings.Repeat("x", 5000)
	graph := stage.CreateNamedGraph(IRI(iri))
	var content bytes.Buffer
	require.NoError(t, graph.SstWrite(&content))
	require.NoError(t, r.db.Update(func(tx *bbolt.Tx) error {
		bucket, err := tx.CreateBucket([]byte("ngr"))
		if err != nil {
			return err
		}
		if err := bucket.Put(make([]byte, 32), content.Bytes()); err != nil {
			return err
		}
		revisions, err := tx.CreateBucket([]byte("dsr"))
		if err != nil {
			return err
		}
		revision, err := revisions.CreateBucket(make([]byte, 32))
		if err != nil {
			return err
		}
		return revision.Put([]byte{0}, make([]byte, 32))
	}))
	page, err := client.ReadBucket(context.Background(), &bboltproto.ReadBucketRequest{Path: [][]byte{[]byte("ngr")}, IncludeSummaries: true})
	require.NoError(t, err)
	require.Len(t, page.Entries[0].ValuePreview, inspectionPreviewBytes)
	require.Equal(t, iri, page.Entries[0].Summary.NamedGraphIri)
	detail, err := client.ReadBucket(context.Background(), &bboltproto.ReadBucketRequest{Path: [][]byte{[]byte("dsr"), make([]byte, 32)}, IncludeSummaries: true})
	require.NoError(t, err)
	require.Equal(t, iri, detail.DatasetIri)
	revisions, err := client.ReadBucket(context.Background(), &bboltproto.ReadBucketRequest{Path: [][]byte{[]byte("dsr")}, IncludeSummaries: true})
	require.NoError(t, err)
	require.Equal(t, iri, revisions.Entries[0].Summary.DatasetIri)
}

func TestRepositoryInspectionObjectSummaries(t *testing.T) {
	r, client := newInspectionTestRepository(t)
	ctx := context.Background()
	id := uuid.MustParse("54c169ce-4ef2-4878-8e90-a13827cf4977")
	hash := Hash{7}
	author := append([]byte("alice@example.com"), make([]byte, 8)...)
	binary.BigEndian.PutUint64(author[len(author)-8:], 1700000000)
	require.NoError(t, r.db.Update(func(tx *bbolt.Tx) error {
		for _, name := range []string{"c", "ds", "dsr", "log"} {
			root, err := tx.CreateBucketIfNotExists([]byte(name))
			if err != nil {
				return err
			}
			key := hash[:]
			if name == "ds" {
				key = id[:]
			}
			if name == "log" {
				key = make([]byte, 8)
				binary.BigEndian.PutUint64(key, 99)
			}
			bucket, err := root.CreateBucket(key)
			if err != nil {
				return err
			}
			fields := map[string][]byte{}
			switch name {
			case "c":
				fields = map[string][]byte{"message": []byte("Update equipment"), "author": author}
			case "ds":
				fields = map[string][]byte{"\x03": []byte("urn:example:equipment"), "\x00master": hash[:], "\x00feature": hash[:]}
			case "dsr":
				fields = map[string][]byte{"\x00": hash[:], string(append([]byte{0}, id[:]...)): hash[:], string(append([]byte{1}, id[:]...)): hash[:]}
			case "log":
				fields = map[string][]byte{"type": []byte("admin"), "timestamp": []byte("2026-11-11T09:30:00Z"), "message": []byte("Initial Repository")}
			}
			for key, value := range fields {
				if err := bucket.Put([]byte(key), value); err != nil {
					return err
				}
			}
		}
		return nil
	}))
	before, err := os.ReadFile(r.db.Path())
	require.NoError(t, err)
	for _, name := range []string{"c", "ds", "dsr", "log"} {
		key := hash[:]
		if name == "ds" {
			key = id[:]
		}
		if name == "log" {
			key = make([]byte, 8)
			binary.BigEndian.PutUint64(key, 99)
		}
		request := &bboltproto.ReadBucketRequest{Path: [][]byte{[]byte(name)}, Focus: key, IncludeSummaries: true}
		page, err := client.ReadBucket(ctx, request)
		require.NoError(t, err)
		require.True(t, page.SummariesIncluded)
		require.Len(t, page.Entries, 1)
		summary := page.Entries[0].Summary
		require.NotNil(t, summary)
		switch name {
		case "c":
			require.Equal(t, "Update equipment", summary.Message)
			require.Equal(t, "alice@example.com", summary.Author)
			require.Equal(t, "2023-11-14T22:13:20Z", summary.Timestamp)
		case "ds":
			require.Equal(t, "urn:example:equipment", summary.DatasetIri)
			require.Equal(t, []string{"feature", "master"}, summary.Branches)
		case "dsr":
			require.Equal(t, hash[:], summary.DefaultNamedGraphRevision)
			require.EqualValues(t, 1, summary.DirectImportCount)
			require.EqualValues(t, 1, summary.NamedGraphIndexCount)
			require.True(t, summary.CountsComplete)
		case "log":
			require.Equal(t, "admin", summary.Operation)
			require.Contains(t, summary.Details, "Initial Repository")
		}
		request.IncludeSummaries = false
		plain, err := client.ReadBucket(ctx, request)
		require.NoError(t, err)
		require.Nil(t, plain.Entries[0].Summary)
	}
	datasetPage, err := client.ReadBucket(ctx, &bboltproto.ReadBucketRequest{Path: [][]byte{[]byte("ds"), id[:]}, IncludeSummaries: true})
	require.NoError(t, err)
	require.Equal(t, "urn:example:equipment", datasetPage.DatasetIri)
	require.Equal(t, "branch", datasetPage.Entries[0].Summary.ReferenceType)
	require.Equal(t, "feature", datasetPage.Entries[0].Summary.ReferenceName)
	require.Equal(t, "Update equipment", datasetPage.Entries[0].Summary.Message)
	require.Equal(t, hash[:], datasetPage.Entries[0].Summary.ReferencedCommit)
	require.Equal(t, "dataset_iri", datasetPage.Entries[2].Summary.ReferenceType)
	ordered, err := client.ReadBucket(ctx, &bboltproto.ReadBucketRequest{Path: [][]byte{[]byte("c")}, SortCommitsByTime: true, IncludeSummaries: true})
	require.NoError(t, err)
	require.True(t, ordered.CommitsTimeSorted)
	require.Equal(t, hash[:], ordered.Entries[0].Key)
	after, err := os.ReadFile(r.db.Path())
	require.NoError(t, err)
	require.Equal(t, before, after)
}

func newInspectionTestRepository(t *testing.T) (*localFullRepository, bboltproto.RepositoryInspectionServiceClient) {
	t.Helper()
	repo, err := CreateLocalRepository(filepath.Join(t.TempDir(), "repo"), "test@example.com", "Inspection", true)
	require.NoError(t, err)
	local := repo.(*localFullRepository)
	t.Cleanup(func() { require.NoError(t, local.Close()) })
	server, err := newRepositoryServer(local, &RepositoryServerConfig{})
	require.NoError(t, err)
	return local, bboltproto.NewRepositoryInspectionServiceClient(upgradeTestConnection(t, server.Server))
}

func TestRepositoryInspectionReadsWithoutWrites(t *testing.T) {
	r, client := newInspectionTestRepository(t)
	ctx := context.Background()
	large := bytes.Repeat([]byte{0, 1, 2, 255}, (1<<20)/4+100)
	require.NoError(t, r.db.Update(func(tx *bbolt.Tx) error {
		bucket, err := tx.CreateBucket([]byte("inspection"))
		if err != nil {
			return err
		}
		if err := bucket.Put([]byte("a"), large); err != nil {
			return err
		}
		if err := bucket.Put([]byte("b"), []byte{}); err != nil {
			return err
		}
		child, err := bucket.CreateBucket([]byte("child"))
		if err != nil {
			return err
		}
		return child.SetSequence(42)
	}))
	before, err := os.ReadFile(r.db.Path())
	require.NoError(t, err)
	root, err := client.ReadBucket(ctx, &bboltproto.ReadBucketRequest{Limit: 1})
	require.NoError(t, err)
	require.Len(t, root.GetEntries(), 1)
	require.NotEmpty(t, root.GetNextAfter())
	require.True(t, root.GetEntries()[0].GetIsBucket())
	path := [][]byte{[]byte("inspection")}
	first, err := client.ReadBucket(ctx, &bboltproto.ReadBucketRequest{Path: path, Limit: 2})
	require.NoError(t, err)
	require.Len(t, first.GetEntries(), 2)
	require.Equal(t, int64(len(large)), first.GetEntries()[0].GetValueSize())
	require.Len(t, first.GetEntries()[0].GetValuePreview(), inspectionPreviewBytes)
	require.False(t, first.GetEntries()[1].GetIsBucket())
	last, err := client.ReadBucket(ctx, &bboltproto.ReadBucketRequest{Path: path, After: first.GetNextAfter(), ExpectedTransactionId: first.GetTransactionId()})
	require.NoError(t, err)
	require.Len(t, last.GetEntries(), 1)
	require.EqualValues(t, 42, last.GetEntries()[0].GetSequence())
	focused, err := client.ReadBucket(ctx, &bboltproto.ReadBucketRequest{Path: path, Focus: []byte("b")})
	require.NoError(t, err)
	require.Len(t, focused.GetEntries(), 1)
	require.Zero(t, focused.GetEntries()[0].GetValueSize())
	empty, err := client.ReadValue(ctx, &bboltproto.ReadValueRequest{Path: path, Key: []byte("b")})
	require.NoError(t, err)
	require.Empty(t, empty.GetData())
	var downloaded []byte
	var offset int64
	for {
		value, err := client.ReadValue(ctx, &bboltproto.ReadValueRequest{Path: path, Key: []byte("a"), Offset: offset, Limit: 1 << 20, ExpectedTransactionId: first.GetTransactionId()})
		require.NoError(t, err)
		downloaded = append(downloaded, value.GetData()...)
		if value.GetNextOffset() == 0 {
			break
		}
		offset = value.GetNextOffset()
	}
	require.Equal(t, large, downloaded)
	after, err := os.ReadFile(r.db.Path())
	require.NoError(t, err)
	require.Equal(t, before, after)
	require.NoDirExists(t, filepath.Join(r.config.repositoryDir, repositoryMaintenanceDirectory))
}

func TestRepositoryInspectionHashReferences(t *testing.T) {
	r, client := newInspectionTestRepository(t)
	ctx := context.Background()
	hash := Hash{1, 2, 3, 4}
	require.NoError(t, r.db.Update(func(tx *bbolt.Tx) error {
		for _, name := range []string{"c", "dsr", "ngr"} {
			bucket, err := tx.CreateBucket([]byte(name))
			if err != nil {
				return err
			}
			child, err := bucket.CreateBucket([]byte("nested"))
			if err != nil {
				return err
			}
			if err := child.Put([]byte("binary"), append([]byte{0, 255}, hash[:]...)); err != nil {
				return err
			}
			if err := child.Put([]byte("text"), []byte(hash.String())); err != nil {
				return err
			}
		}
		return nil
	}))
	request := &bboltproto.FindHashReferencesRequest{Hash: hash[:], Limit: 1}
	seen := make(map[string]bool)
	for {
		page, err := client.FindHashReferences(ctx, request)
		require.NoError(t, err)
		if request.ExpectedTransactionId == 0 {
			request.ExpectedTransactionId = page.GetTransactionId()
		}
		for _, match := range page.GetMatches() {
			key := string(bytes.Join(append(cloneInspectionPath(match.GetPath()), match.GetEntry().GetKey()), []byte("/")))
			require.False(t, seen[key], key)
			seen[key] = true
			require.NotEqual(t, "ngr", string(match.GetPath()[0]))
		}
		if len(page.GetNextCursor()) == 0 {
			break
		}
		request.Cursor = page.GetNextCursor()
	}
	require.Len(t, seen, 4)
	scoped, err := client.FindHashReferences(ctx, &bboltproto.FindHashReferencesRequest{Hash: hash[:], Path: [][]byte{[]byte("ngr")}})
	require.NoError(t, err)
	require.Len(t, scoped.GetMatches(), 2)
	boundary := append(bytes.Repeat([]byte{'x'}, (64<<10)-10), hash[:]...)
	matched, err := inspectionHashMatch(ctx, boundary, hash[:], []byte(hash.String()))
	require.NoError(t, err)
	require.True(t, matched)
}

func TestRepositoryInspectionConcurrentChangesAndValidation(t *testing.T) {
	r, client := newInspectionTestRepository(t)
	ctx := context.Background()
	root, err := client.ReadBucket(ctx, &bboltproto.ReadBucketRequest{})
	require.NoError(t, err)
	require.NoError(t, r.db.Update(func(*bbolt.Tx) error { return nil }))
	_, err = client.ReadBucket(ctx, &bboltproto.ReadBucketRequest{ExpectedTransactionId: root.GetTransactionId()})
	require.Equal(t, codes.Aborted, status.Code(err))
	for _, request := range []*bboltproto.ReadBucketRequest{
		{Limit: -1},
		{Limit: 501},
		{Path: [][]byte{nil}},
		{After: []byte("a"), Focus: []byte("b")},
		{Focus: bytes.Repeat([]byte{'x'}, inspectionMaxKeyBytes+1)},
	} {
		_, err := client.ReadBucket(ctx, request)
		require.Equal(t, codes.InvalidArgument, status.Code(err))
	}
	_, err = client.ReadBucket(ctx, &bboltproto.ReadBucketRequest{Path: [][]byte{[]byte("missing")}})
	require.Equal(t, codes.NotFound, status.Code(err))
	_, err = client.ReadValue(ctx, &bboltproto.ReadValueRequest{Path: [][]byte{[]byte("log")}, Key: []byte("missing")})
	require.Equal(t, codes.NotFound, status.Code(err))
	_, err = client.ReadValue(ctx, &bboltproto.ReadValueRequest{Offset: -1})
	require.Equal(t, codes.InvalidArgument, status.Code(err))
	cursor, err := json.Marshal([][]byte{[]byte("outside"), []byte("entry")})
	require.NoError(t, err)
	_, err = client.FindHashReferences(ctx, &bboltproto.FindHashReferencesRequest{Hash: make([]byte, 32), Cursor: cursor})
	require.Equal(t, codes.InvalidArgument, status.Code(err))
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = client.ReadBucket(canceled, &bboltproto.ReadBucketRequest{})
	require.Equal(t, codes.Canceled, status.Code(err))
	r.upgrade.mu.Lock()
	r.upgrade.requested = true
	r.upgrade.mu.Unlock()
	_, err = client.ReadBucket(ctx, &bboltproto.ReadBucketRequest{})
	require.Equal(t, codes.Unavailable, status.Code(err))
	r.upgrade.mu.Lock()
	r.upgrade.requested = false
	r.upgrade.mu.Unlock()
}

func TestRepositoryInspectionScanContinuationBinding(t *testing.T) {
	r, client := newInspectionTestRepository(t)
	ctx := context.Background()
	hash := Hash{9}
	require.NoError(t, r.db.Update(func(tx *bbolt.Tx) error {
		bucket, err := tx.CreateBucket([]byte("inspection"))
		if err != nil {
			return err
		}
		// Exceed the scan byte budget without a match on the first page.
		if err := bucket.Put([]byte("a"), bytes.Repeat([]byte{0xff}, inspectionScanBytes)); err != nil {
			return err
		}
		return bucket.Put([]byte("b"), hash[:])
	}))
	path := [][]byte{[]byte("inspection")}
	first, err := client.FindHashReferences(ctx, &bboltproto.FindHashReferencesRequest{Path: path, Hash: hash[:]})
	require.NoError(t, err)
	require.Empty(t, first.GetMatches())
	require.EqualValues(t, 1, first.GetScannedEntries())
	require.NotEmpty(t, first.GetNextCursor())
	for _, request := range []*bboltproto.FindHashReferencesRequest{
		{Path: path, Hash: make([]byte, 32), Cursor: first.GetNextCursor()},
		{Hash: hash[:], Cursor: first.GetNextCursor()},
		{Path: path, Hash: hash[:], Cursor: first.GetNextCursor(), ExpectedTransactionId: first.GetTransactionId() + 1},
	} {
		_, err := client.FindHashReferences(ctx, request)
		require.Equal(t, codes.InvalidArgument, status.Code(err))
	}
	request := &bboltproto.FindHashReferencesRequest{Path: path, Hash: hash[:], Cursor: first.GetNextCursor()}
	last, err := client.FindHashReferences(ctx, request)
	require.NoError(t, err)
	require.Len(t, last.GetMatches(), 1)
	require.Equal(t, []byte("b"), last.GetMatches()[0].GetEntry().GetKey())
	require.Empty(t, last.GetNextCursor())
	require.NoError(t, r.db.Update(func(*bbolt.Tx) error { return nil }))
	_, err = client.FindHashReferences(ctx, request)
	require.Equal(t, codes.Aborted, status.Code(err))
	_, err = client.ReadValue(ctx, &bboltproto.ReadValueRequest{Path: path, Key: []byte("b"), ExpectedTransactionId: first.GetTransactionId()})
	require.Equal(t, codes.Aborted, status.Code(err))
}

func TestRepositoryInspectionDeepScanContinuation(t *testing.T) {
	r, client := newInspectionTestRepository(t)
	hash := Hash{5}
	path := make([][]byte, 64)
	for i := range path {
		path[i] = []byte("level")
	}
	require.NoError(t, r.db.Update(func(tx *bbolt.Tx) error {
		bucket, err := tx.CreateBucket(path[0])
		if err != nil {
			return err
		}
		for _, part := range path[1:] {
			bucket, err = bucket.CreateBucket(part)
			if err != nil {
				return err
			}
		}
		if err := bucket.Put([]byte("a"), hash[:]); err != nil {
			return err
		}
		return bucket.Put([]byte("b"), hash[:])
	}))
	request := &bboltproto.FindHashReferencesRequest{Path: path, Hash: hash[:], Limit: 1}
	first, err := client.FindHashReferences(context.Background(), request)
	require.NoError(t, err)
	require.Len(t, first.GetMatches(), 1)
	request.Cursor = first.GetNextCursor()
	second, err := client.FindHashReferences(context.Background(), request)
	require.NoError(t, err)
	require.Len(t, second.GetMatches(), 1)
	require.Equal(t, []byte("b"), second.GetMatches()[0].GetEntry().GetKey())
}

func TestRepositoryInspectionRolesAndEntryIsolation(t *testing.T) {
	for _, method := range []string{"ReadBucket", "ReadValue", "FindHashReferences"} {
		name := "/sst.repository.RepositoryInspectionService/" + method
		require.Equal(t, sstauth.AccessMode_Admin, repositoryMethodRoles[name])
		for _, role := range []string{"ReadOnly", "ReadWrite", "Admin"} {
			principal := &sstauth.Principal{Audience: []string{"test#target"}, Claims: sstauth.KCClaims{ResourceAccess: map[string]struct {
				Roles []string `json:"roles"`
			}{"test#target": {Roles: []string{role}}}}}
			ctx := sstauth.WithPrincipal(context.Background(), principal)
			err := sstauth.CheckRepoAccess(ctx, "test#target", name, repositoryMethodRoles, "test", false)
			if role == "Admin" {
				require.NoError(t, err)
			} else {
				require.Equal(t, codes.PermissionDenied, status.Code(err))
			}
			err = sstauth.CheckRepoAccess(ctx, "test#other", name, repositoryMethodRoles, "test", false)
			require.Equal(t, codes.PermissionDenied, status.Code(err))
		}
	}
	server, err := NewSuperServer(&RepositoryServerConfig{RepoDir: t.TempDir(), DeriveInfo: deriveInfoPlaceholder})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, server.GracefulStopAndClose()) })
	super := server.super.(*localSuperRepository)
	for _, name := range []string{"a", "b"} {
		repo, err := super.Create(context.Background(), name)
		require.NoError(t, err)
		require.NoError(t, repo.(*localFullRepository).db.Update(func(tx *bbolt.Tx) error {
			_, err := tx.CreateBucket([]byte("only-" + name))
			return err
		}))
	}
	client := bboltproto.NewRepositoryInspectionServiceClient(upgradeTestConnection(t, server.Server))
	_, err = client.ReadBucket(context.Background(), &bboltproto.ReadBucketRequest{RepoName: "a", Path: [][]byte{[]byte("only-b")}})
	require.Equal(t, codes.NotFound, status.Code(err))
	_, err = client.ReadBucket(context.Background(), &bboltproto.ReadBucketRequest{RepoName: "b", Path: [][]byte{[]byte("only-b")}})
	require.NoError(t, err)
	_, err = client.ReadBucket(context.Background(), &bboltproto.ReadBucketRequest{RepoName: "missing"})
	require.Equal(t, codes.NotFound, status.Code(err))
}
