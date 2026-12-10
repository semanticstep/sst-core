// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package utils

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
)

func TestBrowserTokenUsesStateAndPKCE(t *testing.T) {
	challenge := ""
	tokenServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, r.ParseForm())
		require.Equal(t, "authorization_code", r.Form.Get("grant_type"))
		require.Equal(t, "sst-cli", r.Form.Get("client_id"))
		require.Empty(t, r.Form.Get("client_secret"))
		require.Equal(t, "expected-code", r.Form.Get("code"))
		verifier := r.Form.Get("code_verifier")
		require.NotEmpty(t, verifier)
		digest := sha256.Sum256([]byte(verifier))
		require.Equal(t, challenge, base64.RawURLEncoding.EncodeToString(digest[:]))
		w.Header().Set("Content-Type", "application/json")
		require.NoError(t, json.NewEncoder(w).Encode(map[string]any{
			"access_token": "test-access-token", "token_type": "Bearer", "expires_in": 3600,
		}))
	}))
	defer tokenServer.Close()

	config := &oauth2.Config{
		ClientID:    "sst-cli",
		Endpoint:    oauth2.Endpoint{AuthURL: tokenServer.URL + "/authorize", TokenURL: tokenServer.URL, AuthStyle: oauth2.AuthStyleInParams},
		RedirectURL: "http://" + callbackAddress + callbackPath,
	}
	client := &http.Client{Timeout: time.Second}
	launcher := func(authURL string) error {
		parsed, err := url.Parse(authURL)
		require.NoError(t, err)
		require.Equal(t, "sst-cli", parsed.Query().Get("client_id"))
		require.Equal(t, "S256", parsed.Query().Get("code_challenge_method"))
		challenge = parsed.Query().Get("code_challenge")
		state := parsed.Query().Get("state")
		require.NotEmpty(t, challenge)
		require.NotEmpty(t, state)

		bad, err := client.Get(config.RedirectURL + "?state=wrong&code=wrong-code")
		require.NoError(t, err)
		require.Equal(t, http.StatusBadRequest, bad.StatusCode)
		require.NoError(t, bad.Body.Close())
		good, err := client.Get(fmt.Sprintf("%s?state=%s&code=expected-code", config.RedirectURL, state))
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, good.StatusCode)
		return good.Body.Close()
	}
	token, err := browserTokenWithLauncher(context.Background(), config, launcher)
	require.NoError(t, err)
	require.Equal(t, "test-access-token", token.AccessToken)
}

func TestRefreshableProviderRefreshesExpiredAccessToken(t *testing.T) {
	refreshServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, r.ParseForm())
		require.Equal(t, "refresh_token", r.Form.Get("grant_type"))
		require.Equal(t, "old-refresh", r.Form.Get("refresh_token"))
		require.Equal(t, "sst-cli", r.Form.Get("client_id"))
		w.Header().Set("Content-Type", "application/json")
		require.NoError(t, json.NewEncoder(w).Encode(map[string]any{
			"access_token":  testJWT(time.Now().Add(time.Hour)),
			"refresh_token": "new-refresh",
			"token_type":    "Bearer",
			"expires_in":    3600,
		}))
	}))
	defer refreshServer.Close()
	p := &refreshableProvider{
		config: &oauth2.Config{
			ClientID: "sst-cli",
			Endpoint: oauth2.Endpoint{TokenURL: refreshServer.URL, AuthStyle: oauth2.AuthStyleInParams},
		},
		token: &oauth2.Token{AccessToken: testJWT(time.Now().Add(-time.Hour)), RefreshToken: "old-refresh"},
	}
	token, err := p.Oauth2Token()
	require.NoError(t, err)
	require.Equal(t, "new-refresh", token.RefreshToken)
	require.True(t, isAccessTokenValid(token.AccessToken))
}

func testJWT(expiry time.Time) string {
	payload, _ := json.Marshal(map[string]int64{"exp": expiry.Unix()})
	return "header." + base64.RawURLEncoding.EncodeToString(payload) + ".signature"
}
