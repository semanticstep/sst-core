// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate_test

import (
	"testing"

	"github.com/semanticstep/sst-core/tools/validate"
	"github.com/stretchr/testify/require"
)

func TestIssue1596CollectionUnionRange(t *testing.T) {
	const prefixes = `
@prefix rdf: <http://www.w3.org/1999/02/22-rdf-syntax-ns#> .
@prefix rdfs: <http://www.w3.org/2000/01/rdf-schema#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix ssmeta: <http://ontology.semanticstep.net/ssmeta#> .
@prefix sso: <http://ontology.semanticstep.net/sso#> .
@prefix xsd: <http://www.w3.org/2001/XMLSchema#> .
@prefix : <urn:uuid:15960000-0000-0000-0000-000000000001#> .
<urn:uuid:15960000-0000-0000-0000-000000000001> a owl:Ontology .
`
	const applicationSchema = `
:Datum a owl:Class .
:Element a owl:Class .
:Elements a rdfs:Class .
:Elements rdfs:subClassOf rdf:List .
:Elements ssmeta:ofType :Element .
:Select a owl:Class .
:Select owl:unionOf ( :Elements :Datum ) .
:property a owl:ObjectProperty .
:property rdfs:range :Select .
:element a :Element .
:datum a :Datum .
:wrong a :Other .
`
	const literalSchema = `
:Datum a owl:Class .
:Elements a rdfs:Class .
:Elements rdfs:subClassOf rdf:List .
:Elements ssmeta:ofType xsd:integer .
:Select a owl:Class .
:Select owl:unionOf ( :Elements :Datum ) .
:property a owl:ObjectProperty .
:property rdfs:range :Select .
`
	const multipleLists = `
:Datum a owl:Class .
:Element a owl:Class .
:Other a owl:Class .
:Elements a rdfs:Class .
:Elements rdfs:subClassOf rdf:List .
:Elements ssmeta:ofType :Element .
:OtherElements a rdfs:Class .
:OtherElements rdfs:subClassOf rdf:List .
:OtherElements ssmeta:ofType :Other .
:Select a owl:Class .
:Select owl:unionOf ( :Elements :OtherElements :Datum ) .
:property a owl:ObjectProperty .
:property rdfs:range :Select .
:element a :Element .
:wrong a :Other .
`
	const nestedLists = `
:Datum a owl:Class .
:Element a owl:Class .
:Elements a rdfs:Class .
:Elements rdfs:subClassOf rdf:List .
:Elements ssmeta:ofType :Element .
:NestedElements a rdfs:Class .
:NestedElements rdfs:subClassOf rdf:List .
:NestedElements ssmeta:ofType :Elements .
:Select a owl:Class .
:Select owl:unionOf ( :NestedElements :Datum ) .
:property a owl:ObjectProperty .
:property rdfs:range :Select .
:element a :Element .
:wrong a :Other .
`
	const inheritedList = `
:Datum a owl:Class .
:Element a owl:Class .
:Elements a rdfs:Class .
:Elements rdfs:subClassOf rdf:List .
:Elements ssmeta:ofType :Element .
:DerivedElements a rdfs:Class .
:DerivedElements rdfs:subClassOf :Elements .
:Select a owl:Class .
:Select owl:unionOf ( :DerivedElements :Datum ) .
:property a owl:ObjectProperty .
:property rdfs:range :Select .
:wrong a :Other .
`
	const inheritedCompiledList = `
:Datum a owl:Class .
:DerivedElements a rdfs:Class .
:DerivedElements rdfs:subClassOf sso:ListOfDatumReferenceElements .
:Select a owl:Class .
:Select owl:unionOf ( :DerivedElements :Datum ) .
:property a owl:ObjectProperty .
:property rdfs:range :Select .
:compiledElement a sso:DatumReferenceElement .
`
	const cyclicUnion = `
:Datum a owl:Class .
:Element a owl:Class .
:Elements a rdfs:Class .
:Elements rdfs:subClassOf rdf:List .
:Elements ssmeta:ofType :Element .
:Select a owl:Class .
:Select owl:unionOf ( :Select :Elements :Datum ) .
:property a owl:ObjectProperty .
:property rdfs:range :Select .
:element a :Element .
:wrong a :Other .
`
	tests := []struct {
		name       string
		body       string
		predicate  string
		mismatches int
	}{
		{"compiled accepts list branch", `:ref a sso:DatumReferenceCompartment .
:ref sso:baseDatum ( :element ) .
:element a sso:DatumReferenceElement .`, "sso:baseDatum", 0},
		{"compiled accepts ordinary branch", `:ref a sso:DatumReferenceCompartment .
:ref sso:baseDatum :datum .
:datum a sso:Datum .`, "sso:baseDatum", 0},
		{"compiled rejects wrong member", `:ref a sso:DatumReferenceCompartment .
:ref sso:baseDatum ( :wrong ) .
:wrong a sso:Datum .`, "sso:baseDatum", 1},
		{"compiled rejects literal member", `:ref a sso:DatumReferenceCompartment .
:ref sso:baseDatum ( "wrong" ) .`, "sso:baseDatum", 1},
		{"late binding accepts list branch", applicationSchema + `:subject :property ( :element ) .`, ":property", 0},
		{"late binding accepts ordinary branch", applicationSchema + `:subject :property :datum .`, ":property", 0},
		{"late binding rejects wrong member", applicationSchema + `:subject :property ( :wrong ) .`, ":property", 1},
		{"late binding rejects literal member", applicationSchema + `:subject :property ( "wrong" ) .`, ":property", 1},
		{"late binding rejects ordinary branch as list member", applicationSchema + `:subject :property ( :datum ) .`, ":property", 1},
		{"late binding rejects wrong ordinary object", applicationSchema + `:subject :property :wrong .`, ":property", 1},
		{"literal list alternative accepts LiteralCollection", literalSchema + `:subject :property ( 1 2 ) .`, ":property", 0},
		{"literal list alternative rejects wrong datatype", literalSchema + `:subject :property ( true false ) .`, ":property", 1},
		{"literal list alternative accepts mixed numeric types", literalSchema + `:subject :property ( 1 "2"^^xsd:int ) .`, ":property", 0},
		{"literal list alternative rejects one wrong member", literalSchema + `:subject :property ( 1 true ) .`, ":property", 1},
		{"second list alternative accepts all members", multipleLists + `:subject :property ( :wrong :wrong ) .`, ":property", 0},
		{"list alternatives cannot be mixed per member", multipleLists + `:subject :property ( :element :wrong ) .`, ":property", 1},
		{"nested collection matches nested list class", nestedLists + `:subject :property ( ( :element ) ) .`, ":property", 0},
		{"nested collection rejects wrong inner member", nestedLists + `:subject :property ( ( :wrong ) ) .`, ":property", 1},
		{"flat list rejects nested collection", applicationSchema + `:subject :property ( ( :element ) ) .`, ":property", 1},
		{"list subclass inherits ofType", inheritedList + `:subject :property ( :wrong ) .`, ":property", 1},
		{"list subclass inherits compiled member class", inheritedCompiledList + `:subject :property ( :compiledElement ) .`, ":property", 0},
		{"cyclic union still accepts valid list alternative", cyclicUnion + `:subject :property ( :element ) .`, ":property", 0},
		{"cyclic union terminates on wrong member", cyclicUnion + `:subject :property ( :wrong ) .`, ":property", 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stage := readTTLStage(t, prefixes+tt.body)
			t.Cleanup(stage.Close)
			report, err := validate.Validate(stage, validate.KindDomainRange)
			require.NoError(t, err)
			var findings []validate.Finding
			for _, rows := range report.Findings {
				for _, row := range rows {
					if row.P == tt.predicate && row.Rule == validate.RuleRangeMismatch {
						findings = append(findings, row)
					}
				}
			}
			require.Len(t, findings, tt.mismatches, report.String())
		})
	}
	for _, tt := range []struct {
		name       string
		body       string
		mismatches int
	}{
		{"domain accepts list class branch", `:list a :Elements .
:list :property :datum .`, 0},
		{"domain accepts ordinary branch", `:datum :property :datum .`, 0},
		{"domain rejects wrong class", `:wrong :property :datum .`, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			stage := readTTLStage(t, prefixes+applicationSchema+`:property rdfs:domain :Select .`+tt.body)
			t.Cleanup(stage.Close)
			report, err := validate.Validate(stage, validate.KindDomainRange)
			require.NoError(t, err)
			require.Equal(t, tt.mismatches, findingCount(report, validate.RuleDomainMismatch), report.String())
		})
	}
}

func TestIssue1596CollectionUnionInReferenceStage(t *testing.T) {
	const schema = `
@prefix rdf: <http://www.w3.org/1999/02/22-rdf-syntax-ns#> .
@prefix rdfs: <http://www.w3.org/2000/01/rdf-schema#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix ssmeta: <http://ontology.semanticstep.net/ssmeta#> .
@prefix : <urn:uuid:15960000-0000-0000-0000-000000000002#> .
<urn:uuid:15960000-0000-0000-0000-000000000002> a owl:Ontology .
:Element a owl:Class .
:Datum a owl:Class .
:Elements a rdfs:Class .
:Elements rdfs:subClassOf rdf:List .
:Elements ssmeta:ofType :Element .
:Select a owl:Class .
:Select owl:unionOf ( :Elements :Datum ) .
:property a owl:ObjectProperty .
:property rdfs:range :Select .
`
	const dataPrefixes = `
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix ref: <urn:uuid:15960000-0000-0000-0000-000000000002#> .
@prefix : <urn:uuid:15960000-0000-0000-0000-000000000003#> .
<urn:uuid:15960000-0000-0000-0000-000000000003> a owl:Ontology .
`
	for _, tt := range []struct {
		name       string
		data       string
		mismatches int
	}{
		{"valid member", `:subject ref:property ( :member ) .
:member a ref:Element .`, 0},
		{"wrong member", `:subject ref:property ( :member ) .
:member a ref:Datum .`, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			referenceStage := readTTLStage(t, schema)
			t.Cleanup(referenceStage.Close)
			stage := readTTLStage(t, dataPrefixes+tt.data)
			t.Cleanup(stage.Close)
			report, err := validate.ValidateAll(stage, referenceStage)
			require.NoError(t, err)
			require.Equal(t, tt.mismatches, findingCount(report, validate.RuleRangeMismatch), report.String())
		})
	}
}
