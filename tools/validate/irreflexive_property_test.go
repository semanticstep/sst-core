// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate_test

import (
	"bufio"
	"strings"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/tools/validate"
	_ "github.com/semanticstep/sst-core/vocabularies/dict"
	"github.com/stretchr/testify/require"
)

func TestIssue1083IrreflexivePropertyValidation(t *testing.T) {
	stage, err := sst.RdfRead(bufio.NewReader(strings.NewReader(`
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix rdfs: <http://www.w3.org/2000/01/rdf-schema#> .
@prefix lci: <http://ontology.semanticstep.net/lci#> .
@prefix : <urn:uuid:f79e54c6-5d99-4e2a-a508-72f02cc33e14#> .

<urn:uuid:f79e54c6-5d99-4e2a-a508-72f02cc33e14> a owl:Ontology .
:localIrreflexive a owl:ObjectProperty, owl:IrreflexiveProperty .
:localSubProperty a owl:ObjectProperty; rdfs:subPropertyOf :localIrreflexive .
:invalidDirect :localIrreflexive :invalidDirect .
:invalidSubProperty :localSubProperty :invalidSubProperty .
:invalidVocabulary lci:isDefinedBy :invalidVocabulary .
:validSubject :localIrreflexive :validObject .
`)), sst.RdfFormatTurtle, sst.StrictHandler, sst.DefaultTriplexMode)
	require.NoError(t, err)

	report, err := validate.Validate(stage, validate.KindIrreflexiveProperty)
	require.NoError(t, err)
	require.False(t, report.Passed)

	var findings []validate.Finding
	for _, graphFindings := range report.Findings {
		for _, finding := range graphFindings {
			if finding.Rule == validate.RuleIrreflexivePropertySelfReference {
				findings = append(findings, finding)
			}
		}
	}
	require.Len(t, findings, 3)
	require.ElementsMatch(t,
		[]string{":invalidDirect", ":invalidSubProperty", ":invalidVocabulary"},
		[]string{findings[0].S, findings[1].S, findings[2].S},
	)
}
