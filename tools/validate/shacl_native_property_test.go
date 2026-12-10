// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"context"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/stretchr/testify/require"
)

func TestNativeSHACLNestedPropertyOfficial(t *testing.T) {
	assertNativeOfficialReports(t, "property/property-001")
}

func TestNativeSHACLNestedPropertyUsesInnerFocusAndReport(t *testing.T) {
	for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
		data := readNativeTestGraph(t, mode, dataBase, `
:Alice :address :Home, :Office .
:Home :city :CityA .
:Office :city :CityB .
:CityA :code "01234" .
:CityB :code 1234 .
`)
		shapes := readNativeTestGraph(t, mode, shapeBase, `
:Supplier sh:targetNode data:Alice, data:Missing ; sh:property :Address .
:Address sh:path data:address ; sh:closed true ; sh:property :City .
:City sh:path data:city ; sh:property :Code ; sh:or ( :Code :Unrestricted ) .
:Code sh:path data:code ; sh:datatype xsd:string ; sh:severity sh:Warning ;
    sh:message "Enter a postal code as text." .
`)
		result, err := ValidateSHACLNative(context.Background(), data, shapes)
		require.NoError(t, err)
		// The City Shape probes Code through sh:or. The direct sh:property link
		// still emits its own result even though the probe cached nonconformance.
		assertNativeReport(t, result, nativeExpectedRow{
			focus: "data:CityB", path: "data:code", source: "shapes:Code", component: "DatatypeConstraintComponent",
			value: "1234", severity: "sh:Warning", messages: []string{"\"Enter a postal code as text.\""},
		})
	}
}

func TestNativeSHACLNestedPropertyRecursion(t *testing.T) {
	for _, sample := range []struct {
		name, body, inner string
		wantRecursion     bool
	}{
		{"finite chain", ":Alice :next :Bob . :Bob :next :Carol .", "sh:property :Link", false},
		{"property cycle", ":Alice :next :Bob . :Bob :next :Alice .", "sh:property :Link", true},
		{"mixed reference cycle", ":Alice :next :Bob . :Bob :next :Alice .", "sh:node :Root", true},
		{"cyclic data with a finite Shape", ":Alice :next :Bob . :Bob :next :Alice .", "sh:property [ sh:path data:next ; sh:nodeKind sh:IRI ]", false},
		{"deactivated link", ":Alice :next :Alice .", "sh:property :Link ; sh:deactivated true", false},
	} {
		t.Run(sample.name, func(t *testing.T) {
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, sample.body)
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase,
				":Root sh:targetNode data:Alice ; sh:property :Link .\n:Link sh:path data:next ; "+sample.inner+" .")
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			if sample.wantRecursion {
				require.ErrorIs(t, err, ErrUnsupportedSHACL)
				require.ErrorContains(t, err, "recursive Shape evaluation")
				require.Nil(t, result)
			} else {
				require.NoError(t, err)
				assertNativeReport(t, result)
			}
		})
	}
}
