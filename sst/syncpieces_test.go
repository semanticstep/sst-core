// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bytes"
	"context"
	"crypto/sha256"
	"io"
	"path/filepath"
	"slices"
	"testing"

	"github.com/semanticstep/sst-core/bboltproto"
	"github.com/semanticstep/sst-core/sstauth"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// A graph larger than the client's 4 MiB and the server's 10 MiB message limits syncs local to
// remote, remote to local and remote to remote.
func Test_sync_LargeGraph(t *testing.T) {
	ctx := context.Background()
	local := createLocalFullRepository(t)
	stage := local.OpenStage(DefaultTriplexMode)
	graph := largeGraph(stage, 150000)
	require.Greater(t, sstSize(t, graph), 10<<20)
	_, _, err := stage.Commit(ctx, "large", DefaultBranch)
	require.NoError(t, err)

	remote, _ := dialLargeCommitRepository(t, serveLargeGraphRepository(t, largeGraphServerConfig(t)))
	require.NoError(t, remote.SyncFrom(ctx, local))
	localFromRemote := createLocalFullRepository(t)
	require.NoError(t, localFromRemote.SyncFrom(ctx, remote))
	remoteFromRemote, _ := dialLargeCommitRepository(t, serveLargeGraphRepository(t, largeGraphServerConfig(t)))
	require.NoError(t, remoteFromRemote.SyncFrom(ctx, remote))

	for name, repo := range map[string]Repository{"remote": remote, "local from remote": localFromRemote, "remote from remote": remoteFromRemote} {
		checkedOut := checkoutDataset(t, repo, graph.IRI())
		require.Equal(t, graph.IRINodeCount(), checkedOut.NamedGraph(graph.IRI()).IRINodeCount(), name)
	}
}

// A server without SyncFromChunked receives a sync through SyncFrom, every value whole.
func Test_sync_ServerWithoutSyncFromChunked(t *testing.T) {
	ctx := context.Background()
	local := createLocalFullRepository(t)
	stage := local.OpenStage(DefaultTriplexMode)
	graph := largeGraph(stage, 1000)
	_, _, err := stage.Commit(ctx, "small", DefaultBranch)
	require.NoError(t, err)

	remote, _ := dialLargeCommitRepository(t, serveRepositoryWith(t, []string{"SyncFromChunked"}))
	require.NoError(t, remote.SyncFrom(ctx, local))
	require.Equal(t, graph.IRINodeCount(), checkoutDataset(t, remote, graph.IRI()).NamedGraph(graph.IRI()).IRINodeCount())
}

// A value larger than the server's MaxCommitBytes is refused before its pieces are joined.
func Test_sync_ConfiguredLimit(t *testing.T) {
	ctx := context.Background()
	local := createLocalFullRepository(t)
	stage := local.OpenStage(DefaultTriplexMode)
	largeGraph(stage, 48000)
	_, _, err := stage.Commit(ctx, "over the limit", DefaultBranch)
	require.NoError(t, err)

	config := largeGraphServerConfig(t)
	config.MaxCommitBytes = 2 << 20
	remote, _ := dialLargeCommitRepository(t, serveLargeGraphRepository(t, config))
	err = remote.SyncFrom(ctx, local)
	require.Equal(t, codes.ResourceExhausted, status.Code(err), "%v", err)
}

// Split values are joined only through SyncFromChunked, and only once the metadata is accepted.
func Test_syncFrom_PiecesOutOfPlace(t *testing.T) {
	r, _ := dialLargeCommitRepository(t, serveLargeGraphRepository(t, largeGraphServerConfig(t)))
	metadata := &bboltproto.SyncFromRequest{Data: &bboltproto.SyncFromRequest_Metadata{Metadata: &bboltproto.SyncFromMetadata{}}}
	piece := &bboltproto.SyncFromRequest{Data: &bboltproto.SyncFromRequest_BucketData{BucketData: &bboltproto.SyncFromBucketData{
		BucketName: "ngr", Key: []byte("k"), Value: []byte("x"), Continued: true, ValueSize: 2,
	}}}
	send := func(stream bboltproto.DatasetService_SyncFromClient, requests ...*bboltproto.SyncFromRequest) error {
		for _, req := range requests {
			if err := stream.Send(req); err != nil {
				break
			}
		}
		_, err := stream.CloseAndRecv()
		return err
	}

	chunked, err := r.dsClient.SyncFromChunked(context.Background())
	require.NoError(t, err)
	err = send(chunked, piece)
	require.Equal(t, codes.FailedPrecondition, status.Code(err), "a piece before the metadata: %v", err)

	last := &bboltproto.SyncFromRequest{Data: &bboltproto.SyncFromRequest_BucketData{BucketData: &bboltproto.SyncFromBucketData{
		BucketName: "ngr", Key: []byte("k"), Value: []byte("y"),
	}}}
	plain, err := r.dsClient.SyncFrom(context.Background())
	require.NoError(t, err)
	err = send(plain, metadata, piece, last)
	require.Equal(t, codes.InvalidArgument, status.Code(err), "a split value through SyncFrom: %v", err)
	require.ErrorContains(t, err, "SyncFromChunked")
}

func TestSplitSyncValueJoins(t *testing.T) {
	value := bytes.Repeat([]byte("0123456789"), syncPieceSize/4)
	var pieces []*bboltproto.SyncToBucketData
	require.NoError(t, splitSyncValue(value, func(piece []byte, continued bool, size uint64) error {
		pieces = append(pieces, &bboltproto.SyncToBucketData{BucketName: "ngr", Key: []byte("k"), Value: piece, Continued: continued, ValueSize: size})
		return nil
	}))
	require.Len(t, pieces, 3)
	require.Equal(t, uint64(len(value)), pieces[0].ValueSize)
	for _, piece := range pieces {
		require.LessOrEqual(t, len(piece.Value), syncPieceSize)
	}
	next := func(rest ...*bboltproto.SyncToBucketData) func() (*bboltproto.SyncToBucketData, error) {
		return func() (*bboltproto.SyncToBucketData, error) {
			if len(rest) == 0 {
				return nil, io.EOF
			}
			piece := rest[0]
			rest = rest[1:]
			return piece, nil
		}
	}

	joined, err := joinSyncValue(pieces[0], next(pieces[1:]...), defaultMaxCommitBytes)
	require.NoError(t, err)
	require.Equal(t, value, joined)

	refused := map[string]struct {
		next  func() (*bboltproto.SyncToBucketData, error)
		limit int64
		code  codes.Code
	}{
		"a stream ending inside a value": {next(pieces[1]), defaultMaxCommitBytes, codes.InvalidArgument},
		"a piece of another entry": {
			next(&bboltproto.SyncToBucketData{BucketName: "ngr", Key: []byte("other"), Value: []byte("x")}), defaultMaxCommitBytes, codes.InvalidArgument,
		},
		"a message without bucket data": {next(nil), defaultMaxCommitBytes, codes.InvalidArgument},
		"a value over the limit":        {next(pieces[1:]...), 2 * syncPieceSize, codes.ResourceExhausted},
		"more than the declared size": {
			next(pieces[1], &bboltproto.SyncToBucketData{BucketName: "ngr", Key: []byte("k"), Value: append(slices.Clone(pieces[2].Value), 'x')}),
			defaultMaxCommitBytes, codes.InvalidArgument,
		},
		"less than the declared size": {
			next(pieces[1], &bboltproto.SyncToBucketData{BucketName: "ngr", Key: []byte("k"), Value: pieces[2].Value[1:]}),
			defaultMaxCommitBytes, codes.InvalidArgument,
		},
	}
	for name, c := range refused {
		_, err := joinSyncValue(pieces[0], c.next, c.limit)
		require.Equal(t, c.code, status.Code(err), "%s: %v", name, err)
	}
}

func createLocalFullRepository(t *testing.T) Repository {
	repo, err := CreateLocalRepository(filepath.Join(t.TempDir(), "repo"), "default@semanticstep.net", "default", true)
	require.NoError(t, err)
	t.Cleanup(func() { _ = repo.Close() })
	return repo
}

// A synced NamedGraphRevision is stored only under its own hash.
func Test_syncFrom_RevisionUnderAnotherKey(t *testing.T) {
	r, _ := dialLargeCommitRepository(t, serveLargeGraphRepository(t, largeGraphServerConfig(t)))
	sync := func(key, value []byte) error {
		stream, err := r.dsClient.SyncFrom(context.Background())
		require.NoError(t, err)
		for _, req := range []*bboltproto.SyncFromRequest{
			{Data: &bboltproto.SyncFromRequest_Metadata{Metadata: &bboltproto.SyncFromMetadata{}}},
			{Data: &bboltproto.SyncFromRequest_BucketData{BucketData: &bboltproto.SyncFromBucketData{BucketName: "ngr", Key: key, Value: value}}},
		} {
			if err := stream.Send(req); err != nil {
				break
			}
		}
		_, err = stream.CloseAndRecv()
		return err
	}
	content := []byte("content")
	key := sha256.Sum256(content)
	err := sync(key[:], []byte("other content"))
	require.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)
	require.NoError(t, sync(key[:], content))
}

func TestCommitRefusesAnEmptyMessageOrAuthor(t *testing.T) {
	ctx := context.Background()
	commit := func(repo Repository, message string) error {
		stage := repo.OpenStage(DefaultTriplexMode)
		graph := stage.CreateNamedGraph(IRI("urn:uuid:" + uuid.NewString()))
		graph.CreateIRINode("a").AddStatement(graph.CreateIRINode("p"), String("a"))
		_, _, err := stage.Commit(ctx, message, DefaultBranch)
		return err
	}
	require.ErrorIs(t, commit(createLocalFullRepository(t), ""), ErrEmptyCommitMessage)
	anonymous, err := CreateLocalRepository(filepath.Join(t.TempDir(), "anonymous"), "", "anonymous", true)
	require.NoError(t, err)
	t.Cleanup(func() { _ = anonymous.Close() })
	require.ErrorIs(t, commit(anonymous, "message"), ErrEmptyCommitAuthor)

	r, _ := dialLargeCommitRepository(t, serveLargeGraphRepository(t, largeGraphServerConfig(t)))
	require.ErrorIs(t, commit(r, ""), ErrEmptyCommitMessage)

	server := &commitServiceServer{r: createLocalFullRepository(t)}
	// Content that cannot be read shows the server refuses before reading any.
	request := func(message string) *bboltproto.CreateCommitRequest {
		return &bboltproto.CreateCommitRequest{
			RefName:     &bboltproto.RefName{RefName: &bboltproto.RefName_Branch{Branch: DefaultBranch}},
			Message:     message,
			NamedGraphs: [][]byte{[]byte("not a NamedGraph")},
		}
	}
	_, err = server.CreateCommit(ctx, request(""))
	require.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)
	require.ErrorContains(t, err, ErrEmptyCommitMessage.Error())
	_, err = server.CreateCommit(sstauth.ContextWithSstUserInfo(ctx, &sstauth.SstUserInfo{}), request("message"))
	require.Equal(t, codes.InvalidArgument, status.Code(err), "a caller without an email: %v", err)
	require.ErrorContains(t, err, ErrEmptyCommitAuthor.Error())
}
