# Repository migration

`repositorymigrate` provides local Snapshot copies, history-preserving upgrades,
and remote Snapshot migration with activation through one executable:

| Command | Purpose |
| --- | --- |
| `analyze` | Compare NamedGraphRevisions retained by different Dataset Snapshots. |
| `snapshot` | Copy a Branch Snapshot into a new Repository without Commit history. |
| `upgrade plan` | Inspect history; for a known unsupported schema, offer a validated Branch Snapshot plan. |
| `upgrade start` | Upgrade history in place, or explicitly accept local Snapshot copying / remote Snapshot activation. |
| `upgrade status` | Query a current or previous upgrade job, including during maintenance. |

Build with `go build -o repositorymigrate.exe ./tools/repositorymigrate/cmd`, or
run directly with `go run ./tools/repositorymigrate/cmd` from the module root.

## Offline Snapshot migration

`repositorymigrate` creates a current SST Local Full Repository from a Branch
snapshot in a legacy Repository. It reads legacy NamedGraphRevision values with
`sst.SstReadOld`, with `sst.ReadLegacySST` for current float encoding, and writes
all migrated data through the current Repository API. These explicit migration
readers accept old Collection Literal slots; normal `sst.SstRead` requires the
current slot encoding and does not automatically convert old files.

The source database is opened read-only and is never modified. The destination
must not exist. Commit history, other Branches, Repository Log entries, Bleve
indexes, and documents are not migrated.

Legacy dictionary entries that undercount reciprocal Triplex slots are read
through Subject Triples and have their Object and Predicate Triplexes rebuilt.
Each Dataset is migrated independently with the exact NamedGraphRevisions in
its selected DatasetRevision. Different Datasets can retain different revisions
of the same NamedGraph; no global revision choice or union of their Triples is
performed. Old Branch deletion markers are skipped, while real older revisions
still required by live Datasets are retained.

Only one Dataset and its import closure are assembled in a Stage at a time.
Similarly sized subject-only Stages are merged before reciprocal indexes are
built. The destination stores identical revisions only once. Migration creates
a new parentless Snapshot Commit for each selected Dataset, then sets all Branch
tips after writing every Snapshot. Imported-only Datasets do not gain a Branch.
Verification checks core integrity, every selected Branch and its exact dependency
revisions, checkout and parentless history, and a write on a temporary copy.

```powershell
go run ./tools/repositorymigrate/cmd snapshot `
  --source D:\repositories\legacy `
  --destination D:\repositories\current `
  --branch master
```

`--source` may name either a Repository directory containing `bbolt.db` or the
database file itself. After committing the Snapshot, the tool runs the current
SST core Repository integrity check. A failed migration leaves the destination
in place for inspection and never deletes either path.

For optional inspection, differences between retained NamedGraphRevisions can be reported as JSON:

```powershell
go run ./tools/repositorymigrate/cmd analyze `
  --source D:\repositories\legacy `
  --branch master
```

Different revisions reported by `analyze` are informational: migration retains
each Dataset's own context automatically. The former `--revision` overrides are
rejected because they would replace data required by another Dataset. A missing
import, conflicting identity or cycle within a single Dataset is an error.

## Choose an upgrade path

Upgrade prefers preserving complete history. Only the explicitly recognized
legacy `dl` log schema or DatasetRevision creating-Commit field `0x02` permits
the Snapshot alternative. The latter is recognized from a valid historical
Commit back-reference before applying current DatasetRevision integrity rules. Permission errors,
an occupied file, timeouts, corruption, capacity limits, and an absent server
maintenance service stop the operation; they never select Snapshot migration.

```powershell
go run ./tools/repositorymigrate/cmd upgrade plan --local D:\repositories\legacy --branch master
```

For that old schema, the read-only plan reports `strategy: "snapshot"`, the
readable Branch, Dataset and NamedGraphRevision counts, and losses. Starting without consent stops and explains the alternative. To
explicitly accept the losses and create a new Repository:

```powershell
go run ./tools/repositorymigrate/cmd upgrade start `
  --local D:\repositories\legacy `
  --allow-snapshot --destination D:\repositories\current --branch master
```

The destination must not exist. Each Dataset retains its own import versions. Snapshot migrates only the
selected Branch's current data, without previous Commit history, other Branches,
Repository Logs, search indexes or Documents. The source is retained unchanged.
The destination passes integrity and API read/write checks before success is
reported. Retain the source for the omitted information, and switch the
application to the validated destination separately.

`--allow-snapshot` does not force a Snapshot: supported history still uses the
history-preserving upgrade. A deployed Repository can use the remote activation
workflow below, including server-side preparation, verification and switching.

## Remote Snapshot activation

Deploy a server with Snapshot-capable `RepositoryMaintenanceService`, then plan
the selected Repository Entry and Branch:

```powershell
go run ./tools/repositorymigrate/cmd upgrade plan --server server.example.com:5581 --repo parts --branch master
```

When `strategy` is `snapshot`, review `snapshotLosses` and `snapshotPlanHash`.
Different Dataset revisions are preserved automatically; no choice is required. Explicitly accept the losses and activate:

```powershell
go run ./tools/repositorymigrate/cmd upgrade start `
  --server server.example.com:5581 --repo parts --branch master `
  --allow-snapshot --snapshot-plan-hash <reviewed-Hash> --wait
```

Without `--snapshot-plan-hash`, the CLI obtains a fresh plan just
before starting; the server still checks that Hash after draining requests.
Without `--allow-snapshot`, unsupported history is rejected without activation.

The server retains a complete database backup, creates and validates a prepared
Snapshot, and atomically activates its RDF data in the existing BBolt file.
The Repository address, Entry name and directory remain unchanged. The existing
Document Vault and its metadata are retained. Old RDF Commit history, other
Branches and previous logs remain in the backup; the configured search index is
rebuilt. There is no remote `--destination` path and no manual server restart or
directory reconfiguration. Only the target Repository pauses during the job.

Use `upgrade status --server ... --repo ... --job ... --wait` to resume monitoring.
After committed changes, all clients must Checkout again. If publication
succeeded but final verification/index recovery failed, retry `upgrade start`
without `--allow-snapshot` to finish recovery rather than planning another copy.
Old servers without Snapshot planning, or requiring global revision choices,
must be upgraded before this operation.

## Local in-place upgrade

Select an existing Local Full Repository directory with `--local`:

```powershell
go run ./tools/repositorymigrate/cmd upgrade plan --local D:\repositories\local
go run ./tools/repositorymigrate/cmd upgrade start --local D:\repositories\local
go run ./tools/repositorymigrate/cmd upgrade status --local D:\repositories\local
```

The complete history is upgraded in its existing BBolt file. `--local` and
`--server` are mutually exclusive. Local operations do not read OIDC credentials
or contact a server. The directory and `bbolt.db` must already exist; Basic and
Flat Repositories are not supported.

Close other applications using the Repository first. The tool needs write
permission and exclusive file access; it reports an occupied database after a
short lock wait. Local `start` always waits for completion, even without `--wait`,
because this process owns the worker. Interrupting the command cancels and drains
the worker; the BBolt transaction either rolls back or has already published its
complete update. The durable job report records which occurred. Local `status`
can inspect that report after the file is available; another process cannot open
the same file while a local upgrade is running.

An existing, unopened Bleve index is invalidated before publication. If this
tool does not have the application's derive handler, a completed report has
`indexRebuildRequired: true`. The next successful `RegisterIndexHandler` call in
the application rebuilds the index and clears the flag. The historical core is
already upgraded; old index Hashes are never silently reused.

## Online upgrade

Deploy a server version exposing `RepositoryMaintenanceService` first. The
upgrade preserves full history, Branches, authors, timestamps, and messages.
It normalizes old SST Literal slots and updates dependent Hashes in the existing
BBolt file. The target Repository pauses business access during the job; other
SuperRepository Entries continue serving.

Run a read-only inspection:

```sh
go run ./tools/repositorymigrate/cmd upgrade plan --server server.example.com:5581 --repo parts
```

Inspect `needsUpgrade`, the object counts and `estimatedRewriteBytes`, then start
the migration and wait for completion:

```sh
go run ./tools/repositorymigrate/cmd upgrade start --server server.example.com:5581 --repo parts --wait
```

Without `--wait`, the command returns after the server accepts the job. Record
the `jobId` from its JSON output. Interrupting the client stops polling; the
accepted background job continues on the server.

Query the latest job, or select a previous job with `--job JOB_ID`:

```sh
go run ./tools/repositorymigrate/cmd upgrade status --server server.example.com:5581 --repo parts
```

Add `--wait` to keep polling a running job. The management client connects
directly to the maintenance service, so it can reconnect while ordinary
Repository access is paused. `upgrade start` also retries failed jobs, including
post-publication index recovery when no legacy SST bodies remain.

### Upgrade every Entry of a SuperRepository

Use `--all-repos` to discover the SuperRepository's current Entries, including
`default`, without maintaining a manual list:

```sh
go run ./tools/repositorymigrate/cmd upgrade plan --server server.example.com:5581 --all-repos
go run ./tools/repositorymigrate/cmd upgrade start --server server.example.com:5581 --all-repos
go run ./tools/repositorymigrate/cmd upgrade status --server server.example.com:5581 --all-repos
```

Review the read-only `plan` reports before running `start`. Discovery requires
`SuperAdmin` on the SuperRepository's client; each target's planning, upgrade,
and status calls still require `Admin` under that Entry's own client and its
audience. This option does not grant or inherit additional permissions.
Server builds can internally enable SuperAdmin inheritance; on those servers,
the super client's `SuperAdmin` role and audience provide the required effective
`Admin` access for all Entries. The migration tool uses the server's policy.

Batch `start` waits for each Repository to finish before moving to the next,
even without `--wait`. Current-format Repositories are skipped. Existing running
jobs are monitored instead of restarted; failed published jobs and pending index
recovery are retried even when their encoding is already current. A failed or
unauthorized Entry is reported and other independent Entries continue. A lost
start acknowledgement or inability to monitor an accepted job stops the queue:
inspect that Entry's status before rerunning it. Interrupting the client also
stops the queue; an already accepted server-side job continues.

Output is newline-delimited JSON with labeled Repository reports, phase changes,
and a final summary of ready, current, completed, running, missing-job, blocked,
failed, unknown, pending-index, and not-started targets. Failures, blocked plans,
unknown outcomes, and completed jobs still requiring index recovery produce a
nonzero exit code. `status --all-repos --wait` waits for jobs
that are already running; it never starts upgrades.

`--all-repos` applies to one remote SuperRepository and cannot be combined with
`--repo`, `--job`, `--local`, or Snapshot activation options. Snapshot plans are
reported as blocked for separate review; batch mode never discards history.
For a single action spanning all configured deployments, use the Repository
Explorer's batch upgrade page, which also expands SuperRepository Entries.

### Authentication and connection

The tool loads `.env.sst-cli` from the current directory, then the user's home
directory, using its own loader. Existing environment variables take
precedence. Authentication uses `SST_OIDC_REALM_URL`, `SST_OIDC_CLIENT_ID`,
`SST_OIDC_CLIENT_SECRET`, `SST_USERNAME`, and `SST_PASSWORD`. It obtains a token
using the password grant and refreshes it while polling. The
account requires **Admin** access to the target Repository Entry. Credentials
and tokens are not printed or saved.

TLS with system CA verification is enabled by default. Supply `--ca-cert path/to/ca.pem`
for a private CA. For a local development server without TLS or configured OIDC
authentication, add `--plaintext`. The server address must match its certificate
hostname. Omit `--repo` for a single Repository or the `default` Entry of a
SuperRepository. The authentication settings do not supply the server address
or Entry name; those remain `--server` and `--repo` arguments.

### Limits and results

`--max-rewrite-bytes` overrides the default 512 MiB serialized core rewrite limit;
this does not bound memory usage or disk space. `--drain-timeout-seconds` overrides
the default 30-second admission drain timeout. `--rpc-timeout` defaults to 30
seconds per RPC and does not limit the background job's duration.

Both local and remote commands print the accepted job, phase changes, and final status as JSON
reports. `state: completed` indicates completion. Backup and Hash mapping CSV
paths refer to the **host owning the Repository** (local for `--local`, server for
`--server`). Snapshot Hash mapping CSV rows use `(kind, old_hash, new_hash, dataset_id)`.
The Dataset ID scopes Commit mappings because one source Commit may become
several Snapshot Commits; it is empty for NamedGraphRevision and DatasetRevision
rows. History-preserving upgrade mappings keep their three-column format.
After publication, clients must Checkout again. A failed job exits with a nonzero status; inspect `error`,
`committed`, and `indexRebuildRequired` before retrying. A job that requires no
conversion completes without rewriting its history.
