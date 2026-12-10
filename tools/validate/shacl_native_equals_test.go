// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"context"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/stretchr/testify/require"
)

func TestNativeSHACLEqualsOfficial(t *testing.T) {
	assertNativeOfficialReports(t, "node/equals-001", "property/equals-001")
}

func TestNativeSHACLEqualsSets(t *testing.T) {
	for _, sample := range []struct {
		name, data, predicates string
		values                 []string
	}{
		{"empty sets", "", "data:other", nil},
		{"same values in different order", ":Alice :name \"A\", \"B\" ; :other \"B\", \"A\" .", "data:other", nil},
		{"same Term across case variants of tag", ":Alice :name \"A\"@en ; :other \"A\"@EN .", "data:other", nil},
		{"different RDF datatypes", ":Alice :name 1 ; :other 1.0 .", "data:other", []string{"1", "1.0"}},
		{"different language tags", ":Alice :name \"A\"@en ; :other \"A\"@fr .", "data:other", []string{"\"A\"@en", "\"A\"@fr"}},
		{"shared Blank Node", ":Alice :name _:value ; :other _:value .", "data:other", nil},
		{"independent list heads with equal members", ":Alice :name (1 2) ; :other (1 2) .", "data:other", []string{"_:left", "_:right"}},
		{"same literal Collection occurrence", ":Alice :name (1 2) .", "data:name", nil},
		{"independent comparisons", ":Alice :name \"A\" ; :other \"B\" ; :third \"C\" .", "data:other, data:third", []string{"\"A\"", "\"A\"", "\"B\"", "\"C\""}},
	} {
		t.Run(sample.name, func(t *testing.T) {
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, sample.data)
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+
				":NameShape sh:equals "+sample.predicates+" .")
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			rows := make([]nativeExpectedRow, 0, len(sample.values))
			for _, value := range sample.values {
				rows = append(rows, nativeExpectedRow{
					focus: "data:Alice", source: "shapes:NameShape", value: value, component: "EqualsConstraintComponent",
				})
			}
			assertNativeReport(t, result, rows...)
		})
	}
}

func TestNativeSHACLEqualsPathFromFocus(t *testing.T) {
	for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
		data := readNativeTestGraph(t, mode, dataBase, `
:Alice :knows :Bob, :Carol ; :other "A" .
:Bob :name "A", "B" ; :other "B" .
:Carol :name "B" .`)
		shapes := readNativeTestGraph(t, mode, shapeBase, `
:NameShape sh:targetNode data:Alice ; sh:path (data:knows data:name) ;
    sh:minCount 1 ; sh:equals data:other .`)
		result, err := ValidateSHACLNative(context.Background(), data, shapes)
		require.NoError(t, err)
		assertNativeReport(t, result, nativeExpectedRow{
			focus: "data:Alice", source: "shapes:NameShape", path: "(data:knows data:name)",
			value: "\"B\"", component: "EqualsConstraintComponent",
		})
	}
}

func TestNativeSHACLEqualsInvalidParameter(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, "")
	for _, parameter := range []string{"7", "[ rdfs:label \"other\" ]", "(data:other)"} {
		t.Run(parameter, func(t *testing.T) {
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+
				":NameShape sh:equals "+parameter+" ; sh:deactivated true .")
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.ErrorIs(t, err, ErrInvalidSHACLShape)
			require.Nil(t, result)
		})
	}
}
