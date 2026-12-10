// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package repositorymigrate

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"

	"golang.org/x/oauth2"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/oauth"
)

var oidcKeys = [...]string{"SST_OIDC_REALM_URL", "SST_OIDC_CLIENT_ID", "SST_OIDC_CLIENT_SECRET", "SST_USERNAME", "SST_PASSWORD"}

// Use the same password grant and configuration keys as the SST CLI. Long jobs
// retain a refreshable TokenSource so polling does not stop when a token expires.
func configuredCredentials(ctx context.Context, plaintext bool) (credentials.PerRPCCredentials, error) {
	var values [len(oidcKeys)]string
	var missing []string
	configured := false
	for i, key := range oidcKeys {
		values[i] = os.Getenv(key)
		if values[i] == "" {
			missing = append(missing, key)
		} else {
			configured = true
		}
	}
	if !configured {
		return nil, nil
	}
	if len(missing) != 0 {
		return nil, fmt.Errorf("incomplete .env.sst-cli authentication configuration; missing: %s", strings.Join(missing, ", "))
	}
	if plaintext {
		return nil, fmt.Errorf("authentication from .env.sst-cli requires TLS; omit -plaintext")
	}
	realm := strings.TrimRight(strings.TrimSpace(values[0]), "/")
	u, err := url.Parse(realm)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("SST_OIDC_REALM_URL must be an HTTP(S) realm URL without credentials, query, or fragment")
	}
	config := &oauth2.Config{
		ClientID: strings.TrimSpace(values[1]), ClientSecret: values[2],
		Endpoint: oauth2.Endpoint{TokenURL: realm + "/protocol/openid-connect/token", AuthStyle: oauth2.AuthStyleInParams},
	}
	token, err := config.PasswordCredentialsToken(ctx, values[3], values[4])
	if err != nil {
		return nil, authenticationError(err)
	}
	if token.AccessToken == "" {
		return nil, fmt.Errorf("OIDC authentication returned no access token")
	}
	return oauth.TokenSource{TokenSource: privateTokenSource{source: config.TokenSource(ctx, token)}}, nil
}

type privateTokenSource struct {
	source oauth2.TokenSource
}

func (s privateTokenSource) Token() (*oauth2.Token, error) {
	token, err := s.source.Token()
	if err != nil {
		return nil, authenticationError(err)
	}
	return token, nil
}

func authenticationError(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	// OAuth errors can contain a response body. Report only the HTTP status so
	// neither initial-login nor refresh failures print credentials or tokens.
	var response *oauth2.RetrieveError
	if errors.As(err, &response) && response.Response != nil {
		return fmt.Errorf("OIDC authentication failed (HTTP %d); check .env.sst-cli credentials and client permissions", response.Response.StatusCode)
	}
	return fmt.Errorf("OIDC authentication request failed; check SST_OIDC_REALM_URL and connectivity")
}
