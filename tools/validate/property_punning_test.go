// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate_test

import (
	"testing"

	"github.com/semanticstep/sst-core/tools/validate"
	"github.com/stretchr/testify/require"
)

func TestIssue1594CompiledPropertyPunning(t *testing.T) {
	const schema = `
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix rdfs: <http://www.w3.org/2000/01/rdf-schema#> .
@prefix sso: <http://ontology.semanticstep.net/sso#> .
@prefix qau: <http://ontology.semanticstep.net/qau#> .
@prefix : <urn:uuid:15940000-0000-0000-0000-000000000001#> .
<urn:uuid:15940000-0000-0000-0000-000000000001> a owl:Ontology .
:quantity a qau:Length .
:tolerance a sso:PlusMinusTolerance .
:accepts a owl:ObjectProperty .
:accepts rdfs:range sso:DimensionalCharacteristic .
`
	for _, tt := range []struct {
		name       string
		data       string
		mismatches int
	}{
		{"direct property subtype", `
:candidate a owl:ObjectProperty .
:candidate rdfs:subPropertyOf sso:dimensionalLocation .
:candidate sso:dimensionalCharacteristicValue :quantity .
:quantity :accepts :candidate .`, 0},
		{"compiled super-property subtype", `
:candidate a owl:ObjectProperty .
:candidate rdfs:subPropertyOf sso:directedDimensionalLocation .
:candidate sso:dimensionalCharacteristicValue :quantity .
:quantity :accepts :candidate .`, 0},
		{"transitive property subtype", `
:candidate a owl:ObjectProperty .
:candidate rdfs:subPropertyOf :intermediate .
:intermediate a owl:ObjectProperty .
:intermediate rdfs:subPropertyOf sso:dimensionalLocation .
:candidate sso:dimensionalCharacteristicValue :quantity .
:quantity :accepts :candidate .`, 0},
		{"ordinary class branch", `
:candidate a sso:DimensionalSize .
:candidate sso:dimensionalCharacteristicValue :quantity .
:quantity :accepts :candidate .`, 0},
		{"application subclass of ordinary branch", `
:LocalSize a owl:Class .
:LocalSize rdfs:subClassOf sso:DimensionalSize .
:candidate a :LocalSize .
:candidate sso:dimensionalCharacteristicValue :quantity .
:quantity :accepts :candidate .`, 0},
		{"unrelated property", `
:candidate a owl:ObjectProperty .
:candidate rdfs:subPropertyOf sso:baseDatum .
:candidate sso:dimensionalCharacteristicValue :quantity .
:quantity :accepts :candidate .`, 1},
		{"property type alone is insufficient", `
:candidate a owl:ObjectProperty .
:candidate sso:dimensionalCharacteristicValue :quantity .
:quantity :accepts :candidate .`, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			stage := readTTLStage(t, schema+tt.data+`
:tolerance sso:plusMinusToleranceDimension :candidate .`)
			t.Cleanup(stage.Close)
			report, err := validate.Validate(stage, validate.KindDomainRange)
			require.NoError(t, err)
			requirePunningMismatch(t, report, validate.RuleDomainMismatch, ":candidate", "sso:dimensionalCharacteristicValue", ":quantity", tt.mismatches)
			requirePunningMismatch(t, report, validate.RuleRangeMismatch, ":quantity", ":accepts", ":candidate", tt.mismatches)
			requirePunningMismatch(t, report, validate.RuleRangeMismatch, ":tolerance", "sso:plusMinusToleranceDimension", ":candidate", tt.mismatches)
			var findingCount int
			for _, findings := range report.Findings {
				findingCount += len(findings)
			}
			require.Equal(t, 3*tt.mismatches, findingCount, report.String())
		})
	}
}

func TestIssue1594ApplicationPropertyPunning(t *testing.T) {
	const schema = `
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix rdfs: <http://www.w3.org/2000/01/rdf-schema#> .
@prefix : <urn:uuid:15940000-0000-0000-0000-000000000002#> .
<urn:uuid:15940000-0000-0000-0000-000000000002> a owl:Ontology .
:baseProperty a owl:ObjectProperty .
:Ordinary a owl:Class .
:Select a owl:Class .
:Select owl:unionOf ( :baseProperty :Ordinary ) .
:domainCheck a owl:ObjectProperty .
:domainCheck rdfs:domain :Select .
:rangeCheck a owl:ObjectProperty .
:rangeCheck rdfs:range :Select .
:inheritedDomain a owl:ObjectProperty .
:inheritedDomain rdfs:subPropertyOf :domainCheck .
:inheritedRange a owl:ObjectProperty .
:inheritedRange rdfs:subPropertyOf :rangeCheck .
:ordinary a :Ordinary .
`
	for _, tt := range []struct {
		name       string
		data       string
		mismatches int
	}{
		{"direct subtype", `:candidate a owl:ObjectProperty .
:candidate rdfs:subPropertyOf :baseProperty .`, 0},
		{"transitive subtype", `:candidate a owl:ObjectProperty .
:candidate rdfs:subPropertyOf :intermediate .
:intermediate a owl:ObjectProperty .
:intermediate rdfs:subPropertyOf :baseProperty .`, 0},
		{"ordinary branch", `:candidate a :Ordinary .`, 0},
		{"unrelated property", `:candidate a owl:ObjectProperty .
:candidate rdfs:subPropertyOf :other .
:other a owl:ObjectProperty .`, 1},
		{"wrong inheritance direction", `:candidate a owl:ObjectProperty .
:baseProperty rdfs:subPropertyOf :candidate .`, 1},
		{"class inheritance cannot replace property inheritance", `:candidate a owl:ObjectProperty .
:candidate rdfs:subClassOf :baseProperty .`, 1},
		{"property inheritance cannot replace class typing", `:candidate a owl:ObjectProperty .
:candidate rdfs:subPropertyOf :Ordinary .`, 1},
		{"cycle without matching branch", `:candidate a owl:ObjectProperty .
:candidate rdfs:subPropertyOf :intermediate .
:intermediate a owl:ObjectProperty .
:intermediate rdfs:subPropertyOf :candidate .`, 1},
		{"cycle with matching branch", `:candidate a owl:ObjectProperty .
:candidate rdfs:subPropertyOf :intermediate .
:intermediate a owl:ObjectProperty .
:intermediate rdfs:subPropertyOf :candidate .
:intermediate rdfs:subPropertyOf :baseProperty .`, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			stage := readTTLStage(t, schema+tt.data+`
:candidate :domainCheck :ordinary .
:ordinary :rangeCheck :candidate .
:candidate :inheritedDomain :ordinary .
:ordinary :inheritedRange :candidate .`)
			t.Cleanup(stage.Close)
			report, err := validate.Validate(stage, validate.KindDomainRange)
			require.NoError(t, err)
			requirePunningMismatch(t, report, validate.RuleDomainMismatch, ":candidate", ":domainCheck", ":ordinary", tt.mismatches)
			requirePunningMismatch(t, report, validate.RuleRangeMismatch, ":ordinary", ":rangeCheck", ":candidate", tt.mismatches)
			requirePunningMismatch(t, report, validate.RuleDomainMismatch, ":candidate", ":inheritedDomain", ":ordinary", tt.mismatches)
			requirePunningMismatch(t, report, validate.RuleRangeMismatch, ":ordinary", ":inheritedRange", ":candidate", tt.mismatches)
		})
	}
}

// requirePunningMismatch checks both the finding count and the reported Triple.
func requirePunningMismatch(t *testing.T, report *validate.ValidateReport, rule validate.Rule, s, p, o string, count int) {
	t.Helper()
	var findings []validate.Finding
	for _, rows := range report.Findings {
		for _, row := range rows {
			if row.P == p && row.Rule == rule {
				require.Equal(t, s, row.S)
				require.Equal(t, o, row.O)
				findings = append(findings, row)
			}
		}
	}
	require.Len(t, findings, count, report.String())
}

func TestIssue1594PropertyPunningInReferenceStage(t *testing.T) {
	const schema = `
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix rdfs: <http://www.w3.org/2000/01/rdf-schema#> .
@prefix : <urn:uuid:15940000-0000-0000-0000-000000000003#> .
<urn:uuid:15940000-0000-0000-0000-000000000003> a owl:Ontology .
:base a owl:ObjectProperty .
:intermediate a owl:ObjectProperty .
:intermediate rdfs:subPropertyOf :base .
:Ordinary a owl:Class .
:Select a owl:Class .
:Select owl:unionOf ( :base :Ordinary ) .
:domainCheck a owl:ObjectProperty .
:domainCheck rdfs:domain :Select .
:rangeCheck a owl:ObjectProperty .
:rangeCheck rdfs:range :Select .
`
	const prefixes = `
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix rdfs: <http://www.w3.org/2000/01/rdf-schema#> .
@prefix ref: <urn:uuid:15940000-0000-0000-0000-000000000003#> .
@prefix : <urn:uuid:15940000-0000-0000-0000-000000000004#> .
<urn:uuid:15940000-0000-0000-0000-000000000004> a owl:Ontology .
:candidate a owl:ObjectProperty .
:ordinary a ref:Ordinary .
:candidate ref:domainCheck :ordinary .
:ordinary ref:rangeCheck :candidate .
`
	for _, tt := range []struct {
		name       string
		data       string
		mismatches int
	}{
		{"subtype in reference schema", `:candidate rdfs:subPropertyOf ref:intermediate .`, 0},
		{"unrelated property", `:candidate rdfs:subPropertyOf ref:rangeCheck .`, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			reference := readTTLStage(t, schema)
			t.Cleanup(reference.Close)
			stage := readTTLStage(t, prefixes+tt.data)
			t.Cleanup(stage.Close)
			report, err := validate.ValidateAll(stage, reference)
			require.NoError(t, err)
			requirePunningMismatch(t, report, validate.RuleDomainMismatch, ":candidate", "<urn:uuid:15940000-0000-0000-0000-000000000003#domainCheck>", ":ordinary", tt.mismatches)
			requirePunningMismatch(t, report, validate.RuleRangeMismatch, ":ordinary", "<urn:uuid:15940000-0000-0000-0000-000000000003#rangeCheck>", ":candidate", tt.mismatches)
		})
	}
}
