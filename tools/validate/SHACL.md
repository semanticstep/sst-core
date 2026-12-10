# SST SHACL adapter

The separate `ValidateSHACLNative(ctx, data, shapes)` API now implements explicit
and class targets (including implicit class targets), subjects-of and objects-of
targets for ordinary predicates and all seven Core property-path forms within SST's list boundary,
minCount/maxCount, nodeKind, datatype, class, minInclusive/minExclusive/maxInclusive/maxExclusive,
minLength/maxLength, pattern/flags within the documented regex subset, languageIn,
uniqueLang, equals, disjoint, lessThan/lessThanOrEquals, hasValue, in, node, not,
`sh:and`, `sh:or`, `sh:xone`, and closed/ignoredProperties directly over SST. It returns
`*NativeSHACLResult` with `Conforms`, `Report` and Blank Node `Origins`. Close
`Report.Stage()` after use. The adapter API below
is unchanged; native validation is not yet complete SHACL Core.

For inclusive lower bounds, run
`go test ./tools/validate -run '^TestNativeSHACLMinInclusive' -v -count=1`.
`sh:minInclusive` accepts one Literal bound and checks every value against it.
Values below the bound or without a compatible ordering produce MinInclusive
results. Integer/decimal comparisons are exact; mixed floating operands follow
numeric promotion. Strings, booleans and supported calendar types also have
ordering. Three original W3C minInclusive fixtures run in all three Modes.
For strict lower bounds, run
`go test ./tools/validate -run '^TestNativeSHACLMinExclusive' -v -count=1`.
`sh:minExclusive` uses the same comparison rules but rejects equality, including
different Literal representations of the same numeric or calendar value.
Both lower bounds can coexist and produce independent results in one value
traversal. Three original W3C minExclusive fixtures run in all three Modes.
For inclusive upper bounds, run
`go test ./tools/validate -run '^TestNativeSHACLMaxInclusive' -v -count=1`.
`sh:maxInclusive` accepts values less than or equal to the Literal upper bound.
It uses the same ordered value spaces as the lower bounds, with the comparison
direction reversed. All four bounds produce independent results in a shared
traversal. Both original W3C maxInclusive fixtures run in all three Modes.
For strict upper bounds, run
`go test ./tools/validate -run '^TestNativeSHACLMaxExclusive' -v -count=1`.
`sh:maxExclusive` requires each value to be strictly less than its Literal bound.
Equality across compatible datatypes or timezone representations is a violation.
Unordered comparisons also violate the constraint; an absent property alone passes.
Both original W3C maxExclusive fixtures run in all three Modes.
All four Core range parameters are implemented; full Core support remains pending.

For string length, run
`go test ./tools/validate -run '^TestNativeSHACL(MinLength|MaxLength)' -v -count=1`.
`sh:minLength` and `sh:maxLength` count Unicode code points in the Literal's
lexical form or full IRI. Both include equality and report violations
independently. Blank Nodes, including compact Collection heads, violate both.

For pattern matching, run
`go test ./tools/validate -run '^TestNativeSHACLPattern' -v -count=1`.
`sh:pattern` searches Literal text or full IRIs. Blank Nodes violate the
constraint. Optional `sh:flags` accepts `i`, `m`, `s`, and `x`.
The four original W3C pattern fixtures run in all three Triplex Modes.

For language range filtering, run
`go test ./tools/validate -run '^TestNativeSHACLLanguageIn' -v -count=1`.
`sh:languageIn` checks each value's language tag against a list of basic
language ranges. For example, `"en"` matches both `en` and `en-GB`, and `"*"`
matches any nonempty language tag.

For unique language tags, run
`go test ./tools/validate -run '^TestNativeSHACLUniqueLang' -v -count=1`.
`sh:uniqueLang true` reports duplicate complete tags on distinct property
values, ignoring case.

For property value equality, run
`go test ./tools/validate -run '^TestNativeSHACLEquals' -v -count=1`.
`sh:equals` compares sets by RDF Term identity and reports each value present
only on one side.

For property value disjointness, run
`go test ./tools/validate -run '^TestNativeSHACLDisjoint' -v -count=1`.
`sh:disjoint` reports each RDF Term shared by the two sets for each comparison
predicate.

For property value ordering, run
`go test ./tools/validate -run '^TestNativeSHACLLessThan' -v -count=1`.
`sh:lessThan` and `sh:lessThanOrEquals` report one result per failing value
pair. The latter accepts values that compare equal.

For required values, run
`go test ./tools/validate -run '^TestNativeSHACLHasValue' -v -count=1`.
`sh:hasValue` reports each required RDF Term that is absent from the value set.

For allowed list membership, run
`go test ./tools/validate -run '^TestNativeSHACLIn' -v -count=1`.
`sh:in` reports each value that does not match a member by RDF Term identity.

For nested NodeShape checks, run
`go test ./tools/validate -run '^TestNativeSHACLNode' -v -count=1`.
`sh:node` checks each value against the referenced NodeShape and reports
nonconforming values on the outer Shape.

For negated Shape checks, run
`go test ./tools/validate -run '^TestNativeSHACLNot' -v -count=1`.
`sh:not` reports values that conform to the referenced Shape.

For conjunctions, run
`go test ./tools/validate -run '^TestNativeSHACLAnd' -v -count=1`.
`sh:and` requires each value to conform to every Shape listed.

For alternatives, run
`go test ./tools/validate -run '^TestNativeSHACLOr' -v -count=1`.
`sh:or` requires each value to conform to at least one Shape in each list.

For exclusive alternatives, run
`go test ./tools/validate -run '^TestNativeSHACLXone' -v -count=1`.
`sh:xone` requires exactly one matching list position per value.

For nested PropertyShapes, run
`go test ./tools/validate -run '^TestNativeSHACLNestedProperty' -v -count=1`.
`sh:property` applies its PropertyShape to each outer value and reports
the inner violations directly.

For zero-or-one paths, run
`go test ./tools/validate -run '^TestNativeSHACLZeroOrOne' -v -count=1`.
`sh:zeroOrOnePath` returns the starting Term itself plus all distinct Terms
reached by evaluating its operand once. It composes with the existing paths;
self-links do not count the starting Term twice. The original W3C
`path-zeroOrOne-001` is checked in all three Modes.

For zero-or-more paths, run
`go test ./tools/validate -run '^TestNativeSHACLZeroOrMore' -v -count=1`.
`sh:zeroOrMorePath` includes the starting Term and all distinct Terms reachable
through any number of operand evaluations. Each active closure tracks reached
RDF identities so cycles terminate and converging routes do not duplicate values.
The original W3C `path-zeroOrMore-001` runs in all three Modes.

For one-or-more paths, run
`go test ./tools/validate -run '^TestNativeSHACLOneOrMore' -v -count=1`.
`sh:oneOrMorePath` returns Terms reached by at least one evaluation of its operand.
The initial Term is included only when an operand reaches it, including cycles
and nullable operands such as zero-or-one paths. Scheduled expansions and result
identities are tracked separately so a reached seed is reported without being
expanded twice. The original W3C `path-oneOrMore-001` runs in all three Modes.

For Closed constraints, run
`go test ./tools/validate -run '^TestNativeSHACLClosed' -v -count=1`.
Only direct predicate paths on this Shape's PropertyShapes and the IRI list in
`sh:ignoredProperties` are allowed. There is no implicit rdf:type exemption.
Each forbidden Triple produces a Closed result whose resultPath is its predicate
and whose value is its object, including when the checked Shape is a PropertyShape.
Both official closed fixtures run in all three Triplex Modes. A compact Collection
as the checked value node returns ErrUnsupportedSHACL pending RDF list projection;
a Collection object on a forbidden Triple can still be reported by its head.
Explicit ignoredProperties chains not represented as SST Collections are unsupported.
`TestNativeSHACLRepCartesianPointClosed` exercises all current CartesianPoint
constraints copied from the real Dictionary, with explicit target selection.

For an inverse-path example, run
`go test ./tools/validate -run '^TestNativeSHACLInverseExample$' -v -count=1`.
This test shows both Turtle inputs and an actual exported report.

For sequence paths, run
`go test ./tools/validate -run '^TestNativeSHACLSequenceExample$' -v -count=1`.
This test shows valid, missing-email and wrong-datatype data, with actual report output.

For alternative paths, run
`go test ./tools/validate -run '^TestNativeSHACLAlternativeExample$' -v -count=1`.
This test shows merged email/workEmail values, deduplication and actual reports.

For a standalone example with both complete Turtle inputs visible in one file,
open [shaclexample/main.go](shaclexample/main.go). Run it from the project root:

```powershell
go run ./tools/validate/shaclexample
```

The program prints its Data graph, Shapes graph, Conforms, result count and actual
Turtle report. Alice has two name values while the Shape requires exactly one:
the default output is `Conforms: false`, `Results: 1`, with a MaxCount result.
Remove the `data:name "Alicia"` Triple in dataTurtle to pass. Remove both name
Triples to get one MinCount result instead. The example uses the native entry point.

The real Dictionary rule for rep:CartesianPoint.coordinates is exercised by
`go test ./tools/validate -run '^TestNativeSHACLRepCartesianPointCounts$' -v -count=1`.

To read the existing `sst_test/testdata/wash.ttl` file instead of constructing data,
run `go test ./tools/validate -run '^TestNativeSHACLRepFile$' -v -count=1`.
Its 863 explicitly typed CartesianPoints all pass the coordinates count rule.

For the complete STEP import and binary SST file round trip, run
`go test ./tools/validate -run '^TestNativeSHACLRepSTEPFile$' -v -count=1`.
It imports the existing NIST AP242 file, writes and reloads a temporary `.sst`
file, and validates all 1,048 CartesianPoints with the native coordinates count
rule.

For native node-kind rules, run `go test ./tools/validate -run '^TestNativeSHACLNodeKind' -v -count=1`.
All six SHACL kinds, NodeShapes, PropertyShapes and Collection heads are supported.

For native datatype rules, run `go test ./tools/validate -run '^TestNativeSHACLDatatype' -v -count=1`.

For class constraints and targets, run `go test ./tools/validate -run '^TestNativeSHACLClass' -v -count=1`.
Instance checks and class targets use only the data NamedGraph's `rdf:type` and
`rdfs:subClassOf` Triples; Shape classification uses only the Shapes NamedGraph.
Imports and the Dictionary are not merged automatically. Five original W3C class
fixtures run in all three Modes; this is not a full native W3C Core run.

For subjects-of and objects-of targets, run
`go test ./tools/validate -run '^TestNativeSHACLPredicateTargets' -v -count=1`.
These targets select subjects or objects, not Collection members. Compact list
heads retain their identity. rdf:first/rest selectors remain explicitly unsupported
until RDF list projection is implemented. Three original official target cases
run in all three Modes. The sh:in suite also covers multipleTargets-001.

List-valued parameters will reuse existing TermCollection/LiteralCollection APIs.
The temporary rdf:first/rest restrictions and their error checks have been
rolled back. RDF import again retains uncompactable list cells as ordinary
Triples. No generic list-chain API is added. The separate binary SST placeholder
collision is fixed by explicit `(F,N)` Literal slots without changing the SST-1.0
header.
Compound rdf:first/rest paths and rdf:first/rest selectors remain unsupported.

列表参数复用现有 TermCollection/LiteralCollection API，不保留试加的通用显式链接口。
已完整撤回 first/rest 限制及新增错误检查，RDF 导入恢复保留无法折叠的普通列表结构。
此步骤没有实现复杂路径或开放 rdf:first/rest 目标，支持边界及测试见上述链接。

The adapter is part of `tools/validate` and the root SST module. It uses
`github.com/tggo/goRDFlib v0.7.0` (BSD-3-Clause), with Go 1.26.0 as the minimum
version and Go 1.26.8 as the selected development/CI toolchain.
The former `tools/shaclprototype` nested module has been removed; root
`go test ./...` now includes all adapter regressions.

## API and ownership

```go
func ValidateSHACL(
    ctx context.Context,
    data, shapes sst.NamedGraph,
    references ...sst.NamedGraph,
) (*SHACLResult, error)

type SHACLResult struct {
    Report  sst.NamedGraph
    Engine  shacl.ValidationReport
    Origins map[string]sst.Term
}
```

Example with already loaded input NamedGraphs:

```go
result, err := validate.ValidateSHACL(ctx, dataGraph, shapesGraph)
if err != nil {
    return err
}
defer result.Report.Stage().Close()
// result.Engine.Conforms distinguishes valid data from constraint violations.
// result.Report is the native SST RDF validation report.
```

The caller owns the returned report Stage. Input Stages remain caller-owned.
Validation violations return a report and no error. Invalid inputs, malformed
numeric Shape parameters, context cancellation, and errors reported through the
engine's error callback return an error and no report.

This explicit NamedGraph API is separate from the existing `ValidateStage`
placeholder in `shaclSstRules.go`. That placeholder still does not evaluate
constraints. CLI and automatic Dictionary/Stage validation are not connected
by this change.

## Conversion and graph scope

The adapter reads Subject Triples directly. It does not serialize the inputs to
Turtle or alter their Triplexes.

- IRIs retain their full values. Ordinary Blank Nodes are scoped by data/Shapes,
  owning NamedGraph UUID, and node UUID. Shared and nested references preserve
  their identity.
- TermCollections expand to stable RDF list heads and first/rest cells. Shared
  heads, nested lists, member order, duplicates, and rdf:nil are preserved.
- LiteralCollections expand to a separate RDF list for each occurrence, with
  original member datatypes. Scalar Literals retain datatype and language.
- Explicit reference NamedGraphs are unioned into the data graph. Shapes remain
  separate. All supplied graphs must be loaded, not referenced placeholders.
  Imports and compiled Dictionary metadata are not automatically added.
- `Origins` maps engine Term keys back to original SST Terms. Data takes
  precedence for IRIs also appearing in Shapes.

The native report contains conforms, result, focusNode, resultPath, value,
sourceShape, sourceConstraintComponent, sourceConstraint, severity, messages,
and nested details supplied by the engine. Blank Node path definitions are
copied from Shapes. Report Blank Nodes are local to the report NamedGraph;
use `Origins` to find the original input nodes. Engine source-line extensions
are not meaningful for direct in-memory conversion and are not RDF fields.

## Report examples: one or multiple invalid nodes

A SHACL report is RDF data, returned as an SST NamedGraph. Export it with
`result.Report.RdfWrite(writer, sst.RdfFormatTurtle)`.
A constraint violation returns a report with no error; it is different from a
failed validation operation, which returns an error and no report.

The reports below were captured from actual executions. For readability, only
prefix aliases, Blank Node labels, whitespace, and Turtle shorthand are changed:
each Triple is shown on its own line. The sample report UUIDs are the captured
values; a new call creates a new UUID. Blank Node labels and result ordering are
not stable API identifiers. Use these common prefixes for all examples:

```turtle
@prefix data: <urn:uuid:92500000-0000-0000-0000-000000000001#> .
@prefix shapes: <urn:uuid:92500000-0000-0000-0000-000000000002#> .
@prefix rdf: <http://www.w3.org/1999/02/22-rdf-syntax-ns#> .
@prefix xsd: <http://www.w3.org/2001/XMLSchema#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix sh: <http://www.w3.org/ns/shacl#> .
```

### One target node: missing, valid, or wrong datatype

The same Shapes are used for these three separately executed inputs. They are
covered by `TestSHACLReportSingleFocusNode` in
[shacl_report_examples_test.go](shacl_report_examples_test.go):

```turtle
shapes:Shape a sh:NodeShape .
shapes:Shape sh:targetNode data:Root .
shapes:Shape sh:property shapes:LabelShape .
shapes:LabelShape a sh:PropertyShape .
shapes:LabelShape sh:path data:label .
shapes:LabelShape sh:minCount 1 .
shapes:LabelShape sh:maxCount 1 .
shapes:LabelShape sh:datatype xsd:string .
```

**Missing label.** Input:

```turtle
data:Root a data:Thing .
```

Actual report:

```turtle
@prefix report: <urn:uuid:366f865f-65eb-4bb0-90d4-32eae23c6847#> .

<urn:uuid:366f865f-65eb-4bb0-90d4-32eae23c6847> a owl:Ontology .
report:report a sh:ValidationReport .
report:report sh:conforms false .
report:report sh:result _:result .

_:result a sh:ValidationResult .
_:result sh:focusNode data:Root .
_:result sh:resultPath data:label .
_:result sh:resultSeverity sh:Violation .
_:result sh:sourceConstraintComponent sh:MinCountConstraintComponent .
_:result sh:sourceShape shapes:LabelShape .
```

`focusNode` identifies Root; `resultPath` identifies label; MinCount identifies
the violated minimum count. There is no `sh:value` because no value exists.
`sh:sourceShape shapes:LabelShape` points directly to the named property Shape
in the input. `shapes:Shape` is the outer NodeShape selecting Root;
`shapes:LabelShape` defines the label constraints and produces this violation.
The report preserves its full IRI, so it can be located in the original Shapes
graph without relying on Blank Node labels. It does not copy the full Shape
definition into the report. Report result nodes remain anonymous; they are
individual findings, not property Shape definitions.

**Valid label.** Input:

```turtle
data:Root data:label "Alice" .
```

Actual report:

```turtle
@prefix report: <urn:uuid:4aa60648-f7d1-488f-a9b6-6efe7a3b5fec#> .

<urn:uuid:4aa60648-f7d1-488f-a9b6-6efe7a3b5fec> a owl:Ontology .
report:report a sh:ValidationReport .
report:report sh:conforms true .
```

There are no `sh:result` Triples because no constraint violations were found.

**Wrong datatype.** Input:

```turtle
data:Root data:label 42 .
```

Actual report:

```turtle
@prefix report: <urn:uuid:0f7e87b6-e2ce-45d2-9ec2-37d6bc44bbac#> .

<urn:uuid:0f7e87b6-e2ce-45d2-9ec2-37d6bc44bbac> a owl:Ontology .
report:report a sh:ValidationReport .
report:report sh:conforms false .
report:report sh:result _:result .

_:result a sh:ValidationResult .
_:result sh:focusNode data:Root .
_:result sh:resultPath data:label .
_:result sh:resultSeverity sh:Violation .
_:result sh:sourceConstraintComponent sh:DatatypeConstraintComponent .
_:result sh:sourceShape shapes:LabelShape .
_:result sh:value 42 .
```

Datatype identifies the failed constraint, and `sh:value 42` identifies the
offending value. These executions did not produce `sh:resultMessage`; the
adapter does not invent messages.

### Several target nodes in one validation call

The runnable regression is `TestSHACLReportMultipleFocusNodes` in
[shacl_report_examples_test.go](shacl_report_examples_test.go).

Data NamedGraph body:

```turtle
data:Alice a data:Person .
data:Bob a data:Person .
data:Bob data:label 42 .
data:Carol a data:Person .
data:Carol data:label "Carol" .
data:Dave a data:Person .
data:Dave data:label "Dave" .
data:Dave data:label "David" .
```

Shapes NamedGraph body:

```turtle
shapes:PersonShape a sh:NodeShape .
shapes:PersonShape sh:targetClass data:Person .
shapes:PersonShape sh:property shapes:LabelShape .
shapes:LabelShape a sh:PropertyShape .
shapes:LabelShape sh:path data:label .
shapes:LabelShape sh:minCount 1 .
shapes:LabelShape sh:maxCount 1 .
shapes:LabelShape sh:datatype xsd:string .
```

When importing these bodies into SST, also declare their NamedGraph roots:

```turtle
<urn:uuid:92500000-0000-0000-0000-000000000001> a owl:Ontology .
<urn:uuid:92500000-0000-0000-0000-000000000002> a owl:Ontology .
```

The data declaration belongs in the data input and the Shapes declaration in
the Shapes input, each with the common prefixes above.

| Node | Data | Actual result |
| --- | --- | --- |
| Alice | No label | One MinCount violation |
| Bob | label 42 | One Datatype violation, value 42 |
| Carol | label "Carol" | Valid; no result entry |
| Dave | labels "Dave" and "David" | One MaxCount violation; no value field |

Actual report, using the common prefixes:

```turtle
@prefix report: <urn:uuid:1e310e7b-45f7-443b-925e-ae2cc27bb2eb#> .

<urn:uuid:1e310e7b-45f7-443b-925e-ae2cc27bb2eb> a owl:Ontology .
report:report a sh:ValidationReport .
report:report sh:conforms false .
report:report sh:result _:bobResult .
report:report sh:result _:aliceResult .
report:report sh:result _:daveResult .

_:bobResult a sh:ValidationResult .
_:bobResult sh:focusNode data:Bob .
_:bobResult sh:resultPath data:label .
_:bobResult sh:resultSeverity sh:Violation .
_:bobResult sh:sourceConstraintComponent sh:DatatypeConstraintComponent .
_:bobResult sh:sourceShape shapes:LabelShape .
_:bobResult sh:value 42 .

_:aliceResult a sh:ValidationResult .
_:aliceResult sh:focusNode data:Alice .
_:aliceResult sh:resultPath data:label .
_:aliceResult sh:resultSeverity sh:Violation .
_:aliceResult sh:sourceConstraintComponent sh:MinCountConstraintComponent .
_:aliceResult sh:sourceShape shapes:LabelShape .

_:daveResult a sh:ValidationResult .
_:daveResult sh:focusNode data:Dave .
_:daveResult sh:resultPath data:label .
_:daveResult sh:resultSeverity sh:Violation .
_:daveResult sh:sourceConstraintComponent sh:MaxCountConstraintComponent .
_:daveResult sh:sourceShape shapes:LabelShape .
```

There is **one ValidationReport with three ValidationResults**, not three
separate reports. `sh:conforms false` is the conclusion for the whole call.
Each `sh:result` links to one result node; its `sh:focusNode` identifies the
input node that failed. The named `shapes:LabelShape` makes the source constraint
easy to locate. Dave has one count violation rather than one violation per label.

Result count is not generally equal to invalid-node count: one node can violate
several constraints and therefore appear in several results. This example has
three invalid nodes and exactly one violation per node. Carol is checked but
does not appear among the violations.

The regression asserts exactly three results, conforms false, the complete
focus-node/component mapping above, label as every result path, LabelShape as
every source Shape, value 42 for Bob, and absent values for Alice and Dave.
The common report assertions also check full native-report RDF fidelity and
successful Turtle export/reparse. No result order is assumed.

```powershell
go test ./tools/validate -run '^TestSHACLReportMultipleFocusNodes$' -v
```


## Numeric Shape protection

v0.7.0 still converts invalid integer lexical forms to zero in its internal
`parseInt`. Without a guard, `sh:minCount "not an integer"` can silently pass.
Before evaluation the adapter checks minCount, maxCount, minLength, maxLength,
qualifiedMinCount, and qualifiedMaxCount. Each must have exactly one
non-negative xsd:integer value representable by the engine's Go int.
Errors wrap `ErrInvalidSHACLShape` and identify the subject and parameter.

This is a targeted protection, **not complete Shapes well-formedness validation**.
The engine also enables SHACL-SPARQL and SHACL 1.2 by default; advanced features
are not enabled by this adapter. Complete SST support for these extensions is
not established by the Core adapter tests.

## Running every documented case

Run commands from `D:\Codes\sst`. These are real Go tests, not illustrative
pseudocode. `-v` shows subtest names and logged Turtle reports; `-count=1`
disables successful-result caching and executes the test again. Report examples
use named property Shapes and print the actual exported report:

```powershell
Set-Location D:\Codes\sst
go test ./tools/validate -run '^TestSHACLReportSingleFocusNode$/^missing$' -v -count=1
go test ./tools/validate -run '^TestSHACLReportSingleFocusNode$/^valid$' -v -count=1
go test ./tools/validate -run '^TestSHACLReportSingleFocusNode$/^wrong_datatype$' -v -count=1
go test ./tools/validate -run '^TestSHACLReportMultipleFocusNodes$' -v -count=1
```

The four report examples correspond to
[shacl_report_examples_test.go](shacl_report_examples_test.go). The tests load
the documented data and Shapes, assert their results, and export the report.
The common report checker logs actual Turtle for validation cases using it.
UUIDs, generated prefix aliases, Blank Node labels, and result order can differ
between runs; RDF content is what the assertions compare.

Every regression or fidelity scenario described below maps to this code:

| Documented case | Actual test/subtest | Source file |
| --- | --- | --- |
| Valid string | `TestBasicConstraints/valid_string` | [shacladapter_test.go](shacladapter_test.go) |
| Missing label | `TestBasicConstraints/missing_value` | [shacladapter_test.go](shacladapter_test.go) |
| Wrong datatype | `TestBasicConstraints/wrong_datatype` | [shacladapter_test.go](shacladapter_test.go) |
| Language string | `TestBasicConstraints/language_string_is_not_xsd_string` | [shacladapter_test.go](shacladapter_test.go) |
| Too many labels | `TestBasicConstraints/too_many_values` | [shacladapter_test.go](shacladapter_test.go) |
| Shared/nested Blank Nodes | `TestSharedAndNestedBlankNodes` | [shacladapter_test.go](shacladapter_test.go) |
| Collections | `TestCollections` | [shacladapter_test.go](shacladapter_test.go) |
| Empty Collection | `TestEmptyCollection` | [shacladapter_test.go](shacladapter_test.go) |
| Class/logical lists | `TestTargetsAndLogicalList` | [shacladapter_test.go](shacladapter_test.go) |
| Selected reference | `TestSelectedReferenceGraph` | [shacladapter_test.go](shacladapter_test.go) |
| Blank Node scopes | `TestBlankNodeScopes` | [shacladapter_test.go](shacladapter_test.go) |
| Malformed numeric parameters (24 subtests) | `TestSHACLMalformedNumericParameters` | [shacladapter_test.go](shacladapter_test.go) |
| Numeric overflow | `TestSHACLNumericParameterOverflow` | [shacladapter_test.go](shacladapter_test.go) |
| Cancelled context | `TestSHACLCancelled` | [shacladapter_test.go](shacladapter_test.go) |
| Invalid input | `TestSHACLInvalidInput` | [shacladapter_test.go](shacladapter_test.go) |
| Isomorphism comparator positive/negative cases | `TestSHACLGraphIsomorphismOracle` | [shaclfidelity_test.go](shaclfidelity_test.go) |
| Cycles/distinct Blank Nodes | `TestSHACLInputCyclesAndDistinctBlankNodes` | [shaclfidelity_test.go](shaclfidelity_test.go) |
| Full report fields and nested details (synthetic report) | `TestSHACLReportAllFieldsAndNestedDetails` | [shaclfidelity_test.go](shaclfidelity_test.go) |
| Implicit NamedGraph Ontology target | `TestSHACLNamedGraphOntologyTarget` | [shaclfidelity_test.go](shaclfidelity_test.go) |
| Ten programmatic numeric Literal types | `TestSHACLProgrammaticLiteralDatatypes` | [shaclfidelity_test.go](shaclfidelity_test.go) |
| W3C Core engine | `TestSHACLW3CCoreEngine` | [shaclw3c_test.go](shaclw3c_test.go) |
| W3C Core SST adapter | `TestSHACLW3CCoreAdapter` | [shaclw3c_test.go](shaclw3c_test.go) |

To run a whole test, use `-run '^TEST_NAME$'`. For a row with a slash, match
the test and subtest separately, for example:

```powershell
go test ./tools/validate -run '^TestBasicConstraints$/^too_many_values$' -v -count=1
go test ./tools/validate -run '^TestCollections$' -v -count=1
go test ./tools/validate -run '^TestSHACLW3CCoreAdapter$/^core$/^node$/^closed-001.ttl$' -v -count=1
go test ./sst -run '^TestRdfTypeAbbreviationOnlyInPredicatePosition$' -v -count=1
go test ./tools/validate -run '^$' -bench '^BenchmarkAdapter$' -benchtime=100ms -benchmem -count=1
```

The closed-001 command runs the official case that exposed the rdf:type writer
bug. The separate test in
[../../sst/rdfwrite_type_test.go](../../sst/rdfwrite_type_test.go) checks rdf:type
as subject, predicate, and object. The benchmark measures performance; it does
not print a validation report.

The full-fields/nested-details test constructs an engine report deliberately
and tests report conversion; it does not claim the engine generated those
fields from a validation call. The comparator tests likewise check the test
helper, not SHACL execution. Invalid-input/error cases expect no report.
Known unsupported W3C adapter cases print SKIP and a diagnostic, not a report
or a pass. The original official inputs and golden reports are in
[testdata/w3c/core](testdata/w3c/core).


## Regression cases

All tests below are in `shacladapter_test.go`. Basic Shape: target Root, label
minCount 1, maxCount 1, datatype xsd:string.

| Test | Input and constraint | Expected output/assertion |
| --- | --- | --- |
| Basic/valid string | Root label Alice | conforms true; zero results |
| Basic/missing | Root has no label | one MinCount violation |
| Basic/wrong datatype | Root label 42 | one Datatype violation |
| Basic/language string | Root label Alice@en | one Datatype violation; langString differs from string |
| Basic/too many values | Root labels Alice and Bob | one MaxCount violation |
| Shared/nested Blank Nodes | Root and Other share a child; that child references inner; only inner has name | one MinCount violation on the shared child; Origins resolves it to the original node |
| Collections | Shared `(One One (Two "nested"))`; LiteralCollection `(1 2)` | shared head, order, duplicates, nested members preserved; integer member constraint passes; string constraint gives two Datatype violations; IRI-only list constraint rejects the nested list |
| Empty Collection | Root items (); list-member path minCount 1 | rdf:nil preserved; one MinCount violation |
| Class/logical lists | Sub subclass Base; targetClass Base; label string OR langString | language string passes; integer gives one Or violation |
| Selected reference | Child's type and superclass exist in reference graph | without reference one Class violation; with reference none |
| Blank Node scopes | Two graphs both use Turtle label same | distinct converted nodes |
| Malformed numeric parameters | Six parameters, each tested with nonnumeric string, numeric string of wrong datatype, negative integer, or two values | ErrInvalidSHACLShape and nil result in all 24 cases |
| Numeric overflow | Oversized xsd:integer at engine boundary | ErrInvalidSHACLShape; SST's Turtle reader already rejects this input earlier |
| Cancelled context | Context cancelled before call | context.Canceled and nil result |
| Invalid input | Nil data NamedGraph | error and nil result |

Turtle fixtures are independently parsed by SST and goRDFlib. Their converted
data, Shapes, and reference graphs must be RDF-isomorphic: the comparison uses
a global bijection of Blank Nodes and exact IRI/Literal equality, including
datatype and language. Programmatic Collections and ten numeric Literal types
have separately authored expected Turtle. The reference union is checked as a
complete graph. Test fixtures use canonical numeric lexical forms; SST's Turtle
importer now preserves supported integer datatypes and validates their XSD ranges.
Legacy decimal-to-Double conversion and numeric lexical normalization still occur
before the adapter sees the values; exact decimal storage is not implemented.

Successful validation calls export the native report to Turtle and reload it
with the external parser. The entire graph is compared with independently
constructed expected RDF for every engine result field, absent optional fields,
messages, recursive details, shared nodes, and Blank Node path definitions.
A separately authored golden Turtle report covers Warning/Info/Violation,
language and escaped messages, multiple results, two levels of details, and a
Blank Node inverse path in the deepest detail.

The isomorphism comparator itself has positive and negative tests for renamed
nodes, reordered Triples, cycles, disconnected components, changed sharing,
same-size non-isomorphic cycles, reordered/duplicate members, datatype,
language, and extra Triples. It is a test helper for small fixtures, not a
production canonicalization algorithm.

These assertions detected a missing implicit NamedGraph
`rdf:type owl:Ontology` Triple. The adapter now materializes it and records the
NamedGraph node in Origins. A targetClass owl:Ontology regression requires one
MinCount violation on the graph IRI, proving that this node is actually targeted.

```powershell
go test ./tools/validate
go vet ./tools/validate
go test ./tools/validate -run '^$' -bench '^BenchmarkAdapter$' -benchtime=100ms -benchmem
```

## W3C SHACL Core verification

`shaclw3c_test.go` runs every case selected by the seven official Core category
manifests. The fixed snapshot contains 98 cases in 121 Turtle files, including
manifests and supporting inputs (about 225 KiB). It was obtained in one archive
download, not through individual downloads. Provenance and the upstream license
are retained in [testdata/w3c/README.md](testdata/w3c/README.md).

The goRDFlib v0.7.0 module contains a W3C runner but does not distribute the
SHACL fixture directory that runner requires. Depending on the engine module
alone therefore does not supply these inputs. A separate checkout or a pinned,
checksum-verified archive provisioned before testing would also work; the local
snapshot makes ordinary CI runs reproducible and independent of network access.

Measured results on 2026-10-23:

| Test | Passed | Explicitly unsupported | Scope |
| --- | ---: | ---: | --- |
| `TestSHACLW3CCoreEngine` | 98 | 0 | Original official inputs passed directly to goRDFlib v0.7.0 |
| `TestSHACLW3CCoreAdapter` | 76 | 22 | SST import, graph conversion, validation, and native report export |

Engine checks compare conformance, result count, and the required result fields
with the official golden report. Complete path expressions are also compared,
including sequence order and nested operators. Equivalent path expressions may
use different Blank Nodes: the official complex-002 golden report duplicates
a subpath that its input shares. This path comparison does not claim global
Blank Node identity equivalence. Native reports additionally use the complete
RDF-isomorphism assertions described above to check the engine-to-SST conversion.

For the adapter run, the manifest/action/expected-report envelope is removed;
semantic IRIs are preserved. A direct engine run first confirms that extraction
still produces the official expected result. NamedGraph Ontology declarations
required by SST are then added explicitly. Before validation, complete converted
data and Shapes graphs must match the extracted inputs plus those declarations.
Inputs changed by SST import are classified as unsupported, rather than being
validated under a silently altered meaning.

The 22 unsupported cases are recorded individually in
[adapter-limitations.json](testdata/w3c/adapter-limitations.json): 8 cannot be
imported (including unsupported datatypes or invalid numeric lexical forms),
8 conflict with SST's IRI ownership rules, and 6 do not preserve exact RDF
Terms/structure through import. Numeric datatype normalization is one example
of the last category. These are limitations of the complete SST pipeline;
they are not 22 failures of the SHACL engine. New limitations and category
changes fail CI. A previously unsupported case that starts passing also requires
review and removal from the baseline. Missing fixtures and a changed manifest
count fail the test; unsupported cases are not counted as passed.

Unified RDF list reading preserves shared references and nested properties
without temporary list-node deletion. The six path cases complex-001,
sequence-001, sequence-002, sequence-duplicate-001, strange-001, and strange-002
now pass complete RDF-isomorphism and report checks and are no longer listed
as adapter limitations.

The official `core/node/closed-001.ttl` case exposed an RDF writer defect:
`sh:resultPath rdf:type` was exported as `sh:resultPath a`. Turtle permits `a`
only in predicate position. The writer now abbreviates `rdf:type` only when
writing a predicate; subjects and objects retain the IRI. A separate regression
checks all three positions, and the official adapter case checks report export.

```powershell
go test ./tools/validate -run '^TestSHACLW3CCore' -v
```

The languageIn-001 fixture now passes after fixing language-tag storage. It was
removed from the limitation baseline; the six remaining fidelity cases concern
decimal conversion.

## Remaining scope for issue #925

#925 requires SHACL Core clauses
2-4, a data NamedGraph and Dictionary Shapes NamedGraph, and a native report in
its own Stage. This integration provides the conversion and execution API, but
does not by itself establish complete conformance or resolve the issue.

Before declaring full support, resolve or explicitly scope the 22 unsupported
official cases, verify real Dictionary Shapes, define imported/schema graph
scope, and extend malformed/recursive Shapes coverage. The prior
v0.1.6 upstream W3C test attempt ran zero cases because fixtures were omitted
from the module download; it is not evidence of v0.7.0 conformance.
Measure realistic workloads and peak memory before adding Shapes caching.
The previous v0.1.6 benchmark numbers are not results for v0.7.0.

Sources: [SHACL Recommendation](https://www.w3.org/TR/shacl/),
[goRDFlib v0.7.0](https://github.com/tggo/goRDFlib/tree/v0.7.0).

---

# SST SHACL 适配器（中文版）

新增的 `ValidateSHACLNative(ctx, data, shapes)` 是独立的原生入口，直接读取 SST，
目前支持 targetNode、targetClass、隐式类目标、普通属性的 targetSubjectsOf/targetObjectsOf、直接、反向、顺序及备选属性路径、minCount/maxCount、nodeKind、datatype 和 class。返回 `*NativeSHACLResult`，
包含 `Conforms`、`Report` 和用于定位原始匿名 Shape 的 `Origins`；使用结束后关闭
`Report.Stage()`。
以下适配器接口保留原有行为；原生实现尚未覆盖完整 Core。

反向路径案例可运行
`go test ./tools/validate -run '^TestNativeSHACLInverseExample$' -v -count=1`。
这些测试覆盖完整的
Turtle 输入和实际导出的报告。

顺序路径案例可运行
`go test ./tools/validate -run '^TestNativeSHACLSequenceExample$' -v -count=1`。
这些测试覆盖通过、
缺少邮箱和类型错误三个独立案例，以及实际报告。

备选路径案例可运行
`go test ./tools/validate -run '^TestNativeSHACLAlternativeExample$' -v -count=1`。
这些测试覆盖
email/workEmail 合并、去重和实际报告。

若想直接看一个可以运行的完整案例，打开 [shaclexample/main.go](shaclexample/main.go)。
该文件将 Data graph 和 Shapes graph 各自写成完整 Turtle 字符串，不依赖测试辅助函数。
在项目根目录运行：

```powershell
go run ./tools/validate/shaclexample
```

程序先打印两个输入图，再打印 Conforms、结果条数和真实 Turtle 报告。
默认数据中 Alice 有两个 name，规则要求恰好一个，因此输出 `Conforms: false`、`Results: 1`，
报告组件是 `sh:MaxCountConstraintComponent`。在 dataTurtle 中删掉 `data:name "Alicia"` 那条
Triple 就会通过；删掉两条 name Triple 则返回一条 MinCount 结果。该例调用原生验证入口。

真实 Dictionary 中的 rep:CartesianPoint.coordinates 数量规则也已有集成测试：
`go test ./tools/validate -run '^TestNativeSHACLRepCartesianPointCounts$' -v -count=1`。

直接读取现有文件 `sst_test/testdata/wash.ttl` 的运行命令是：
`go test ./tools/validate -run '^TestNativeSHACLRepFile$' -v -count=1`。
其中直接声明为 CartesianPoint 的 863 个点全部通过 coordinates 数量检查。

完整的 STEP → SST 文件 → 读回 → 原生 SHACL 案例运行命令：
`go test ./tools/validate -run '^TestNativeSHACLRepSTEPFile$' -v -count=1`。
它读取已有 NIST AP242 文件，写出并读回临时 `.sst` 文件，再验证全部 1,048 个
CartesianPoint 的 coordinates 数量。

原生节点种类检查的运行命令是：
`go test ./tools/validate -run '^TestNativeSHACLNodeKind' -v -count=1`。
六种 nodeKind、NodeShape、PropertyShape 和 Collection 头均已覆盖。

原生 datatype 测试：`go test ./tools/validate -run '^TestNativeSHACLDatatype' -v -count=1`。

原生类约束和类目标测试：`go test ./tools/validate -run '^TestNativeSHACLClass' -v -count=1`。
实例判断和类目标只使用数据 NamedGraph 中的 rdf:type、rdfs:subClassOf；Shape 类型只查 Shapes NamedGraph。
不会自动合并 imports 或 Dictionary。五个原始官方类相关用例在三种 Mode 下运行，不能视为完整 Core 官方验收。

按属性选择目标的测试：`go test ./tools/validate -run '^TestNativeSHACLPredicateTargets' -v -count=1`。
选中的是 Subject 或 Object，不是 Collection 成员；列表头保留身份。
rdf:first/rest 目标查询仍明确报不支持，等待 RDF 列表投影；三个原始官方目标用例在三种 Mode 下运行。
The sh:in suite also covers the original multipleTargets-001 fixture.

适配器位于 `tools/validate`，属于 SST 根模块，使用
`github.com/tggo/goRDFlib v0.7.0`（BSD-3-Clause 许可证）。最低 Go 版本为
1.26.0，开发和 CI 选用 Go 1.26.8 工具链。
原来的 `tools/shaclprototype` 嵌套模块已经删除；在根目录执行
`go test ./...` 会包含全部适配器回归测试。

## API 与资源归属

函数原型和返回类型：

```go
func ValidateSHACL(
    ctx context.Context,
    data, shapes sst.NamedGraph,
    references ...sst.NamedGraph,
) (*SHACLResult, error)

type SHACLResult struct {
    Report  sst.NamedGraph
    Engine  shacl.ValidationReport
    Origins map[string]sst.Term
}
```

参数和返回值含义：

- `ctx`：控制验证的取消和超时。
- `data`：已加载的待验证数据 NamedGraph。
- `shapes`：已加载的 SHACL 约束 NamedGraph，与数据图分开处理。
- `references`：可选的、已加载的参考 NamedGraphs，显式合并到数据图参与验证。
- `Report`：SST 原生 RDF 验证报告，位于独立的 Stage 中。
- `Engine`：goRDFlib 返回的验证结果；`Conforms` 表示数据是否符合约束。
- `Origins`：从引擎 Term 的键映射回原始 SST Term，便于定位输入节点。

以下例子使用已经加载的输入 NamedGraphs：

```go
result, err := validate.ValidateSHACL(ctx, dataGraph, shapesGraph)
if err != nil {
    return err
}
defer result.Report.Stage().Close()
// result.Engine.Conforms distinguishes valid data from constraint violations.
// result.Report is the native SST RDF validation report.
```

调用者负责关闭返回报告所属的 Stage，输入 Stages 也仍由调用者管理。
数据违反约束时，函数返回验证报告，不返回错误。输入无效、数字 Shape 参数非法、
上下文取消或引擎错误回调报告错误时，函数返回错误，不返回报告。

这个显式 NamedGraph API 与 `shaclSstRules.go` 中现有的 `ValidateStage`
占位实现分开。后者仍然不执行约束验证。本次接入没有连接 CLI，也没有实现
自动 Dictionary/Stage 验证。

## 转换方式与验证范围

适配器直接读取 Subject Triples，不先将输入序列化为 Turtle，也不修改输入的
Triplexes。

- IRI 保留完整值。普通 Blank Nodes 按数据/Shapes、所属 NamedGraph UUID 和节点
  UUID 区分作用域；共享和嵌套引用保留节点身份。
- TermCollections 展开为稳定的 RDF 列表头和 `rdf:first`/`rdf:rest` 列表单元。
  保留共享列表头、嵌套列表、成员顺序、重复成员和 `rdf:nil`。
- LiteralCollections 的每次出现分别展开为独立 RDF 列表，保留成员原始 datatype。
  单个 Literal 保留 datatype 和语言标签。
- 显式传入的参考 NamedGraphs 合并到数据图，Shapes 保持独立。
  所有传入图必须已经加载，不能是尚未加载的引用占位图。
  导入图和编译后的 Dictionary 元数据不会自动加入。
- `Origins` 将引擎 Term 的键映射回原始 SST Term。相同 IRI 同时出现在数据和
  Shapes 中时，优先映射到数据中的 Term。

原生报告保存引擎提供的 `conforms`、`result`、`focusNode`、`resultPath`、
`value`、`sourceShape`、`sourceConstraintComponent`、`sourceConstraint`、
severity、messages 和嵌套 details。Blank Node 路径定义从 Shapes 复制到报告中。
报告中的 Blank Nodes 归属于报告 NamedGraph；通过 `Origins` 可以查找原始输入节点。
引擎的源文件行号扩展对直接内存转换没有意义，也不属于 RDF 报告字段。

## 报告案例：一个或多个节点不符合约束

SHACL 报告本身是 RDF 数据，以 SST NamedGraph 返回。通过
`result.Report.RdfWrite(writer, sst.RdfFormatTurtle)` 可以写成 Turtle。
数据违反约束时返回报告，错误为 nil；如果验证操作本身失败，则返回错误，不返回报告。

以下报告均来自实际执行。为了方便阅读，只调整了前缀别名、Blank Node 标签、空白和
Turtle 简写，每行只展示一条 Triple。报告 UUID 保留此次运行的真实值，每次新调用
都会产生新的 UUID。Blank Node 标签和结果顺序不是稳定的 API 标识。
所有案例共用以下前缀：

```turtle
@prefix data: <urn:uuid:92500000-0000-0000-0000-000000000001#> .
@prefix shapes: <urn:uuid:92500000-0000-0000-0000-000000000002#> .
@prefix rdf: <http://www.w3.org/1999/02/22-rdf-syntax-ns#> .
@prefix xsd: <http://www.w3.org/2001/XMLSchema#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix sh: <http://www.w3.org/ns/shacl#> .
```

### 单个目标节点：缺少值、合法值、错误 datatype

下面三个输入分别运行，使用同一组 Shapes，对应
[shacl_report_examples_test.go](shacl_report_examples_test.go) 中的
`TestSHACLReportSingleFocusNode`：

```turtle
shapes:Shape a sh:NodeShape .
shapes:Shape sh:targetNode data:Root .
shapes:Shape sh:property shapes:LabelShape .
shapes:LabelShape a sh:PropertyShape .
shapes:LabelShape sh:path data:label .
shapes:LabelShape sh:minCount 1 .
shapes:LabelShape sh:maxCount 1 .
shapes:LabelShape sh:datatype xsd:string .
```

**缺少 label。** 输入：

```turtle
data:Root a data:Thing .
```

实际报告：

```turtle
@prefix report: <urn:uuid:366f865f-65eb-4bb0-90d4-32eae23c6847#> .

<urn:uuid:366f865f-65eb-4bb0-90d4-32eae23c6847> a owl:Ontology .
report:report a sh:ValidationReport .
report:report sh:conforms false .
report:report sh:result _:result .

_:result a sh:ValidationResult .
_:result sh:focusNode data:Root .
_:result sh:resultPath data:label .
_:result sh:resultSeverity sh:Violation .
_:result sh:sourceConstraintComponent sh:MinCountConstraintComponent .
_:result sh:sourceShape shapes:LabelShape .
```

`focusNode` 指出 Root，`resultPath` 指出 label，MinCount 表示违反最小数量要求。
因为没有值，所以没有 `sh:value`。`sh:sourceShape shapes:LabelShape` 直接指向
输入中有名称的属性 Shape。`shapes:Shape` 是选择 Root 的外层 NodeShape；
`shapes:LabelShape` 才是定义 label 约束、产生这条违反结果的属性 Shape。
报告保留它的完整 IRI，可以直接在原始 Shapes 图中找到它，无需依靠 Blank Node
标签对应。报告没有复制该 Shape 的完整定义。报告中的结果节点仍然匿名，因为它们
表示具体的检查结果，不是属性 Shape 定义。

**合法 label。** 输入：

```turtle
data:Root data:label "Alice" .
```

实际报告：

```turtle
@prefix report: <urn:uuid:4aa60648-f7d1-488f-a9b6-6efe7a3b5fec#> .

<urn:uuid:4aa60648-f7d1-488f-a9b6-6efe7a3b5fec> a owl:Ontology .
report:report a sh:ValidationReport .
report:report sh:conforms true .
```

没有违反约束，因此没有任何 `sh:result` Triple。

**错误 datatype。** 输入：

```turtle
data:Root data:label 42 .
```

实际报告：

```turtle
@prefix report: <urn:uuid:0f7e87b6-e2ce-45d2-9ec2-37d6bc44bbac#> .

<urn:uuid:0f7e87b6-e2ce-45d2-9ec2-37d6bc44bbac> a owl:Ontology .
report:report a sh:ValidationReport .
report:report sh:conforms false .
report:report sh:result _:result .

_:result a sh:ValidationResult .
_:result sh:focusNode data:Root .
_:result sh:resultPath data:label .
_:result sh:resultSeverity sh:Violation .
_:result sh:sourceConstraintComponent sh:DatatypeConstraintComponent .
_:result sh:sourceShape shapes:LabelShape .
_:result sh:value 42 .
```

Datatype 指出违反的约束，`sh:value 42` 给出不符合要求的值。
这几次执行没有产生 `sh:resultMessage`，适配器不会自行编造消息。

### 一次验证包含多个目标节点

可运行的回归用例是
[shacl_report_examples_test.go](shacl_report_examples_test.go) 中的
`TestSHACLReportMultipleFocusNodes`。

数据 NamedGraph 的主体内容：

```turtle
data:Alice a data:Person .
data:Bob a data:Person .
data:Bob data:label 42 .
data:Carol a data:Person .
data:Carol data:label "Carol" .
data:Dave a data:Person .
data:Dave data:label "Dave" .
data:Dave data:label "David" .
```

Shapes NamedGraph 的主体内容：

```turtle
shapes:PersonShape a sh:NodeShape .
shapes:PersonShape sh:targetClass data:Person .
shapes:PersonShape sh:property shapes:LabelShape .
shapes:LabelShape a sh:PropertyShape .
shapes:LabelShape sh:path data:label .
shapes:LabelShape sh:minCount 1 .
shapes:LabelShape sh:maxCount 1 .
shapes:LabelShape sh:datatype xsd:string .
```

通过 Turtle 导入 SST 时，还需声明对应 NamedGraph 的根节点：

```turtle
<urn:uuid:92500000-0000-0000-0000-000000000001> a owl:Ontology .
<urn:uuid:92500000-0000-0000-0000-000000000002> a owl:Ontology .
```

第一条声明放入数据输入，第二条声明放入 Shapes 输入，各自使用上述公共前缀。

| 节点 | 数据情况 | 实际结果 |
| --- | --- | --- |
| Alice | 没有 label | 一条 MinCount 违反结果 |
| Bob | label 为 42 | 一条 Datatype 违反结果，错误值为 42 |
| Carol | label 为 "Carol" | 合法，没有违反结果 |
| Dave | label 为 "Dave" 和 "David" | 一条 MaxCount 违反结果，没有 value 字段 |

实际报告，配合上述公共前缀阅读：

```turtle
@prefix report: <urn:uuid:1e310e7b-45f7-443b-925e-ae2cc27bb2eb#> .

<urn:uuid:1e310e7b-45f7-443b-925e-ae2cc27bb2eb> a owl:Ontology .
report:report a sh:ValidationReport .
report:report sh:conforms false .
report:report sh:result _:bobResult .
report:report sh:result _:aliceResult .
report:report sh:result _:daveResult .

_:bobResult a sh:ValidationResult .
_:bobResult sh:focusNode data:Bob .
_:bobResult sh:resultPath data:label .
_:bobResult sh:resultSeverity sh:Violation .
_:bobResult sh:sourceConstraintComponent sh:DatatypeConstraintComponent .
_:bobResult sh:sourceShape shapes:LabelShape .
_:bobResult sh:value 42 .

_:aliceResult a sh:ValidationResult .
_:aliceResult sh:focusNode data:Alice .
_:aliceResult sh:resultPath data:label .
_:aliceResult sh:resultSeverity sh:Violation .
_:aliceResult sh:sourceConstraintComponent sh:MinCountConstraintComponent .
_:aliceResult sh:sourceShape shapes:LabelShape .

_:daveResult a sh:ValidationResult .
_:daveResult sh:focusNode data:Dave .
_:daveResult sh:resultPath data:label .
_:daveResult sh:resultSeverity sh:Violation .
_:daveResult sh:sourceConstraintComponent sh:MaxCountConstraintComponent .
_:daveResult sh:sourceShape shapes:LabelShape .
```

返回的是**一份 ValidationReport，包含三条 ValidationResults**，不是三份报告。
`sh:conforms false` 表示此次验证整体不符合约束。每条 `sh:result` 指向一个结果
节点；该结果的 `sh:focusNode` 指出具体出错的输入节点。这里使用有名称的
`shapes:LabelShape`，方便找到对应约束。Dave 产生一条数量违反结果，并不是两个
label 各产生一条结果。

结果数量通常不等于不合法节点数量：同一个节点可以同时违反多个约束，产生多条
结果。本例恰好是三个不合法节点，每个违反一个约束。Carol 也经过验证，但不会出现在
违反结果列表中。

回归测试精确断言：共有三条结果、conforms 为 false、完整的节点与约束类型对应
关系如上表、所有结果路径均为 label、sourceShape 均为 LabelShape、Bob 的错误值
为 42、Alice 和 Dave 没有 value。公共报告断言还检查原生报告完整 RDF 保真性，
以及导出为 Turtle 后可以重新解析。测试不依赖结果顺序。

```powershell
go test ./tools/validate -run '^TestSHACLReportMultipleFocusNodes$' -v
```


## 数字 Shape 参数保护

v0.7.0 的内部 `parseInt` 仍会把非法整数词法形式转换成零。如果不提前检查，
`sh:minCount "not an integer"` 可能被静默接受，使数据通过验证。

适配器在验证前检查 `minCount`、`maxCount`、`minLength`、`maxLength`、
`qualifiedMinCount` 和 `qualifiedMaxCount`。每个参数必须恰好有一个非负
`xsd:integer` 值，并且能够用引擎的 Go `int` 表示。
错误包装 `ErrInvalidSHACLShape`，并指出具体主体和参数。

这是一项针对性的保护，**不是完整的 Shapes 格式合法性验证**。
引擎默认也启用 SHACL-SPARQL 和 SHACL 1.2；本适配器没有启用高级功能。
Core 适配器测试不能证明 SST 已完整支持这些扩展。

## 运行文档中的每个案例

在 `D:\Codes\sst` 根目录运行以下命令。这些都对应真实 Go 测试，不是伪代码。
`-v` 显示子用例名称和日志中的 Turtle 报告；`-count=1` 禁用成功结果缓存，
确保每次重新执行。报告案例均使用有名称的属性 Shape，并打印实际导出的报告：

```powershell
Set-Location D:\Codes\sst
go test ./tools/validate -run '^TestSHACLReportSingleFocusNode$/^missing$' -v -count=1
go test ./tools/validate -run '^TestSHACLReportSingleFocusNode$/^valid$' -v -count=1
go test ./tools/validate -run '^TestSHACLReportSingleFocusNode$/^wrong_datatype$' -v -count=1
go test ./tools/validate -run '^TestSHACLReportMultipleFocusNodes$' -v -count=1
```

这四个报告案例对应
[shacl_report_examples_test.go](shacl_report_examples_test.go)。
测试加载文档中的数据和 Shapes，断言结果，再导出报告。使用公共报告检查函数的
验证用例也会输出真实 Turtle。每次运行的 UUID、自动生成的前缀别名、Blank Node
标签和结果顺序可能不同；断言比较的是 RDF 内容。

文档中描述的回归和保真场景与测试代码一一对应：

| 文档案例 | 实际测试名／子用例 | 源文件 |
| --- | --- | --- |
| 合法字符串 | `TestBasicConstraints/valid_string` | [shacladapter_test.go](shacladapter_test.go) |
| 缺少 label | `TestBasicConstraints/missing_value` | [shacladapter_test.go](shacladapter_test.go) |
| 错误 datatype | `TestBasicConstraints/wrong_datatype` | [shacladapter_test.go](shacladapter_test.go) |
| 带语言标签字符串 | `TestBasicConstraints/language_string_is_not_xsd_string` | [shacladapter_test.go](shacladapter_test.go) |
| label 值过多 | `TestBasicConstraints/too_many_values` | [shacladapter_test.go](shacladapter_test.go) |
| 共享／嵌套 Blank Nodes | `TestSharedAndNestedBlankNodes` | [shacladapter_test.go](shacladapter_test.go) |
| Collections | `TestCollections` | [shacladapter_test.go](shacladapter_test.go) |
| 空 Collection | `TestEmptyCollection` | [shacladapter_test.go](shacladapter_test.go) |
| 类／逻辑列表 | `TestTargetsAndLogicalList` | [shacladapter_test.go](shacladapter_test.go) |
| 显式参考图 | `TestSelectedReferenceGraph` | [shacladapter_test.go](shacladapter_test.go) |
| Blank Node 作用域 | `TestBlankNodeScopes` | [shacladapter_test.go](shacladapter_test.go) |
| 非法数字参数（24 个子用例） | `TestSHACLMalformedNumericParameters` | [shacladapter_test.go](shacladapter_test.go) |
| 数字溢出 | `TestSHACLNumericParameterOverflow` | [shacladapter_test.go](shacladapter_test.go) |
| 上下文取消 | `TestSHACLCancelled` | [shacladapter_test.go](shacladapter_test.go) |
| 无效输入 | `TestSHACLInvalidInput` | [shacladapter_test.go](shacladapter_test.go) |
| 同构比较器正反例 | `TestSHACLGraphIsomorphismOracle` | [shaclfidelity_test.go](shaclfidelity_test.go) |
| 环／不同 Blank Nodes | `TestSHACLInputCyclesAndDistinctBlankNodes` | [shaclfidelity_test.go](shaclfidelity_test.go) |
| 完整报告字段与嵌套详情（人工构造报告） | `TestSHACLReportAllFieldsAndNestedDetails` | [shaclfidelity_test.go](shaclfidelity_test.go) |
| 隐含 NamedGraph Ontology 验证目标 | `TestSHACLNamedGraphOntologyTarget` | [shaclfidelity_test.go](shaclfidelity_test.go) |
| 十种通过 API 构造的数字 Literal 类型 | `TestSHACLProgrammaticLiteralDatatypes` | [shaclfidelity_test.go](shaclfidelity_test.go) |
| W3C Core 引擎 | `TestSHACLW3CCoreEngine` | [shaclw3c_test.go](shaclw3c_test.go) |
| W3C Core SST 适配器 | `TestSHACLW3CCoreAdapter` | [shaclw3c_test.go](shaclw3c_test.go) |

运行整个测试时使用 `-run '^测试名$'`。表中带斜线的测试应分别匹配测试名和
子用例名，例如：

```powershell
go test ./tools/validate -run '^TestBasicConstraints$/^too_many_values$' -v -count=1
go test ./tools/validate -run '^TestCollections$' -v -count=1
go test ./tools/validate -run '^TestSHACLW3CCoreAdapter$/^core$/^node$/^closed-001.ttl$' -v -count=1
go test ./sst -run '^TestRdfTypeAbbreviationOnlyInPredicatePosition$' -v -count=1
go test ./tools/validate -run '^$' -bench '^BenchmarkAdapter$' -benchtime=100ms -benchmem -count=1
```

closed-001 命令运行发现 rdf:type 写出错误的官方用例。
[../../sst/rdfwrite_type_test.go](../../sst/rdfwrite_type_test.go) 中的独立测试
检查 rdf:type 在主体、谓词和对象三个位置的写出。
最后一条是性能基准测试，只测量性能，不打印验证报告。

“完整报告字段与嵌套详情”测试人工构造引擎报告，检查报告转换，不代表这些字段
由一次真实约束验证全部产生。同构比较器测试检查的是测试辅助工具，也不是 SHACL
执行。无效输入和错误处理用例预期没有报告。已知不支持的官方适配器用例输出 SKIP
及原因，不能视为通过，也不会产生验证报告。官方原始输入和预期报告位于
[testdata/w3c/core](testdata/w3c/core)。


## 回归用例

下表中的测试位于 `shacladapter_test.go`。基础 Shape 以 Root 为目标，要求 label
的 `minCount` 为 1、`maxCount` 为 1、datatype 为 `xsd:string`。

| 测试 | 输入与约束 | 预期输出／断言 |
| --- | --- | --- |
| 基础／合法字符串 | Root 的 label 为 Alice | conforms 为 true；零条结果 |
| 基础／缺少属性 | Root 没有 label | 一条 MinCount 违反结果 |
| 基础／错误 datatype | Root 的 label 为 42 | 一条 Datatype 违反结果 |
| 基础／带语言标签字符串 | Root 的 label 为 Alice@en | 一条 Datatype 违反结果；langString 与 string 不同 |
| 基础／值过多 | Root 的 label 为 Alice 和 Bob | 一条 MaxCount 违反结果 |
| 共享／嵌套 Blank Nodes | Root 和 Other 共享 child；child 引用 inner；只有 inner 有 name | 共享 child 上有一条 MinCount 违反结果；Origins 映射回原始节点 |
| Collections | 共享 `(One One (Two "nested"))`；LiteralCollection 为 `(1 2)` | 保留共享列表头、顺序、重复和嵌套成员；整数成员约束通过；字符串约束产生两条 Datatype 违反结果；仅允许 IRI 成员的列表约束拒绝嵌套列表 |
| 空 Collection | Root 的 items 为 ()；列表成员路径 minCount 为 1 | 保留 rdf:nil；一条 MinCount 违反结果 |
| 类／逻辑列表 | Sub 是 Base 的子类；targetClass 为 Base；label 允许 string 或 langString | 带语言标签的字符串通过；整数产生一条 Or 违反结果 |
| 显式参考图 | Child 的类型和超类信息位于参考图 | 不传参考图时有一条 Class 违反结果；传入后无违反结果 |
| Blank Node 作用域 | 两个图均使用 Turtle 标签 same | 转换后仍是不同节点 |
| 非法数字参数 | 六个参数分别测试非数字字符串、datatype 错误的数字字符串、负整数、两个值 | 共 24 种情况均返回 ErrInvalidSHACLShape，结果为 nil |
| 数字溢出 | 引擎边界接收到过大的 xsd:integer | 返回 ErrInvalidSHACLShape；SST 的 Turtle 读取器会更早拒绝这种输入 |
| 上下文取消 | 调用前已取消上下文 | 返回 context.Canceled，结果为 nil |
| 无效输入 | 数据 NamedGraph 为 nil | 返回错误，结果为 nil |

Turtle 测试输入分别由 SST 和 goRDFlib 独立解析。转换后的数据、Shapes 和参考图
必须 RDF 同构：比较使用全图 Blank Node 一一映射，并精确比较 IRI 和 Literal，
包括 datatype 和语言标签。通过 API 构造的 Collections 和十种数字 Literal 类型
有单独编写的预期 Turtle；参考图合并结果也按完整图检查。
这些测试输入使用规范的数字词法形式。SST 的 Turtle 导入器现在会保留已支持的
整数 datatype，并按 XSD 检查其取值范围。decimal 转 Double 的旧有转换，以及
数字词法形式的规范化仍然存在；目前尚未实现精确的 decimal 存储。

成功返回的原生报告会导出为 Turtle，再用外部解析器重新读取。完整报告图与独立
构造的预期 RDF 比较，覆盖引擎结果字段、可选字段缺省、messages、递归 details、
共享节点和 Blank Node 路径定义。另有单独编写的预期 Turtle 报告，覆盖
Warning/Info/Violation、带语言标签和转义字符的消息、多条结果、两层 details，
以及最深层 detail 中的 Blank Node 反向路径。

同构比较器自身也有正反例，覆盖节点重命名、Triple 重排、环、不连通分量、共享关系
变化、节点数相同但不同构的环、成员重排和重复、datatype、语言标签及额外 Triple。
它是用于小型测试输入的辅助工具，不是生产环境的规范化算法。

这些断言发现转换遗漏了 NamedGraph 隐含的 `rdf:type owl:Ontology` Triple。
适配器现在显式补入该 Triple，并将 NamedGraph 节点记录到 Origins。
以 `owl:Ontology` 为 targetClass 的回归测试要求在图 IRI 上出现一条 MinCount
违反结果，证明该节点确实成为验证目标。

```powershell
go test ./tools/validate
go vet ./tools/validate
go test ./tools/validate -run '^$' -bench '^BenchmarkAdapter$' -benchtime=100ms -benchmem
```

## W3C SHACL Core 验证

`shaclw3c_test.go` 执行七个官方 Core 分类清单选出的全部用例。固定快照包含
98 个用例，共 121 个 Turtle 文件，包括清单和辅助输入，约 225 KiB。
这些文件通过一次压缩包下载获取，并非逐个下载。
来源信息和上游许可证保留在 [testdata/w3c/README.md](testdata/w3c/README.md)。

goRDFlib v0.7.0 模块包含 W3C 测试执行代码，但没有分发该代码所需的 SHACL
测试数据目录，因此仅依赖引擎模块无法获得这些输入。也可以单独检出测试数据仓库，
或者在测试前准备固定版本、校验哈希的压缩包；本地快照使普通 CI 测试可复现，
并且不依赖网络访问。

2026-10-23 的实际执行结果：

| 测试 | 通过 | 明确不支持 | 验证范围 |
| --- | ---: | ---: | --- |
| `TestSHACLW3CCoreEngine` | 98 | 0 | 官方原始输入直接交给 goRDFlib v0.7.0 |
| `TestSHACLW3CCoreAdapter` | 76 | 22 | SST 导入、图转换、验证和原生报告导出 |

引擎测试将 conforms、结果数量和必需结果字段与官方预期报告比较，同时比较完整
路径表达式，包括序列顺序和嵌套运算。等价路径表达式可以使用不同 Blank Nodes：
官方 complex-002 的预期报告复制了输入中共享的一个子路径。
这种路径比较不证明全图 Blank Node 身份等价；原生报告另外使用前述完整 RDF
同构断言，检查引擎结果转换到 SST 时的信息保留情况。

适配器测试先移除 manifest/action/expected-report 测试框架元数据，保留语义 IRI。
先直接运行引擎，确认提取后仍得到官方预期结果，再显式添加 SST 要求的 NamedGraph
Ontology 声明。验证前，完整转换后的数据和 Shapes 图必须与提取出的输入加这些声明
相匹配。如果 SST 导入改变了输入，就将该用例明确归为不支持，避免在含义已变化的
数据上静默进行验证。

22 个不支持的用例逐项记录在
[adapter-limitations.json](testdata/w3c/adapter-limitations.json)：8 个无法导入，
包括不支持的 datatype 或非法数字词法形式；8 个与 SST 的 IRI 所属规则冲突；
6 个在导入后不能精确保留 RDF Term 或结构，数字 datatype 规范化是其中一种情况。
这些是完整 SST 流程的限制，不是 SHACL 引擎的 22 次验证失败。

出现新的限制或限制分类变化会使 CI 失败。原先不支持的用例开始通过时，也需要审查
并将它从基线中删除。缺少测试文件或清单数量变化同样会导致测试失败；不支持的用例
会明确跳过，不计入通过数量。

官方 `core/node/closed-001.ttl` 用例发现了一个 RDF 写出错误：
`sh:resultPath rdf:type` 被导出为 `sh:resultPath a`。Turtle 的 `a` 缩写只能用于
谓词位置。写出器现在只在谓词位置将 `rdf:type` 缩写为 `a`，主体和对象位置保留
IRI。独立回归测试检查这三个位置，官方适配器用例则检查报告导出。

```powershell
go test ./tools/validate -run '^TestSHACLW3CCore' -v
```

languageIn-001 用例在语言标签存储修复后已通过，已从限制清单移除。
剩余六个保真度用例涉及 decimal 转换。

## Issue #925 的剩余范围

#925 要求支持 SHACL Core 第 2–4 节，
输入数据 NamedGraph 和 Dictionary Shapes NamedGraph，并在独立 Stage 中返回
原生报告。本次接入提供转换和执行 API，但单凭这些工作还不能证明完整符合标准，
也不能据此关闭该问题。

宣布完整支持前，还需解决或明确界定 22 个不支持的官方用例，验证真实 Dictionary
Shapes，定义导入图／schema 图的验证范围，并扩展非法和递归 Shapes 的测试。
此前 v0.1.6 的上游 W3C 测试尝试因模块下载不含测试数据而执行了零个用例，不能作为
v0.7.0 符合标准的证据。
添加 Shapes 缓存之前，需要测量真实业务数据下的性能和峰值内存。
此前 v0.1.6 的基准测试数字不是 v0.7.0 的测试结果。

参考资料：[SHACL Recommendation](https://www.w3.org/TR/shacl/)、
[goRDFlib v0.7.0](https://github.com/tggo/goRDFlib/tree/v0.7.0)。
