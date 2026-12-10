// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/semanticstep/sst-core/bboltproto"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
)

// fetchTraffic counts the NamedGraphRevisions a server's FetchDatasets streams send, and the
// deferred ones downloaded afterwards.
type fetchTraffic struct {
	inline, deferred, downloads atomic.Int32
}

// fetchCounting counts what FetchDatasets sends and, when predating, clears without_imports
// from each inquiry as received, which is all a server that predates the field sees of it.
func fetchCounting(traffic *fetchTraffic, predating bool) grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		if strings.HasSuffix(info.FullMethod, "/DownloadNamedGraphRevision") {
			traffic.downloads.Add(1)
		}
		if !strings.HasSuffix(info.FullMethod, "/FetchDatasets") {
			return handler(srv, ss)
		}
		return handler(srv, &fetchCountingStream{ServerStream: ss, traffic: traffic, predating: predating})
	}
}

type fetchCountingStream struct {
	grpc.ServerStream
	traffic   *fetchTraffic
	predating bool
}

func (s *fetchCountingStream) RecvMsg(m any) error {
	err := s.ServerStream.RecvMsg(m)
	if inquiry, ok := m.(*bboltproto.DatasetInquiry); ok && s.predating {
		inquiry.WithoutImports = false
	}
	return err
}

func (s *fetchCountingStream) SendMsg(m any) error {
	if object, ok := m.(*bboltproto.DatasetObject); ok {
		if revision := object.GetNamedGraphRevision(); revision != nil {
			if revision.ContentDeferred {
				s.traffic.deferred.Add(1)
			} else {
				s.traffic.inline.Add(1)
			}
		}
	}
	return s.ServerStream.SendMsg(m)
}

func TestRemoteCheckoutWithoutImports(t *testing.T) {
	ctx := context.Background()
	for name, predating := range map[string]bool{"server": false, "server predating without_imports": true} {
		t.Run(name, func(t *testing.T) {
			traffic := &fetchTraffic{}
			r, _ := dialLargeCommitRepository(t, serveRepositoryWith(t, nil, grpc.ChainStreamInterceptor(fetchCounting(traffic, predating))))
			commit := commitWithoutImportsGraphs(t, r)
			ds, err := r.Dataset(ctx, IRI(withoutImportsA.URN()))
			require.NoError(t, err)

			full, err := ds.CheckoutCommit(ctx, commit, DefaultTriplexMode)
			require.NoError(t, err)
			t.Cleanup(full.Close)
			require.Len(t, full.NamedGraphs(), 3)

			traffic.inline.Store(0)
			traffic.deferred.Store(0)
			traffic.downloads.Store(0)
			st, err := ds.CheckoutBranch(ctx, DefaultBranch, DefaultTriplexMode, WithoutImports())
			require.NoError(t, err)
			t.Cleanup(st.Close)
			requireCheckedOutWithoutImports(t, st, full)

			if predating {
				require.Equal(t, int32(3), traffic.inline.Load(), "an older server sends every content")
				require.Zero(t, traffic.deferred.Load())
			} else {
				require.Equal(t, int32(1), traffic.inline.Load(), "only A's content is sent")
				require.Equal(t, int32(2), traffic.deferred.Load())
			}
			require.Zero(t, traffic.downloads.Load(), "no import content is downloaded")
		})
	}
}
