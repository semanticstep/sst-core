// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/semanticstep/sst-core/bboltproto"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	branchDiffEntryLimit = 50000
	branchDiffGraphLimit = 4096
	branchDiffSSTLimit   = 16 << 20
)

type branchDiffTip struct {
	Branch   string `json:"branch"`
	Commit   string `json:"commit"`
	Revision string `json:"revision"`
}

type branchDiffImport struct {
	IRI    string `json:"iri"`
	From   string `json:"from"`
	To     string `json:"to"`
	Status string `json:"status"`
}

type branchDiffGraph struct {
	ID      string             `json:"id"`
	IRI     string             `json:"iri"`
	Role    string             `json:"role"`
	From    string             `json:"from"`
	To      string             `json:"to"`
	Status  string             `json:"status"`
	Imports []branchDiffImport `json:"imports"`
}

type branchDiffOverview struct {
	Transaction string            `json:"transactionId"`
	DatasetIRI  string            `json:"datasetIRI"`
	From        branchDiffTip     `json:"from"`
	To          branchDiffTip     `json:"to"`
	Graphs      []branchDiffGraph `json:"graphs"`
}

type branchDiffNode struct {
	revision []byte
	hash     []byte
	direct   map[uuid.UUID][]byte
	flat     map[uuid.UUID][]byte
	closure  map[uuid.UUID]*branchDiffNode
}

// All metadata and value reads share one transaction ID, including remote pages.
// No long-running BBolt transaction is held while the user views the result.
type branchDiffReader struct {
	server        *explorerServer
	ctx           context.Context
	source        string
	generation    uint64
	tx            uint64
	entries       int
	metadataBytes int
	closures      int
	nodes         map[string]*branchDiffNode
	visiting      map[string]bool
	headers       map[string]string
}

func (d *branchDiffReader) bucket(path [][]byte, focus []byte) ([]*bboltproto.InspectionEntry, error) {
	var result []*bboltproto.InspectionEntry
	var after []byte
	for {
		d.server.mu.RLock()
		if d.server.source != d.source || d.server.sourceGeneration != d.generation || !d.server.isRemote && d.server.db == nil {
			d.server.mu.RUnlock()
			return nil, status.Error(codes.Aborted, "Repository selection changed; compare again")
		}
		message, err := d.server.inspectSource(d.ctx, &bboltproto.ReadBucketRequest{Path: path, Focus: focus, After: after, Limit: 500, ExpectedTransactionId: d.tx})
		d.server.mu.RUnlock()
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", displayPath(path), err)
		}
		reply, ok := message.(*bboltproto.ReadBucketReply)
		if !ok || reply == nil || reply.TransactionId == 0 || d.tx != 0 && reply.TransactionId != d.tx {
			return nil, status.Error(codes.Aborted, "Repository snapshot changed or returned an invalid page; compare again")
		}
		d.tx = reply.TransactionId
		for _, entry := range reply.Entries {
			d.entries++
			if entry == nil || len(entry.Key) == 0 || d.entries > branchDiffEntryLimit {
				return nil, status.Error(codes.ResourceExhausted, "Branch comparison metadata exceeds its online limit")
			}
			d.metadataBytes += len(entry.Key) + len(entry.ValuePreview)
			if d.metadataBytes > 16<<20 {
				return nil, status.Error(codes.ResourceExhausted, "Branch comparison metadata exceeds 16 MiB")
			}
			if len(focus) != 0 && (!bytes.Equal(entry.Key, focus) || len(reply.Entries) != 1 || len(reply.NextAfter) != 0) {
				return nil, errors.New("invalid exact-key inspection response")
			}
			if len(focus) == 0 && len(after) != 0 && bytes.Compare(entry.Key, after) <= 0 {
				return nil, errors.New("non-advancing inspection page")
			}
			result = append(result, entry)
		}
		if len(reply.NextAfter) == 0 {
			if len(focus) != 0 && len(result) != 1 {
				return nil, status.Error(codes.NotFound, "required comparison reference is missing")
			}
			return result, nil
		}
		if len(reply.Entries) == 0 || !bytes.Equal(reply.NextAfter, reply.Entries[len(reply.Entries)-1].Key) || bytes.Compare(reply.NextAfter, after) <= 0 {
			return nil, errors.New("invalid inspection continuation")
		}
		after = bytes.Clone(reply.NextAfter)
	}
}

func (d *branchDiffReader) value(path [][]byte, key []byte, limit int32) (*bboltproto.ReadValueReply, error) {
	result, err := d.server.ttlChunk(d.ctx, d.source, d.generation, &bboltproto.ReadValueRequest{Path: path, Key: key, Limit: limit, ExpectedTransactionId: d.tx})
	if err != nil {
		return nil, fmt.Errorf("read %s/%s: %w", displayPath(path), fullHashText(key), err)
	}
	if result.TransactionId == 0 || d.tx != 0 && result.TransactionId != d.tx || result.TotalSize < int64(len(result.Data)) || len(result.Data) > int(limit) {
		return nil, status.Error(codes.Aborted, "invalid or changed comparison snapshot")
	}
	d.metadataBytes += len(result.Data)
	if d.metadataBytes > 16<<20 {
		return nil, status.Error(codes.ResourceExhausted, "Branch comparison metadata exceeds 16 MiB")
	}
	d.tx = result.TransactionId
	return result, nil
}

func (d *branchDiffReader) branches(id uuid.UUID) ([]branchDiffTip, error) {
	entries, err := d.bucket([][]byte{[]byte("ds"), id[:]}, nil)
	if err != nil {
		return nil, err
	}
	result := make([]branchDiffTip, 0)
	for _, entry := range entries {
		if len(entry.Key) > 1 && entry.Key[0] == 0 {
			if entry.IsBucket || entry.ValueSize != 32 || len(entry.ValuePreview) != 32 {
				return nil, status.Error(codes.FailedPrecondition, "invalid Branch Commit reference")
			}
			result = append(result, branchDiffTip{Branch: string(entry.Key[1:]), Commit: fullHashText(entry.ValuePreview)})
		}
	}
	return result, nil
}

func (d *branchDiffReader) tip(id uuid.UUID, branch, commit string) (branchDiffTip, error) {
	if commit == "" {
		entries, err := d.bucket([][]byte{[]byte("ds"), id[:]}, append([]byte{0}, []byte(branch)...))
		if err != nil {
			return branchDiffTip{}, err
		}
		if entries[0].IsBucket || entries[0].ValueSize != 32 || len(entries[0].ValuePreview) != 32 {
			return branchDiffTip{}, status.Error(codes.FailedPrecondition, "invalid Branch Commit reference")
		}
		commit = fullHashText(entries[0].ValuePreview)
	}
	hash, err := decodeInspectionKey(commit, "hash")
	if err != nil || len(hash) != 32 {
		return branchDiffTip{}, status.Error(codes.InvalidArgument, "invalid Commit Hash")
	}
	entries, err := d.bucket([][]byte{[]byte("c"), hash}, append([]byte{0}, id[:]...))
	if err != nil {
		return branchDiffTip{}, err
	}
	entry := entries[0]
	if entry.IsBucket || entry.ValueSize < 32 || entry.ValueSize%32 != 0 || len(entry.ValuePreview) < 32 {
		return branchDiffTip{}, status.Error(codes.FailedPrecondition, "invalid Commit DatasetRevision reference")
	}
	return branchDiffTip{Branch: branch, Commit: commit, Revision: fullHashText(entry.ValuePreview[:32])}, nil
}

func branchDiffFailure(format string, args ...any) error {
	return status.Errorf(codes.FailedPrecondition, "Comparison is incomplete: "+format, args...)
}

func (d *branchDiffReader) revision(hash []byte, depth int) (*branchDiffNode, error) {
	key := string(hash)
	if d.visiting[key] {
		return nil, branchDiffFailure("import cycle at DatasetRevision %s", fullHashText(hash))
	}
	if node := d.nodes[key]; node != nil {
		return node, nil
	}
	if depth > 64 || len(d.nodes) >= branchDiffGraphLimit {
		return nil, status.Error(codes.ResourceExhausted, "Dataset import graph exceeds the online comparison limit")
	}
	d.visiting[key] = true
	defer delete(d.visiting, key)
	entries, err := d.bucket([][]byte{[]byte("dsr"), hash}, nil)
	if err != nil {
		return nil, fmt.Errorf("DatasetRevision %s is unavailable: %w", fullHashText(hash), err)
	}
	node := &branchDiffNode{revision: bytes.Clone(hash), direct: map[uuid.UUID][]byte{}, flat: map[uuid.UUID][]byte{}, closure: map[uuid.UUID]*branchDiffNode{}}
	for _, entry := range entries {
		if entry.IsBucket || entry.ValueSize != 32 || len(entry.ValuePreview) != 32 {
			return nil, branchDiffFailure("invalid entry in DatasetRevision %s", fullHashText(hash))
		}
		switch {
		case bytes.Equal(entry.Key, []byte{0}):
			node.hash = bytes.Clone(entry.ValuePreview)
		case len(entry.Key) == 17 && (entry.Key[0] == 0 || entry.Key[0] == 1):
			id, _ := uuid.FromBytes(entry.Key[1:])
			if entry.Key[0] == 0 {
				node.direct[id] = bytes.Clone(entry.ValuePreview)
			} else {
				node.flat[id] = bytes.Clone(entry.ValuePreview)
			}
		default:
			return nil, branchDiffFailure("unrecognized DatasetRevision entry %x", entry.Key)
		}
	}
	if len(node.hash) != 32 {
		return nil, branchDiffFailure("DatasetRevision %s has no default NamedGraphRevision", fullHashText(hash))
	}
	d.nodes[key] = node
	merge := func(id uuid.UUID, imported *branchDiffNode) error {
		if old := node.closure[id]; old != nil && !bytes.Equal(old.revision, imported.revision) {
			return branchDiffFailure("NamedGraph %s resolves to conflicting Revisions", id)
		}
		if node.closure[id] == nil {
			d.closures++
		}
		if d.closures > branchDiffEntryLimit {
			return status.Error(codes.ResourceExhausted, "Dataset import expansion exceeds its online limit")
		}
		node.closure[id] = imported
		if len(node.closure) > branchDiffGraphLimit {
			return status.Error(codes.ResourceExhausted, "too many imported NamedGraphs")
		}
		return nil
	}
	for id, rev := range node.direct {
		child, err := d.revision(rev, depth+1)
		if err != nil {
			return nil, err
		}
		if err := merge(id, child); err != nil {
			return nil, err
		}
		for nestedID, nested := range child.closure {
			if err := merge(nestedID, nested); err != nil {
				return nil, err
			}
		}
	}
	if len(node.flat) != len(node.closure) {
		return nil, branchDiffFailure("DSR_FLAT_IMPORT_MISMATCH at %s", fullHashText(hash))
	}
	ids := make([]uuid.UUID, 0, len(node.flat))
	for id, rev := range node.flat {
		if child := node.closure[id]; child == nil || !bytes.Equal(child.hash, rev) {
			return nil, branchDiffFailure("DSR_FLAT_IMPORT_MISMATCH at %s for %s", fullHashText(hash), id)
		}
		ids = append(ids, id)
	}
	// Verify the stored DatasetRevision fingerprint using the existing wire layout.
	sort.Slice(ids, func(i, j int) bool { return bytes.Compare(ids[i][:], ids[j][:]) < 0 })
	fingerprint := sha256.New()
	_, _ = fingerprint.Write(node.hash)
	for _, id := range ids {
		_, _ = fingerprint.Write(node.flat[id])
	}
	if !bytes.Equal(fingerprint.Sum(nil), hash) {
		return nil, branchDiffFailure("DatasetRevision %s does not match its Hash", fullHashText(hash))
	}
	return node, nil
}

func (d *branchDiffReader) iri(id uuid.UUID, hash []byte) (string, error) {
	if bytes.Equal(hash, make([]byte, 32)) {
		return "", branchDiffFailure("NamedGraph %s is deleted in a referenced DatasetRevision", id)
	}
	iri := d.headers[string(hash)]
	if iri == "" {
		header, err := d.value([][]byte{[]byte("ngr")}, hash, 512)
		if err != nil {
			return "", err
		}
		iri = inspectionNamedGraphIRI(header.Data)
		if iri == "" && header.TotalSize > int64(len(header.Data)) {
			header, err = d.value([][]byte{[]byte("ngr")}, hash, (64<<10)+18)
			if err != nil {
				return "", err
			}
			iri = inspectionNamedGraphIRI(header.Data)
		}
		if iri == "" {
			return "", branchDiffFailure("NamedGraphRevision %s has an invalid SST header", fullHashText(hash))
		}
		d.headers[string(hash)] = iri
	}
	actual := uuid.NewSHA1(uuid.NameSpaceURL, []byte(strings.TrimSuffix(iri, "#")))
	if text, ok := strings.CutPrefix(iri, "urn:uuid:"); ok {
		var err error
		actual, err = uuid.Parse(strings.TrimSuffix(text, "#"))
		if err != nil {
			return "", branchDiffFailure("invalid NamedGraph IRI %s", iri)
		}
	}
	if actual != id {
		return "", branchDiffFailure("NamedGraph IRI %s does not match Dataset ID %s", iri, id)
	}
	return iri, nil
}

func (d *branchDiffReader) overview(id uuid.UUID, from, to branchDiffTip) (*branchDiffOverview, error) {
	load := func(tip branchDiffTip) (map[uuid.UUID]*branchDiffNode, error) {
		hash, _ := decodeInspectionKey(tip.Revision, "hash")
		node, err := d.revision(hash, 0)
		if err != nil {
			return nil, err
		}
		result := make(map[uuid.UUID]*branchDiffNode, len(node.closure)+1)
		for imported, child := range node.closure {
			result[imported] = child
		}
		if child := result[id]; child != nil {
			return nil, branchDiffFailure("Dataset %s imports itself", id)
		}
		result[id] = node
		return result, nil
	}
	a, err := load(from)
	if err != nil {
		return nil, err
	}
	b, err := load(to)
	if err != nil {
		return nil, err
	}
	iris := make(map[uuid.UUID]string)
	for _, graphs := range []map[uuid.UUID]*branchDiffNode{a, b} {
		for graphID, node := range graphs {
			iri, err := d.iri(graphID, node.hash)
			if err != nil {
				return nil, err
			}
			if old := iris[graphID]; old != "" && old != iri {
				return nil, branchDiffFailure("NamedGraph identity differs between snapshots")
			}
			iris[graphID] = iri
		}
	}
	result := &branchDiffOverview{Transaction: strconv.FormatUint(d.tx, 10), DatasetIRI: iris[id], From: from, To: to, Graphs: make([]branchDiffGraph, 0, len(iris))}
	for graphID, iri := range iris {
		left, right := a[graphID], b[graphID]
		graph := branchDiffGraph{ID: graphID.String(), IRI: iri, Role: "Imported", Status: "unchanged", Imports: make([]branchDiffImport, 0)}
		if graphID == id {
			graph.Role = "Default"
		}
		leftImports, rightImports := map[uuid.UUID][]byte{}, map[uuid.UUID][]byte{}
		if left != nil {
			graph.From, leftImports = fullHashText(left.hash), left.direct
		}
		if right != nil {
			graph.To, rightImports = fullHashText(right.hash), right.direct
		}
		targets := map[uuid.UUID]bool{}
		for target := range leftImports {
			targets[target] = true
		}
		for target := range rightImports {
			targets[target] = true
		}
		for target := range targets {
			old, next := leftImports[target], rightImports[target]
			if bytes.Equal(old, next) {
				continue
			}
			change := branchDiffImport{IRI: iris[target], Status: "changed"}
			if len(old) != 0 {
				change.From = fullHashText(old)
			} else {
				change.Status = "added"
			}
			if len(next) != 0 {
				change.To = fullHashText(next)
			} else {
				change.Status = "removed"
			}
			graph.Imports = append(graph.Imports, change)
		}
		sort.Slice(graph.Imports, func(i, j int) bool { return graph.Imports[i].IRI < graph.Imports[j].IRI })
		switch {
		case left == nil:
			graph.Status = "added"
		case right == nil:
			graph.Status = "removed"
		case graph.From != graph.To:
			graph.Status = "changed"
		case len(graph.Imports) != 0:
			graph.Status = "imports"
		}
		result.Graphs = append(result.Graphs, graph)
	}
	sort.Slice(result.Graphs, func(i, j int) bool {
		if result.Graphs[i].Role != result.Graphs[j].Role {
			return result.Graphs[i].Role == "Default"
		}
		return result.Graphs[i].IRI < result.Graphs[j].IRI
	})
	return result, nil
}

func (d *branchDiffReader) sst(hash []byte) ([]byte, error) {
	request := &bboltproto.ReadValueRequest{Path: [][]byte{[]byte("ngr")}, Key: hash, Limit: 1 << 20, ExpectedTransactionId: d.tx}
	var data bytes.Buffer
	var total int64
	for {
		reply, err := d.server.ttlChunk(d.ctx, d.source, d.generation, request)
		if err != nil {
			return nil, err
		}
		end := request.Offset + int64(len(reply.Data))
		if reply.TransactionId != d.tx || reply.TotalSize < end || len(reply.Data) > int(request.Limit) || request.Offset > 0 && reply.TotalSize != total || !(reply.NextOffset == 0 && end == reply.TotalSize || reply.NextOffset == end && end > request.Offset && end < reply.TotalSize) {
			return nil, status.Error(codes.Aborted, "invalid or inconsistent NamedGraphRevision read")
		}
		if reply.TotalSize > branchDiffSSTLimit {
			return nil, status.Error(codes.ResourceExhausted, "NamedGraphRevision exceeds the 16 MiB online Diff limit")
		}
		total = reply.TotalSize
		_, _ = data.Write(reply.Data)
		if reply.NextOffset == 0 {
			break
		}
		request.Offset = reply.NextOffset
	}
	sum := sha256.Sum256(data.Bytes())
	if !bytes.Equal(sum[:], hash) {
		return nil, branchDiffFailure("NamedGraphRevision %s does not match its Hash", fullHashText(hash))
	}
	return data.Bytes(), nil
}

type branchDiffCache struct {
	mu     sync.Mutex
	key    string
	result *branchDiffRows
}

func (c *branchDiffCache) clear() { c.mu.Lock(); c.key, c.result = "", nil; c.mu.Unlock() }

func (s *explorerServer) compareBranches(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	query := r.URL.Query()
	id, err := uuid.Parse(query.Get("dataset"))
	tx, txErr := strconv.ParseUint(query.Get("tx"), 10, 64)
	if err != nil || txErr != nil || tx == 0 {
		writeError(w, http.StatusBadRequest, errors.New("Dataset UUID and current read transaction are required"))
		return
	}
	s.mu.RLock()
	source, generation := s.source, s.sourceGeneration
	valid := source != "" && query.Get("source") == source && (s.isRemote || s.db != nil)
	s.mu.RUnlock()
	if !valid {
		writeError(w, http.StatusConflict, errors.New("Repository selection changed; reload the Dataset"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	d := &branchDiffReader{server: s, ctx: ctx, source: source, generation: generation, tx: tx, nodes: map[string]*branchDiffNode{}, visiting: map[string]bool{}, headers: map[string]string{}}
	if query.Get("action") == "branches" {
		branches, err := d.branches(id)
		if err != nil {
			writeInspectionError(w, err)
			return
		}
		writeJSON(w, map[string]any{"branches": branches, "transactionId": strconv.FormatUint(d.tx, 10)})
		return
	}
	detail := query.Get("action") == "detail"
	if !detail && query.Get("action") != "overview" {
		writeError(w, http.StatusBadRequest, errors.New("unknown Branch comparison action"))
		return
	}
	if detail && (query.Get("fromCommit") == "" || query.Get("toCommit") == "") || !detail && (query.Get("from") == "" || query.Get("to") == "") {
		writeError(w, http.StatusBadRequest, errors.New("both comparison endpoints are required"))
		return
	}
	from, err := d.tip(id, query.Get("from"), query.Get("fromCommit"))
	if err != nil {
		writeInspectionError(w, err)
		return
	}
	to, err := d.tip(id, query.Get("to"), query.Get("toCommit"))
	if err != nil {
		writeInspectionError(w, err)
		return
	}
	cacheKey := fmt.Sprintf("%d/%s/%d/%s/%s/%s/%s", generation, source, tx, id, from.Commit, to.Commit, query.Get("graph"))
	if detail {
		// The focused Commit reads above recheck both authorization and snapshot,
		// even when returning cached rows or downloading a previously computed Diff.
		s.branchDiff.mu.Lock()
		var cached *branchDiffRows
		if s.branchDiff.key == cacheKey {
			cached = s.branchDiff.result
		}
		s.branchDiff.mu.Unlock()
		if cached != nil {
			writeBranchDiffRows(w, r, cached)
			return
		}
	}
	// Share TTL's cancellable single-worker queue to bound total Explorer work.
	release, err := s.ttl.acquire(ctx, cancel)
	if err != nil {
		writeInspectionError(w, status.FromContextError(err).Err())
		return
	}
	defer release()
	overview, err := d.overview(id, from, to)
	if err != nil {
		writeInspectionError(w, err)
		return
	}
	if !detail {
		writeJSON(w, overview)
		return
	}
	var graph *branchDiffGraph
	for i := range overview.Graphs {
		if overview.Graphs[i].ID == query.Get("graph") {
			graph = &overview.Graphs[i]
			break
		}
	}
	if graph == nil {
		writeError(w, http.StatusNotFound, errors.New("NamedGraph is not part of these Dataset snapshots"))
		return
	}
	rows := &branchDiffRows{Graph: *graph, Transaction: overview.Transaction, From: from, To: to, Rows: make([]branchDiffRow, 0)}
	if graph.From != "" && graph.To != "" && graph.From != graph.To {
		aHash, _ := decodeInspectionKey(graph.From, "hash")
		bHash, _ := decodeInspectionKey(graph.To, "hash")
		a, readErr := d.sst(aHash)
		if readErr != nil {
			writeInspectionError(w, readErr)
			return
		}
		b, readErr := d.sst(bHash)
		if readErr != nil {
			writeInspectionError(w, readErr)
			return
		}
		rows.Rows, err = renderBranchDiff(ctx, a, b)
		if err != nil {
			writeError(w, http.StatusUnprocessableEntity, err)
			return
		}
	}
	if ctx.Err() != nil {
		writeInspectionError(w, status.FromContextError(ctx.Err()).Err())
		return
	}
	s.mu.RLock()
	current := s.source == source && s.sourceGeneration == generation
	if current {
		s.branchDiff.mu.Lock()
		s.branchDiff.key, s.branchDiff.result = cacheKey, rows
		s.branchDiff.mu.Unlock()
	}
	s.mu.RUnlock()
	if !current {
		writeError(w, http.StatusConflict, errors.New("Repository selection changed"))
		return
	}
	writeBranchDiffRows(w, r, rows)
}
