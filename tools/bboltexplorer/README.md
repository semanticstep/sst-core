# SST Repository Explorer

SST Repository Explorer is a local web application for inspecting Local and Remote SST Repositories. It visualizes the relationships between Datasets, Commits, DatasetRevisions, and NamedGraphRevisions and provides Repository integrity diagnostics.

The browser selects the Repository after the server starts. A Repository path or remote connection does not need to be passed as a command-line argument.

## Start the explorer

From the SST workspace root, run:

```bash
go run ./tools/bboltexplorer
```

Open <http://127.0.0.1:8787> and select a Repository in the web page.

To use another listening address:

```bash
go run ./tools/bboltexplorer -addr 127.0.0.1:8788
```

Command help is available with:

```bash
go run ./tools/bboltexplorer -help
```

If the selected port is already in use, stop the existing explorer or select another port with `-addr`.

## Open a Local Repository

1. Select **Local Repository**.
2. Enter the SST Repository directory, not the path to `bbolt.db`.
3. Select **Open Repository**.

The explorer first opens the Repository through the SST API to collect Repository relationships and statistics. It then closes that Repository handle and opens `bbolt.db` read-only for raw Bucket inspection. This avoids BBolt file-lock contention.

If the Repository cannot be opened through the SST API because its history is damaged, the explorer falls back to raw BBolt inspection. The warning explains which higher-level views are unavailable.

## Open a Remote Repository

Remote targets are loaded from `.env.sst-test`; authentication configuration is loaded server-side from `.env.sst-cli`. Credentials and tokens are not returned to the browser.

1. Select **Remote Repository**.
2. Select one of the configured remote profiles.
3. When the target is a SuperRepository, select one of its Repository Entries.
4. Select **Open Repository**.

Remote inspection uses SST's Repository APIs and the read-only
`RepositoryInspectionService`. Raw BBolt access requires an updated Repository
server and Admin access to the selected Repository Entry. Rebuild the Explorer
and deploy the updated server before using these controls. Older servers retain
the relationship views and display a warning about unavailable raw inspection.

## Inspect Remote BBolt data

The **Raw Bucket inspector** opens the selected Local Full Repository's main
`bbolt.db` through the server's existing handle. Each inspection RPC uses a
short-lived read transaction. Inspection creates no database files or Buckets.
The server's normal Repository-opening recovery and legacy maintenance migration
still run when it opens an Entry for the first time.

- Browse top-level and nested Buckets, including their binary keys.
- Use **Exact key** with a Base58 Hash, UUID, hex bytes, standard Base64, or UTF-8
  text. The lookup returns one exact entry and reports missing keys.
- Select **Read value** for a hex and UTF-8 preview of up to 64 KiB, then
  **Download full raw value** to export the complete stored bytes.
  Downloads from `ngr` use `.sst`, named by the unpadded Base64URL encoding of
  the NamedGraph IRI, matching `dict`. If the IRI is unavailable in the first
  chunk, the Revision Hash is used instead. Other raw records use `.bin`.
- Select the preview icon beside an `ngr` value to view **Turtle (TTL)**.
  Local and Remote Repositories share this panel. The **Raw** tab preserves hex
  and UTF-8 previews. **Download As SST** exports the stored binary; **Download As TTL** exports a complete Turtle file using
  the NamedGraph IRI's unpadded Base64URL filename, matching `dict`.
  Imported graph contents are not expanded; their imports remain in the output.
- Turtle conversion reads the complete SST value using the existing inspection
  service, checks its Revision Hash, and keeps all chunks in one transaction.
  Remote reads require Admin even when a preview is cached. Source changes,
  closing the preview, and **Cancel** interrupt the read or worker process.
  Preview fragments stop at 2000 lines or 1 MiB and are explicitly marked.
  Full TTL downloads are generated separately and are never preview fragments.
- Turtle tasks run one at a time with a 90-second deadline. The input SST and
  complete TTL output each have a 64 MiB limit. A single preview is cached in
  memory per source/transaction and cleared when the Repository changes.
  Workers use a 256 MiB Go memory target; Windows additionally enforces a
  512 MiB process memory cap. On other systems the Go target is soft. Conversion
  creates no database Buckets, maintenance state, or temporary files, and does
  not upgrade or repair malformed or historical SST data.
- In `ds`, open a Dataset and select **Compare Branches**. Select From and To
  Branches to compare their pinned Commit/DatasetRevision snapshots, including
  direct and transitive imports. This is an endpoint comparison, not a merge or
  a comparison against a common ancestor. The overview checks import references,
  flattened indexes, DatasetRevision fingerprints, and NamedGraph identities.
  Missing or inconsistent data stops the comparison; it is never shown as a removal.
- The overview lists added, removed, Revision-changed, import-Revision-changed,
  and unchanged NamedGraphs. Unchanged graphs are hidden by default. Select a
  graph to compute changed Triples on demand, with added/removed filters and
  200-row pages. Direct import DatasetRevision changes appear separately.
  Added and removed graphs offer TTL previews of the available snapshot.
  Double-click a value to select only that value for copying.
- Changed Triples are grouped by Subject and Predicate. Green/red value highlights
  distinguish additions/removals. Whole-Subject badges use presence in both complete
  snapshots, not the current page or filter. Single-value properties can show
  `old → new`; multi-value properties retain separate additions/removals.
  Subjects spanning pages are marked as continued, and split pairs stay separate.
- **Export overview** downloads graph-level metadata. **Download Diff JSON**
  exports every changed Triple of the selected graph, independent of its current
  page or filter. Remote reads recheck Admin access even for cached pages.
  Reads share one transaction ID; reload the Dataset if the Repository changes.
- Diff shares the cancellable TTL worker queue and its 90-second deadline and
  process limits. Each SST snapshot is limited to 16 MiB, changed-Triple output
  to 100000 rows / 16 MiB, and metadata traversal to 4096 DatasetRevisions,
  64 import levels, and 50000 entries/expanded references. One graph's complete
  changed-Triple result is cached in memory. Paging bounds the browser payload;
  the core Diff still buffers both snapshots and binary deltas during computation.
  Comparison writes no database records and does not apply patches or repair data.
- Use **Find Hash references** to scan values containing the 32-byte Hash or its
  Base58 representation. The default scope covers `c`, `ds`, `dsr`, and `log`.
  Select **Current Bucket** to scan another Bucket and its descendants.
- Select **Continue scan** until the status reports completion. Raw byte matches
  identify candidate records for inspection. Interpret each match using its
  Bucket and key to determine the semantic relationship.
- **Export page JSON** includes the displayed page, binary keys, and Base64 value
  previews of up to 4096 bytes per entry. **Export matches JSON** also records the
  Hash, scope, scan progress, and completion state.

For a `DSR_MISSING_REFERENCE` report, open `dsr`, look up the full missing Hash
with **Exact key**, then use **Find Hash references** with the history metadata
scope to locate stored records that mention it. For a
`DSR_FLAT_IMPORT_MISMATCH` report, locate that DatasetRevision Bucket and inspect
its direct imports and flattened NamedGraphRevision entries.

### Read limits and consistency

Bucket pages default to 100 entries with a maximum of 500 and approximately
1 MiB of reply data. Value RPCs default to 64 KiB and allow up to 1 MiB per
request. The Explorer streams complete downloads in 64 KiB chunks with a
two-minute overall timeout. Each RPC read transaction has a ten-second deadline.

Each Hash scan page stops after 10,000 values, at least 8 MiB of examined values,
or its result/reply limit. A single value is examined completely, with deadline
checks between 64 KiB windows. A continuation can be returned even when the
current page contains no matches.

Pagination, Hash scan continuation, and download chunks carry the initial
transaction ID. If another write changes that ID, the server reports a conflict
and the Explorer requires a fresh read. An interrupted full download has an
incomplete HTTP body. This approach releases read transactions between requests.

Inspection covers the selected main BBolt database. The `.sst-maintenance`
directory, Bleve index, and Document Vault have separate storage interfaces.
If higher-level Repository APIs fail while inspection remains available, the
Explorer shows the raw Bucket view and the associated warning.

## Relationship map

Local Bucket browsing calls `sst.NewRepositoryInspector` through the existing
inspection protocol interface in-process. Remote browsing uses the same service
over gRPC. Summary readers and Commit ordering remain private to `sst`; the
inspector borrows the database handle and never writes to or closes it.

The Bucket inspector uses single-line object tables for `ds`, `c`, `dsr`, `log`,
and `ngr`. Commits show message, author, and time in separate columns. Dataset
rows show their IRI and Branches. DatasetRevision rows show their complete Dataset
IRI, default NamedGraphRevision, and direct-import count. Long Dataset IRIs wrap
instead of being shortened. Logs show their stored
time, operation, and details. Long cells use an ellipsis with the text available
on hover. DatasetRevision and Commit details separate field meanings from decoded
messages, authors, timestamps, UUIDs, and Hashes, with small navigation icons
beside reference values. Double-clicking a
reference value selects only that UUID or Hash, without its descriptive label.

Remote summaries require the updated Repository server. They are included in
the existing Bucket page RPC and read in the same transaction. Older servers
show empty summary cells and an information hint. Local browsing uses the same
summary decoder. Missing stored fields appear as a dash. DatasetRevision
summaries read the revision itself, without following its creating Commit.

If an older inspection server omits Dataset IRI, the Explorer resolves it from
the default NamedGraph's SST header in the background. These lookups are limited
to the displayed page, use at most four concurrent requests, and cache results
by source and transaction. Navigation cancels pending lookups; transaction
changes require reloading the page. This fallback does not require a server
update or changes to stored Repository data.

Older servers may also omit summaries inside a Dataset Bucket despite supporting
top-level summaries. The Explorer classifies Branch and unnamed Commit references
from their existing keys, then loads Commit message, author, and time in the
background using focused Commit reads. These reads share the page's transaction,
reuse cached results, and stop when the user navigates away.

Summary text and Branch lists are bounded. Dataset and DatasetRevision scans
examine at most 10,000 entries per object and 100,000 entries per page. Partial
counts are marked as lower bounds, and an information hint identifies partial
summaries. Log pages use descending record sequence order, including across
page boundaries. NamedGraphRevision rows show the NamedGraph IRI read directly
from the SST header, without decoding its Triples. Invalid or unavailable IRI
headers appear as a dash. Updated servers supply IRIs beyond the preview size
and support descending log pagination.

Commit pages use descending author time, with Hash ordering for equal times.
Records with missing or invalid times appear last. A transaction-specific,
in-memory index supplies stable ordering across pages and is rebuilt after a
write. The first request scans Commit timestamps, subject to the read deadline
and a 64 MiB index budget. It adds no persistent storage.

Opening a Dataset shows Branch and unnamed Commit references with their Commit
message, author, and time. Its IRI appears above the table. DatasetRevision
lists and details derive their Dataset IRI from the default NamedGraphRevision
SST header. Hash columns retain all 44 characters and narrow windows scroll
horizontally. Single-click navigation waits 250 ms, while double-click cancels
navigation and selects the complete cell value for copying. Updated remote
servers provide time ordering and Dataset reference summaries.

The relationship map shows:

- Dataset Branch references to Commits.
- Commit references to DatasetRevisions.
- DatasetRevision references to NamedGraphRevisions.
- Parent relationships between Commits, DatasetRevisions, and NamedGraphRevisions.

For large Repositories, Datasets and Commit history are loaded incrementally. Select a Dataset to load its Branches and graph, use **Load more Datasets** for the next Dataset page, and use the history control to load additional Commits.

Hashes are displayed in short form in the graph. Select a node or Bucket entry to inspect its complete stored value.

## Check Repository integrity

Select **Check Integrity** after opening a Repository. A Full check validates:

- BBolt structure and required Buckets.
- NamedGraphRevision content and Hashes.
- DatasetRevision imports, references, cycles, and Hashes.
- Commit content, parent references, and Branch references.
- Bleve readability and consistency with Dataset `master` Branches.
- Document metadata, Document Vault files, and content Hashes.

Issues are grouped first by storage domain and then by Issue Code. Use the Category selector and search box to filter by Issue Code, Bucket, Hash, Dataset, or message.

When an older Remote Repository server does not support Full integrity, the explorer automatically retries a Core check. The result is marked **Core check only** and explicitly states that Bleve and Document Vault were not checked.

## Browse Local BBolt Buckets

For Local Repositories, the Bucket inspector supports:

- Top-level and nested Bucket navigation.
- Cursor-based pagination for large Buckets.
- SST-aware interpretation of the `ds`, `c`, `dsr`, `ngr`, and `log` Buckets.
- UUID, Branch, reference, and Hash interpretation.

Bucket inspection is read-only.

## Migrate a Local Repository

Select **Migrate Snapshot** to create a current-format Local Full Repository from a legacy Local Repository snapshot.

1. Open the legacy Local Repository.
2. Select **Migrate Snapshot**.
3. Enter a new destination directory and the Branch to migrate.
4. Select **Create Migrated Repository**.

Migration writes only to the selected destination. It does not modify the source Repository. The destination must not be the source directory.

Remote Snapshot migration and activation are available through the separate
**Upgrade Repository** workflow below; no client-side destination is needed.

## Upgrade a Repository in place

The **Upgrade Repository** button is available in both the connection chooser
and the toolbar of an opened Local or Remote Repository.

### Local Repository

1. Select **Local Repository** and enter an existing Repository directory, or
   open the Repository for inspection first.
2. Select **Upgrade Repository**, then **Check Upgrade**.
3. Review the local target and history counts, then select **Start Upgrade**.

The Explorer releases its read-only Bucket connection before acquiring the
upgrade's exclusive writable connection. It owns the background job across HTTP
requests, so closing the page or selecting another Repository stops only the
page's polling. Keep the Explorer process running until completion. After the
job ends, the writable connection is closed and the selected Repository's
read-only Bucket browser is restored with refreshed relationships.

Other applications must release the Repository file first; an occupied file
returns an error rather than waiting indefinitely. This mode uses filesystem
permissions and does not require `.env.sst-cli` or a gRPC server. A stopped
Explorer interrupts its local jobs safely; reopen the same directory and query
the latest status before retrying. Only Local Full Repositories are supported.

If a completed job reports a pending index rebuild, open the Repository in the
application and register its configured index handler. The old index descriptor
has been invalidated, so registration rebuilds it against the upgraded Hashes.

### Remote Repository

Deploy an SST server with `RepositoryMaintenanceService` before using this
workflow. The configured account in `.env.sst-cli` needs **Admin** access to the
target Repository Entry. The existing remote profiles in `.env.sst-test` select
the server; credentials and tokens stay in the Explorer backend.

1. Select **Remote Repository**, a profile, and its Repository Entry if applicable.
2. Select **Upgrade Repository** directly from the connection chooser. The same
   button is also available after opening a Remote Repository.
3. Select **Check Upgrade** to inspect all historical revisions, object counts,
   and the estimated serialized rewrite size.
4. Review the target and scope, then select **Start Upgrade**. The page polls job
   status and displays the current phase, preparation counts, and completion.
5. Record the Job ID and the server-local backup and Hash mapping paths. After
   committed changes, clients must Checkout again. Returning to the Explorer
   reloads the relationship view using the current Hashes.

Opening this page and checking status do not start a job. The target Repository
pauses business access while upgrading; other SuperRepository Entries continue
serving. The upgrade preserves history, authors, timestamps, messages, and
Branch relationships while changing dependent Hashes.

Use **Latest Job**, or enter a specific Job ID and select **Refresh Status**, to
resume monitoring after a browser or Explorer restart. The chooser's Online
Upgrade entry uses the management service directly and remains usable when a
normal Repository connection is unavailable during maintenance. Closing the
page stops polling without canceling the accepted server-side job.

The single-Repository page times out Start and status requests after 15 seconds.
If a Start response is lost or times out, it blocks further submissions and
polls the latest job. A previous job report or a missing report leaves the new
Start outcome pending. Planning allows 150 seconds for the server's pre-check.
The result panel identifies the backup task directory and reminds operators to
restore a matching `state-backup.db` together with `backup.db` when present.

A failed job exposes **Retry Upgrade**. The result distinguishes a transaction
that did not publish history from a committed job that still requires
verification or index recovery. The latter can be retried while the Repository
is still in maintenance. An unsupported server returns an explanatory error;
this does not authorize Snapshot fallback. Upgrade older servers that cannot
produce a Snapshot plan or still require global revision choices before using
remote Snapshot activation.

#### Moving the legacy maintenance Bucket out of deployed Repositories

Deploy and restart each SST server with the version that externalizes maintenance
state. On opening each Repository, that server copies the existing
`sst_maintenance` Bucket to `<Repository>/.sst-maintenance/state.db`, flushes the
copy, and deletes the old Bucket in a main-database transaction.

Use **Batch Upgrade → Check All** to visit all configured profiles and all
discovered SuperRepository Entries. Its status request opens each target on the
updated server, triggering this migration even when the RDF encoding is already
current. This metadata migration completes during opening, so it requires no
encoding-upgrade job. A normal remote connection also opens its target.

The remote workflow requires the updated server deployment. Updating the
Explorer alone leaves older servers using their existing implementation. The
Explorer's **current** result describes RDF encoding. The current protocol has
no separate confirmation field for maintenance-Bucket removal.

All generated backup files are inside a maintenance task directory. For a
standalone Repository the paths are
`<Repository>/.sst-maintenance/<job-id>/backup.db` and
`<Repository>/.sst-maintenance/<job-id>/state-backup.db`. For a SuperRepository
Entry, both are under
`<SuperRepository>/.sst-maintenance/<entry-name>/<job-id>/`.

### Batch upgrade deployed Repositories

Select **Batch Upgrade** in the Remote Repository chooser or the Explorer
toolbar. The page loads the deployments configured in `.env.sst-test`; select
all deployments or a subset. Regular profiles select one Repository, and
SuperRepository profiles expand to all current Repository Entries, including
`default`. Duplicate targets from multiple profiles are upgraded once.

1. Select **Check All**. Discovery and pre-checks run in the Explorer backend.
   Review each target's history scope and estimated rewrite size, existing job,
   and any permission, connection, or format errors. Select **Branch for Snapshot
   migration** before checking if a Branch other than `master` is needed.
2. Select **Upgrade All Ready** to start the reviewed targets in one sequential
   queue. Already-current targets are skipped. Existing running jobs are
   monitored, and failed published jobs can finish verification/index recovery.
   To include targets marked **Snapshot confirmation required**, first review
   the Branch, counts, and losses, select the individual Repositories to migrate,
   and check the Snapshot acknowledgement. Select-all and clear controls are
   available; changing Snapshot selections clears the acknowledgement.
   Without it, only history-preserving upgrades and recovery jobs are submitted.
3. Keep the Explorer process running until the queue finishes. The page displays
   each target's phase, Job ID, backup and Hash mapping paths. Use **Download
   Report** to retain the complete JSON result, including failures.

Submitting a batch immediately changes the button to **Submitting Upgrade…**.
Once accepted, targets change from **Queued** to **Upgrading**, with the current
Repository and phase shown above the table. The last confirmed queue update
helps distinguish a long-running backup/rewrite from a disconnected page. The
batch progress bar counts finished targets; it can remain unchanged while a
large Repository is being upgraded. If no targets are ready, the page explains
why the upgrade button is disabled.

**Snapshot results** names each Snapshot target, shows its phase and available
preparation counts, and records the Job ID, update time, committed status and
backup location. Backup, verification and indexing phases do not provide object
counts, so their progress indicator is indeterminate. A fresh **Check All** also
shows the latest saved Snapshot job for an already-current Repository, clearly
labelled as a previous completion rather than a migration run by that check.
The completion summary separates successful Snapshots, other upgrades, blocked
targets and unselected Snapshots. Use **Show targets** to filter Snapshot results,
targets needing attention, or active targets. The last contact time indicates
successful polling even when the queue itself has not changed.

Browser requests to the Explorer time out after 15 seconds. A lost Start
response triggers status recovery rather than submitting Start again. This
timeout does not limit or cancel a server-side upgrade. Keep the Explorer
running and use **Latest Batch** to query an accepted queue.

Batch operations preserve the existing authorization model: the account in
`.env.sst-cli` needs `SuperAdmin` on each super client to discover its Entries,
and `Admin` on every target client, with the matching token audiences. A super
client's `SuperAdmin` alone does not grant child data or upgrade access by default.
If that server build enables internal SuperAdmin inheritance, the super role and audience
provide effective `Admin` on all Entries without separate child grants. A failed
discovery is displayed as a deployment error rather than an empty successful
deployment. Other eligible targets can still run.

Checks freeze the target list, limits, Branch, and each Snapshot plan Hash on
the Explorer server. Changing the selection, Branch, or limits requires another
check and clears Snapshot consent. Newly created Entries are included by the
next check. Snapshot activation is enabled only by the explicit acknowledgement
for the selected Snapshot targets in that checked batch. Unselected Snapshot
targets remain unchanged. Each target uses its own reviewed plan Hash; SST verifies
the Hash again after pausing the Repository, so changed data cannot activate a
stale plan. Old RDF Commit history, other Branches and previous Repository Logs
remain in the complete database backup; active data becomes the selected Branch
Snapshot. Documents and Repository addresses are preserved.

Older servers that do not provide a Snapshot plan Hash, matching Branch, and
independent Dataset revision support remain blocked for separate handling.
Permission errors and an unreadable/empty Snapshot Branch also remain blocked.
Starting history upgrades without Snapshot consent leaves those Snapshot targets
unprocessed and reports a batch requiring attention; check again to prepare
another reviewed batch. The CLI's `--all-repos` mode remains history-preserving.

Closing the page stops monitoring without canceling the queue. Reopen **Batch
Upgrade** or select **Latest Batch** to resume while the Explorer process is
running. Stopping the Explorer stops its coordinator; already accepted remote
jobs continue on their SST servers. After an Explorer restart, use **Check All**
again to discover their current status and prepare the remaining work.

Independent target failures are reported individually. If a Start response or
running job status cannot be confirmed, the queue stops with an uncertain
outcome and does not blindly restart that job. Resolve connectivity and check
again before continuing. A batch with blocked or failed targets is never
reported as fully successful. Each Repository keeps the existing backup,
transaction, maintenance and client Checkout behavior described above.

For deployment scripts targeting one SuperRepository, the migration CLI also
supports [`upgrade --all-repos`](../repositorymigrate/README.md).

### Remote Snapshot migration and switching

For a recognized unsupported history schema, **Check Upgrade** returns a
Snapshot plan for **Branch for Snapshot fallback**, including its data counts,
omitted information. Every Dataset retains its own NamedGraph and import
revisions, even when other Datasets use different versions. Review the losses,
check the acknowledgement and select
**Migrate Snapshot and Switch**.

The server saves a full database backup, prepares and verifies the Snapshot,
then atomically activates its RDF data in the same BBolt file. The remote
address and Repository Entry name remain unchanged; reopening after a server
restart uses the activated data. Existing Documents and their metadata stay in
place. Old RDF Commit history, other Branches and previous logs are omitted from
the active Snapshot and retained in the backup. The configured index is rebuilt.

The server verifies the plan Hash again after pausing the target; a stale plan
or inconsistent Dataset dependency context cannot activate. Other Entries continue serving.
Status shows the Snapshot preparation directory, full backup and current Hash
mapping. After completion, return to the Explorer and Checkout again in other
clients. Only this explicit workflow accepts Snapshot losses; ordinary failures
never select it automatically.

### Snapshot alternative for unsupported local history

**Check Upgrade** first checks history support. If a known legacy `dl` schema or
DatasetRevision creating-Commit field `0x02`
prevents preserving history, it validates the Branch selected in **Branch for
Snapshot fallback** and offers **Use Snapshot Migration**. It reports current
data counts before creating anything. Different versions across Datasets are
retained automatically.

Choose a new destination, review the omitted Commit history, other Branches,
Repository Logs, indexes and Documents, and check the acknowledgement. Then
create the migrated Repository without selecting global NamedGraph revisions. The
original is retained unchanged. After integrity and API validation, **Open
Validated Repository** switches only the Explorer to the new directory. A
deployed application must be configured to use that directory separately.

Permission failures, locks, timeouts, corruption and resource limits never offer
this alternative. The fallback carries its checked source explicitly, so another
browser changing the currently viewed Repository cannot redirect the migration.

**Upgrade limits** controls the serialized rewrite limit (default 512 MiB) and
request drain timeout (default 30 seconds). The rewrite limit does not bound
RAM or disk usage. The same
workflow is available from [`repositorymigrate upgrade`](../repositorymigrate/README.md#online-upgrade).

## Current scope

- Local and Remote Repository relationship visualization.
- Dataset search and lazy per-Dataset loading.
- Incremental Commit history loading.
- Local and Remote Repository integrity checking.
- Automatic Full-to-Core fallback for older remote servers.
- Broken Local or Remote Repository API fallback to raw BBolt inspection.
- Local legacy Branch Snapshot migration.
- Local and Remote full-history upgrade planning, start, monitoring, and retry.
- Batch remote upgrade discovery, pre-checks, sequential execution and reports
  across configured deployments and all their Repository Entries.
- Local and Remote raw Bucket browsing and pagination.
- Remote exact binary key lookup, raw value downloads, and paginated Hash scans.
- Repository statistics and SST-aware stored-value interpretation.

## Development checks

Run `go test -p 2 ./sst ./tools/bboltexplorer ./tools/repositorymigrate` from the module
root for the read-only RPC, upgrade coordinator, and tool regression suites. Browser
interaction checks use Node's built-in test runner without extra packages.

```sh
node --test tools/bboltexplorer/testdata/batchupgrade-ui.test.cjs tools/bboltexplorer/testdata/upgrade-ui.test.cjs tools/bboltexplorer/testdata/inspection-ui.test.cjs
```
