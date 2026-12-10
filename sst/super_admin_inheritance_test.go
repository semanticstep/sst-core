// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/semanticstep/sst-core/sstauth"
	"github.com/blevesearch/bleve/v2"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func TestSuperAdminInheritance(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(map[bool]string{false: "disabled", true: "enabled"}[enabled], func(t *testing.T) {
			const clientID = "grpc://inheritance.test"
			previous := superAdminInheritsRepoAdmin
			superAdminInheritsRepoAdmin = enabled
			t.Cleanup(func() { superAdminInheritsRepoAdmin = previous })
			issuer, token := inheritanceOIDCProvider(t)
			config := largeGraphServerConfig(t)
			config.Issuer, config.ClientID = issuer, clientID
			server, err := NewSuperServer(config)
			require.NoError(t, err)
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			go func() { _ = server.Serve(listener) }()
			t.Cleanup(func() { require.NoError(t, server.GracefulStopAndClose()) })
			url := listener.Addr().String()
			creds := grpc.WithTransportCredentials(insecure.NewCredentials())
			base, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			auth := func(audiences []string, roles map[string][]string) context.Context {
				return metadata.AppendToOutgoingContext(base, "authorization", "Bearer "+token(audiences, roles))
			}
			superCtx := auth([]string{clientID}, map[string][]string{clientID: {"Admin", "super_admin"}})
			super, err := OpenRemoteSuperRepository(superCtx, url, creds)
			require.NoError(t, err)
			defer super.Close()
			repo, err := super.Create(superCtx, "parts")
			require.NoError(t, err)
			childID := clientID + "#parts"
			childCtx := auth([]string{childID}, map[string][]string{childID: {"Admin"}})
			require.NoError(t, writeInheritanceRepo(childCtx, repo, "seed"))

			check := func(err error) {
				t.Helper()
				if enabled {
					require.NoError(t, err)
				} else {
					require.Equal(t, codes.PermissionDenied, status.Code(err), "%v", err)
				}
			}
			_, err = repo.Datasets(superCtx)
			check(err)
			check(writeInheritanceRepo(superCtx, repo, "super-write"))
			info, err := repo.Info(superCtx, DefaultBranch)
			check(err)
			if enabled {
				require.Equal(t, sstauth.AccessMode_Admin, info.AccessRight)
			}
			_, err = repo.Bleve().SearchInContext(superCtx, bleve.NewSearchRequest(bleve.NewMatchAllQuery()))
			check(err)
			local, err := CreateLocalRepository(filepath.Join(t.TempDir(), "sync-source"), "test@example.com", "Test", true)
			require.NoError(t, err)
			defer local.Close()
			require.NoError(t, writeInheritanceRepo(base, local, "sync"))
			check(repo.SyncFrom(superCtx, local))

			_, err = PlanRepositoryUpgrade(superCtx, repo, RepositoryUpgradeOptions{})
			check(err)
			job, err := StartRepositoryUpgrade(superCtx, repo, RepositoryUpgradeOptions{})
			check(err)
			if enabled {
				require.Eventually(t, func() bool {
					current, statusErr := GetRepositoryUpgradeStatus(superCtx, repo, job.JobID)
					require.NoError(t, statusErr)
					require.NotEqual(t, "failed", current.State, current.Error)
					return current.State == "completed"
				}, 5*time.Second, 10*time.Millisecond)
			} else {
				_, err = GetRepositoryUpgradeStatus(superCtx, repo, "")
				check(err)
			}

			later, err := super.Create(superCtx, "later")
			require.NoError(t, err)
			_, err = later.Datasets(superCtx)
			check(err)
			defaultRepo, err := super.Get(superCtx, "")
			require.NoError(t, err)
			_, err = defaultRepo.Datasets(superCtx)
			check(err)

			for _, deniedCtx := range []context.Context{
				auth([]string{clientID}, map[string][]string{clientID: {"Admin"}}),
				auth([]string{clientID}, map[string][]string{"grpc://other": {"super_admin"}}),
				auth([]string{childID}, map[string][]string{clientID: {"super_admin"}}),
				auth([]string{childID}, map[string][]string{childID: {"super_admin"}}),
			} {
				_, err = later.Datasets(deniedCtx)
				require.Equal(t, codes.PermissionDenied, status.Code(err))
				_, err = later.Bleve().SearchInContext(deniedCtx, bleve.NewSearchRequest(bleve.NewMatchAllQuery()))
				require.Equal(t, codes.PermissionDenied, status.Code(err))
			}
			readCtx := auth([]string{clientID, childID}, map[string][]string{clientID: {"ReadOnly"}, childID: {"ReadOnly"}})
			_, err = repo.Datasets(readCtx)
			require.NoError(t, err)
			require.Equal(t, codes.PermissionDenied, status.Code(writeInheritanceRepo(readCtx, repo, "denied")))
			_, err = PlanRepositoryUpgrade(readCtx, repo, RepositoryUpgradeOptions{})
			require.Equal(t, codes.PermissionDenied, status.Code(err))
		})
	}
}

func writeInheritanceRepo(ctx context.Context, repo Repository, fragment string) error {
	stage := repo.OpenStage(DefaultTriplexMode)
	defer stage.Close()
	graph := stage.CreateNamedGraph(IRI("urn:uuid:" + uuid.New().String()))
	graph.CreateIRINode(fragment).AddStatement(graph.CreateIRINode("label"), String("inheritance test"))
	_, _, err := stage.Commit(ctx, "inheritance test", DefaultBranch)
	return err
}

// Keep this fixture free of vocabulary imports: loading the dictionary changes
// global ontology state expected by other core tests.
func inheritanceOIDCProvider(t *testing.T) (string, func([]string, map[string][]string) string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	encode := func(value any) string {
		data, err := json.Marshal(value)
		require.NoError(t, err)
		return base64.RawURLEncoding.EncodeToString(data)
	}
	var issuer string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]string{"issuer": issuer, "jwks_uri": issuer + "/keys"})
		case "/keys":
			_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
				"kty": "RSA", "kid": "inheritance", "alg": "RS256", "use": "sig",
				"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
				"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
			}}})
		default:
			http.NotFound(w, r)
		}
	}))
	issuer = server.URL
	t.Cleanup(server.Close)
	return issuer, func(audience []string, roles map[string][]string) string {
		access := make(map[string]any, len(roles))
		for clientID, values := range roles {
			access[clientID] = map[string]any{"roles": values}
		}
		input := encode(map[string]string{"alg": "RS256", "kid": "inheritance"}) + "." + encode(map[string]any{
			"iss": issuer, "sub": "test", "email": "test@example.com", "aud": audience,
			"exp": time.Now().Add(time.Hour).Unix(), "resource_access": access,
		})
		digest := sha256.Sum256([]byte(input))
		signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
		require.NoError(t, err)
		return input + "." + base64.RawURLEncoding.EncodeToString(signature)
	}
}
