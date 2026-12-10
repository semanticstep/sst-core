// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/semanticstep/sst-core/bboltproto"
	"github.com/semanticstep/sst-core/sst"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.etcd.io/bbolt"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

const branchDiffTestIRI = "urn:uuid:60000000-0000-4000-8000-000000001625"

func branchDiffFixture(t *testing.T) (*explorerServer, url.Values, []byte) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "repo")
	repo, err := sst.CreateLocalRepository(dir, "test@example.com", "Diff", true)
	require.NoError(t, err)
	stage := repo.OpenStage(sst.DefaultTriplexMode)
	root := stage.CreateNamedGraph(sst.IRI(branchDiffTestIRI))
	material := stage.CreateNamedGraph(sst.IRI("urn:example:materials"))
	removed := stage.CreateNamedGraph(sst.IRI("urn:example:removed"))
	common := stage.CreateNamedGraph(sst.IRI("urn:example:common"))
	require.NoError(t, root.AddImport(material))
	require.NoError(t, root.AddImport(removed))
	require.NoError(t, material.AddImport(common))
	label := sst.IRI("http://www.w3.org/2000/01/rdf-schema#label")
	nodes := make([]sst.IBNode, 126)
	for i := range nodes {
		nodes[i] = root.CreateIRINode(fmt.Sprintf("part%d", i))
		nodes[i].AddStatement(label, sst.String("old label"))
	}
	m := material.CreateIRINode("material")
	m.AddStatement(label, sst.String("old material"))
	_, _, err = stage.Commit(context.Background(), "master version", sst.DefaultBranch)
	require.NoError(t, err)
	// The third Branch shares master exactly and checks the same-snapshot path.
	dataset, err := repo.Dataset(context.Background(), sst.IRI(branchDiffTestIRI))
	require.NoError(t, err)
	branches, err := dataset.Branches(context.Background())
	require.NoError(t, err)
	require.NoError(t, dataset.SetBranchCommit(context.Background(), branches[sst.DefaultBranch], "release"))
	for _, node := range nodes {
		node.DeleteTriples()
		node.AddStatement(label, sst.String("new label 中文 <script>"))
	}
	m.DeleteTriples()
	m.AddStatement(label, sst.String("new material"))
	require.NoError(t, root.RemoveImport(removed))
	added := stage.CreateNamedGraph(sst.IRI("urn:example:added"))
	require.NoError(t, root.AddImport(added))
	_, _, err = stage.Commit(context.Background(), "development version", "development")
	require.NoError(t, err)
	stage.Close()
	require.NoError(t, repo.Close())
	path := filepath.Join(dir, "bbolt.db")
	before, err := os.ReadFile(path)
	require.NoError(t, err)
	db, err := bbolt.Open(path, 0o400, &bbolt.Options{ReadOnly: true})
	require.NoError(t, err)
	s := newExplorerServer(db, path)
	t.Cleanup(s.close)
	var txID string
	require.NoError(t, db.View(func(tx *bbolt.Tx) error { txID = strconv.Itoa(tx.ID()); return nil }))
	q := url.Values{"source": {path}, "tx": {txID}, "dataset": {uuid.MustParse(branchDiffTestIRI).String()}, "from": {"master"}, "to": {"development"}, "action": {"overview"}}
	return s, q, before
}

func branchDiffGet(t *testing.T, s *explorerServer, q url.Values, code int, target any) {
	t.Helper()
	response := inspectionHTTPRequest(t, s, "/api/branch-diff?"+q.Encode(), code)
	if target != nil {
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), target))
	}
}

func TestBranchDiffDatasetOverviewAndLazyPaginatedTriples(t *testing.T) {
	s, q, before := branchDiffFixture(t)
	var overview branchDiffOverview
	branchDiffGet(t, s, q, http.StatusOK, &overview)
	require.Equal(t, branchDiffTestIRI, overview.DatasetIRI)
	require.Len(t, overview.Graphs, 5)
	statuses := map[string]string{}
	for _, graph := range overview.Graphs {
		statuses[graph.IRI] = graph.Status
	}
	require.Equal(t, "added", statuses["urn:example:added"])
	require.Equal(t, "removed", statuses["urn:example:removed"])
	require.Equal(t, "changed", statuses["urn:example:materials"])
	require.Equal(t, "unchanged", statuses["urn:example:common"])
	root := overview.Graphs[0]
	require.Equal(t, "Default", root.Role)
	require.Len(t, root.Imports, 3)
	q.Set("action", "branches")
	var tips struct {
		Branches []branchDiffTip `json:"branches"`
	}
	branchDiffGet(t, s, q, http.StatusOK, &tips)
	require.Len(t, tips.Branches, 3)
	q.Set("action", "detail")
	q.Set("fromCommit", overview.From.Commit)
	q.Set("toCommit", overview.To.Commit)
	q.Set("graph", root.ID)
	var first struct {
		Rows    []branchDiffRow `json:"rows"`
		Next    int             `json:"nextOffset"`
		Added   int             `json:"added"`
		Removed int             `json:"removed"`
	}
	branchDiffGet(t, s, q, http.StatusOK, &first)
	require.Len(t, first.Rows, 200)
	require.Equal(t, 200, first.Next)
	require.Equal(t, 126, first.Added)
	require.Equal(t, 126, first.Removed)
	for _, row := range first.Rows {
		require.NotEmpty(t, row.Subject)
		require.NotEmpty(t, row.Predicate)
		require.NotEqual(t, "owl:imports", row.Predicate)
	}
	q.Set("offset", "200")
	var second struct {
		Rows []branchDiffRow `json:"rows"`
		Next int             `json:"nextOffset"`
	}
	branchDiffGet(t, s, q, http.StatusOK, &second)
	require.Len(t, second.Rows, 52)
	require.Zero(t, second.Next)
	q.Set("filter", "added")
	q.Set("offset", "0")
	branchDiffGet(t, s, q, http.StatusOK, &second)
	require.Len(t, second.Rows, 126)
	for _, row := range second.Rows {
		require.Equal(t, 1, row.Flag)
		require.Contains(t, row.Object, "new label")
	}
	q.Set("download", "1")
	var all branchDiffRows
	branchDiffGet(t, s, q, http.StatusOK, &all)
	require.Len(t, all.Rows, 252, "download must include every change, independent of page and filter")
	q.Del("download")
	q.Set("graph", uuid.NewString())
	branchDiffGet(t, s, q, http.StatusNotFound, nil)
	q.Set("action", "overview")
	q.Del("fromCommit")
	q.Del("toCommit")
	q.Set("to", "release")
	branchDiffGet(t, s, q, http.StatusOK, &overview)
	require.Equal(t, overview.From.Revision, overview.To.Revision)
	for _, graph := range overview.Graphs {
		require.Equal(t, "unchanged", graph.Status)
	}
	after, err := os.ReadFile(s.source)
	require.NoError(t, err)
	require.Equal(t, before, after, "Branch comparison must not modify any database bytes")
}

func TestRemoteBranchDiffRechecksPermissionsAndSnapshotOnCacheHit(t *testing.T) {
	local, q, _ := branchDiffFixture(t)
	inspector := sst.NewRepositoryInspector(local.db)
	remote := &explorerServer{source: "remote:443", isRemote: true}
	denied, changed := false, false
	var fullReads int
	remote.inspect = func(ctx context.Context, _ string, request proto.Message) (proto.Message, error) {
		if denied {
			return nil, status.Error(codes.PermissionDenied, "Admin required")
		}
		if changed {
			return nil, status.Error(codes.Aborted, "Repository changed")
		}
		switch request := request.(type) {
		case *bboltproto.ReadBucketRequest:
			return inspector.ReadBucket(ctx, request)
		case *bboltproto.ReadValueRequest:
			if request.Limit == 1<<20 {
				fullReads++
			}
			return inspector.ReadValue(ctx, request)
		}
		return nil, status.Error(codes.InvalidArgument, "unexpected request")
	}
	q.Set("source", remote.source)
	var overview branchDiffOverview
	branchDiffGet(t, remote, q, http.StatusOK, &overview)
	require.Zero(t, fullReads, "overview must only read SST headers")
	q.Set("action", "detail")
	q.Set("fromCommit", overview.From.Commit)
	q.Set("toCommit", overview.To.Commit)
	q.Set("graph", overview.Graphs[0].ID)
	branchDiffGet(t, remote, q, http.StatusOK, nil)
	require.Equal(t, 2, fullReads)
	q.Set("offset", "200")
	branchDiffGet(t, remote, q, http.StatusOK, nil)
	require.Equal(t, 2, fullReads, "cached pagination must not recompute or reread full SST")
	denied = true
	branchDiffGet(t, remote, q, http.StatusForbidden, nil)
	denied, changed = false, true
	branchDiffGet(t, remote, q, http.StatusConflict, nil)
}

func TestBranchDiffMissingImportsAndFlatMismatchNeverLookLikeRemovals(t *testing.T) {
	for _, missing := range []bool{true, false} {
		t.Run(fmt.Sprint("missing=", missing), func(t *testing.T) {
			s, q, _ := branchDiffFixture(t)
			var overview branchDiffOverview
			branchDiffGet(t, s, q, http.StatusOK, &overview)
			path := s.source
			s.close()
			db, err := bbolt.Open(path, 0o600, nil)
			require.NoError(t, err)
			hash, err := decodeInspectionKey(overview.From.Revision, "hash")
			require.NoError(t, err)
			require.NoError(t, db.Update(func(tx *bbolt.Tx) error {
				root := tx.Bucket([]byte("dsr")).Bucket(hash)
				cursor := root.Cursor()
				for key, value := cursor.First(); key != nil; key, value = cursor.Next() {
					if missing && len(key) == 17 && key[0] == 0 {
						return tx.Bucket([]byte("dsr")).DeleteBucket(value)
					}
					if !missing && len(key) == 17 && key[0] == 1 {
						return root.Delete(key)
					}
				}
				return fmt.Errorf("fixture did not contain imports")
			}))
			require.NoError(t, db.Close())
			db, err = bbolt.Open(path, 0o400, &bbolt.Options{ReadOnly: true})
			require.NoError(t, err)
			s = newExplorerServer(db, path)
			t.Cleanup(s.close)
			require.NoError(t, db.View(func(tx *bbolt.Tx) error { q.Set("tx", strconv.Itoa(tx.ID())); return nil }))
			code := http.StatusConflict
			if missing {
				code = http.StatusNotFound
			}
			response := inspectionHTTPRequest(t, s, "/api/branch-diff?"+q.Encode(), code)
			require.NotContains(t, response.Body.String(), `"graphs"`)
			if !missing {
				require.Contains(t, response.Body.String(), "DSR_FLAT_IMPORT_MISMATCH")
			}
		})
	}
}

func TestBranchDiffWorkerDirectionIdentityAndCancellation(t *testing.T) {
	a, _ := ttlFixture(t, "old")
	b, _ := ttlFixture(t, "new")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	forward, err := renderBranchDiff(ctx, a, b)
	require.NoError(t, err)
	reverse, err := renderBranchDiff(ctx, b, a)
	require.NoError(t, err)
	require.Len(t, forward, 2)
	for _, old := range forward {
		require.Contains(t, reverse, branchDiffRow{Flag: -old.Flag, Subject: old.Subject, Predicate: old.Predicate, Object: old.Object, Pairable: old.Pairable})
	}
	_, err = renderBranchDiff(ctx, a, []byte("invalid SST"))
	require.Error(t, err)
	cancel()
	_, err = renderBranchDiff(ctx, a, b)
	require.ErrorIs(t, err, context.Canceled)
}

func TestBranchDiffSubjectStatusAndSingleValuePairsUseBothSnapshots(t *testing.T) {
	fixture := func(after bool) []byte {
		stage := sst.OpenStage(sst.SubjectTriplexMode)
		defer stage.Close()
		graph := stage.CreateNamedGraph(sst.IRI("urn:example:grouped-diff"))
		label := sst.IRI("http://www.w3.org/2000/01/rdf-schema#label")
		comment := sst.IRI("http://www.w3.org/2000/01/rdf-schema#comment")
		old, new := "old", "new"
		if !after {
			new = old
		}
		graph.CreateIRINode("single").AddStatement(label, sst.String(new))
		multi := graph.CreateIRINode("multi")
		multi.AddStatement(label, sst.String("unchanged"))
		multi.AddStatement(label, sst.String(new))
		existing := graph.CreateIRINode("existing")
		existing.AddStatement(label, sst.String("same"))
		if after {
			existing.AddStatement(comment, sst.String("new property on existing Subject"))
			graph.CreateIRINode("added").AddStatement(label, sst.String("new Subject"))
		} else {
			graph.CreateIRINode("removed").AddStatement(label, sst.String("old Subject"))
		}
		var data bytes.Buffer
		require.NoError(t, graph.SstWrite(&data))
		return data.Bytes()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	rows, err := renderBranchDiff(ctx, fixture(false), fixture(true))
	require.NoError(t, err)
	seen := map[string]int{}
	for _, row := range rows {
		seen[row.Subject]++
		switch row.Subject {
		case ":single":
			require.True(t, row.Pairable)
			require.Empty(t, row.SubjectStatus)
		case ":multi":
			require.False(t, row.Pairable, "unchanged values make this a multi-value property")
		case ":existing":
			require.Empty(t, row.SubjectStatus, "new property is not a new Subject")
			require.False(t, row.Pairable)
		case ":added":
			require.Equal(t, "added", row.SubjectStatus)
			require.False(t, row.Pairable)
		case ":removed":
			require.Equal(t, "removed", row.SubjectStatus)
			require.False(t, row.Pairable)
		default:
			t.Fatalf("unexpected Subject %s", row.Subject)
		}
	}
	require.Equal(t, map[string]int{":single": 2, ":multi": 2, ":existing": 1, ":added": 1, ":removed": 1}, seen)
}

func TestBranchDiffGroupedPageContinuationRespectsTheFilter(t *testing.T) {
	result := &branchDiffRows{Rows: make([]branchDiffRow, 201)}
	for i := range result.Rows {
		flag := 1
		if i%2 == 0 {
			flag = -1
		}
		result.Rows[i] = branchDiffRow{Flag: flag, Subject: ":many-values", Predicate: ":label", Object: fmt.Sprint(i)}
	}
	for _, test := range []struct {
		query         string
		before, after bool
		count         int
	}{
		{"", false, true, 200}, {"?offset=200", true, false, 1}, {"?filter=added", false, false, 100},
	} {
		response := httptest.NewRecorder()
		writeBranchDiffRows(response, httptest.NewRequest(http.MethodGet, "/"+test.query, nil), result)
		var page struct {
			Rows   []branchDiffRow `json:"rows"`
			Before bool            `json:"continuedBefore"`
			After  bool            `json:"continuedAfter"`
		}
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &page))
		require.Len(t, page.Rows, test.count)
		require.Equal(t, test.before, page.Before)
		require.Equal(t, test.after, page.After)
	}
}
