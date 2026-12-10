// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"context"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/stretchr/testify/require"
)

func TestNativeSHACLHasValueOfficial(t *testing.T) {
	assertNativeOfficialReports(t, "node/hasValue-001", "property/hasValue-001")
}

func TestNativeSHACLHasValueSets(t *testing.T) {
	for _, sample := range []struct {
		name, data, required string
		missing              int
	}{
		{"no values", "", "\"A\"", 1},
		{"contains all required values", ":Alice :name \"B\", \"A\", \"C\" .", "\"A\", \"B\"", 0},
		{"reports each missing value", ":Alice :name \"A\" .", "\"A\", \"B\", \"C\"", 2},
		{"IRI", ":Alice :name :Bob .", "data:Bob", 0},
		{"empty list IRI", ":Alice :name () .", "rdf:nil", 0},
		{"numeric equality is not Term identity", ":Alice :name 2.0 .", "2", 1},
		{"language tag case is ignored", ":Alice :name \"A\"@en .", "\"A\"@EN", 0},
		{"distinct language tags", ":Alice :name \"A\"@fr .", "\"A\"@en", 1},
		{"independent Collection heads", ":Alice :name (1 2) .", "(1 2)", 1},
		{"deactivated Shape", "", "\"A\" ; sh:deactivated true", 0},
	} {
		t.Run(sample.name, func(t *testing.T) {
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, sample.data)
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase,
				nativeCardinalityShapes+":NameShape sh:hasValue "+sample.required+" .")
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			rows := make([]nativeExpectedRow, sample.missing)
			for i := range rows {
				rows[i] = nativeExpectedRow{
					focus: "data:Alice", source: "shapes:NameShape", component: "HasValueConstraintComponent",
				}
			}
			assertNativeReport(t, result, rows...)
		})
	}
}

func TestNativeSHACLHasValueOnCompoundPathWithCounts(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, `
:Alice :knows :Bob, :Carol .
:Bob :name "A" .
:Carol :name "A", "B" .`)
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, `
:NameShape sh:targetNode data:Alice ; sh:path (data:knows data:name) ;
    sh:minCount 1 ; sh:maxCount 2 ; sh:hasValue "B", "C" .`)
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result, nativeExpectedRow{
		focus: "data:Alice", source: "shapes:NameShape", path: "(data:knows data:name)",
		component: "HasValueConstraintComponent",
	})
}

func TestNativeSHACLHasValueWithSharedCollectionOccurrence(t *testing.T) {
	graph := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, `
:Shape sh:targetNode :Shape ; sh:path sh:hasValue ; sh:hasValue (1 2) .`)
	result, err := ValidateSHACLNative(context.Background(), graph, graph)
	require.NoError(t, err)
	assertNativeReport(t, result)
}
