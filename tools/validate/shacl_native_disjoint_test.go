// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"context"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/stretchr/testify/require"
)

func TestNativeSHACLDisjointOfficial(t *testing.T) {
	assertNativeOfficialReports(t, "node/disjoint-001", "property/disjoint-001")
}

func TestNativeSHACLDisjointSets(t *testing.T) {
	for _, sample := range []struct {
		name, data, constraint string
		overlap                []string
	}{
		{"no overlap", ":Alice :name \"A\" ; :other \"B\" .", "sh:disjoint data:other", nil},
		{"empty left", ":Alice :other \"A\" .", "sh:disjoint data:other", nil},
		{"empty right", ":Alice :name \"A\" .", "sh:disjoint data:other", nil},
		{"two overlaps", ":Alice :name \"A\", \"B\", \"D\" ; :other \"B\", \"A\", \"C\" .", "sh:disjoint data:other", []string{"\"A\"", "\"B\""}},
		{"different RDF datatypes and tags", ":Alice :name 1, \"A\"@en ; :other 1.0, \"A\"@fr .", "sh:disjoint data:other", nil},
		{"same tag ignoring case", ":Alice :name \"A\"@en ; :other \"A\"@EN .", "sh:disjoint data:other", []string{"\"A\"@en"}},
		{"shared Blank Node", ":Alice :name _:value ; :other _:value .", "sh:disjoint data:other", []string{"_:value"}},
		{"distinct list heads", ":Alice :name (1 2) ; :other (1 2) .", "sh:disjoint data:other", nil},
		{"same Collection occurrence", ":Alice :name (1 2) .", "sh:disjoint data:name", []string{"_:value"}},
		{"independent predicates", ":Alice :name \"A\" ; :other \"A\" ; :third \"A\" .", "sh:disjoint data:other, data:third", []string{"\"A\"", "\"A\""}},
		{"deactivated", ":Alice :name \"A\" ; :other \"A\" .", "sh:disjoint data:other ; sh:deactivated true", nil},
	} {
		t.Run(sample.name, func(t *testing.T) {
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, sample.data)
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase,
				nativeCardinalityShapes+":NameShape "+sample.constraint+" .")
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			rows := make([]nativeExpectedRow, 0, len(sample.overlap))
			for _, value := range sample.overlap {
				rows = append(rows, nativeExpectedRow{
					focus: "data:Alice", source: "shapes:NameShape", value: value, component: "DisjointConstraintComponent",
				})
			}
			assertNativeReport(t, result, rows...)
		})
	}
}

func TestNativeSHACLDisjointWithEqualsAndCompoundPath(t *testing.T) {
	for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
		data := readNativeTestGraph(t, mode, dataBase, `
:Alice :knows :Bob, :Carol ; :other "B", "C" .
:Bob :name "A", "B" ; :other "A" .
:Carol :name "B" .`)
		shapes := readNativeTestGraph(t, mode, shapeBase, `
:NameShape sh:targetNode data:Alice ; sh:path (data:knows data:name) ;
    sh:minCount 1 ; sh:equals data:other ; sh:disjoint data:other .`)
		result, err := ValidateSHACLNative(context.Background(), data, shapes)
		require.NoError(t, err)
		row := nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", path: "_:path"}
		leftOnly, rightOnly, intersection := row, row, row
		leftOnly.pathTriples = "_:path rdf:first data:knows ; rdf:rest [ rdf:first data:name ; rdf:rest rdf:nil ] ."
		leftOnly.component, leftOnly.value = "EqualsConstraintComponent", "\"A\""
		rightOnly.component, rightOnly.value = "EqualsConstraintComponent", "\"C\""
		intersection.component, intersection.value = "DisjointConstraintComponent", "\"B\""
		assertNativeReport(t, result, leftOnly, rightOnly, intersection)
	}
}

func TestNativeSHACLDisjointInvalidParameter(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, "")
	for _, parameter := range []string{"7", "[ rdfs:label \"other\" ]", "(data:other)"} {
		t.Run(parameter, func(t *testing.T) {
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase,
				nativeCardinalityShapes+":NameShape sh:disjoint "+parameter+" ; sh:deactivated true .")
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.ErrorIs(t, err, ErrInvalidSHACLShape)
			require.Nil(t, result)
		})
	}
}
