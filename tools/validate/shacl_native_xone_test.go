// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"context"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/stretchr/testify/require"
)

func TestNativeSHACLXoneOfficial(t *testing.T) {
	// The xone-duplicate fixture uses fragmentless subjects. The same list
	// semantics are covered by TestNativeSHACLXoneGroups with SST-owned IRIs.
	assertNativeOfficialReports(t, "node/xone-001")
}

func TestNativeSHACLXoneGroups(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ":Alice :name 3, 7, \"7\" .")
	for _, sample := range []struct {
		name, lists string
		failures    []string
	}{
		{"zero one and two matches", "(:Integer :Minimum)", []string{"7", "\"7\""}},
		{"duplicate matching Shape counts twice", "(:Integer :Integer)", []string{"3", "7", "\"7\""}},
		{"empty list", "()", []string{"3", "7", "\"7\""}},
		{"independent lists", "(:Integer :Minimum), (:Integer)", []string{"7", "\"7\"", "\"7\""}},
	} {
		t.Run(sample.name, func(t *testing.T) {
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+
				":NameShape sh:xone "+sample.lists+" .\n:Integer sh:datatype xsd:integer .\n:Minimum sh:minInclusive 5 .")
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			rows := make([]nativeExpectedRow, 0, len(sample.failures))
			for _, value := range sample.failures {
				rows = append(rows, nativeExpectedRow{
					focus: "data:Alice", source: "shapes:NameShape", value: value, component: "XoneConstraintComponent",
				})
			}
			assertNativeReport(t, result, rows...)
		})
	}
}

func TestNativeSHACLXoneDoesNotHideEvaluationErrors(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ":Alice :name 7 .")
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+`
:NameShape sh:xone ( :Match :Match :Cycle ) .
:Match sh:datatype xsd:integer .
:Cycle sh:xone ( :Cycle ) .
`)
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.ErrorIs(t, err, ErrUnsupportedSHACL)
	require.ErrorContains(t, err, "recursive Shape evaluation")
	require.Nil(t, result)
}

func TestNativeSHACLXoneInvalidShape(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, "")
	for _, parameter := range []string{"7", "(7)", "((:Shape))"} {
		t.Run(parameter, func(t *testing.T) {
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase,
				":Shape sh:xone "+parameter+" ; sh:deactivated true .")
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.ErrorIs(t, err, ErrInvalidSHACLShape)
			require.Nil(t, result)
		})
	}
}
