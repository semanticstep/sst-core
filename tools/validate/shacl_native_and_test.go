// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"context"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/stretchr/testify/require"
)

func TestNativeSHACLAndOfficial(t *testing.T) {
	assertNativeOfficialReports(t, "node/and-001", "node/and-002", "property/and-001")
}

func TestNativeSHACLAndGroups(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ":Alice :name 3, 7, \"OK\" .")
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+`
:NameShape sh:and ( :Integer :Minimum ), ( :Integer ), () .
:Integer sh:datatype xsd:integer .
:Minimum sh:minInclusive 5 .
`)
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	base := nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", component: "AndConstraintComponent"}
	below, incompatible := base, base
	below.value = "3"
	incompatible.value = "\"OK\""
	// The first list generates one result for "OK" even though it fails both
	// members. The second list is a separate constraint and contributes another.
	assertNativeReport(t, result, below, incompatible, incompatible)
}

func TestNativeSHACLAndExplicitList(t *testing.T) {
	for _, cycle := range []bool{false, true} {
		graph := readNativeTestGraph(t, sst.SubjectTriplexMode, shapeBase, "")
		shape, member := graph.CreateIRINode("Shape"), graph.CreateIRINode("Member")
		cell := graph.CreateBlankNode()
		shape.AddStatement(sst.IRI(nativeSH+"targetNode"), sst.String("text"))
		shape.AddStatement(sst.IRI(nativeSH+"and"), cell)
		member.AddStatement(sst.IRI(nativeSH+"datatype"), sst.IRI(nativeXSD+"string"))
		cell.AddStatement(sst.IRI(nativeRDFFirst), member)
		if cycle {
			cell.AddStatement(sst.IRI(nativeRDFRest), cell)
		} else {
			cell.AddStatement(sst.IRI(nativeRDFRest), sst.IRI(nativeRDFNil))
		}
		result, err := ValidateSHACLNative(context.Background(), graph, graph)
		if cycle {
			require.ErrorIs(t, err, ErrInvalidSHACLShape)
			require.ErrorContains(t, err, "cycle")
			require.Nil(t, result)
		} else {
			require.NoError(t, err)
			assertNativeReport(t, result)
		}
	}
}

func TestNativeSHACLAndDoesNotHideEvaluationErrors(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ":Alice :name 7 .")
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+`
:NameShape sh:and ( [ sh:datatype xsd:string ] :Cycle ) .
:Cycle sh:and ( :Cycle ) .
`)
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.ErrorIs(t, err, ErrUnsupportedSHACL)
	require.ErrorContains(t, err, "recursive Shape evaluation")
	require.Nil(t, result)
}

func TestNativeSHACLAndInvalidShape(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, "")
	for _, parameter := range []string{"7", "(7)", "((:Shape))"} {
		t.Run(parameter, func(t *testing.T) {
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase,
				":Shape sh:and "+parameter+" ; sh:deactivated true .")
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.ErrorIs(t, err, ErrInvalidSHACLShape)
			require.Nil(t, result)
		})
	}
}
