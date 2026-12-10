// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/semanticstep/sst-core/bboltproto"
	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/sstauth"
	"github.com/semanticstep/sst-core/tools/repositorymigrate"
	"go.etcd.io/bbolt"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/oauth"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

type explorerUpgradeRequest struct {
	sourceRequest
	JobID               string            `json:"jobId"`
	Branch              string            `json:"branch"`
	MaxRewriteBytes     int64             `json:"maxRewriteBytes"`
	DrainTimeoutSeconds int64             `json:"drainTimeoutSeconds"`
	AllowSnapshot       bool              `json:"allowSnapshot"`
	SnapshotPlanHash    string            `json:"snapshotPlanHash"`
	SnapshotRevisions   map[string]string `json:"snapshotRevisions"`
}

type upgradeCall func(context.Context, string, string, explorerUpgradeRequest) (proto.Message, error)

func (s *explorerServer) handleUpgrade(w http.ResponseWriter, r *http.Request, action string, call upgradeCall) {
	w.Header().Set("Cache-Control", "no-store")
	if !validateUpgradeRequest(w, r) {
		return
	}
	s.handleValidatedUpgrade(w, r, action, call)
}

func validateUpgradeRequest(w http.ResponseWriter, r *http.Request) bool {
	// A browser must not use the Explorer's configured Admin credentials to
	// submit a cross-origin upgrade request to the local HTTP service.
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		if err != nil || u.Scheme != scheme || u.Host != r.Host {
			writeError(w, http.StatusForbidden, errors.New("cross-origin upgrade requests are not allowed"))
			return false
		}
	}
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if media != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, errors.New("upgrade requests require application/json"))
		return false
	}
	return true
}

func (s *explorerServer) handleValidatedUpgrade(w http.ResponseWriter, r *http.Request, action string, call upgradeCall) {
	var request explorerUpgradeRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("invalid upgrade request"))
		return
	}
	if request.Mode != "remote" && request.Mode != "local" {
		writeError(w, http.StatusBadRequest, errors.New("upgrade requires a Local or Remote Repository"))
		return
	}
	if len(request.SnapshotRevisions) != 0 {
		writeError(w, http.StatusBadRequest, errors.New("Snapshot revision overrides are no longer supported; each Dataset retains its own revisions"))
		return
	}
	if request.MaxRewriteBytes < 0 || request.DrainTimeoutSeconds < 0 || request.DrainTimeoutSeconds > 86400 {
		writeError(w, http.StatusBadRequest, errors.New("invalid rewrite limit or drain timeout"))
		return
	}
	if request.AllowSnapshot && (request.Mode != "remote" || action != "start" || request.SnapshotPlanHash == "") {
		writeError(w, http.StatusBadRequest, errors.New("remote Snapshot activation requires explicit consent and a current plan Hash"))
		return
	}
	if request.Mode == "local" {
		if _, err := repositorymigrate.LocalUpgradeDirectory(request.Path); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		report, err := s.callLocalUpgrade(r.Context(), action, request)
		if err != nil {
			if action == "plan" && sst.IsRepositoryUpgradeHistoryUnsupported(err) {
				plan, planErr := repositorymigrate.PlanSnapshotUpgrade(r.Context(), request.Path, request.Branch)
				if planErr != nil {
					writeUpgradeError(w, planErr)
					return
				}
				writeJSON(w, plan)
				return
			}
			writeUpgradeError(w, err)
			return
		}
		writeUpgradeReport(w, report)
		return
	}
	profile, err := s.remoteProfile(request.Profile)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	remoteURL := profile.URL
	if profile.Type == "super" {
		if strings.TrimSpace(request.Entry) == "" {
			writeError(w, http.StatusBadRequest, errors.New("a Repository Entry must be selected"))
			return
		}
		remoteURL += "#" + request.Entry
	} else if request.Entry != "" {
		writeError(w, http.StatusBadRequest, errors.New("this profile does not accept a Repository Entry override"))
		return
	}
	timeout := 30 * time.Second
	if action == "plan" {
		timeout = 2 * time.Minute
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	ctx = sstauth.ContextWithAuthProvider(ctx, sstauth.AuthProviderFromContext(s.remoteContext()))
	// The request carries the selected target. A concurrent Explorer source
	// change must never redirect a status poll or a mutation to another Entry.
	report, err := call(ctx, action, remoteURL, request)
	if err != nil {
		writeUpgradeError(w, err)
		return
	}
	if job, ok := report.(*bboltproto.RepositoryUpgradeStatus); ok {
		s.mu.Lock()
		if s.isRemote && s.source == remoteURL {
			if action == "start" || request.JobID == "" || s.upgradeJobID == job.GetJobId() {
				s.upgradeJobID = job.GetJobId()
				s.upgradePending = job.GetState() == "running" || job.GetState() == "failed" && (job.GetCommitted() || job.GetIndexRebuildRequired())
			}
			if action == "start" || job.GetCommitted() {
				s.cachedGraph = nil
				s.info = nil
			}
		}
		s.mu.Unlock()
	}
	writeUpgradeReport(w, report)
}

func writeUpgradeReport(w http.ResponseWriter, report proto.Message) {
	data, err := (protojson.MarshalOptions{EmitUnpopulated: true}).Marshal(report)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

// Bypass OpenRemoteRepository's business Info handshake: management must still
// work after a browser/Explorer restart while the target is in maintenance.
func callUpgradeRPC(ctx context.Context, action, remoteURL string, request explorerUpgradeRequest) (proto.Message, error) {
	address, entry, _ := strings.Cut(remoteURL, "#")
	var opts []grpc.CallOption
	if provider, ok := sstauth.AuthProviderFromContext(ctx).(sstauth.Provider); ok {
		token, err := provider.Oauth2Token()
		if err != nil {
			return nil, status.Error(codes.Unauthenticated, "Remote authentication failed; check .env.sst-cli credentials and connectivity")
		}
		opts = append(opts, grpc.PerRPCCredentials(oauth.NewOauthAccess(token)))
	}
	conn, err := grpc.NewClient(address, grpc.WithTransportCredentials(credentials.NewTLS(nil)), grpc.WithDisableServiceConfig())
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	client := bboltproto.NewRepositoryMaintenanceServiceClient(conn)
	options := &bboltproto.RepositoryUpgradeOptions{MaxRewriteBytes: request.MaxRewriteBytes, DrainTimeoutSeconds: request.DrainTimeoutSeconds, AllowSnapshot: request.AllowSnapshot, SnapshotBranch: request.Branch, SnapshotPlanHash: request.SnapshotPlanHash, SnapshotRevisions: request.SnapshotRevisions}
	switch action {
	case "plan":
		return client.PlanUpgrade(ctx, &bboltproto.PlanRepositoryUpgradeRequest{RepoName: entry, Options: options}, opts...)
	case "start":
		return client.StartUpgrade(ctx, &bboltproto.StartRepositoryUpgradeRequest{RepoName: entry, Options: options}, opts...)
	case "status":
		return client.GetUpgradeStatus(ctx, &bboltproto.GetRepositoryUpgradeStatusRequest{RepoName: entry, JobId: request.JobID}, opts...)
	default:
		return nil, fmt.Errorf("unknown upgrade action %q", action)
	}
}

func writeUpgradeError(w http.ResponseWriter, err error) {
	code := http.StatusBadGateway
	if sst.IsRepositoryUpgradeHistoryUnsupported(err) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": err.Error(), "snapshotUpgradeRequired": true,
			"guidance": "This server reports an unsupported history schema but cannot provide a remote Snapshot plan. Update the server to a version supporting Snapshot activation, then check the upgrade again. Do not switch after an ordinary service or permission error.",
		})
		return
	}
	if errors.Is(err, sst.ErrRepositoryUpgradeJobNotFound) {
		writeError(w, http.StatusNotFound, err)
		return
	}
	if errors.Is(err, sst.ErrRepositoryMaintenance) {
		writeError(w, http.StatusConflict, err)
		return
	}
	if errors.Is(err, bbolt.ErrTimeout) {
		writeError(w, http.StatusConflict, err)
		return
	}
	if errors.Is(err, sst.ErrNotSupported) {
		// Preserve the reason: unsupported Repository types, legacy log schemas,
		// and missing write access all use ErrNotSupported in the core API.
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if errors.Is(err, sst.ErrInvalidRepositoryUpgrade) || errors.Is(err, sst.ErrRepositoryUpgradeLimit) {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	switch status.Code(err) {
	case codes.Unauthenticated:
		code = http.StatusUnauthorized
	case codes.PermissionDenied:
		code = http.StatusForbidden
	case codes.NotFound:
		code = http.StatusNotFound
	case codes.Unavailable:
		code = http.StatusServiceUnavailable
	case codes.DeadlineExceeded:
		code = http.StatusGatewayTimeout
	case codes.InvalidArgument, codes.FailedPrecondition, codes.ResourceExhausted:
		code = http.StatusBadRequest
	case codes.Unimplemented:
		writeError(w, http.StatusNotImplemented, fmt.Errorf("Online upgrade is unavailable: %s. Check the reported reason; older servers require a version with RepositoryMaintenanceService.", status.Convert(err).Message()))
		return
	}
	writeError(w, code, err)
}

func localUpgradeOptions(r explorerUpgradeRequest) sst.RepositoryUpgradeOptions {
	return sst.RepositoryUpgradeOptions{MaxRewriteBytes: r.MaxRewriteBytes, DrainTimeoutSeconds: r.DrainTimeoutSeconds}
}
