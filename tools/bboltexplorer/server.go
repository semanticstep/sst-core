// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/semanticstep/sst-core/bboltproto"
	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/sstauth"
	"github.com/semanticstep/sst-core/tools/repositorymigrate"
	"github.com/google/uuid"
	"github.com/mr-tron/base58"
	"go.etcd.io/bbolt"
	"golang.org/x/oauth2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
)

const (
	defaultPageSize  = 100
	maxPageSize      = 500
	previewBytes     = 96
	shortHashLength  = 8
	base58HashLength = 44
)

type explorerServer struct {
	mu               sync.RWMutex
	db               *bbolt.DB
	dbPath           string
	repo             sst.Repository
	ctx              context.Context
	source           string
	mode             string
	isRemote         bool
	info             *sst.RepositoryInfo
	cachedGraph      *relationshipGraph
	warnings         []string
	profiles         []remoteProfile
	credentials      remoteCredentials
	configError      string
	selection        sourceRequest
	upgradePending   bool
	upgradeJobID     string
	authProvider     *configuredAuthProvider
	localUpgrades    localUpgradeOwner
	batchUpgrades    batchUpgradeOwner
	inspect          inspectionCall
	inspectionMu     sync.Mutex
	inspectionConn   *grpc.ClientConn
	localInspector   bboltproto.RepositoryInspectionServiceServer
	localInspectorDB *bbolt.DB
	sourceGeneration uint64
	ttl              ttlState
	branchDiff       branchDiffCache
}

type integrityResponse struct {
	sst.RepositoryIntegrityReport
	Level    string
	Degraded bool
	Warning  string
}

type integrityCheckFunc func(
	context.Context,
	sst.RepositoryIntegrityOptions,
) (sst.RepositoryIntegrityReport, error)

func runIntegrityCheck(
	ctx context.Context,
	allowCoreFallback bool,
	check integrityCheckFunc,
) (integrityResponse, error) {
	options := sst.RepositoryIntegrityOptions{Level: sst.RepositoryIntegrityFull, MaxIssues: 500}
	report, err := check(ctx, options)
	if allowCoreFallback && errors.Is(err, sst.ErrNotSupported) {
		options.Level = sst.RepositoryIntegrityCore
		report, err = check(ctx, options)
		if err == nil {
			return integrityResponse{
				RepositoryIntegrityReport: report,
				Level:                     "core",
				Degraded:                  true,
				Warning:                   "The remote server does not support Full integrity. Bleve and Document Vault checks were skipped.",
			}, nil
		}
	}
	return integrityResponse{RepositoryIntegrityReport: report, Level: "full"}, err
}

type sourceRequest struct {
	Mode    string `json:"mode"`
	Path    string `json:"path,omitempty"`
	Profile string `json:"profile,omitempty"`
	Entry   string `json:"entry,omitempty"`
}

type remoteProfile struct {
	Name string `json:"name"`
	Type string `json:"type"`
	URL  string `json:"url"`
}

type remoteCredentials struct {
	RealmURL, ClientID, ClientSecret, Username, Password string
}

type remoteEntriesRequest struct {
	Profile string `json:"profile"`
}

type migrationRequest struct {
	Source             string            `json:"source,omitempty"`
	UpgradeFallback    bool              `json:"upgradeFallback,omitempty"`
	AcceptSnapshotLoss bool              `json:"acceptSnapshotLoss,omitempty"`
	Destination        string            `json:"destination"`
	Branch             string            `json:"branch"`
	Revisions          map[string]string `json:"revisions,omitempty"`
}

type migrationResult struct {
	Output string `json:"output"`
}

type migrationProgressEvent struct {
	Type    string `json:"type"`
	Percent int    `json:"percent"`
	Message string `json:"message,omitempty"`
	Current int    `json:"current,omitempty"`
	Total   int    `json:"total,omitempty"`
	Unit    string `json:"unit,omitempty"`
	Result  any    `json:"result,omitempty"`
	Error   string `json:"error,omitempty"`
}

type migrationCommandProgress struct {
	Percent int    `json:"percent"`
	Message string `json:"message"`
	Current int    `json:"current,omitempty"`
	Total   int    `json:"total,omitempty"`
	Unit    string `json:"unit,omitempty"`
}

type migrationConflict struct {
	NamedGraphIRI string                      `json:"namedGraphIRI"`
	Revisions     []migrationConflictRevision `json:"revisions"`
}

type migrationConflictRevision struct {
	Hash       string                       `json:"hash"`
	Sources    []migrationConflictSource    `json:"sources"`
	CreatedBy  *migrationCommitInfo         `json:"createdBy,omitempty"`
	Comparison *migrationRevisionComparison `json:"comparison,omitempty"`
}

type migrationCommitInfo struct {
	Hash    string `json:"hash"`
	Author  string `json:"author,omitempty"`
	Date    string `json:"date,omitempty"`
	Message string `json:"message,omitempty"`
}

type migrationConflictSource struct {
	DatasetID  string `json:"datasetID"`
	DatasetIRI string `json:"datasetIRI"`
	Relation   string `json:"relation"`
	CommitHash string `json:"commitHash"`
}

type migrationRevisionComparison struct {
	ComparedTo string                `json:"comparedTo"`
	Added      int                   `json:"added"`
	Removed    int                   `json:"removed"`
	Samples    []migrationTripleDiff `json:"samples,omitempty"`
}

type migrationTripleDiff struct {
	Change    string `json:"change"`
	Subject   string `json:"subject"`
	Predicate string `json:"predicate"`
	Object    string `json:"object"`
}

type configuredAuthProvider struct {
	credentials remoteCredentials
	mu          sync.Mutex
	tokenSource oauth2.TokenSource
}

func (p *configuredAuthProvider) AuthProvider() {}
func (p *configuredAuthProvider) Info() (string, string, error) {
	return p.credentials.Username, p.credentials.Username, nil
}

func (p *configuredAuthProvider) Oauth2Token() (*oauth2.Token, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.tokenSource == nil {
		authCtx := context.WithValue(context.Background(), oauth2.HTTPClient, &http.Client{Timeout: 30 * time.Second})
		config := oauth2.Config{
			ClientID: p.credentials.ClientID, ClientSecret: p.credentials.ClientSecret,
			Endpoint: oauth2.Endpoint{TokenURL: strings.TrimRight(p.credentials.RealmURL, "/") + "/protocol/openid-connect/token"},
			Scopes:   []string{"openid", "roles", "email", "profile"},
		}
		token, err := config.PasswordCredentialsToken(authCtx, p.credentials.Username, p.credentials.Password)
		if err != nil {
			return nil, err
		}
		p.tokenSource = oauth2.ReuseTokenSource(token, config.TokenSource(authCtx, token))
	}
	return p.tokenSource.Token()
}

func loadRemoteConfiguration() ([]remoteProfile, remoteCredentials, error) {
	data, err := os.ReadFile(".env.sst-test")
	if err != nil {
		return nil, remoteCredentials{}, fmt.Errorf("cannot read .env.sst-test: %w", err)
	}
	var profiles []remoteProfile
	if err = json.Unmarshal(data, &profiles); err != nil {
		return nil, remoteCredentials{}, fmt.Errorf("invalid .env.sst-test: %w", err)
	}
	for _, profile := range profiles {
		if profile.Name == "" || profile.URL == "" || (profile.Type != "regular" && profile.Type != "super") {
			return nil, remoteCredentials{}, errors.New(".env.sst-test contains an invalid Remote Repository profile")
		}
	}
	values, err := loadDotEnvValues(remoteCredentialPaths())
	if err != nil {
		return profiles, remoteCredentials{}, err
	}
	credentials := remoteCredentials{
		RealmURL: values["SST_OIDC_REALM_URL"], ClientID: values["SST_OIDC_CLIENT_ID"],
		ClientSecret: values["SST_OIDC_CLIENT_SECRET"], Username: values["SST_USERNAME"], Password: values["SST_PASSWORD"],
	}
	if credentials.RealmURL == "" || credentials.ClientID == "" || credentials.ClientSecret == "" || credentials.Username == "" || credentials.Password == "" {
		return profiles, remoteCredentials{}, errors.New(".env.sst-cli is missing required OIDC credentials")
	}
	return profiles, credentials, nil
}

func remoteCredentialPaths() []string {
	paths := []string{".env.sst-cli"}
	if home, err := os.UserHomeDir(); err == nil {
		paths = append(paths, filepath.Join(home, ".env.sst-cli"))
	}
	return paths
}

func loadDotEnvValues(paths []string) (map[string]string, error) {
	for _, path := range paths {
		file, err := os.Open(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("cannot read %s: %w", path, err)
		}
		values := make(map[string]string)
		scanner := bufio.NewScanner(file)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			key, value, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			value = strings.TrimSpace(value)
			if len(value) >= 2 && ((value[0] == '"' && value[len(value)-1] == '"') || (value[0] == '\'' && value[len(value)-1] == '\'')) {
				value = value[1 : len(value)-1]
			}
			values[strings.TrimSpace(key)] = value
		}
		scanErr := scanner.Err()
		_ = file.Close()
		if scanErr != nil {
			return nil, scanErr
		}
		return values, nil
	}
	return nil, errors.New("cannot find .env.sst-cli")
}

func newUnconfiguredExplorerServer() *explorerServer {
	profiles, credentials, err := loadRemoteConfiguration()
	server := &explorerServer{profiles: profiles, credentials: credentials}
	if err != nil {
		server.configError = err.Error()
	}
	return server
}

type databaseOverview struct {
	Mode          string         `json:"mode"`
	Path          string         `json:"path"`
	Size          int64          `json:"size"`
	Datasets      int64          `json:"datasets,omitempty"`
	Commits       int64          `json:"commits,omitempty"`
	Revisions     int64          `json:"revisions,omitempty"`
	PageSize      int            `json:"pageSize"`
	FreePages     int            `json:"freePages"`
	PendingPages  int            `json:"pendingPages"`
	Buckets       []browserEntry `json:"buckets"`
	RawBuckets    bool           `json:"rawBuckets"`
	Warnings      []string       `json:"warnings,omitempty"`
	TransactionID string         `json:"transactionId,omitempty"`
	NextAfter     string         `json:"nextAfter,omitempty"`
	RawOnly       bool           `json:"rawOnly,omitempty"`
}

type bucketPage struct {
	Path          []pathPart     `json:"path"`
	Entries       []browserEntry `json:"entries"`
	NextAfter     string         `json:"nextAfter,omitempty"`
	TransactionID string         `json:"transactionId,omitempty"`
	SummaryNotice string         `json:"summaryNotice,omitempty"`
	DatasetIRI    string         `json:"datasetIRI,omitempty"`
}

type relationshipGraph struct {
	Nodes     []graphNode `json:"nodes"`
	Edges     []graphEdge `json:"edges"`
	Truncated bool        `json:"truncated"`
}

type datasetList struct {
	Items      []datasetListItem `json:"items"`
	NextCursor string            `json:"nextCursor,omitempty"`
}

type datasetListItem struct {
	ID            string   `json:"id"`
	Branches      []string `json:"branches,omitempty"`
	BranchesKnown bool     `json:"branchesKnown"`
}

type graphNode struct {
	ID     string     `json:"id"`
	Kind   string     `json:"kind"`
	Label  string     `json:"label"`
	Detail string     `json:"detail,omitempty"`
	Path   []pathPart `json:"path"`
	Focus  string     `json:"focus,omitempty"`
}

type graphEdge struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Label string `json:"label"`
}

type pathPart struct {
	Raw     string `json:"raw"`
	Display string `json:"display"`
}

type browserEntry struct {
	Raw            string             `json:"raw"`
	Key            string             `json:"key"`
	FullHash       string             `json:"fullHash,omitempty"`
	NamedGraphIRI  string             `json:"namedGraphIRI,omitempty"`
	Kind           string             `json:"kind"`
	ValueSize      int                `json:"valueSize,omitempty"`
	ValuePreview   string             `json:"valuePreview,omitempty"`
	Interpretation string             `json:"interpretation,omitempty"`
	Meaning        string             `json:"meaning,omitempty"`
	Identifier     string             `json:"identifier,omitempty"`
	References     []browserReference `json:"references,omitempty"`
	RawValue       string             `json:"rawValue,omitempty"`
	ValueTruncated bool               `json:"valueTruncated,omitempty"`
	Summary        *browserSummary    `json:"summary,omitempty"`
	ValueHash      string             `json:"valueHash,omitempty"`
}

type browserSummary struct {
	*bboltproto.InspectionSummary
	DefaultRevision  string `json:"defaultRevision,omitempty"`
	ReferencedCommit string `json:"referencedCommit,omitempty"`
	DetailsPending   bool   `json:"detailsPending,omitempty"`
}

func summaryForBrowser(summary *bboltproto.InspectionSummary) *browserSummary {
	if summary == nil {
		return nil
	}
	result := &browserSummary{InspectionSummary: summary}
	if hash := summary.GetDefaultNamedGraphRevision(); len(hash) == 32 {
		result.DefaultRevision = fullHashText(hash)
	}
	if hash := summary.GetReferencedCommit(); len(hash) == 32 {
		result.ReferencedCommit = fullHashText(hash)
	}
	return result
}

type browserReference struct {
	Label string     `json:"label"`
	Title string     `json:"title,omitempty"`
	Value string     `json:"value,omitempty"`
	Path  []pathPart `json:"path"`
	Focus string     `json:"focus,omitempty"`
}

func newExplorerServer(db *bbolt.DB, dbPath string) *explorerServer {
	return &explorerServer{db: db, dbPath: dbPath, source: dbPath, mode: "local-bbolt"}
}

func newRemoteExplorerServer(repo sst.Repository, ctx context.Context, remoteURL string) *explorerServer {
	return &explorerServer{repo: repo, ctx: ctx, source: remoteURL, mode: "remote", isRemote: true}
}

func (s *explorerServer) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/source", s.sourceStatus)
	mux.HandleFunc("POST /api/source", s.openSource)
	mux.HandleFunc("DELETE /api/source", s.clearSource)
	mux.HandleFunc("GET /api/remote-profiles", s.remoteProfiles)
	mux.HandleFunc("POST /api/remote-entries", s.remoteEntries)
	mux.HandleFunc("POST /api/integrity", s.checkIntegrity)
	mux.HandleFunc("POST /api/migrate", s.migrateRepository)
	mux.HandleFunc("POST /api/migration-analysis", s.analyzeMigration)
	for _, action := range []string{"plan", "start", "status"} {
		mux.HandleFunc("POST /api/upgrade/"+action, func(w http.ResponseWriter, r *http.Request) { s.handleUpgrade(w, r, action, callUpgradeRPC) })
		mux.HandleFunc("POST /api/upgrades/"+action, func(w http.ResponseWriter, r *http.Request) { s.handleBatchUpgrade(w, r, action) })
	}
	mux.HandleFunc("GET /api/overview", s.overview)
	mux.HandleFunc("GET /api/bucket", s.bucket)
	mux.HandleFunc("GET /api/value", s.inspectionValue)
	mux.HandleFunc("GET /api/ttl", s.turtleValue)
	mux.HandleFunc("GET /api/branch-diff", s.compareBranches)
	mux.HandleFunc("GET /api/references", s.inspectionReferences)
	mux.HandleFunc("GET /api/graph", s.graph)
	mux.HandleFunc("GET /api/datasets", s.datasets)
	assets, err := fs.Sub(webAssets, "web")
	if err != nil {
		panic(err)
	}
	mux.Handle("/", http.FileServer(http.FS(assets)))
	return mux
}

func (s *explorerServer) migrateRepository(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	var request migrationRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid migration request"))
		return
	}
	if (request.UpgradeFallback || request.Source != "") && !validateUpgradeRequest(w, r) {
		return
	}
	destination := strings.TrimSpace(request.Destination)
	if len(request.Revisions) != 0 {
		writeError(w, http.StatusBadRequest, errors.New("revision overrides are no longer supported; each Dataset retains its own revisions"))
		return
	}
	branch := strings.TrimSpace(request.Branch)
	if destination == "" {
		writeError(w, http.StatusBadRequest, errors.New("migration destination is required"))
		return
	}
	if branch == "" {
		branch = sst.DefaultBranch
	}

	if request.UpgradeFallback && !request.AcceptSnapshotLoss {
		writeError(w, http.StatusBadRequest, errors.New("explicit acceptance of Snapshot data losses is required"))
		return
	}
	source, displaySource, cleanup, err := s.prepareMigrationSource(r.Context(), request)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("create migration source Snapshot: %w", err))
		return
	}
	defer cleanup()

	args := []string{
		"snapshot",
		"--source", source, "--destination", destination, "--branch", branch,
	}
	for iri, hash := range request.Revisions {
		args = append(args, "--revision", iri+"="+hash)
	}
	if acceptsMigrationProgress(r) {
		args = append(args, "--progress")
		streamMigrationRun(w, r.Context(), args, func(output []byte) (any, error) {
			text := strings.ReplaceAll(string(output), source, "Repository Snapshot of "+displaySource)
			text = replaceMigrationDuration(text, time.Since(started))
			return migrationResult{Output: strings.TrimSpace(text)}, nil
		})
		return
	}
	var output, commandErrors bytes.Buffer
	err = repositorymigrate.Run(r.Context(), args, &output, &commandErrors)
	if err != nil {
		message := strings.TrimSpace(commandErrors.String())
		if message == "" {
			message = err.Error()
		}
		writeError(w, http.StatusBadRequest, fmt.Errorf("migration failed: %s", message))
		return
	}
	text := strings.ReplaceAll(output.String(), source, "Repository Snapshot of "+displaySource)
	text = replaceMigrationDuration(text, time.Since(started))
	writeJSON(w, migrationResult{Output: strings.TrimSpace(text)})
}

func replaceMigrationDuration(output string, duration time.Duration) string {
	lines := strings.Split(output, "\n")
	for index, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "Duration:") {
			lines[index] = fmt.Sprintf("  Duration:    %s", duration.Round(time.Millisecond))
		}
	}
	return strings.Join(lines, "\n")
}

func (s *explorerServer) analyzeMigration(w http.ResponseWriter, r *http.Request) {
	var request migrationRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid migration analysis request"))
		return
	}
	if (request.UpgradeFallback || request.Source != "") && !validateUpgradeRequest(w, r) {
		return
	}
	branch := strings.TrimSpace(request.Branch)
	if branch == "" {
		branch = sst.DefaultBranch
	}
	source, _, cleanup, err := s.prepareMigrationSource(r.Context(), request)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("create migration analysis Snapshot: %w", err))
		return
	}
	defer cleanup()

	args := []string{"analyze", "--source", source, "--branch", branch}
	if acceptsMigrationProgress(r) {
		args = append(args, "--progress")
		streamMigrationRun(w, r.Context(), args, func(output []byte) (any, error) {
			var conflicts []migrationConflict
			if err := json.Unmarshal(output, &conflicts); err != nil {
				return nil, fmt.Errorf("decode migration analysis: %w", err)
			}
			return conflicts, nil
		})
		return
	}
	var commandErrors bytes.Buffer
	var output bytes.Buffer
	err = repositorymigrate.Run(r.Context(), args, &output, &commandErrors)
	if err != nil {
		message := strings.TrimSpace(commandErrors.String())
		if message == "" {
			message = err.Error()
		}
		writeError(w, http.StatusBadRequest, fmt.Errorf("migration analysis failed: %s", message))
		return
	}
	var conflicts []migrationConflict
	if err := json.Unmarshal(output.Bytes(), &conflicts); err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Errorf("decode migration analysis: %w", err))
		return
	}
	writeJSON(w, conflicts)
}

func acceptsMigrationProgress(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Accept"), "application/x-ndjson")
}

func streamMigrationRun(
	w http.ResponseWriter,
	ctx context.Context,
	args []string,
	result func([]byte) (any, error),
) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, errors.New("streaming responses are not supported"))
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	encoder := json.NewEncoder(w)
	writeEvent := func(event migrationProgressEvent) {
		_ = encoder.Encode(event)
		flusher.Flush()
	}

	var output bytes.Buffer
	stderrReader, stderrWriter := io.Pipe()
	runResult := make(chan error, 1)
	go func() {
		runResult <- repositorymigrate.Run(ctx, args, &output, stderrWriter)
		_ = stderrWriter.Close()
	}()
	lines := make(chan string)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(stderrReader)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
	}()
	var commandErrors []string
	for lines != nil {
		line, open := <-lines
		if !open {
			lines = nil
			continue
		}
		var progress migrationCommandProgress
		if err := json.Unmarshal([]byte(line), &progress); err == nil && progress.Message != "" {
			writeEvent(migrationProgressEvent{
				Type: "progress", Percent: progress.Percent, Message: progress.Message,
				Current: progress.Current, Total: progress.Total, Unit: progress.Unit,
			})
		} else if text := strings.TrimSpace(line); text != "" {
			commandErrors = append(commandErrors, text)
		}
	}
	if err := <-runResult; err != nil {
		message := strings.Join(commandErrors, "\n")
		if message == "" {
			message = err.Error()
		}
		writeEvent(migrationProgressEvent{Type: "error", Error: message})
		return
	}
	value, err := result(output.Bytes())
	if err != nil {
		writeEvent(migrationProgressEvent{Type: "error", Error: err.Error()})
		return
	}
	writeEvent(migrationProgressEvent{Type: "result", Percent: 100, Result: value})
}

func copyMigrationDatabase(db *bbolt.DB) (string, func(), error) {
	temporaryDirectory, err := os.MkdirTemp("", "sst-repository-migration-")
	if err != nil {
		return "", func() {}, err
	}
	cleanup := func() { _ = os.RemoveAll(temporaryDirectory) }
	databasePath := filepath.Join(temporaryDirectory, "bbolt.db")
	if err := db.View(func(tx *bbolt.Tx) error {
		return tx.CopyFile(databasePath, 0o600)
	}); err != nil {
		cleanup()
		return "", func() {}, err
	}
	info, err := os.Stat(databasePath)
	if err != nil {
		cleanup()
		return "", func() {}, err
	}
	if err := os.Truncate(databasePath, bboltMappingSize(info.Size())); err != nil {
		cleanup()
		return "", func() {}, err
	}
	return databasePath, cleanup, nil
}

func bboltMappingSize(fileSize int64) int64 {
	const (
		minimumMappingSize  = int64(1 << 15)
		maximumDoublingSize = int64(1 << 30)
		maximumMappingStep  = int64(1 << 30)
	)
	mappingSize := minimumMappingSize
	for mappingSize < fileSize && mappingSize < maximumDoublingSize {
		mappingSize *= 2
	}
	if mappingSize >= fileSize {
		return mappingSize
	}
	return ((fileSize + maximumMappingStep - 1) / maximumMappingStep) * maximumMappingStep
}

func (s *explorerServer) checkIntegrity(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.requireSource(w) {
		return
	}
	if s.isRemote && s.repo == nil {
		writeError(w, http.StatusNotImplemented, errors.New("Repository API is unavailable; use raw BBolt inspection"))
		return
	}
	var response integrityResponse
	var err error
	if s.repo != nil {
		checkContext := r.Context()
		if s.isRemote && s.ctx != nil {
			if provider := sstauth.AuthProviderFromContext(s.ctx); provider != nil {
				checkContext = sstauth.ContextWithAuthProvider(checkContext, provider)
			}
		}
		response, err = runIntegrityCheck(checkContext, s.isRemote, s.repo.CheckIntegrity)
	} else {
		response, err = runIntegrityCheck(r.Context(), false, func(
			ctx context.Context,
			options sst.RepositoryIntegrityOptions,
		) (sst.RepositoryIntegrityReport, error) {
			return sst.CheckLocalRepository(ctx, filepath.Dir(s.dbPath), options)
		})
	}
	if err != nil {
		status := http.StatusInternalServerError
		if s.isRemote {
			status = http.StatusBadGateway
		}
		writeError(w, status, err)
		return
	}
	writeJSON(w, response)
}

func (s *explorerServer) sourceStatus(w http.ResponseWriter, _ *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	mode := s.mode
	writeJSON(w, map[string]any{"connected": mode != "", "mode": mode, "source": s.source, "path": s.selection.Path, "profile": s.selection.Profile, "entry": s.selection.Entry, "upgradePending": s.upgradePending})
}

func (s *explorerServer) remoteProfiles(w http.ResponseWriter, _ *http.Request) {
	if s.configError != "" {
		writeError(w, http.StatusServiceUnavailable, errors.New(s.configError))
		return
	}
	writeJSON(w, s.profiles)
}

func (s *explorerServer) remoteEntries(w http.ResponseWriter, r *http.Request) {
	var request remoteEntriesRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid Remote Repository profile request"))
		return
	}
	profile, err := s.remoteProfile(request.Profile)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if profile.Type != "super" {
		writeError(w, http.StatusBadRequest, errors.New("selected profile is not a SuperRepository"))
		return
	}
	ctx := s.remoteContext()
	superRepository, err := sst.OpenRemoteSuperRepository(ctx, profile.URL, grpc.WithTransportCredentials(credentials.NewTLS(nil)))
	if err != nil {
		writeError(w, http.StatusBadGateway, fmt.Errorf("cannot open Remote SuperRepository: %w", err))
		return
	}
	defer superRepository.Close()
	entries, err := superRepository.List(ctx)
	if err != nil {
		writeError(w, http.StatusBadGateway, fmt.Errorf("cannot list Repository Entries: %w", err))
		return
	}
	sort.Strings(entries)
	writeJSON(w, entries)
}

func (s *explorerServer) remoteProfile(name string) (remoteProfile, error) {
	if s.configError != "" {
		return remoteProfile{}, errors.New(s.configError)
	}
	for _, profile := range s.profiles {
		if profile.Name == name {
			return profile, nil
		}
	}
	return remoteProfile{}, fmt.Errorf("Remote Repository profile %q was not found", name)
}

func (s *explorerServer) remoteContext() context.Context {
	// One refreshable provider serves the browser session, including status
	// polling before a business Repository connection has been opened.
	s.mu.Lock()
	if s.authProvider == nil {
		s.authProvider = &configuredAuthProvider{credentials: s.credentials}
	}
	provider := s.authProvider
	s.mu.Unlock()
	return sstauth.ContextWithAuthProvider(context.Background(), provider)
}

func (s *explorerServer) openSource(w http.ResponseWriter, r *http.Request) {
	var request sourceRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid connection request"))
		return
	}
	var candidate *explorerServer
	switch request.Mode {
	case "local":
		resolved := strings.TrimSpace(request.Path)
		if resolved == "" {
			writeError(w, http.StatusBadRequest, errors.New("local Repository path is required"))
			return
		}
		info, err := os.Stat(resolved)
		if err != nil || !info.IsDir() {
			writeError(w, http.StatusBadRequest, errors.New("local Repository path must be an existing directory"))
			return
		}
		resolved, err = filepath.Abs(resolved)
		if err != nil {
			writeError(w, http.StatusBadRequest, fmt.Errorf("cannot resolve local Repository path: %w", err))
			return
		}
		resolved, err = repositorymigrate.LocalUpgradeDirectory(resolved)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		// Local management and browser opens use the same lock order. Never
		// reopen a file still owned by an in-process upgrade worker.
		s.localUpgrades.mu.Lock()
		defer s.localUpgrades.mu.Unlock()
		if s.localUpgrades.closed {
			writeError(w, http.StatusServiceUnavailable, errors.New("Explorer is shutting down"))
			return
		}
		if s.localUpgrades.sessions[localUpgradeKey(resolved)] != nil {
			writeError(w, http.StatusConflict, errors.New("a local upgrade is running; use Repository Upgrade to monitor it"))
			return
		}
		if err := s.releaseLocalBrowser(resolved); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		request.Path = resolved
		var repositoryInfo *sst.RepositoryInfo
		warnings := make([]string, 0)
		repo, repositoryErr := repositorymigrate.OpenLocalUpgradeRepository(resolved)
		if repositoryErr != nil {
			warnings = append(warnings, fmt.Sprintf("SST Repository API could not open this Repository: %v", repositoryErr))
		} else {
			local := &explorerServer{repo: repo, ctx: context.Background(), source: resolved, mode: "local"}
			infoSnapshot, infoErr := repo.Info(local.ctx, "")
			if infoErr != nil {
				warnings = append(warnings, fmt.Sprintf("SST Repository statistics are unavailable: %v", infoErr))
			} else {
				repositoryInfo = &infoSnapshot
			}
			if closeErr := repo.Close(); closeErr != nil {
				writeError(w, http.StatusInternalServerError, fmt.Errorf("cannot release local Repository: %w", closeErr))
				return
			}
		}
		dbPath := filepath.Join(resolved, "bbolt.db")
		db, err := bbolt.Open(dbPath, 0o400, &bbolt.Options{ReadOnly: true, Timeout: 2 * time.Second})
		if err != nil {
			writeError(w, http.StatusBadRequest, fmt.Errorf("cannot open Repository Bucket storage: %w", err))
			return
		}
		candidate = &explorerServer{
			db: db, dbPath: dbPath, source: resolved, mode: "local", info: repositoryInfo,
			warnings: warnings,
		}
	case "remote":
		profile, profileErr := s.remoteProfile(request.Profile)
		if profileErr != nil {
			writeError(w, http.StatusBadRequest, profileErr)
			return
		}
		remoteURL := profile.URL
		if profile.Type == "super" {
			entry := strings.TrimSpace(request.Entry)
			if entry == "" {
				writeError(w, http.StatusBadRequest, errors.New("a Repository Entry must be selected"))
				return
			}
			remoteURL += "#" + entry
		}
		ctx := s.remoteContext()
		transport := grpc.WithTransportCredentials(credentials.NewTLS(nil))
		openCtx, cancelOpen := context.WithTimeout(ctx, 30*time.Second)
		repo, err := sst.OpenRemoteRepository(openCtx, remoteURL, transport)
		cancelOpen()
		if err != nil {
			probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			_, inspectionErr := callInspectionRPC(probeCtx, remoteURL, &bboltproto.ReadBucketRequest{Limit: 1})
			cancel()
			if inspectionErr != nil {
				writeError(w, http.StatusBadGateway, fmt.Errorf("cannot open remote Repository: %w; BBolt inspection: %v", err, inspectionErr))
				return
			}
			candidate = &explorerServer{
				ctx: ctx, source: remoteURL, mode: "remote", isRemote: true,
				warnings: []string{"Repository API is unavailable; raw BBolt inspection is available: " + err.Error()},
			}
		} else {
			candidate = newRemoteExplorerServer(repo, ctx, remoteURL)
		}
	default:
		writeError(w, http.StatusBadRequest, errors.New("mode must be local or remote"))
		return
	}

	s.mu.Lock()
	s.closeSourceLocked()
	s.db, s.dbPath, s.repo, s.ctx, s.source, s.mode, s.isRemote, s.info, s.cachedGraph, s.warnings = candidate.db, candidate.dbPath, candidate.repo, candidate.ctx, candidate.source, candidate.mode, candidate.isRemote, candidate.info, candidate.cachedGraph, candidate.warnings
	s.selection = request
	s.mu.Unlock()
	writeJSON(w, map[string]bool{"connected": true})
}

func (s *explorerServer) clearSource(w http.ResponseWriter, _ *http.Request) {
	s.closeSource()
	writeJSON(w, map[string]bool{"connected": false})
}

func (s *explorerServer) closeSource() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closeSourceLocked()
}

func (s *explorerServer) closeSourceLocked() {
	s.sourceGeneration++
	s.ttl.stop()
	s.branchDiff.clear()
	s.inspectionMu.Lock()
	s.localInspector, s.localInspectorDB = nil, nil
	if s.inspectionConn != nil {
		_ = s.inspectionConn.Close()
		s.inspectionConn = nil
	}
	s.inspectionMu.Unlock()
	if s.db != nil {
		_ = s.db.Close()
	}
	if s.repo != nil {
		_ = s.repo.Close()
	}
	s.db, s.repo, s.ctx, s.dbPath, s.source, s.mode, s.isRemote, s.info, s.cachedGraph, s.warnings = nil, nil, nil, "", "", "", false, nil, nil, nil
	s.selection = sourceRequest{}
	s.upgradePending = false
	s.upgradeJobID = ""
}

func (s *explorerServer) requireSource(w http.ResponseWriter) bool {
	if s.db == nil && s.repo == nil && !(s.isRemote && s.source != "") {
		writeError(w, http.StatusConflict, errors.New("no Repository is open"))
		return false
	}
	return true
}

func (s *explorerServer) datasets(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.requireSource(w) {
		return
	}
	if s.isRemote && s.repo == nil {
		writeError(w, http.StatusNotImplemented, errors.New("Dataset API is unavailable; use raw BBolt inspection"))
		return
	}
	limit := 30
	if raw := r.URL.Query().Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 100 {
			writeError(w, http.StatusBadRequest, errors.New("Dataset limit must be between 1 and 100"))
			return
		}
		limit = parsed
	}
	query := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("query")))
	cursor := r.URL.Query().Get("cursor")
	items := make([]datasetListItem, 0)
	if s.repo != nil {
		err := s.repo.ForDatasets(s.ctx, func(dataset sst.Dataset) error {
			identified, ok := dataset.(datasetWithID)
			if !ok {
				return nil
			}
			id := identified.ID().String()
			if query != "" && !strings.Contains(strings.ToLower(id), query) {
				return nil
			}
			items = append(items, datasetListItem{ID: id})
			return nil
		})
		if err != nil {
			writeError(w, http.StatusBadGateway, err)
			return
		}
	} else {
		err := s.db.View(func(tx *bbolt.Tx) error {
			bucket := tx.Bucket([]byte("ds"))
			if bucket == nil {
				return nil
			}
			return bucket.ForEach(func(key, _ []byte) error {
				if len(key) != len(uuid.UUID{}) {
					return nil
				}
				id := uuid.UUID(key).String()
				if query != "" && !strings.Contains(strings.ToLower(id), query) {
					return nil
				}
				names := make([]string, 0)
				dataset := bucket.Bucket(key)
				_ = dataset.ForEach(func(branchKey, _ []byte) error {
					if len(branchKey) > 1 && branchKey[0] == 0 {
						names = append(names, string(branchKey[1:]))
					}
					return nil
				})
				sort.Strings(names)
				items = append(items, datasetListItem{ID: id, Branches: names, BranchesKnown: true})
				return nil
			})
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	start := 0
	if cursor != "" {
		start = sort.Search(len(items), func(i int) bool { return items[i].ID > cursor })
	}
	end := min(start+limit, len(items))
	result := datasetList{Items: items[start:end]}
	if end < len(items) && end > start {
		result.NextCursor = items[end-1].ID
	}
	writeJSON(w, result)
}

func (s *explorerServer) graph(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.requireSource(w) {
		return
	}
	if s.isRemote && s.repo == nil {
		writeError(w, http.StatusNotImplemented, errors.New("relationship API is unavailable; use raw BBolt inspection"))
		return
	}
	limit := 300
	if raw := r.URL.Query().Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 1000 {
			writeError(w, http.StatusBadRequest, errors.New("graph limit must be between 1 and 1000"))
			return
		}
		limit = parsed
	}
	commitLimit := 20
	if raw := r.URL.Query().Get("commitLimit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 200 {
			writeError(w, http.StatusBadRequest, errors.New("Commit limit must be between 1 and 200"))
			return
		}
		commitLimit = parsed
	}
	datasetID := strings.TrimSpace(r.URL.Query().Get("dataset"))

	result := relationshipGraph{Nodes: make([]graphNode, 0), Edges: make([]graphEdge, 0)}
	if s.cachedGraph != nil {
		writeJSON(w, limitRelationshipGraph(*s.cachedGraph, limit))
		return
	}
	if s.repo != nil {
		var err error
		if datasetID == "" {
			err = s.repositoryGraph(&result, limit)
		} else {
			err = s.repositoryDatasetGraph(&result, limit, datasetID, commitLimit)
		}
		if err != nil {
			writeError(w, http.StatusBadGateway, err)
			return
		}
		writeJSON(w, result)
		return
	}
	err := s.db.View(func(tx *bbolt.Tx) error {
		builder := newGraphBuilder(&result, limit)
		if datasetID != "" {
			id, parseErr := uuid.Parse(datasetID)
			if parseErr != nil {
				return fmt.Errorf("invalid Dataset UUID: %w", parseErr)
			}
			builder.readSelectedDataset(tx, id, commitLimit)
			return nil
		}
		datasets := tx.Bucket([]byte("ds"))
		builder.readDatasets(datasets)
		builder.readCommits(tx.Bucket([]byte("c")), datasets)
		builder.readDatasetRevisions(tx.Bucket([]byte("dsr")), datasets)
		return nil
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, result)
}

func (s *explorerServer) repositoryDatasetGraph(result *relationshipGraph, limit int, selected string, commitLimit int) error {
	builder := newGraphBuilder(result, limit)
	found := false
	err := s.repo.ForDatasets(s.ctx, func(dataset sst.Dataset) error {
		identified, ok := dataset.(datasetWithID)
		if !ok || identified.ID().String() != selected {
			return nil
		}
		found = true
		datasetID := identified.ID()
		datasetNode := builder.addNode("Dataset", "ds", datasetID[:])
		builder.setNodeDetail(datasetNode, dataset.IRI().String())
		branches, err := dataset.Branches(s.ctx)
		if err != nil {
			return err
		}
		for name, commit := range branches {
			commitNode := builder.addNode("Commit", "c", commit[:])
			builder.addEdge(datasetNode, commitNode, "Branch "+name)
		}
		unnamedCommits, err := dataset.UnnamedCommitRefs(s.ctx)
		if err != nil {
			return err
		}
		for _, commit := range unnamedCommits {
			builder.addEdge(datasetNode, builder.addNode("Commit", "c", commit[:]), "Unnamed Commit")
		}
		page, err := dataset.CommitHistoryPage(s.ctx, sst.DatasetHistoryOptions{PageSize: commitLimit})
		if err != nil {
			return err
		}
		for _, entry := range page.Entries {
			commitNode := builder.addNode("Commit", "c", entry.Commit[:])
			builder.setNodeDetail(commitNode, entry.Message)
			dsrNode := builder.addNode("DatasetRevision", "dsr", entry.DatasetRevision[:])
			builder.setNodeDetail(dsrNode, dataset.IRI().String())
			builder.addEdge(commitNode, dsrNode, "Revision")
			for _, parent := range entry.ParentCommits {
				builder.addEdge(commitNode, builder.addNode("Commit", "c", parent[:]), "Parent")
			}
			if !entry.DefaultNamedGraphRevision.IsNil() {
				builder.addEdge(dsrNode, builder.addNode("NamedGraphRevision", "ngr", entry.DefaultNamedGraphRevision[:]), "Default")
			}
			for importedIRI, importedRevision := range entry.ImportedDatasetRevisions {
				importedNode := builder.addNode("DatasetRevision", "dsr", importedRevision[:])
				builder.setNodeDetail(importedNode, importedIRI.String())
				builder.addEdge(dsrNode, importedNode, "Imports Dataset")
				if ngr, ok := entry.ImportedNamedGraphRevisions[importedIRI]; ok {
					builder.addEdge(importedNode, builder.addNode("NamedGraphRevision", "ngr", ngr[:]), "Default")
				}
			}
		}
		if page.NextCursor != "" {
			result.Truncated = true
		}
		return nil
	})
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("Dataset %s was not found", selected)
	}
	return nil
}

func limitRelationshipGraph(source relationshipGraph, limit int) relationshipGraph {
	if len(source.Nodes) <= limit {
		return source
	}
	result := relationshipGraph{Nodes: append([]graphNode(nil), source.Nodes[:limit]...), Truncated: true}
	included := make(map[string]struct{}, len(result.Nodes))
	for _, node := range result.Nodes {
		included[node.ID] = struct{}{}
	}
	for _, edge := range source.Edges {
		if _, ok := included[edge.From]; !ok {
			continue
		}
		if _, ok := included[edge.To]; ok {
			result.Edges = append(result.Edges, edge)
		}
	}
	return result
}

type datasetWithID interface {
	ID() uuid.UUID
}

func (s *explorerServer) repositoryGraph(result *relationshipGraph, limit int) error {
	builder := newGraphBuilder(result, limit)
	return s.repo.ForDatasets(s.ctx, func(dataset sst.Dataset) error {
		identified, ok := dataset.(datasetWithID)
		if !ok {
			return errors.New("Dataset does not expose its UUID")
		}
		datasetID := identified.ID()
		datasetNode := builder.addNode("Dataset", "ds", datasetID[:])
		builder.setNodeDetail(datasetNode, dataset.IRI().String())
		branches, err := dataset.Branches(s.ctx)
		if err != nil {
			return err
		}
		for name, commit := range branches {
			commitNode := builder.addNode("Commit", "c", commit[:])
			builder.addEdge(datasetNode, commitNode, "Branch "+name)
		}
		unnamedCommits, err := dataset.UnnamedCommitRefs(s.ctx)
		if err != nil {
			return err
		}
		for _, commit := range unnamedCommits {
			builder.addEdge(datasetNode, builder.addNode("Commit", "c", commit[:]), "Unnamed Commit")
		}
		cursor := ""
		for {
			page, pageErr := dataset.CommitHistoryPage(s.ctx, sst.DatasetHistoryOptions{PageSize: 500, Cursor: cursor})
			if pageErr != nil {
				return pageErr
			}
			for _, entry := range page.Entries {
				commitNode := builder.addNode("Commit", "c", entry.Commit[:])
				builder.setNodeDetail(commitNode, entry.Message)
				dsrNode := builder.addNode("DatasetRevision", "dsr", entry.DatasetRevision[:])
				builder.setNodeDetail(dsrNode, dataset.IRI().String())
				builder.addEdge(commitNode, dsrNode, "Revision")
				for _, parent := range entry.ParentCommits {
					parentNode := builder.addNode("Commit", "c", parent[:])
					builder.addEdge(commitNode, parentNode, "Parent")
				}
				if !entry.DefaultNamedGraphRevision.IsNil() {
					ngrNode := builder.addNode("NamedGraphRevision", "ngr", entry.DefaultNamedGraphRevision[:])
					builder.addEdge(dsrNode, ngrNode, "Default")
				}
				for importedIRI, importedRevision := range entry.ImportedDatasetRevisions {
					importedNode := builder.addNode("DatasetRevision", "dsr", importedRevision[:])
					builder.setNodeDetail(importedNode, importedIRI.String())
					builder.addEdge(dsrNode, importedNode, "Imports Dataset")
					if ngr, ok := entry.ImportedNamedGraphRevisions[importedIRI]; ok {
						builder.addEdge(importedNode, builder.addNode("NamedGraphRevision", "ngr", ngr[:]), "Default")
					}
				}
			}
			if page.NextCursor == "" || result.Truncated {
				break
			}
			cursor = page.NextCursor
		}
		return nil
	})
}

type graphBuilder struct {
	graph *relationshipGraph
	limit int
	nodes map[string]struct{}
	edges map[string]int
}

func newGraphBuilder(graph *relationshipGraph, limit int) *graphBuilder {
	return &graphBuilder{graph: graph, limit: limit, nodes: make(map[string]struct{}), edges: make(map[string]int)}
}

func (b *graphBuilder) readDatasets(datasets *bbolt.Bucket) {
	if datasets == nil {
		return
	}
	_ = datasets.ForEach(func(datasetID, _ []byte) error {
		dataset := datasets.Bucket(datasetID)
		if dataset == nil || len(datasetID) != 16 {
			return nil
		}
		datasetNode := b.addNode("Dataset", "ds", datasetID)
		datasetUUID, err := uuid.FromBytes(datasetID)
		if err == nil {
			b.setNodeDetail(datasetNode, rawDatasetIRI(dataset, datasetUUID))
		}
		_ = dataset.ForEach(func(key, value []byte) error {
			if len(key) > 1 && key[0] == 0 && len(value) == 32 {
				commitNode := b.addNode("Commit", "c", value)
				b.addEdge(datasetNode, commitNode, "Branch "+string(key[1:]))
			} else if len(key) == 1+len(value) && key[0] == 2 && len(value) == 32 {
				commitNode := b.addNode("Commit", "c", value)
				b.addEdge(datasetNode, commitNode, "Unnamed Commit")
			}
			return nil
		})
		return nil
	})
}

func (b *graphBuilder) readCommits(commits, datasets *bbolt.Bucket) {
	if commits == nil {
		return
	}
	_ = commits.ForEach(func(commitHash, _ []byte) error {
		commit := commits.Bucket(commitHash)
		if commit == nil || len(commitHash) != 32 {
			return nil
		}
		commitNode := b.addNode("Commit", "c", commitHash)
		b.setNodeDetail(commitNode, string(commit.Get([]byte("message"))))
		_ = commit.ForEach(func(key, value []byte) error {
			if len(key) == 17 && key[0] == 0 && len(value) >= 32 {
				datasetNode := b.addNode("Dataset", "ds", key[1:])
				dsrNode := b.addNode("DatasetRevision", "dsr", value[:32])
				if datasetID, err := uuid.FromBytes(key[1:]); err == nil && datasets != nil {
					if dataset := datasets.Bucket(datasetID[:]); dataset != nil {
						iri := rawDatasetIRI(dataset, datasetID)
						b.setNodeDetail(datasetNode, iri)
						b.setNodeDetail(dsrNode, iri)
					}
				}
				b.addEdge(commitNode, dsrNode, "Revision")
				for offset := 32; offset+32 <= len(value); offset += 32 {
					parentNode := b.addNode("Commit", "c", value[offset:offset+32])
					b.addEdge(commitNode, parentNode, "Parent")
				}
			}
			return nil
		})
		return nil
	})
}

func (b *graphBuilder) readDatasetRevisions(revisions, datasets *bbolt.Bucket) {
	if revisions == nil {
		return
	}
	_ = revisions.ForEach(func(revisionHash, _ []byte) error {
		revision := revisions.Bucket(revisionHash)
		if revision == nil || len(revisionHash) != 32 {
			return nil
		}
		dsrNode := b.addNode("DatasetRevision", "dsr", revisionHash)
		_ = revision.ForEach(func(key, value []byte) error {
			switch {
			case len(key) == 1 && key[0] == 0 && len(value) == 32:
				ngrNode := b.addNode("NamedGraphRevision", "ngr", value)
				b.addEdge(dsrNode, ngrNode, "Default")
			case len(key) == 17 && key[0] == 0 && len(value) == 32:
				importNode := b.addNode("DatasetRevision", "dsr", value)
				if importedID, err := uuid.FromBytes(key[1:]); err == nil {
					iri := importedID.URN()
					if datasets != nil {
						if dataset := datasets.Bucket(importedID[:]); dataset != nil {
							iri = rawDatasetIRI(dataset, importedID)
						}
					}
					b.setNodeDetail(importNode, iri)
				}
				b.addEdge(dsrNode, importNode, "Imports Dataset")
				if ngr := revision.Get(append([]byte{1}, key[1:]...)); len(ngr) == 32 {
					b.addEdge(importNode, b.addNode("NamedGraphRevision", "ngr", ngr), "Default")
				}
			}
			return nil
		})
		return nil
	})
}

func (b *graphBuilder) readSelectedDataset(tx *bbolt.Tx, datasetID uuid.UUID, commitLimit int) {
	datasets := tx.Bucket([]byte("ds"))
	commits := tx.Bucket([]byte("c"))
	revisions := tx.Bucket([]byte("dsr"))
	if datasets == nil {
		return
	}
	dataset := datasets.Bucket(datasetID[:])
	if dataset == nil {
		return
	}
	datasetNode := b.addNode("Dataset", "ds", datasetID[:])
	datasetIRI := rawDatasetIRI(dataset, datasetID)
	b.setNodeDetail(datasetNode, datasetIRI)
	queue := make([][]byte, 0)
	seen := make(map[string]struct{})
	_ = dataset.ForEach(func(key, value []byte) error {
		switch {
		case len(key) > 1 && key[0] == 0 && len(value) == 32:
			commitHash := append([]byte(nil), value...)
			b.addEdge(datasetNode, b.addNode("Commit", "c", commitHash), "Branch "+string(key[1:]))
			queue = append(queue, commitHash)
		case len(key) == 1+len(value) && key[0] == 2 && len(value) == 32:
			commitHash := append([]byte(nil), value...)
			b.addEdge(datasetNode, b.addNode("Commit", "c", commitHash), "Unnamed Commit")
			queue = append(queue, commitHash)
		}
		return nil
	})
	for len(queue) > 0 && len(seen) < commitLimit {
		commitHash := queue[0]
		queue = queue[1:]
		if _, exists := seen[string(commitHash)]; exists {
			continue
		}
		seen[string(commitHash)] = struct{}{}
		commitNode := b.addNode("Commit", "c", commitHash)
		if commits == nil {
			continue
		}
		commit := commits.Bucket(commitHash)
		if commit == nil {
			continue
		}
		b.setNodeDetail(commitNode, string(commit.Get([]byte("message"))))
		value := commit.Get(append([]byte{0}, datasetID[:]...))
		if len(value) < 32 {
			continue
		}
		dsrHash := value[:32]
		dsrNode := b.addNode("DatasetRevision", "dsr", dsrHash)
		b.setNodeDetail(dsrNode, datasetIRI)
		b.addEdge(commitNode, dsrNode, "Revision")
		b.readOneDatasetRevision(revisions, datasets, dsrHash, dsrNode)
		for offset := 32; offset+32 <= len(value); offset += 32 {
			parent := append([]byte(nil), value[offset:offset+32]...)
			b.addEdge(commitNode, b.addNode("Commit", "c", parent), "Parent")
			queue = append(queue, parent)
		}
	}
	if len(queue) > 0 {
		b.graph.Truncated = true
	}
}

func (b *graphBuilder) readOneDatasetRevision(revisions, datasets *bbolt.Bucket, hash []byte, dsrNode string) {
	if revisions == nil {
		return
	}
	revision := revisions.Bucket(hash)
	if revision == nil {
		return
	}
	_ = revision.ForEach(func(key, value []byte) error {
		switch {
		case len(key) == 1 && key[0] == 0 && len(value) == 32:
			b.addEdge(dsrNode, b.addNode("NamedGraphRevision", "ngr", value), "Default")
		case len(key) == 17 && key[0] == 0 && len(value) == 32:
			importedNode := b.addNode("DatasetRevision", "dsr", value)
			if importedID, err := uuid.FromBytes(key[1:]); err == nil {
				iri := importedID.URN()
				if datasets != nil {
					if dataset := datasets.Bucket(importedID[:]); dataset != nil {
						iri = rawDatasetIRI(dataset, importedID)
					}
				}
				b.setNodeDetail(importedNode, iri)
			}
			b.addEdge(dsrNode, importedNode, "Imports Dataset")
			if ngr := revision.Get(append([]byte{1}, key[1:]...)); len(ngr) == 32 {
				b.addEdge(importedNode, b.addNode("NamedGraphRevision", "ngr", ngr), "Default")
			}
		}
		return nil
	})
}

func (b *graphBuilder) addNode(kind, bucket string, key []byte) string {
	id := bucket + ":" + encode(key)
	if _, exists := b.nodes[id]; exists {
		return id
	}
	if len(b.graph.Nodes) >= b.limit {
		b.graph.Truncated = true
		return ""
	}
	b.nodes[id] = struct{}{}
	b.graph.Nodes = append(b.graph.Nodes, graphNode{
		ID: id, Kind: kind, Label: shortDisplay(key), Path: referencePath(bucket, key), Focus: referenceFocus(bucket, key),
	})
	return id
}

func rawDatasetIRI(dataset *bbolt.Bucket, id uuid.UUID) string {
	if id.Version() != 5 {
		return id.URN()
	}
	return string(dataset.Get([]byte{3}))
}

func (b *graphBuilder) setNodeDetail(id, detail string) {
	if id == "" || detail == "" {
		return
	}
	for index := range b.graph.Nodes {
		if b.graph.Nodes[index].ID == id {
			b.graph.Nodes[index].Detail = detail
			return
		}
	}
}

func (b *graphBuilder) addEdge(from, to, label string) {
	if from == "" || to == "" {
		return
	}
	pair := from + "\x00" + to
	if strings.HasPrefix(label, "Branch ") {
		key := "branch\x00" + pair
		if index, exists := b.edges[key]; exists {
			branch := strings.TrimPrefix(label, "Branch ")
			b.graph.Edges[index].Label = strings.Replace(b.graph.Edges[index].Label, "Branch ", "Branches ", 1) + ", " + branch
			return
		}
		b.edges[key] = len(b.graph.Edges)
		b.graph.Edges = append(b.graph.Edges, graphEdge{From: from, To: to, Label: label})
		return
	}
	key := label + "\x00" + pair
	if label == "Default" {
		key = "named-graph\x00" + pair
	}
	if _, exists := b.edges[key]; exists {
		return
	}
	b.edges[key] = len(b.graph.Edges)
	b.graph.Edges = append(b.graph.Edges, graphEdge{From: from, To: to, Label: label})
}

func shortDisplay(value []byte) string {
	if len(value) == 32 {
		return hashText(value)
	}
	display := displayBytes(value)
	return display
}

func (s *explorerServer) overview(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.requireSource(w) {
		return
	}
	if s.isRemote {
		s.remoteOverview(w, r)
		return
	}
	if s.repo != nil {
		info, err := s.repo.Info(s.ctx, "")
		if err != nil {
			writeError(w, http.StatusBadGateway, err)
			return
		}
		writeJSON(w, databaseOverview{
			Mode: s.mode, Path: s.source, Size: info.MasterDBSize, Datasets: info.NumberOfDatasets,
			Commits: info.NumberOfCommits, Revisions: info.NumberOfDatasetRevisions,
		})
		return
	}
	info, err := os.Stat(s.dbPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	stats := s.db.Stats()
	result := databaseOverview{
		Mode:         "local",
		Path:         s.source,
		Size:         info.Size(),
		PageSize:     s.db.Info().PageSize,
		FreePages:    stats.FreePageN,
		PendingPages: stats.PendingPageN,
		Buckets:      make([]browserEntry, 0),
		RawBuckets:   true,
		Warnings:     append([]string(nil), s.warnings...),
	}
	if s.info != nil {
		result.Datasets = s.info.NumberOfDatasets
		result.Commits = s.info.NumberOfCommits
		result.Revisions = s.info.NumberOfDatasetRevisions
	}
	err = s.db.View(func(tx *bbolt.Tx) error {
		return tx.ForEach(func(name []byte, bucket *bbolt.Bucket) error {
			result.Buckets = append(result.Buckets, entryFor(name, nil, true, nil))
			_ = bucket
			return nil
		})
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, result)
}

func (s *explorerServer) bucket(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.requireSource(w) {
		return
	}
	if !s.isRemote && s.db == nil {
		writeError(w, http.StatusNotImplemented, errors.New("raw Bucket inspection is not available when a Repository is opened through the SST API"))
		return
	}
	if !s.isRemote && len(r.URL.Query()["path"]) == 0 {
		writeError(w, http.StatusBadRequest, errors.New("at least one path component is required"))
		return
	}
	s.inspectionBucketPage(w, r)
}

func entryFor(key, value []byte, isBucket bool, path [][]byte) browserEntry {
	kind := "value"
	if isBucket {
		kind = "bucket"
	}
	entry := browserEntry{
		Raw:            encode(key),
		Key:            displayBytes(key),
		Kind:           kind,
		ValueSize:      len(value),
		Interpretation: interpret(path, key, value, isBucket),
		References:     references(path, key, value, isBucket),
	}
	if !isBucket {
		entry.ValuePreview = preview(value)
	}
	if len(key) == 32 {
		entry.FullHash = fullHashText(key)
	}
	if len(path) == 1 && string(path[0]) == "log" && len(key) == 8 {
		entry.Key = strconv.FormatUint(binary.BigEndian.Uint64(key), 10)
	}
	if len(path) == 1 && string(path[0]) == "ngr" && !isBucket {
		entry.NamedGraphIRI = inspectionNamedGraphIRI(value)
		entry.Interpretation = entry.NamedGraphIRI
		if entry.NamedGraphIRI == "" {
			entry.Interpretation = "NamedGraph IRI unavailable"
		}
	}
	if len(path) == 2 && string(path[0]) == "dsr" && len(value) == 32 && !isBucket {
		entry.ValueHash = fullHashText(value)
		entry.ValuePreview = entry.ValueHash
	}
	if len(path) == 2 && string(path[0]) == "dsr" && !isBucket {
		switch {
		case bytes.Equal(key, []byte{0}):
			entry.Meaning = "Default NamedGraphRevision"
		case bytes.Equal(key, []byte{2}):
			entry.Meaning = "Creating Commit"
		case len(key) == 17 && (key[0] == 0 || key[0] == 1):
			entry.Meaning = "NamedGraph"
			if key[0] == 0 {
				entry.Meaning = "Directly imported Dataset"
			}
			entry.Identifier = uuid.UUID(key[1:]).String()
		default:
			entry.Meaning = "Unknown record"
		}
	}
	if len(path) == 2 && string(path[0]) == "c" && !isBucket {
		switch {
		case string(key) == "message":
			entry.Meaning = "Commit message"
			entry.Summary = summaryForBrowser(&bboltproto.InspectionSummary{Message: strings.ToValidUTF8(string(value), "\uFFFD")})
		case string(key) == "author" || string(key) == "committer":
			entry.Meaning = "Commit author"
			if string(key) == "committer" {
				entry.Meaning = "Commit committer"
			}
			summary := &bboltproto.InspectionSummary{Details: "Invalid encoded author"}
			if len(value) >= 8 {
				seconds := int64(binary.BigEndian.Uint64(value[len(value)-8:]))
				if seconds >= -62135596800 && seconds <= 253402300799 {
					summary.Author = strings.ToValidUTF8(string(value[:len(value)-8]), "\uFFFD")
					summary.Timestamp = time.Unix(seconds, 0).UTC().Format(time.RFC3339)
					summary.Details = ""
				}
			}
			entry.Summary = summaryForBrowser(summary)
		case len(key) == 17 && (key[0] == 0 || key[0] == 1):
			entry.Meaning = "Dataset revision"
			if key[0] == 1 {
				entry.Meaning = "Imported Dataset Commit context"
			}
			entry.Identifier = uuid.UUID(key[1:]).String()
		default:
			entry.Meaning = "Unknown record"
		}
	}
	return entry
}

func references(path [][]byte, key, value []byte, isBucket bool) []browserReference {
	if len(path) == 0 {
		return nil
	}
	root := string(path[0])
	if root == "ds" && len(path) == 2 && !isBucket && len(key) > 0 {
		switch key[0] {
		case 0:
			return hashReference("Commit", "c", value)
		case 2:
			return hashReference("Commit", "c", key[1:])
		}
	}
	if root == "c" && len(path) == 2 && !isBucket {
		if len(key) == 17 && key[0] == 0 {
			result := uuidReference("Dataset", "ds", key[1:])
			result = append(result, hashReference("DatasetRevision", "dsr", firstBytes(value, 32))...)
			return append(result, hashReferences("Parent Commit", "c", value[min(len(value), 32):])...)
		}
		if len(key) == 17 && key[0] == 1 {
			result := uuidReference("Imported Dataset", "ds", key[1:])
			return append(result, hashReferences("Commit context", "c", value)...)
		}
	}
	if root == "dsr" && len(path) == 2 && !isBucket && len(key) > 0 {
		switch {
		case len(key) == 1 && key[0] == 0:
			return hashReference("Default NamedGraphRevision", "ngr", value)
		case len(key) == 1 && key[0] == 2:
			return hashReference("Creating Commit", "c", value)
		case len(key) == 17 && key[0] == 0:
			result := uuidReference("Imported Dataset", "ds", key[1:])
			return append(result, hashReference("Imported DatasetRevision", "dsr", value)...)
		case len(key) == 17 && key[0] == 1:
			return hashReference("NamedGraphRevision", "ngr", value)
		}
	}
	return nil
}

func hashReference(label, bucket string, value []byte) []browserReference {
	if len(value) != 32 {
		return nil
	}
	return []browserReference{{
		Label: label + " " + fullHashText(value), Title: label, Value: fullHashText(value), Path: referencePath(bucket, value), Focus: referenceFocus(bucket, value),
	}}
}

func hashReferences(label, bucket string, value []byte) []browserReference {
	if len(value) == 0 || len(value)%32 != 0 {
		return nil
	}
	result := make([]browserReference, 0, len(value)/32)
	for offset := 0; offset < len(value); offset += 32 {
		result = append(result, hashReference(label, bucket, value[offset:offset+32])...)
	}
	return result
}

func uuidReference(label, bucket string, value []byte) []browserReference {
	id, err := uuid.FromBytes(value)
	if err != nil {
		return nil
	}
	return []browserReference{{Label: label + " " + id.String(), Title: label, Value: id.String(), Path: referencePath(bucket, value)}}
}

func referencePath(bucket string, key []byte) []pathPart {
	if bucket == "ngr" {
		return []pathPart{{Raw: encode([]byte(bucket)), Display: bucket}}
	}
	return []pathPart{
		{Raw: encode([]byte(bucket)), Display: bucket},
		{Raw: encode(key), Display: displayBytes(key)},
	}
}

func referenceFocus(bucket string, key []byte) string {
	if bucket == "ngr" {
		return encode(key)
	}
	return ""
}

func firstBytes(value []byte, size int) []byte {
	if len(value) < size {
		return nil
	}
	return value[:size]
}

func interpret(path [][]byte, key, value []byte, isBucket bool) string {
	if len(path) == 0 {
		switch string(key) {
		case "ds":
			return "Datasets — Dataset IRIs, Branches, and Commit references"
		case "c":
			return "Commits — messages, authors, timestamps, and Revision references"
		case "dsr":
			return "DatasetRevisions — default NamedGraphRevisions, direct imports, and flattened indexes"
		case "ngr":
			return "NamedGraphRevisions — binary SST content keyed by Revision Hash"
		case "log":
			return "Repository operation logs"
		case "document_info":
			return "Document metadata — filenames, MIME types, authors, and timestamps"
		}
		return "top-level Bucket"
	}
	root := string(path[0])
	if len(path) == 1 && isBucket {
		switch root {
		case "ds":
			return uuidInterpretation("Dataset", key)
		case "c":
			return hashInterpretation("Commit", key)
		case "dsr":
			return hashInterpretation("DatasetRevision", key)
		}
	}
	if root == "ngr" && len(path) == 1 {
		return hashInterpretation("NamedGraphRevision", key)
	}
	if root == "ds" && len(path) == 2 && len(key) > 0 {
		switch key[0] {
		case 0:
			return "Branch " + quotedText(key[1:]) + " → " + hashText(value)
		case 2:
			return "leaf Commit " + hashText(key[1:])
		case 3:
			return "Dataset IRI: " + string(value)
		}
	}
	if root == "c" && len(path) == 2 {
		switch string(key) {
		case "message":
			return "Commit message"
		case "author":
			return authorText(value)
		}
		if len(key) == 17 && key[0] == 0 {
			return uuidInterpretation("Dataset", key[1:]) + " → DatasetRevision " + firstHash(value)
		}
		if len(key) == 17 && key[0] == 1 {
			return uuidInterpretation("imported NamedGraph", key[1:]) + " → Commit context"
		}
	}
	if root == "dsr" && len(path) == 2 && len(key) > 0 {
		switch {
		case len(key) == 1 && key[0] == 0:
			return "Default NamedGraphRevision"
		case len(key) == 1 && key[0] == 2:
			return "Creating Commit"
		case len(key) == 17 && key[0] == 0:
			return uuidInterpretation("Directly imported Dataset", key[1:])
		case len(key) == 17 && key[0] == 1:
			return uuidInterpretation("NamedGraph", key[1:])
		}
	}
	if root == "log" && len(path) == 1 && isBucket && len(key) == 8 {
		return "Repository log entry #" + strconv.FormatUint(binary.BigEndian.Uint64(key), 10)
	}
	return ""
}

func authorText(value []byte) string {
	if len(value) < 8 {
		return "Commit author (invalid encoded value)"
	}
	seconds := int64(binary.BigEndian.Uint64(value[len(value)-8:]))
	return "Commit author " + string(value[:len(value)-8]) + " at " + time.Unix(seconds, 0).UTC().Format(time.RFC3339)
}

func firstHash(value []byte) string {
	if len(value) < 32 {
		return "invalid hash"
	}
	return hashText(value[:32])
}

func hashInterpretation(label string, value []byte) string {
	if len(value) != 32 {
		return label + " (invalid hash length)"
	}
	return label + " " + hashText(value)
}

func uuidInterpretation(label string, value []byte) string {
	id, err := uuid.FromBytes(value)
	if err != nil {
		return label + " (invalid UUID)"
	}
	return label + " " + id.String()
}

func hashText(value []byte) string {
	if len(value) != 32 {
		return "invalid hash"
	}
	return fullHashText(value)[:shortHashLength]
}

func fullHashText(value []byte) string {
	encoded := base58.Encode(value)
	if len(encoded) < base58HashLength {
		encoded = strings.Repeat("1", base58HashLength-len(encoded)) + encoded
	}
	return encoded
}

func quotedText(value []byte) string {
	if utf8.Valid(value) {
		return strconv.Quote(string(value))
	}
	return hex.EncodeToString(value)
}

func displayBytes(value []byte) string {
	if len(value) == 16 {
		if id, err := uuid.FromBytes(value); err == nil {
			return id.String()
		}
	}
	if len(value) == 32 {
		return hashText(value)
	}
	if len(value) > 0 && utf8.Valid(value) {
		printable := true
		for _, r := range string(value) {
			if r < 0x20 || r == 0x7f {
				printable = false
				break
			}
		}
		if printable {
			return string(value)
		}
	}
	return "0x" + hex.EncodeToString(value)
}

func preview(value []byte) string {
	truncated := len(value) > previewBytes
	if truncated {
		value = value[:previewBytes]
	}
	if utf8.Valid(value) {
		printable := true
		for _, r := range string(value) {
			if r < 0x20 && r != '\n' && r != '\r' && r != '\t' {
				printable = false
				break
			}
		}
		if printable {
			text := strconv.QuoteToASCII(string(value))
			if truncated {
				text += "..."
			}
			return text
		}
	}
	text := hex.EncodeToString(value)
	if truncated {
		text += "..."
	}
	return "0x" + text
}

func decodePath(encoded []string) ([][]byte, error) {
	path := make([][]byte, len(encoded))
	for i, part := range encoded {
		decoded, err := decodeOptional(part)
		if err != nil || len(decoded) == 0 {
			return nil, fmt.Errorf("invalid path component %d", i+1)
		}
		path[i] = decoded
	}
	return path, nil
}

func displayPath(path [][]byte) []pathPart {
	result := make([]pathPart, len(path))
	for i, part := range path {
		result[i] = pathPart{Raw: encode(part), Display: displayBytes(part)}
	}
	return result
}

func pageLimit(raw string) (int, error) {
	if raw == "" {
		return defaultPageSize, nil
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit < 1 || limit > maxPageSize {
		return 0, fmt.Errorf("limit must be between 1 and %d", maxPageSize)
	}
	return limit, nil
}

func encode(value []byte) string {
	return base64.RawURLEncoding.EncodeToString(value)
}

func decodeOptional(value string) ([]byte, error) {
	if value == "" {
		return nil, nil
	}
	return base64.RawURLEncoding.DecodeString(value)
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := json.NewEncoder(w).Encode(value); err != nil {
		return
	}
}

func writeError(w http.ResponseWriter, status int, err error) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}
