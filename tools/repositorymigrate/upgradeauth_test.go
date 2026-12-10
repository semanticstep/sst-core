// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package repositorymigrate

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
	"google.golang.org/grpc/credentials/oauth"
)

func TestLoadUpgradeEnvFile(t *testing.T) {
	for _, key := range oidcKeys {
		t.Setenv(key, "")
	}
	t.Setenv("SST_OIDC_REALM_URL", "https://already-set.example/realms/users")
	path := filepath.Join(t.TempDir(), ".env.sst-cli")
	require.NoError(t, os.WriteFile(path, []byte("SST_OIDC_REALM_URL=https://ignored.example/realms/users\n"+
		"SST_OIDC_CLIENT_ID='migrate-client'\nSST_OIDC_CLIENT_SECRET=test-secret\n"+
		"SST_USERNAME=test-user\nSST_PASSWORD=test-password\nOTHER_KEY=ignored\n"), 0o600))
	require.NoError(t, loadUpgradeEnvFile(path))
	require.Equal(t, "https://already-set.example/realms/users", os.Getenv("SST_OIDC_REALM_URL"))
	require.Equal(t, "migrate-client", os.Getenv("SST_OIDC_CLIENT_ID"))
	require.Equal(t, "test-secret", os.Getenv("SST_OIDC_CLIENT_SECRET"))
	require.Equal(t, "test-user", os.Getenv("SST_USERNAME"))
	require.Equal(t, "test-password", os.Getenv("SST_PASSWORD"))
}

type tokenTransport func(*http.Request) (*http.Response, error)

func (f tokenTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func tokenTestContext(t *testing.T, exchange tokenTransport) context.Context {
	t.Helper()
	for i, value := range [...]string{"https://login.example.test/realms/sst", "test-client", "test-secret", "test-user", "test-password"} {
		t.Setenv(oidcKeys[i], value)
	}
	return context.WithValue(context.Background(), oauth2.HTTPClient, &http.Client{Transport: exchange})
}

func tokenResponse(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}
}

func TestConfiguredCredentialsPasswordAndRefresh(t *testing.T) {
	calls := 0
	ctx := tokenTestContext(t, func(r *http.Request) (*http.Response, error) {
		calls++
		assert.Equal(t, "https://login.example.test/realms/sst/protocol/openid-connect/token", r.URL.String())
		require.NoError(t, r.ParseForm())
		assert.Equal(t, "test-client", r.Form.Get("client_id"))
		assert.Equal(t, "test-secret", r.Form.Get("client_secret"))
		if calls == 1 {
			assert.Equal(t, "password", r.Form.Get("grant_type"))
			assert.Equal(t, "test-user", r.Form.Get("username"))
			assert.Equal(t, "test-password", r.Form.Get("password"))
			return tokenResponse(200, `{"access_token":"first-token","token_type":"Bearer","refresh_token":"refresh-token","expires_in":1}`), nil
		}
		assert.Equal(t, "refresh_token", r.Form.Get("grant_type"))
		assert.Equal(t, "refresh-token", r.Form.Get("refresh_token"))
		return tokenResponse(200, `{"access_token":"fresh-token","token_type":"Bearer","expires_in":3600}`), nil
	})
	auth, err := configuredCredentials(ctx, false)
	require.NoError(t, err)
	require.True(t, auth.RequireTransportSecurity())
	source := auth.(oauth.TokenSource).TokenSource
	// The first token is already within OAuth's expiry margin. Polling must
	// obtain a fresh token, then reuse it rather than logging in on every RPC.
	for range 2 {
		token, err := source.Token()
		require.NoError(t, err)
		require.Equal(t, "fresh-token", token.AccessToken)
	}
	require.Equal(t, 2, calls)
}

func TestConfiguredCredentialsRedactsFailures(t *testing.T) {
	for _, refresh := range []bool{false, true} {
		t.Run(map[bool]string{false: "login", true: "refresh"}[refresh], func(t *testing.T) {
			calls := 0
			ctx := tokenTestContext(t, func(*http.Request) (*http.Response, error) {
				calls++
				if refresh && calls == 1 {
					return tokenResponse(200, `{"access_token":"private-token","refresh_token":"private-refresh","expires_in":1}`), nil
				}
				return tokenResponse(401, `{"error":"invalid_grant","error_description":"test-password test-secret private-refresh"}`), nil
			})
			auth, err := configuredCredentials(ctx, false)
			if refresh {
				require.NoError(t, err)
				_, err = auth.(oauth.TokenSource).TokenSource.Token()
			}
			require.ErrorContains(t, err, "HTTP 401")
			for _, value := range []string{"test-password", "test-secret", "private-refresh", "private-token"} {
				require.NotContains(t, err.Error(), value)
			}
		})
	}
}

func TestConfiguredCredentialsConfiguration(t *testing.T) {
	for _, key := range oidcKeys {
		t.Setenv(key, "")
	}
	auth, err := configuredCredentials(context.Background(), true)
	require.NoError(t, err)
	require.Nil(t, auth)
	t.Setenv("SST_USERNAME", "test-user")
	_, err = configuredCredentials(context.Background(), false)
	require.ErrorContains(t, err, "missing: SST_OIDC_REALM_URL")
	ctx := tokenTestContext(t, func(*http.Request) (*http.Response, error) {
		t.Fatal("plaintext credentials must be rejected before making a token request")
		return nil, nil
	})
	_, err = configuredCredentials(ctx, true)
	require.ErrorContains(t, err, "requires TLS")
}
