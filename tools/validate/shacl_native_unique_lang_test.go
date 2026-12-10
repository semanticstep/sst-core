// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"context"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/stretchr/testify/require"
)

func TestNativeSHACLUniqueLangOfficial(t *testing.T) {
	// The original 002 inputs have fragmentless subject IRIs and require
	// preserving the lexical distinction between true and "1"^^xsd:boolean.
	// See testdata/w3c/adapter-limitations.json for the import limitation.
	assertNativeOfficialReports(t, "property/uniqueLang-001")
}

func TestNativeSHACLUniqueLang(t *testing.T) {
	for _, sample := range []struct {
		name, values, constraints string
		duplicateTags             int
	}{
		{"case-insensitive complete tags", "\"Bolt\"@en-GB, \"Screw\"@EN-gb", "", 1},
		{"regional and primary tags differ", "\"Bolt\"@en, \"Bolt\"@en-GB, \"Bolt\"@en-US", "", 0},
		{"untagged terms and Collection heads", "\"Bolt\", \"Screw\", 1, data:Bob, (\"A\"@en \"B\"@en)", "", 0},
		{"one row per duplicate tag", "\"A\"@en, \"B\"@en, \"C\"@en, \"D\"@fr, \"E\"@fr", "", 2},
		{"count threshold does not end the check", "\"A\"@en, \"B\"@en", " ; sh:minCount 1", 1},
		{"deactivated", "\"A\"@en, \"B\"@en", " ; sh:deactivated true", 0},
	} {
		t.Run(sample.name, func(t *testing.T) {
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ":Alice :name "+sample.values+" .")
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+
				":NameShape sh:uniqueLang true"+sample.constraints+" .")
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			rows := make([]nativeExpectedRow, sample.duplicateTags)
			for i := range rows {
				rows[i] = nativeExpectedRow{
					focus: "data:Alice", source: "shapes:NameShape",
					component: "UniqueLangConstraintComponent",
				}
			}
			assertNativeReport(t, result, rows...)
		})
	}
}

func TestNativeSHACLUniqueLangPathValueIdentity(t *testing.T) {
	for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
		shapes := readNativeTestGraph(t, mode, shapeBase, `
:NameShape sh:targetNode data:Alice ; sh:path (data:knows data:name) ; sh:uniqueLang true .`)
		data := readNativeTestGraph(t, mode, dataBase, `
:Alice :knows :Bob, :Carol .
:Bob :name "Hello"@en .
:Carol :name "Hello"@EN .`)
		result, err := ValidateSHACLNative(context.Background(), data, shapes)
		require.NoError(t, err)
		assertNativeReport(t, result)
	}
}

func TestNativeSHACLUniqueLangShapeParameters(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ":Alice :name \"A\"@en, \"B\"@en .")
	for _, declaration := range []string{
		":NameShape sh:uniqueLang \"true\" .",
		":NameShape sh:uniqueLang 1 .",
		":NameShape sh:uniqueLang true, false ; sh:deactivated true .",
		":PersonShape sh:uniqueLang false .",
	} {
		t.Run(declaration, func(t *testing.T) {
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+declaration)
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.ErrorIs(t, err, ErrInvalidSHACLShape)
			require.Nil(t, result)
		})
	}
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+
		":NameShape sh:uniqueLang false .")
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result)
}
