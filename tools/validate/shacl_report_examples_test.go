// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tggo/goRDFlib/shacl"
)

func TestSHACLReportSingleFocusNode(t *testing.T) {
	shapes := readGraph(t, shapeBase, `
:Shape a sh:NodeShape .
:Shape sh:targetNode data:Root .
:Shape sh:property :LabelShape .
:LabelShape a sh:PropertyShape .
:LabelShape sh:path data:label .
:LabelShape sh:minCount 1 .
:LabelShape sh:maxCount 1 .
:LabelShape sh:datatype xsd:string .
`)
	for _, sample := range []struct {
		name, data, component string
	}{
		{"missing", `:Root a :Thing .`, "MinCountConstraintComponent"},
		{"valid", `:Root :label "Alice" .`, ""},
		{"wrong datatype", `:Root :label 42 .`, "DatatypeConstraintComponent"},
	} {
		t.Run(sample.name, func(t *testing.T) {
			data := readGraph(t, dataBase, sample.data)
			result, err := ValidateSHACL(context.Background(), data, shapes)
			require.NoError(t, err)
			count := 0
			if sample.component != "" {
				count = 1
			}
			checkResult(t, result, count)
			if count != 0 {
				row := result.Engine.Results[0]
				require.Equal(t, shacl.IRI(dataBase+"#Root"), row.FocusNode)
				require.Equal(t, shacl.IRI(dataBase+"#label"), row.ResultPath)
				require.Equal(t, shacl.IRI(shapeBase+"#LabelShape"), row.SourceShape)
				require.Equal(t, shacl.IRI(shacl.SH+sample.component), row.SourceConstraintComponent)
				if sample.name == "wrong datatype" {
					require.Equal(t, shacl.Literal("42", shacl.XSD+"integer", ""), row.Value)
				} else {
					require.True(t, row.Value.IsNone())
				}
			}
		})
	}
}

func TestSHACLReportMultipleFocusNodes(t *testing.T) {
	data := readGraph(t, dataBase, `
:Alice a :Person .
:Bob a :Person .
:Bob :label 42 .
:Carol a :Person .
:Carol :label "Carol" .
:Dave a :Person .
:Dave :label "Dave" .
:Dave :label "David" .
`)
	shapes := readGraph(t, shapeBase, `
:PersonShape a sh:NodeShape .
:PersonShape sh:targetClass data:Person .
:PersonShape sh:property :LabelShape .
:LabelShape a sh:PropertyShape .
:LabelShape sh:path data:label .
:LabelShape sh:minCount 1 .
:LabelShape sh:maxCount 1 .
:LabelShape sh:datatype xsd:string .
`)
	result, err := ValidateSHACL(context.Background(), data, shapes)
	require.NoError(t, err)
	checkResult(t, result, 3)
	got := map[string]string{}
	for _, row := range result.Engine.Results {
		require.Equal(t, shacl.IRI(dataBase+"#label"), row.ResultPath)
		require.Equal(t, shacl.IRI(shapeBase+"#LabelShape"), row.SourceShape)
		got[row.FocusNode.Value()] = row.SourceConstraintComponent.Value()
		if row.FocusNode == shacl.IRI(dataBase+"#Bob") {
			require.Equal(t, shacl.Literal("42", shacl.XSD+"integer", ""), row.Value)
		} else {
			require.True(t, row.Value.IsNone())
		}
	}
	require.Equal(t, map[string]string{
		dataBase + "#Alice": shacl.SH + "MinCountConstraintComponent",
		dataBase + "#Bob":   shacl.SH + "DatatypeConstraintComponent",
		dataBase + "#Dave":  shacl.SH + "MaxCountConstraintComponent",
	}, got)
}
