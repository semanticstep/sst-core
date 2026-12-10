// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"context"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/stretchr/testify/require"
)

func TestNativeSHACLNotOfficial(t *testing.T) {
	assertNativeOfficialReports(t, "node/not-001", "node/not-002", "property/not-001")
}

func TestNativeSHACLNotReferences(t *testing.T) {
	for _, sample := range []struct {
		name, data, shapes string
		violations         []string
	}{
		{
			name: "referenced PropertyShape",
			data: ":Alice :name :Bob, :Carol . :Bob :status \"blocked\" .",
			shapes: ":NameShape sh:not :Blocked .\n" +
				":Blocked a sh:PropertyShape ; sh:path data:status ; sh:hasValue \"blocked\" .",
			violations: []string{"data:Bob"},
		},
		{
			name:       "separate prohibited Shapes",
			data:       ":Alice :name 7, \"OK\" .",
			shapes:     ":NameShape sh:not [ sh:datatype xsd:integer ], [ sh:hasValue 7 ] .",
			violations: []string{"7", "7"},
		},
		{
			name: "empty and deactivated referenced Shapes conform",
			data: ":Alice :name 7 .",
			shapes: ":NameShape sh:not :Empty, :Inactive .\n" +
				":Inactive sh:deactivated true ; sh:datatype xsd:string .",
			violations: []string{"7", "7"},
		},
		{
			name:       "double negation",
			data:       ":Alice :name \"allowed\", 7 .",
			shapes:     ":NameShape sh:not [ sh:not [ sh:datatype xsd:string ] ] .",
			violations: []string{"7"},
		},
		{name: "missing value", shapes: ":NameShape sh:not :Empty ."},
	} {
		t.Run(sample.name, func(t *testing.T) {
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, sample.data)
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+sample.shapes)
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			rows := make([]nativeExpectedRow, 0, len(sample.violations))
			for _, value := range sample.violations {
				rows = append(rows, nativeExpectedRow{
					focus: "data:Alice", source: "shapes:NameShape", value: value, component: "NotConstraintComponent",
				})
			}
			assertNativeReport(t, result, rows...)
		})
	}
}

func TestNativeSHACLNotDoesNotInvertEvaluationErrors(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ":Alice :name 7 .")
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+`
:NameShape sh:not :Recursive .
:Recursive sh:datatype xsd:string ; sh:node :Other .
:Other sh:not :Recursive .
`)
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.ErrorIs(t, err, ErrUnsupportedSHACL)
	require.ErrorContains(t, err, "recursive Shape evaluation")
	require.Nil(t, result)
}

func TestNativeSHACLNotInvalidReference(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, "")
	for _, statement := range []string{":Shape sh:not \"bad\" .", ":Shape sh:not (data:Bob) ."} {
		t.Run(statement, func(t *testing.T) {
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, statement)
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.ErrorIs(t, err, ErrInvalidSHACLShape)
			require.Nil(t, result)
		})
	}
}
