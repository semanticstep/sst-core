// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"context"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/stretchr/testify/require"
)

func TestNativeSHACLLessThanOrEqualsOfficial(t *testing.T) {
	assertNativeOfficialReports(t, "property/lessThanOrEquals-001")
}

func TestNativeSHACLLessThanOrEqualsPairs(t *testing.T) {
	for _, sample := range []struct {
		name, data, additional string
		rows                   []nativeExpectedRow
	}{
		{name: "below and equal", data: ":Alice :name 1, 2 ; :other 2.0, 3 ."},
		{name: "above twice", data: ":Alice :name 3 ; :other 1, 2, 3 .", rows: []nativeExpectedRow{{value: "3"}, {value: "3"}}},
		{name: "number and string are incomparable", data: ":Alice :name 2 ; :other \"2\" .", rows: []nativeExpectedRow{{value: "2"}}},
		{name: "NaN is incomparable", data: ":Alice :name 2 ; :other \"NaN\"^^xsd:double .", rows: []nativeExpectedRow{{value: "2"}}},
		{name: "equal Boolean", data: ":Alice :name true ; :other true ."},
		{name: "equal string", data: ":Alice :name \"A\" ; :other \"A\" ."},
		{name: "same instant in two timezones", data: ":Alice :name \"2026-11-19T08:00:00+08:00\"^^xsd:dateTime ; :other \"2026-11-19T00:00:00Z\"^^xsd:dateTime ."},
		{name: "empty left", data: ":Alice :other 3 ."},
		{name: "empty right", data: ":Alice :name 3 ."},
		{
			name: "strict and inclusive generate independent results",
			data: ":Alice :name 2, 3 ; :other 2.0 .", additional: " ; sh:lessThan data:other",
			rows: []nativeExpectedRow{
				{value: "2", component: "LessThanConstraintComponent"},
				{value: "3", component: "LessThanConstraintComponent"},
				{value: "3"},
			},
		},
	} {
		t.Run(sample.name, func(t *testing.T) {
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, sample.data)
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase,
				nativeCardinalityShapes+":NameShape sh:lessThanOrEquals data:other"+sample.additional+" .")
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			for i := range sample.rows {
				sample.rows[i].focus = "data:Alice"
				sample.rows[i].source = "shapes:NameShape"
				if sample.rows[i].component == "" {
					sample.rows[i].component = "LessThanOrEqualsConstraintComponent"
				}
			}
			assertNativeReport(t, result, sample.rows...)
		})
	}
}

func TestNativeSHACLLessThanOrEqualsInvalidShape(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, "")
	for _, declaration := range []string{
		":PersonShape sh:lessThanOrEquals data:other .",
		":NameShape sh:lessThanOrEquals 7 ; sh:deactivated true .",
	} {
		t.Run(declaration, func(t *testing.T) {
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+declaration)
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.ErrorIs(t, err, ErrInvalidSHACLShape)
			require.Nil(t, result)
		})
	}
}
