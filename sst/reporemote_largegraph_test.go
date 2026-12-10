// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/semanticstep/sst-core/bboltproto"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

// Graphs larger than gRPC's default 4 MB message limit check out over a remote Repository,
// and only the graphs the Dataset imports are sent or downloaded.
func Test_remoteCheckout_LargeGraphs(t *testing.T) {
	address := serveLargeGraphRepository(t, largeGraphServerConfig(t))
	stage := dialCheckoutRepository(t, address, &checkoutTraffic{}).OpenStage(DefaultTriplexMode)
	imported := []NamedGraph{largeGraph(stage, 70000), largeGraph(stage, 70000), largeGraph(stage, 20000)}
	unrelated := largeGraph(stage, 70000)
	root := stage.CreateNamedGraph(IRI("urn:uuid:" + uuid.NewString()))
	root.CreateIRINode("root").AddStatement(root.CreateIRINode("label"), String("root"))
	nodes := map[IRI]int{root.IRI(): root.IRINodeCount()}
	for _, graph := range imported {
		require.NoError(t, root.AddImport(graph))
		nodes[graph.IRI()] = graph.IRINodeCount()
	}
	require.Greater(t, sstSize(t, imported[0]), 4<<20)
	require.Less(t, sstSize(t, imported[2]), remoteMaxInlineContent)
	_, _, err := stage.Commit(context.Background(), "large graphs", DefaultBranch)
	require.NoError(t, err)

	traffic := &checkoutTraffic{}
	checkedOut := checkoutDataset(t, dialCheckoutRepository(t, address, traffic), root.IRI())
	for iri, count := range nodes {
		require.Equal(t, count, checkedOut.NamedGraph(iri).IRINodeCount())
	}
	require.Nil(t, checkedOut.NamedGraph(unrelated.IRI()))
	require.Equal(t, int32(4), traffic.revisions.Load(), "only the root and its imports are sent")
	require.Equal(t, int32(2), traffic.downloads.Load(), "only the imports over remoteMaxInlineContent are downloaded")
	chunks := (sstSize(t, imported[0])+1<<20-1)>>20 + (sstSize(t, imported[1])+1<<20-1)>>20
	require.Equal(t, int32(chunks), traffic.chunks.Load(), "downloads arrive in 1 MiB chunks")
	require.ErrorIs(t, traffic.fetchCtx.Load().(context.Context).Err(), context.Canceled, "the fetch stream is released")
}

// One FetchDatasets stream answers several wants, deferring every revision over the first
// max_inline_content_bytes it was given, and refuses a different limit later.
func Test_remoteFetchDatasets_StreamWideInlineLimit(t *testing.T) {
	address := serveLargeGraphRepository(t, largeGraphServerConfig(t))
	r, _ := dialLargeCommitRepository(t, address)
	stage := r.OpenStage(DefaultTriplexMode)
	shared, second := largeGraph(stage, 48000), largeGraph(stage, 48000)
	rootA, rootB := stage.CreateNamedGraph(IRI(uuid.New().URN())), stage.CreateNamedGraph(IRI(uuid.New().URN()))
	require.NoError(t, rootA.AddImport(shared))
	require.NoError(t, rootB.AddImport(shared))
	require.NoError(t, rootB.AddImport(second))
	_, _, err := stage.Commit(context.Background(), "two roots", DefaultBranch)
	require.NoError(t, err)
	want := func(graph NamedGraph, maxInline uint64) *bboltproto.DatasetInquiry {
		inq := wantDatasetInquiry(graph.ID(), "")
		inq.MaxInlineContentBytes = maxInline
		return inq
	}
	fetch := func(inquiries ...*bboltproto.DatasetInquiry) ([]*bboltproto.DatasetObject, error) {
		stream, err := r.dsClient.FetchDatasets(context.Background())
		require.NoError(t, err)
		for _, inq := range inquiries {
			require.NoError(t, stream.Send(inq))
		}
		require.NoError(t, stream.CloseSend())
		var objects []*bboltproto.DatasetObject
		for {
			obj, err := stream.Recv()
			if errors.Is(err, io.EOF) {
				return objects, nil
			}
			if err != nil {
				return objects, err
			}
			objects = append(objects, obj)
		}
	}

	t.Run("several wants", func(t *testing.T) {
		objects, err := fetch(want(rootA, remoteMaxInlineContent), want(rootB, 0))
		require.NoError(t, err)
		sent := map[Hash]*bboltproto.NamedGraphRevision{}
		var wanted int
		for _, obj := range objects {
			if revision := obj.GetNamedGraphRevision(); revision != nil {
				hash := BytesToHash(revision.Hash)
				require.NotContains(t, sent, hash, "each revision is sent once")
				sent[hash] = revision
			}
			if obj.GetWantedDatasetNoCommitParents() != nil {
				wanted++
			}
		}
		require.Equal(t, 2, wanted)
		require.Len(t, sent, 4)
		var deferred int
		for hash, revision := range sent {
			if !revision.ContentDeferred {
				continue
			}
			deferred++
			var content bytes.Buffer
			require.NoError(t, r.ExtractSstFile(context.Background(), hash, &content))
			require.Equal(t, uint64(content.Len()), revision.ContentSize)
		}
		require.Equal(t, 2, deferred, "the second want's own large import is deferred too")
	})

	t.Run("a different limit", func(t *testing.T) {
		_, err := fetch(want(rootA, remoteMaxInlineContent), want(rootB, remoteMaxInlineContent/2))
		require.Equal(t, codes.InvalidArgument, status.Code(err), err)
	})
}

// A server that predates max_inline_content_bytes sends every revision inline, and a checkout of a
// graph that fits gRPC's limit still succeeds.
func Test_remoteCheckout_ServerWithoutDeferral(t *testing.T) {
	ignoreInlineLimit := grpc.StreamInterceptor(func(srv any, ss grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		return handler(srv, inquiryRewritingStream{ss})
	})
	address := serveRepositoryWith(t, nil, ignoreInlineLimit)
	stage := dialCheckoutRepository(t, address, &checkoutTraffic{}).OpenStage(DefaultTriplexMode)
	imported := largeGraph(stage, 48000)
	require.Greater(t, sstSize(t, imported), remoteMaxInlineContent)
	root := stage.CreateNamedGraph(IRI(uuid.New().URN()))
	require.NoError(t, root.AddImport(imported))
	_, _, err := stage.Commit(context.Background(), "inline", DefaultBranch)
	require.NoError(t, err)

	traffic := &checkoutTraffic{}
	checkedOut := checkoutDataset(t, dialCheckoutRepository(t, address, traffic), root.IRI())
	require.Equal(t, imported.IRINodeCount(), checkedOut.NamedGraph(imported.IRI()).IRINodeCount())
	require.Zero(t, traffic.downloads.Load())
}

// A downloaded graph whose content does not hash to its revision fails the checkout at once,
// cancelling the downloads still running.
func Test_remoteCheckout_CorruptDownload(t *testing.T) {
	var downloads atomic.Int32
	corruptFirstStallRest := grpc.StreamInterceptor(func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		if !strings.HasSuffix(info.FullMethod, "/DownloadNamedGraphRevision") {
			return handler(srv, ss)
		}
		if downloads.Add(1) == 1 {
			return handler(srv, chunkCorruptingStream{ss})
		}
		select {
		case <-ss.Context().Done():
			return ss.Context().Err()
		case <-time.After(20 * time.Second):
			return handler(srv, ss)
		}
	})
	address := serveRepositoryWith(t, nil, corruptFirstStallRest)
	r, _ := dialLargeCommitRepository(t, address)
	stage := r.OpenStage(DefaultTriplexMode)
	root := stage.CreateNamedGraph(IRI(uuid.New().URN()))
	require.NoError(t, root.AddImport(largeGraph(stage, 48000)))
	require.NoError(t, root.AddImport(largeGraph(stage, 48000)))
	_, _, err := stage.Commit(context.Background(), "corrupt", DefaultBranch)
	require.NoError(t, err)

	dataset, err := r.Dataset(context.Background(), root.IRI())
	require.NoError(t, err)
	started := time.Now()
	_, err = dataset.CheckoutBranch(context.Background(), DefaultBranch, DefaultTriplexMode)
	require.ErrorContains(t, err, "does not hash to its revision")
	require.Less(t, time.Since(started), 10*time.Second, "the stalled download is cancelled")
}

func Test_remoteDownloadNamedGraphRevision_Unknown(t *testing.T) {
	r, _ := dialLargeCommitRepository(t, serveRepositoryWith(t, nil))
	err := r.ExtractSstFile(context.Background(), Hash{1}, io.Discard)
	require.Equal(t, codes.NotFound, status.Code(err), err)
}

func Test_remoteExtractSstFile_ClosedRepository(t *testing.T) {
	r, err := dialRepository("127.0.0.1:1", []grpc.DialOption{grpc.WithTransportCredentials(insecure.NewCredentials())})
	require.NoError(t, err)
	require.NoError(t, r.Close())
	require.ErrorIs(t, r.ExtractSstFile(context.Background(), Hash{}, io.Discard), ErrRepoClosed)
}

func sstSize(t *testing.T, graph NamedGraph) int {
	var content bytes.Buffer
	require.NoError(t, graph.SstWrite(&content))
	return content.Len()
}

type checkoutTraffic struct {
	revisions, downloads, chunks atomic.Int32
	fetchCtx                     atomic.Value
}

func dialCheckoutRepository(t *testing.T, address string, traffic *checkoutTraffic) Repository {
	count := grpc.WithChainStreamInterceptor(func(
		ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, streamer grpc.Streamer, opts ...grpc.CallOption,
	) (grpc.ClientStream, error) {
		switch {
		case strings.HasSuffix(method, "/DownloadNamedGraphRevision"):
			traffic.downloads.Add(1)
		case strings.HasSuffix(method, "/FetchDatasets"):
			traffic.fetchCtx.Store(ctx)
		}
		stream, err := streamer(ctx, desc, cc, method, opts...)
		return checkoutCountingStream{stream, traffic}, err
	})
	r, err := dialRepository(address, []grpc.DialOption{grpc.WithTransportCredentials(insecure.NewCredentials()), count})
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	return r
}

type checkoutCountingStream struct {
	grpc.ClientStream
	traffic *checkoutTraffic
}

func (s checkoutCountingStream) RecvMsg(m any) error {
	err := s.ClientStream.RecvMsg(m)
	if err != nil {
		return err
	}
	switch m := m.(type) {
	case *bboltproto.DatasetObject:
		if m.GetNamedGraphRevision() != nil {
			s.traffic.revisions.Add(1)
		}
	case *bboltproto.DownloadNamedGraphRevisionResponse:
		s.traffic.chunks.Add(1)
	}
	return nil
}

// inquiryRewritingStream drops max_inline_content_bytes, as a server that predates it ignores it.
type inquiryRewritingStream struct{ grpc.ServerStream }

func (s inquiryRewritingStream) RecvMsg(m any) error {
	err := s.ServerStream.RecvMsg(m)
	if inq, ok := m.(*bboltproto.DatasetInquiry); ok {
		inq.MaxInlineContentBytes = 0
	}
	return err
}

type chunkCorruptingStream struct{ grpc.ServerStream }

func (s chunkCorruptingStream) SendMsg(m any) error {
	if response, ok := m.(*bboltproto.DownloadNamedGraphRevisionResponse); ok && len(response.Chunk) > 0 {
		chunk := bytes.Clone(response.Chunk)
		chunk[0] ^= 0xff
		m = &bboltproto.DownloadNamedGraphRevisionResponse{Chunk: chunk}
	}
	return s.ServerStream.SendMsg(m)
}
