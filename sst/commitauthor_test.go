// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/semanticstep/sst-core/bboltproto"
	"github.com/semanticstep/sst-core/sstauth"
	"github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/search/query"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/metadata"
)

func TestLocalFullCommitAuthor(t *testing.T) {
	for _, scenario := range []struct {
		name   string
		opener string
		user   *sstauth.SstUserInfo
		author string
	}{
		{name: "request user", opener: "service@example.com", user: &sstauth.SstUserInfo{Email: "alice@example.com"}, author: "alice@example.com"},
		{name: "Repository opener", opener: "service@example.com", author: "service@example.com"},
		{name: "request user with anonymous opener", user: &sstauth.SstUserInfo{Email: "alice@example.com"}, author: "alice@example.com"},
		{name: "empty request email", opener: "service@example.com", user: &sstauth.SstUserInfo{}},
		{name: "no author"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			ctx := context.Background()
			dir := filepath.Join(t.TempDir(), "repo")
			repo, err := CreateLocalRepository(dir, "creator@example.com", "creator", true)
			require.NoError(t, err)
			require.NoError(t, repo.Close())
			repo, err = OpenLocalRepository(dir, scenario.opener, "service")
			require.NoError(t, err)
			t.Cleanup(func() { _ = repo.Close() })
			require.NoError(t, repo.RegisterIndexHandler(&SSTDeriveInfo{
				DerivePackageName: "commit-author-test", DerivePackageVersion: "1",
				DefaultIndexMapping: bleve.NewIndexMapping,
				DeriveDocuments: func(_ Repository, graph NamedGraph) (string, map[string]interface{}, []query.Query, error) {
					return graph.ID().String(), map[string]interface{}{"label": "author test"}, nil, nil
				},
			}))
			before, err := repo.Log(ctx, nil, nil)
			require.NoError(t, err)
			stage := repo.OpenStage(DefaultTriplexMode)
			defer stage.Close()
			graph := stage.CreateNamedGraph(IRI("urn:uuid:" + uuid.NewString()))
			graph.CreateIRINode("subject").AddStatement(graph.CreateIRINode("predicate"), String("author test"))
			if scenario.user != nil {
				ctx = sstauth.ContextWithSstUserInfo(ctx, scenario.user)
			}
			commit, _, err := stage.Commit(ctx, "author test", DefaultBranch)
			if scenario.author == "" {
				require.ErrorIs(t, err, ErrEmptyCommitAuthor)
				require.Equal(t, HashNil(), commit)
				after, err := repo.Log(ctx, nil, nil)
				require.NoError(t, err)
				require.Equal(t, before, after)
				report, err := repo.CheckIntegrity(ctx, RepositoryIntegrityOptions{})
				require.NoError(t, err)
				require.True(t, report.Valid, "%#v", report.Issues)
				require.Zero(t, report.Commits)
				require.Zero(t, report.NamedGraphRevisions)
				require.Zero(t, report.DatasetRevisions)
				return
			}
			require.NoError(t, err)
			details, err := repo.CommitDetails(ctx, []Hash{commit})
			require.NoError(t, err)
			require.Equal(t, scenario.author, details[0].Author)
			logs, err := repo.Log(ctx, nil, nil)
			require.NoError(t, err)
			require.Len(t, logs, len(before)+1)
			require.Equal(t, "commit", logs[0].Fields["type"])
			require.Equal(t, commit.String(), logs[0].Fields["commit_id"])
			FlushBleveIndex(repo)
			search := bleve.NewSearchRequest(bleve.NewDocIDQuery([]string{graph.ID().String()}))
			search.Fields = []string{"commitAuthor", "commitHash"}
			result, err := repo.Bleve().Search(search)
			require.NoError(t, err)
			require.Len(t, result.Hits, 1)
			require.Equal(t, scenario.author, result.Hits[0].Fields["commitAuthor"])
			require.Equal(t, commit.String(), result.Hits[0].Fields["commitHash"])
			report, err := repo.CheckIntegrity(ctx, RepositoryIntegrityOptions{})
			require.NoError(t, err)
			require.True(t, report.Valid, "%#v", report.Issues)
			require.Equal(t, scenario.opener, repo.(*localFullRepository).authInfo.Email)
		})
	}
}

func TestLocalFullConcurrentCommitAuthors(t *testing.T) {
	repo := createLocalFullRepository(t)
	opener := repo.(*localFullRepository).authInfo.Email
	for i := range 12 {
		t.Run(fmt.Sprintf("user-%d", i), func(t *testing.T) {
			t.Parallel()
			author := fmt.Sprintf("user-%d@example.com", i)
			ctx := sstauth.ContextWithSstUserInfo(context.Background(), &sstauth.SstUserInfo{Email: author})
			stage := repo.OpenStage(DefaultTriplexMode)
			defer stage.Close()
			stage.CreateNamedGraph(IRI("urn:uuid:" + uuid.NewString()))
			commit, _, err := stage.Commit(ctx, "concurrent author test", DefaultBranch)
			require.NoError(t, err)
			details, err := repo.CommitDetails(ctx, []Hash{commit})
			require.NoError(t, err)
			require.Equal(t, author, details[0].Author)
			require.Equal(t, opener, repo.(*localFullRepository).authInfo.Email)
		})
	}
}

func TestRemoteConcurrentCommitAuthors(t *testing.T) {
	config := largeGraphServerConfig(t)
	config.Issuer = "test://issuer"
	repo, _ := dialLargeCommitRepository(t, serveLargeGraphRepository(t, config))
	for _, mode := range []string{"unary", "stream"} {
		t.Run(mode, func(t *testing.T) {
			for i := range 12 {
				t.Run(fmt.Sprintf("request-%d", i), func(t *testing.T) {
					t.Parallel()
					user := i%2 + 1
					ctx := metadata.AppendToOutgoingContext(context.Background(), "authorization", fmt.Sprintf("Bearer test-token-%d", user))
					stage := OpenStage(DefaultTriplexMode)
					defer stage.Close()
					graph := stage.CreateNamedGraph(IRI("urn:uuid:" + uuid.NewString()))
					graph.CreateIRINode("subject").AddStatement(graph.CreateIRINode("predicate"), String("remote author test"))
					var content bytes.Buffer
					require.NoError(t, graph.SstWrite(&content))
					id := graph.ID()
					request := &bboltproto.CreateCommitRequest{
						RefName:     &bboltproto.RefName{RefName: &bboltproto.RefName_Branch{Branch: DefaultBranch}},
						ModifiedNGs: [][]byte{id[:]},
						Message:     "concurrent remote author test",
					}
					var response *bboltproto.CreateCommitResponse
					if mode == "unary" {
						request.NamedGraphs = [][]byte{content.Bytes()}
						var err error
						response, err = repo.commitClient.CreateCommit(ctx, request)
						require.NoError(t, err)
					} else {
						stream, err := repo.commitClient.CreateCommitStream(ctx)
						require.NoError(t, err)
						require.NoError(t, stream.Send(&bboltproto.CreateCommitPart{Part: &bboltproto.CreateCommitPart_Request{Request: request}}))
						require.NoError(t, stream.Send(&bboltproto.CreateCommitPart{Part: &bboltproto.CreateCommitPart_NamedGraphChunk{
							NamedGraphChunk: &bboltproto.NamedGraphChunk{Content: content.Bytes(), Last: true, Size: uint64(content.Len())},
						}}))
						response, err = stream.CloseAndRecv()
						require.NoError(t, err)
					}
					details, err := repo.CommitDetails(ctx, []Hash{BytesToHash(response.CommitId)})
					require.NoError(t, err)
					require.Equal(t, fmt.Sprintf("test%d@semanticstep.net", user), details[0].Author)
				})
			}
		})
	}
}
