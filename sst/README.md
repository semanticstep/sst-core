# Semantic STEP Technology - SST API

## Literal datatype support

SST provides native storage for 21 XSD datatypes, including exact `xsd:decimal`,
calendar `xsd:date`, arbitrary-precision `xsd:integer`, and its four
sign-restricted derived datatypes. Language-tagged text uses the separate
`rdf:langString` datatype through `sst.LangString`.

### Construction examples

The examples use these imports.

```go
import (
    "github.com/semanticstep/sst-core/sst"
    _ "github.com/semanticstep/sst-core/vocabularies/dict"
    "github.com/semanticstep/sst-core/vocabularies/xsd"
)
```

Construction examples are documented next to the public Literal type declarations
and appear in Go documentation and editor hover information.

- Text, language-tagged text, Boolean, fixed-width integers, and floating-point
  values. [Literal definitions](literals.go)
- Exact decimal values with checked construction. [Decimal](literals.go)
- Arbitrary-precision integers with int64 and decimal-text inputs. [Integer](literals.go)
- Date, DateTime, DateTimeStamp, and all four sign-restricted integer datatypes,
  including their checked constructors and value constraints. [TypedString](literals.go)

The executable round-trip test lists all supported types and checks scalar
Literals, LiteralCollections, and mixed TermCollections through SST, Turtle, and
TriG. [TestSupportedLiteralRoundTrip](../sst_test/literal_roundtrip_test.go)

### Checked construction and value handling

Use checked constructors when accepting decimal or calendar values from callers.

```go
amount, err := sst.NewDecimal("12345678901234567890.123456789")
if err != nil {
    return err
}
date, err := sst.NewTypedString("2026-02-25", xsd.Date)
if err != nil {
    return err
}
node.AddStatement(amountPredicate, amount)
node.AddStatement(datePredicate, date)
```

Decimal stores its legal lexical form and exact decimal value. Date retains its
optional timezone. `TypedStringOf` preserves raw lexical forms, while
`NewTypedString` validates Date, DateTime, DateTimeStamp, positiveInteger,
nonNegativeInteger, negativeInteger, and nonPositiveInteger. Native SHACL uses
the same calendar and integer value-space rules.

`sst.Integer` is an immutable, arbitrary-precision structure whose zero value
represents zero. `NewInteger` parses decimal text and returns `(Integer, error)`
for every magnitude. `IntegerOf` constructs an Integer from an int64.

```go
small := sst.IntegerOf(42)
large, err := sst.NewInteger("123456789012345678901234567890")
if err != nil {
    return err
}
node.AddStatement(integerPredicate, small)
node.AddStatement(integerPredicate, large)
```

This changes the former Go `type Integer int64` API. Migrate `sst.Integer(n)`
to `sst.IntegerOf(int64(n))` for machine integers. Use `value.String()` for
canonical decimal text, `value.BigInt()` for an independent `*big.Int`, and
`value.Int64()` for an `(int64, bool)` result with an explicit range check.
Integer equality and map keys use the canonical mathematical value.
JSON encodes Integer as a number and accepts integer numbers or decimal strings
when decoding. Text encoding uses canonical decimal text.
`sst.Long` represents the separate, int64-bounded `xsd:long` datatype.

RDF import now preserves `xsd:decimal`, including bare Turtle values such as
`12.50`. Callers requiring `xsd:double` can express that datatype explicitly or
use Turtle exponent notation such as `12.50e0`. An RDF Collection containing both
Decimal and Double members becomes a TermCollection so both datatypes survive.
Homogeneous Literal members can use a LiteralCollection.

Decimal and Date use the existing reserved SST-1.0 kinds 3 and 7. The four
sign-restricted integer types use reserved kinds 27–30. Integer values in the
int64 range retain kind 4 and its signed varint encoding. Larger Integer values
use kind 33 with canonical decimal text. Old Integer data reads exactly into the
new structure and rewrites with the same Integer bytes.
Both the SST header and reversible Diff marker retain their current versions.
A client and server containing these new Literal codecs are required to exchange the new
types. Older readers continue to read the types they implement and report an
unsupported Literal kind when encountering these new types. Previously stored
Double values retain their datatype. Exact decimal digits already lost through
historical floating-point conversion require recovery from the original source.

## Abstract

SST is based on the W3C **Semantic Web** standards **RDF**, **RDFS** and **OWL**
with **Turtle** (*.ttl files) as the main exchange respectively representation format.
However, unlike other general purpose tools in this field, the goal of SST is not
to support all possible usages of these W3C standards. Instead, the focus of SST
is to effectively support the integration of industrial product data similar to what
is defined in:
* **STEP**, the STandard for the Exchange of Product model data, ISO 10303 series;
* **Oil & Gas**, the standard for "Integration of life-cycle data for process plants
  including oil and gas production facilities”, ISO 15926 series.

### Specific RDF handling
To achieve these goals, the RDF handling in SST is optimized and constrained as follows:
* All *IRI subjects* defined in a *NamedGraph* are composed of a *base IRI* for the *NamedGraph*
  and a *fragment* to indicate the subject node within the NamedGraph.
  This also enforces that the IRI subject is "owned" by the NamedGraph.
  Note that this "ownership" is not enforced by the RDF standard, but is in fact common usage.
* SST is extensively using **UUID**s (Universally unique identifier) for all kind of application data.
  *Random* UUIDs (type 4) usages are to ensure that not two UUID in different places are by accident identical.
  When the same UUID is used in different places the same concept is meant.
  * *Random* UUIDs are used for the *base IRI* of application data in the form of a **UUID-URN**.
    This is to also ensure that the data itself does not declare any kind of owner or location to where the data belongs to.
    Example:
    `urn:uuid:0062e750-abd3-5c7e-adfe-3486fe2fc699`
  * *Random* UUIDs are also used for the fragments of IRI nodes
    Example:
    `urn:uuid:0062e750-abd3-5c7e-adfe-3486fe2fc699#65787e4e-810f-441a-bf46-71a4fec1491e`
  * *Namespace name-based* UUIDs (type 3 and 5) are used to provide a hash for the content and is used for *blank nodes* and *collections*.
* Blank nodes can also be used for predicates. In the W3C recommendation "RDF 1.1 Concepts and Abstract Syntax"
  this extended used is documented under "Generalized RDF Triples, Graphs, and Datasets".
* A **NamedGraph** can directly be based on other *NamedGraphs* by using *owl:import*.
  A **default** NamedGraph together with all imported *NamedGraph*, directly and indirectly,
  form together a **Dataset**. A *Dataset* and its *default NamedGraph* are identified by the same *base IRI*.
* SST stores all RDF data internally in a special binary format that is optimized for processing speed
  and memory consumption. For this the binary data is normalized with strict ordering in all places.
  This also enables very fast calculate of differences between similar files.

### SST Repositories with revision control, using GIT concepts
SST tracks changes of RDF data in an **SST Repository** similar to the capabilities of the revision control system **GIT**.
While *GIT* is using SHA1 for all hash calculation and identification, SST uses SHA256.
While *GIT* can manage any kind of files, an *SST Repository* manages only *binary NamedGraph* files.
The main concepts of an *SST Repository* are:
* **NamedGraphRevision** which is a particular revision of a *binary NamedGraph* that is identified by a SHA256
* **DatasetRevision** that is a revision of a *Dataset*, that identifies
  the default *NamedGraph* and all imported *NamedGraph*s (directly and indirectly) as *NamedGraphRevision*s
* **Commits** that identify who, when and why one or several *DatasetRevision*s have been modified, and what are the parent *commits*.
* An *SST Repository* can either exist
  * on a local computer and be accessed from a local application through the SST API
  * or be hosted on a server computer and be accessed through the **SST Protocol** from another SST client
  * an application can also access a remote *SST Repository* through the SST API
    without the need for a local SST Repository (this capability is not available for GIT).
* Data can arbitrarily be replicated between *SST Repositories* without any loss of consistency.
  This replication might be for all stored data in another repository, or only for some NamedGraphs or some of the history (Commits).

### SST Ontologies
SST comes with a set of pre-defined higher level ontologies. 
These are in hierarchical order:
* the *Fundamental Ontologies* are: 
  * RDF and RDFS for the basic concepts
  * OWL 2 for the logical layer
  * XSD for the datatypes defined in the XML-Schema
  * SSMETA that contains definitions to direct details to the SST-Core on how to operate
  * SKOS, the Simple Knowledge Organization System Reference
  * SH to represent SHACL data model constraints; no yet implemented
* the *Application Independent Ontologies* are on top of the fundamental ontologies:
  * LCI "Live Cycle Integration" that is derived from the ontology defined in ISO/TS 15926-12 to support the concepts defined in the data model of ISO 10303-2
  * Quantities & Units as defined in ISO 80000
  * Country codes as defined in ISO 3166
  * Currency codes as defined in ISO 4217
* the "STEP Specific Ontologies" are on top of the Application Independent Ontologies:
  * ssrep for all STEP definitions on "representation", based on ISO 10303-43. This includes geometry, topology, presentation/styling, kinematics and others
  * sso for the STEP PDM (Product Data Management) concepts
  * eed for Schematic Diagrams
* Reference data
  * IEC Common Data Dictionary as defined in IEC 61360 (draft)
  * ... more reference data sources to be added over time


### SST Compiler, late & early binding

Like other RDF tools the SST API provides support of arbitrary ontologies 
by using the URI of the referenced resources that are provided as STRING to the API methods. 
This is called **late binding** because only when running an application the API can check if the provided string is valid.

SST provides special support for the above listed SST Ontologies by using the SST Compiler. 
Primarily the SST Compiler is converting an SST Ontology (provides as ttl file) into corresponding GO code, 
so that the concepts defined in an ontology are directly accessible as GO elements. 
This is called **early binding**; meaning that already at the GO compile time of an SST application 
basic consistency with the referenced ontology elements can be checked.

Example: 
In the "RDF Schema vocabulary" the concept __<http://www.w3.org/2000/01/rdf-schema#label>__ is defined. 
In a Turtle (ttl) file this is typically abbreviated as __rdfs:label__.
In SST early binding it is sufficient to use the GO code __ssrdfs.Label__ for the same concept. 

SST does not rely on any extensice inferencing that is otherwise needed when using OWL. 
This is achieved by another output of the SST Compiler that is generating efficient data structures to
dynamically provide answers about:
* hierachy of rdfs:subClassOf in combination with rdf:type
* hierachy of rdsf:subPropertyOf in combination with with owl:inverseOf


### API
The **SST API** is the default API to access and manipulate data in an *SST Repository*.
It is written in the GO programming language (Golang) and also allows importing and exporting from/to other formats
such as *RDF-Turtle* and STEP.



## Terms and Definitions

The **Resource Description Framework
([RDF 1.1 Concepts and Abstract Syntax](https://www.w3.org/TR/rdf11-concepts/))
provides essential definitions that are essential for the understanding of SST:
* **RDF Graph**:a sets of subject-predicate-object triples
* **Triple**: consisting of a **subject**, **predicate** and **object** element
  that are either IRIs, blank nodes, or datatyped literals
* **IRI**: Internationalized Resource Identifier
* IRIs with **Fragment Identifiers**, or in short "fragment"
* **literal** and literal value
* **blank node**
* RDF datasets, consisting of one default graph and zero or more named graph

SST used in addition the following terms:
* **IBNode** that is either an IRI node or a blank node
* **Dataset** that is an RDF dataset identified by an IRI and consisting
  of a default graph that is typically importing other named graph

## Overview



SST organises RDF/OWL data in memory as follows:

* an **RDF graph** consists of RDF triples

* **RDF triples** consists of the three parts **subject**, **predicate** and **object**
  where subject and predicate are always of type IBNodes
  while the object might be an **IBNode**, **Literal** or **Collection**.

* Literal positions in all written TermCollections use `(F,N)`, where
  `N` is the file dictionary's node count. The IRI `rdf:first` is an ordinary Node
  member. The SST-1.0 header stays unchanged. Old `(F,F)` Literal positions remain
  readable and are rewritten with `N`, so their bytes and Hashes can change.

* an IBNode is either an **IRI node** or a **blank node**.

* an IBNode

* the SST **triplex structure** allows traversing of the RDF triples that makes up an RDF graph
  in any direction,
  either starting from the subject, predicate or object if it is an IBNode.

* an IBNode

* an IBNode together with all triples with this IBNode as subject
  are owned by the NamedGraph of which the IBNode is a fragment of.
  All RDF triples together with the used Literals, Collections and blank nodes are owned
  by the NamedGraph that also owns the subject

* IBNodes, Literals and Collections are stored within a **NamedGraph**
  that is "owning" these objects. The owning NamedGraph

* Every **NamedGraph** is the default RDF Graph for a corresponding *Dataset*
  in a one to one relationship.
  A *Dataset* and its default *NamedGraph* are identified by a IRI.

* A *NamedGraph* can import other *NamedGraph* with **owl:import**.
  A default *NamedGraph* together with all imported (directly and indirectly)
  other *NamedGraphs* form together a **Dataset**.

* An **SST Repository** stores revisions of *Datasets* and *NamedGraphs*
  together with corresponding **Commit**s by which these
  *Datasets* and *NamedGraphs* have been created.

* A revision of a *Dataset* together with
  the revision of its corresponding default NamedGraph
  and all imported other NamedGraphs (directly and indirectly)
  are made available in memory as a **Stage**.
  The data in a Stage can be modified and then stored by a commit 
  as new revisions of *Datasets* and *NamedGraphs* in the SST Repository that is linked to the Stage.

SST organises RDF/OWL data in an SST Repository as follows:

* a binary NG-SST file stores a particular revision of a NamedGraph
  together with all RDF triples
  Binary NG-SST files are self-contained and include all references to other NamedGraphs.
  Binary NG-SST files are identified by their SHA256 key.

* A commit contains:
  * a timestamp when the data was created or changed
  * the identity of the committer and author of the data
  * a comment describing the changes or reasons of the commit
  * the affect *Dataset* revisions

* Change history is recorded by commits that are chained with each other by parent Commits.
  A Commit might have 0, 1 or several parent Commits.
  If there is no parent Commit, then newly created *Datasets* are identified.
  If there is a single parent Commit, then simple modifications of the affected *Datasets* are identified.
  If there are several parent Commits, two different cases might happen:

  * the Commits are on different *Datasets*. .... TBD
  * the Commit represents a **Merge** actions of two or more revisions.
    ISSUE? what if adding a new import

The Commit DAG of one Dataset can be traversed with `Dataset.CommitHistoryPage`. With no start Hashes, traversal begins
at all Branch and unnamed Commit references. Supplying one or more Commit Hashes in `DatasetHistoryOptions.Starts`
restricts traversal to those roots. The result is breadth-first from newest to oldest, contains each Commit once, and
follows only the parent links belonging to the receiver Dataset. It reads lightweight entries directly from BBolt
without loading DatasetRevision or NamedGraphRevision objects. The opaque cursor preserves the Dataset DAG frontier
across pages:

```go
page, err := dataset.CommitHistoryPage(ctx, sst.DatasetHistoryOptions{PageSize: 100})
branchPage, err := dataset.CommitHistoryPage(ctx, sst.DatasetHistoryOptions{
    Starts:   []sst.Hash{tip},
    PageSize: 100,
})
next, err := dataset.CommitHistoryPage(ctx, sst.DatasetHistoryOptions{
    PageSize: 100,
    Cursor:   page.NextCursor,
})
```

Each page costs one BBolt read transaction locally or one unary gRPC request remotely. A page contains only the
Commit Hash, DatasetRevision Hash, parent Commit Hashes, author, timestamp, and message for the receiver Dataset.

* Creating new *Datasets*, *NamedGraphs*, *IBNodes*, ... can be done
  in a **Stage** before the first Commit

