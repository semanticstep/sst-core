// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"context"
	"strconv"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/stretchr/testify/require"
)

func TestNativeSHACLPatternOfficial(t *testing.T) {
	assertNativeOfficialReports(t, "node/pattern-001", "node/pattern-002", "property/pattern-001", "property/pattern-002")
}

func TestNativeSHACLPattern(t *testing.T) {
	for _, sample := range []struct {
		name, pattern, flags, value, failure string
	}{
		{"substring", "EQ", "", "\"pre-EQ-12\"", ""},
		{"anchors", "^EQ-[0-9]{4}$", "", "\"EQ-12\"", "\"EQ-12\""},
		{"leading zero in repetition", "^a{02}$", "", "\"aa\"", ""},
		{"case mismatch", "^EQ", "", "\"eq-12\"", "\"eq-12\""},
		{"case-insensitive", "^EQ", "i", "\"eq-12\"", ""},
		{"no implicit multiline", "^EQ$", "", "\"a\\nEQ\\nb\"", "\"a\\nEQ\\nb\""},
		{"multiline", "^EQ$", "m", "\"a\\nEQ\\nb\"", ""},
		{"dot excludes carriage return", "^a.b$", "", "\"a\\rb\"", "\"a\\rb\""},
		{"dot spans lines", "^a.b$", "s", "\"a\\nb\"", ""},
		{"free spacing", "^ E [ Q] [0-9] {2} $", "x", "\"E 12\"", ""},
		{"case, line and spacing flags combine", "^ E . Q $", "imsx", "\"x\\ne\\nq\\ny\"", ""},
		{"unicode digit", "^\\d$", "", "\"٣\"", ""},
		{"unicode word", "^\\w+$", "", "\"等式😀\"", ""},
		{"xml whitespace", "^\\s$", "", "\"\\u000C\"", "\"\\u000C\""},
		{"unicode category and language text", "^\\p{L}+$", "", "\"你好\"@zh", ""},
		{"language tag excluded", "zh$", "", "\"你好\"@zh", "\"你好\"@zh"},
		{"full IRI", "^urn:uuid:", "", "data:Bob", ""},
		{"numeric RDF text", "^2\\.0$", "", "\"2.0\"^^xsd:double", ""},
		{"empty pattern", "", "", "\"\"", ""},
		{"blank with empty pattern", "", "", "[ :name \"child\" ]", "_:head"},
		{"collection with empty pattern", "", "", "(1 2)", "_:head"},
		{"absent value", "^EQ$", "", "", ""},
	} {
		t.Run(sample.name, func(t *testing.T) {
			body := ""
			if sample.value != "" {
				body = ":Alice :name " + sample.value + " ."
			}
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, body)
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+
				":NameShape sh:pattern "+strconv.Quote(sample.pattern)+" ; sh:flags "+strconv.Quote(sample.flags)+" .")
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			if sample.failure == "" {
				assertNativeReport(t, result)
			} else {
				assertNativeReport(t, result, nativeExpectedRow{
					focus: "data:Alice", source: "shapes:NameShape", value: sample.failure,
					component: "PatternConstraintComponent",
				})
			}
		})
	}
}

func TestNativeSHACLPatternShapeErrors(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, "")
	for _, declaration := range []string{
		"sh:pattern 2",
		"sh:pattern \"a\"@en",
		"sh:pattern \"a\", \"b\"",
		"sh:pattern \"a\" ; sh:flags \"i\", \"m\"",
		"sh:pattern \"a\" ; sh:flags 2",
		"sh:pattern \"a\" ; sh:flags \"g\"",
		"sh:pattern \"[abc\"",
		"sh:pattern \"a{two}\"",
		"sh:pattern \"( ?i)abc\" ; sh:flags \"x\"",
	} {
		t.Run(declaration, func(t *testing.T) {
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+
				":NameShape "+declaration+" ; sh:deactivated true .")
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.ErrorIs(t, err, ErrInvalidSHACLShape)
			require.Nil(t, result)
		})
	}
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+
		":NameShape sh:pattern \"[a-z-[aeiou]]\" .")
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.ErrorIs(t, err, ErrUnsupportedSHACL)
	require.Nil(t, result)
}

func TestNativeSHACLPatternAndLength(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ":Alice :name \"A\" .")
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+
		":NameShape sh:pattern \"^EQ$\" ; sh:minLength 2 .")
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result,
		nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", value: "\"A\"", component: "PatternConstraintComponent"},
		nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", value: "\"A\"", component: "MinLengthConstraintComponent"})
}
