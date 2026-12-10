// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/stretchr/testify/require"
)

func TestNativeSHACLDatatype(t *testing.T) {
	for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
		for _, sample := range []struct{ datatype, value string }{
			{"xsd:string", `"Alice"`},
			{"rdf:langString", `"Alice"@en`},
			{"rdf:langString", `"山"@zh-Hant-TW`},
			{"xsd:boolean", "true"},
			{"xsd:integer", "23"},
			{"xsd:integer", "1234567890123456789012345678901234567890"},
			{"xsd:positiveInteger", `"123456789012345678901234567890"^^xsd:positiveInteger`},
			{"xsd:nonNegativeInteger", `"-000"^^xsd:nonNegativeInteger`},
			{"xsd:negativeInteger", `"-123456789012345678901234567890"^^xsd:negativeInteger`},
			{"xsd:nonPositiveInteger", `"0"^^xsd:nonPositiveInteger`},
			{"xsd:byte", `"23"^^xsd:byte`},
			{"xsd:short", `"23"^^xsd:short`},
			{"xsd:int", `"23"^^xsd:int`},
			{"xsd:long", `"23"^^xsd:long`},
			{"xsd:unsignedByte", `"23"^^xsd:unsignedByte`},
			{"xsd:unsignedShort", `"23"^^xsd:unsignedShort`},
			{"xsd:unsignedInt", `"23"^^xsd:unsignedInt`},
			{"xsd:unsignedLong", `"18446744073709551615"^^xsd:unsignedLong`},
			{"xsd:float", `"1.25"^^xsd:float`},
			{"xsd:double", `"1.25E0"^^xsd:double`},
			{"xsd:decimal", `"12345678901234567890.1234567890123456789"^^xsd:decimal`},
			{"xsd:date", `"2026-02-25"^^xsd:date`},
			{"xsd:dateTime", `"2026-10-23T12:30:00"^^xsd:dateTime`},
			{"xsd:dateTimeStamp", `"2026-10-23T12:30:00Z"^^xsd:dateTimeStamp`},
		} {
			for _, matches := range []bool{true, false} {
				t.Run(fmt.Sprintf("mode%d/%s/match=%t", mode, sample.datatype, matches), func(t *testing.T) {
					datatype := sample.datatype
					if !matches {
						datatype = "xsd:string"
						if sample.datatype == datatype {
							datatype = "xsd:integer"
						}
					}
					data := readNativeTestGraph(t, mode, dataBase, ":Alice :name "+sample.value+" .")
					shapes := readNativeTestGraph(t, mode, shapeBase, nativeCardinalityShapes+":NameShape sh:datatype "+datatype+" .")
					result, err := ValidateSHACLNative(context.Background(), data, shapes)
					require.NoError(t, err)
					if matches {
						assertNativeReport(t, result)
					} else {
						assertNativeReport(t, result, nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", value: sample.value, component: "DatatypeConstraintComponent"})
					}
				})
			}
		}
	}
}

func TestNativeSHACLDatatypeIntegerIdentity(t *testing.T) {
	for _, datatype := range []string{"integer", "byte", "short", "int", "long", "unsignedByte", "unsignedShort", "unsignedInt", "unsignedLong"} {
		for _, required := range []string{"integer", "int"} {
			t.Run(datatype+"/requires-"+required, func(t *testing.T) {
				value := `"23"^^xsd:` + datatype
				data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ":Alice :name "+value+" .")
				shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+":NameShape sh:datatype xsd:"+required+" .")
				result, err := ValidateSHACLNative(context.Background(), data, shapes)
				require.NoError(t, err)
				if datatype == required {
					assertNativeReport(t, result)
				} else {
					assertNativeReport(t, result, nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", value: value, component: "DatatypeConstraintComponent"})
				}
			})
		}
	}
}

func TestNativeSHACLDatatypeNonLiteralsAndMissing(t *testing.T) {
	for _, sample := range []struct{ name, body, value string }{
		{"IRI", `:Alice :name :Bob .`, "data:Bob"},
		{"Blank Node", `:Alice :name _:b . _:b :hint "b" .`, "_:value"},
		{"LiteralCollection", `:Alice :name (1 2) .`, "_:value"},
		{"TermCollection", `:Alice :name (:Bob "b") .`, "_:value"},
		{"empty list", `:Alice :name () .`, "rdf:nil"},
		{"missing", ``, ""},
	} {
		t.Run(sample.name, func(t *testing.T) {
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, sample.body)
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+":NameShape sh:datatype xsd:integer .")
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			if sample.value == "" {
				assertNativeReport(t, result)
			} else {
				assertNativeReport(t, result, nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", value: sample.value, component: "DatatypeConstraintComponent"})
			}
		})
	}
}

func TestNativeSHACLDatatypeNodeShape(t *testing.T) {
	for _, sample := range []struct {
		target, datatype string
		conforms         bool
	}{
		{"23", "xsd:integer", true},
		{`"23"^^xsd:int`, "xsd:integer", false},
		{`"Alice"`, "xsd:string", true},
		{"data:Alice", "xsd:string", false},
		{`"Alice"@en`, "rdf:langString", true},
		{`"nonsense"^^xsd:dateTime`, "xsd:dateTime", false},
	} {
		for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
			t.Run(fmt.Sprintf("mode%d/%s/%s", mode, sample.target, sample.datatype), func(t *testing.T) {
				data := readNativeTestGraph(t, mode, dataBase, ``)
				shapes := readNativeTestGraph(t, mode, shapeBase, ":Shape a sh:NodeShape .\n:Shape sh:targetNode "+sample.target+" .\n:Shape sh:datatype "+sample.datatype+" .")
				wrapped := &nativeCountingGraph{NamedGraph: data}
				result, err := ValidateSHACLNative(context.Background(), wrapped, shapes)
				require.NoError(t, err)
				if sample.conforms {
					assertNativeReport(t, result)
				} else {
					assertNativeReport(t, result, nativeExpectedRow{focus: sample.target, source: "shapes:Shape", value: sample.target, nodeShape: true, component: "DatatypeConstraintComponent"})
				}
				require.Zero(t, wrapped.queries)
			})
		}
	}
}

// Exercise date lexical checks through the public API and compare complete RDF
// reports; years and fractions are not restricted by Go time.Time or int64.
func TestNativeSHACLDatatypeDates(t *testing.T) {
	for _, sample := range []struct {
		lexical         string
		dateTime, stamp bool
	}{
		{"2026-10-23T12:30:00", true, false},
		{"2026-10-23T12:30:00Z", true, true},
		{"2024-02-29T23:59:59.123456789012345678901Z", true, true},
		{"2000-02-29T00:00:00+14:00", true, true},
		{"2026-01-01T00:00:00-14:00", true, true},
		{"2026-01-01T00:00:00+13:59", true, true},
		{"2026-01-01T24:00:00.000Z", true, true},
		{"2026-12-31T24:00:00", true, false},
		{"0000-02-29T00:00:00Z", true, true},
		{"-0004-02-29T00:00:00Z", true, true},
		{"10000000000000000000000-02-29T00:00:00Z", true, true},
		{" \t2026-10-23T12:30:00Z\r\n", true, true},
		{"nonsense", false, false},
		{"2026-10-23", false, false},
		{"2023-02-29T12:30:00Z", false, false},
		{"1900-02-29T00:00:00Z", false, false},
		{"2100-02-29T00:00:00Z", false, false},
		{"2024-02-30T00:00:00Z", false, false},
		{"2026-04-31T00:00:00Z", false, false},
		{"2026-00-01T00:00:00Z", false, false},
		{"2026-13-01T00:00:00Z", false, false},
		{"2026-01-00T00:00:00Z", false, false},
		{"2026-01-32T00:00:00Z", false, false},
		{"2026-01-01T25:00:00Z", false, false},
		{"2026-01-01T24:01:00Z", false, false},
		{"2026-01-01T24:00:00.001Z", false, false},
		{"2026-01-01T00:60:00Z", false, false},
		{"2026-01-01T00:00:60Z", false, false},
		{"2026-01-01T00:00:00+14:01", false, false},
		{"2026-01-01T00:00:00-15:00", false, false},
		{"2026-01-01T00:00:00+01:60", false, false},
		{"2026-01-01t00:00:00z", false, false},
		{"026-01-01T00:00:00Z", false, false},
		{"02026-01-01T00:00:00Z", false, false},
		{"+2026-01-01T00:00:00Z", false, false},
		{"2026-1-01T00:00:00Z", false, false},
		{"2026-01-01T00:00:00.Z", false, false},
		{"2026-01-01T00:00:00Zjunk", false, false},
	} {
		for _, datatype := range []string{"dateTime", "dateTimeStamp"} {
			t.Run(datatype+"/"+sample.lexical, func(t *testing.T) {
				value := fmt.Sprintf("%q^^xsd:%s", sample.lexical, datatype)
				data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ":Alice :name "+value+" .")
				shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+":NameShape sh:datatype xsd:"+datatype+" .")
				result, err := ValidateSHACLNative(context.Background(), data, shapes)
				require.NoError(t, err, "an ill-typed date is a violation, not a Shape or input error")
				conforms := sample.dateTime
				if datatype == "dateTimeStamp" {
					conforms = sample.stamp
				}
				if conforms {
					assertNativeReport(t, result)
				} else {
					assertNativeReport(t, result, nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", value: value, component: "DatatypeConstraintComponent"})
				}
			})
		}
	}
}

func TestNativeSHACLDatatypeShapeErrors(t *testing.T) {
	for _, value := range []string{`"integer"`, "23", "_:datatype", "(xsd:integer)", "(1 2)", "xsd:integer, xsd:string"} {
		for _, inactive := range []string{"", ":NameShape sh:deactivated true ."} {
			t.Run(value+inactive, func(t *testing.T) {
				data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ``)
				shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+":NameShape sh:datatype "+value+" .\n"+inactive)
				result, err := ValidateSHACLNative(context.Background(), data, shapes)
				require.ErrorIs(t, err, ErrInvalidSHACLShape)
				require.Nil(t, result)
			})
		}
	}
	// Any IRI is legal in sh:datatype; it is not a whitelist of implemented storage types.
	for _, datatype := range []string{"xsd:date", "data:CustomDatatype"} {
		t.Run(datatype, func(t *testing.T) {
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, `:Alice :name "value" .`)
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+":NameShape sh:datatype "+datatype+" .")
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			assertNativeReport(t, result, nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", value: `"value"`, component: "DatatypeConstraintComponent"})
		})
	}
}

func TestNativeSHACLDatatypeAndCounts(t *testing.T) {
	for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
		t.Run(fmt.Sprintf("mode%d", mode), func(t *testing.T) {
			data := readNativeTestGraph(t, mode, dataBase, ":Alice :name 23 .\n:Alice :name \"bad\" .\n:Alice :name :Bob .")
			shapes := readNativeTestGraph(t, mode, shapeBase, nativeCardinalityShapes+`
:NameShape sh:datatype xsd:integer .
:NameShape sh:nodeKind sh:Literal .
:NameShape sh:minCount 4 .
:NameShape sh:maxCount 1 .`)
			wrapped := &nativeCountingGraph{NamedGraph: data}
			result, err := ValidateSHACLNative(context.Background(), wrapped, shapes)
			require.NoError(t, err)
			assertNativeReport(t, result,
				nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", component: "DatatypeConstraintComponent", value: `"bad"`},
				nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", component: "DatatypeConstraintComponent", value: "data:Bob"},
				nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", component: "NodeKindConstraintComponent", value: "data:Bob"},
				nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", component: "MinCountConstraintComponent"},
				nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", component: "MaxCountConstraintComponent"})
			require.Equal(t, 1, wrapped.queries)
			require.Equal(t, 3, wrapped.visits, "datatype must not stop when a count bound is decided")
		})
	}
}

func TestNativeSHACLDatatypeReportIdentity(t *testing.T) {
	for _, shared := range []bool{true, false} {
		t.Run(fmt.Sprintf("shared=%t", shared), func(t *testing.T) {
			body := ":Alice :name (1 2) .\n:Bob :name (1 2) ."
			if shared {
				body = ":Alice :name _:b .\n:Bob :name _:b .\n_:b :hint \"shared\" ."
			}
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, body)
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, strings.ReplaceAll(nativeCardinalityShapes, ":NameShape", "_:property")+"_:property sh:datatype xsd:integer .\n:PersonShape sh:targetNode data:Bob .")
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			second, origins := "_:second", 3
			if shared {
				second, origins = "_:first", 2
			}
			assertNativeReport(t, result,
				nativeExpectedRow{focus: "data:Alice", source: "_:source", value: "_:first", component: "DatatypeConstraintComponent"},
				nativeExpectedRow{focus: "data:Bob", source: "_:source", value: second, component: "DatatypeConstraintComponent"})
			require.Len(t, result.Origins, origins)
		})
	}
}

// Reproduce the SHACL specification's section 4.1.2 example with SST-owned IRIs
// and a named PropertyShape. This is not an unchanged W3C test-suite fixture.
func TestNativeSHACLDatatypeExample(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, `
:Alice :age "23"^^xsd:integer .
:Bob :age "twenty two" .
:Carol :age "23"^^xsd:int .`)
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, `
:PersonShape a sh:NodeShape .
:PersonShape sh:targetNode data:Alice .
:PersonShape sh:targetNode data:Bob .
:PersonShape sh:targetNode data:Carol .
:PersonShape sh:property :AgeShape .
:AgeShape a sh:PropertyShape .
:AgeShape sh:path data:age .
:AgeShape sh:datatype xsd:integer .`)
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result,
		nativeExpectedRow{focus: "data:Bob", path: "data:age", source: "shapes:AgeShape", value: `"twenty two"`, component: "DatatypeConstraintComponent"},
		nativeExpectedRow{focus: "data:Carol", path: "data:age", source: "shapes:AgeShape", value: `"23"^^xsd:int`, component: "DatatypeConstraintComponent"})
	t.Log("Conforms=false; results=2; Alice conforms, Bob is a string, Carol is xsd:int")
}
