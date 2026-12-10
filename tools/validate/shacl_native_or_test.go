// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"context"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/stretchr/testify/require"
)

func TestNativeSHACLOrOfficial(t *testing.T) {
	// or-datatypes-001 contains an ill-typed Boolean that SST cannot import.
	assertNativeOfficialReports(t, "node/or-001", "property/or-001", "property/datatype-003")
}

func TestNativeSHACLOrGroups(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ":Alice :name 7, 3, \"7\" .")
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+`
:NameShape sh:or ( :Integer :Minimum :Integer ), ( :Minimum [ sh:hasValue 3 ] ) .
:Integer sh:datatype xsd:integer .
:Minimum sh:minInclusive 5 .
`)
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	row := nativeExpectedRow{
		focus: "data:Alice", source: "shapes:NameShape", component: "OrConstraintComponent", value: "\"7\"",
	}
	// 7 passes with several matching members and 3 passes with only one
	// matching Shape in each list. The string fails both lists independently.
	assertNativeReport(t, result, row, row)
}

func TestNativeSHACLOrEmptyList(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ":Alice :name 7 .")
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase,
		nativeCardinalityShapes+":PersonShape sh:targetNode data:Bob . :NameShape sh:or () .")
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result, nativeExpectedRow{
		focus: "data:Alice", source: "shapes:NameShape", component: "OrConstraintComponent", value: "7",
	})
}

func TestNativeSHACLOrDoesNotHideEvaluationErrors(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ":Alice :name 7 .")
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+`
:NameShape sh:or ( [ sh:datatype xsd:integer ] :Cycle ) .
:Cycle sh:or ( :Cycle ) .
`)
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.ErrorIs(t, err, ErrUnsupportedSHACL)
	require.ErrorContains(t, err, "recursive Shape evaluation")
	require.Nil(t, result)
}

func TestNativeSHACLOrInvalidShape(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, "")
	for _, parameter := range []string{"7", "(7)", "((:Shape))"} {
		t.Run(parameter, func(t *testing.T) {
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase,
				":Shape sh:or "+parameter+" ; sh:deactivated true .")
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.ErrorIs(t, err, ErrInvalidSHACLShape)
			require.Nil(t, result)
		})
	}
}
