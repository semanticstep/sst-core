# W3C SHACL Core fixture snapshot

Source: [W3C data-shapes test suite](https://github.com/w3c/data-shapes/tree/gh-pages/data-shapes-test-suite/tests/core).

The `core/` directory is copied unchanged from one archive of the upstream
`gh-pages` branch, downloaded on 2026-10-09. No individual fixture downloads are
required. The archive was obtained from
`https://codeload.github.com/w3c/data-shapes/zip/refs/heads/gh-pages`.
Its SHA-256 is
`423b08356fc71af74fe32e135a007b536638e98f4fa9c5c886ac4302acac0a40`.
This identifies the downloaded snapshot, not a Git commit.

There are 121 Turtle files (230,617 bytes), including manifests and supporting
data/Shapes files. The seven category manifests select 98 Core validation cases.
The upstream license is retained in `LICENSE.md`.

Fixtures are stored locally so ordinary tests require no network access and
use a reviewable, fixed input. Updating the snapshot is an explicit change:
replace the Core directory and license, record the new archive hash and date,
then review the manifest count and adapter limitations before accepting results.

`adapter-limitations.json` is authored by SST, not W3C. It records the 23 cases
that the current SST import/conversion pipeline cannot faithfully replay. Each
entry names a category and representative diagnostic. The test prints the
current diagnostic and skips that case only if the category matches this
baseline. New limitations, category changes, and newly passing baseline cases
fail the test and require review. Skipped cases are never counted as passes.

See [SHACL.md](../../SHACL.md) for execution, assertion scope, and results.
