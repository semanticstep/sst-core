// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/mapping"
	"github.com/blevesearch/bleve/v2/search/query"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

func TestServerLogsInitializationAndServingSeparately(t *testing.T) {
	for _, kind := range []string{"Repository", "SuperRepository"} {
		t.Run(kind, func(t *testing.T) {
			core, logs := observer.New(zap.InfoLevel)
			previousLogger := GlobalLogger
			SetLogger(zap.New(core))
			t.Cleanup(func() { SetLogger(previousLogger) })
			config := &RepositoryServerConfig{
				RepoDir: filepath.Join(t.TempDir(), "repo"),
				DeriveInfo: &SSTDeriveInfo{
					DerivePackageName: "startup-log-test", DerivePackageVersion: "1",
					DefaultIndexMapping: func() *mapping.IndexMappingImpl { return bleve.NewIndexMapping() },
					DeriveDocuments: func(_ Repository, graph NamedGraph) (string, map[string]interface{}, []query.Query, error) {
						return graph.ID().String(), map[string]interface{}{"label": "test"}, nil, nil
					},
				},
			}
			open := func() (func(net.Listener) error, func() error) {
				if kind == "SuperRepository" {
					server, err := NewSuperServer(config)
					require.NoError(t, err)
					return server.Serve, server.GracefulStopAndClose
				}
				server, err := NewServer(config)
				require.NoError(t, err)
				return server.Serve, server.GracefulStopAndClose
			}
			serve, closeServer := open()
			t.Cleanup(func() { _ = closeServer() })
			require.Equal(t, 1, logs.FilterMessage("gRPC server initialized").Len())
			require.Equal(t, 1, logs.FilterMessage("bleve index rebuild completed").Len())
			require.Zero(t, logs.FilterMessage("gRPC server listening").Len())
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			done := make(chan error, 1)
			go func() { done <- serve(listener) }()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			remote, err := OpenRemoteRepository(ctx, listener.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
			require.NoError(t, err)
			info, err := remote.Info(ctx, DefaultBranch)
			require.NoError(t, err)
			require.True(t, info.IsRemote)
			require.NoError(t, remote.Close())
			entries := logs.FilterMessage("gRPC server listening").All()
			require.Len(t, entries, 1)
			require.Equal(t, listener.Addr().String(), entries[0].ContextMap()["address"])
			require.Equal(t, kind, entries[0].ContextMap()["kind"])
			require.NoError(t, closeServer())
			select {
			case err := <-done:
				require.NoError(t, err)
			case <-ctx.Done():
				t.Fatal("server did not stop")
			}
			require.Equal(t, 1, logs.FilterMessage("gRPC server stopped").Len())

			_, closeReopened := open()
			t.Cleanup(func() { _ = closeReopened() })
			require.Equal(t, 1, logs.FilterMessage("bleve index loaded").Len())
			require.Equal(t, 1, logs.FilterMessage("bleve index rebuild completed").Len(), "reopening must reuse the index")
		})
	}
}

func TestServerInitializationFailureDoesNotLogSuccess(t *testing.T) {
	for _, super := range []bool{false, true} {
		core, logs := observer.New(zap.InfoLevel)
		previousLogger := GlobalLogger
		SetLogger(zap.New(core))
		path := filepath.Join(t.TempDir(), "not-a-directory")
		require.NoError(t, os.WriteFile(path, []byte("test"), 0o600))
		config := &RepositoryServerConfig{RepoDir: path}
		var err error
		if super {
			_, err = NewSuperServer(config)
		} else {
			_, err = NewServer(config)
		}
		SetLogger(previousLogger)
		require.Error(t, err)
		require.Equal(t, 1, logs.FilterMessage("gRPC server initialization failed").Len())
		require.Zero(t, logs.FilterMessage("gRPC server initialized").Len())
		require.Zero(t, logs.FilterMessage("gRPC server listening").Len())
	}
}
