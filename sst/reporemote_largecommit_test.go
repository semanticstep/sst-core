// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/semanticstep/sst-core/bboltproto"
	"github.com/semanticstep/sst-core/sstauth"
	"github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/mapping"
	"github.com/blevesearch/bleve/v2/search/query"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

// commitTraffic counts what a client sends through CreateCommitStream and CreateCommit.
type commitTraffic struct {
	streams, unaryCommits atomic.Int32
	contentBytes          atomic.Int64
	storedGraphs          atomic.Int32
}

func (c *commitTraffic) reset() {
	c.streams.Store(0)
	c.unaryCommits.Store(0)
	c.contentBytes.Store(0)
	c.storedGraphs.Store(0)
}

type commitCountingStream struct {
	grpc.ClientStream
	traffic *commitTraffic
}

func (s commitCountingStream) SendMsg(m any) error {
	if part, ok := m.(*bboltproto.CreateCommitPart); ok {
		s.traffic.contentBytes.Add(int64(len(part.GetNamedGraphChunk().GetContent())))
		s.traffic.storedGraphs.Add(int32(len(part.GetRequest().GetStoredNamedGraphs())))
	}
	return s.ClientStream.SendMsg(m)
}

func largeGraphServerConfig(t *testing.T) *RepositoryServerConfig {
	return &RepositoryServerConfig{
		RepoDir: filepath.Join(t.TempDir(), "repo"),
		DeriveInfo: &SSTDeriveInfo{
			DerivePackageName: "large-graph-test", DerivePackageVersion: "1",
			DefaultIndexMapping: func() *mapping.IndexMappingImpl { return bleve.NewIndexMapping() },
			DeriveDocuments: func(_ Repository, graph NamedGraph) (string, map[string]interface{}, []query.Query, error) {
				return graph.ID().String(), map[string]interface{}{"label": "test"}, nil, nil
			},
		},
	}
}

func serveLargeGraphRepository(t *testing.T, config *RepositoryServerConfig) string {
	server, err := NewServer(config)
	require.NoError(t, err)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.GracefulStopAndClose() })
	return listener.Addr().String()
}

// serveRepositoryWith serves a local Repository without the named streaming RPCs, as an older server would.
func serveRepositoryWith(t *testing.T, without []string, opts ...grpc.ServerOption) string {
	repo, err := CreateLocalRepository(filepath.Join(t.TempDir(), "repo"), "default@semanticstep.net", "default", true)
	require.NoError(t, err)
	server := grpc.NewServer(opts...)
	register := func(desc grpc.ServiceDesc, impl any) {
		desc.Streams = slices.DeleteFunc(slices.Clone(desc.Streams), func(d grpc.StreamDesc) bool {
			return slices.Contains(without, d.StreamName)
		})
		server.RegisterService(&desc, impl)
	}
	register(bboltproto.DatasetService_ServiceDesc, &datasetServiceServer{r: repo, TimeNow: time.Now})
	register(bboltproto.RefService_ServiceDesc, &refServiceServer{R: repo})
	register(bboltproto.CommitService_ServiceDesc, &commitServiceServer{r: repo})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() {
		server.GracefulStop()
		_ = repo.Close()
	})
	return listener.Addr().String()
}

func dialLargeCommitRepository(t *testing.T, address string) (*remoteRepository, *commitTraffic) {
	traffic := &commitTraffic{}
	countStreams := grpc.WithChainStreamInterceptor(func(
		ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, streamer grpc.Streamer, opts ...grpc.CallOption,
	) (grpc.ClientStream, error) {
		stream, err := streamer(ctx, desc, cc, method, opts...)
		if !strings.HasSuffix(method, "/CreateCommitStream") {
			return stream, err
		}
		traffic.streams.Add(1)
		return commitCountingStream{stream, traffic}, err
	})
	countUnary := grpc.WithChainUnaryInterceptor(func(
		ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption,
	) error {
		if strings.HasSuffix(method, "/CreateCommit") {
			traffic.unaryCommits.Add(1)
		}
		return invoker(ctx, method, req, reply, cc, opts...)
	})
	r, err := dialRepository(address, []grpc.DialOption{
		grpc.WithTransportCredentials(insecure.NewCredentials()), countStreams, countUnary,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	return r, traffic
}

// largeGraph adds a NamedGraph of about 3.5 MB per 48000 nodes.
func largeGraph(stage Stage, nodes int) NamedGraph {
	graph := stage.CreateNamedGraph(IRI("urn:uuid:" + uuid.NewString()))
	label := graph.CreateIRINode("label")
	for i := range nodes {
		graph.CreateIRINode(fmt.Sprintf("n%d", i)).AddStatement(label, String(fmt.Sprintf("a literal that makes the graph outgrow one gRPC message %d", i)))
	}
	return graph
}

func checkoutDataset(t *testing.T, r Repository, iri IRI) Stage {
	dataset, err := r.Dataset(context.Background(), iri)
	require.NoError(t, err)
	stage, err := dataset.CheckoutBranch(context.Background(), DefaultBranch, DefaultTriplexMode)
	require.NoError(t, err)
	return stage
}

// Commits larger than the server's 10 MB message limit reach a remote Repository, and a
// commit sends only the content the Repository does not already store.
func Test_remoteCommit_LargeStage(t *testing.T) {
	ctx := context.Background()

	t.Run("one large commit", func(t *testing.T) {
		r, traffic := dialLargeCommitRepository(t, serveLargeGraphRepository(t, largeGraphServerConfig(t)))
		stage := r.OpenStage(DefaultTriplexMode)
		root := stage.CreateNamedGraph(IRI("urn:uuid:" + uuid.NewString()))
		for range 3 {
			require.NoError(t, root.AddImport(largeGraph(stage, 70000)))
		}
		_, _, err := stage.Commit(ctx, "15 MB", DefaultBranch)
		require.NoError(t, err)
		require.Greater(t, traffic.contentBytes.Load(), int64(10<<20), "more than the server accepts in one message")

		datasets, err := r.Datasets(ctx)
		require.NoError(t, err)
		require.Len(t, datasets, 4)
	})

	t.Run("edit beside a large closure", func(t *testing.T) {
		r, traffic := dialLargeCommitRepository(t, serveLargeGraphRepository(t, largeGraphServerConfig(t)))
		stage := r.OpenStage(DefaultTriplexMode)
		root := stage.CreateNamedGraph(IRI("urn:uuid:" + uuid.NewString()))
		root.CreateIRINode("root").AddStatement(root.CreateIRINode("label"), String("root"))
		_, _, err := stage.Commit(ctx, "root", DefaultBranch)
		require.NoError(t, err)
		parts := map[IRI]int{}
		for range 4 {
			stage := checkoutDataset(t, r, root.IRI())
			part := largeGraph(stage, 48000)
			parts[part.IRI()] = part.IRINodeCount()
			require.NoError(t, stage.NamedGraph(root.IRI()).AddImport(part))
			traffic.reset()
			_, _, err = stage.Commit(ctx, "add part", DefaultBranch)
			require.NoError(t, err)
			require.Less(t, traffic.contentBytes.Load(), int64(4<<20), "only the new part and the root are sent")
		}

		stage = checkoutDataset(t, r, root.IRI())
		edited := stage.NamedGraph(root.IRI())
		edited.CreateIRINode("edit").AddStatement(edited.CreateIRINode("edited"), String("edit"))
		traffic.reset()
		_, _, err = stage.Commit(ctx, "edit root", DefaultBranch)
		require.NoError(t, err)
		require.Less(t, traffic.contentBytes.Load(), int64(64<<10), "only the root is sent")
		require.Equal(t, int32(4), traffic.storedGraphs.Load())

		checkedOut := checkoutDataset(t, r, root.IRI())
		require.Len(t, checkedOut.NamedGraphs(), 5)
		require.NotNil(t, checkedOut.NamedGraph(root.IRI()).GetIRINodeByFragment("edit"))
		for part, nodes := range parts {
			require.Equal(t, nodes, checkedOut.NamedGraph(part).IRINodeCount(), "a part sent by hash keeps its content")
		}
	})

	t.Run("server without CreateCommitStream", func(t *testing.T) {
		r, traffic := dialLargeCommitRepository(t, serveRepositoryWith(t, []string{"CreateCommitStream"}))
		stage := r.OpenStage(DefaultTriplexMode)
		graph := stage.CreateNamedGraph(IRI("urn:uuid:" + uuid.NewString()))
		graph.CreateIRINode("node").AddStatement(graph.CreateIRINode("label"), String("small"))
		_, _, err := stage.Commit(ctx, "small", DefaultBranch)
		require.NoError(t, err)
		require.Equal(t, int32(1), traffic.streams.Load())
		require.Equal(t, int32(1), traffic.unaryCommits.Load())

		checkedOut := checkoutDataset(t, r, graph.IRI())
		require.NotNil(t, checkedOut.NamedGraph(graph.IRI()).GetIRINodeByFragment("node"))
	})

	t.Run("revision checked out from another Repository", func(t *testing.T) {
		source, _ := dialLargeCommitRepository(t, serveLargeGraphRepository(t, largeGraphServerConfig(t)))
		target, traffic := dialLargeCommitRepository(t, serveLargeGraphRepository(t, largeGraphServerConfig(t)))
		stage := target.OpenStage(DefaultTriplexMode)
		part := largeGraph(stage, 48000)
		_, _, err := stage.Commit(ctx, "target part", DefaultBranch)
		require.NoError(t, err)
		stage = source.OpenStage(DefaultTriplexMode)
		graph := stage.CreateNamedGraph(IRI("urn:uuid:" + uuid.NewString()))
		graph.CreateIRINode("node").AddStatement(graph.CreateIRINode("label"), String("from source"))
		_, _, err = stage.Commit(ctx, "source", DefaultBranch)
		require.NoError(t, err)

		stage = checkoutDataset(t, target, part.IRI())
		_, err = stage.MoveAndMerge(ctx, checkoutDataset(t, source, graph.IRI()))
		require.NoError(t, err)
		traffic.reset()
		_, _, err = stage.Commit(ctx, "into target", DefaultBranch)
		require.NoError(t, err)
		require.Equal(t, int32(1), traffic.streams.Load(), "the moved graph is modified, so it is sent at once")
		require.Equal(t, int32(1), traffic.storedGraphs.Load(), "the target's part stays stored")
		require.Less(t, traffic.contentBytes.Load(), int64(64<<10), "only the source's graph is sent")

		checkedOut := checkoutDataset(t, target, graph.IRI())
		require.NotNil(t, checkedOut.NamedGraph(graph.IRI()).GetIRINodeByFragment("node"))
	})

	t.Run("unmodified revision the Repository does not store", func(t *testing.T) {
		source, _ := dialLargeCommitRepository(t, serveLargeGraphRepository(t, largeGraphServerConfig(t)))
		target, traffic := dialLargeCommitRepository(t, serveLargeGraphRepository(t, largeGraphServerConfig(t)))
		stage := source.OpenStage(DefaultTriplexMode)
		graph := stage.CreateNamedGraph(IRI("urn:uuid:" + uuid.NewString()))
		graph.CreateIRINode("node").AddStatement(graph.CreateIRINode("label"), String("from source"))
		_, _, err := stage.Commit(ctx, "source", DefaultBranch)
		require.NoError(t, err)

		stage = checkoutDataset(t, source, graph.IRI())
		stage.AlignHistory(target.OpenStage(DefaultTriplexMode))
		added := stage.CreateNamedGraph(IRI("urn:uuid:" + uuid.NewString()))
		added.CreateIRINode("added").AddStatement(added.CreateIRINode("label"), String("in target"))
		traffic.reset()
		_, _, err = stage.Commit(ctx, "into target", DefaultBranch)
		require.NoError(t, err)
		require.Equal(t, int32(2), traffic.streams.Load(), "the source's revision is claimed stored, then sent")
		require.Equal(t, int32(1), traffic.storedGraphs.Load())

		checkedOut := checkoutDataset(t, target, added.IRI())
		require.NotNil(t, checkedOut.NamedGraph(added.IRI()).GetIRINodeByFragment("added"))
	})

	t.Run("commit over the server's limit", func(t *testing.T) {
		config := largeGraphServerConfig(t)
		config.MaxCommitBytes = 1 << 20
		r, _ := dialLargeCommitRepository(t, serveLargeGraphRepository(t, config))
		stage := r.OpenStage(DefaultTriplexMode)
		largeGraph(stage, 48000)
		_, _, err := stage.Commit(ctx, "too large", DefaultBranch)
		require.ErrorIs(t, err, ErrQuotaExceeded)

		datasets, err := r.Datasets(ctx)
		require.NoError(t, err)
		require.Empty(t, datasets)
	})

	t.Run("stored revisions count toward the server's limit", func(t *testing.T) {
		config := largeGraphServerConfig(t)
		config.MaxCommitBytes = 4 << 20
		r, _ := dialLargeCommitRepository(t, serveLargeGraphRepository(t, config))
		stage := r.OpenStage(DefaultTriplexMode)
		part := largeGraph(stage, 48000)
		var content bytes.Buffer
		require.NoError(t, part.SstWrite(&content))
		_, _, err := stage.Commit(ctx, "part", DefaultBranch)
		require.NoError(t, err)

		stored := sha256.Sum256(content.Bytes())
		_, err = r.createCommitStream(ctx, &bboltproto.CreateCommitRequest{
			RefName:           &bboltproto.RefName{RefName: &bboltproto.RefName_Branch{Branch: DefaultBranch}},
			NamedGraphs:       [][]byte{make([]byte, 1<<20)},
			StoredNamedGraphs: [][]byte{stored[:]},
			Message:           "over the limit",
		}, sendContents(nil), nil)
		require.Equal(t, codes.ResourceExhausted, status.Code(err), err)
	})

	t.Run("malformed requests", func(t *testing.T) {
		r, _ := dialLargeCommitRepository(t, serveLargeGraphRepository(t, largeGraphServerConfig(t)))
		branch := &bboltproto.RefName{RefName: &bboltproto.RefName_Branch{Branch: DefaultBranch}}
		var complete bytes.Buffer
		require.NoError(t, largeGraph(OpenStage(DefaultTriplexMode), 100).SstWrite(&complete))
		truncated := complete.Bytes()[:complete.Len()/2]
		for name, c := range map[string]struct {
			req         *bboltproto.CreateCommitRequest
			namedGraphs [][]byte
		}{
			"no ref_name":        {req: &bboltproto.CreateCommitRequest{Message: "m"}},
			"unreadable content": {req: &bboltproto.CreateCommitRequest{RefName: branch, Message: "m"}, namedGraphs: [][]byte{[]byte("not a NamedGraph")}},
			"truncated content":  {req: &bboltproto.CreateCommitRequest{RefName: branch, Message: "m"}, namedGraphs: [][]byte{truncated}},
			"short stored hash":  {req: &bboltproto.CreateCommitRequest{RefName: branch, Message: "m", StoredNamedGraphs: [][]byte{{1, 2, 3}}}},
			"stored hash twice":  {req: &bboltproto.CreateCommitRequest{RefName: branch, Message: "m", StoredNamedGraphs: [][]byte{make([]byte, 32), make([]byte, 32)}}},
		} {
			t.Run(name, func(t *testing.T) {
				_, err := r.createCommitStream(ctx, c.req, sendContents(c.namedGraphs), nil)
				require.Equal(t, codes.InvalidArgument, status.Code(err), err)
			})
		}

		t.Run("size beyond int64", func(t *testing.T) {
			stream, err := r.commitClient.CreateCommitStream(ctx)
			require.NoError(t, err)
			require.NoError(t, stream.Send(&bboltproto.CreateCommitPart{Part: &bboltproto.CreateCommitPart_Request{
				Request: &bboltproto.CreateCommitRequest{RefName: branch, Message: "m"},
			}}))
			require.NoError(t, stream.Send(&bboltproto.CreateCommitPart{Part: &bboltproto.CreateCommitPart_NamedGraphChunk{
				NamedGraphChunk: &bboltproto.NamedGraphChunk{Content: []byte("not a NamedGraph"), Last: true, Size: 1 << 63},
			}}))
			_, err = stream.CloseAndRecv()
			require.Equal(t, codes.InvalidArgument, status.Code(err), err)
		})

		t.Run("unreadable content refused before its end", func(t *testing.T) {
			stream, err := r.commitClient.CreateCommitStream(ctx)
			require.NoError(t, err)
			require.NoError(t, stream.Send(&bboltproto.CreateCommitPart{Part: &bboltproto.CreateCommitPart_Request{
				Request: &bboltproto.CreateCommitRequest{RefName: branch, Message: "m"},
			}}))
			const chunks = 2048
			sent := 0
			for ; sent < chunks; sent++ {
				if err := stream.Send(&bboltproto.CreateCommitPart{Part: &bboltproto.CreateCommitPart_NamedGraphChunk{
					NamedGraphChunk: &bboltproto.NamedGraphChunk{Content: make([]byte, 64<<10)},
				}}); err != nil {
					break
				}
			}
			_, err = stream.CloseAndRecv()
			require.Equal(t, codes.InvalidArgument, status.Code(err), err)
			require.Less(t, sent, chunks, "the server stops taking chunks once their content proves unreadable")
		})

		t.Run("unterminated content", func(t *testing.T) {
			stream, err := r.commitClient.CreateCommitStream(ctx)
			require.NoError(t, err)
			require.NoError(t, stream.Send(&bboltproto.CreateCommitPart{Part: &bboltproto.CreateCommitPart_Request{
				Request: &bboltproto.CreateCommitRequest{RefName: branch, Message: "m"},
			}}))
			require.NoError(t, stream.Send(&bboltproto.CreateCommitPart{Part: &bboltproto.CreateCommitPart_NamedGraphChunk{
				NamedGraphChunk: &bboltproto.NamedGraphChunk{Content: []byte("partial")},
			}}))
			_, err = stream.CloseAndRecv()
			require.Equal(t, codes.InvalidArgument, status.Code(err), err)
		})
	})

	t.Run("one graph sent twice is stored merged", func(t *testing.T) {
		repo, err := CreateLocalRepository(filepath.Join(t.TempDir(), "repo"), "default@semanticstep.net", "default", true)
		require.NoError(t, err)
		t.Cleanup(func() { _ = repo.Close() })
		iri := IRI("urn:uuid:" + uuid.NewString())
		contents := make([][]byte, 0, 2)
		for _, fragment := range []string{"first", "second"} {
			graph := OpenStage(DefaultTriplexMode).CreateNamedGraph(iri)
			graph.CreateIRINode(fragment).AddStatement(graph.CreateIRINode("label"), String(fragment))
			var content bytes.Buffer
			require.NoError(t, graph.SstWrite(&content))
			contents = append(contents, content.Bytes())
		}
		id := uuid.MustParse(strings.TrimPrefix(string(iri), "urn:uuid:"))

		server := &commitServiceServer{r: repo}
		_, err = server.CreateCommit(ctx, &bboltproto.CreateCommitRequest{
			RefName:     &bboltproto.RefName{RefName: &bboltproto.RefName_Branch{Branch: DefaultBranch}},
			NamedGraphs: contents,
			ModifiedNGs: [][]byte{id[:]},
			Message:     "twice",
		})
		require.NoError(t, err)
		checkedOut := checkoutDataset(t, repo, iri).NamedGraph(iri)
		require.NotNil(t, checkedOut.GetIRINodeByFragment("first"))
		require.NotNil(t, checkedOut.GetIRINodeByFragment("second"))
	})

	t.Run("one graph listing a Triple twice is stored with it once", func(t *testing.T) {
		repo, err := CreateLocalRepository(filepath.Join(t.TempDir(), "repo"), "default@semanticstep.net", "default", true)
		require.NoError(t, err)
		t.Cleanup(func() { _ = repo.Close() })
		iri := IRI("urn:uuid:" + uuid.NewString())
		graph := OpenStage(DefaultTriplexMode).CreateNamedGraph(iri)
		graph.CreateIRINode("s").AddStatement(graph.CreateIRINode("p"), String("first value"))
		graph.GetIRINodeByFragment("s").AddStatement(graph.GetIRINodeByFragment("p"), String("other value"))
		var content bytes.Buffer
		require.NoError(t, graph.SstWrite(&content))
		twice := bytes.Replace(content.Bytes(), []byte("other value"), []byte("first value"), 1)
		id := uuid.MustParse(strings.TrimPrefix(string(iri), "urn:uuid:"))

		_, err = (&commitServiceServer{r: repo}).CreateCommit(ctx, &bboltproto.CreateCommitRequest{
			RefName:     &bboltproto.RefName{RefName: &bboltproto.RefName_Branch{Branch: DefaultBranch}},
			NamedGraphs: [][]byte{twice},
			ModifiedNGs: [][]byte{id[:]},
			Message:     "twice",
		})
		require.NoError(t, err)
		checkedOut := checkoutDataset(t, repo, iri).NamedGraph(iri)
		require.Equal(t, []Term{String("first value")}, checkedOut.GetIRINodeByFragment("s").GetObjects(checkedOut.GetIRINodeByFragment("p")))
	})

	t.Run("author from the request", func(t *testing.T) {
		repo, err := CreateLocalRepository(filepath.Join(t.TempDir(), "repo"), "default@semanticstep.net", "default", true)
		require.NoError(t, err)
		t.Cleanup(func() { _ = repo.Close() })
		graph := OpenStage(DefaultTriplexMode).CreateNamedGraph(IRI("urn:uuid:" + uuid.NewString()))
		graph.CreateIRINode("node").AddStatement(graph.CreateIRINode("label"), String("by a user"))
		var content bytes.Buffer
		require.NoError(t, graph.SstWrite(&content))
		id := graph.ID()

		server := &commitServiceServer{r: repo, maxCommitBytes: 1 << 20}
		userCtx := sstauth.ContextWithSstUserInfo(ctx, &sstauth.SstUserInfo{Email: "user@semanticstep.net"})
		response, err := server.CreateCommit(userCtx, &bboltproto.CreateCommitRequest{
			RefName:     &bboltproto.RefName{RefName: &bboltproto.RefName_Branch{Branch: DefaultBranch}},
			NamedGraphs: [][]byte{content.Bytes()},
			ModifiedNGs: [][]byte{id[:]},
			Message:     "by a user",
		})
		require.NoError(t, err)
		details, err := repo.CommitDetails(ctx, []Hash{BytesToHash(response.CommitId)})
		require.NoError(t, err)
		require.Equal(t, "user@semanticstep.net", details[0].Author)
		require.Equal(t, "default@semanticstep.net", repo.(*localFullRepository).authInfo.Email, "the Repository's own author is untouched")
	})
}

// A remote commit replies before the server has indexed it, and a remote search issued afterwards
// waits for that indexing, so it still finds what the commit wrote.
func Test_remoteCommit_RepliesBeforeIndexingAndSearchSeesIt(t *testing.T) {
	ctx := context.Background()
	server, err := NewServer(largeGraphServerConfig(t))
	require.NoError(t, err)
	health := server.repoMap[defaultSuperRepoName].(*localFullRepository).bleveIndex.(*healthAwareIndex)
	blocked := &blockedBatchIndex{preConditionBaseIndex: health.inner, release: make(chan struct{})}
	health.inner = blocked
	var once sync.Once
	release := func() { once.Do(func() { close(blocked.release) }) }
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.GracefulStopAndClose() })
	t.Cleanup(release)
	r, _ := dialLargeCommitRepository(t, listener.Addr().String())

	committed := make(chan error, 1)
	go func() {
		stage := r.OpenStage(DefaultTriplexMode)
		stage.CreateNamedGraph(IRI("urn:uuid:" + uuid.NewString()))
		_, _, err := stage.Commit(ctx, "indexed later", DefaultBranch)
		committed <- err
	}()
	select {
	case err := <-committed:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("the commit waited for the server's indexing")
	}

	searched := make(chan *bleve.SearchResult, 1)
	go func() {
		result, err := r.Bleve().Search(bleve.NewSearchRequest(bleve.NewMatchAllQuery()))
		assert.NoError(t, err)
		searched <- result
	}()
	select {
	case <-searched:
		t.Fatal("the search answered before the commit was indexed")
	case <-time.After(100 * time.Millisecond):
	}
	release()
	require.EqualValues(t, 1, (<-searched).Total)
}
