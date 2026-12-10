# SST Diff Technical Reference and Test Catalog / SST Diff 技术参考与测试目录

This document contains the API contract, binary format notes, and complete test catalog for the current and legacy Diff implementations.

本文档包含新版与旧版 Diff 实现的 API 契约、二进制格式说明和完整测试目录。

## English

### Current API: direction and compatibility

The actual Go signatures are:

```go
func SstDiffWrite(
    sstFile1, sstFile2 *bufio.Reader,
    sstDiffFile io.Writer,
    returnDiffTriples bool,
) (rows []DiffTriple, err error)

func SstDiffRead(
    mode TriplexMode,
    sstFile, sstDiffFile *bufio.Reader,
    polarity, returnDiffTriples bool,
) (graph NamedGraph, rows []DiffTriple, err error)
```

`sstFile1` and `sstFile2` are complete SST snapshot readers for the same
NamedGraph IRI. `sstDiffFile` is the destination for `SstDiffWrite` and the
Diff reader for `SstDiffRead`. `polarity=true` selects the forward payload;
`polarity=false` selects the reverse payload.

Let A be the earlier snapshot and B the later snapshot. D represents the
transition **A -> B**, which can be read informally as **D = B - A**. The
precise contract is “apply D forward to A to obtain B.” Because the new Diff
file is reversible, D also stores the reverse **B -> A** payload; it is more
than a one-way subtraction. `A`, `B`, and `D` below mean the exact bytes of the
two SST snapshots and the generated Diff file:

```text
SstDiffRead(mode, reader(A), reader(D), true,  ...)  => B
SstDiffRead(mode, reader(B), reader(D), false, ...)  => A
```

These byte-exact equations require current `(F,N)` Literal slots. Old `(F,F)`
Literal slots must first be converted through Repository upgrade or an explicit
migration reader. Diff generation and replay do not normalize historical inputs.

A complete call looks like this. Each call gets a new Reader because reading
consumes its input:

```go
import (
    "bufio"
    "bytes"

    "github.com/semanticstep/sst-core/sst"
)

func applyDiffBothDirections(aBytes, bBytes []byte) error {
    var diff bytes.Buffer
    writeRows, err := sst.SstDiffWrite(
        bufio.NewReader(bytes.NewReader(aBytes)),
        bufio.NewReader(bytes.NewReader(bBytes)),
        &diff,
        true,
    )
    if err != nil {
        return err
    }

    graphB, readRows, err := sst.SstDiffRead(
        sst.DefaultTriplexMode,
        bufio.NewReader(bytes.NewReader(aBytes)),
        bufio.NewReader(bytes.NewReader(diff.Bytes())),
        true, // apply A -> B
        true,
    )
    if err != nil {
        return err
    }
    defer graphB.Stage().Close()

    graphA, _, err := sst.SstDiffRead(
        sst.DefaultTriplexMode,
        bufio.NewReader(bytes.NewReader(bBytes)),
        bufio.NewReader(bytes.NewReader(diff.Bytes())),
        false, // apply B -> A
        false,
    )
    if err != nil {
        return err
    }
    defer graphA.Stage().Close()

    _, _ = writeRows, readRows
    return nil
}
```

Returned `DiffTriple` flags describe the actual application direction. An
addition in the forward direction becomes a removal in reverse. With
`returnDiffTriples=false`, the returned slice is nil.

The caller owns the returned NamedGraph's Stage and must close it. On failure
the reader closes its partial result and returns no NamedGraph.

`SstWriteDiff` and `SstReadDiff` are deprecated and retain their existing
signatures, behavior (including historical limitations), and legacy wire format.
For inputs without explicit Literal slots or actual `rdf:first` members they are deliberately not aliases of the new API. Corrected display, Literal
handling, and read error handling are isolated to the new entry points. The new
reader requires the versioned envelope in both directions; unversioned deltas
return `ErrInvalidDiff`. Use the explicit deprecated reader for those files.

### Envelope layout

Lengths are unsigned Go binary varints; SHA-256 values are raw 32-byte digests.

```text
"SST-DIFF-1.0\x00"          fixed magic/version
fromFingerprint            SHA-256 of the exact original SST file (32 bytes)
toFingerprint              SHA-256 of the exact target SST file (32 bytes)
forwardLength              uvarint
forwardPayload             forwardLength bytes: structured A -> B delta
reverseLength              uvarint
reversePayload             reverseLength bytes: structured B -> A delta
checksum                   SHA-256 of all preceding bytes (32 bytes)
```

Both directional payloads use structured SST deltas. Literal Same/Removed spans follow the original source order, including the boundary between scalar Literals and LiteralCollections.

The Literal position marker `(F,N)` uses the total dictionary node count, so each
snapshot's sentinel maps explicitly through the combined dictionary to the
target sentinel; it is never looked up as a real node. The SST and Diff headers
and payload layouts stay unchanged. The deprecated Writer selects the corrected
directional codec for Collection Literals or actual `rdf:first` members;
otherwise it retains the frozen legacy codec and bytes. Ordinary SST and Diff
reads require explicit `(F,N)` Literal positions. Historical `(F,F)` decoding is
available only through migration entry points; all writes use `(F,N)`.

The reader checks the checksum, payload bounds, trailing bytes, and input
fingerprint before applying the selected delta. A wrong base returns
`ErrDiffBaseMismatch`, and a malformed envelope returns `ErrInvalidDiff`.
The opposite fingerprint also checks the reconstructed SST bytes. A replay
result with the wrong fingerprint returns `ErrInvalidDiff`.

Fingerprints identify exact input files, not arbitrary RDF-equivalent
serializations. A base fingerprint mismatch is rejected immediately.
Decoding uses complete indexes before projecting the result
into the requested TriplexMode. Reserializing a SubjectTriplexMode Stage can produce
different allocation counts; that serialization is not a replacement for
the original base file. The checksum detects corruption, not authenticity.

Two directional deltas avoid reversing the legacy combined-index machinery.
The tradeoff is approximately the sum of both delta sizes plus the envelope.
Generation and application buffer their inputs. This implementation does not
promise bounded memory for arbitrarily large Undo/Redo histories.

The legacy directional payload encoding is documented below. Deleted
nodes retain subject Triples in those payloads; regression tests verify their
restoration rather than assuming the historical missing-content report still
describes the current writer.

### Collection display

Display uses complete From/To snapshots before filtering changes.
LiteralCollections and singly used TermCollections are inline; shared
TermCollections retain explicit references and separate content rows.
Reference counts include unchanged Triples and repeated nested member
positions. Members retain order, multiplicity, and Literal types.

Ordinary local Blank Nodes also use unique IRI-rooted predicate paths for
payload and display alignment. Shared Blank Nodes use the sorted set of all
incoming paths; nested ordinary Blank Nodes extend their parent path with the
next predicate IRI.

Shared Collection correspondence uses unique usage paths. Ambiguous or
unanchored identities get separate labels rather than an asserted match.
This is not a general anonymous graph-isomorphism algorithm.

The new binary writer uses unique usage paths for every reachable local Blank
Node as non-crossing anchors for the Blank Node Dictionary edit sequence.
Ordinary Blank Node paths use predicates; TermCollection paths also preserve
nested member positions. Inserting one Blank Node therefore does not turn
later, unchanged Blank Nodes into modified payload entries. Ambiguous,
unanchored, overflowing, or crossing candidates retain conservative positional
handling between anchors. The legacy writer keeps its original positional
matching behavior.

Sorting and repeated Subject/Predicate elision happen after constructing
complete display rows. Display strings are not executable patch records.
CLI callers use `SstDiffWrite`. The historical `NamedGraph.Diff`,
`SstWriteDiff`, and `SstReadDiff` implementations remain frozen so they can be
deleted together later. New applications should use `SstDiffWrite` and
`SstDiffRead`. Existing legacy-format tests remain compatibility coverage only.

### Validation

`sstdiff_collection_test.go` covers order, duplicates, sharing, insertion
without unrelated owner changes, and binary round trips.
`sstdiff_blank_node_test.go` and `sstdiff_blank_node_edge_test.go` cover
ordinary Blank Node insertion, payload scaling, sharing, nesting, ambiguity,
crossing anchors, path limits, rooted cycles, and unrooted fallback.
`sstdiff_basic_test.go`, `sstdiff_direction_test.go`,
`sstdiff_format_validation_test.go`, and `sstdiff_composite_test.go` cover the
basic snapshot matrix, both directions, deleted content, URL IRIs, nested
Collections, LiteralCollections, imports, corruption, wrong bases, internal
payload errors, composite graphs, legacy compatibility, and all supported
TriplexModes. The complete catalog is included below.
`sstdiff_legacy_compatibility_test.go` pins the legacy Collection display alongside
the corrected new display and verifies that the old wire format still applies.

```sh
go test ./sst ./sst_test -run '^(TestDeprecatedDiff|TestDiff|TestReversibleDiff|TestWriteDiff|TestNamedGraphDiff|Test_DiffOnLiterals)' -count=1
```

The historical `TestReadDiff` is skipped and does not provide test coverage.

---

### Legacy Directional Payload Format

#### 1. Overall File Structure

```
Diff File
├── Header          (imported/referenced graph level differences)
├── Dictionaries    (node-level differences for all graphs)
│   ├── Current Graph
│   ├── Imported Graphs
│   └── Referenced Graphs
└── Content         (node-level triple differences)
```

The diff file does **not** contain a magic header. It starts directly with the imported-graph removed count. The reversible envelope is specified earlier in this document.

---

#### 2. Header (Graph-Level Differences)

##### 2.1 Format

```
importedRemovedCount (uvarint)
importedAddedCount   (uvarint)

// Merged imported graph entries; unchanged entries may be run-length encoded
for each imported graph:
  flag            (uvarint)  // 0=Same, 1=Removed, 2=Added
  [if Same]
    span          (uvarint)  // number of consecutive Same graphs
  [if Removed or Added]
    graphIRI      (string)

referencedRemovedCount (uvarint)
referencedAddedCount   (uvarint)
// Merged referenced graph entries
for each referenced graph:
  same as above
```

##### 2.2 Semantics of `Same` Span

`Same, span=N` means **N consecutive graphs that are identical in both from and to graph lists**.

Example:
- from referenced: `[sso, rdf, rdfs, ns3]`
- to referenced:   `[sso, rdf, ns3]`
- diff header:
  - `Same, span=2`   → sso + rdf
  - `Removed`        → rdfs
  - `Same, span=1`   → ns3

**Note**: Header counts describe removed/added graphs, not encoded entry totals. Same spans are resolved against the base graph list.

---

#### 3. Dictionaries (Node-Level Differences)

Dictionaries are written in the following order:

1. **Current Graph**
2. **Imported Graphs** (in header order)
3. **Referenced Graphs** (in header order)

##### 3.1 Current Graph Dictionary

```
iriDeleted        (uvarint)  // number of deleted IRI nodes
iriAdded          (uvarint)  // number of added IRI nodes
blankDeleted      (uvarint)  // number of deleted blank nodes
blankAdded        (uvarint)  // number of added blank nodes

// IRI node entries (total: computeDiffNodeCount(from.IRI, to.IRI))
for each entry:
  flag            (uvarint)  // 0=Same, 1=Removed, 2=Added, 3=TripleModified
  [if Same]
    span          (uvarint)
  [if Removed or Added]
    fragment      (string)
    triplexDelta  (varint)   // triple count delta relative to from/to
  [if TripleModified]
    triplexDelta  (varint)

// Blank node entries: same flags, but no fragment is written for Removed/Added.
```

##### 3.2 Imported / Referenced Graph Dictionary

```
deleted           (uvarint)  // number of deleted nodes
added             (uvarint)  // number of added nodes

// Node entries (total: computeDiffNodeCount(from.Nodes, to.Nodes))
for each entry:
  same format as Current Graph
```

##### 3.3 Node Entry Types

| Flag | Type | Data | Description |
|------|------|------|-------------|
| 0 | Same | `span` | span consecutive unchanged nodes |
| 1 | Removed | `fragment`, `triplexDelta` | node only exists in from |
| 2 | Added | `fragment`, `triplexDelta` | node only exists in to |
| 3 | TripleModified | `triplexDelta` | node exists but triple count changed |

**Key Rule**: `computeDiffNodeCount` is **not** simply `deleted + added`. It is the **total number of merged sorted entries** (Same + TripleModified + Removed + Added).

---

#### 4. Content (Triple-Level Differences)

Content is written sequentially for each combined node in order. The format for each node's content is:

```
// 1. Identical span (optional)
[if identicalContentSpan > 0]
  identicalSpanEncoded  (uvarint) = span << 1

// 2. Non-literal triples header
removedShifted  (uvarint) = (removedCount << 1) | diffModifiedFlag(0b01)
added           (uvarint)

// 3. Non-literal triples (only if removed+added > 0)
for each same triple:
  sameCountEncoded  (uvarint) = count << 2
for each removed triple:
  predIndexShifted  (uvarint) = (predIndex << 2) | 0b01
  objIndex          (uvarint)
for each added triple:
  predIndexShifted  (uvarint) = (predIndex << 2) | 0b10
  objIndex          (uvarint)

// 4. Literal triples header
literalRemovedShifted  (uvarint) = (removedCount << 1) | diffModifiedFlag(0b01)
literalAdded           (uvarint)

// 5. Literal triples (only if removed+added > 0)
for each same literal triple:
  sameCountEncoded  (uvarint) = count << 2
for each removed literal triple:
  predIndexShifted  (uvarint) = (predIndex << 2) | 0b01
  kind              (uvarint)  // 0=string, 1=langString, 2=typed, ...
  value             (depends on kind)
for each added literal triple:
  predIndexShifted  (uvarint) = (predIndex << 2) | 0b10
  kind              (uvarint)
  value             (depends on kind)
```

##### 4.1 Encoding Constants

```go
const (
    diffIdenticalOrModifiedOffset = 1
    diffModifiedFlag              = 0b01
    diffSameRemovedOrAddedOffset  = 2
)
```

##### 4.2 Identical Span Encoding

**Writer**: `span << diffIdenticalOrModifiedOffset` (i.e., `span << 1`)

**Reader**: After reading a value, if `value & diffModifiedFlag == 0`, it is an identical span:
```go
identicalNodeCount = (value >> diffIdenticalOrModifiedOffset) + 1
```

The `+1` compensates for the `> 1` decrement logic in `readCountDeltaNodeNodes`, so the net number of identical entries processed equals `span`.

##### 4.3 Modified Header with Zero Changes

When `removed == 0 && added == 0` (node content unchanged), the corrected writer used by `SstDiffWrite` writes only the header `(0 << 1) | 1 = 1` followed by `added = 0`. **No same triple counts are written in either the non-Literal or Literal section** — the reader reads directly from the base stream. The deprecated writer retains its historical Literal-section behavior and does not receive this fix.

> This behavior was fixed to prevent diff stream misalignment. Previously, same triple counts were also written when `removed+added == 0`, but the reader did not consume them, causing the diff reader to drift and later panic.

##### 4.4 Modified Header Encoding

Both non-literal and literal section headers use:
```go
removedShifted = (removedCount << diffIdenticalOrModifiedOffset) | diffModifiedFlag
```

When the reader detects `value & diffModifiedFlag != 0`, it knows this is a modified header:
```go
removed = value >> diffIdenticalOrModifiedOffset
added   = readUint(r)
```

##### 4.5 Triple Encoding

| Low 2 bits | Meaning | Data |
|-----------|---------|------|
| `0b00` | Same | `count = value >> 2` |
| `0b01` | Removed | `pred = value >> 2`, then `obj` or `kind+value` |
| `0b10` | Added | `pred = value >> 2`, then `obj` or `kind+value` |

`predIndex` is the **combined node index** (see Section 5).

---

#### 5. Combined Node Index

All node references in content (e.g., `predIndex`) use the **combined node index**, not a per-graph local index.

##### 5.1 Construction Order

The combined node list follows merged dictionary traversal: current Graph IRI nodes, current Graph blank nodes, imported Graph dictionaries, then referenced Graph dictionaries. Added and removed nodes occur at their merge positions; they are not grouped by status or appended as separate trailing graph blocks.

##### 5.2 Example

For diff from `[sso, rdf, rdfs, ns3]` → to `[sso, rdf, ns3]`:

| Combined Index | Graph | Fragment | Entry Type |
|---------------|-------|----------|------------|
| 0 | current | `` | Same |
| 1 | current | `caaad355-...` | TripleModified |
| 2 | imported | `f07d725b-...` | Same |
| 3 | referenced | `PartSpecification` | Same |
| 4 | referenced | `type` | Same |
| 5 | referenced | `comment` | **Removed** |
| 6 | referenced | `1dfd12ca-...` | Same |

Therefore, `pred=5` → `rdfs:comment`.

---

#### 6. Writer / Reader Interaction Flow

##### 6.1 Writer (`sstwritediff.go`)

1. `diffWriteContext` builds from/to node translations
2. `diffWriteHeader`: Compares from/to imported/referenced graph lists, outputs diff entries
3. `diffWriteDictionary`: Compares nodes per graph, outputs Same/Removed/Added/TripleModified entries
4. `diffWriteContent`: For each combined node, compares triples, outputs identical/modified/removed/added

##### 6.2 Reader (`sstfiledeltaspanread.go`)

1. `readCountDeltaNodeNodes`: Reads non-literal section header, handles identical span
2. `readCountDeltaNodeLiterals`: Reads literal section header, handles identical span
3. When reading triples, looks up predicate/object using the combined node index

---

#### 7. Known Issues and Debugging Tips

##### 7.1 Panic in `readCountDeltaNodeLiterals` — `removed+added == 0` Same Counts Mismatch

- **Symptom**: `TestDebugBlankNodeDiff` / `TestWriteDiffModifyOneOfBlankNodes` panics at `sstfiledeltaspanread.go:563` with "unrecognized diff entry"
- **Root Cause**: When `removed == 0 && added == 0` in `diffWriteNodeTriples`, the writer was writing same triple counts to the diff stream, but the reader skipped them and read directly from base. This caused the diff reader to drift, so subsequent reads hit wrong data (e.g., an identical span encoding instead of a literal header).
- **Fix**: In `diffWriteNodeTriples`, skip writing `d.nodeTripleBuf` when `removed+added == 0`.

##### 7.2 `computeDiffNodeCount` Is Not `deleted + added`

- `len(combinedNodes) = Same + TripleModified + Removed + Added`
- When parsing diff dictionaries, you must use `computeDiffNodeCount`, not `deleted + added` directly.

##### 7.3 Debugging Recommendations

1. Use `TestParseDiffBinaryFormat` to parse the diff file and verify the combined node map is correct.
2. If panicking in `readCountDeltaNodeLiterals`, check whether the diff reader has drifted — usually caused by writer/reader mismatch on same triple counts when `removed+added == 0`.
3. If pred index looks wrong, check whether the combined node map construction order matches the writer's order.

---

### Test Catalog

This catalog separates the current reversible Diff API from the frozen legacy
API. New coverage belongs to a `sstdiff_<category>_test.go` file. Tests for
`SstWriteDiff` and `SstReadDiff` remain in their historical files and must not
be expanded while those APIs await removal.

#### Current reversible API

##### Basic snapshots and argument validation

- `sstdiff_basic_test.go`
  - identical empty NamedGraphs
  - empty-to-populated and populated-to-empty transitions
  - IRI Node and Triple creation, deletion, and modification
  - missing arguments and mismatched NamedGraph IRIs

##### Direction and reconstruction

- `sstdiff_direction_test.go`
  - forward and reverse reconstruction
  - deleted Node restoration
  - all supported TriplexModes
  - display generation independence from payload generation
  - unchanged Literal preservation on modified Nodes

##### Literal values

- `sstdiff_literal_test.go`
  - every Literal kind supported by the SST binary codec
  - language tags, date/time values, signed and unsigned numeric values
  - LiteralCollection datatype changes
- `sstdiff_composite_test.go`
  - LiteralCollection changes together with other graph structures

##### Ordinary Blank Nodes

- `sstdiff_blank_node_test.go`
  - stable IRI-rooted anchors
  - insertion without subsequent identity shifts
  - shared and nested Blank Nodes
  - rooted and unrooted cycles
  - payload growth independent of unchanged anchored nodes
- `sstdiff_blank_node_edge_test.go`
  - independent-to-shared identity transitions
  - ambiguous sibling paths
  - crossing candidates and longest-increasing-subsequence selection
  - path-depth and path-count fallback limits

##### TermCollections

- `sstdiff_collection_test.go`
  - sequence order and repeated members
  - binary reconstruction
  - shared and nonshared display forms
  - insertion without subsequent identity shifts
  - identical independent occurrence counts
  - Literal-only TermCollections
  - payload growth independent of unchanged anchored Collections
  - sharing transitions
  - nested TermCollections and LiteralCollections
  - multiple Collections under the same predicate

##### File format and invalid inputs

- `sstdiff_format_validation_test.go`
  - malformed directional payload with a recomputed valid envelope checksum
- `sstdiff_direction_test.go`
  - wrong base fingerprints
  - checksum corruption, truncation, and unsupported versions
- `sstdiff_legacy_compatibility_test.go`
  - frozen legacy output compared with current display behavior
  - rejection of unversioned one-way files by the current reader

##### Composite and integration scenarios

- `sstdiff_composite_test.go`
  - one reversible change combining IRI Nodes, ordinary Blank Nodes, nested
    Blank Nodes, TermCollections, LiteralCollections, and imports
  - isolated import and referenced graph changes
- `namedgraphdiff_example_test.go`
  - Repository Commit examples for the historical `NamedGraph.Diff` entry point

#### Per-test input and expected output

The tables below are the review specification for every test of the current
reversible API. They use semantic input instead of dumping opaque SST binary
bytes. `I(X)` means IRI Node `:X`, `B(X)` names a Blank Node only for this
description, `C[...]` is a TermCollection, and `LC[...]` is a
LiteralCollection. Automatically created type Triples and ontology metadata
are omitted unless relevant.

`RT(A, B)` is the common exact round-trip expectation: writing D from A and B
must succeed; applying D forward to the exact A bytes must serialize to the
exact B bytes; applying D in reverse to the exact B bytes must serialize to the
exact A bytes. Directional `DiffTriple` rows must equal rows generated directly
for that application direction.

##### Basic, direction, and validation

| Test | Input A -> B / action | Expected output |
|---|---|---|
| `TestSstDiffBasicSnapshotMatrix` | Four cases: empty -> empty; empty -> `I(A){label="one"}`; the inverse; `I(A){label="one"}` -> `I(A){label="two", contains=I(B)}` | `RT(A, B)` for all four cases. |
| `TestSstDiffWriteValidatesArgumentsAndGraphIRI` | Missing From Reader, To Reader, Writer, or read Base; and two empty snapshots with different NamedGraph IRIs | Every call fails. Missing read Base also returns `graph=nil` and `rows=nil`. |
| `TestReversibleDiffDisplayDoesNotChangeFile` | `label="before"` -> `"after"`; and `C[A,B]` -> `C[B,A]`. Write each once with rows disabled and once enabled | Disabled result has `rows=nil`; enabled result has nonempty rows; both calls produce byte-identical D files. |
| `TestReversibleDiffRestoresDeletedNode` | For both a URN and URL graph IRI: A has `Deleted{label="original", comment=42, contains=Member}` and `Member`; B has only `Member` | `RT(A, B)`; reverse restores `Deleted` and all three of its subject Triples. |
| `TestReversibleDiffRestoresDeletedBlankNode` | A has `Owner -> Blank{type=Person, label="original", comment=42, contains=Member}`; B retains Owner and Member but removes that Blank Node | Forward returns exactly the owner edge plus all four Blank subject Triples as removals; reverse returns those five rows as additions and reconstructs A byte-for-byte. |
| `TestReversibleDiffRejectsWrongBaseAndCorruption` | D is for `C[A,B]` -> `C[B,A]`; apply forward to B; then apply a bit-flipped D, a 20-byte truncation, and `SST-DIFF-99.0` | Wrong Base returns `ErrDiffBaseMismatch`; the three malformed files return `ErrInvalidDiff`; every failure returns `graph=nil`. |
| `TestReversibleDiffKeepsUnchangedLiteralsOnModifiedNode` | A: `Owner{label="unchanged", contains=A}`; B: `Owner{label="unchanged", contains=B}` | `RT(A, B)` and the unchanged label remains present in both results. |
| `TestReversibleDiffAllTriplexModes` | `C[A,B]` -> `C[B,A]`, applied forward and reverse under `DefaultTriplexMode`, `SubjectObjectTriplexMode`, and `SubjectTriplexMode` | Forward members are `[B,A]`; reverse members are `[A,B]`; no error and `rows=nil` in all six applications. |
| `TestSstDiffReadRejectsInvalidDirectionalPayload` | Empty A -> B containing `I(Added)`; overwrite every forward Payload byte with `0x80`, then recompute a valid envelope checksum | Read still fails; `graph=nil` and `rows=nil`. This proves payload validation is independent of the envelope checksum. |

##### Literal values

| Test | Input A -> B | Expected output |
|---|---|---|
| `TestReversibleDiffLiteralTypes` | `I(Value).comment` changes in 15 subtests: Byte `-1->2`; Short `-123->234`; Int `-12345->23456`; Long `-12345678901->23456789012`; UnsignedByte `1->250`; UnsignedShort `1->60000`; UnsignedInt `1->4000000000`; UnsignedLong `1->10000000000`; Float `1.25->2.5`; Double `1.25->2.5`; Boolean `false->true`; LangString `"same"@en -> "same"@de`; DateTime January -> February 2026; DateTimeStamp January -> February 2026; LiteralCollection element type `Byte(1) -> Integer(1)` | `RT(A, B)` for every datatype, including preservation of the exact Literal type. |

##### Ordinary Blank Nodes

| Test | Input A -> B | Expected output |
|---|---|---|
| `TestDiffOrdinaryBlankInsertionDoesNotChangeExistingOwners` | A has eight `Owner000..007 -> B(label=owner name)` paths; B adds `Before -> B(label="Before")` | Display contains only added rows and none has an existing `:Owner...` subject; also `RT(A, B)`. |
| `TestDiffOrdinaryBlankMiddleInsertionPreservesNeighbors` | A has `OwnerA -> Blank("A")` and `OwnerC -> Blank("C")`; B inserts `OwnerB -> Blank("B")` between them | Forward returns exactly four additions for OwnerB and `_:c1`; reverse returns the corresponding four removals. OwnerA and OwnerC produce no change rows, and both directions reconstruct exact bytes. |
| `TestDiffOrdinaryBlankInsertionPayloadDoesNotScale` | Build A(N) with N independently anchored owners and B(N) by adding only `Before -> Blank`, for N=2 and N=40 | Writer and Reader rows are `nil`; the same D reconstructs B(N) forward and A(N) in reverse byte-for-byte; `abs(size(D40)-size(D2)) <= 16` bytes. Current observation: 249 and 257 bytes, delta 8. |
| `TestDiffSharedAndNestedOrdinaryBlankNodes` | `Owner1` and `Owner2` share an outer Blank Node; it contains an inner Blank Node whose label changes `before -> after` | `RT(A, B)` while both incoming paths and nesting are preserved. |
| `TestDiffOrdinaryBlankCyclesTerminate` | Two Blank Nodes contain each other; the second label changes `before -> after`; run both with and without `Owner -> first` root | Rooted case is `RT(A, B)`. Unrooted forward/reverse results each contain exactly two Blank Nodes, two `contains` edges, and respectively label `after`/`before`. |
| `TestSstDiffOrdinaryBlankSharingTransition` | A: Owner1 and Owner2 reference two distinct Blank Nodes, both labelled `same`; B: both owners reference one shared Blank Node labelled `same` | `RT(A, B)`, including split restoration in reverse. |
| `TestSstDiffAmbiguousOrdinaryBlankSiblings` | One Owner references Blank siblings with labels `[A,B]` -> `[A,C,D]` through the same predicate | Forward label multiset is `{A,C,D}`; reverse is `{A,B}`. |
| `TestSstDiffCrossingBlankAnchors` | A creates labelled Blank Nodes in order A,B; B creates them B,A and changes labels to `B!`,`A!`; stable owners still reference their matching label nodes | `RT(A, B)` despite crossing dictionary order. |
| `TestSstDiffBlankPathDepthLimit` | A rooted chain of 71 Blank Nodes; terminal label `before -> after` | Both directions succeed; result has 71 Blank Nodes and only the expected terminal label (`after` forward, `before` reverse). |
| `TestSstDiffBlankPathCountLimit` | 270 IRI owners reference one shared Blank Node; its label changes `before -> after` | Both directions succeed; result has exactly one Blank Node and the direction-appropriate label. |

##### TermCollections

| Test | Input A -> B | Expected output |
|---|---|---|
| `TestDiffCollectionDisplayPreservesSequence` | Subtests `C[A,B] -> C[B,A]` and `C[A,A,B] -> C[A,B,B]` | Exactly two expanded rows: remove the original inline sequence and add the target inline sequence, preserving order and duplicates. |
| `TestDiffCollectionBinaryRoundTrip` | `Owner.contains=C[A,A,B] -> C[B,A,B]` | Writer and Forward Reader return remove `C[A,A,B]`, add `C[B,A,B]`; Reverse Reader returns the inverse rows. Both reconstructed files equal the exact target bytes. |
| `TestDiffSharedCollectionRemainsExplicit` | Owner and Other share `C[A,B] -> C[B,A]` | Two reference rows and two `<TermCollection>` value rows; both references use the same Blank label; values are exactly `( :A :B )` and `( :B :A )`. |
| `TestDiffCollectionInsertionDoesNotChangeExistingOwners` | Three unchanged owners each contain independent `C[A,B]`; B adds `Before.contains=C[B,A]` | Exactly two display rows, both added and both with subject `:Before`; no existing owner is reported changed. |
| `TestDiffIdenticalUnsharedCollectionsRetainOccurrenceCount` | One Owner has two independent `C[A]` occurrences -> one occurrence | Exactly one removed row: `:Owner lci:contains ( :A )`. |
| `TestDiffLiteralOnlyTermCollectionDisplay` | `C["A","B"] -> C["B","A"]` | Exactly two inline Collection rows; neither uses predicate `<TermCollection>`. |
| `TestDiffUnanchoredBlankOwnerInlinesCollection` | An unanchored ordinary Blank owner contains non-shared `C[A,B] -> C[B,A]` | Exactly four rows for the two side-specific owners; each Collection occurs inline once and no `<TermCollection>` row is emitted. The temporary owner labels match `_:cN` and differ across sides. |
| `TestDiffSharedOuterCollectionInlinesNestedCollection` | Owner and Other share an outer Collection whose singly used inner Collection changes `C[A,B] -> C[B,A]` | Exactly two shared-owner reference rows and two outer `<TermCollection>` rows containing the inner sequence inline; no separate inner content row is emitted. |
| `TestDiffCollectionInsertionPayloadDoesNotScaleWithUnchangedOwners` | The `Before.contains=C[B,A]` insertion with 8 owners for round trip, and with 2 versus 40 owners for size comparison | `RT(A, B)` for 8 owners; `size(D40)-size(D2) <= 16` bytes. |
| `TestReversibleDiffCollections` | For shared=false and true: `C[A,A,B] -> C[B,A,B]` and no-op A -> A; also independent `C[A,B]` -> one Collection shared by Owner and Other | `RT(A, B)` in every case, preserving sequence, duplicates, and sharing. |
| `TestReversibleDiffNestedAndLiteralCollections` | Outer `C[A, inner, A]`; inner `C[A,"repeated","repeated",1] -> ...2`; `LC[1,1,1] -> LC[1,2,1]` | `RT(A, B)` with nested order, duplicate strings, and LiteralCollection positions preserved. |
| `TestReversibleDiffMultipleCollectionsAtSameProperty` | Owner has `C[A,B]` plus `C[B,A] -> C[B,B]` under the same predicate | Forward Collection multiset is `{AB,BB}`; reverse is `{AB,BA}`. |

##### Composite and compatibility

| Test | Input A -> B / action | Expected output |
|---|---|---|
| `TestSstDiffCompositeNamedGraph` | One change combines Collection `[First, Blank, Second] -> [Second, Blank, First]`, nested Blank label `before -> after`, `LC[1,1,3] -> LC[1,2,3]`, and zero -> one direct import | Binary application restores the target/source values and direct-import count. The returned rows contain the Collection, LiteralCollection, nested edge, and label changes; they contain no direct-import row. |
| `TestReversibleDiffImportAndReferenceChanges` | A has Owner only; B adds one imported NamedGraph and `Owner.comment="additional reference"` | `RT(A, B)`. |
| `TestDeprecatedDiffPreservesCollectionDisplay` | `C[A,B] -> C[B,A]`, written once by old API and once by new API | Old rows remain the frozen three-row historically sorted form; new rows are remove `( :A :B )`, add `( :B :A )`; old bytes lack magic, new bytes start with `SST-DIFF-1.0`; old forward read serializes to B. |
| `TestCurrentReaderRejectsLegacyDiff` | Legacy one-way D for `C[A,B] -> C[B,A]` | New reader rejects both directions with `ErrInvalidDiff`, `graph=nil`, and `rows=nil`. |

#### Frozen legacy tests

The following files exercise `SstWriteDiff`, `SstReadDiff`, or the original raw
delta representation. They remain in place only to detect accidental behavior
changes until the legacy implementation and tests are deleted together:

- `sstwriterdiff_test.go`
- `sstwritediffIRINodes_test.go`
- `sstwritediffBlankNodes_test.go`
- `sstwritedifflLiteralNodes_test.go`
- `sstwritediffByRdfRead_test.go`
- `sstreaddiff_test.go` in the `sst` package
- `parse_diff_test.go`
- `sstdiff_legacy_compatibility_test.go`

Do not add new behavior coverage to these files. Add it to the current API
categories above.
## 中文

### 新 API：方向与兼容性

实际 Go 函数原型如下：

```go
func SstDiffWrite(
    sstFile1, sstFile2 *bufio.Reader,
    sstDiffFile io.Writer,
    returnDiffTriples bool,
) (rows []DiffTriple, err error)

func SstDiffRead(
    mode TriplexMode,
    sstFile, sstDiffFile *bufio.Reader,
    polarity, returnDiffTriples bool,
) (graph NamedGraph, rows []DiffTriple, err error)
```

参数含义：

- `sstFile1`：From 快照的完整 SST 文件 Reader。
- `sstFile2`：To 快照的完整 SST 文件 Reader；必须和 From 使用相同的 NamedGraph IRI。
- `sstDiffFile`：在 `SstDiffWrite` 中是 Diff 输出，在 `SstDiffRead` 中是 Diff 输入 Reader。
- `mode`：返回 NamedGraph 使用的 TriplexMode。
- `polarity=true`：选择 Forward Payload，把 From 恢复成 To。
- `polarity=false`：选择 Reverse Payload，把 To 恢复成 From。
- `returnDiffTriples`：是否同时生成供展示使用的 `[]DiffTriple`。

设 A 是变化前的快照，B 是变化后的快照。D 表示 **A → B** 这次变化，直观上可以写成 **D = B − A**。它的精确定义是：“在 A 上正向应用 D，得到 B”。由于新版 Diff 文件可逆，D 还保存了 **B → A** 的反向 Payload，因此它不只是一个单向差值。下面的 `A`、`B`、`D` 分别表示两个 SST 快照和生成的 Diff 文件的精确字节：

```text
SstDiffRead(mode, reader(A), reader(D), true,  ...)  => B
SstDiffRead(mode, reader(B), reader(D), false, ...)  => A
```

以上字节精确等式要求当前 `(F,N)` 编码。旧 `(F,F)` Literal 占位符必须先通过
Repository 升级或显式迁移 Reader 转换。Diff 生成和回放不再自动转换旧输入。

完整调用示例如下。Reader 被读取后会消耗输入，所以每次调用都要重新构造 Reader：

```go
import (
    "bufio"
    "bytes"

    "github.com/semanticstep/sst-core/sst"
)

func applyDiffBothDirections(aBytes, bBytes []byte) error {
    var diff bytes.Buffer
    writeRows, err := sst.SstDiffWrite(
        bufio.NewReader(bytes.NewReader(aBytes)),
        bufio.NewReader(bytes.NewReader(bBytes)),
        &diff,
        true,
    )
    if err != nil {
        return err
    }

    // Forward：以 A 为 Base，应用同一个 Diff，得到 B。
    graphB, readRows, err := sst.SstDiffRead(
        sst.DefaultTriplexMode,
        bufio.NewReader(bytes.NewReader(aBytes)),
        bufio.NewReader(bytes.NewReader(diff.Bytes())),
        true,
        true,
    )
    if err != nil {
        return err
    }
    defer graphB.Stage().Close()

    // Reverse：以 B 为 Base，应用同一个 Diff，得到 A。
    graphA, _, err := sst.SstDiffRead(
        sst.DefaultTriplexMode,
        bufio.NewReader(bytes.NewReader(bBytes)),
        bufio.NewReader(bytes.NewReader(diff.Bytes())),
        false,
        false,
    )
    if err != nil {
        return err
    }
    defer graphA.Stage().Close()

    _, _ = writeRows, readRows
    return nil
}
```

返回的 `DiffTriple` 始终描述实际应用方向。正向的新增在反向读取时会显示为删除。`returnDiffTriples=false` 时返回的切片为 `nil`。

调用者拥有返回 NamedGraph 所属的 Stage，使用结束后必须关闭。读取失败时，Reader 会关闭构造到一半的 Stage，并且不返回 NamedGraph。

旧 `SstWriteDiff` 和 `SstReadDiff` 保留原有签名、历史行为和单向二进制格式。它们不是新 API 的别名。修正后的展示逻辑、Literal 处理和错误处理只属于新 API。`SstDiffRead` 在两个方向都要求带版本的 Envelope，旧单向文件返回 `ErrInvalidDiff`；读取它们应显式调用已弃用的 `SstReadDiff`。

### Envelope 布局

长度使用 Go 无符号二进制变长整数，SHA-256 使用原始 32 字节摘要。

```text
"SST-DIFF-1.0\x00"          固定 Magic 和版本
fromFingerprint            转为当前编码后的原始 SST 文件 SHA-256（32 字节）
toFingerprint              转为当前编码后的目标 SST 文件 SHA-256（32 字节）
forwardLength              uvarint
forwardPayload             forwardLength 字节：结构化 A → B Delta
reverseLength              uvarint
reversePayload             reverseLength 字节：结构化 B → A Delta
checksum                   前面所有 Envelope 字节的 SHA-256（32 字节）
```

两个方向的 Payload 都使用结构化 SST Delta。Literal 的 Same/Removed 指令遵循源文件中的原始顺序，包括普通 Literal 与 LiteralCollection 的分界。

Reader 依次检查 checksum、Payload 长度、尾随字节、输入文件指纹和回放结果指纹。Base 不匹配返回 `ErrDiffBaseMismatch`；Envelope 非法或回放结果不符返回 `ErrInvalidDiff`。

指纹对应输入文件的精确字节，而不是任意 RDF 等价序列化。
Base 指纹不匹配时立即拒绝，不再尝试旧编码转换。
Reader 先用完整索引解码并校验目标 SST 字节，再投影到请求的 TriplexMode。
新编码输入无需额外序列化。Checksum 只检测损坏，不提供身份认证。

正向和反向 Payload 分别生成，避免尝试反转旧的组合索引算法。代价是文件大小约等于两个单向 Payload 加 Envelope；生成和读取都会在内存中缓存输入。

### Collection 与 Blank Node 展示

展示数据由完整的 From/To 快照生成，然后再筛选变化：

- LiteralCollection 和仅被引用一次的 TermCollection 内联显示。
- 共享 TermCollection 保留显式 Blank Node 引用，并单独显示 Collection 内容。
- 引用计数包含未变化 Triple，以及嵌套 Collection 中重复出现的成员位置。
- 成员顺序、重复次数和 Literal 类型都必须保留。

普通本地 Blank Node 使用从稳定 IRI Subject 出发的唯一谓词路径对齐。共享 Blank Node 使用排序后的全部入站路径；嵌套普通 Blank Node 在父路径后追加下一层 Predicate IRI。

TermCollection 路径还包含成员下标。Writer 使用唯一语义路径作为 Blank Node Dictionary 的不交叉锚点，因此在中间插入一个 Blank Node 不会使后续不相关节点都变为 Modified。歧义、无锚点、路径超限或交叉的候选使用保守的位置回退。该算法不承诺解决一般匿名图同构问题。

展示行不是可执行 Patch。修改展示顺序、标签或 Collection 格式不能改变二进制 Payload。

### 校验范围

当前实现验证：

- Base 文件的精确 SHA-256 指纹；
- Envelope checksum；
- 两个 Payload 的长度及边界；
- 不允许尾随字节；
- Direction 与 Base 指纹必须匹配；
- 新版 Reader 在两个方向均拒绝 Legacy Payload；
- 非法 Directional Payload 必须返回错误并释放部分构造的 Stage。

---

### 旧单向 Payload 格式

#### 1. 总体结构

```text
Diff File
├── Header          Imported/Referenced NamedGraph 级变化
├── Dictionaries    所有 Graph 的 Node 级变化
│   ├── Current Graph
│   ├── Imported Graphs
│   └── Referenced Graphs
└── Content         Node 的 Triple 级变化
```

旧单向 Payload 没有 Magic Header，第一个字段就是 Imported Graph 删除数量。新版可逆文件把两个旧式方向 Payload 包装在前述 Envelope 内。

#### 2. Header：Graph 级变化

```text
importedRemovedCount (uvarint)
importedAddedCount   (uvarint)

for 每个合并后的 Imported Graph Entry:
  flag            (uvarint)  // 0=Same, 1=Removed, 2=Added
  [Same]
    span          (uvarint)  // 连续 Same Graph 数量
  [Removed 或 Added]
    graphIRI      (string)

referencedRemovedCount (uvarint)
referencedAddedCount   (uvarint)
for 每个合并后的 Referenced Graph Entry:
  编码同上
```

`Same, span=N` 表示 From 和 To Graph 列表中连续 N 个相同 Graph。例如：

```text
From referenced: [sso, rdf, rdfs, ns3]
To referenced:   [sso, rdf, ns3]

Same span=2  => sso, rdf
Removed     => rdfs
Same span=1  => ns3
```

Header 数量字段表示删除和新增 Graph 的数量，并非编码 Entry 总数；Same Span 必须结合 Base Graph 列表解析。

#### 3. Dictionary：Node 级变化

Dictionary 写入顺序固定为：

1. Current Graph；
2. Imported Graphs，按 Header 顺序；
3. Referenced Graphs，按 Header 顺序。

Current Graph Dictionary：

```text
iriDeleted        (uvarint)
iriAdded          (uvarint)
blankDeleted      (uvarint)
blankAdded        (uvarint)

for 每个 IRI Node Entry:
  flag            (uvarint)  // 0=Same, 1=Removed, 2=Added, 3=TripleModified
  [Same]
    span          (uvarint)
  [Removed 或 Added]
    fragment      (string)
    triplexDelta  (varint)
  [TripleModified]
    triplexDelta  (varint)

Blank Node Entry 使用相同 Flag；Removed/Added Blank Node 不写 fragment。
```

Imported/Referenced Graph Dictionary：

```text
deleted           (uvarint)
added             (uvarint)
for 每个 Node Entry:
  格式与 Current Graph 相同
```

| Flag | 类型 | 数据 | 含义 |
|---|---|---|---|
| 0 | Same | `span` | 连续未变化 Node |
| 1 | Removed | `fragment`, `triplexDelta` | 只存在于 From |
| 2 | Added | `fragment`, `triplexDelta` | 只存在于 To |
| 3 | TripleModified | `triplexDelta` | Node 存在，但 Triple 数变化 |

`computeDiffNodeCount` 不是简单的 `deleted + added`，而是合并排序后的 Entry 总数：Same + TripleModified + Removed + Added。

#### 4. Content：Triple 级变化

每个 Combined Node 按顺序写入：

```text
[identicalContentSpan > 0]
  identicalSpanEncoded = span << 1

// 非 Literal Triple Header
removedShifted = (removedCount << 1) | 0b01
added          = addedCount

// 仅当 removed+added > 0
Same:     count << 2
Removed:  (predIndex << 2) | 0b01, objIndex
Added:    (predIndex << 2) | 0b10, objIndex

// Literal Triple Header
literalRemovedShifted = (removedCount << 1) | 0b01
literalAdded          = addedCount

// 仅当 removed+added > 0
Same:     count << 2
Removed:  (predIndex << 2) | 0b01, kind, value
Added:    (predIndex << 2) | 0b10, kind, value
```

核心位编码常量：

```go
const (
    diffIdenticalOrModifiedOffset = 1
    diffModifiedFlag              = 0b01
    diffSameRemovedOrAddedOffset  = 2
)
```

低两位含义：

| 低两位 | 含义 | 后续数据 |
|---|---|---|
| `0b00` | Same | `count = value >> 2` |
| `0b01` | Removed | `pred = value >> 2`，然后是 `obj` 或 `kind+value` |
| `0b10` | Added | `pred = value >> 2`，然后是 `obj` 或 `kind+value` |

Reader 读到 `value & diffModifiedFlag == 0` 时将其解释为 Identical Span：

```go
identicalNodeCount = (value >> diffIdenticalOrModifiedOffset) + 1
```

这里的 `+1` 用来补偿 `readCountDeltaNodeNodes` 中 `> 1` 的递减逻辑，最终处理的 Entry 数仍等于 `span`。

当 `removed == 0 && added == 0` 时，新 Writer 只写 `(0 << 1) | 1` 和 `added=0`，不再写 Same Triple Count；Reader 直接从 Base 读取未变化内容。旧 Writer 保留历史 Literal 区段行为，不接收该修复。

#### 5. Combined Node Index

Content 中的 `predIndex`、`objIndex` 都使用 Combined Node Index，而不是某个 Graph 内的局部索引。

Combined Node 列表按 Dictionary 合并遍历顺序建立：Current Graph IRI Nodes、Current Graph Blank Nodes、Imported Graph Dictionaries、Referenced Graph Dictionaries。Removed/Added Node 位于其排序合并位置，不按状态集中到末尾。

示例：

| Combined Index | Graph | Fragment | Entry 类型 |
|---|---|---|---|
| 0 | current | `` | Same |
| 1 | current | `caaad355-...` | TripleModified |
| 2 | imported | `f07d725b-...` | Same |
| 3 | referenced | `PartSpecification` | Same |
| 4 | referenced | `type` | Same |
| 5 | referenced | `comment` | Removed |
| 6 | referenced | `1dfd12ca-...` | Same |

因此 `pred=5` 对应 `rdfs:comment`。

#### 6. Writer 与 Reader 的交互

Writer：

1. 建立 From/To Node Index Translation；
2. 比较 Imported/Referenced Graph Header；
3. 比较每个 Graph 的 Node Dictionary；
4. 逐个 Combined Node 比较 Triple 和 Literal Content。

Reader：

1. `readCountDeltaNodeNodes` 读取非 Literal 区段及 Identical Span；
2. `readCountDeltaNodeLiterals` 读取 Literal 区段及 Identical Span；
3. 通过 Combined Node Index 查找 Predicate 和 Object。

#### 7. 调试要点

- 如果 `readCountDeltaNodeLiterals` 出现 `unrecognized diff entry`，首先检查 Writer 与 Reader 对 `removed+added == 0` 时 Same Count 的处理是否一致。
- 解析 Dictionary 时必须使用完整 Combined Node 数，不能用 `deleted + added` 替代。
- Predicate Index 错误时，检查 Reader 构建 Combined Node Map 的顺序是否与 Writer 一致。
- `TestParseDiffBinaryFormat` 可用于检查原始 Payload 的 Combined Node Map。

---

### 测试目录

#### 基础快照和参数校验

- `sstdiff_basic_test.go`
  - 相同空 NamedGraph；
  - 空图到非空图、非空图到空图；
  - IRI Node 和 Triple 的创建、删除、修改；
  - 缺失参数和 NamedGraph IRI 不匹配。

#### 方向与恢复

- `sstdiff_direction_test.go`
  - 正向与反向恢复；
  - 恢复被删除 Node；
  - 全部支持的 TriplexMode；
  - 展示数据生成不影响 Payload；
  - 修改 Node 时保留未变化 Literal。

#### Literal

- `sstdiff_literal_test.go`
  - SST 二进制格式支持的全部 Literal 类型；
  - 语言标签、时间、带符号与无符号数值；
  - LiteralCollection 数据类型变化。
- `sstdiff_composite_test.go`
  - LiteralCollection 与其他 Graph 结构同时变化。

#### 普通 Blank Node

- `sstdiff_blank_node_test.go`
  - 稳定 IRI Root 锚点；
  - 插入节点后不移动后续身份；
  - 共享、嵌套、有根环和无根环；
  - Payload 大小不随未变化锚定节点线性增长。
- `sstdiff_blank_node_edge_test.go`
  - 独立节点与共享节点之间的转换；
  - 同路径歧义；
  - 交叉候选与最长递增子序列；
  - 路径深度和路径数量上限回退。

#### TermCollection

- `sstdiff_collection_test.go`
  - 成员顺序和重复成员；
  - 二进制恢复；
  - 共享与非共享展示；
  - 插入 Collection 后不移动后续身份；
  - 相同但独立的 Collection 出现次数；
  - 纯 Literal TermCollection；
  - 共享转换、嵌套结构和同 Predicate 多 Collection；
  - Payload 大小不随未变化 Collection 线性增长。

#### 文件格式和非法输入

- `sstdiff_format_validation_test.go`
  - 在重新计算合法 Envelope checksum 后，仍拒绝非法 Directional Payload。
- `sstdiff_direction_test.go`
  - Base 指纹错误、checksum 损坏、截断和不支持的版本。
- `sstdiff_legacy_compatibility_test.go`
  - 固定旧格式输出行为；
  - 新版 Reader 拒绝旧单向 Payload。

#### 综合与集成

- `sstdiff_composite_test.go`
  - 同一个双向变化中组合 IRI Node、普通与嵌套 Blank Node、TermCollection、LiteralCollection 和 import；
  - 独立的 import 与引用 Graph 变化。
- `namedgraphdiff_example_test.go`
  - 历史 `NamedGraph.Diff` 入口的 Repository Commit 示例。

#### 每个测试的输入和期望输出

下面的表格是新版可逆 API 每个测试的审查规格。为了可读性，输入使用语义表示，而不粘贴不可读的 SST 二进制字节：`I(X)` 表示 IRI Node `:X`，`B(X)` 仅在说明中给 Blank Node 起一个临时名字，`C[...]` 表示 TermCollection，`LC[...]` 表示 LiteralCollection。与断言无关的自动类型 Triple 和 Ontology 元数据予以省略。

`RT(A, B)` 表示公共的精确双向断言：从 A、B 写出 D 必须成功；把 D 正向应用于 A 的精确字节，结果必须逐字节等于 B；把 D 反向应用于 B 的精确字节，结果必须逐字节等于 A；返回的 `DiffTriple` 必须等于按实际应用方向重新生成的展示行。

##### 基础、方向和非法输入

| 测试 | 输入 A → B／操作 | 期望输出 |
|---|---|---|
| `TestSstDiffBasicSnapshotMatrix` | 四组：空图 → 空图；空图 → `I(A){label="one"}`；前一组的反向；`I(A){label="one"}` → `I(A){label="two", contains=I(B)}` | 四组全部满足 `RT(A, B)`。 |
| `TestSstDiffWriteValidatesArgumentsAndGraphIRI` | From Reader、To Reader、Writer 或读取 Base 分别缺失；两个空快照使用不同 NamedGraph IRI | 所有调用都失败；缺少读取 Base 时还必须返回 `graph=nil`、`rows=nil`。 |
| `TestReversibleDiffDisplayDoesNotChangeFile` | `label="before"` → `"after"`；以及 `C[A,B]` → `C[B,A]`。每组分别关闭和开启展示行 | 关闭时 `rows=nil`，开启时 rows 非空；两次生成的 D 必须逐字节相同。 |
| `TestReversibleDiffRestoresDeletedNode` | 分别使用 URN 和 URL 图 IRI。A 有 `Deleted{label="original", comment=42, contains=Member}` 和 `Member`；B 仅有 `Member` | 满足 `RT(A, B)`；反向恢复 `Deleted` 及其三条 Subject Triple。 |
| `TestReversibleDiffRestoresDeletedBlankNode` | A 有 `Owner → Blank{type=Person, label="original", comment=42, contains=Member}`；B 保留 Owner、Member，但删除该 Blank Node | 正向精确返回 Owner 边和 Blank 的全部 4 条 Subject Triple，共 5 条删除；反向返回对应 5 条新增，并逐字节恢复 A。 |
| `TestReversibleDiffRejectsWrongBaseAndCorruption` | D 对应 `C[A,B]` → `C[B,A]`；把 B 错当正向 Base；随后分别使用翻转一个 bit 的 D、截为 20 字节的 D 和版本 `SST-DIFF-99.0` | Base 错误返回 `ErrDiffBaseMismatch`；三种非法文件返回 `ErrInvalidDiff`；全部返回 `graph=nil`。 |
| `TestReversibleDiffKeepsUnchangedLiteralsOnModifiedNode` | A：`Owner{label="unchanged", contains=A}`；B：`Owner{label="unchanged", contains=B}` | 满足 `RT(A, B)`，且未变化 label 在两个方向的结果中都保留。 |
| `TestReversibleDiffAllTriplexModes` | `C[A,B]` → `C[B,A]`，分别在 `DefaultTriplexMode`、`SubjectObjectTriplexMode`、`SubjectTriplexMode` 下正反应用 | 六次应用都无错误且 `rows=nil`；正向成员为 `[B,A]`，反向为 `[A,B]`。 |
| `TestSstDiffReadRejectsInvalidDirectionalPayload` | 空 A → 含 `I(Added)` 的 B；把 Forward Payload 全部改为 `0x80`，再重新计算合法 Envelope checksum | 读取仍然失败，返回 `graph=nil`、`rows=nil`，证明 Payload 校验不依赖 checksum 失败。 |

##### Literal

| 测试 | 输入 A → B | 期望输出 |
|---|---|---|
| `TestReversibleDiffLiteralTypes` | `I(Value).comment` 的 15 个子测试：Byte `-1→2`；Short `-123→234`；Int `-12345→23456`；Long `-12345678901→23456789012`；UnsignedByte `1→250`；UnsignedShort `1→60000`；UnsignedInt `1→4000000000`；UnsignedLong `1→10000000000`；Float `1.25→2.5`；Double `1.25→2.5`；Boolean `false→true`；LangString `"same"@en → "same"@de`；DateTime 2026 年 1 月 → 2 月；DateTimeStamp 2026 年 1 月 → 2 月；LiteralCollection 元素类型 `Byte(1) → Integer(1)` | 每种类型都满足 `RT(A, B)`，并保留精确 Literal 类型。 |

##### 普通 Blank Node

| 测试 | 输入 A → B | 期望输出 |
|---|---|---|
| `TestDiffOrdinaryBlankInsertionDoesNotChangeExistingOwners` | A 有八条 `Owner000..007 → B(label=owner name)` 路径；B 新增 `Before → B(label="Before")` | 展示行全是新增，且没有任何现有 `:Owner...` Subject；同时满足 `RT(A, B)`。 |
| `TestDiffOrdinaryBlankMiddleInsertionPreservesNeighbors` | A 有 `OwnerA → Blank("A")` 和 `OwnerC → Blank("C")`；B 在中间插入 `OwnerB → Blank("B")` | 正向精确返回 OwnerB 和 `_:c1` 的 4 条新增，反向返回对应的 4 条删除；OwnerA、OwnerC 不产生变化行，两个方向都恢复精确字节。 |
| `TestDiffOrdinaryBlankInsertionPayloadDoesNotScale` | 分别构造含 2 个和 40 个独立锚定 Owner 的 A(N)，B(N) 只新增 `Before -> Blank` | Writer/Reader rows 均为 `nil`；同一个 D 正向逐字节恢复 B(N)、反向逐字节恢复 A(N)；`abs(size(D40)-size(D2)) <= 16` 字节。当前观测为 249、257 字节，差值 8。 |
| `TestDiffSharedAndNestedOrdinaryBlankNodes` | Owner1、Owner2 共享外层 Blank Node；外层包含内层 Blank Node；内层 label `before → after` | 满足 `RT(A, B)`，两个入站路径及嵌套关系均保留。 |
| `TestDiffOrdinaryBlankCyclesTerminate` | 两个 Blank Node 相互 `contains`，第二个 label `before → after`；分别测试存在和不存在 `Owner → first` Root | 有 Root 时满足 `RT(A, B)`；无 Root 时，正反结果都恰有 2 个 Blank Node、2 条 `contains`，label 分别为 `after`、`before`。 |
| `TestSstDiffOrdinaryBlankSharingTransition` | A：Owner1、Owner2 分别引用两个独立但均标记 `same` 的 Blank Node；B：两者引用同一个共享 Blank Node | 满足 `RT(A, B)`，反向能够重新拆成两个节点。 |
| `TestSstDiffAmbiguousOrdinaryBlankSiblings` | 一个 Owner 通过同一 Predicate 引用 Blank 兄弟节点，label 从 `[A,B]` 变成 `[A,C,D]` | 正向 label 多重集为 `{A,C,D}`，反向为 `{A,B}`。 |
| `TestSstDiffCrossingBlankAnchors` | A 按 A、B 顺序创建 Blank Node；B 按 B、A 顺序创建，并把 label 改为 `B!`、`A!`；稳定 Owner 仍指向对应节点 | 即使 Dictionary 顺序交叉，也满足 `RT(A, B)`。 |
| `TestSstDiffBlankPathDepthLimit` | 由 71 个 Blank Node 组成的有根链，末端 label `before → after` | 两个方向都成功；结果有 71 个 Blank Node，且只有方向对应的末端 label（正向 `after`、反向 `before`）。 |
| `TestSstDiffBlankPathCountLimit` | 270 个 IRI Owner 引用同一共享 Blank Node，其 label `before → after` | 两个方向都成功；结果恰有 1 个 Blank Node 和方向对应的 label。 |

##### TermCollection

| 测试 | 输入 A → B | 期望输出 |
|---|---|---|
| `TestDiffCollectionDisplayPreservesSequence` | 子测试 `C[A,B] → C[B,A]` 和 `C[A,A,B] → C[A,B,B]` | 展开后恰有两行：删除原内联序列、新增目标内联序列；顺序和重复成员均保留。 |
| `TestDiffCollectionBinaryRoundTrip` | `Owner.contains=C[A,A,B] → C[B,A,B]` | Writer 和正向 Reader 返回删除 `C[A,A,B]`、新增 `C[B,A,B]`；反向 Reader 返回相反两行。两个方向恢复后的文件都与目标精确字节相同。 |
| `TestDiffSharedCollectionRemainsExplicit` | Owner 和 Other 共享 `C[A,B] → C[B,A]` | 2 条引用行和 2 条 `<TermCollection>` 内容行；两个引用使用相同 Blank 标签；内容精确为 `( :A :B )`、`( :B :A )`。 |
| `TestDiffCollectionInsertionDoesNotChangeExistingOwners` | 三个未变化 Owner 各有独立 `C[A,B]`；B 新增 `Before.contains=C[B,A]` | 恰有 2 条展示行，都是新增且 Subject 都是 `:Before`；现有 Owner 不得被报告为变化。 |
| `TestDiffIdenticalUnsharedCollectionsRetainOccurrenceCount` | 一个 Owner 的两个独立 `C[A]` 实例 → 一个实例 | 恰有一条删除：`:Owner lci:contains ( :A )`。 |
| `TestDiffLiteralOnlyTermCollectionDisplay` | `C["A","B"] → C["B","A"]` | 恰有两条内联 Collection 行，Predicate 均不是 `<TermCollection>`。 |
| `TestDiffUnanchoredBlankOwnerInlinesCollection` | 一个无锚点普通 Blank Owner 包含非共享 `C[A,B] → C[B,A]` | 两侧临时 Owner 共返回 4 行；每个 Collection 只内联出现一次，不产生 `<TermCollection>` 行。Owner 标签符合 `_:cN`，且两侧不同。 |
| `TestDiffSharedOuterCollectionInlinesNestedCollection` | Owner、Other 共享外层 Collection，其中仅使用一次的内层 Collection 从 `C[A,B] → C[B,A]` | 精确返回 2 条共享引用行和 2 条外层 `<TermCollection>` 行，内层序列只在其中内联，不产生独立内层内容行。 |
| `TestDiffCollectionInsertionPayloadDoesNotScaleWithUnchangedOwners` | 8 个 Owner 时插入 `Before.contains=C[B,A]` 用于双向恢复；再比较 2 个与 40 个 Owner 的大小 | 8 个 Owner 时满足 `RT(A, B)`；`size(D40)-size(D2) <= 16` 字节。 |
| `TestReversibleDiffCollections` | shared=false/true 下分别测试 `C[A,A,B] → C[B,A,B]` 和 A → A；另测独立 `C[A,B]` → 被 Owner、Other 共享 | 所有情况都满足 `RT(A, B)`，顺序、重复成员及共享关系均保留。 |
| `TestReversibleDiffNestedAndLiteralCollections` | 外层 `C[A, inner, A]`；inner 从 `C[A,"repeated","repeated",1]` 变为末项 2；`LC[1,1,1] → LC[1,2,1]` | 满足 `RT(A, B)`，嵌套顺序、重复字符串和 LiteralCollection 位置均保留。 |
| `TestReversibleDiffMultipleCollectionsAtSameProperty` | Owner 在同一 Predicate 下有 `C[A,B]`，另一个 Collection 从 `C[B,A] → C[B,B]` | 正向 Collection 多重集为 `{AB,BB}`，反向为 `{AB,BA}`。 |

##### 综合与兼容性

| 测试 | 输入 A → B／操作 | 期望输出 |
|---|---|---|
| `TestSstDiffCompositeNamedGraph` | 一次变化组合：Collection `[First, Blank, Second] → [Second, Blank, First]`；嵌套 Blank label `before → after`；`LC[1,1,3] → LC[1,2,3]`；Direct Import 从 0 个变 1 个 | 二进制应用恢复目标／源值及 Direct Import 数量。返回行包含 Collection、LiteralCollection、嵌套边和 label 变化，不包含 Direct Import 行。 |
| `TestReversibleDiffImportAndReferenceChanges` | A 只有 Owner；B 新增一个 imported NamedGraph，并新增 `Owner.comment="additional reference"` | 满足 `RT(A, B)`。 |
| `TestDeprecatedDiffPreservesCollectionDisplay` | `C[A,B] → C[B,A]`，分别用旧 API 和新 API 写出 | 旧展示保持冻结的历史三行；新展示为删除 `( :A :B )`、新增 `( :B :A )`；旧文件无 Magic，新文件以 `SST-DIFF-1.0` 开头；旧 Reader 正向结果逐字节等于 B。 |
| `TestCurrentReaderRejectsLegacyDiff` | `C[A,B] → C[B,A]` 的旧单向 D | 新 Reader 在两个方向均返回 `ErrInvalidDiff`、`graph=nil` 和 `rows=nil`。 |

### 冻结的旧测试

以下文件只用于检测旧 `SstWriteDiff`、`SstReadDiff` 或原始单向 Payload 的意外行为变化，等旧实现删除时应一起删除：

- `sstwriterdiff_test.go`
- `sstwritediffIRINodes_test.go`
- `sstwritediffBlankNodes_test.go`
- `sstwritedifflLiteralNodes_test.go`
- `sstwritediffByRdfRead_test.go`
- `sst/sstreaddiff_test.go`
- `parse_diff_test.go`
- `sstdiff_legacy_compatibility_test.go`

不要在这些文件中增加新功能测试。新测试应加入前面的新版 API 分类文件。

---

### Turtle fixtures and returned DiffTriples / Turtle 输入与返回的 DiffTriple

This appendix presents the current tests in the form used during review: A and
B are readable Turtle snapshots, and the expected forward
`returnDiffTriples` is a patch. / 本附录用便于审查的形式展示当前测试：A、B 使用
Turtle，Forward `returnDiffTriples` 使用 Patch 表示。

Common prefixes / 公共前缀：

```turtle
@prefix :    <urn:sst-diff-example#> .
@prefix lci: <http://ontology.semanticstep.net/lci#> .
@prefix rdf: <http://www.w3.org/1999/02/22-rdf-syntax-ns#> .
@prefix rdfs:<http://www.w3.org/2000/01/rdf-schema#> .
@prefix xsd: <http://www.w3.org/2001/XMLSchema#> .
```

The examples omit the unchanged NamedGraph ontology Triple. `+` means
`TripleAdded`, `-` means `TripleRemoved`, and `=` means `TripleEqual`. Every
returned row below was captured from the current implementation; generated
labels such as `_:c0` are the actual returned values. Names such as `_:list`
and `_:inner` occur only in the input Turtle to make its structure readable.
They are not claimed as returned labels. `nil` is written only when the actual
returned slice is nil. / 示例省略未变化的 NamedGraph Ontology Triple。`+`、`-`、
`=` 分别对应 Added、Removed、Equal。下文的每条返回行都取自当前实现的实际输出；
`_:c0` 等自动标签就是实际返回值。`_:list`、`_:inner` 等名称只用于让输入 Turtle
结构更易读，不代表返回标签。只有实际返回切片为 nil 时才写 `nil`。

Rows are shown after expanding display compression: an actual `DiffTriple` may
leave `Sub` or `Pred` empty to mean “same as the preceding row.” / 为便于阅读，
下文展示的是展开后的行；实际 `DiffTriple` 可能把与上一行相同的 `Sub` 或 `Pred`
留空。

#### `sstdiff_basic_test.go`

`TestSstDiffBasicSnapshotMatrix` is a table-driven parent test with four
independent `t.Run` subtests. / 这是一个表驱动父测试，包含以下四个独立子测试。

<details><summary><code>TestSstDiffBasicSnapshotMatrix/empty to empty</code></summary>

**A:** empty NamedGraph / 空 NamedGraph  
**B:** empty NamedGraph / 空 NamedGraph

```text
Forward returnDiffTriples: nil
Reverse returnDiffTriples: nil
```

</details>

<details><summary><code>TestSstDiffBasicSnapshotMatrix/empty to populated</code></summary>

**A:** empty NamedGraph / 空 NamedGraph

**B:**

```turtle
:A a lci:Person ;
    rdfs:label "one" .
```

```text
Forward returnDiffTriples:
  + :A rdf:type lci:Person
  + :A rdfs:label "one"

Reverse returnDiffTriples:
  - :A rdf:type lci:Person
  - :A rdfs:label "one"
```

</details>

<details><summary><code>TestSstDiffBasicSnapshotMatrix/populated to empty</code></summary>

**A:**

```turtle
:A a lci:Person ;
    rdfs:label "one" .
```

**B:** empty NamedGraph / 空 NamedGraph

```text
Forward returnDiffTriples:
  - :A rdf:type lci:Person
  - :A rdfs:label "one"

Reverse returnDiffTriples:
  + :A rdf:type lci:Person
  + :A rdfs:label "one"
```

</details>

<details><summary><code>TestSstDiffBasicSnapshotMatrix/add node and modify triples</code></summary>

**A:**

```turtle
:A a lci:Person ;
    rdfs:label "one" .
```

**B:**

```turtle
:A a lci:Person ;
    rdfs:label "two" ;
    lci:contains :B .

:B a lci:Person .
```

```text
Forward returnDiffTriples:
  + :A lci:contains :B
  - :A rdfs:label "one"
  + :A rdfs:label "two"
  + :B rdf:type lci:Person

Reverse returnDiffTriples:
  - :A lci:contains :B
  - :A rdfs:label "two"
  + :A rdfs:label "one"
  - :B rdf:type lci:Person
```

</details>

`TestSstDiffWriteValidatesArgumentsAndGraphIRI` contains five independent
failure scenarios. / 包含五个独立失败场景。

| Scenario / 场景 | A | B or Diff | Expected / 期望 |
|---|---|---|---|
| `missing from` | `nil` | empty NamedGraph | error; no rows |
| `missing to` | empty NamedGraph | `nil` | error; no rows |
| `missing writer` | empty NamedGraph | empty NamedGraph | error; no rows |
| `different graph IRI` | empty `<urn:...fba4>` | empty `<urn:...44fd>` | error; no envelope |
| `missing read base` | `nil` | empty Diff Reader | error; `graph=nil`; `rows=nil` |

#### `sstdiff_direction_test.go` and format validation

<details><summary><code>TestReversibleDiffDisplayDoesNotChangeFile/without Collections</code></summary>

**A:**
```turtle
:owner rdfs:label "before" .
```

**B:**
```turtle
:owner rdfs:label "after" .
```

```text
returnDiffTriples=false: nil
returnDiffTriples=true:
  - :owner rdfs:label "before"
  + :owner rdfs:label "after"
For the same A and B, `SstDiffWrite(..., false)` and
`SstDiffWrite(..., true)` must write exactly the same D bytes. Only the returned
rows differ: the first call returns `nil`, while the second returns the rows
shown above. / 对同一组 A、B，两种 `returnDiffTriples` 参数生成的 D 必须逐字节相同；
区别只在返回的 rows。
```

</details>

<details><summary><code>TestReversibleDiffDisplayDoesNotChangeFile/with Collections</code></summary>

**A:**
```turtle
:Owner lci:contains ( :A :B ) .
```

**B:**
```turtle
:Owner lci:contains ( :B :A ) .
```

```text
returnDiffTriples=false: nil
returnDiffTriples=true:
  - :Owner lci:contains ( :A :B )
  + :Owner lci:contains ( :B :A )
For the same A and B, `SstDiffWrite(..., false)` and
`SstDiffWrite(..., true)` must write exactly the same D bytes. Only the returned
rows differ: the first call returns `nil`, while the second returns the rows
shown above. / 对同一组 A、B，两种 `returnDiffTriples` 参数生成的 D 必须逐字节相同；
区别只在返回的 rows。
```

</details>

<details><summary><code>TestReversibleDiffRestoresDeletedNode</code></summary>

The same A/B pair runs twice, once with a URN NamedGraph IRI and once with
`https://example.org/diff`. / 同一组 A/B 分别使用 URN 和 URL NamedGraph IRI。

**A:**

```turtle
# A
:Deleted a lci:Person ;
    rdfs:label "original" ;
    rdfs:comment 42 ;
    lci:contains :Member .

:Member a lci:Person .
```

**B:**

```turtle
# B
:Member a lci:Person .
```

```text
Forward returned DiffTriples for both IRI variants:
  - :Deleted lci:contains :Member
  - :Deleted rdf:type lci:Person
  - :Deleted rdfs:comment 42
  - :Deleted rdfs:label "original"

Reverse returned DiffTriples for both IRI variants:
  + :Deleted lci:contains :Member
  + :Deleted rdf:type lci:Person
  + :Deleted rdfs:comment 42
  + :Deleted rdfs:label "original"
```

</details>

<details><summary><code>TestReversibleDiffRestoresDeletedBlankNode</code></summary>

**A:**

```turtle
:Owner a lci:Organization ;
    lci:contains _:deleted .

_:deleted a lci:Person ;
    lci:contains :Member ;
    rdfs:comment 42 ;
    rdfs:label "original" .

:Member a lci:Person .
```

**B:**

```turtle
:Owner a lci:Organization .
:Member a lci:Person .
```

```text
Forward returned DiffTriples:
  - :Owner lci:contains _:c0
  - _:c0 lci:contains :Member
  - _:c0 rdf:type lci:Person
  - _:c0 rdfs:comment 42
  - _:c0 rdfs:label "original"

Reverse returns the same five rows with '+' and reconstructs A byte-for-byte.
反向把同样五行标为新增，并逐字节恢复 A。
```

</details>

<details><summary><code>TestReversibleDiffRejectsWrongBaseAndCorruption</code></summary>

**A:**

```turtle
# A
:Owner lci:contains ( :A :B ) .
```

**B:**

```turtle
# B
:Owner lci:contains ( :B :A ) .
```

| Operation / 操作 | Expected / 期望 |
|---|---|
| Apply forward with B instead of A | `ErrDiffBaseMismatch`, `graph=nil`, `rows=nil` |
| Flip one bit in D | `ErrInvalidDiff`, `graph=nil`, `rows=nil` |
| Truncate D to 20 bytes | `ErrInvalidDiff`, `graph=nil`, `rows=nil` |
| Use magic `SST-DIFF-99.0` | `ErrInvalidDiff`, `graph=nil`, `rows=nil` |

</details>

<details><summary><code>TestReversibleDiffKeepsUnchangedLiteralsOnModifiedNode</code></summary>

**A:**

```turtle
# A
:Owner a lci:Organization ;
    rdfs:label "unchanged" ;
    lci:contains :A .

:A a lci:Person .
```

**B:**

```turtle
# B
:Owner a lci:Organization ;
    rdfs:label "unchanged" ;
    lci:contains :B .

:B a lci:Person .
```

```text
Forward returned DiffTriples:
- :Owner lci:contains :A
+ :Owner lci:contains :B

Reverse returned DiffTriples:
- :Owner lci:contains :B
+ :Owner lci:contains :A

The unchanged label is absent from the change rows and remains in the result.
```

</details>

<details><summary><code>TestReversibleDiffAllTriplexModes</code></summary>

**A:**

```turtle
# A
:Owner lci:contains ( :A :B ) .
```

**B:**

```turtle
# B
:Owner lci:contains ( :B :A ) .
```

| Mode | Forward output | Reverse output | `returnDiffTriples` |
|---|---|---|---|
| `DefaultTriplexMode` | `( :B :A )` | `( :A :B )` | `nil` |
| `SubjectObjectTriplexMode` | `( :B :A )` | `( :A :B )` | `nil` |
| `SubjectTriplexMode` | `( :B :A )` | `( :A :B )` | `nil` |

</details>

<details><summary><code>TestSstDiffReadRejectsInvalidDirectionalPayload</code></summary>

**A:**

```turtle
# A: empty
```

**B:**

```turtle
# B
:Added a lci:Person .
```

```text
Forward Payload bytes are replaced by 0x80 and checksum is recomputed.
Result: error, graph=nil, returnDiffTriples=nil.
```

</details>

#### `sstdiff_literal_test.go`

`TestReversibleDiffLiteralTypes` has 15 independent `t.Run` subtests. Each row
below is one subtest, using this Turtle template. / 包含 15 个独立子测试，下表每行
对应一个子测试，使用以下 Turtle 模板。

**A:**

```turtle
# A
:Value a lci:Person ;
    rdfs:comment OLD_VALUE .
```

**B:**

```turtle
# B
:Value a lci:Person ;
    rdfs:comment NEW_VALUE .
```

| Subtest | `OLD_VALUE` in A | `NEW_VALUE` in B | Forward `returnDiffTriples` |
|---|---|---|---|
| `byte` | `"-1"^^xsd:byte` | `"2"^^xsd:byte` | `- -1`; `+ 2` |
| `short` | `"-123"^^xsd:short` | `"234"^^xsd:short` | `- -123`; `+ 234` |
| `int` | `"-12345"^^xsd:int` | `"23456"^^xsd:int` | `- -12345`; `+ 23456` |
| `long` | `"-12345678901"^^xsd:long` | `"23456789012"^^xsd:long` | `- -12345678901`; `+ 23456789012` |
| `unsignedByte` | `"1"^^xsd:unsignedByte` | `"250"^^xsd:unsignedByte` | `- 1`; `+ 250` |
| `unsignedShort` | `"1"^^xsd:unsignedShort` | `"60000"^^xsd:unsignedShort` | `- 1`; `+ 60000` |
| `unsignedInt` | `"1"^^xsd:unsignedInt` | `"4000000000"^^xsd:unsignedInt` | `- 1`; `+ 4000000000` |
| `unsignedLong` | `"1"^^xsd:unsignedLong` | `"10000000000"^^xsd:unsignedLong` | `- 1`; `+ 10000000000` |
| `float` | `"1.25"^^xsd:float` | `"2.5"^^xsd:float` | `- 1.25`; `+ 2.5` |
| `double` | `"1.25"^^xsd:double` | `"2.5"^^xsd:double` | `- 1.25`; `+ 2.50` |
| `boolean` | `false` | `true` | `- false`; `+ true` |
| `language` | `"same"@en` | `"same"@de` | `- "same"@en`; `+ "same"@de` |
| `dateTime` | `"2026-01-01T00:00:00"^^xsd:dateTime` | `"2026-02-01T00:00:00"^^xsd:dateTime` | `- "2026-01-01T00:00:00"^^xsd:dateTime`; `+ "2026-02-01T00:00:00"^^xsd:dateTime` |
| `dateTimeStamp` | `"2026-01-01T00:00:00Z"^^xsd:dateTimeStamp` | `"2026-02-01T00:00:00Z"^^xsd:dateTimeStamp` | `- "2026-01-01T00:00:00Z"^^xsd:dateTimeStamp`; `+ "2026-02-01T00:00:00Z"^^xsd:dateTimeStamp` |
| `collectionType` | `("1"^^xsd:byte)` | `("1"^^xsd:integer)` | `- ( 1 )`; `+ ( 1 )` |

Every returned row has `Sub=":Value"` and `Pred="rdfs:comment"`. The table
shows the exact current `Obj` strings. TypedString values include their datatype;
LiteralCollection members currently retain the compact lexical display. Reverse
returns the same strings with the flags swapped. / 表中是实际 `Obj` 字符串。
TypedString 会显示 datatype；LiteralCollection 成员目前保留紧凑词法展示；Reverse 对调 Flag。

#### `sstdiff_blank_node_test.go` and `sstdiff_blank_node_edge_test.go`

<details><summary><code>TestDiffOrdinaryBlankInsertionDoesNotChangeExistingOwners</code></summary>

**A:**

```turtle
# A: eight independent owner paths
:Owner000 lci:contains _:o000 .

_:o000 a lci:Person ;
    rdfs:label "Owner000" .
# ... Owner001 through Owner007 use the same pattern.
```

**B:**

```turtle
# B: the same eight owner paths plus Before
:Owner000 lci:contains _:o000 .

_:o000 a lci:Person ;
    rdfs:label "Owner000" .
# ... Owner001 through Owner007 use the same pattern.

:Before lci:contains _:before .

_:before a lci:Person ;
    rdfs:label "Before" .
```

```text
Forward returned DiffTriples:
  + :Before lci:contains _:c0
  + :Before rdf:type lci:Organization
  + _:c0 rdf:type lci:Person
  + _:c0 rdfs:label "Before"

Reverse returned DiffTriples:
  - :Before lci:contains _:c0
  - :Before rdf:type lci:Organization
  - _:c0 rdf:type lci:Person
  - _:c0 rdfs:label "Before"

No :OwnerNNN row is returned.
```

</details>

<details><summary><code>TestDiffOrdinaryBlankMiddleInsertionPreservesNeighbors</code></summary>

**A:**

```turtle
:OwnerA rdf:type lci:Organization .
:OwnerA lci:contains _:a .
_:a rdf:type lci:Person .
_:a rdfs:label "A" .

:OwnerC rdf:type lci:Organization .
:OwnerC lci:contains _:c .
_:c rdf:type lci:Person .
_:c rdfs:label "C" .
```

**B:**

```turtle
:OwnerA rdf:type lci:Organization .
:OwnerA lci:contains _:a2 .
_:a2 rdf:type lci:Person .
_:a2 rdfs:label "A" .

:OwnerB rdf:type lci:Organization .
:OwnerB lci:contains _:b2 .
_:b2 rdf:type lci:Person .
_:b2 rdfs:label "B" .

:OwnerC rdf:type lci:Organization .
:OwnerC lci:contains _:c2 .
_:c2 rdf:type lci:Person .
_:c2 rdfs:label "C" .
```

```text
Forward returned DiffTriples:
  + :OwnerB lci:contains _:c1
  + :OwnerB rdf:type lci:Organization
  + _:c1 rdf:type lci:Person
  + _:c1 rdfs:label "B"

Reverse returned DiffTriples:
  - :OwnerB lci:contains _:c1
  - :OwnerB rdf:type lci:Organization
  - _:c1 rdf:type lci:Person
  - _:c1 rdfs:label "B"

OwnerA and OwnerC are unchanged and absent from the returned rows. / OwnerA、
OwnerC 未发生变化，因此不会出现在返回行中。
```


</details>

<details><summary><code>TestDiffOrdinaryBlankInsertionPayloadDoesNotScale</code></summary>

**A:**

```turtle
# A(N): N independent paths, for N=2 and N=40
:Owner000 lci:contains _:o000 .

_:o000 a lci:Person ;
    rdfs:label "Owner000" .
# ... repeated through Owner(N-1)
```

**B:**

```turtle
# B(N): the same N owner paths plus Before
:Owner000 lci:contains _:o000 .

_:o000 a lci:Person ;
    rdfs:label "Owner000" .
# ... repeated through Owner(N-1)
:Before lci:contains _:before .

_:before a lci:Person ;
    rdfs:label "Before" .
```

```text
N=2:
  SstDiffWrite returnDiffTriples: nil
  Forward SstDiffRead rows: nil; serialized graph == exact B(2) bytes
  Reverse SstDiffRead rows: nil; serialized graph == exact A(2) bytes

N=40:
  SstDiffWrite returnDiffTriples: nil
  Forward SstDiffRead rows: nil; serialized graph == exact B(40) bytes
  Reverse SstDiffRead rows: nil; serialized graph == exact A(40) bytes

Current measured sizes / 当前实测：
  size(D2)  = 249 bytes
  size(D40) = 257 bytes
  delta     =   8 bytes

Stable assertion / 稳定断言：
  abs(size(D40) - size(D2)) <= 16 bytes
```

</details>

<details><summary><code>TestDiffSharedAndNestedOrdinaryBlankNodes</code></summary>

**A:**

```turtle
# A
:Owner1 lci:contains _:outer .

:Owner2 lci:contains _:outer .

_:outer lci:contains _:inner .

_:inner rdfs:label "before" .
```

**B:**

```turtle
# B
:Owner1 lci:contains _:outer .

:Owner2 lci:contains _:outer .

_:outer lci:contains _:inner .

_:inner rdfs:label "after" .
```

```text
Forward returned DiffTriples (expanded):
  = _:c0 lci:contains _:c1
  - _:c1 rdfs:label "before"
  + _:c1 rdfs:label "after"

Reverse returned DiffTriples (expanded):
  = _:c0 lci:contains _:c1
  - _:c1 rdfs:label "after"
  + _:c1 rdfs:label "before"

`_:c0` is the generated display label for the outer Blank Node; `_:c1` is the
generated display label for the inner Blank Node. The Go variable name `inner`
is not present in the SST file and is never returned. / `_:c0` 是外层 Blank Node
的展示标签，`_:c1` 是内层 Blank Node 的展示标签；Go 变量名 `inner` 不会写入
SST 文件，也不会出现在返回值中。
```

</details>

<details><summary><code>TestDiffOrdinaryBlankCyclesTerminate/rooted=false</code></summary>

**A:**
```turtle
_:a lci:contains _:b .

_:b lci:contains _:a ;
    rdfs:label "before" .
```

**B:**
```turtle
_:a lci:contains _:b .

_:b lci:contains _:a ;
    rdfs:label "after" .
```

```text
SstDiffWrite returnDiffTriples: nil
Forward SstDiffRead returnDiffTriples: nil
Reverse SstDiffRead returnDiffTriples: nil
Each result has 2 Blank Nodes and 2 contains edges.
```

</details>

<details><summary><code>TestDiffOrdinaryBlankCyclesTerminate/rooted=true</code></summary>

**A:**
```turtle
:Owner lci:contains _:a .

_:a lci:contains _:b .

_:b lci:contains _:a ;
    rdfs:label "before" .
```

**B:**
```turtle
:Owner lci:contains _:a .

_:a lci:contains _:b .

_:b lci:contains _:a ;
    rdfs:label "after" .
```

```text
Forward returned DiffTriples:
  = _:c0 lci:contains _:c1
  - _:c1 rdfs:label "before"
  + _:c1 rdfs:label "after"

Reverse returned DiffTriples:
  = _:c0 lci:contains _:c1
  - _:c1 rdfs:label "after"
  + _:c1 rdfs:label "before"

Exact bidirectional reconstruction is required.
```

</details>

<details><summary><code>TestSstDiffOrdinaryBlankSharingTransition</code></summary>

**A:**

```turtle
# A
:Owner1 lci:contains _:x1 .

:Owner2 lci:contains _:x2 .

_:x1 rdfs:label "same" .

_:x2 rdfs:label "same" .
```

**B:**

```turtle
# B
:Owner1 lci:contains _:x .

:Owner2 lci:contains _:x .

_:x rdfs:label "same" .
```

```text
Forward returned DiffTriples:
  - :Owner1 lci:contains _:c0
  + :Owner1 lci:contains _:c1
  - :Owner2 lci:contains _:c2
  + :Owner2 lci:contains _:c1
  - _:c0 rdf:type lci:Person
  - _:c0 rdfs:label "same"
  + _:c1 rdf:type lci:Person
  + _:c1 rdfs:label "same"
  - _:c2 rdf:type lci:Person
  - _:c2 rdfs:label "same"

Reverse returned DiffTriples:
  - :Owner1 lci:contains _:c1
  + :Owner1 lci:contains _:c0
  - :Owner2 lci:contains _:c1
  + :Owner2 lci:contains _:c2
  + _:c0 rdf:type lci:Person
  + _:c0 rdfs:label "same"
  - _:c1 rdf:type lci:Person
  - _:c1 rdfs:label "same"
  + _:c2 rdf:type lci:Person
  + _:c2 rdfs:label "same"
```

</details>

<details><summary><code>TestSstDiffAmbiguousOrdinaryBlankSiblings</code></summary>

**A:**

```turtle
# A
:Owner lci:contains _:a,
    _:b .

_:a rdfs:label "A" .

_:b rdfs:label "B" .
```

**B:**

```turtle
# B
:Owner lci:contains _:a,
    _:c,
    _:d .

_:a rdfs:label "A" .

_:c rdfs:label "C" .

_:d rdfs:label "D" .
```

```text
Forward returned DiffTriples:
  - :Owner lci:contains _:c0
  - :Owner lci:contains _:c1
  + :Owner lci:contains _:c2
  + :Owner lci:contains _:c3
  + :Owner lci:contains _:c4
  - _:c0 rdf:type lci:Person
  - _:c0 rdfs:label "A"
  - _:c1 rdf:type lci:Person
  - _:c1 rdfs:label "B"
  + _:c2 rdf:type lci:Person
  + _:c2 rdfs:label "C"
  + _:c3 rdf:type lci:Person
  + _:c3 rdfs:label "D"
  + _:c4 rdf:type lci:Person
  + _:c4 rdfs:label "A"

Reverse returned DiffTriples:
  - :Owner lci:contains _:c0
  - :Owner lci:contains _:c1
  - :Owner lci:contains _:c2
  + :Owner lci:contains _:c3
  + :Owner lci:contains _:c4
  - _:c0 rdf:type lci:Person
  - _:c0 rdfs:label "A"
  - _:c1 rdf:type lci:Person
  - _:c1 rdfs:label "C"
  - _:c2 rdf:type lci:Person
  - _:c2 rdfs:label "D"
  + _:c3 rdf:type lci:Person
  + _:c3 rdfs:label "A"
  + _:c4 rdf:type lci:Person
  + _:c4 rdfs:label "B"
```

</details>

<details><summary><code>TestSstDiffCrossingBlankAnchors</code></summary>

**A:**

```turtle
# A (created in A,B order)
:OwnerA lci:contains _:a .

_:a rdfs:label "A" .

:OwnerB lci:contains _:b .

_:b rdfs:label "B" .
```

**B:**

```turtle
# B (created in B,A order)
:OwnerA lci:contains _:a .

_:a rdfs:label "A!" .

:OwnerB lci:contains _:b .

_:b rdfs:label "B!" .
```

```text
Forward returned DiffTriples:
  = :OwnerA lci:contains _:c0
  = :OwnerB lci:contains _:c1
  - _:c0 rdfs:label "A"
  + _:c0 rdfs:label "A!"
  - _:c1 rdfs:label "B"
  + _:c1 rdfs:label "B!"

Reverse returned DiffTriples:
  = :OwnerA lci:contains _:c0
  = :OwnerB lci:contains _:c1
  - _:c0 rdfs:label "A!"
  + _:c0 rdfs:label "A"
  - _:c1 rdfs:label "B!"
  + _:c1 rdfs:label "B"

Exact A/B reconstruction is required despite crossing dictionary order.
```

</details>

<details><summary><code>TestSstDiffBlankPathDepthLimit</code></summary>

**A:**

```turtle
# A
:Owner lci:contains _:b0 .

_:b0 lci:contains _:b1 . # continues through _:b70
_:b70 rdfs:label "before" .
```

**B:**

```turtle
# B has the same chain and replaces "before" with "after".

:Owner lci:contains _:b0 .

_:b0 lci:contains _:b1 . # continues through _:b70
_:b70 rdfs:label "after" .
```

```text
SstDiffWrite returnDiffTriples: nil
Forward SstDiffRead returnDiffTriples: nil
Reverse SstDiffRead returnDiffTriples: nil
Reconstructed output contains 71 Blank Nodes.
```

</details>

<details><summary><code>TestSstDiffBlankPathCountLimit</code></summary>

**A:**

```turtle
# A: Owner000 through Owner269 all reference the same Blank Node.

:Owner000 lci:contains _:shared . # ... through :Owner269
_:shared rdfs:label "before" .
```

**B:**

```turtle
# B has the same 270 references and replaces "before" with "after".

:Owner000 lci:contains _:shared . # ... through :Owner269
_:shared rdfs:label "after" .
```

```text
SstDiffWrite returnDiffTriples: nil
Forward SstDiffRead returnDiffTriples: nil
Reverse SstDiffRead returnDiffTriples: nil
Reconstructed output contains exactly one shared Blank Node.
```

</details>

#### `sstdiff_collection_test.go`

<details><summary><code>TestDiffCollectionDisplayPreservesSequence/reorder</code></summary>

**A:**
```turtle
:Owner lci:contains ( :A :B ) .
```

**B:**
```turtle
:Owner lci:contains ( :B :A ) .
```

```text
- :Owner lci:contains ( :A :B )
+ :Owner lci:contains ( :B :A )
```

</details>

<details><summary><code>TestDiffCollectionDisplayPreservesSequence/duplicates</code></summary>

**A:**
```turtle
:Owner lci:contains ( :A :A :B ) .
```

**B:**
```turtle
:Owner lci:contains ( :A :B :B ) .
```

```text
- :Owner lci:contains ( :A :A :B )
+ :Owner lci:contains ( :A :B :B )
```

</details>

<details><summary><code>TestDiffCollectionBinaryRoundTrip</code></summary>

**A:**

```turtle
# A
:Owner lci:contains ( :A :A :B ) .
```

**B:**

```turtle
# B
:Owner lci:contains ( :B :A :B ) .
```

```text
SstDiffWrite and Forward SstDiffRead return:
  - :Owner lci:contains ( :A :A :B )
  + :Owner lci:contains ( :B :A :B )

Reverse SstDiffRead returns:
  - :Owner lci:contains ( :B :A :B )
  + :Owner lci:contains ( :A :A :B )

Forward reconstruction is byte-identical to B; reverse reconstruction is
byte-identical to A.
```

</details>

<details><summary><code>TestDiffSharedCollectionRemainsExplicit</code></summary>

**A:**

```turtle
# A
:Owner lci:contains _:list .

:Other lci:contains _:list .

_:list rdf:first :A ;
    rdf:rest _:tail .

_:tail rdf:first :B ;
    rdf:rest rdf:nil .
```

**B:**

```turtle
# B has the same two references and swaps :A/:B in rdf:first positions.

:Owner lci:contains _:list .

:Other lci:contains _:list .

_:list rdf:first :B ;
    rdf:rest _:tail .

_:tail rdf:first :A ;
    rdf:rest rdf:nil .
```

```text
Forward returned DiffTriples:
  = :Other lci:contains _:c0
  - _:c0 <TermCollection> ( :A :B )
  + _:c0 <TermCollection> ( :B :A )
  = :Owner lci:contains _:c0

Both equal reference rows use the actual generated label `_:c0`.
```

</details>

<details><summary><code>TestDiffCollectionInsertionDoesNotChangeExistingOwners</code></summary>

**A:**

```turtle
# A: Owner1, Owner2, and Owner3 each own an independent Collection.

:Owner1 lci:contains ( :A :B ) .

:Owner2 lci:contains ( :A :B ) .

:Owner3 lci:contains ( :A :B ) .
```

**B:**

```turtle
# B
:Owner1 lci:contains ( :A :B ) .

:Owner2 lci:contains ( :A :B ) .

:Owner3 lci:contains ( :A :B ) .

:Before lci:contains ( :B :A ) .
```

```text
Forward returned DiffTriples:
  + :Before lci:contains ( :B :A )
  + :Before rdf:type lci:Organization
No unchanged Owner appears.
```

</details>

<details><summary><code>TestDiffCollectionInsertionPayloadDoesNotScaleWithUnchangedOwners</code></summary>

**A:**

```turtle
# A(N), for N=2, 8, and 40
:Owner000 lci:contains ( :A :B ) . # repeated through Owner(N-1)
```

**B:**

```turtle
# B(N)
:Owner000 lci:contains ( :A :B ) . # repeated through Owner(N-1)
:Before lci:contains ( :B :A ) .
```

```text
For the N=8 semantic reconstruction, SstDiffWrite and Forward SstDiffRead return:
  + :Before lci:contains ( :B :A )
  + :Before rdf:type lci:Organization

Reverse SstDiffRead returns:
  - :Before lci:contains ( :B :A )
  - :Before rdf:type lci:Organization

The separate N=2 and N=40 payload-size calls use returnDiffTriples=false and
therefore return nil.
Expected size relation: size(D40) - size(D2) <= 16 bytes.
```

</details>

<details><summary><code>TestDiffIdenticalUnsharedCollectionsRetainOccurrenceCount</code></summary>

**A:**

```turtle
# A
:Owner lci:contains ( :A ), ( :A ) .
```

**B:**

```turtle
# B
:Owner lci:contains ( :A ) .
```

```text
- :Owner lci:contains ( :A )
```

</details>

<details><summary><code>TestDiffLiteralOnlyTermCollectionDisplay</code></summary>

**A:**

```turtle
# A
:owner lci:contains ( "A" "B" ) .
```

**B:**

```turtle
# B
:owner lci:contains ( "B" "A" ) .
```

```text
- :owner lci:contains ( "A" "B" )
+ :owner lci:contains ( "B" "A" )
Both are inline rows; neither predicate is <TermCollection>.
```

</details>

<details><summary><code>TestDiffUnanchoredBlankOwnerInlinesCollection</code></summary>

**A:**

```turtle
_:ownerA a lci:Organization ;
    lci:contains ( :A :B ) .
```

**B:**

```turtle
_:ownerB a lci:Organization ;
    lci:contains ( :B :A ) .
```

```text
- _:cOLD lci:contains ( :A :B )
- _:cOLD rdf:type lci:Organization
+ _:cNEW lci:contains ( :B :A )
+ _:cNEW rdf:type lci:Organization
```

`_:cOLD` and `_:cNEW` denote the actual distinct `_:cN` labels returned by that
run; the numeric suffix is intentionally not stable for unanchored Blank Nodes.
There is no `<TermCollection>` row. / `_:cOLD`、`_:cNEW` 表示本次调用实际返回且
互不相同的 `_:cN`；无锚点 Blank Node 的数字后缀不是稳定标识。结果中没有
`<TermCollection>` 行。

</details>

<details><summary><code>TestDiffSharedOuterCollectionInlinesNestedCollection</code></summary>

**A:** `:Owner` and `:Other` share `((:A :B))`.

**B:** `:Owner` and `:Other` share `((:B :A))`.

```text
= :Other lci:contains _:c0
- _:c0 <TermCollection> ( ( :A :B ) )
+ _:c0 <TermCollection> ( ( :B :A ) )
= :Owner lci:contains _:c0
```

The outer shared Collection remains explicit. Its singly used inner Collection
is inline and has no duplicate content row. / 外层共享 Collection 保持显式；仅被
使用一次的内层 Collection 内联显示，不产生重复内容行。

</details>

`TestReversibleDiffCollections` runs five independent scenarios. / 包含五个独立场景。

<details><summary><code>TestReversibleDiffCollections/unshared member change</code></summary>

**A:**
```turtle
:Owner lci:contains ( :A :A :B ) .
```

**B:**
```turtle
:Owner lci:contains ( :B :A :B ) .
```

```text
- :Owner lci:contains ( :A :A :B )
+ :Owner lci:contains ( :B :A :B )
```

</details>

<details><summary><code>TestReversibleDiffCollections/unshared no-op</code></summary>

**A:**
```turtle
:Owner lci:contains ( :A :A :B ) .
```

**B:**
```turtle
:Owner lci:contains ( :A :A :B ) .
```

```text
Forward returnDiffTriples: nil
Reverse returnDiffTriples: nil
```

</details>

<details><summary><code>TestReversibleDiffCollections/shared member change</code></summary>

**A:**
```turtle
:Owner lci:contains _:list .

:Other lci:contains _:list .

_:list rdf:first :A ;
    rdf:rest _:t1 .

_:t1 rdf:first :A ;
    rdf:rest _:t2 .

_:t2 rdf:first :B ;
    rdf:rest rdf:nil .
```

**B:**
```turtle
:Owner lci:contains _:list .

:Other lci:contains _:list .

_:list rdf:first :B ;
    rdf:rest _:t1 .

_:t1 rdf:first :A ;
    rdf:rest _:t2 .

_:t2 rdf:first :B ;
    rdf:rest rdf:nil .
```

```text
Forward returned DiffTriples:
  = :Other lci:contains _:c0
  - _:c0 <TermCollection> ( :A :A :B )
  + _:c0 <TermCollection> ( :B :A :B )
  = :Owner lci:contains _:c0

Reverse returned DiffTriples:
  = :Other lci:contains _:c0
  - _:c0 <TermCollection> ( :B :A :B )
  + _:c0 <TermCollection> ( :A :A :B )
  = :Owner lci:contains _:c0
```

</details>

<details><summary><code>TestReversibleDiffCollections/shared no-op</code></summary>

**A:**
```turtle
:Owner lci:contains _:list .

:Other lci:contains _:list .

_:list rdf:first :A ;
    rdf:rest _:t1 .

_:t1 rdf:first :A ;
    rdf:rest _:t2 .

_:t2 rdf:first :B ;
    rdf:rest rdf:nil .
```

**B:**
```turtle
:Owner lci:contains _:list .

:Other lci:contains _:list .

_:list rdf:first :A ;
    rdf:rest _:t1 .

_:t1 rdf:first :A ;
    rdf:rest _:t2 .

_:t2 rdf:first :B ;
    rdf:rest rdf:nil .
```

```text
Forward returnDiffTriples: nil
Reverse returnDiffTriples: nil
```

</details>

<details><summary><code>TestReversibleDiffCollections/unshared to shared</code></summary>

**A:**
```turtle
:Owner lci:contains ( :A :B ) .
```

**B:**
```turtle
:Owner lci:contains _:list .

:Other lci:contains _:list .

_:list rdf:first :A ;
    rdf:rest _:tail .

_:tail rdf:first :B ;
    rdf:rest rdf:nil .
```

```text
Forward returned DiffTriples:
  + :Other lci:contains _:c0
  + _:c0 <TermCollection> ( :A :B )
  + :Other rdf:type lci:Organization
  - :Owner lci:contains ( :A :B )
  + :Owner lci:contains _:c0

Reverse returned DiffTriples:
  - :Other lci:contains _:c0
  - _:c0 <TermCollection> ( :A :B )
  - :Other rdf:type lci:Organization
  - :Owner lci:contains _:c0
  + :Owner lci:contains ( :A :B )
```

</details>

<details><summary><code>TestReversibleDiffNestedAndLiteralCollections</code></summary>

**A:**

```turtle
# A
:Owner lci:contains ( :A ( :A "repeated" "repeated" 1 ) :A ) ;
    rdfs:comment ( 1 1 1 ) .
```

**B:**

```turtle
# B
:Owner lci:contains ( :A ( :A "repeated" "repeated" 2 ) :A ) ;
    rdfs:comment ( 1 2 1 ) .
```

```text
Forward returned DiffTriples:
  - :Owner lci:contains ( :A ( :A "repeated" "repeated" 1 ) :A )
  + :Owner lci:contains ( :A ( :A "repeated" "repeated" 2 ) :A )
  - :Owner rdfs:comment ( 1 1 1 )
  + :Owner rdfs:comment ( 1 2 1 )

Reverse returned DiffTriples:
  - :Owner lci:contains ( :A ( :A "repeated" "repeated" 2 ) :A )
  + :Owner lci:contains ( :A ( :A "repeated" "repeated" 1 ) :A )
  - :Owner rdfs:comment ( 1 2 1 )
  + :Owner rdfs:comment ( 1 1 1 )
```

</details>

<details><summary><code>TestReversibleDiffMultipleCollectionsAtSameProperty</code></summary>

**A:**

```turtle
# A
:Owner lci:contains ( :A :B ), ( :B :A ) .
```

**B:**

```turtle
# B
:Owner lci:contains ( :A :B ), ( :B :B ) .
```

```text
Forward returned DiffTriples:
  - :Owner lci:contains ( :B :A )
  + :Owner lci:contains ( :B :B )

Reverse returned DiffTriples:
  - :Owner lci:contains ( :B :B )
  + :Owner lci:contains ( :B :A )

Forward reconstructed Collection multiset: {AB,BB}.
Reverse reconstructed Collection multiset: {AB,BA}.
```

</details>

#### Composite and compatibility / 综合与兼容

<details><summary><code>TestSstDiffCompositeNamedGraph</code></summary>

**A:**

```turtle
# A
:Owner lci:contains ( :First _:blank :Second ) ;
    rdfs:comment ( 1 1 3 ) .

_:blank lci:contains _:nested .

_:nested rdfs:label "before" .
```

**B:**

```turtle
# B
:Owner lci:contains ( :Second _:blank :First ) ;
    rdfs:comment ( 1 2 3 ) .

_:blank lci:contains _:nested .

_:nested rdfs:label "after" .

<urn:sst-diff-example> <http://www.w3.org/2002/07/owl#imports> <urn:sst-schema> .
```

```text
Forward returned DiffTriples:
  - :Owner lci:contains ( :First _:c1 :Second )
  + :Owner lci:contains ( :Second _:c1 :First )
  - :Owner rdfs:comment ( 1 1 3 )
  + :Owner rdfs:comment ( 1 2 3 )
  = _:c1 lci:contains _:c2
  - _:c2 rdfs:label "before"
  + _:c2 rdfs:label "after"

Reverse returned DiffTriples:
  - :Owner lci:contains ( :Second _:c1 :First )
  + :Owner lci:contains ( :First _:c1 :Second )
  - :Owner rdfs:comment ( 1 2 3 )
  + :Owner rdfs:comment ( 1 1 3 )
  = _:c1 lci:contains _:c2
  - _:c2 rdfs:label "after"
  + _:c2 rdfs:label "before"

The direct-import change is restored by the binary Payload but is not emitted
as a `DiffTriple`. / Direct Import 由二进制 Payload 恢复，但不会作为
`DiffTriple` 返回。
```

</details>

<details><summary><code>TestReversibleDiffImportAndReferenceChanges</code></summary>

**A:**

```turtle
# A
:Owner a lci:Organization .
```

**B:**

```turtle
# B
:Owner a lci:Organization ;
    rdfs:comment "additional reference" .

<urn:sst-diff-example> <http://www.w3.org/2002/07/owl#imports> <urn:sst-schema> .
```

```text
Forward returned DiffTriples:
  + :Owner rdfs:comment "additional reference"

Reverse returned DiffTriples:
  - :Owner rdfs:comment "additional reference"

The direct-import change is restored by the binary Payload but is not emitted
as a `DiffTriple`. / Direct Import 由二进制 Payload 恢复，但不会作为
`DiffTriple` 返回。
```

</details>

<details><summary><code>TestDeprecatedDiffPreservesCollectionDisplay</code></summary>

**A:**

```turtle
# A
:Owner lci:contains ( :A :B ) .
```

**B:**

```turtle
# B
:Owner lci:contains ( :B :A ) .
```

```text
legacy rows:
  = :Owner lci:contains _:b0
  - _:b0 <TermCollection> ( :A :B )
  + _:b0 <TermCollection> ( :A :B )   # frozen historical display defect
current rows:
  - :Owner lci:contains ( :A :B )
  + :Owner lci:contains ( :B :A )
```

</details>

<details><summary><code>TestCurrentReaderRejectsLegacyDiff</code></summary>

**A:**

```turtle
# A
:Owner lci:contains ( :A :B ) .
```

**B:**

```turtle
# B
:Owner lci:contains ( :B :A ) .
```

```text
The legacy file was written with returnDiffTriples=false, so Writer rows are nil.
New Reader forward: ErrInvalidDiff, graph=nil, rows=nil.
New Reader reverse: ErrInvalidDiff, graph=nil, rows=nil.
```

</details>

### Literal source-order regression / Literal 源顺序回归

TestReversibleDiffLiteralChangeBesideLiteralCollection

A (the list is constructed as a LiteralCollection / 列表通过 API 构造为 LiteralCollection):

~~~turtle
:Node a lci:Person .
:Node rdfs:label "before" .
:Node rdfs:comment ( 1 2 2 ) .
~~~

B:

~~~turtle
:Node a lci:Person .
:Node rdfs:label "after" .
:Node rdfs:comment ( 1 2 2 ) .
~~~

Writer and forward Reader rows / Writer 与正向 Reader 返回值（展开重复列）:

~~~text
- :Node rdfs:label "before"
+ :Node rdfs:label "after"
~~~

Reverse Reader rows / 反向 Reader 返回值（展开重复列）:

~~~text
- :Node rdfs:label "after"
+ :Node rdfs:label "before"
~~~

Assertions: Writer rows equal the two expected changes; both directions
reconstruct the exact target SST bytes; Reader rows equal the Writer rows for
that direction. The unchanged collection, including the repeated 2, is preserved.

断言：Writer 返回值必须等于上述变化；双向恢复后的 SST 必须逐字节等于目标；
Reader 的展示行必须等于对应方向 Writer 的展示行；
未变化 Collection 的成员顺序及重复的 2 必须保留。
### Structured Collection regressions / 结构化 Collection 回归

TestDiffMixedLiteralMemberOrder

A:

~~~turtle
:Member a lci:Person .
:Owner a lci:Organization .
:Owner lci:contains ( "first" :Member "last" ) .
~~~

B:

~~~turtle
:Member a lci:Person .
:Owner a lci:Organization .
:Owner lci:contains ( "last" :Member "first" ) .
~~~

Writer and forward Reader rows (expanded) / Writer 与正向 Reader 返回值（展开）:

~~~text
- :Owner lci:contains ( "first" :Member "last" )
+ :Owner lci:contains ( "last" :Member "first" )
~~~

Reverse Reader rows (expanded) / 反向 Reader 返回值（展开）:

~~~text
- :Owner lci:contains ( "last" :Member "first" )
+ :Owner lci:contains ( "first" :Member "last" )
~~~

Assertions: exact Writer rows; both directions restore exact SST bytes;
Reader rows match a direct Writer call in the applied direction.
TestDiffLiteralOnlyTermCollectionDisplay also asserts binary replay of
("A" "B") to ("B" "A"), in both directions.

断言：Writer 返回值精确匹配；双向恢复的 SST 字节精确匹配；
Reader 返回值等于实际应用方向的 Writer 返回值。
TestDiffLiteralOnlyTermCollectionDisplay 同时检查 ("A" "B") 与 ("B" "A") 的双向二进制恢复。

TestStructuredDiffScenarios now fails if either structured direction cannot
restore the exact target. It also covers mixed Literal insertion/deletion,
duplicate Literal occurrences, multiple shared/unanchored Blank Nodes, and
adding a second Collection under the same Owner and Predicate.

TestStructuredDiffScenarios 在任一结构化方向无法精确恢复时立即失败。
案例包含混合 Literal 插入与删除、重复 Literal、多个共享或无锚点 Blank Node，
以及同一个 Owner 和 Predicate 下增加第二个 Collection。

TestSstDiffReadChecksResultFingerprint changes only the stored target hash and
recomputes the envelope checksum. The unchanged structured payload must then
return `ErrInvalidDiff`, `graph=nil`, and `rows=nil`.

TestSstDiffReadChecksResultFingerprint 只修改文件中的目标指纹，并重新计算 Envelope
checksum。结构化 Payload 不变；Reader 必须返回 `ErrInvalidDiff`、`graph=nil`、`rows=nil`。
