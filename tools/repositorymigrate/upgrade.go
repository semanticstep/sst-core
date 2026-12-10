// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package repositorymigrate

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/semanticstep/sst-core/bboltproto"
	"github.com/semanticstep/sst-core/sst"
	"golang.org/x/oauth2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

func upgradeCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		printUpgradeUsage(stdout)
		return nil
	}
	action := args[0]
	if action != "plan" && action != "start" && action != "status" {
		return fmt.Errorf("unknown upgrade action %q; use plan, start, or status", action)
	}
	flags := flag.NewFlagSet("upgrade "+action, flag.ContinueOnError)
	flags.SetOutput(stderr)
	server := flags.String("server", "", "gRPC server address, e.g. localhost:5581")
	local := flags.String("local", "", "existing Local Full Repository directory to upgrade in place")
	repo := flags.String("repo", "", "Repository Entry name; empty selects default")
	allRepos := flags.Bool("all-repos", false, "Discover and process every Repository Entry of a SuperRepository sequentially")
	jobID := flags.String("job", "", "Job ID for status; empty selects the latest job")
	wait := flags.Bool("wait", false, "Wait for the started or queried job to finish")
	limit := flags.Int64("max-rewrite-bytes", 0, "Serialized core rewrite limit; zero selects the server default")
	drain := flags.Int64("drain-timeout-seconds", 0, "Admission drain timeout; zero selects the server default")
	plaintext := flags.Bool("plaintext", false, "Connect to a local development server without TLS")
	caFile := flags.String("ca-cert", "", "Additional trusted CA certificate in PEM format")
	rpcTimeout := flags.Duration("rpc-timeout", 30*time.Second, "Timeout for each management RPC")
	fallback := snapshotFallbackFlags(flags)
	snapshotPlanHash := flags.String("snapshot-plan-hash", "", "Require the Snapshot plan Hash previously reviewed (remote start only)")
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected positional arguments: %v", flags.Args())
	}
	if *allRepos {
		var incompatible []string
		flags.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "repo", "job", "local", "allow-snapshot", "snapshot-plan-hash", "destination":
				incompatible = append(incompatible, "--"+f.Name)
			}
		})
		if len(incompatible) != 0 {
			return fmt.Errorf("--all-repos cannot be combined with %v", incompatible)
		}
		if *server == "" {
			return fmt.Errorf("--all-repos requires --server for a SuperRepository")
		}
	}
	if len(fallback.snapshot.revisions) != 0 {
		return fmt.Errorf("revision overrides are no longer supported; each Dataset retains its own NamedGraph revisions")
	}
	if (*server == "") == (*local == "") {
		return fmt.Errorf("specify exactly one of --local or --server")
	}
	if *rpcTimeout <= 0 || *limit < 0 || *drain < 0 || *drain > 86400 {
		return fmt.Errorf("invalid timeout or rewrite limit")
	}
	if *plaintext && *caFile != "" {
		return fmt.Errorf("-ca-cert requires TLS")
	}
	if !fallback.allow && fallback.snapshot.destination != "" {
		return fmt.Errorf("--destination requires --allow-snapshot")
	}
	if action != "start" && fallback.allow {
		return fmt.Errorf("--allow-snapshot applies only to upgrade start")
	}
	if *local != "" {
		if *snapshotPlanHash != "" {
			return fmt.Errorf("--snapshot-plan-hash applies only to --server")
		}
		if *repo != "" || *plaintext || *caFile != "" {
			return fmt.Errorf("--repo, --plaintext, and --ca-cert apply only to --server")
		}
		return localUpgradeWithFallback(ctx, *local, action, *jobID, sst.RepositoryUpgradeOptions{MaxRewriteBytes: *limit, DrainTimeoutSeconds: *drain}, *wait, fallback, stdout, stderr)
	}
	if fallback.snapshot.destination != "" {
		return fmt.Errorf("remote Snapshot activation uses server-managed preparation and backup paths; --destination applies only to --local")
	}
	if *snapshotPlanHash != "" && (!fallback.allow || action != "start") {
		return fmt.Errorf("--snapshot-plan-hash requires remote upgrade start --allow-snapshot")
	}
	loadUpgradeEnv()

	var transport credentials.TransportCredentials
	if *plaintext {
		transport = insecure.NewCredentials()
	} else {
		config := &tls.Config{MinVersion: tls.VersionTLS12}
		if *caFile != "" {
			certificates, err := os.ReadFile(*caFile)
			if err != nil {
				return err
			}
			pool, err := x509.SystemCertPool()
			if err != nil {
				pool = x509.NewCertPool()
			}
			if !pool.AppendCertsFromPEM(certificates) {
				return fmt.Errorf("-ca-cert contains no valid CA certificates")
			}
			config.RootCAs = pool
		}
		transport = credentials.NewTLS(config)
	}
	authCtx := context.WithValue(ctx, oauth2.HTTPClient, &http.Client{Timeout: *rpcTimeout})
	auth, err := configuredCredentials(authCtx, *plaintext)
	if err != nil {
		return err
	}
	opts := []grpc.DialOption{grpc.WithTransportCredentials(transport)}
	if auth != nil {
		opts = append(opts, grpc.WithPerRPCCredentials(auth))
	}
	opts = append(opts, grpc.WithDisableServiceConfig())
	conn, err := grpc.NewClient(*server, opts...)
	if err != nil {
		return err
	}
	defer conn.Close()

	// OpenRemoteRepository checks business Info during connection, which is
	// unavailable in maintenance. This direct client can reconnect to query
	// status or retry a failed job while the Repository remains paused.
	client := bboltproto.NewRepositoryMaintenanceServiceClient(conn)
	options := &bboltproto.RepositoryUpgradeOptions{MaxRewriteBytes: *limit, DrainTimeoutSeconds: *drain, AllowSnapshot: fallback.allow, SnapshotBranch: fallback.snapshot.branch, SnapshotPlanHash: *snapshotPlanHash}
	if *allRepos {
		batch := batchUpgradeRunner{client: client, timeout: *rpcTimeout, pollInterval: time.Second, output: stdout}
		return batch.run(ctx, action, bboltproto.NewRepoManagerServiceClient(conn), options, *wait)
	}
	if action == "start" && fallback.allow {
		preflightCtx, preflightCancel := context.WithTimeout(ctx, *rpcTimeout)
		plan, planErr := client.PlanUpgrade(preflightCtx, &bboltproto.PlanRepositoryUpgradeRequest{RepoName: *repo, Options: options})
		preflightCancel()
		if planErr != nil {
			return planErr
		}
		if len(plan.GetSnapshotConflicts()) != 0 {
			return fmt.Errorf("this server requires global revision choices; update it to support per-Dataset Snapshot migration")
		}
		if plan.GetStrategy() == "snapshot" {
			if options.SnapshotPlanHash == "" {
				options.SnapshotPlanHash = plan.GetSnapshotPlanHash()
			}
			if options.SnapshotPlanHash == "" {
				return fmt.Errorf("server did not provide a Snapshot plan Hash; update the server before activation")
			}
			fmt.Fprintf(stderr, "Accepted remote Snapshot activation for Branch %q. Omitted: %v. The server retains a complete database backup and preserves its address and Document Vault.\n", plan.GetSnapshotBranch(), plan.GetSnapshotLosses())
		}
	}
	callCtx, cancel := context.WithTimeout(ctx, *rpcTimeout)
	var job *bboltproto.RepositoryUpgradeStatus
	switch action {
	case "plan":
		plan, err := client.PlanUpgrade(callCtx, &bboltproto.PlanRepositoryUpgradeRequest{RepoName: *repo, Options: options})
		cancel()
		if err != nil {
			if sst.IsRepositoryUpgradeHistoryUnsupported(err) {
				return fmt.Errorf("%w; this server cannot provide a remote Snapshot plan; update the server to a version supporting Snapshot activation", err)
			}
			return err
		}
		return printUpgradeReport(stdout, plan)
	case "start":
		job, err = client.StartUpgrade(callCtx, &bboltproto.StartRepositoryUpgradeRequest{RepoName: *repo, Options: options})
	case "status":
		job, err = client.GetUpgradeStatus(callCtx, &bboltproto.GetRepositoryUpgradeStatusRequest{RepoName: *repo, JobId: *jobID})
	}
	cancel()
	if err != nil {
		return err
	}
	if err := printUpgradeReport(stdout, job); err != nil {
		return err
	}
	if !*wait {
		return upgradeJobResult(job)
	}
	// Interrupting this client stops polling. The accepted server-side job
	// continues independently and can be queried again using its Job ID.
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for job.GetState() == "running" {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
		callCtx, cancel := context.WithTimeout(ctx, *rpcTimeout)
		next, err := client.GetUpgradeStatus(callCtx, &bboltproto.GetRepositoryUpgradeStatusRequest{RepoName: *repo, JobId: job.GetJobId()})
		cancel()
		if err != nil {
			return err
		}
		if next.GetPhase() != job.GetPhase() || next.GetState() != job.GetState() {
			if err := printUpgradeReport(stdout, next); err != nil {
				return err
			}
		}
		job = next
	}
	return upgradeJobResult(job)
}

func loadUpgradeEnv() {
	var paths []string
	if cwd, err := os.Getwd(); err == nil {
		paths = append(paths, filepath.Join(cwd, ".env.sst-cli"))
	}
	if home, err := os.UserHomeDir(); err == nil {
		paths = append(paths, filepath.Join(home, ".env.sst-cli"))
	}
	for _, path := range paths {
		if err := loadUpgradeEnvFile(path); err == nil {
			return
		}
	}
}

func loadUpgradeEnvFile(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()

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
		key = strings.TrimSpace(key)
		allowed := false
		for _, oidcKey := range oidcKeys {
			if key == oidcKey {
				allowed = true
				break
			}
		}
		if !allowed || os.Getenv(key) != "" {
			continue
		}
		value = strings.TrimSpace(value)
		if len(value) >= 2 && ((value[0] == '"' && value[len(value)-1] == '"') ||
			(value[0] == '\'' && value[len(value)-1] == '\'')) {
			value = value[1 : len(value)-1]
		}
		_ = os.Setenv(key, value)
	}
	return scanner.Err()
}

func printUpgradeUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  repositorymigrate upgrade <plan|start|status> --local <directory> [options]")
	fmt.Fprintln(w, "  repositorymigrate upgrade plan --server <address> [--repo <name>]")
	fmt.Fprintln(w, "  repositorymigrate upgrade start --server <address> [--repo <name>] [--wait]")
	fmt.Fprintln(w, "  repositorymigrate upgrade status --server <address> [--repo <name>] [--job <id>] [--wait]")
	fmt.Fprintln(w, "  repositorymigrate upgrade <plan|start|status> --server <address> --all-repos [options]")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Remote authentication is loaded from .env.sst-cli. TLS is enabled by default.")
	fmt.Fprintln(w, "Local start waits for completion and requires exclusive file access; no authentication is used.")
	fmt.Fprintln(w, "--all-repos discovers SuperRepository Entries; start waits for each job and never accepts Snapshot migration.")
	fmt.Fprintln(w, "Known unsupported history schemas offer a read-only Snapshot plan. To accept the reported losses:")
	fmt.Fprintln(w, "  repositorymigrate upgrade start --local <directory> --allow-snapshot --destination <new-directory> [--branch master]")
	fmt.Fprintln(w, "  repositorymigrate upgrade start --server <address> [--repo <name>] --allow-snapshot [--branch master] [--snapshot-plan-hash <Hash>] --wait")
	fmt.Fprintln(w, "Use 'upgrade <action> --help' for connection and upgrade options.")
}

func printUpgradeReport(output io.Writer, message proto.Message) error {
	data, err := (protojson.MarshalOptions{Multiline: true, Indent: "  "}).Marshal(message)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(output, string(data))
	return err
}

func upgradeJobResult(job *bboltproto.RepositoryUpgradeStatus) error {
	if job.GetState() == "failed" {
		return fmt.Errorf("job %s failed (committed=%t): %s", job.GetJobId(), job.GetCommitted(), job.GetError())
	}
	return nil
}
