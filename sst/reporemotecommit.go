// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"slices"
	"sync"

	"github.com/semanticstep/sst-core/bboltproto"
	"github.com/semanticstep/sst-core/sstauth"
	"github.com/google/uuid"
	"go.uber.org/zap"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/protoadapt"
)

type commitServiceServer struct {
	r  Repository
	sr SuperRepository
	repoAccess
	maxCommitBytes int64
	bboltproto.UnimplementedCommitServiceServer
}

// To be Removed/Used
func (s *commitServiceServer) ListCommits(stream bboltproto.CommitService_ListCommitsServer) error {
	GlobalLogger.Debug("gRPC commitServiceServer received ListCommits request")
	panic("not used")
}

func (s *commitServiceServer) GetCommit(stream bboltproto.CommitService_GetCommitServer) error {
	log.Panic("GetCommit is not used, use GetCommitDetailsBatch instead")
	return nil
}

type commitGraph struct {
	id       uuid.UUID
	content  []byte
	arriving *arrivingGraph // Already being read as it arrived; nil for content to read here.
	stored   bool           // Read from the Repository, not received.
}

// arrivingGraph reads one NamedGraph's SST content while its chunks arrive.
type arrivingGraph struct {
	content *arrivingContent
	done    chan struct{}
	graph   NamedGraph
	reading *graphReadingContext
	err     error
}

// readArrivingGraph reads a NamedGraph's content as it arrives, expecting about capacity bytes.
func readArrivingGraph(capacity int) *arrivingGraph {
	a := &arrivingGraph{content: newArrivingContent(capacity), done: make(chan struct{})}
	go func() {
		defer close(a.done)
		a.graph, a.reading, a.err = sstReadBounded(bufio.NewReaderSize(a.content, 64<<10), DefaultTriplexMode, a.content.arrivedAtLeast)
	}()
	return a
}

// failed is the error the read already stopped with, if it did.
func (a *arrivingGraph) failed() error {
	select {
	case <-a.done:
		return a.err
	default:
		return nil
	}
}

// arrivingContent holds a NamedGraph's content as its chunks arrive and is read as an io.Reader, which waits for more.
type arrivingContent struct {
	mu       sync.Mutex
	arrived  sync.Cond
	buf      []byte
	read     int
	complete bool
	err      error
}

func newArrivingContent(capacity int) *arrivingContent {
	c := &arrivingContent{buf: make([]byte, 0, capacity)}
	c.arrived.L = &c.mu
	return c
}

func (c *arrivingContent) add(p []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.buf = append(c.buf, p...)
	c.arrived.Broadcast()
}

// finish marks the content complete and returns it.
func (c *arrivingContent) finish() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.complete = true
	c.arrived.Broadcast()
	return c.buf
}

// abort ends the content with err, for a stream that ends before it is complete.
func (c *arrivingContent) abort(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.complete && c.err == nil {
		c.err = err
		c.arrived.Broadcast()
	}
}

func (c *arrivingContent) Read(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for c.read == len(c.buf) && !c.complete && c.err == nil {
		c.arrived.Wait()
	}
	if c.read < len(c.buf) {
		n := copy(p, c.buf[c.read:])
		c.read += n
		return n, nil
	}
	if c.err != nil {
		return 0, c.err
	}
	return 0, io.EOF
}

// arrivedAtLeast waits until n bytes have arrived or the content is complete, and returns how many have.
func (c *arrivingContent) arrivedAtLeast(n int) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for len(c.buf) < n && !c.complete && c.err == nil {
		c.arrived.Wait()
	}
	return len(c.buf), c.err
}

func (a *arrivingGraph) read() (NamedGraph, *graphReadingContext, error) {
	<-a.done
	return a.graph, a.reading, a.err
}

// namedGraphRevisionResourceType names a missing stored_named_graphs revision in a NotFound status.
const namedGraphRevisionResourceType = "NamedGraphRevision"

const defaultMaxCommitBytes = 512 << 20

func (s *commitServiceServer) commitLimit() int64 {
	return commitBytesLimit(s.maxCommitBytes)
}

func commitBytesLimit(configured int64) int64 {
	if configured > 0 {
		return configured
	}
	return defaultMaxCommitBytes
}

var errCommitStreamEnded = errors.New("the commit stream ended")

func errCommitTooLarge(limit int64) error {
	return status.Errorf(codes.ResourceExhausted, "commit content exceeds %d bytes", limit)
}

func (s *commitServiceServer) CreateCommit(ctx context.Context, request *bboltproto.CreateCommitRequest) (*bboltproto.CreateCommitResponse, error) {
	budget := s.commitLimit()
	for _, content := range request.NamedGraphs {
		budget -= int64(len(content))
	}
	if budget < 0 {
		return nil, errCommitTooLarge(s.commitLimit())
	}
	target, err := s.commitTarget(ctx, request, budget)
	if err != nil {
		return nil, err
	}
	return s.createCommit(ctx, request, target, nil)
}

// commitTarget is what a commit request names, checked before any of its content is read.
type commitTarget struct {
	branch      string
	repo        *localFullRepository
	stored      [][]byte
	storedBytes int64
}

func (s *commitServiceServer) commitTarget(ctx context.Context, request *bboltproto.CreateCommitRequest, budget int64) (commitTarget, error) {
	branchRef, ok := request.GetRefName().GetRefName().(*bboltproto.RefName_Branch)
	if !ok {
		return commitTarget{}, status.Error(codes.InvalidArgument, "CreateCommit needs a branch ref_name")
	}
	if request.Message == "" {
		return commitTarget{}, status.Error(codes.InvalidArgument, ErrEmptyCommitMessage.Error())
	}
	if userInfo := sstauth.SstUserInfoFromContext(ctx); userInfo != nil && userInfo.Email == "" {
		return commitTarget{}, status.Error(codes.InvalidArgument, ErrEmptyCommitAuthor.Error()+": the caller has no email")
	}
	repo, err := commitServiceServerToRepository(s, ctx, request.RepoName)
	if err != nil {
		return commitTarget{}, err
	}
	localRepo, ok := repo.(*localFullRepository)
	if !ok {
		return commitTarget{}, status.Errorf(codes.Internal, "CreateCommit needs a full local Repository, got %T", repo)
	}
	stored, err := storedNamedGraphs(localRepo, request, budget)
	if err != nil {
		return commitTarget{}, err
	}
	target := commitTarget{branch: branchRef.Branch, repo: localRepo, stored: stored}
	for _, content := range stored {
		target.storedBytes += int64(len(content))
	}
	return target, nil
}

func (s *commitServiceServer) CreateCommitStream(stream bboltproto.CommitService_CreateCommitStreamServer) error {
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	request := first.GetRequest()
	if request == nil {
		return status.Error(codes.InvalidArgument, "the first message must carry the commit request")
	}
	if err := s.checkStreamAccess(stream.Context(), sstauth.RepoNameFromRequest(request), "/sst.repository.CommitService/CreateCommitStream"); err != nil {
		return err
	}
	limit := s.commitLimit()
	var received int64
	for _, content := range request.NamedGraphs {
		received += int64(len(content))
	}
	if received > limit {
		return errCommitTooLarge(limit)
	}
	target, err := s.commitTarget(stream.Context(), request, limit-received)
	if err != nil {
		return err
	}
	received += target.storedBytes
	// Each chunked NamedGraph is read as it arrives; what reading allocates waits for content enough to need it.
	arriving := make([]*arrivingGraph, len(request.NamedGraphs))
	var reading *arrivingGraph
	defer func() {
		for _, a := range append(arriving, reading) {
			if a != nil {
				a.content.abort(errCommitStreamEnded)
			}
		}
	}()
	for {
		part, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		chunk := part.GetNamedGraphChunk()
		if chunk == nil {
			return status.Error(codes.InvalidArgument, "only NamedGraph chunks may follow the commit request")
		}
		if reading == nil {
			var capacity int
			if chunk.Size > 0 && chunk.Size <= uint64(limit-received) {
				capacity = int(chunk.Size)
			}
			reading = readArrivingGraph(capacity)
		}
		received += int64(len(chunk.Content))
		if received > limit {
			return errCommitTooLarge(limit)
		}
		if err := reading.failed(); err != nil {
			return status.Errorf(codes.InvalidArgument, "unreadable NamedGraph content: %v", err)
		}
		reading.content.add(chunk.Content)
		if chunk.Last {
			request.NamedGraphs = append(request.NamedGraphs, reading.content.finish())
			arriving = append(arriving, reading)
			reading = nil
		}
	}
	if reading != nil {
		return status.Error(codes.InvalidArgument, "the last NamedGraph chunk is missing")
	}
	response, err := s.createCommit(stream.Context(), request, target, arriving)
	if err != nil {
		return err
	}
	return stream.SendAndClose(response)
}

// storedNamedGraphs reads the request's stored_named_graphs within budget bytes, or fails NotFound
// listing those repo lacks.
func storedNamedGraphs(repo *localFullRepository, request *bboltproto.CreateCommitRequest, budget int64) ([][]byte, error) {
	hashes := make([]Hash, 0, len(request.StoredNamedGraphs))
	seen := make(map[Hash]struct{}, len(request.StoredNamedGraphs))
	for _, stored := range request.StoredNamedGraphs {
		if len(stored) != len(Hash{}) {
			return nil, status.Errorf(codes.InvalidArgument, "a stored NamedGraphRevision hash has %d bytes", len(stored))
		}
		h := BytesToHash(stored)
		if _, duplicate := seen[h]; duplicate {
			return nil, status.Errorf(codes.InvalidArgument, "stored NamedGraphRevision %s is listed twice", h)
		}
		seen[h] = struct{}{}
		hashes = append(hashes, h)
	}
	contents, missing, err := repo.namedGraphRevisionContents(hashes, budget)
	if errors.Is(err, errNamedGraphRevisionsOverBudget) {
		return nil, status.Error(codes.ResourceExhausted, "commit content exceeds the server's limit")
	}
	if err != nil || len(missing) == 0 {
		return contents, err
	}
	notStored := status.Newf(codes.NotFound, "%d stored NamedGraphRevisions are not in the Repository", len(missing))
	details := make([]protoadapt.MessageV1, 0, len(missing))
	for _, h := range missing {
		details = append(details, &errdetails.ResourceInfo{ResourceType: namedGraphRevisionResourceType, ResourceName: h.String()})
	}
	if withDetails, err := notStored.WithDetails(details...); err == nil {
		notStored = withDetails
	}
	return nil, notStored.Err()
}

// createCommit commits request to target; arriving, when set, reads request.NamedGraphs[i] at index i.
func (s *commitServiceServer) createCommit(
	ctx context.Context, request *bboltproto.CreateCommitRequest, target commitTarget, arriving []*arrivingGraph,
) (*bboltproto.CreateCommitResponse, error) {
	GlobalLogger.Debug("CreateCommit request Received")
	namedGraphs := append(request.NamedGraphs, target.stored...)

	// The server's commit runs to completion even when the client goes away, as before.
	commitCtx := context.WithoutCancel(ctx)
	if userInfo := sstauth.SstUserInfoFromContext(ctx); userInfo == nil {
		GlobalLogger.Error("CreateCommit: no UserInfo in context, set to default user")
	} else {
		GlobalLogger.Debug("CreateCommit: user:", zap.String("email", userInfo.Email))
	}

	graphs := make([]commitGraph, 0, len(namedGraphs))
	occurrences := make(map[uuid.UUID]int, len(namedGraphs))
	for i, ngr := range namedGraphs {
		graphID, _, err := sstReadGraphID(bufio.NewReader(bytes.NewReader(ngr)))
		if err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "unreadable NamedGraph content: %v", err)
		}
		occurrences[graphID]++
		g := commitGraph{id: graphID, content: ngr, stored: i >= len(request.NamedGraphs)}
		if i < len(arriving) {
			g.arriving = arriving[i]
		}
		graphs = append(graphs, g)
	}
	slices.SortFunc(graphs, func(a, b commitGraph) int { return bytes.Compare(a.id[:], b.id[:]) })
	readGraphs := make([]*namedGraph, len(graphs))
	readings := make([]*graphReadingContext, len(graphs))
	for i, g := range graphs {
		var ng NamedGraph
		var err error
		if g.arriving != nil {
			ng, readings[i], err = g.arriving.read()
		} else {
			size := len(g.content)
			ng, readings[i], err = sstReadBounded(bufio.NewReader(bytes.NewReader(g.content)), DefaultTriplexMode,
				func(int) (int, error) { return size, nil })
		}
		if err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "unreadable NamedGraph content: %v", err)
		}
		readGraphs[i] = ng.(*namedGraph)
	}
	// Content is stored as received only where SstWrite would write it unchanged; each graph is checked in its own Stage, all at once.
	storable := make([]bool, len(graphs))
	var checks sync.WaitGroup
	for i, g := range graphs {
		if occurrences[g.id] != 1 {
			continue
		}
		if g.stored {
			storable[i] = true
			continue
		}
		checks.Go(func() { storable[i] = sstContentIsCanonical(readGraphs[i], readings[i], g.content) })
	}
	checks.Wait()
	var newStorageStage *stage
	for _, ng := range readGraphs {
		if newStorageStage == nil {
			// Moving the first Stage into an empty one would only relink every node to itself.
			newStorageStage = ng.stage
			newStorageStage.repo = target.repo
		} else if _, err := newStorageStage.moveAndMerge(commitCtx, ng.Stage(), false); err != nil {
			return nil, status.Errorf(codes.Internal, "merging NamedGraph %s: %v", ng.IRI(), err)
		}
	}
	if newStorageStage == nil {
		newStorageStage = target.repo.OpenStage(DefaultTriplexMode).(*stage)
	}
	defer newStorageStage.Close()
	var rebuilt map[*namedGraph]struct{}
	// One canonical graph lists no Triple twice, so only it skips the rebuild that drops repeats.
	if len(readGraphs) > 1 || slices.Contains(storable, false) {
		var err error
		if rebuilt, err = newStorageStage.rebuildDerivedTriplexesDropping(); err != nil {
			return nil, status.Errorf(codes.Internal, "rebuilding the commit Stage: %v", err)
		}
	}

	// correct modified flag
	for _, ng := range newStorageStage.localGraphs {
		ng.flags.modified = false
	}

	for _, modifiedID := range request.ModifiedNGs {
		if _, ok := newStorageStage.localGraphs[uuid.UUID(modifiedID)]; ok {
			newStorageStage.localGraphs[uuid.UUID(modifiedID)].markModified()
		}
	}

	// correct NG and DS Signatures
	for _, NamedGraphSignature := range request.CheckoutNamedGraphSignatures {
		if ng, ok := newStorageStage.localGraphs[uuid.UUID(NamedGraphSignature.NgUuid)]; ok {
			ng.checkedOutNGRevisions = []Hash{Hash(NamedGraphSignature.NgHash)}
		}
	}
	for _, DatasetSignature := range request.CheckoutDatasetSignatures {
		if ng, ok := newStorageStage.localGraphs[uuid.UUID(DatasetSignature.DSUuid)]; ok {
			ng.checkedOutDSRevisions = []Hash{Hash(DatasetSignature.DSHash)}
		}
	}
	for _, checkoutCommitHash := range request.ParentCommitOverrides {
		if ng, ok := newStorageStage.localGraphs[uuid.UUID(checkoutCommitHash.DatasetUuid)]; ok {
			parents := make([]Hash, 0, len(checkoutCommitHash.CommitId)/len(Hash{}))
			for i := 0; i < len(checkoutCommitHash.CommitId); i += len(Hash{}) {
				parents = append(parents, BytesToHash(checkoutCommitHash.CommitId[i:i+len(Hash{})]))
			}
			ng.checkedOutCommits = parents
		}
	}

	// The commit stores each graph as received, unless merging or rebuilding changed it since.
	for i, g := range readGraphs {
		_, changed := rebuilt[g]
		if !changed && storable[i] && newStorageStage.localGraphs[g.id] == g {
			g.cacheSstContent(graphs[i].content)
		}
	}
	newCommitID, modifiedDSIDs, err := newStorageStage.Commit(commitCtx, request.Message, target.branch)
	if err != nil {
		if errors.Is(err, ErrEmptyCommitMessage) || errors.Is(err, ErrEmptyCommitAuthor) {
			return nil, status.Errorf(codes.InvalidArgument, "commit failed: %v", err)
		}
		if errors.Is(err, ErrStageExpired) {
			failure, detailErr := status.New(codes.FailedPrecondition, err.Error()).WithDetails(&errdetails.ErrorInfo{Domain: "sst.repository", Reason: "STAGE_EXPIRED"})
			if detailErr != nil {
				return nil, status.Error(codes.FailedPrecondition, err.Error())
			}
			return nil, failure.Err()
		}
		if errors.Is(err, ErrQuotaExceeded) {
			return nil, status.Errorf(codes.ResourceExhausted, "commit failed: %v", err)
		}
		if errors.Is(err, ErrBranchHasMoved) {
			return nil, status.Errorf(codes.Aborted, "commit failed: %v", err)
		}
		return &bboltproto.CreateCommitResponse{CommitId: newCommitID[:]}, err
	}

	// after commit, return generated NGHashes to GRPC client to update the NG checkedOutNGHash in client side
	checkoutNamedGraphSignatures := make([]*bboltproto.NamedGraphSignature, 0, len(request.ModifiedNGs))
	for _, modifiedID := range request.ModifiedNGs {
		if ng, ok := newStorageStage.localGraphs[uuid.UUID(modifiedID)]; ok {
			lastNGRev := ng.lastCheckedOutNGRevision()
			checkoutNamedGraphSignatures = append(checkoutNamedGraphSignatures, &bboltproto.NamedGraphSignature{
				NgUuid: ng.id[:],
				NgHash: lastNGRev[:],
			})
		}
	}

	checkoutDatasetSignatures := make([]*bboltproto.DatasetSignature, 0, len(modifiedDSIDs))
	for _, modifiedDsID := range modifiedDSIDs {
		if ng, ok := newStorageStage.localGraphs[uuid.UUID(modifiedDsID)]; ok {
			lastDSRev := ng.lastCheckedOutDSRevision()
			checkoutDatasetSignatures = append(checkoutDatasetSignatures, &bboltproto.DatasetSignature{
				DSUuid: ng.id[:],
				DSHash: lastDSRev[:],
			})
		}
	}

	modifiedDatasets := make([][]byte, 0)
	for _, ID := range modifiedDSIDs {
		modifiedDatasets = append(modifiedDatasets, ID[:])
	}

	return &bboltproto.CreateCommitResponse{
		CommitId:                     newCommitID[:],
		CheckoutNamedGraphSignatures: checkoutNamedGraphSignatures,
		CheckoutDatasetSignatures:    checkoutDatasetSignatures,
		ModifiedDatasets:             modifiedDatasets,
	}, nil
}

func (s *commitServiceServer) CompareCommits(ctx context.Context, request *bboltproto.CompareCommitsRequest) (*bboltproto.CompareCommitsResponse, error) {
	GlobalLogger.Debug("gRPC commitServiceServer received CompareCommits request")

	repo, err := commitServiceServerToRepository(s, ctx, request.RepoName)
	if err != nil {
		return nil, err
	}

	commitPairs := make([]datasetCommitPair, 0, len(request.DatasetCommitPair))
	for _, p := range request.DatasetCommitPair {
		dsIDs := make([]uuid.UUID, 0, len(p.DatasetId))
		for _, dsIDBytes := range p.DatasetId {
			dsIDs = append(dsIDs, uuid.UUID(*(*[len(uuid.UUID{})]byte)(dsIDBytes)))
		}
		commitPairs = append(commitPairs, datasetCommitPair{
			DsIDs: dsIDs,
			Pair: [2]Hash{
				Hash(*(*[len(Hash{})]byte)(p.Commit1)),
				Hash(*(*[len(Hash{})]byte)(p.Commit2)),
			},
		})
	}
	commitRel, err := compareCommits(repo, commitPairs)
	if err != nil {
		return nil, err
	}
	relationshipAndCount := make([]byte, 0, len(commitRel)<<1)
	for _, rr := range commitRel {
		relationshipAndCount = append(relationshipAndCount, []byte{byte(rr.Relationship), rr.Count}...)
	}
	return &bboltproto.CompareCommitsResponse{RelationshipAndCount: relationshipAndCount}, nil
}

func (s *commitServiceServer) GetCommitDetailsBatch(
	ctx context.Context,
	req *bboltproto.GetCommitDetailsBatchRequest,
) (*bboltproto.GetCommitDetailsBatchResponse, error) {
	var hashes []Hash
	for _, idBytes := range req.CommitIds {
		if len(idBytes) != 32 {
			continue // skip invalid IDs
		}
		var h Hash
		copy(h[:], idBytes)
		hashes = append(hashes, h)
	}

	repo, err := commitServiceServerToRepository(s, ctx, req.RepoName)
	if err != nil {
		return nil, err
	}

	detailsList, err := repo.CommitDetails(ctx, hashes)
	if err != nil {
		return nil, err
	}

	var protoList []*bboltproto.CommitDetail
	for _, d := range detailsList {
		protoList = append(protoList, commitDetailsToCommitDetailProto(d))
	}

	return &bboltproto.GetCommitDetailsBatchResponse{
		Details: protoList,
	}, nil
}

func (s *commitServiceServer) GetDatasetHistoryPage(
	ctx context.Context,
	req *bboltproto.GetDatasetHistoryPageRequest,
) (*bboltproto.GetDatasetHistoryPageResponse, error) {
	repo, err := commitServiceServerToRepository(s, ctx, req.RepoName)
	if err != nil {
		return nil, err
	}
	localRepo, ok := repo.(*localFullRepository)
	if !ok {
		return nil, status.Error(codes.Unimplemented, "Dataset history requires a full Repository")
	}
	datasetID, err := uuid.FromBytes(req.DatasetUuid)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid Dataset UUID")
	}
	dataset, err := localRepo.datasetByID(ctx, datasetID)
	if err != nil {
		return nil, err
	}
	starts := make([]Hash, 0, len(req.StartCommits))
	for _, encoded := range req.StartCommits {
		if len(encoded) != len(Hash{}) {
			return nil, status.Error(codes.InvalidArgument, "invalid start Commit Hash")
		}
		starts = append(starts, BytesToHash(encoded))
	}
	page, err := dataset.CommitHistoryPage(ctx, DatasetHistoryOptions{
		Starts:   starts,
		PageSize: int(req.PageSize),
		Cursor:   req.Cursor,
	})
	if err != nil {
		if errors.Is(err, ErrCommitNotFound) {
			return nil, status.Error(codes.NotFound, err.Error())
		}
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	response := &bboltproto.GetDatasetHistoryPageResponse{NextCursor: page.NextCursor}
	for _, entry := range page.Entries {
		parents := make([][]byte, 0, len(entry.ParentCommits))
		for _, parent := range entry.ParentCommits {
			parents = append(parents, append([]byte(nil), parent[:]...))
		}
		imports := make(map[string][]byte, len(entry.ImportedDatasetRevisions))
		for importedIRI, revision := range entry.ImportedDatasetRevisions {
			imports[importedIRI.String()] = append([]byte(nil), revision[:]...)
		}
		importedNamedGraphs := make(map[string][]byte, len(entry.ImportedNamedGraphRevisions))
		for importedIRI, revision := range entry.ImportedNamedGraphRevisions {
			importedNamedGraphs[importedIRI.String()] = append([]byte(nil), revision[:]...)
		}
		response.Entries = append(response.Entries, &bboltproto.DatasetHistoryEntry{
			Commit:                      append([]byte(nil), entry.Commit[:]...),
			DatasetRevision:             append([]byte(nil), entry.DatasetRevision[:]...),
			DefaultNamedGraphRevision:   append([]byte(nil), entry.DefaultNamedGraphRevision[:]...),
			ImportedDatasetRevisions:    imports,
			ImportedNamedGraphRevisions: importedNamedGraphs,
			ParentCommits:               parents,
			Author:                      entry.Author,
			Timestamp:                   entry.AuthorDate.Unix(),
			Message:                     entry.Message,
		})
	}
	return response, nil
}

func commitDetailsToCommitDetailProto(details *CommitDetails) *bboltproto.CommitDetail {
	return &bboltproto.CommitDetail{
		CommitId:            details.Commit[:],
		Author:              details.Author,
		Message:             details.Message,
		Timestamp:           details.AuthorDate.Unix(),
		ParentCommits:       convertParentCommits(details.ParentCommits),
		DatasetRevisions:    convertIRIHashMap(details.DatasetRevisions),
		NamedGraphRevisions: convertIRIHashMap(details.NamedGraphRevisions),
	}
}

func convertParentCommits(parents map[IRI][]Hash) map[string]*bboltproto.ParentHashes {
	result := make(map[string]*bboltproto.ParentHashes)
	for iri, hashes := range parents {
		var hashBytes [][]byte
		for _, h := range hashes {
			hashCopy := make([]byte, 32)
			copy(hashCopy, h[:])
			hashBytes = append(hashBytes, hashCopy)
		}
		result[string(iri)] = &bboltproto.ParentHashes{
			Hashes: hashBytes,
		}
	}
	return result
}

func convertIRIHashMap(m map[IRI]Hash) map[string][]byte {
	out := make(map[string][]byte)
	for k, v := range m {
		b := make([]byte, 32)
		copy(b, v[:])
		out[string(k)] = b
	}
	return out
}

func commitServiceServerToRepository(s *commitServiceServer, ctx context.Context, repoName string) (Repository, error) {
	if repoName == "" {
		repoName = defaultSuperRepoName
	}
	var repo Repository
	var err error

	if s.sr != nil {
		repo, err = s.sr.Get(ctx, repoName)
		if err != nil {
			return nil, err
		}
	} else {
		repo = s.r
	}

	if repo == nil {
		return nil, ErrRepoNotFound
	}

	return repo, nil
}
