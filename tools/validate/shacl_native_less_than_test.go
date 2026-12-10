// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"context"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/stretchr/testify/require"
)

func TestNativeSHACLLessThanOfficial(t *testing.T) {
	assertNativeOfficialReports(t, "property/lessThan-001", "property/lessThan-002")
}

func TestNativeSHACLLessThanPairs(t *testing.T) {
	for _, sample := range []struct {
		name, body, predicates string
		violations             []string
	}{
		{"every pair passes", ":Alice :name 1, 2 ; :other 3, 4 .", "data:other", nil},
		{"equality after numeric promotion", ":Alice :name 2 ; :other 2.0 .", "data:other", []string{"2"}},
		{"one violation for each failed pair", ":Alice :name 1, 3 ; :other 2, 3, 4 .", "data:other", []string{"3", "3"}},
		{"empty left", ":Alice :other 2 .", "data:other", nil},
		{"empty right", ":Alice :name 1 .", "data:other", nil},
		{"independent predicates", ":Alice :name 2 ; :other 2 ; :third 1 .", "data:other, data:third", []string{"2", "2"}},
		{"string ordering", ":Alice :name \"a\", \"z\" ; :other \"m\" .", "data:other", []string{"\"z\""}},
		{"exact large integer", ":Alice :name 9007199254740992 ; :other 9007199254740993 .", "data:other", nil},
		{"NaN and IRI cannot be ordered", ":Alice :name 1 ; :other \"NaN\"^^xsd:double, data:Bob .", "data:other", []string{"1", "1"}},
		{"list heads are unordered", ":Alice :name (1 2) ; :other 3, 4 .", "data:other", []string{"_:head", "_:head"}},
	} {
		t.Run(sample.name, func(t *testing.T) {
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, sample.body)
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase,
				nativeCardinalityShapes+":NameShape sh:lessThan "+sample.predicates+" .")
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			var rows []nativeExpectedRow
			for _, value := range sample.violations {
				rows = append(rows, nativeExpectedRow{
					focus: "data:Alice", source: "shapes:NameShape", value: value, component: "LessThanConstraintComponent",
				})
			}
			assertNativeReport(t, result, rows...)
		})
	}
}

func TestNativeSHACLLessThanPathAndCounts(t *testing.T) {
	for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
		data := readNativeTestGraph(t, mode, dataBase, `
:Alice :knows :Bob, :Carol ; :other 2 .
:Bob :name 1, 3 ; :other 4 .
:Carol :name 3 .`)
		shapes := readNativeTestGraph(t, mode, shapeBase, `
:NameShape sh:targetNode data:Alice ; sh:path (data:knows data:name) ;
    sh:minCount 1 ; sh:lessThan data:other .`)
		result, err := ValidateSHACLNative(context.Background(), data, shapes)
		require.NoError(t, err)
		assertNativeReport(t, result, nativeExpectedRow{
			focus: "data:Alice", source: "shapes:NameShape", path: "(data:knows data:name)",
			value: "3", component: "LessThanConstraintComponent",
		})
	}
}

func TestNativeSHACLLessThanInvalidShape(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, "")
	for _, declaration := range []string{
		":PersonShape sh:lessThan data:other .",
		":NameShape sh:lessThan 7 .",
		":NameShape sh:lessThan [ rdfs:label \"other\" ] .",
		":NameShape sh:lessThan (data:other) ; sh:deactivated true .",
	} {
		t.Run(declaration, func(t *testing.T) {
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+declaration)
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.ErrorIs(t, err, ErrInvalidSHACLShape)
			require.Nil(t, result)
		})
	}
}
