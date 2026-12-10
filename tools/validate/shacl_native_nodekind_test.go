// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"bufio"
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/stretchr/testify/require"
	"github.com/tggo/goRDFlib/shacl"
)

func TestNativeSHACLNodeKind(t *testing.T) {
	for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
		for _, rule := range []struct{ name, accepts string }{
			{"IRI", "IRI"},
			{"BlankNode", "BlankNode"},
			{"Literal", "Literal"},
			{"BlankNodeOrIRI", "BlankNode IRI"},
			{"BlankNodeOrLiteral", "BlankNode Literal"},
			{"IRIOrLiteral", "IRI Literal"},
		} {
			for _, sample := range []struct{ name, triple, kind, value string }{
				{"IRI", `:Alice :name :Bob .`, "IRI", "data:Bob"},
				{"string", `:Alice :name "Bob" .`, "Literal", `"Bob"`},
				{"integer", `:Alice :name 42 .`, "Literal", "42"},
				{"language", `:Alice :name "Bob"@en .`, "Literal", `"Bob"@en`},
				{"blank", `:Alice :name _:b . _:b :hint "b" .`, "BlankNode", "_:value"},
				{"literal list", `:Alice :name (1 2) .`, "BlankNode", "_:value"},
				{"mixed list", `:Alice :name (:Bob "b") .`, "BlankNode", "_:value"},
				{"empty list", `:Alice :name () .`, "IRI", "rdf:nil"},
				{"missing value", ``, "", ""},
			} {
				t.Run(fmt.Sprintf("mode%d/%s/%s", mode, rule.name, sample.name), func(t *testing.T) {
					data := readNativeTestGraph(t, mode, dataBase, sample.triple)
					shapes := readNativeTestGraph(t, mode, shapeBase, nativeCardinalityShapes+":NameShape sh:nodeKind sh:"+rule.name+" .")
					result, err := ValidateSHACLNative(context.Background(), data, shapes)
					require.NoError(t, err)
					var expected []nativeExpectedRow
					if sample.kind != "" && !strings.Contains(rule.accepts, sample.kind) {
						expected = append(expected, nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", component: "NodeKindConstraintComponent", value: sample.value})
					}
					assertNativeReport(t, result, expected...)
					if len(expected) != 0 && sample.kind == "BlankNode" {
						require.Len(t, result.Origins, 1)
						original := data.GetIRINodeByFragment("Alice").GetObjects(sst.IRI(dataBase + "#name"))[0]
						for _, source := range result.Origins {
							require.Equal(t, original, source)
						}
					} else {
						require.Empty(t, result.Origins)
					}
				})
			}
		}
	}
}

func TestNativeSHACLNodeKindNodeShape(t *testing.T) {
	for _, sample := range []struct {
		target, kind, value string
		conforms            bool
	}{
		{"data:Alice", "IRI", "data:Alice", true},
		{"data:Alice", "Literal", "data:Alice", false},
		{`"Alice"`, "Literal", `"Alice"`, true},
		{`"Alice"`, "IRI", `"Alice"`, false},
		{"42", "IRIOrLiteral", "42", true},
		{"42", "BlankNode", "42", false},
	} {
		t.Run(sample.target+"/"+sample.kind, func(t *testing.T) {
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ``)
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, ":Shape a sh:NodeShape .\n:Shape sh:targetNode "+sample.target+" .\n:Shape sh:nodeKind sh:"+sample.kind+" .")
			wrapped := &nativeCountingGraph{NamedGraph: data}
			result, err := ValidateSHACLNative(context.Background(), wrapped, shapes)
			require.NoError(t, err)
			var expected []nativeExpectedRow
			if !sample.conforms {
				expected = append(expected, nativeExpectedRow{focus: sample.value, source: "shapes:Shape", value: sample.value, nodeShape: true, component: "NodeKindConstraintComponent"})
			}
			assertNativeReport(t, result, expected...)
			require.Zero(t, wrapped.queries, "a NodeShape checks the focus itself")
		})
	}
}

func TestNativeSHACLNodeKindShapeErrors(t *testing.T) {
	for _, sample := range []struct{ name, rule string }{
		{"string", `:NameShape sh:nodeKind "IRI" .`},
		{"integer", `:NameShape sh:nodeKind 1 .`},
		{"blank", `:NameShape sh:nodeKind _:kind .`},
		{"list", `:NameShape sh:nodeKind (sh:IRI) .`},
		{"unknown IRI", `:NameShape sh:nodeKind data:IRI .`},
		{"unknown SHACL kind", `:NameShape sh:nodeKind sh:Node .`},
		{"multiple values", ":NameShape sh:nodeKind sh:IRI .\n:NameShape sh:nodeKind sh:Literal ."},
		{"inactive malformed", ":NameShape sh:deactivated true .\n:NameShape sh:nodeKind sh:Node ."},
	} {
		t.Run(sample.name, func(t *testing.T) {
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ``)
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+sample.rule)
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.ErrorIs(t, err, ErrInvalidSHACLShape)
			require.Nil(t, result)
		})
	}
}

func TestNativeSHACLNodeKindAndCounts(t *testing.T) {
	for _, sample := range []struct {
		name, bounds       string
		minFails, maxFails bool
	}{
		{"min satisfied", `:NameShape sh:minCount 1 .`, false, false},
		{"min unsatisfied", `:NameShape sh:minCount 4 .`, true, false},
		{"max exceeded", `:NameShape sh:maxCount 1 .`, false, true},
		{"both", ":NameShape sh:minCount 1 .\n:NameShape sh:maxCount 1 .", false, true},
		{"both fail", ":NameShape sh:minCount 4 .\n:NameShape sh:maxCount 1 .", true, true},
		{"negative bounds", ":NameShape sh:minCount -1 .\n:NameShape sh:maxCount -1 .", false, true},
	} {
		t.Run(sample.name, func(t *testing.T) {
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ":Alice :name \"a\" .\n:Alice :name \"b\" .\n:Alice :name \"c\" .")
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+":NameShape sh:nodeKind sh:IRI .\n"+sample.bounds)
			wrapped := &nativeCountingGraph{NamedGraph: data}
			result, err := ValidateSHACLNative(context.Background(), wrapped, shapes)
			require.NoError(t, err)
			var expected []nativeExpectedRow
			for _, value := range []string{`"a"`, `"b"`, `"c"`} {
				expected = append(expected, nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", value: value, component: "NodeKindConstraintComponent"})
			}
			if sample.minFails {
				expected = append(expected, nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", component: "MinCountConstraintComponent"})
			}
			if sample.maxFails {
				expected = append(expected, nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", component: "MaxCountConstraintComponent"})
			}
			assertNativeReport(t, result, expected...)
			require.Equal(t, 1, wrapped.queries)
			require.Equal(t, 3, wrapped.visits)
		})
	}
}

func TestNativeSHACLNodeKindReportIdentity(t *testing.T) {
	for _, sample := range []struct {
		name, data string
		shared     bool
	}{
		{"shared Blank Node", ":Alice :name _:b .\n:Bob :name _:b .\n_:b :hint \"shared\" .", true},
		{"distinct literal lists", ":Alice :name (1 2) .\n:Bob :name (1 2) .", false},
	} {
		t.Run(sample.name, func(t *testing.T) {
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, sample.data)
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, strings.ReplaceAll(nativeCardinalityShapes, ":NameShape", "_:kind")+"_:kind sh:nodeKind sh:IRI .\n:PersonShape sh:targetNode data:Bob .")
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			second := "_:second"
			origins := 3 // Two list heads and one anonymous source Shape.
			if sample.shared {
				second, origins = "_:first", 2
			}
			assertNativeReport(t, result,
				nativeExpectedRow{focus: "data:Alice", source: "_:source", value: "_:first", component: "NodeKindConstraintComponent"},
				nativeExpectedRow{focus: "data:Bob", source: "_:source", value: second, component: "NodeKindConstraintComponent"})
			require.Len(t, result.Origins, origins)
			data.Stage().Close()
			shapes.Stage().Close()
			require.NoError(t, result.Report.RdfWrite(&strings.Builder{}, sst.RdfFormatTurtle))
		})
	}
}

func TestNativeSHACLNodeKindSharedTermCollection(t *testing.T) {
	stage := sst.OpenStage(sst.SubjectTriplexMode)
	t.Cleanup(stage.Close)
	data := stage.CreateNamedGraph(sst.IRI(dataBase))
	inner := data.CreateCollection(sst.String("nested"), sst.IRI(dataBase+"#Other"))
	shared := data.CreateCollection(inner, sst.IntegerOf(1))
	for _, name := range []string{"Alice", "Bob"} {
		data.CreateIRINode(name).AddStatement(sst.IRI(dataBase+"#name"), shared)
	}
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+":NameShape sh:nodeKind sh:Literal .\n:PersonShape sh:targetNode data:Bob .")
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result,
		nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", value: "_:shared", component: "NodeKindConstraintComponent"},
		nativeExpectedRow{focus: "data:Bob", source: "shapes:NameShape", value: "_:shared", component: "NodeKindConstraintComponent"})
	require.Len(t, result.Origins, 1)
	for _, original := range result.Origins {
		require.Equal(t, shared, original)
	}
	require.Equal(t, []sst.Term{inner, sst.IntegerOf(1)}, shared.Members(), "reporting must not expand or modify the input Collection")
}

// The exact official node-Shape case needs no unsupported targetClass projection.
func TestNativeSHACLNodeKindOfficial(t *testing.T) {
	fixture := loadW3C(t, "core/node/nodeKind-001.ttl")
	dataInput, shapesInput, expected := w3cAction(t, fixture)
	const base = "http://datashapes.org/sh/tests/core/node/nodeKind-001.test"
	read := func(input w3cGraph) sst.NamedGraph {
		input = w3cWithoutHarness(input)
		stage, err := sst.RdfRead(bufio.NewReader(strings.NewReader("<"+base+"> a <http://www.w3.org/2002/07/owl#Ontology> .\n"+input.ttl)), sst.RdfFormatTurtle, sst.StrictHandler, sst.DefaultTriplexMode)
		if stage != nil {
			t.Cleanup(stage.Close)
		}
		require.NoError(t, err)
		return stage.NamedGraph(sst.IRI(base))
	}
	data, shapes := read(dataInput), read(shapesInput)
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	actual := assertNativeReport(t, result, nativeExpectedRow{focus: "true", value: "true", source: "<" + base + "#IRITestShape>", nodeShape: true, component: "NodeKindConstraintComponent"})
	checkReportGraph(t, expected, actual, shacl.IRI(result.Report.IRI().String()+"#report"), nil)
	require.Len(t, expected.Results, 1)
	require.Equal(t, expected.Conforms, result.Conforms)
}
