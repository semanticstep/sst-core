// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"context"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/stretchr/testify/require"
)

func TestNativeSHACLLanguageInOfficial(t *testing.T) {
	assertNativeOfficialReports(t, "node/languageIn-001", "property/languageIn-001")
}

func TestNativeSHACLLanguageIn(t *testing.T) {
	for _, sample := range []struct {
		name, ranges, value, failure string
	}{
		{"exact", `("en" "zh")`, `"Hello"@en`, ""},
		{"case and subtag", `("ZH-hant")`, `"你好"@zh-Hant-TW`, ""},
		{"primary range with region", `("EN")`, `"Colour"@en-gb`, ""},
		{"range must end at a subtag boundary", `("en")`, `"example"@eng`, `"example"@eng`},
		{"range need not be a standalone tag", `("x")`, `"example"@x-sst`, ""},
		{"specific range excludes primary alone", `("en-gb")`, `"Hello"@en`, `"Hello"@en`},
		{"wildcard accepts a tagged empty string", `("*")`, `""@fr`, ""},
		{"wildcard rejects untagged text", `("*")`, `"Hello"`, `"Hello"`},
		{"wildcard rejects nonstring literals", `("*")`, "42", "42"},
		{"wildcard rejects IRIs", `("*")`, "data:Bob", "data:Bob"},
		{"wildcard rejects Collection heads", `("*")`, `("Hello"@en)`, "_:head"},
		{"empty allowlist rejects tagged values", "()", `"Hello"@en`, `"Hello"@en`},
		{"empty allowlist does not require a value", "()", "", ""},
	} {
		t.Run(sample.name, func(t *testing.T) {
			body := ""
			if sample.value != "" {
				body = ":Alice :name " + sample.value + " ."
			}
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, body)
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase,
				nativeCardinalityShapes+":NameShape sh:languageIn "+sample.ranges+" .")
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			if sample.failure == "" {
				assertNativeReport(t, result)
			} else {
				assertNativeReport(t, result, nativeExpectedRow{
					focus: "data:Alice", source: "shapes:NameShape", value: sample.failure,
					component: "LanguageInConstraintComponent",
				})
			}
		})
	}
}

func TestNativeSHACLLanguageInShapeErrors(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, "")
	for _, ranges := range []string{
		`"en"`, `("en"), ("fr")`, `("en" 2)`, `("en"@en)`,
		`("")`, `("en-*")`, `("en_US")`, `(" en")`, `("é")`,
	} {
		t.Run(ranges, func(t *testing.T) {
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+
				":NameShape sh:languageIn "+ranges+" ; sh:deactivated true .")
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.ErrorIs(t, err, ErrInvalidSHACLShape)
			require.Nil(t, result)
		})
	}
}

func TestNativeSHACLLanguageInExplicitList(t *testing.T) {
	mode := sst.SubjectTriplexMode
	data := readNativeTestGraph(t, mode, dataBase, "")
	for _, sample := range []struct {
		name, expectedError string
		nilTail, cyclicTail bool
	}{
		{name: "well formed", nilTail: true},
		{name: "no tail", expectedError: "exactly one"},
		{name: "multiple tails", nilTail: true, cyclicTail: true, expectedError: "exactly one"},
		{name: "cycle", cyclicTail: true, expectedError: "cycle"},
	} {
		t.Run(sample.name, func(t *testing.T) {
			shapes := readNativeTestGraph(t, mode, shapeBase, "")
			shape := shapes.CreateIRINode("Shape")
			shape.AddStatement(sst.IRI(nativeSH+"targetNode"), sst.LangStringOf("Hello", "en"))
			first, last := shapes.CreateBlankNode(), shapes.CreateBlankNode()
			shape.AddStatement(sst.IRI(nativeSH+"languageIn"), first)
			first.AddStatement(sst.IRI(nativeRDFFirst), sst.String("fr"))
			first.AddStatement(sst.IRI(nativeRDFRest), last)
			last.AddStatement(sst.IRI(nativeRDFFirst), sst.String("en"))
			if sample.nilTail {
				last.AddStatement(sst.IRI(nativeRDFRest), sst.IRI(nativeRDFNil))
			}
			if sample.cyclicTail {
				last.AddStatement(sst.IRI(nativeRDFRest), first)
			}
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			if sample.expectedError == "" {
				require.NoError(t, err)
				assertNativeReport(t, result)
			} else {
				require.ErrorIs(t, err, ErrInvalidSHACLShape)
				require.ErrorContains(t, err, sample.expectedError)
				require.Nil(t, result)
			}
		})
	}
}
