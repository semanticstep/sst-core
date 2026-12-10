// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package utils

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/semanticstep/sst-core/sst"
	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const (
	defaultRealmURL = "https://semanticstep.net/auth/realms/users"
	defaultClientID = "sst-cli"
	callbackAddress = "127.0.0.1:8765"
	callbackPath    = "/callback"
	loginTimeout    = 5 * time.Minute
)

type oidcConfig struct {
	realmURL string
	clientID string
}

func loadOIDCConfig() (oidcConfig, error) {
	realmURL := strings.TrimRight(strings.TrimSpace(os.Getenv("SST_OIDC_REALM_URL")), "/")
	if realmURL == "" {
		realmURL = defaultRealmURL
	}
	clientID := strings.TrimSpace(os.Getenv("SST_OIDC_CLIENT_ID"))
	if clientID == "" {
		clientID = defaultClientID
	}
	return oidcConfig{realmURL: realmURL, clientID: clientID}, nil
}

func oauthConfig(ctx context.Context, cfg oidcConfig) (*oauth2.Config, error) {
	provider, err := oidc.NewProvider(ctx, cfg.realmURL)
	if err != nil {
		return nil, fmt.Errorf("discover OIDC provider: %w", err)
	}
	endpoint := provider.Endpoint()
	endpoint.AuthStyle = oauth2.AuthStyleInParams
	return &oauth2.Config{
		ClientID:    cfg.clientID,
		Endpoint:    endpoint,
		RedirectURL: "http://" + callbackAddress + callbackPath,
		Scopes:      []string{oidc.ScopeOpenID},
	}, nil
}

func randomState() (string, error) {
	var bytes [32]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(bytes[:]), nil
}

func openBrowser(url string) error {
	var command *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		command = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		command = exec.Command("open", url)
	default:
		command = exec.Command("xdg-open", url)
	}
	return command.Start()
}

func browserToken(ctx context.Context, oauthCfg *oauth2.Config) (*oauth2.Token, error) {
	return browserTokenWithLauncher(ctx, oauthCfg, openBrowser)
}

func browserTokenWithLauncher(
	ctx context.Context, oauthCfg *oauth2.Config, launch func(string) error,
) (*oauth2.Token, error) {
	listener, err := net.Listen("tcp", callbackAddress)
	if err != nil {
		return nil, fmt.Errorf("listen for login callback on %s: %w", callbackAddress, err)
	}
	defer listener.Close()

	state, err := randomState()
	if err != nil {
		return nil, fmt.Errorf("create OAuth state: %w", err)
	}
	verifier := oauth2.GenerateVerifier()
	result := make(chan string, 1)
	mux := http.NewServeMux()
	mux.HandleFunc(callbackPath, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Query().Get("state") != state {
			http.Error(w, "Invalid login state", http.StatusBadRequest)
			return
		}
		if authError := r.URL.Query().Get("error"); authError != "" {
			select {
			case result <- "error: " + authError:
			default:
			}
			http.Error(w, "Login failed; return to SST CLI", http.StatusBadRequest)
			return
		}
		code := r.URL.Query().Get("code")
		if code == "" {
			http.Error(w, "Missing authorization code", http.StatusBadRequest)
			return
		}
		select {
		case result <- code:
			fmt.Fprint(w, "Login complete. You may close this tab and return to SST CLI.")
		default:
			http.Error(w, "Login already completed", http.StatusConflict)
		}
	})
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = server.Serve(listener) }()
	defer server.Close()

	authURL := oauthCfg.AuthCodeURL(state, oauth2.S256ChallengeOption(verifier))
	fmt.Println("Opening your browser to sign in. If it does not open, visit:")
	fmt.Println(authURL)
	if err := launch(authURL); err != nil {
		fmt.Println("Could not open the browser automatically:", err)
	}

	loginCtx, cancel := context.WithTimeout(ctx, loginTimeout)
	defer cancel()
	select {
	case code := <-result:
		if strings.HasPrefix(code, "error: ") {
			return nil, errors.New(code)
		}
		return oauthCfg.Exchange(loginCtx, code, oauth2.VerifierOption(verifier))
	case <-loginCtx.Done():
		return nil, fmt.Errorf("browser login did not complete: %w", loginCtx.Err())
	}
}

type refreshableProvider struct {
	mu     sync.Mutex
	config *oauth2.Config
	token  *oauth2.Token
}

func (p *refreshableProvider) AuthProvider() {}

func (p *refreshableProvider) Info() (email string, name string, err error) {
	return "", "", nil
}

func (p *refreshableProvider) Oauth2Token() (*oauth2.Token, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.token == nil || p.token.AccessToken == "" {
		token, err := browserToken(context.Background(), p.config)
		if err != nil {
			return nil, err
		}
		p.token = token
	} else if !isAccessTokenValid(p.token.AccessToken) {
		if p.token.RefreshToken != "" {
			fresh, err := p.config.TokenSource(context.Background(), &oauth2.Token{
				RefreshToken: p.token.RefreshToken,
			}).Token()
			if err == nil && isAccessTokenValid(fresh.AccessToken) {
				p.token = fresh
			} else {
				if err == nil {
					err = errors.New("refreshed access token is missing or expired")
				}
				fmt.Println("Session refresh failed; please sign in again:", err)
				p.token = nil
			}
		}
		if p.token == nil || !isAccessTokenValid(p.token.AccessToken) {
			token, err := browserToken(context.Background(), p.config)
			if err != nil {
				return nil, err
			}
			p.token = token
		}
	}
	return p.token, nil
}

// GetRealProvider retrieves an authentication provider for a remote Repository.
func GetRealProvider() *refreshableProvider {
	for {
		cfg, err := loadOIDCConfig()
		if err == nil {
			var oauthCfg *oauth2.Config
			oauthCfg, err = oauthConfig(context.Background(), cfg)
			if err == nil {
				provider := &refreshableProvider{config: oauthCfg}
				_, err = provider.Oauth2Token()
				if err == nil {
					return provider
				}
			}
		}
		fmt.Println("Authentication failed:", err)
		fmt.Println("Press Enter to retry, or type 'q' to quit:")
		input, readErr := bufio.NewReader(os.Stdin).ReadString('\n')
		if readErr != nil || strings.TrimSpace(input) == "q" {
			os.Exit(1)
		}
	}
}

func isAccessTokenValid(accessToken string) bool {
	exp, ok := jwtExpUnix(accessToken)
	return ok && time.Now().Unix() < exp-10
}

func jwtExpUnix(jwt string) (int64, bool) {
	parts := strings.Split(jwt, ".")
	if len(parts) < 2 {
		return 0, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return 0, false
	}
	var claims struct {
		Exp int64 `json:"exp"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil || claims.Exp == 0 {
		return 0, false
	}
	return claims.Exp, true
}

// VerifyTokenValidity checks whether Keycloak signed the access token.
func VerifyTokenValidity(accessToken string) bool {
	cfg, err := loadOIDCConfig()
	if err != nil {
		return false
	}
	provider, err := oidc.NewProvider(context.Background(), cfg.realmURL)
	if err != nil {
		return false
	}
	verifier := provider.Verifier(&oidc.Config{SkipClientIDCheck: true})
	_, err = verifier.Verify(context.Background(), accessToken)
	return err == nil
}

// GetAuthContext returns the appropriate context for a given Repository.
func GetAuthContext(repo sst.Repository, authContexts map[sst.Repository]context.Context) context.Context {
	if ctx, ok := authContexts[repo]; ok {
		return ctx
	}
	return context.TODO()
}
