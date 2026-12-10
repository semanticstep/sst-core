// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate_test

import (
	"bufio"
	"strings"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/tools/validate"
	_ "github.com/semanticstep/sst-core/vocabularies/dict"
	"github.com/semanticstep/sst-core/vocabularies/lci"
	"github.com/stretchr/testify/require"
)

func TestIssue1375AbstractClassCannotBeUsedAsRdfType(t *testing.T) {
	require.True(t, lci.Thing.IsAbstractClass())
	require.False(t, lci.Organization.IsAbstractClass())

	stage, err := sst.RdfRead(bufio.NewReader(strings.NewReader(`
@prefix lci: <http://ontology.semanticstep.net/lci#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix ssmeta: <http://ontology.semanticstep.net/ssmeta#> .
@prefix : <urn:uuid:27a122c4-ed93-43bc-a30a-f1259a6bcbd2#> .

<urn:uuid:27a122c4-ed93-43bc-a30a-f1259a6bcbd2> a owl:Ontology .
:invalid a lci:Thing .
:ApplicationAbstractClass a owl:Class, ssmeta:AbstractClass .
:invalidApplicationClass a :ApplicationAbstractClass .
:valid a lci:Organization .
`)), sst.RdfFormatTurtle, sst.StrictHandler, sst.DefaultTriplexMode)
	require.NoError(t, err)

	report, err := validate.Validate(stage, validate.KindRdfType)
	require.NoError(t, err)
	require.False(t, report.Passed)

	var abstractFindings []validate.Finding
	for _, findings := range report.Findings {
		for _, finding := range findings {
			if finding.Rule == validate.RuleAbstractClassUsedAsRdfType {
				abstractFindings = append(abstractFindings, finding)
			}
		}
	}
	require.Len(t, abstractFindings, 2)
	require.ElementsMatch(t, []string{":invalid", ":invalidApplicationClass"}, []string{
		abstractFindings[0].S,
		abstractFindings[1].S,
	})
	for _, finding := range abstractFindings {
		require.Equal(t, "rdf:type", finding.P)
	}
}
