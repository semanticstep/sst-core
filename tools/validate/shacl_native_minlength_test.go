// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"context"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/stretchr/testify/require"
)

func TestNativeSHACLMinLength(t *testing.T) {
	for _, sample := range []struct {
		name, bound, value, violation string
	}{
		{"below", "2", `"中"`, `"中"`},
		{"equal", "2", `"中😀"`, ""},
		{"above", "2", `"你好呀"`, ""},
		{"combining mark", "2", `"e\u0301"`, ""},
		{"empty string", "1", `""`, `""`},
		{"language tag excluded", "2", `"中"@zh`, `"中"@zh`},
		{"short integer", "3", "12", "12"},
		{"exact integer", "3", "123", ""},
		{"double uses RDF lexical form", "3", `"2.0"^^xsd:double`, ""},
		{"positive infinity", "4", `"INF"^^xsd:double`, `"INF"^^xsd:double`},
		{"full IRI", "10", "data:Bob", ""},
		{"absent value", "1", "", ""},
		{"zero", "0", `""`, ""},
		{"negative", "-1", `""`, ""},
		{"large bound", "123456789012345678901", `"hi"`, `"hi"`},
		{"blank node at zero", "0", `[ :name "child" ]`, "_:head"},
		{"literal Collection head", "0", "(1 2)", "_:head"},
		{"TermCollection head", "0", "(data:Bob data:Carol)", "_:head"},
		{"empty list IRI", "2", "()", ""},
	} {
		t.Run(sample.name, func(t *testing.T) {
			body := ""
			if sample.value != "" {
				body = ":Alice :name " + sample.value + " ."
			}
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, body)
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase,
				nativeCardinalityShapes+":NameShape sh:minLength "+sample.bound+" .")
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			if sample.violation == "" {
				assertNativeReport(t, result)
			} else {
				assertNativeReport(t, result, nativeExpectedRow{
					focus: "data:Alice", source: "shapes:NameShape", value: sample.violation,
					component: "MinLengthConstraintComponent",
				})
			}
		})
	}
}

func TestNativeSHACLMinLengthShapeErrors(t *testing.T) {
	assertNativeLengthShapeErrors(t, "minLength")
}

func TestNativeSHACLMaxLengthShapeErrors(t *testing.T) {
	assertNativeLengthShapeErrors(t, "maxLength")
}

func assertNativeLengthShapeErrors(t *testing.T, parameter string) {
	t.Helper()
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ``)
	for _, bound := range []string{`"2"`, "2.0", `"2"^^xsd:int`, "data:Bound", "(2)", "1, 2"} {
		t.Run(bound, func(t *testing.T) {
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase,
				nativeCardinalityShapes+":NameShape sh:"+parameter+" "+bound+" ; sh:deactivated true .")
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.ErrorIs(t, err, ErrInvalidSHACLShape)
			require.Nil(t, result)
		})
	}
}

func TestNativeSHACLMinLengthOfficial(t *testing.T) {
	assertNativeOfficialReports(t, "node/minLength-001", "property/minLength-001")
}

func TestNativeSHACLMaxLengthOfficial(t *testing.T) {
	assertNativeOfficialReports(t, "node/maxLength-001", "property/maxLength-001")
}

func TestNativeSHACLMaxLength(t *testing.T) {
	for _, sample := range []struct {
		name, upperBound, value, violation string
	}{
		{"exact length including emoji", "2", `"中😀"@zh`, ""},
		{"combining mark counts separately", "1", `"é"`, `"é"`},
		{"full IRI", "10", "data:Bob", "data:Bob"},
		{"double uses RDF lexical form", "2", `"2.0"^^xsd:double`, "2.0E0"},
		{"zero allows empty string", "0", `""`, ""},
		{"zero rejects nonempty string", "0", `"李"`, `"李"`},
		{"negative rejects empty string", "-1", `""`, `""`},
		{"large bound", "123456789012345678901", `"李雷"`, ""},
		{"large negative bound", "-123456789012345678901", `""`, `""`},
		{"large bound still rejects Collection head", "123456789012345678901", "(1 2)", "_:head"},
	} {
		t.Run(sample.name, func(t *testing.T) {
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ":Alice :name "+sample.value+" .")
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase,
				nativeCardinalityShapes+":NameShape sh:maxLength "+sample.upperBound+" .")
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			if sample.violation == "" {
				assertNativeReport(t, result)
			} else {
				assertNativeReport(t, result, nativeExpectedRow{
					focus: "data:Alice", source: "shapes:NameShape", value: sample.violation,
					component: "MaxLengthConstraintComponent",
				})
			}
		})
	}
}

func TestNativeSHACLMaxLengthWithMinLength(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase,
		`:Alice :name "李", "李雷", "欧阳娜", [ :name "child" ] .`)
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase,
		nativeCardinalityShapes+`:NameShape sh:minLength 2 ; sh:maxLength 2 .`)
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result,
		nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", value: `"李"`, component: "MinLengthConstraintComponent"},
		nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", value: `"欧阳娜"`, component: "MaxLengthConstraintComponent"},
		nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", value: "_:head", component: "MinLengthConstraintComponent"},
		nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", value: "_:head", component: "MaxLengthConstraintComponent"})
}
