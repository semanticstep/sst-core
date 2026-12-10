// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/stretchr/testify/require"
	"github.com/tggo/goRDFlib/shacl"
)

const nativeClosedShape = `
:PersonShape a sh:NodeShape .
:PersonShape sh:targetNode data:Alice .
:PersonShape sh:closed true .
`

func TestNativeSHACLClosed(t *testing.T) {
	closed := func(path, value string) nativeExpectedRow {
		return nativeExpectedRow{
			focus: "data:Alice", source: "shapes:PersonShape", path: path,
			component: "ClosedConstraintComponent", value: value,
		}
	}
	for _, sample := range []struct {
		name, data, shapes string
		rows               []nativeExpectedRow
	}{
		{"allowed and ignored", `:Alice a :Person . :Alice :name "Alice" .`, nativeClosedShape + `
:PersonShape sh:ignoredProperties (rdf:type) .
:PersonShape sh:property :NameShape . :NameShape sh:path data:name .`, nil},
		{
			"extra predicate with required name", `:Alice a :Person . :Alice :name "Alice" . :Alice :age 20 .`,
			nativeNameShapes + `:PersonShape sh:closed true . :PersonShape sh:ignoredProperties (rdf:type) .`,
			[]nativeExpectedRow{closed("data:age", "20")},
		},
		{
			"one result per forbidden triple", `:Alice a :Person . :Alice :age 20, 21 .`, nativeClosedShape,
			[]nativeExpectedRow{closed("rdf:type", "data:Person"), closed("data:age", "20"), closed("data:age", "21")},
		},
		{
			"empty allowlist", `:Alice :age 20 .`, nativeClosedShape + `:PersonShape sh:ignoredProperties () .`,
			[]nativeExpectedRow{closed("data:age", "20")},
		},
		{"absent node", ``, nativeClosedShape, nil},
		{"literal target", ``, strings.ReplaceAll(nativeClosedShape, "data:Alice", `"Alice"`), nil},
		{"false", `:Alice :age 20 .`, strings.ReplaceAll(nativeClosedShape, "closed true", "closed false"), nil},
		{"ignored alone does not restrict", `:Alice :age 20 .`, strings.ReplaceAll(nativeClosedShape,
			":PersonShape sh:closed true .", ":PersonShape sh:ignoredProperties (data:name) ."), nil},
		{"ignored does not disable explicit constraints", `:Alice :name 42, 43 .`, nativeCardinalityShapes + `
:PersonShape sh:closed true . :PersonShape sh:ignoredProperties (data:name) .
:NameShape sh:datatype xsd:string . :NameShape sh:maxCount 1 .`, []nativeExpectedRow{
			{focus: "data:Alice", source: "shapes:NameShape", component: "DatatypeConstraintComponent", value: "42"},
			{focus: "data:Alice", source: "shapes:NameShape", component: "DatatypeConstraintComponent", value: "43"},
			{focus: "data:Alice", source: "shapes:NameShape", component: "MaxCountConstraintComponent"},
		}},
		{
			"required allowed property is missing", `:Alice :age 20 .`, nativeNameShapes + `:PersonShape sh:closed true .`,
			[]nativeExpectedRow{closed("data:age", "20"), {focus: "data:Alice", source: "shapes:NameShape"}},
		},
		{"inactive property still declares predicate", `:Alice :name 42 .`, nativeCardinalityShapes + `
:PersonShape sh:closed true . :NameShape sh:deactivated true . :NameShape sh:datatype xsd:string .`, nil},
		{
			"no inherited allowlist", `:Alice :name "Alice" .`, nativeClosedShape + `
:OtherShape sh:property :NameShape . :NameShape sh:path data:name .`,
			[]nativeExpectedRow{closed("data:name", `"Alice"`)},
		},
		{
			"complex paths do not declare predicates", `:Alice :knows :Bob . :Bob :email "bob" .`, nativeClosedShape + `
:PersonShape sh:property :Sequence, :Inverse, :Alternative .
:Sequence sh:path (data:knows data:email) .
:Inverse sh:path [ sh:inversePath data:knows ] .
:Alternative sh:path [ sh:alternativePath (data:knows data:email) ] .`,
			[]nativeExpectedRow{closed("data:knows", "data:Bob")},
		},
		{
			"property shape checks its values", `:Alice :name :Bob, :Carol . :Bob :age 20 . :Carol :age 21 .`,
			nativeCardinalityShapes + `:NameShape sh:closed true . :NameShape sh:maxCount 1 .`,
			[]nativeExpectedRow{
				{focus: "data:Alice", source: "shapes:NameShape", path: "data:age", component: "ClosedConstraintComponent", value: "20"},
				{focus: "data:Alice", source: "shapes:NameShape", path: "data:age", component: "ClosedConstraintComponent", value: "21"},
				{focus: "data:Alice", source: "shapes:NameShape", component: "MaxCountConstraintComponent"},
			},
		},
		{
			"self reference", `:Alice :friend :Alice .`, nativeClosedShape,
			[]nativeExpectedRow{closed("data:friend", "data:Alice")},
		},
		{"blank focus and object", `_:alice :friend _:bob . _:bob :name "Bob" .`, strings.ReplaceAll(nativeClosedShape,
			"sh:targetNode data:Alice", "sh:targetSubjectsOf data:friend"), []nativeExpectedRow{
			{focus: "_:alice", source: "shapes:PersonShape", path: "data:friend", component: "ClosedConstraintComponent", value: "_:bob"},
		}},
		{"blank self reference", `_:alice :friend _:alice .`, strings.ReplaceAll(nativeClosedShape,
			"sh:targetNode data:Alice", "sh:targetSubjectsOf data:friend"), []nativeExpectedRow{
			{focus: "_:alice", source: "shapes:PersonShape", path: "data:friend", component: "ClosedConstraintComponent", value: "_:alice"},
		}},
		{"severity and messages", `:Alice :age 20 .`, nativeClosedShape + `
:PersonShape sh:severity sh:Warning . :PersonShape sh:message "extra property"@en .`, []nativeExpectedRow{
			{
				focus: "data:Alice", source: "shapes:PersonShape", path: "data:age", component: "ClosedConstraintComponent", value: "20",
				severity: "sh:Warning", messages: []string{`"extra property"@en`},
			},
		}},
		{"implicit ontology triple", ``, strings.ReplaceAll(nativeClosedShape, "data:Alice", "<"+dataBase+">"), []nativeExpectedRow{
			{focus: "<" + dataBase + ">", source: "shapes:PersonShape", path: "rdf:type", component: "ClosedConstraintComponent", value: "owl:Ontology"},
		}},
	} {
		for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
			t.Run(fmt.Sprintf("%s/mode%d", sample.name, mode), func(t *testing.T) {
				data := readNativeTestGraph(t, mode, dataBase, sample.data)
				shapes := readNativeTestGraph(t, mode, shapeBase, sample.shapes)
				result, err := ValidateSHACLNative(context.Background(), data, shapes)
				require.NoError(t, err)
				assertNativeReport(t, result, sample.rows...)
			})
		}
	}
}

func TestNativeSHACLClosedShapeErrors(t *testing.T) {
	for _, sample := range []struct{ name, parameter string }{
		{"string boolean", `sh:closed "true"`},
		{"integer boolean", `sh:closed 1`},
		{"IRI boolean", `sh:closed data:True`},
		{"two booleans", `sh:closed true, false`},
		{"two lists", `sh:ignoredProperties (data:name), (data:age)`},
		{"IRI instead of list", `sh:ignoredProperties data:name`},
		{"literal instead of list", `sh:ignoredProperties "name"`},
		{"literal list", `sh:ignoredProperties (1 2)`},
		{"mixed list", `sh:ignoredProperties (data:name "age")`},
		{"blank member", `sh:ignoredProperties ([ data:name "name" ])`},
		{"nested list", `sh:ignoredProperties ((data:name))`},
		{"blank instead of list", `sh:ignoredProperties [ data:name "name" ]`},
	} {
		t.Run(sample.name, func(t *testing.T) {
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ``)
			// Syntax must be checked even for deactivated Shapes without targets.
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase,
				`:Shape a sh:NodeShape . :Shape sh:deactivated true . :Shape `+sample.parameter+` .`)
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.ErrorIs(t, err, ErrInvalidSHACLShape)
			require.Nil(t, result)
		})
	}
}

func TestNativeSHACLClosedCollections(t *testing.T) {
	for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
		for _, collection := range []string{`(1 2)`, `(data:Bob data:Carol)`} {
			t.Run(fmt.Sprintf("%s/mode%d", collection, mode), func(t *testing.T) {
				data := readNativeTestGraph(t, mode, dataBase, ":Alice :items "+collection+" .")
				for _, selector := range []string{
					`:Shape sh:targetObjectsOf data:items .`,
					`:Shape sh:targetNode data:Alice . :Shape sh:path data:items .`,
				} {
					shapes := readNativeTestGraph(t, mode, shapeBase, selector+`
:Shape sh:closed true . :Shape sh:ignoredProperties (rdf:first rdf:rest) .`)
					result, err := ValidateSHACLNative(context.Background(), data, shapes)
					require.ErrorIs(t, err, ErrUnsupportedSHACL)
					require.Nil(t, result)
					inactive := readNativeTestGraph(t, mode, shapeBase, selector+`:Shape sh:closed false .`)
					result, err = ValidateSHACLNative(context.Background(), data, inactive)
					require.NoError(t, err)
					assertNativeReport(t, result)
				}
				// A list may still be the object of a forbidden Triple. Report its
				// head and retain its source, without inspecting list members.
				shapes := readNativeTestGraph(t, mode, shapeBase, nativeClosedShape)
				result, err := ValidateSHACLNative(context.Background(), data, shapes)
				require.NoError(t, err)
				assertNativeReport(t, result, nativeExpectedRow{
					focus: "data:Alice", source: "shapes:PersonShape",
					path: "data:items", component: "ClosedConstraintComponent", value: "_:head",
				})
				require.Len(t, result.Origins, 1)
				original := data.GetIRINodeByFragment("Alice").GetObjects(sst.IRI(dataBase + "#items"))[0]
				for _, source := range result.Origins {
					require.Equal(t, original, source)
				}
			})
		}
		data := readNativeTestGraph(t, mode, dataBase, `:Alice :items () .`)
		shapes := readNativeTestGraph(t, mode, shapeBase, `:Shape sh:targetObjectsOf data:items . :Shape sh:closed true .`)
		result, err := ValidateSHACLNative(context.Background(), data, shapes)
		require.NoError(t, err)
		assertNativeReport(t, result)
	}
}

func TestNativeSHACLClosedControls(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, `:Alice :age 20 .`)
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeClosedShape)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result, err := ValidateSHACLNative(ctx, &nativeCancelGraph{NamedGraph: data, cancel: cancel}, shapes)
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, result)
	failure := errors.New("closed query failed")
	result, err = ValidateSHACLNative(context.Background(), &nativeTargetErrorGraph{data, failure}, shapes)
	require.ErrorIs(t, err, failure)
	require.Nil(t, result)
	inactive := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeClosedShape+`:PersonShape sh:deactivated true .`)
	counting := &nativeCountingGraph{NamedGraph: data}
	result, err = ValidateSHACLNative(context.Background(), counting, inactive)
	require.NoError(t, err)
	assertNativeReport(t, result)
	require.Zero(t, counting.queries)
}

func TestNativeSHACLClosedGraphScope(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ``)
	other := data.Stage().CreateNamedGraph(sst.IRI("urn:example:closed-import"))
	child := other.CreateIRINode("Bob")
	child.AddStatement(sst.IRI(dataBase+"#age"), sst.IntegerOf(20))
	data.CreateIRINode("Alice").AddStatement(sst.IRI(dataBase+"#name"), child)
	require.NoError(t, data.AddImport(other))
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase,
		nativeCardinalityShapes+`:NameShape sh:closed true .`)
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result) // The imported child's outgoing Triples are outside data.
}

func TestNativeSHACLClosedExplicitListBoundary(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ``)
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeClosedShape+`
:PersonShape sh:ignoredProperties _:list .
_:list rdf:first data:name . _:list rdf:rest _:list .`)
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.ErrorIs(t, err, ErrUnsupportedSHACL)
	require.Nil(t, result)
}

func TestNativeSHACLClosedOfficial(t *testing.T) {
	for _, name := range []string{"closed-001", "closed-002"} {
		t.Run(name, func(t *testing.T) {
			fixture := loadW3C(t, "core/node/"+name+".ttl")
			dataInput, shapesInput, expected := w3cAction(t, fixture)
			base := "http://datashapes.org/sh/tests/core/node/" + name + ".test"
			for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
				t.Run(fmt.Sprint(mode), func(t *testing.T) {
					read := func(input w3cGraph) sst.NamedGraph {
						input = w3cWithoutHarness(input)
						stage, err := sst.RdfRead(bufio.NewReader(strings.NewReader("<"+base+"> a <http://www.w3.org/2002/07/owl#Ontology> .\n"+input.ttl)), sst.RdfFormatTurtle, sst.StrictHandler, mode)
						if stage != nil {
							t.Cleanup(stage.Close)
						}
						require.NoError(t, err)
						return stage.NamedGraph(sst.IRI(base))
					}
					result, err := ValidateSHACLNative(context.Background(), read(dataInput), read(shapesInput))
					require.NoError(t, err)
					t.Cleanup(result.Report.Stage().Close)
					require.Equal(t, expected.Conforms, result.Conforms)
					var output bytes.Buffer
					require.NoError(t, result.Report.RdfWrite(&output, sst.RdfFormatTurtle))
					actual, err := shacl.LoadTurtle(&output, "")
					require.NoError(t, err)
					checkReportGraph(t, expected, actual, shacl.IRI(result.Report.IRI().String()+"#report"), nil)
				})
			}
		})
	}
}
