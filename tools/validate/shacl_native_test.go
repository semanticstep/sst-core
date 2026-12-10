// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/stretchr/testify/require"
	"github.com/tggo/goRDFlib/shacl"
)

const nativeCardinalityShapes = `
:PersonShape a sh:NodeShape .
:PersonShape sh:targetNode data:Alice .
:PersonShape sh:property :NameShape .
:NameShape a sh:PropertyShape .
:NameShape sh:path data:name .
`

const nativeMaxNameShapes = nativeCardinalityShapes + `
:NameShape sh:maxCount 1 .
`

const nativeNameShapes = nativeCardinalityShapes + `
:NameShape sh:minCount 1 .
`

// Import straight into SST; the adapter/converter is not part of this test path.
func readNativeTestGraph(t testing.TB, mode sst.TriplexMode, base, body string) sst.NamedGraph {
	t.Helper()
	prefixes := fmt.Sprintf(`
@prefix : <%s#> .
@prefix data: <%s#> .
@prefix sh: <http://www.w3.org/ns/shacl#> .
@prefix rdf: <http://www.w3.org/1999/02/22-rdf-syntax-ns#> .
@prefix rdfs: <http://www.w3.org/2000/01/rdf-schema#> .
@prefix xsd: <http://www.w3.org/2001/XMLSchema#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
<%s> a owl:Ontology .
`, base, dataBase, base)
	stage, err := sst.RdfRead(bufio.NewReader(strings.NewReader(prefixes+body)), sst.RdfFormatTurtle, sst.StrictHandler, mode)
	require.NoError(t, err)
	t.Cleanup(stage.Close)
	return stage.NamedGraph(sst.IRI(base))
}

type nativeExpectedRow struct {
	focus, source, severity string // Turtle Terms, independently specified by each test.
	path                    string // Defaults to data:name; explicit IRIs support real ontology rules.
	pathTriples             string // Optional expected definitions for shared Blank Node paths.
	component               string // Defaults to MinCountConstraintComponent for existing cases.
	messages                []string
	value                   string // Optional Turtle Term for sh:value.
	nodeShape               bool   // NodeShape results omit sh:resultPath.
}

// Compare the entire exported RDF graph, including expected sh:value and any
// unexpected Triple. Blank Node IDs and Triple order are compared by isomorphism.
func assertNativeReport(t *testing.T, result *NativeSHACLResult, rows ...nativeExpectedRow) *shacl.Graph {
	t.Helper()
	require.NotNil(t, result)
	t.Cleanup(result.Report.Stage().Close)
	require.Equal(t, len(rows) == 0, result.Conforms)
	var output bytes.Buffer
	require.NoError(t, result.Report.RdfWrite(&output, sst.RdfFormatTurtle))
	t.Logf("Actual native report:\n%s", output.String())
	actual, err := shacl.LoadTurtle(&output, "")
	require.NoError(t, err)
	var expected strings.Builder
	fmt.Fprintf(&expected, `
@prefix data: <%s#> .
@prefix shapes: <%s#> .
@prefix report: <%s#> .
@prefix sh: <http://www.w3.org/ns/shacl#> .
@prefix rdf: <http://www.w3.org/1999/02/22-rdf-syntax-ns#> .
@prefix xsd: <http://www.w3.org/2001/XMLSchema#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
<%s> a owl:Ontology .
report:report a sh:ValidationReport .
report:report sh:conforms %t .
`, dataBase, shapeBase, result.Report.IRI(), result.Report.IRI(), len(rows) == 0)
	for index, row := range rows {
		severity := row.severity
		if severity == "" {
			severity = "sh:Violation"
		}
		component := row.component
		if component == "" {
			component = "MinCountConstraintComponent"
		}
		path := row.path
		if path == "" {
			path = "data:name"
		}
		fmt.Fprintf(&expected, `
report:report sh:result _:r%d .
_:r%d a sh:ValidationResult .
_:r%d sh:focusNode %s .
_:r%d sh:sourceShape %s .
_:r%d sh:sourceConstraintComponent sh:%s .
_:r%d sh:resultSeverity %s .
`, index, index, index, row.focus, index, row.source, index, component, index, severity)
		if !row.nodeShape {
			fmt.Fprintf(&expected, "_:r%d sh:resultPath %s .\n", index, path)
		}
		if row.pathTriples != "" {
			expected.WriteString(row.pathTriples + "\n")
		}
		if row.value != "" {
			fmt.Fprintf(&expected, "_:r%d sh:value %s .\n", index, row.value)
		}
		for _, message := range row.messages {
			fmt.Fprintf(&expected, "_:r%d sh:resultMessage %s .\n", index, message)
		}
	}
	want, err := shacl.LoadTurtle(strings.NewReader(expected.String()), "")
	require.NoError(t, err)
	checkIsomorphic(t, want, actual)
	return actual
}

// Constraints share target, deactivation and report rules.
func TestNativeSHACLControlsAndOrigins(t *testing.T) {
	for _, rule := range []struct {
		name, shapes, data, messages string
		wantMessages                 []string
		wantValue                    string
	}{
		{"MinCount", nativeNameShapes, `:Bob :name "Bob" .`, `
:NameShape sh:message "Name is required" .
:NameShape sh:message "需要名称"@zh .`, []string{`"Name is required"`, `"需要名称"@zh`}, ""},
		{"MaxCount", nativeMaxNameShapes, `
:Alice :name "Alice" .
:Alice :name "Alicia" .
:Bob :name "Bob" .
:Carol :name "Carol" .
:Carol :name "Caroline" .`, `:NameShape sh:message "Only one name" .`, []string{`"Only one name"`}, ""},
		{"Datatype", nativeCardinalityShapes + ":NameShape sh:datatype xsd:integer .", `
:Alice :name "bad" .
:Bob :name 23 .
:Carol :name "bad" .`, `:NameShape sh:message "Integer required" .`, []string{`"Integer required"`}, `"bad"`},
		{"NodeKind", nativeCardinalityShapes + ":NameShape sh:nodeKind sh:IRI .", `
:Alice :name "bad" .
:Bob :name :Other .
:Carol :name "bad" .`, `:NameShape sh:message "IRI required" .`, []string{`"IRI required"`}, `"bad"`},
	} {
		for _, source := range []string{":NameShape", "_:property"} {
			for _, control := range []struct {
				name, triples string
				active        bool
			}{
				{"active", "", true},
				{"explicit false", `:NameShape sh:deactivated false .`, true},
				{"parent deactivated", `:PersonShape sh:deactivated true .`, false},
				{"property deactivated", `:NameShape sh:deactivated true .`, false},
				{"no targets", "", false},
			} {
				t.Run(rule.name+"/"+source+"/"+control.name, func(t *testing.T) {
					body := rule.shapes + `
:PersonShape sh:targetNode data:Bob .
:PersonShape sh:targetNode data:Carol .
:PersonShape sh:severity sh:Info .
:NameShape sh:severity sh:Warning .
` + rule.messages + control.triples
					if control.name == "no targets" {
						for _, target := range []string{"Alice", "Bob", "Carol"} {
							body = strings.ReplaceAll(body, ":PersonShape sh:targetNode data:"+target+" .", "")
						}
					}
					body = strings.ReplaceAll(body, ":NameShape", source)
					data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, rule.data)
					shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, body)
					result, err := ValidateSHACLNative(context.Background(), data, shapes)
					require.NoError(t, err)
					var expected []nativeExpectedRow
					if control.active {
						wantSource := "shapes:NameShape"
						if source == "_:property" {
							wantSource = "_:source"
						}
						for _, focus := range []string{"data:Alice", "data:Carol"} {
							expected = append(expected, nativeExpectedRow{
								focus: focus, source: wantSource, severity: "sh:Warning",
								component: rule.name + "ConstraintComponent",
								messages:  rule.wantMessages, value: rule.wantValue,
							})
						}
					}
					assertNativeReport(t, result, expected...)
					if source == "_:property" && control.active {
						require.Len(t, result.Origins, 1, "both results share one source Shape")
						original := shapes.GetIRINodeByFragment("PersonShape").GetObjects(sst.IRI(nativeSH + "property"))[0]
						for node, term := range result.Origins {
							require.Equal(t, original, term)
							require.Equal(t, result.Report, node.OwningGraph())
						}
					} else {
						require.Empty(t, result.Origins)
					}
				})
			}
		}
	}
}

func TestNativeSHACLTargets(t *testing.T) {
	for _, sample := range []struct {
		name, shapes, data string
		rows               []nativeExpectedRow
	}{
		{"standalone minCount", `
:NameShape sh:path data:name .
:NameShape sh:targetNode data:Alice .
:NameShape sh:minCount 1 .`, ``, []nativeExpectedRow{{focus: "data:Alice", source: "shapes:NameShape"}}},
		{"literal NodeShape target", strings.ReplaceAll(nativeNameShapes, "sh:targetNode data:Alice", `sh:targetNode "Alice"`), ``, []nativeExpectedRow{{focus: `"Alice"`, source: "shapes:NameShape"}}},
		{"standalone literal target", `
:NameShape a sh:PropertyShape .
:NameShape sh:path data:name .
:NameShape sh:targetNode "Alice" .
:NameShape sh:maxCount 0 .`, `:Alice :name "Alice" .`, nil},
		{"standalone IRI target", `
:NameShape a sh:PropertyShape .
:NameShape sh:path data:name .
:NameShape sh:targetNode data:Alice .
:NameShape sh:maxCount 0 .`, `:Alice :name "Alice" .`, []nativeExpectedRow{{focus: "data:Alice", source: "shapes:NameShape", component: "MaxCountConstraintComponent"}}},
		{"standalone without targets", `
:NameShape a sh:PropertyShape .
:NameShape sh:path data:name .
:NameShape sh:maxCount -1 .`, `:Alice :name "Alice" .`, nil},
	} {
		t.Run(sample.name, func(t *testing.T) {
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, sample.data)
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, sample.shapes)
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			assertNativeReport(t, result, sample.rows...)
		})
	}
}

func TestNativeSHACLRejectsMalformedAndUnsupported(t *testing.T) {
	for _, sample := range []struct {
		name, body  string
		unsupported bool
	}{
		{"two paths", nativeNameShapes + `:NameShape sh:path data:other .`, false},
		{"missing path", strings.ReplaceAll(nativeNameShapes, ":NameShape sh:path data:name .", ""), false},
		{"NodeShape with path", nativeNameShapes + `:PersonShape sh:path data:name .`, false},
		{"literal property", strings.ReplaceAll(nativeNameShapes, "sh:property :NameShape", `sh:property "name"`), false},
		{"blank target", strings.ReplaceAll(nativeNameShapes, "sh:targetNode data:Alice", `sh:targetNode _:focus`), false},
		{"invalid deactivated", nativeNameShapes + `:NameShape sh:deactivated "true" .`, false},
		{"invalid severity", nativeNameShapes + `:NameShape sh:severity "warning" .`, false},
		{"invalid message", nativeNameShapes + `:NameShape sh:message 42 .`, false},
		{"unsupported target extension", nativeNameShapes + `:PersonShape sh:target data:CustomTarget .`, true},
		{"unprojected RDF list path", strings.ReplaceAll(nativeNameShapes, "sh:path data:name", "sh:path [ sh:oneOrMorePath rdf:first ]"), true},
		{"nested property without path", nativeNameShapes + `:NameShape sh:property :Nested .`, false},
		{"unsupported even deactivated", nativeNameShapes + `:NameShape sh:deactivated true .
:NameShape sh:qualifiedValueShape :Other ; sh:qualifiedMinCount 1 .`, true},
	} {
		t.Run(sample.name, func(t *testing.T) {
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ``)
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, sample.body)
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			if sample.unsupported {
				require.ErrorIs(t, err, ErrUnsupportedSHACL)
			} else {
				require.ErrorIs(t, err, ErrInvalidSHACLShape)
			}
			require.Nil(t, result)
		})
	}
}

func TestNativeSHACLReadOnlyAndOwnership(t *testing.T) {
	for _, sample := range []struct{ name, data, shapes, component, value string }{
		{"minCount", `:Alice :unrelated "unchanged" .`, nativeNameShapes, "MinCountConstraintComponent", ""},
		{"maxCount", `
:Alice :name "Alice" .
:Alice :name "Alicia" .`, nativeMaxNameShapes, "MaxCountConstraintComponent", ""},
		{"datatype", `:Alice :name "Bob" .`, nativeCardinalityShapes + ":NameShape sh:datatype xsd:integer .", "DatatypeConstraintComponent", `"Bob"`},
		{"nodeKind", `:Alice :name "Bob" .`, nativeCardinalityShapes + ":NameShape sh:nodeKind sh:IRI .", "NodeKindConstraintComponent", `"Bob"`},
		{"class", `:Alice :name "Bob" .`, nativeCardinalityShapes + ":NameShape sh:class data:Person .", "ClassConstraintComponent", `"Bob"`},
		{"class targets", ":Alice a :Person .\n:Alice :name \"Bob\" .", nativeCardinalityShapes + ":PersonShape sh:targetClass data:Person .\n:NameShape sh:class data:Person .", "ClassConstraintComponent", `"Bob"`},
		{"subject targets", ":Alice :knows :Other .\n:Alice :name \"Bob\" .", strings.ReplaceAll(nativeCardinalityShapes, "sh:targetNode data:Alice", "sh:targetSubjectsOf data:knows") + ":NameShape sh:class data:Person .", "ClassConstraintComponent", `"Bob"`},
		{"object targets", ":Other :knows :Alice .\n:Alice :name \"Bob\" .", strings.ReplaceAll(nativeCardinalityShapes, "sh:targetNode data:Alice", "sh:targetObjectsOf data:knows") + ":NameShape sh:class data:Person .", "ClassConstraintComponent", `"Bob"`},
		{"closed", `:Alice :name data:Bob .
:Bob :name "Bob" .`, nativeCardinalityShapes + ":NameShape sh:closed true .", "ClosedConstraintComponent", `"Bob"`},
	} {
		t.Run(sample.name, func(t *testing.T) {
			data := readNativeTestGraph(t, sst.SubjectTriplexMode, dataBase, sample.data)
			shapes := readNativeTestGraph(t, sst.SubjectObjectTriplexMode, shapeBase, sample.shapes)
			snapshot := func(graph sst.NamedGraph) string {
				var out bytes.Buffer
				require.NoError(t, graph.SstWrite(&out))
				return out.String()
			}
			db, sb := snapshot(data), snapshot(shapes)
			dm, sm := data.IsModified(), shapes.IsModified()
			dn, sn := data.IRINodeCount(), shapes.IRINodeCount()
			dr, sr := len(data.Stage().ReferencedGraphs()), len(shapes.Stage().ReferencedGraphs())
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			assertNativeReport(t, result, nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", component: sample.component, value: sample.value})
			require.Equal(t, db, snapshot(data))
			require.Equal(t, sb, snapshot(shapes))
			require.Equal(t, dm, data.IsModified())
			require.Equal(t, sm, shapes.IsModified())
			require.Equal(t, dn, data.IRINodeCount())
			require.Equal(t, sn, shapes.IRINodeCount())
			require.Equal(t, dr, len(data.Stage().ReferencedGraphs()))
			require.Equal(t, sr, len(shapes.Stage().ReferencedGraphs()))
			data.Stage().Close()
			shapes.Stage().Close()
			var output bytes.Buffer
			require.NoError(t, result.Report.RdfWrite(&output, sst.RdfFormatTurtle), "report owns independent storage")
		})
	}
}

func TestNativeSHACLInputAndCancellation(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ``)
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeNameShapes)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result, err := ValidateSHACLNative(ctx, data, shapes)
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, result)
	for _, input := range []sst.NamedGraph{nil, data.Stage().ReferencedGraph(sst.IRI(referenceBase))} {
		result, err := ValidateSHACLNative(context.Background(), input, shapes)
		require.Error(t, err)
		require.Nil(t, result)
	}
	data.Stage().Close()
	result, err = ValidateSHACLNative(context.Background(), data, shapes)
	require.Error(t, err)
	require.Nil(t, result)
	result, err = ValidateSHACLNative(nil, nil, nil)
	require.Error(t, err)
	require.Nil(t, result)
}

type nativeCancelGraph struct {
	sst.NamedGraph
	cancel context.CancelFunc
	visits int
}

func (g *nativeCancelGraph) ForEachTriple(ctx context.Context, s, p sst.Node, o sst.Term, visit func(sst.Node, sst.Node, sst.Term) (bool, error)) error {
	return g.NamedGraph.ForEachTriple(ctx, s, p, o, func(s, p sst.Node, o sst.Term) (bool, error) {
		g.visits++
		more, err := visit(s, p, o)
		g.cancel()
		return more, err
	})
}

func TestNativeSHACLCancellationDuringDataRead(t *testing.T) {
	for _, sample := range []struct{ name, constraints string }{
		{"minCount", `:NameShape sh:minCount 2 .`},
		{"maxCount", `:NameShape sh:maxCount 1 .`},
		{"nodeKind", `:NameShape sh:nodeKind sh:IRI .`},
		{"datatype", `:NameShape sh:datatype xsd:integer .`},
		{"both bounds", `
:NameShape sh:minCount 1 .
:NameShape sh:maxCount 1 .`},
	} {
		t.Run(sample.name, func(t *testing.T) {
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, `
:Alice :name "Alice" .
:Alice :name "Alicia" .`)
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+sample.constraints)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			wrapped := &nativeCancelGraph{NamedGraph: data, cancel: cancel}
			result, err := ValidateSHACLNative(ctx, wrapped, shapes)
			require.ErrorIs(t, err, context.Canceled)
			require.Nil(t, result)
			require.Equal(t, 1, wrapped.visits, "stop on cancellation, even when minCount is already satisfied")
		})
	}
}

func TestNativeSHACLMatchesAdapterForSupportedSubset(t *testing.T) {
	shapesToCheck := []string{
		nativeNameShapes, nativeMaxNameShapes,
		nativeCardinalityShapes + ":NameShape sh:datatype xsd:integer .",
		nativeCardinalityShapes + ":NameShape sh:datatype xsd:string .",
		nativeNameShapes + ":NameShape sh:maxCount 1 .",
		nativeCardinalityShapes + ":NameShape sh:minCount 3 .\n:NameShape sh:maxCount 1 .",
	}
	for _, kind := range []string{"IRI", "BlankNode", "Literal", "BlankNodeOrIRI", "BlankNodeOrLiteral", "IRIOrLiteral"} {
		shapesToCheck = append(shapesToCheck, nativeCardinalityShapes+":NameShape sh:nodeKind sh:"+kind+" .")
	}
	for _, shapeBody := range shapesToCheck {
		for _, body := range []string{``, `:Alice :name "Alice" .`, ":Alice :name \"Alice\" .\n:Alice :name \"Alicia\" ."} {
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, body)
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, shapeBody)
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			t.Cleanup(result.Report.Stage().Close)
			adapter, err := ValidateSHACL(context.Background(), data, shapes)
			require.NoError(t, err)
			t.Cleanup(adapter.Report.Stage().Close)
			require.Equal(t, adapter.Engine.Conforms, result.Conforms)
			var output bytes.Buffer
			require.NoError(t, result.Report.RdfWrite(&output, sst.RdfFormatTurtle))
			actual, err := shacl.LoadTurtle(&output, "")
			require.NoError(t, err)
			checkReportGraph(t, adapter.Engine, actual, shacl.IRI(result.Report.IRI().String()+"#report"), nil)
		}
	}
}

func ExampleValidateSHACLNative() {
	stage := sst.OpenStage(sst.DefaultTriplexMode)
	defer stage.Close()
	data := stage.CreateNamedGraph(sst.IRI("urn:example:data"))
	shapes := stage.CreateNamedGraph(sst.IRI("urn:example:shapes"))
	person := shapes.CreateIRINode("PersonShape", sst.IRI(nativeSH+"NodeShape"))
	name := shapes.CreateIRINode("NameShape", sst.IRI(nativeSH+"PropertyShape"))
	person.AddStatement(sst.IRI(nativeSH+"targetNode"), sst.IRI("urn:example:data#Alice"))
	person.AddStatement(sst.IRI(nativeSH+"property"), name)
	name.AddStatement(sst.IRI(nativeSH+"path"), sst.IRI("urn:example:data#name"))
	name.AddStatement(sst.IRI(nativeSH+"minCount"), sst.IntegerOf(1))
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	if err != nil {
		panic(err)
	}
	defer result.Report.Stage().Close()
	root := result.Report.GetIRINodeByFragment("report")
	fmt.Println(result.Conforms)
	fmt.Println(len(root.GetObjects(sst.IRI(nativeSH + "result"))))
	// Output:
	// false
	// 1
}

func TestNativeTermLiteralIdentity(t *testing.T) {
	key := func(value sst.Term) nativeTermKey {
		term, err := nativeTermFromSST(value)
		require.NoError(t, err)
		return term
	}
	require.Equal(t, key(sst.LangStringOf("Hill", "en-NZ")), key(sst.LangStringOf("Hill", "EN-nz")))
	require.NotEqual(t, key(sst.LangStringOf("Hill", "en")), key(sst.LangStringOf("Hill", "mi")))
	require.NotEqual(t, key(sst.IntegerOf(1)), key(sst.Int(1)), "datatype is part of RDF identity")
	require.NotEqual(t, key(sst.IntegerOf(1)), key(sst.String("1")))
	require.NotEqual(t, key(sst.Float(1)), key(sst.Double(1)))
	for _, value := range []sst.Term{sst.String("x"), sst.Boolean(true), sst.Byte(-1), sst.Short(2), sst.Int(3), sst.Long(4), sst.IntegerOf(5), sst.UnsignedByte(6), sst.UnsignedShort(7), sst.UnsignedInt(8), sst.UnsignedLong(9), sst.Float(1.5), sst.Double(2.5)} {
		term := key(value)
		require.Equal(t, nativeLiteralKind, term.kind)
		require.NotEmpty(t, term.datatype)
	}
	_, err := nativeTermFromSST(nil)
	require.Error(t, err)
}

// Equal reconstructed UUIDs do not identify the same Blank Node across Stages.
func TestNativeTermNodeIdentity(t *testing.T) {
	graph := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, `
:Root :child _:child .
_:child :name "shared" .`)
	var snapshot bytes.Buffer
	require.NoError(t, graph.SstWrite(&snapshot))
	load := func() sst.IBNode {
		loaded, err := sst.SstRead(bufio.NewReader(bytes.NewReader(snapshot.Bytes())), sst.SubjectTriplexMode)
		require.NoError(t, err)
		t.Cleanup(loaded.Stage().Close)
		return loaded.GetIRINodeByFragment("Root").GetObjects(sst.IRI(dataBase + "#child"))[0].(sst.IBNode)
	}
	a, b := load(), load()
	require.Equal(t, a.ID(), b.ID())
	left, err := nativeTermFromSST(a)
	require.NoError(t, err)
	right, err := nativeTermFromSST(b)
	require.NoError(t, err)
	require.True(t, left != right, "Blank Node keys must distinguish Stage instances")
	same, err := nativeTermFromSST(a)
	require.NoError(t, err)
	require.Equal(t, left, same)
	left, err = nativeTermFromSST(graph.GetIRINodeByFragment("Root"))
	require.NoError(t, err)
	right, err = nativeTermFromSST(a.OwningGraph().GetIRINodeByFragment("Root"))
	require.NoError(t, err)
	require.Equal(t, left, right)
	for _, collection := range []sst.Term{
		graph.CreateCollection(sst.String("member")),
		sst.NewLiteralCollection(sst.IntegerOf(1)),
	} {
		_, err := nativeTermFromSST(collection)
		require.Error(t, err, "generic Term identity must not invent a Collection identity")
	}
}
