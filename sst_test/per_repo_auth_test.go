// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst_test

import (
	"bytes"
	"context"
	"io"
	"path/filepath"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/sst_test/testutil"
	"github.com/semanticstep/sst-core/sstauth"
	_ "github.com/semanticstep/sst-core/vocabularies/dict"
	"github.com/semanticstep/sst-core/vocabularies/lci"
	"github.com/blevesearch/bleve/v2"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Test_PerRepoAuth_AccessControl verifies that per-sub-repository access
// control isolates repositories using per-repo Keycloak client audiences.
func Test_PerRepoAuth_AccessControl(t *testing.T) {
	dir := filepath.Join(t.TempDir(), t.Name())
	clientID := "grpc://test.super.repo"
	serverURL, provider := testutil.SuperServerServeWithPerRepoAuth(t, dir, clientID)

	transportCreds, err := testutil.TestTransportCreds()
	require.NoError(t, err)

	ctx := context.Background()

	// Use a SuperAdmin token to create and seed sub-repositories.
	superToken := provider.IssueToken(
		"admin@test",
		[]string{clientID},
		map[string][]string{clientID: {"SuperAdmin"}},
	)
	superCtx := sstauth.ContextWithAuthProvider(ctx, &testutil.TestProvider{RawToken: superToken})

	superRepo, err := sst.OpenRemoteSuperRepository(superCtx, serverURL, transportCreds)
	require.NoError(t, err)
	defer superRepo.Close()

	repoA, err := superRepo.Create(superCtx, "repoA")
	require.NoError(t, err)
	repoB, err := superRepo.Create(superCtx, "repoB")
	require.NoError(t, err)

	// Seed each repo with a per-repo ReadWrite token, because repository
	// operations require the per-repo client audience.
	repoAToken := provider.IssueToken(
		"writer@test",
		[]string{clientID + "#repoA"},
		map[string][]string{clientID + "#repoA": {"ReadWrite"}},
	)
	repoACtx := sstauth.ContextWithAuthProvider(ctx, &testutil.TestProvider{RawToken: repoAToken})
	repoBToken := provider.IssueToken(
		"writer@test",
		[]string{clientID + "#repoB"},
		map[string][]string{clientID + "#repoB": {"ReadWrite"}},
	)
	repoBCtx := sstauth.ContextWithAuthProvider(ctx, &testutil.TestProvider{RawToken: repoBToken})

	seedRepo(t, repoACtx, repoA, "repoA-data")
	seedRepo(t, repoBCtx, repoB, "repoB-data")

	t.Run("super admin can list repos", func(t *testing.T) {
		names, err := superRepo.List(superCtx)
		require.NoError(t, err)
		assert.Subset(t, names, []string{"default", "repoA", "repoB"})
	})

	t.Run("super token without admin role cannot manage repos", func(t *testing.T) {
		roToken := provider.IssueToken(
			"user@test",
			[]string{clientID},
			map[string][]string{clientID: {"ReadOnly"}},
		)
		roCtx := sstauth.ContextWithAuthProvider(ctx, &testutil.TestProvider{RawToken: roToken})
		_, err := superRepo.List(roCtx)
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
	})

	t.Run("per-repo ReadOnly can read own repo", func(t *testing.T) {
		token := provider.IssueToken(
			"user@test",
			[]string{clientID + "#repoA"},
			map[string][]string{clientID + "#repoA": {"ReadOnly"}},
		)
		userCtx := sstauth.ContextWithAuthProvider(ctx, &testutil.TestProvider{RawToken: token})

		r, err := superRepo.Get(userCtx, "repoA")
		require.NoError(t, err)
		_, err = r.Datasets(userCtx)
		require.NoError(t, err)
	})

	t.Run("per-repo ReadOnly cannot read other repo", func(t *testing.T) {
		token := provider.IssueToken(
			"user@test",
			[]string{clientID + "#repoA"},
			map[string][]string{clientID + "#repoA": {"ReadOnly"}},
		)
		userCtx := sstauth.ContextWithAuthProvider(ctx, &testutil.TestProvider{RawToken: token})

		r, err := superRepo.Get(userCtx, "repoB")
		require.NoError(t, err)
		_, err = r.Datasets(userCtx)
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
	})

	t.Run("per-repo ReadOnly can search own repo", func(t *testing.T) {
		token := provider.IssueToken(
			"user@test",
			[]string{clientID + "#repoA"},
			map[string][]string{clientID + "#repoA": {"ReadOnly"}},
		)
		userCtx := sstauth.ContextWithAuthProvider(ctx, &testutil.TestProvider{RawToken: token})

		r, err := superRepo.Get(userCtx, "repoA")
		require.NoError(t, err)
		res, err := r.Bleve().SearchInContext(userCtx, bleve.NewSearchRequest(bleve.NewMatchAllQuery()))
		require.NoError(t, err)
		assert.Equal(t, 1, int(res.Total))
	})

	t.Run("per-repo ReadOnly cannot search other repo", func(t *testing.T) {
		token := provider.IssueToken(
			"user@test",
			[]string{clientID + "#repoA"},
			map[string][]string{clientID + "#repoA": {"ReadOnly"}},
		)
		userCtx := sstauth.ContextWithAuthProvider(ctx, &testutil.TestProvider{RawToken: token})

		r, err := superRepo.Get(userCtx, "repoB")
		require.NoError(t, err)
		_, err = r.Bleve().SearchInContext(userCtx, bleve.NewSearchRequest(bleve.NewMatchAllQuery()))
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
	})

	t.Run("per-repo ReadOnly cannot write own repo", func(t *testing.T) {
		token := provider.IssueToken(
			"user@test",
			[]string{clientID + "#repoA"},
			map[string][]string{clientID + "#repoA": {"ReadOnly"}},
		)
		userCtx := sstauth.ContextWithAuthProvider(ctx, &testutil.TestProvider{RawToken: token})

		r, err := superRepo.Get(userCtx, "repoA")
		require.NoError(t, err)
		err = writeRepo(t, userCtx, r, "extra")
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
	})

	t.Run("per-repo ReadOnly cannot update document classifications", func(t *testing.T) {
		token := provider.IssueToken("user@test", []string{clientID + "#repoA"},
			map[string][]string{clientID + "#repoA": {"ReadOnly"}})
		userCtx := sstauth.ContextWithAuthProvider(ctx, &testutil.TestProvider{RawToken: token})
		r, err := superRepo.Get(userCtx, "repoA")
		require.NoError(t, err)
		err = r.DocumentClassificationsSet(userCtx, sst.Hash{}, map[string]sst.IRI{
			"classification1": "urn:example:system#Class",
		})
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
	})

	t.Run("per-repo ReadWrite can write own repo", func(t *testing.T) {
		token := provider.IssueToken(
			"user@test",
			[]string{clientID + "#repoA"},
			map[string][]string{clientID + "#repoA": {"ReadWrite"}},
		)
		userCtx := sstauth.ContextWithAuthProvider(ctx, &testutil.TestProvider{RawToken: token})

		r, err := superRepo.Get(userCtx, "repoA")
		require.NoError(t, err)
		err = writeRepo(t, userCtx, r, "new-data")
		require.NoError(t, err)
	})

	t.Run("per-repo ReadWrite writes own repo whatever its super role", func(t *testing.T) {
		token := provider.IssueToken(
			"user@test",
			[]string{clientID, clientID + "#repoA"},
			map[string][]string{clientID: {"ReadOnly"}, clientID + "#repoA": {"ReadWrite"}},
		)
		userCtx := sstauth.ContextWithAuthProvider(ctx, &testutil.TestProvider{RawToken: token})

		r, err := superRepo.Get(userCtx, "repoA")
		require.NoError(t, err)
		require.NoError(t, writeRepo(t, userCtx, r, "both-audiences"))
	})

	t.Run("per-repo ReadWrite cannot write other repo", func(t *testing.T) {
		token := provider.IssueToken(
			"user@test",
			[]string{clientID + "#repoA"},
			map[string][]string{clientID + "#repoA": {"ReadWrite"}},
		)
		userCtx := sstauth.ContextWithAuthProvider(ctx, &testutil.TestProvider{RawToken: token})

		r, err := superRepo.Get(userCtx, "repoB")
		require.NoError(t, err)
		err = writeRepo(t, userCtx, r, "intrusion")
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
	})

	// FetchDatasets and DownloadNamedGraphRevision learn the Repository Entry from a message.
	readToken := func(entry string) context.Context {
		token := provider.IssueToken(
			"user@test",
			[]string{clientID + "#" + entry},
			map[string][]string{clientID + "#" + entry: {"ReadOnly"}},
		)
		return sstauth.ContextWithAuthProvider(ctx, &testutil.TestProvider{RawToken: token})
	}
	streamedRepoB, err := superRepo.Get(repoBCtx, "repoB")
	require.NoError(t, err)
	graphB, commitB, revisionB := commitGraph(repoBCtx, t, streamedRepoB)
	datasetB, err := streamedRepoB.Dataset(repoBCtx, graphB)
	require.NoError(t, err)

	t.Run("per-repo ReadOnly checks out own repo", func(t *testing.T) {
		checkedOut, err := datasetB.CheckoutCommit(readToken("repoB"), commitB, sst.DefaultTriplexMode)
		require.NoError(t, err)
		require.NotNil(t, checkedOut.NamedGraph(graphB))
		var content bytes.Buffer
		require.NoError(t, streamedRepoB.ExtractSstFile(readToken("repoB"), revisionB, &content))
		require.NotZero(t, content.Len())
	})

	t.Run("per-repo ReadOnly cannot check out other repo", func(t *testing.T) {
		_, err := datasetB.CheckoutCommit(readToken("repoA"), commitB, sst.DefaultTriplexMode)
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
	})

	t.Run("per-repo ReadOnly cannot download other repo's revision", func(t *testing.T) {
		err := streamedRepoB.ExtractSstFile(readToken("repoA"), revisionB, io.Discard)
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
	})

	// SyncFromChunked, like SyncFrom, learns the Repository Entry from its metadata message.
	local, err := sst.CreateLocalRepository(filepath.Join(t.TempDir(), "local"), "default@semanticstep.net", "default", true)
	require.NoError(t, err)
	defer local.Close()
	seedRepo(t, ctx, local, "synced")
	syncAs := func(t *testing.T, entry string, roles map[string][]string) error {
		audiences := make([]string, 0, len(roles))
		for audience := range roles {
			audiences = append(audiences, audience)
		}
		token := provider.IssueToken("user@test", audiences, roles)
		userCtx := sstauth.ContextWithAuthProvider(ctx, &testutil.TestProvider{RawToken: token})
		r, err := superRepo.Get(userCtx, entry)
		require.NoError(t, err)
		return r.SyncFrom(userCtx, local)
	}

	t.Run("per-repo ReadWrite syncs into own repo", func(t *testing.T) {
		require.NoError(t, syncAs(t, "repoA", map[string][]string{clientID + "#repoA": {"ReadWrite"}}))
	})

	t.Run("per-repo ReadWrite syncs into own repo whatever its super role", func(t *testing.T) {
		require.NoError(t, syncAs(t, "repoA", map[string][]string{clientID: {"ReadOnly"}, clientID + "#repoA": {"ReadWrite"}}))
	})

	t.Run("per-repo ReadOnly cannot sync into own repo", func(t *testing.T) {
		err := syncAs(t, "repoA", map[string][]string{clientID + "#repoA": {"ReadOnly"}})
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err), "%v", err)
	})

	t.Run("per-repo ReadWrite cannot sync into other repo", func(t *testing.T) {
		err := syncAs(t, "repoB", map[string][]string{clientID + "#repoA": {"ReadWrite"}})
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err), "%v", err)
	})
}

// commitGraph commits one NamedGraph to repo and returns its IRI, the Commit and its revision.
func commitGraph(ctx context.Context, t *testing.T, repo sst.Repository) (sst.IRI, sst.Hash, sst.Hash) {
	t.Helper()
	st := repo.OpenStage(sst.DefaultTriplexMode)
	ng := st.CreateNamedGraph(sst.IRI("urn:uuid:" + uuid.New().String()))
	ng.CreateIRINode("streamed", lci.Person)
	commit, _, err := st.Commit(ctx, "streamed", sst.DefaultBranch)
	require.NoError(t, err)
	details, err := repo.CommitDetails(ctx, []sst.Hash{commit})
	require.NoError(t, err)
	return ng.IRI(), commit, details[0].NamedGraphRevisions[ng.IRI()]
}

// Test_PerRepoAuthBackwardCompatibility verifies that a single RepositoryServer
// with per-repository authorization disabled still accepts tokens that carry
// the super client ID audience, preserving the original authorization model.
func Test_PerRepoAuthBackwardCompatibility(t *testing.T) {
	dir := filepath.Join(t.TempDir(), t.Name())
	clientID := "grpc://test.single.repo"
	serverURL, provider := testutil.ServerServeWithOIDC(t, dir, clientID)

	transportCreds, err := testutil.TestTransportCreds()
	require.NoError(t, err)

	ctx := context.Background()

	rwToken := provider.IssueToken(
		"admin@test",
		[]string{clientID},
		map[string][]string{clientID: {"ReadWrite"}},
	)
	rwCtx := sstauth.ContextWithAuthProvider(ctx, &testutil.TestProvider{RawToken: rwToken})

	repo, err := sst.OpenRemoteRepository(rwCtx, serverURL, transportCreds)
	require.NoError(t, err)
	defer repo.Close()

	seedRepo(t, rwCtx, repo, "initial")

	t.Run("super ReadWrite can read and write", func(t *testing.T) {
		require.NoError(t, writeRepo(t, rwCtx, repo, "more"))

		_, err := repo.Datasets(rwCtx)
		require.NoError(t, err)

		res, err := repo.Bleve().SearchInContext(rwCtx, bleve.NewSearchRequest(bleve.NewMatchAllQuery()))
		require.NoError(t, err)
		assert.Equal(t, 2, int(res.Total))
	})

	t.Run("super ReadOnly cannot write", func(t *testing.T) {
		roToken := provider.IssueToken(
			"user@test",
			[]string{clientID},
			map[string][]string{clientID: {"ReadOnly"}},
		)
		roCtx := sstauth.ContextWithAuthProvider(ctx, &testutil.TestProvider{RawToken: roToken})

		err := writeRepo(t, roCtx, repo, "forbidden")
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
	})

	t.Run("only super ReadWrite can sync into the repo", func(t *testing.T) {
		local, err := sst.CreateLocalRepository(filepath.Join(t.TempDir(), "local"), "default@semanticstep.net", "default", true)
		require.NoError(t, err)
		defer local.Close()
		seedRepo(t, ctx, local, "synced")
		roToken := provider.IssueToken(
			"user@test",
			[]string{clientID},
			map[string][]string{clientID: {"ReadOnly"}},
		)
		roCtx := sstauth.ContextWithAuthProvider(ctx, &testutil.TestProvider{RawToken: roToken})

		err = repo.SyncFrom(roCtx, local)
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
		require.NoError(t, repo.SyncFrom(rwCtx, local))
	})

	t.Run("per-repo audience is rejected when PerRepoAuth disabled", func(t *testing.T) {
		perRepoToken := provider.IssueToken(
			"user@test",
			[]string{clientID + "#default"},
			map[string][]string{clientID + "#default": {"ReadWrite"}},
		)
		perRepoCtx := sstauth.ContextWithAuthProvider(ctx, &testutil.TestProvider{RawToken: perRepoToken})

		_, err := repo.Datasets(perRepoCtx)
		require.Error(t, err)
		assert.Equal(t, codes.PermissionDenied, status.Code(err))
	})
}

func seedRepo(t *testing.T, ctx context.Context, repo sst.Repository, fragment string) {
	t.Helper()
	st := repo.OpenStage(sst.DefaultTriplexMode)
	ng := st.CreateNamedGraph(sst.IRI("urn:uuid:" + uuid.New().String()))
	ng.CreateIRINode(fragment, lci.Person)
	_, _, err := st.Commit(ctx, "seed", sst.DefaultBranch)
	require.NoError(t, err)
}

func writeRepo(t *testing.T, ctx context.Context, repo sst.Repository, fragment string) error {
	t.Helper()
	st := repo.OpenStage(sst.DefaultTriplexMode)
	ng := st.CreateNamedGraph(sst.IRI("urn:uuid:" + uuid.New().String()))
	ng.CreateIRINode(fragment, lci.Person)
	_, _, err := st.Commit(ctx, "write", sst.DefaultBranch)
	return err
}

// Test_PerRepoAuth_Info_BleveInfo_UsesRepoName verifies that Repository.Info on a
// per-repo authenticated SuperRepository includes RepoName in the GetBleveInfo RPC.
// Before the fix the client sent an empty GetRepoBleveInfoRequest, so the server
// defaulted to the "default" Repository Entry and rejected tokens scoped to other
// Repository Entries with "invalid audience".
func Test_PerRepoAuth_Info_BleveInfo_UsesRepoName(t *testing.T) {
	dir := t.TempDir()
	transportCreds, err := testutil.TestTransportCreds()
	require.NoError(t, err)

	const superClientID = "grpc://test.info.repo"
	url, provider := testutil.SuperServerServeWithPerRepoAuth(t, dir, superClientID)

	// Create repoA as super-admin.
	superAdminToken := provider.IssueToken(
		"admin@example.com",
		[]string{superClientID},
		map[string][]string{superClientID: {"SuperAdmin"}},
	)
	superAdminProvider := testutil.TestProvider{RawToken: superAdminToken}
	adminCtx := sstauth.ContextWithAuthProvider(context.TODO(), superAdminProvider)

	superRepo, err := sst.OpenRemoteSuperRepository(adminCtx, url, transportCreds)
	require.NoError(t, err)
	defer superRepo.Close()

	_, err = superRepo.Create(adminCtx, "repoA")
	require.NoError(t, err)

	// Access repoA with a token scoped only to the per-repo client ID.
	repoAClientID := sstauth.PerRepoClientID(superClientID, "repoA")
	perRepoToken := provider.IssueToken(
		"user@example.com",
		[]string{repoAClientID},
		map[string][]string{repoAClientID: {"Admin"}},
	)
	perRepoProvider := testutil.TestProvider{RawToken: perRepoToken}
	perRepoCtx := sstauth.ContextWithAuthProvider(context.TODO(), perRepoProvider)

	repo, err := sst.OpenRemoteSuperRepository(perRepoCtx, url, transportCreds)
	require.NoError(t, err)
	defer repo.Close()

	repoAClient, err := repo.Get(perRepoCtx, "repoA")
	require.NoError(t, err)

	info, err := repoAClient.Info(perRepoCtx, sst.DefaultBranch)
	require.NoError(t, err)
	require.True(t, info.IsRemote)
}
