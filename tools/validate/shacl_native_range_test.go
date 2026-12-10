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

func TestNativeSHACLMinInclusive(t *testing.T) {
	for _, sample := range []struct {
		name, bound, value string
		conforms           bool
	}{
		{"below", "8", "7", false},
		{"equal", "8", "8", true},
		{"above", "8", "9", true},
		{"negative", "-8", "-9", false},
		{"large exact integer", "9007199254740993", "9007199254740992", false},
		{"arbitrary integer", "1234567890123456789012345678901234567890", "1234567890123456789012345678901234567889", false},
		{"precise decimal", `"1.000000000000000000001"^^xsd:decimal`, `"1.000000000000000000000"^^xsd:decimal`, false},
		{"decimal versus integer", `"1.000000000000000000001"^^xsd:decimal`, "1", false},
		{"integer versus decimal", "1", `"1.000000000000000000001"^^xsd:decimal`, true},
		{"leading decimal point", `".5"^^xsd:decimal`, `"0.50"^^xsd:decimal`, true},
		{"integer subtype", `"23"^^xsd:int`, "23", true},
		{"unsigned maximum", `"18446744073709551615"^^xsd:unsignedLong`, `"9223372036854775807"^^xsd:long`, false},
		{"restricted arbitrary integer", `"123456789012345678901234567890"^^xsd:positiveInteger`, "123456789012345678901234567890", true},
		{"float promotion rounds integer", "16777217", `"16777216"^^xsd:float`, true},
		{"double promotion rounds decimal", `"0.10000000000000000000001"^^xsd:decimal`, `"0.1"^^xsd:double`, true},
		{"binary32 value promoted to double", `"0.1"^^xsd:float`, `"1.0E-1"^^xsd:double`, false},
		{"double retains extra precision", `"1.50000001"^^xsd:double`, `"1.5"^^xsd:float`, false},
		{"negative zero", "0", `"-0.0"^^xsd:double`, true},
		{"positive infinity equal", `"INF"^^xsd:double`, `"INF"^^xsd:float`, true},
		{"negative infinity", `"-INF"^^xsd:double`, "0", true},
		{"finite below infinity", `"INF"^^xsd:double`, "0", false},
		{"NaN value", "0", `"NaN"^^xsd:double`, false},
		{"NaN bound", `"NaN"^^xsd:double`, "0", false},
		{"string comparison", `"b"`, `"a"`, false},
		{"strings preserve whitespace", `" b"`, `"a"`, true},
		{"Unicode codepoint order", `"z"`, `"é"`, true},
		{"numeric string is incompatible", "8", `"9"`, false},
		{"language strings have no relational operator", `"a"@en`, `"z"@en`, false},
		{"false equals false", "false", "false", true},
		{"false is below true", "true", "false", false},
		{"true is above false", "false", "true", true},
		{"boolean and numeric incompatible", "0", "false", false},
		{"IRI is not ordered", "0", "data:Bob", false},
		{"date equal", `"2026-01-01"^^xsd:date`, `"2026-01-01"^^xsd:date`, true},
		{"date below", `"2026-02-28"^^xsd:date`, `"2026-02-27"^^xsd:date`, false},
		{"date timezone equality", `"2026-01-01+14:00"^^xsd:date`, `"2025-12-31-10:00"^^xsd:date`, true},
		{"datetime timezone equality", `"2026-01-01T08:00:00+08:00"^^xsd:dateTime`, `"2026-01-01T00:00:00Z"^^xsd:dateTime`, true},
		{"datetime midnight rollover", `"2026-01-02T00:00:00Z"^^xsd:dateTime`, `"2026-01-01T24:00:00Z"^^xsd:dateTime`, true},
		{"datetime local order", `"2026-01-01T12:00:00"^^xsd:dateTime`, `"2026-01-01T11:59:59"^^xsd:dateTime`, false},
		{"subnanosecond precision", `"2026-01-01T00:00:00.000000000000000000002Z"^^xsd:dateTime`, `"2026-01-01T00:00:00.000000000000000000001Z"^^xsd:dateTime`, false},
		{"timestamp shares datetime value space", `"2026-01-01T00:00:00Z"^^xsd:dateTimeStamp`, `"2026-01-01T08:00:00+08:00"^^xsd:dateTime`, true},
		{"date and datetime distinct", `"2026-01-01"^^xsd:date`, `"2026-01-01T00:00:00"^^xsd:dateTime`, false},
		{"mixed timezone indeterminate", `"2026-01-01T12:00:00Z"^^xsd:dateTime`, `"2026-01-01T12:00:00"^^xsd:dateTime`, false},
		{"unknown bound indeterminate", `"2026-01-01T12:00:00"^^xsd:dateTime`, `"2026-01-01T12:00:00Z"^^xsd:dateTime`, false},
		{"mixed timezone definitely later", `"2026-01-01T00:00:00Z"^^xsd:dateTime`, `"2026-01-03T00:00:00"^^xsd:dateTime`, true},
		{"unknown bound definitely earlier", `"2026-01-01T00:00:00"^^xsd:dateTime`, `"2026-01-03T00:00:00Z"^^xsd:dateTime`, true},
		{"year zero leap day", `"0000-03-01T00:00:00Z"^^xsd:dateTime`, `"0000-02-29T24:00:00Z"^^xsd:dateTime`, true},
		{"negative leap year", `"-0004-03-01T00:00:00Z"^^xsd:dateTime`, `"-0004-02-29T24:00:00Z"^^xsd:dateTime`, true},
		{"before year zero", `"0000-01-01T00:00:00Z"^^xsd:dateTime`, `"-0001-12-31T23:59:59Z"^^xsd:dateTime`, false},
		{"arbitrary calendar year", `"12345678901234567890-01-01T00:00:00Z"^^xsd:dateTime`, `"12345678901234567891-01-01T00:00:00Z"^^xsd:dateTime`, true},
		{"ill-typed date", `"2026-01-01"^^xsd:date`, `"2026-02-30"^^xsd:date`, false},
		{"ill-typed bound is a comparison error", `"nonsense"^^xsd:dateTime`, `"2026-01-01T00:00:00Z"^^xsd:dateTime`, false},
	} {
		for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
			t.Run(fmt.Sprintf("%s/mode%d", sample.name, mode), func(t *testing.T) {
				data := readNativeTestGraph(t, mode, dataBase, ":Alice :name "+sample.value+" .")
				shapes := readNativeTestGraph(t, mode, shapeBase,
					nativeCardinalityShapes+":NameShape sh:minInclusive "+sample.bound+" .")
				result, err := ValidateSHACLNative(context.Background(), data, shapes)
				require.NoError(t, err)
				if sample.conforms {
					assertNativeReport(t, result)
				} else {
					assertNativeReport(t, result, nativeExpectedRow{
						focus: "data:Alice", source: "shapes:NameShape",
						component: "MinInclusiveConstraintComponent", value: sample.value,
					})
				}
			})
		}
	}
}

func TestNativeSHACLMinInclusiveNodeShape(t *testing.T) {
	for _, target := range []string{"7", "8", "9"} {
		data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ``)
		shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase,
			":Shape a sh:NodeShape ; sh:targetNode "+target+" ; sh:minInclusive 8 .")
		counted := &nativeCountingGraph{NamedGraph: data}
		result, err := ValidateSHACLNative(context.Background(), counted, shapes)
		require.NoError(t, err)
		if target == "7" {
			assertNativeReport(t, result, nativeExpectedRow{
				focus: "7", source: "shapes:Shape", value: "7",
				nodeShape: true, component: "MinInclusiveConstraintComponent",
			})
		} else {
			assertNativeReport(t, result)
		}
		require.Zero(t, counted.queries)
	}
}

func TestNativeSHACLMinInclusiveOfficial(t *testing.T) {
	for _, name := range []string{"minInclusive-001", "minInclusive-002", "minInclusive-003"} {
		t.Run(name, func(t *testing.T) {
			fixture := loadW3C(t, "core/node/"+name+".ttl")
			dataInput, shapesInput, expected := w3cAction(t, fixture)
			// The two timezone fixtures deliberately reuse the first fixture's IRIs.
			const base = "http://datashapes.org/sh/tests/core/node/minInclusive-001.test"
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

func TestNativeSHACLMinInclusiveShapeErrors(t *testing.T) {
	for _, bound := range []string{"data:Bound", "_:bound", "(1 2)", "(data:Bound)", "7, 8"} {
		for _, inactive := range []string{"", ":NameShape sh:deactivated true ."} {
			t.Run(bound+inactive, func(t *testing.T) {
				data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ``)
				shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase,
					nativeCardinalityShapes+":NameShape sh:minInclusive "+bound+" .\n"+inactive)
				result, err := ValidateSHACLNative(context.Background(), data, shapes)
				require.ErrorIs(t, err, ErrInvalidSHACLShape)
				require.Nil(t, result)
			})
		}
	}
}

func TestNativeSHACLMinInclusiveCountsAndPaths(t *testing.T) {
	data := readNativeTestGraph(t, sst.SubjectTriplexMode, dataBase, `:Alice :name 5, 8, 9 .`)
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+`
:NameShape sh:minInclusive 8 ; sh:minCount 4 ; sh:maxCount 1 .`)
	counted := &nativeCountingGraph{NamedGraph: data}
	result, err := ValidateSHACLNative(context.Background(), counted, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result,
		nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", value: "5", component: "MinInclusiveConstraintComponent"},
		nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape"},
		nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", component: "MaxCountConstraintComponent"})
	require.Equal(t, 1, counted.queries)
	require.Equal(t, 3, counted.visits, "range and counts share one complete value traversal")
	data = readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, `:Alice :name "7" .`)
	shapes = readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase,
		nativeCardinalityShapes+":NameShape sh:minInclusive 8 ; sh:datatype xsd:integer .")
	result, err = ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result,
		nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", value: `"7"`, component: "MinInclusiveConstraintComponent"},
		nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", value: `"7"`, component: "DatatypeConstraintComponent"})
	data = readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, `:Alice :knows :Bob . :Alice :age 18 . :Bob :age 17 .`)
	shapes = readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, `
:Shape sh:targetNode data:Alice .
:Shape sh:path ([ sh:zeroOrMorePath data:knows ] data:age) .
:Shape sh:minInclusive 18 .`)
	result, err = ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result, nativeExpectedRow{
		focus: "data:Alice", source: "shapes:Shape", value: "17",
		component: "MinInclusiveConstraintComponent", path: "([ sh:zeroOrMorePath data:knows ] data:age)",
	})
}

func TestNativeSHACLMinInclusiveNonLiteralValues(t *testing.T) {
	for _, object := range []string{`(1 2)`, `(data:Bob data:Carol)`, `[ data:name "child" ]`, `()`} {
		data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ":Alice :name "+object+" .")
		shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+":NameShape sh:minInclusive 0 .")
		result, err := ValidateSHACLNative(context.Background(), data, shapes)
		require.NoError(t, err)
		value := "_:head"
		if object == "()" {
			value = "rdf:nil"
		}
		assertNativeReport(t, result, nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", value: value, component: "MinInclusiveConstraintComponent"})
	}
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ``)
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase,
		nativeCardinalityShapes+`:NameShape sh:minInclusive "nonsense"^^xsd:dateTime .`)
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result) // No property values means no comparisons, even for an ill-typed bound.
}

func TestNativeSHACLMinInclusiveControlsAndReadOnly(t *testing.T) {
	data := readNativeTestGraph(t, sst.SubjectTriplexMode, dataBase, `:Alice :name 7 .`)
	shapes := readNativeTestGraph(t, sst.SubjectObjectTriplexMode, shapeBase, nativeCardinalityShapes+`
:NameShape sh:minInclusive 8 ; sh:severity sh:Warning ; sh:message "at least 8"@en .`)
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
		focus: "data:Alice", source: "shapes:NameShape", value: "7",
		component: "MinInclusiveConstraintComponent", severity: "sh:Warning", messages: []string{`"at least 8"@en`},
	})
	require.Equal(t, db, snapshot(data))
	require.Equal(t, sb, snapshot(shapes))
	require.Equal(t, dm, data.IsModified())
	require.Equal(t, sm, shapes.IsModified())
	failure := errors.New("range query failed")
	failed, err := ValidateSHACLNative(context.Background(), &nativePathErrorGraph{data, dataBase + "#name", failure}, shapes)
	require.ErrorIs(t, err, failure)
	require.Nil(t, failed)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	failed, err = ValidateSHACLNative(ctx, &nativeCancelGraph{NamedGraph: data, cancel: cancel}, shapes)
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, failed)
	inactive := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+`
:NameShape sh:minInclusive 8 ; sh:deactivated true .`)
	counted := &nativeCountingGraph{NamedGraph: data}
	passed, err := ValidateSHACLNative(context.Background(), counted, inactive)
	require.NoError(t, err)
	assertNativeReport(t, passed)
	// The parent can still select its explicit target; no data query is necessary.
	require.Zero(t, counted.queries)
	data.Stage().Close()
	shapes.Stage().Close()
	var output bytes.Buffer
	require.NoError(t, result.Report.RdfWrite(&output, sst.RdfFormatTurtle))
}

func TestNativeSHACLMinExclusive(t *testing.T) {
	for _, sample := range []struct {
		name, bound, value string
		conforms           bool
	}{
		{"below", "8", "7", false},
		{"equal is excluded", "8", "8", false},
		{"above", "8", "9", true},
		{"negative boundary", "-8", "-8", false},
		{"exact integer neighbor", "9007199254740992", "9007199254740993", true},
		{"arbitrary integer equal", "123456789012345678901234567890", "123456789012345678901234567890", false},
		{"exact decimal increment", `"1.000000000000000000000"^^xsd:decimal`, `"1.000000000000000000001"^^xsd:decimal`, true},
		{"decimal equals integer", `"8.0"^^xsd:decimal`, "8", false},
		{"integer equals decimal", "8", `"8.00"^^xsd:decimal`, false},
		{"integer subtype equality", `"8"^^xsd:int`, "8", false},
		{"unsigned exact maximum", `"18446744073709551614"^^xsd:unsignedLong`, `"18446744073709551615"^^xsd:unsignedLong`, true},
		{"binary32 promotion equality", `"16777216"^^xsd:float`, "16777217", false},
		{"double promotion equality", `"0.100000000000000000001"^^xsd:decimal`, `"1.0E-1"^^xsd:double`, false},
		{"float and double ordering", `"0.1"^^xsd:double`, `"0.1"^^xsd:float`, true},
		{"negative zero equals zero", `"-0.0"^^xsd:double`, "0", false},
		{"positive infinity equality", `"INF"^^xsd:double`, `"INF"^^xsd:double`, false},
		{"finite above negative infinity", `"-INF"^^xsd:double`, "0", true},
		{"negative infinity equality", `"-INF"^^xsd:double`, `"-INF"^^xsd:double`, false},
		{"NaN value", "0", `"NaN"^^xsd:double`, false},
		{"NaN bound", `"NaN"^^xsd:double`, "9", false},
		{"numeric string incompatible", "8", `"9"`, false},
		{"string equality", `"a"`, `"a"`, false},
		{"string above", `"a"`, `"b"`, true},
		{"boolean equality", "false", "false", false},
		{"boolean above", "false", "true", true},
		{"no boolean above true", "true", "true", false},
		{"language string unordered", `"a"@en`, `"b"@en`, false},
		{"IRI unordered", "8", "data:Bob", false},
		{"date equality", `"2026-01-01"^^xsd:date`, `"2026-01-01"^^xsd:date`, false},
		{"date above", `"2026-01-01"^^xsd:date`, `"2026-01-02"^^xsd:date`, true},
		{"timezone equality excluded", `"2026-01-01T08:00:00+08:00"^^xsd:dateTime`, `"2026-01-01T00:00:00Z"^^xsd:dateTime`, false},
		{"midnight rollover equality", `"2026-01-02T00:00:00Z"^^xsd:dateTime`, `"2026-01-01T24:00:00Z"^^xsd:dateTime`, false},
		{"fractional second increment", `"2026-01-01T00:00:00.000000000000000000001Z"^^xsd:dateTime`, `"2026-01-01T00:00:00.000000000000000000002Z"^^xsd:dateTime`, true},
		{"timestamp same value space", `"2026-01-01T00:00:00Z"^^xsd:dateTimeStamp`, `"2026-01-01T00:00:00Z"^^xsd:dateTime`, false},
		{"timezone indeterminate", `"2026-01-01T00:00:00Z"^^xsd:dateTime`, `"2026-01-01T00:00:00"^^xsd:dateTime`, false},
		{"unknown timezone definitely later", `"2026-01-01T00:00:00Z"^^xsd:dateTime`, `"2026-01-03T00:00:00"^^xsd:dateTime`, true},
		{"large calendar equality", `"12345678901234567890-01-01T00:00:00Z"^^xsd:dateTime`, `"12345678901234567890-01-01T00:00:00Z"^^xsd:dateTime`, false},
		{"negative year advances", `"-0001-12-31T23:59:59Z"^^xsd:dateTime`, `"0000-01-01T00:00:00Z"^^xsd:dateTime`, true},
		{"ill-typed date value", `"2026-01-01"^^xsd:date`, `"invalid"^^xsd:date`, false},
	} {
		for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
			t.Run(fmt.Sprintf("%s/mode%d", sample.name, mode), func(t *testing.T) {
				data := readNativeTestGraph(t, mode, dataBase, ":Alice :name "+sample.value+" .")
				shapes := readNativeTestGraph(t, mode, shapeBase,
					nativeCardinalityShapes+":NameShape sh:minExclusive "+sample.bound+" .")
				result, err := ValidateSHACLNative(context.Background(), data, shapes)
				require.NoError(t, err)
				if sample.conforms {
					assertNativeReport(t, result)
				} else {
					assertNativeReport(t, result, nativeExpectedRow{
						focus: "data:Alice", source: "shapes:NameShape", value: sample.value,
						component: "MinExclusiveConstraintComponent",
					})
				}
			})
		}
	}
}

func TestNativeSHACLMinExclusiveOfficial(t *testing.T) {
	for _, name := range []string{"node/minExclusive-001", "property/minExclusive-001", "property/minExclusive-002"} {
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

func TestNativeSHACLMinExclusiveShapeErrors(t *testing.T) {
	for _, bound := range []string{"data:Bound", "_:bound", "(1 2)", "(data:Bound)", "7, 8"} {
		for _, inactive := range []string{"", ":NameShape sh:deactivated true ."} {
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ``)
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase,
				nativeCardinalityShapes+":NameShape sh:minExclusive "+bound+" .\n"+inactive)
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.ErrorIs(t, err, ErrInvalidSHACLShape)
			require.Nil(t, result)
		}
	}
}

func TestNativeSHACLLowerBoundsTogether(t *testing.T) {
	for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
		data := readNativeTestGraph(t, mode, dataBase, `:Alice :name 7, 8, 9 .`)
		shapes := readNativeTestGraph(t, mode, shapeBase, nativeCardinalityShapes+`
:NameShape sh:minInclusive 8 ; sh:minExclusive 8 ; sh:minCount 4 ; sh:maxCount 1 .`)
		counted := &nativeCountingGraph{NamedGraph: data}
		result, err := ValidateSHACLNative(context.Background(), counted, shapes)
		require.NoError(t, err)
		assertNativeReport(t, result,
			nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", value: "7", component: "MinInclusiveConstraintComponent"},
			nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", value: "7", component: "MinExclusiveConstraintComponent"},
			nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", value: "8", component: "MinExclusiveConstraintComponent"},
			nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape"},
			nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", component: "MaxCountConstraintComponent"})
		require.Equal(t, 1, counted.queries)
		require.Equal(t, 3, counted.visits, "both bounds and counts inspect all values in one traversal")
	}
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, `:Alice :name (1 2) .`)
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase,
		nativeCardinalityShapes+":NameShape sh:minInclusive 0 ; sh:minExclusive 0 .")
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result,
		nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", value: "_:head", component: "MinInclusiveConstraintComponent"},
		nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", value: "_:head", component: "MinExclusiveConstraintComponent"})
	require.Len(t, result.Origins, 1, "both results retain the same original Collection occurrence")
	data = readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ``)
	shapes = readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+":NameShape sh:minExclusive 8 .")
	result, err = ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result) // A strict bound does not make an absent property required.
}

func TestNativeSHACLMinExclusiveControlsAndReadOnly(t *testing.T) {
	data := readNativeTestGraph(t, sst.SubjectTriplexMode, dataBase, `:Alice :knows :Bob . :Bob :age 8 .`)
	shapes := readNativeTestGraph(t, sst.SubjectObjectTriplexMode, shapeBase, `
:Shape sh:targetNode data:Alice ; sh:path (data:knows data:age) ;
    sh:minExclusive 8 ; sh:severity sh:Warning ; sh:message "greater than 8"@en .`)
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
		focus: "data:Alice", source: "shapes:Shape", value: "8", path: "(data:knows data:age)",
		component: "MinExclusiveConstraintComponent", severity: "sh:Warning", messages: []string{`"greater than 8"@en`},
	})
	require.Equal(t, db, snapshot(data))
	require.Equal(t, sb, snapshot(shapes))
	require.Equal(t, dm, data.IsModified())
	require.Equal(t, sm, shapes.IsModified())
	failure := errors.New("exclusive range query failed")
	failed, err := ValidateSHACLNative(context.Background(), &nativePathErrorGraph{data, dataBase + "#age", failure}, shapes)
	require.ErrorIs(t, err, failure)
	require.Nil(t, failed)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	failed, err = ValidateSHACLNative(ctx, &nativeCancelGraph{NamedGraph: data, cancel: cancel}, shapes)
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, failed)
	inactive := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase,
		`:Shape sh:targetNode data:Alice ; sh:path (data:knows data:age) ; sh:minExclusive 8 ; sh:deactivated true .`)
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
