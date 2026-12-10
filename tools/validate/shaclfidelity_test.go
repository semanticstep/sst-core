// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/stretchr/testify/require"
	"github.com/tggo/goRDFlib/shacl"
)

func TestSHACLGraphIsomorphismOracle(t *testing.T) {
	load := func(body string) *shacl.Graph {
		graph, err := shacl.LoadTurtle(strings.NewReader(`@prefix : <urn:test:> . `+body), "")
		require.NoError(t, err)
		return graph
	}
	for _, tc := range []struct {
		name, a, b string
		equal      bool
	}{
		{"renamed and reordered", `:a :p _:x . _:x :p "same" .`, `_:z :p "same" . :a :p _:z .`, true},
		{"cycles and disconnected components", `_:a :p _:b . _:b :p _:a . _:c :p _:c .`, `_:z :p _:z . _:x :p _:y . _:y :p _:x .`, true},
		{"sharing changed with same Triple count", `:a :p _:x . :b :p _:x . _:y :p "v" .`, `:a :p _:x . :b :p _:y . _:y :p "v" .`, false},
		{"cycle topology changed", `_:a :p _:b . _:b :p _:c . _:c :p _:d . _:d :p _:a .`, `_:a :p _:b . _:b :p _:a . _:c :p _:d . _:d :p _:c .`, false},
		{"member order", `:a :p ( :x :y ) .`, `:a :p ( :y :x ) .`, false},
		{"duplicate member", `:a :p ( :x :x ) .`, `:a :p ( :x :y ) .`, false},
		{"datatype", `:a :p "1" .`, `:a :p 1 .`, false},
		{"language", `:a :p "same"@en .`, `:a :p "same"@de .`, false},
		{"extra Triple", `:a :p "v" .`, `:a :p "v" . :b :p "v" .`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b := load(tc.a), load(tc.b)
			require.Equal(t, tc.equal, graphsIsomorphic(a, b))
			require.Equal(t, tc.equal, graphsIsomorphic(b, a))
		})
	}
}

func TestSHACLInputCyclesAndDistinctBlankNodes(t *testing.T) {
	// readGraph compares the complete conversion with the independent Turtle parser.
	readGraph(
		t, dataBase, `
:Root :child _:a .
:Root :other _:b .
_:a :child _:b .
_:b :child _:a .
_:a :name "same" .
_:b :name "same" .
_:disconnected :child _:disconnected .
:Root :text "line\nquote\"slash\\" .
:Root :translation "Hello"@en .
:Root :flag true .
:Root :typed "12"^^xsd:integer .
:Root :empty () .
`)
}

func TestSHACLReportAllFieldsAndNestedDetails(t *testing.T) {
	iri := func(name string) shacl.Term { return shacl.IRI("urn:test:" + name) }
	focus, shape := shacl.BlankNode("input_focus"), shacl.BlankNode("input_shape")
	path := shacl.BlankNode("nested_path")
	shapes := shacl.NewGraph()
	shapes.Add(path, shacl.IRI(shacl.SH+"inversePath"), iri("name"))
	report := shacl.ValidationReport{Conforms: false, Results: []shacl.ValidationResult{
		{
			FocusNode: focus, ResultPath: iri("name"), Value: shacl.Literal("Alice", shacl.RDF+"langString", "en"),
			SourceShape: shape, SourceConstraint: iri("constraint"),
			SourceConstraintComponent: shacl.IRI(shacl.SH + "DatatypeConstraintComponent"),
			ResultSeverity:            shacl.SHWarning,
			ResultMessages:            []shacl.Term{shacl.Literal("line\nquote\"slash\\", shacl.XSD+"string", ""), shacl.Literal("message", shacl.RDF+"langString", "en")},
			Details: []shacl.ValidationResult{{
				FocusNode: focus, SourceShape: shape, ResultSeverity: shacl.SHInfo,
				SourceConstraintComponent: shacl.IRI(shacl.SH + "NodeConstraintComponent"),
				Details: []shacl.ValidationResult{{
					FocusNode: iri("other"), ResultPath: path, Value: shacl.Literal("7", shacl.XSD+"integer", ""),
					SourceConstraintComponent: shacl.IRI(shacl.SH + "InConstraintComponent"), ResultSeverity: shacl.SHViolation,
				}},
			}},
		},
		{FocusNode: focus, SourceShape: shape, SourceConstraintComponent: shacl.IRI(shacl.SH + "MinCountConstraintComponent"), ResultSeverity: shacl.SHViolation},
	}}
	graph, err := reportGraph(report, shapes)
	require.NoError(t, err)
	t.Cleanup(graph.Stage().Close)
	var output bytes.Buffer
	require.NoError(t, graph.RdfWrite(&output, sst.RdfFormatTurtle))
	actual, err := shacl.LoadTurtle(&output, "")
	require.NoError(t, err)
	expected, err := shacl.LoadTurtle(strings.NewReader(
		`
@prefix : <urn:test:> .
@prefix sh: <http://www.w3.org/ns/shacl#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
<`+graph.IRI().String()+`> a owl:Ontology .
<`+graph.IRI().String()+`#report> a sh:ValidationReport .
<`+graph.IRI().String()+`#report> sh:conforms false .
<`+graph.IRI().String()+`#report> sh:result _:first .
<`+graph.IRI().String()+`#report> sh:result _:second .
_:first a sh:ValidationResult .
_:first sh:focusNode _:focus .
_:first sh:resultPath :name .
_:first sh:value "Alice"@en .
_:first sh:sourceShape _:shape .
_:first sh:sourceConstraint :constraint .
_:first sh:sourceConstraintComponent sh:DatatypeConstraintComponent .
_:first sh:resultSeverity sh:Warning .
_:first sh:resultMessage "line\nquote\"slash\\" .
_:first sh:resultMessage "message"@en .
_:first sh:detail _:detail .
_:detail a sh:ValidationResult .
_:detail sh:focusNode _:focus .
_:detail sh:sourceShape _:shape .
_:detail sh:sourceConstraintComponent sh:NodeConstraintComponent .
_:detail sh:resultSeverity sh:Info .
_:detail sh:detail _:inner .
_:inner a sh:ValidationResult .
_:inner sh:focusNode :other .
_:inner sh:resultPath _:path .
_:path sh:inversePath :name .
_:inner sh:value 7 .
_:inner sh:sourceConstraintComponent sh:InConstraintComponent .
_:inner sh:resultSeverity sh:Violation .
_:second a sh:ValidationResult .
_:second sh:focusNode _:focus .
_:second sh:sourceShape _:shape .
_:second sh:sourceConstraintComponent sh:MinCountConstraintComponent .
_:second sh:resultSeverity sh:Violation .
`), "")
	require.NoError(t, err)
	checkIsomorphic(t, expected, actual)
}

func TestSHACLNamedGraphOntologyTarget(t *testing.T) {
	data := readGraph(t, dataBase, `:Root :name "Alice" .`)
	shapes := readGraph(
		t, shapeBase, `
:Shape a sh:NodeShape .
:Shape sh:targetClass owl:Ontology .
:Shape sh:property _:property .
_:property sh:path data:title .
_:property sh:minCount 1 .
`)
	result, err := ValidateSHACL(context.Background(), data, shapes)
	require.NoError(t, err)
	checkResult(t, result, 1)
	require.Equal(t, shacl.IRI(dataBase), result.Engine.Results[0].FocusNode)
	require.Same(t, data.GetIRINodeByFragment(""), result.Origins[result.Engine.Results[0].FocusNode.TermKey()])
}

func TestSHACLProgrammaticLiteralDatatypes(t *testing.T) {
	// Build these Terms directly to check API construction independently of
	// the Turtle importer and retain each actual SST datatype.
	for _, tc := range []struct {
		name string
		term sst.Term
		ttl  string
	}{
		{"byte", sst.Byte(-1), `"-1"^^xsd:byte`},
		{"short", sst.Short(-2), `"-2"^^xsd:short`},
		{"int", sst.Int(12), `"12"^^xsd:int`},
		{"long", sst.Long(12345678901), `"12345678901"^^xsd:long`},
		{"unsignedByte", sst.UnsignedByte(250), `"250"^^xsd:unsignedByte`},
		{"unsignedShort", sst.UnsignedShort(60000), `"60000"^^xsd:unsignedShort`},
		{"unsignedInt", sst.UnsignedInt(4000000000), `"4000000000"^^xsd:unsignedInt`},
		{"unsignedLong", sst.UnsignedLong(10000000000), `"10000000000"^^xsd:unsignedLong`},
		{"float", sst.Float(1.25), `"1.25"^^xsd:float`},
		{"double", sst.Double(2.5), `"2.5"^^xsd:double`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stage := sst.OpenStage(sst.DefaultTriplexMode)
			t.Cleanup(stage.Close)
			graph := stage.CreateNamedGraph(sst.IRI(dataBase))
			root := graph.CreateIRINode("Root")
			root.AddStatement(graph.CreateIRINode("value"), tc.term)
			checkConvertedGraph(t, graph, `
@prefix : <`+dataBase+`#> .
@prefix xsd: <http://www.w3.org/2001/XMLSchema#> .
<`+dataBase+`> a <http://www.w3.org/2002/07/owl#Ontology> .
:Root :value `+tc.ttl+` .`)
		})
	}
}
