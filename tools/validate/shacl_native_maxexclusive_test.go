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

func TestNativeSHACLMaxExclusive(t *testing.T) {
	for _, sample := range []struct {
		name, bound, value string
		conforms           bool
	}{
		{"below", "8", "7", true},
		{"equal", "8", "8", false},
		{"above", "8", "9", false},
		{"negative", "-8", "-7", false},
		{"exact integer neighbor", "9007199254740992", "9007199254740993", false},
		{"arbitrary integer", "123456789012345678901234567890", "123456789012345678901234567891", false},
		{"exact decimal increment", `"1.000000000000000000000"^^xsd:decimal`, `"1.000000000000000000001"^^xsd:decimal`, false},
		{"decimal and integer equality", "8", `"8.00"^^xsd:decimal`, false},
		{"integer above decimal", `"8.0"^^xsd:decimal`, "9", false},
		{"unsigned maximum equality", `"18446744073709551615"^^xsd:unsignedLong`, `"18446744073709551615"^^xsd:unsignedLong`, false},
		{"binary32 promotion equality", `"16777216"^^xsd:float`, "16777217", false},
		{"promoted float above double", `"0.1"^^xsd:double`, `"0.1"^^xsd:float`, false},
		{"double below promoted float", `"0.1"^^xsd:float`, `"0.1"^^xsd:double`, true},
		{"signed zero", "0", `"-0.0E0"^^xsd:double`, false},
		{"finite below infinity", `"INF"^^xsd:double`, "8", true},
		{"infinity equality", `"INF"^^xsd:double`, `"INF"^^xsd:double`, false},
		{"negative infinity equality", `"-INF"^^xsd:double`, `"-INF"^^xsd:double`, false},
		{"finite above negative infinity", `"-INF"^^xsd:double`, "0", false},
		{"infinity above finite", "8", `"INF"^^xsd:double`, false},
		{"NaN value", "8", `"NaN"^^xsd:double`, false},
		{"NaN bound", `"NaN"^^xsd:double`, "8", false},
		{"string below", `"b"`, `"a"`, true},
		{"string equality", `"b"`, `"b"`, false},
		{"string above", `"b"`, `"c"`, false},
		{"numeric string incompatible", "8", `"7"`, false},
		{"language strings unordered", `"z"@en`, `"a"@en`, false},
		{"boolean equality", "true", "true", false},
		{"boolean below", "true", "false", true},
		{"boolean above", "false", "true", false},
		{"IRI unordered", "8", "data:Bob", false},
		{"date equality", `"2026-01-01"^^xsd:date`, `"2026-01-01"^^xsd:date`, false},
		{"date above", `"2026-01-01"^^xsd:date`, `"2026-01-02"^^xsd:date`, false},
		{"timezone equality", `"2026-01-01T08:00:00+08:00"^^xsd:dateTime`, `"2026-01-01T00:00:00Z"^^xsd:dateTime`, false},
		{"timestamp same value space", `"2026-01-01T00:00:00Z"^^xsd:dateTime`, `"2026-01-01T08:00:00+08:00"^^xsd:dateTimeStamp`, false},
		{"fraction increment exceeds bound", `"2026-01-01T00:00:00.000000000000000000001Z"^^xsd:dateTime`, `"2026-01-01T00:00:00.000000000000000000002Z"^^xsd:dateTime`, false},
		{"timezone indeterminate", `"2026-01-01T00:00:00Z"^^xsd:dateTime`, `"2026-01-01T00:00:00"^^xsd:dateTime`, false},
		{"unknown value definitely earlier", `"2026-01-03T00:00:00Z"^^xsd:dateTime`, `"2026-01-01T00:00:00"^^xsd:dateTime`, true},
		{"unknown bound definitely later", `"2026-01-03T00:00:00"^^xsd:dateTime`, `"2026-01-01T00:00:00Z"^^xsd:dateTime`, true},
		{"arbitrary year below", `"12345678901234567890-01-01T00:00:00Z"^^xsd:dateTime`, `"12345678901234567889-01-01T00:00:00Z"^^xsd:dateTime`, true},
		{"date and datetime incompatible", `"2026-01-01"^^xsd:date`, `"2026-01-01T00:00:00Z"^^xsd:dateTime`, false},
		{"ill-typed calendar value", `"2026-01-01"^^xsd:date`, `"invalid"^^xsd:date`, false},
	} {
		for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
			t.Run(fmt.Sprintf("%s/mode%d", sample.name, mode), func(t *testing.T) {
				data := readNativeTestGraph(t, mode, dataBase, ":Alice :name "+sample.value+" .")
				shapes := readNativeTestGraph(t, mode, shapeBase,
					nativeCardinalityShapes+":NameShape sh:maxExclusive "+sample.bound+" .")
				result, err := ValidateSHACLNative(context.Background(), data, shapes)
				require.NoError(t, err)
				if sample.conforms {
					assertNativeReport(t, result)
				} else {
					assertNativeReport(t, result, nativeExpectedRow{
						focus: "data:Alice", source: "shapes:NameShape", value: sample.value,
						component: "MaxExclusiveConstraintComponent",
					})
				}
			})
		}
	}
}

func TestNativeSHACLMaxExclusiveOfficial(t *testing.T) {
	for _, name := range []string{"node/maxExclusive-001", "property/maxExclusive-001"} {
		t.Run(name, func(t *testing.T) {
			fixture := loadW3C(t, "core/"+name+".ttl")
			dataInput, shapesInput, expected := w3cAction(t, fixture)
			base := "http://datashapes.org/sh/tests/core/" + name + ".test"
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

func TestNativeSHACLMaxExclusiveShapeErrors(t *testing.T) {
	for _, bound := range []string{"data:Bound", "_:bound", "(1 2)", "(data:Bound)", "7, 8"} {
		for _, inactive := range []string{"", ":NameShape sh:deactivated true ."} {
			t.Run(bound+inactive, func(t *testing.T) {
				data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ``)
				shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase,
					nativeCardinalityShapes+":NameShape sh:maxExclusive "+bound+" .\n"+inactive)
				result, err := ValidateSHACLNative(context.Background(), data, shapes)
				require.ErrorIs(t, err, ErrInvalidSHACLShape)
				require.Nil(t, result)
			})
		}
	}
}

func TestNativeSHACLMaxExclusiveNonLiteralValues(t *testing.T) {
	for _, object := range []string{`(1 2)`, `(data:Bob data:Carol)`, `[ data:name "child" ]`, `()`} {
		data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ":Alice :name "+object+" .")
		shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+":NameShape sh:maxExclusive 8 .")
		result, err := ValidateSHACLNative(context.Background(), data, shapes)
		require.NoError(t, err)
		value := "_:head"
		if object == "()" {
			value = "rdf:nil"
		}
		assertNativeReport(t, result, nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", value: value, component: "MaxExclusiveConstraintComponent"})
	}
}

func TestNativeSHACLMaxExclusiveControlsAndReadOnly(t *testing.T) {
	data := readNativeTestGraph(t, sst.SubjectTriplexMode, dataBase, `:Alice :knows :Bob . :Bob :age 9 .`)
	shapes := readNativeTestGraph(t, sst.SubjectObjectTriplexMode, shapeBase, `
:Shape sh:targetNode data:Alice ; sh:path (data:knows data:age) ;
    sh:maxExclusive 8 ; sh:severity sh:Warning ; sh:message "less than 8"@en .`)
	snapshot := func(graph sst.NamedGraph) string {
		var output bytes.Buffer
		require.NoError(t, graph.SstWrite(&output))
		return output.String()
	}
	db, sb := snapshot(data), snapshot(shapes)
	dm, sm := data.IsModified(), shapes.IsModified()
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result, nativeExpectedRow{
		focus: "data:Alice", source: "shapes:Shape", value: "9", path: "(data:knows data:age)",
		component: "MaxExclusiveConstraintComponent", severity: "sh:Warning", messages: []string{`"less than 8"@en`},
	})
	require.Equal(t, db, snapshot(data))
	require.Equal(t, sb, snapshot(shapes))
	require.Equal(t, dm, data.IsModified())
	require.Equal(t, sm, shapes.IsModified())
	failure := errors.New("upper range query failed")
	failed, err := ValidateSHACLNative(context.Background(), &nativePathErrorGraph{data, dataBase + "#age", failure}, shapes)
	require.ErrorIs(t, err, failure)
	require.Nil(t, failed)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	failed, err = ValidateSHACLNative(ctx, &nativeCancelGraph{NamedGraph: data, cancel: cancel}, shapes)
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, failed)
	inactive := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase,
		`:Shape sh:targetNode data:Alice ; sh:path (data:knows data:age) ; sh:maxExclusive 8 ; sh:deactivated true .`)
	counted := &nativeCountingGraph{NamedGraph: data}
	passed, err := ValidateSHACLNative(context.Background(), counted, inactive)
	require.NoError(t, err)
	assertNativeReport(t, passed)
	require.Zero(t, counted.queries)
	data.Stage().Close()
	shapes.Stage().Close()
	var output bytes.Buffer
	require.NoError(t, result.Report.RdfWrite(&output, sst.RdfFormatTurtle))
}

func TestNativeSHACLMaxExclusiveUpperBoundsTogether(t *testing.T) {
	for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
		data := readNativeTestGraph(t, mode, dataBase, `:Alice :name 7, 8, 9 .`)
		shapes := readNativeTestGraph(t, mode, shapeBase, nativeCardinalityShapes+`:NameShape sh:maxInclusive 8 ; sh:maxExclusive 8 .`)
		result, err := ValidateSHACLNative(context.Background(), data, shapes)
		require.NoError(t, err)
		assertNativeReport(t, result,
			nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", value: "8", component: "MaxExclusiveConstraintComponent"},
			nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", value: "9", component: "MaxExclusiveConstraintComponent"},
			nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", value: "9", component: "MaxInclusiveConstraintComponent"})
		empty := readNativeTestGraph(t, mode, dataBase, ``)
		result, err = ValidateSHACLNative(context.Background(), empty, shapes)
		require.NoError(t, err)
		assertNativeReport(t, result)
	}
}
