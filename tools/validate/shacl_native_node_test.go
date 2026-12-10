// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"context"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/stretchr/testify/require"
)

func TestNativeSHACLNodeOfficial(t *testing.T) {
	assertNativeOfficialReports(t, "node/node-001", "property/node-001", "property/node-002")
}

func TestNativeSHACLNodeReference(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, `
:Alice :name :Bob, :Carol .
:Carol :email "carol@example.org" ; :code 7 .
`)
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+`
:NameShape sh:node :ContactShape .
:ContactShape sh:targetNode data:Carol ;
    sh:property [ sh:path data:email ; sh:minCount 1 ] ;
    sh:property [ sh:path data:code ; sh:minCount 1 ] .
`)
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	// Bob fails two inner rules, but the outer path has only one Node result.
	assertNativeReport(t, result, nativeExpectedRow{
		focus: "data:Alice", source: "shapes:NameShape", component: "NodeConstraintComponent", value: "data:Bob",
	})
}

func TestNativeSHACLNodeTransitive(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ":Alice :name 7 .")
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+`
:NameShape sh:node :Nested, :Inactive, :Empty .
:Nested sh:node [ sh:datatype xsd:string ] .
:Inactive sh:deactivated true ;
    sh:property [ sh:path data:email ; sh:minCount 1 ] .
`)
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result, nativeExpectedRow{
		focus: "data:Alice", source: "shapes:NameShape", component: "NodeConstraintComponent", value: "7",
	})
}

func TestNativeSHACLNodeRecursion(t *testing.T) {
	for _, cyclic := range []bool{false, true} {
		body := ":Alice :knows :Bob ."
		if cyclic {
			body += "\n:Bob :knows :Alice ."
		}
		data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, body)
		shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, `
:Shape sh:targetNode data:Alice ;
    sh:property [ sh:path data:knows ; sh:node :Shape ] .
`)
		result, err := ValidateSHACLNative(context.Background(), data, shapes)
		if cyclic {
			require.ErrorIs(t, err, ErrUnsupportedSHACL)
			require.ErrorContains(t, err, "recursive Shape evaluation")
			require.Nil(t, result)
		} else {
			require.NoError(t, err)
			assertNativeReport(t, result)
		}
	}
}

func TestNativeSHACLNodeInvalidReference(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, "")
	for _, statement := range []string{
		":Shape sh:node \"bad\" .",
		":Shape sh:node (data:Bob) .",
		":Shape sh:node :Property . :Property sh:path data:name .",
	} {
		t.Run(statement, func(t *testing.T) {
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, statement)
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.ErrorIs(t, err, ErrInvalidSHACLShape)
			require.Nil(t, result)
		})
	}
}
