// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"context"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/stretchr/testify/require"
)

func TestNativeSHACLInOfficial(t *testing.T) {
	assertNativeOfficialReports(t, "node/in-001", "property/in-001",
		"targets/multipleTargets-001", "targets/targetClassImplicit-001")
}

func TestNativeSHACLInMembership(t *testing.T) {
	for _, sample := range []struct {
		name, data, allowed string
		failures            []string
	}{
		{"all values allowed", ":Alice :name \"B\", \"A\" .", "(\"A\" \"B\")", nil},
		{"mixed list and duplicate entries", ":Alice :name :Bob, \"C\", \"D\" .", "(data:Bob \"A\" \"A\")", []string{"\"C\"", "\"D\""}},
		{"numeric equality does not match", ":Alice :name 2 .", "(2.0)", []string{"2"}},
		{"language tags are case insensitive", ":Alice :name \"A\"@en .", "(\"A\"@EN)", nil},
		{"language tag is part of identity", ":Alice :name \"A\"@fr .", "(\"A\"@en)", []string{"\"A\"@fr"}},
		{"empty list with no data values", "", "()", nil},
		{"empty list rejects a present value", ":Alice :name \"A\" .", "()", []string{"\"A\""}},
		{"rdf nil can itself be a member", ":Alice :name () .", "(rdf:nil)", nil},
		{"distinct list heads with the same members", ":Alice :name (1 2) .", "((1 2))", []string{"_:value"}},
		{"deactivated Shape", ":Alice :name \"B\" .", "(\"A\") ; sh:deactivated true", nil},
	} {
		t.Run(sample.name, func(t *testing.T) {
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, sample.data)
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase,
				nativeCardinalityShapes+":NameShape sh:in "+sample.allowed+" .")
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			rows := make([]nativeExpectedRow, 0, len(sample.failures))
			for _, value := range sample.failures {
				rows = append(rows, nativeExpectedRow{
					focus: "data:Alice", source: "shapes:NameShape", value: value, component: "InConstraintComponent",
				})
			}
			assertNativeReport(t, result, rows...)
		})
	}
}

func TestNativeSHACLInExplicitList(t *testing.T) {
	for _, cyclic := range []bool{false, true} {
		graph := readNativeTestGraph(t, sst.SubjectTriplexMode, shapeBase, "")
		shape := graph.CreateIRINode("Shape")
		shape.AddStatement(sst.IRI(nativeSH+"targetNode"), shape)
		shape.AddStatement(sst.IRI(nativeSH+"path"), sst.IRI(shapeBase+"#value"))
		cell, shared := graph.CreateBlankNode(), graph.CreateBlankNode()
		shape.AddStatement(sst.IRI(nativeSH+"in"), cell)
		shape.AddStatement(sst.IRI(shapeBase+"#value"), shared)
		cell.AddStatement(sst.IRI(nativeRDFFirst), shared)
		var tail sst.Term = sst.IRI(nativeRDFNil)
		if cyclic {
			tail = cell
		}
		cell.AddStatement(sst.IRI(nativeRDFRest), tail)
		result, err := ValidateSHACLNative(context.Background(), graph, graph)
		if cyclic {
			require.ErrorIs(t, err, ErrInvalidSHACLShape)
			require.ErrorContains(t, err, "cycle")
			require.Nil(t, result)
		} else {
			require.NoError(t, err)
			assertNativeReport(t, result)
		}
	}
}

func TestNativeSHACLInInvalidShape(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, "")
	for _, declaration := range []string{"\"A\"", "data:Bob", "(\"A\"), (\"B\")"} {
		t.Run(declaration, func(t *testing.T) {
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+
				":NameShape sh:in "+declaration+" ; sh:deactivated true .")
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.ErrorIs(t, err, ErrInvalidSHACLShape)
			require.Nil(t, result)
		})
	}
}
