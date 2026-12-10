// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/sst_test/testutil"
	"github.com/semanticstep/sst-core/sstauth"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// Users taking turns committing to one remote Repository each record their own commits.
func Test_RemoteCommit_AuthorFromToken(t *testing.T) {
	transportCreds, err := testutil.TestTransportCreds()
	require.NoError(t, err)
	url := testutil.ServerServe(t, filepath.Join(t.TempDir(), "repo"))

	type user struct {
		email string
		ctx   context.Context
		repo  sst.Repository
	}
	var users []user
	for email, provider := range map[string]sstauth.AuthProvider{
		"test1@semanticstep.net": testutil.TestProviderInstance,
		"test2@semanticstep.net": testutil.TestProviderInstance2,
	} {
		ctx := sstauth.ContextWithAuthProvider(context.Background(), provider)
		repo, err := sst.OpenRemoteRepository(ctx, url, transportCreds)
		require.NoError(t, err)
		t.Cleanup(func() { _ = repo.Close() })
		users = append(users, user{email, ctx, repo})
	}

	for i := range 4 {
		u := users[i%len(users)]
		stage := u.repo.OpenStage(sst.DefaultTriplexMode)
		graph := stage.CreateNamedGraph(sst.IRI(uuid.New().URN()))
		graph.CreateIRINode("node").AddStatement(graph.CreateIRINode("label"), sst.String(u.email))
		commit, _, err := stage.Commit(u.ctx, "by "+u.email, sst.DefaultBranch)
		require.NoError(t, err)

		details, err := u.repo.CommitDetails(u.ctx, []sst.Hash{commit})
		require.NoError(t, err)
		require.Equal(t, u.email, details[0].Author)
	}
}
