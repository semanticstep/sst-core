// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package p21

import (
	"bufio"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/vocabularies/lci"
	"github.com/semanticstep/sst-core/vocabularies/owl"
	"github.com/semanticstep/sst-core/vocabularies/rdf"
	"github.com/semanticstep/sst-core/vocabularies/rdfs"
	"github.com/semanticstep/sst-core/vocabularies/rep"
	"github.com/semanticstep/sst-core/vocabularies/ssmeta"
	"github.com/semanticstep/sst-core/vocabularies/sso"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestApplyPDMIdentityTextMapsSSTStringLiterals(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	node := graph.CreateIRINode("product")
	cp.records.set(node, rawInstance{
		MixedValues: []interface{}{
			sst.String("A0001"),
			sst.String("Part 1"),
			sst.String("demo comment"),
		},
	})

	cp.applyPDMIdentityText(node, "")

	assert.Contains(t, node.GetObjects(sso.ID), sst.String("A0001"))
	assert.Contains(t, node.GetObjects(rdfs.Label), sst.String("Part 1"))
	assert.Contains(t, node.GetObjects(rdfs.Comment), sst.String("demo comment"))
}

func TestConvertProductDefinitionClassifiesPartView(t *testing.T) {
	tests := []struct {
		name          string
		contextKind   string
		contextName   string
		roleKind      string
		roleName      string
		directContext bool
		nauoIndex     int
		wantAssembly  bool
	}{
		{
			name:         "matching context association",
			contextKind:  PRODUCT_DEFINITION_CONTEXT,
			contextName:  "assembly definition",
			roleKind:     PRODUCT_DEFINITION_CONTEXT_ROLE,
			roleName:     "part definition type",
			wantAssembly: true,
		},
		{
			name:        "wrong role",
			contextKind: PRODUCT_DEFINITION_CONTEXT,
			contextName: "assembly definition",
			roleKind:    PRODUCT_DEFINITION_CONTEXT_ROLE,
			roleName:    "design role",
		},
		{
			name:        "wrong context",
			contextKind: PRODUCT_DEFINITION_CONTEXT,
			contextName: "part definition",
			roleKind:    PRODUCT_DEFINITION_CONTEXT_ROLE,
			roleName:    "part definition type",
		},
		{
			name:        "wrong context entity kind",
			contextKind: "APPLICATION_CONTEXT",
			contextName: "assembly definition",
			roleKind:    PRODUCT_DEFINITION_CONTEXT_ROLE,
			roleName:    "part definition type",
		},
		{
			name:        "wrong role entity kind",
			contextKind: PRODUCT_DEFINITION_CONTEXT,
			contextName: "assembly definition",
			roleKind:    OBJECT_ROLE,
			roleName:    "part definition type",
		},
		{
			name:        "wrong case",
			contextKind: PRODUCT_DEFINITION_CONTEXT,
			contextName: "Assembly definition",
			roleKind:    PRODUCT_DEFINITION_CONTEXT_ROLE,
			roleName:    "part definition type",
		},
		{name: "direct assembly context without association", directContext: true},
		{name: "NAUO relating definition", nauoIndex: 3, wantAssembly: true},
		{name: "NAUO related definition", nauoIndex: 4},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			graph := newTestGraph(t)
			cp := newConversionParameters(graph, newTestRecords(graph))
			formation := graph.CreateIRINode("formation")
			definition := graph.CreateIRINode("definition")
			cp.records.set(definition, rawInstance{
				name:        PRODUCT_DEFINITION,
				MixedValues: []interface{}{sst.String(""), sst.String(""), formation},
			})

			switch {
			case tt.contextKind != "":
				context := graph.CreateIRINode("context")
				role := graph.CreateIRINode("role")
				association := graph.CreateIRINode("association")
				cp.records.set(context, rawInstance{
					name: tt.contextKind, MixedValues: []interface{}{sst.String(tt.contextName)},
				})
				cp.records.set(role, rawInstance{
					name: tt.roleKind, MixedValues: []interface{}{sst.String(tt.roleName)},
				})
				cp.records.set(association, rawInstance{
					name: PRODUCT_DEFINITION_CONTEXT_ASSOCIATION, MixedValues: []interface{}{definition, context, role},
				})
			case tt.directContext:
				context := graph.CreateIRINode("context")
				cp.records.set(context, rawInstance{
					name: PRODUCT_DEFINITION_CONTEXT, MixedValues: []interface{}{sst.String("assembly definition")},
				})
				values := cp.records.get(definition)
				values.MixedValues = append(values.MixedValues, context)
				cp.records.set(definition, values)
			case tt.nauoIndex != 0:
				otherDefinition := graph.CreateIRINode("other-definition")
				occurrenceValues := []interface{}{
					sst.String("occurrence"), sst.String(""), sst.String(""), otherDefinition, otherDefinition,
				}
				occurrenceValues[tt.nauoIndex] = definition
				cp.records.set(graph.CreateIRINode("occurrence"), rawInstance{
					name: NEXT_ASSEMBLY_USAGE_OCCURRENCE, MixedValues: occurrenceValues,
				})
			}

			cp.convertProductDefinition(formation, definition)

			assert.Equal(t, tt.wantAssembly, hasObject(definition, rdf.Type, sso.AssemblyDesign))
			assert.Equal(t, !tt.wantAssembly, hasObject(definition, rdf.Type, sso.PartDesign))
		})
	}
}

func TestApplyPDMIdentityTextMapsVersionAndViewIDs(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	formation := graph.CreateIRINode("formation")
	definition := graph.CreateIRINode("definition")
	cp.records.set(formation, rawInstance{
		MixedValues: []interface{}{sst.String("v1")},
	})
	cp.records.set(definition, rawInstance{
		MixedValues: []interface{}{sst.String("view-1")},
	})

	cp.applyPDMIdentityText(formation, VERSION)
	cp.applyPDMIdentityText(definition, DESIGN)

	assert.Contains(t, formation.GetObjects(sso.VersionID), sst.String("v1"))
	assert.Empty(t, formation.GetObjects(sso.ViewID))
	assert.Contains(t, definition.GetObjects(sso.ViewID), sst.String("view-1"))
	assert.Empty(t, definition.GetObjects(sso.VersionID))
}

func TestPropertyDefinitionOwnerSupportsSpecificPartViews(t *testing.T) {
	tests := []struct {
		name     string
		viewType sst.ElementInformer
	}{
		{name: "collection definition", viewType: sso.CollectionDefinition},
		{name: "wiring harness assembly design", viewType: sso.WiringHarnessAssemblyDesign},
		{name: "mating definition", viewType: sso.MatingDefinition},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			graph := newTestGraph(t)
			cp := newConversionParameters(graph, newTestRecords(graph))
			property := graph.CreateIRINode("property")
			definition := graph.CreateIRINode("definition", tt.viewType)
			cp.records.set(property, rawInstance{
				name:        PROPERTY_DEFINITION,
				MixedValues: []interface{}{sst.String("property"), sst.String(""), definition},
			})
			cp.records.set(definition, rawInstance{name: PRODUCT_DEFINITION})

			assert.True(t, cp.propertyDefinitionOwner(property) == definition)
		})
	}
}

func TestPropertyDefinitionOwnerSupportsDefinitionWithAssociatedDocuments(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	property := graph.CreateIRINode("property")
	definition := graph.CreateIRINode("definition", sso.PartDesign)
	cp.records.set(property, rawInstance{
		name:        PROPERTY_DEFINITION,
		MixedValues: []interface{}{sst.String("property"), sst.String(""), definition},
	})
	cp.records.set(definition, rawInstance{
		name: PRODUCT_DEFINITION_WITH_ASSOCIATED_DOCUMENTS,
	})

	assert.True(t, cp.propertyDefinitionOwner(property) == definition)
}

func TestPropertyDefinitionOwnerRequiresEstablishedPartView(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	property := graph.CreateIRINode("property")
	definition := graph.CreateIRINode("definition")
	cp.records.set(property, rawInstance{
		name:        PROPERTY_DEFINITION,
		MixedValues: []interface{}{sst.String("property"), sst.String(""), definition},
	})
	cp.records.set(definition, rawInstance{name: PRODUCT_DEFINITION})

	assert.Nil(t, cp.propertyDefinitionOwner(property))
}

func TestConvertProductDefinitionReclassifiesBroadPartView(t *testing.T) {
	tests := []struct {
		name             string
		existingType     sst.ElementInformer
		assemblyEvidence bool
		expectedType     sst.Elementer
		removedType      sst.Elementer
	}{
		{
			name:             "PartDesign with assembly evidence",
			existingType:     sso.PartDesign,
			assemblyEvidence: true,
			expectedType:     sso.AssemblyDesign,
			removedType:      sso.PartDesign,
		},
		{
			name:         "AssemblyDesign without assembly evidence",
			existingType: sso.AssemblyDesign,
			expectedType: sso.PartDesign,
			removedType:  sso.AssemblyDesign,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			graph := newTestGraph(t)
			cp := newConversionParameters(graph, newTestRecords(graph))
			formation := graph.CreateIRINode("formation")
			definition := graph.CreateIRINode("definition", tt.existingType)
			cp.records.set(definition, rawInstance{name: PRODUCT_DEFINITION})
			if tt.assemblyEvidence {
				cp.records.set(graph.CreateIRINode("occurrence"), rawInstance{
					name: NEXT_ASSEMBLY_USAGE_OCCURRENCE,
					MixedValues: []interface{}{
						sst.String("occurrence"), sst.String(""), sst.String(""), definition,
						graph.CreateIRINode("related-definition"),
					},
				})
			}

			cp.convertProductDefinition(formation, definition)

			assert.True(t, hasObject(definition, rdf.Type, tt.expectedType))
			assert.False(t, hasObject(definition, rdf.Type, tt.removedType))
		})
	}
}

func TestConvertProductDefinitionPreservesSpecificPartView(t *testing.T) {
	tests := []struct {
		name     string
		viewType sst.ElementInformer
	}{
		{name: "mating definition", viewType: sso.MatingDefinition},
		{name: "wiring harness assembly design", viewType: sso.WiringHarnessAssemblyDesign},
		{name: "collection definition", viewType: sso.CollectionDefinition},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			graph := newTestGraph(t)
			cp := newConversionParameters(graph, newTestRecords(graph))
			formation := graph.CreateIRINode("formation")
			definition := graph.CreateIRINode(
				"definition",
				tt.viewType,
				sso.AssemblyDesign,
				sso.PartDesign,
			)
			cp.records.set(definition, rawInstance{name: PRODUCT_DEFINITION})

			cp.convertProductDefinition(formation, definition)

			assert.True(t, hasObject(definition, rdf.Type, tt.viewType))
			assert.False(t, hasObject(definition, rdf.Type, sso.PartDesign))
			assert.False(t, hasObject(definition, rdf.Type, sso.AssemblyDesign))
		})
	}
}

func TestConvertProductDefinitionDoesNotBroadenUnsupportedPartView(t *testing.T) {
	for _, assemblyEvidence := range []bool{false, true} {
		t.Run(fmt.Sprintf("assembly evidence %t", assemblyEvidence), func(t *testing.T) {
			graph := newTestGraph(t)
			cp := newConversionParameters(graph, newTestRecords(graph))
			product := graph.CreateIRINode("product", sso.Part)
			formation := graph.CreateIRINode("formation")
			definition := graph.CreateIRINode("definition", sso.InterconnectModuleDesign)
			cp.records.set(product, rawInstance{name: PRODUCT})
			cp.records.set(formation, rawInstance{
				name: PRODUCT_DEFINITION_FORMATION,
				MixedValues: []interface{}{
					sst.String("v1"), sst.String(""), product,
				},
			})
			cp.records.set(definition, rawInstance{
				name: PRODUCT_DEFINITION,
				MixedValues: []interface{}{
					sst.String("view-1"), sst.String(""), formation,
				},
			})
			if assemblyEvidence {
				cp.records.set(graph.CreateIRINode("occurrence"), rawInstance{
					name: NEXT_ASSEMBLY_USAGE_OCCURRENCE,
					MixedValues: []interface{}{
						sst.String("1"), sst.String(""), sst.String(""), definition,
						graph.CreateIRINode("related-definition"),
					},
				})
			}

			cp.convertProductDefinition(formation, definition)
			plans := cp.planPDMChainCollapses()

			assert.True(t, nodeHasTypeAssignableTo(definition, sso.PartDefinition))
			assert.True(t, hasObject(definition, rdf.Type, sso.InterconnectModuleDesign))
			assert.False(t, hasObject(definition, rdf.Type, sso.PartDesign))
			assert.False(t, hasObject(definition, rdf.Type, sso.AssemblyDesign))
			assert.Empty(t, plans)
		})
	}
}

type pdmCollapseFixture struct {
	cp         *conversionParameters
	product    sst.IBNode
	formation  sst.IBNode
	definition sst.IBNode
}

func newPDMCollapseFixture(
	t *testing.T,
	formationKind string,
	viewType sst.ElementInformer,
) pdmCollapseFixture {
	t.Helper()

	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	product := graph.CreateIRINode("product", sso.Part)
	formation := graph.CreateIRINode("formation")
	definition := graph.CreateIRINode("definition", viewType)
	cp.records.set(product, rawInstance{
		name:        PRODUCT,
		MixedValues: []interface{}{sst.String("part-1"), sst.String("Part 1"), sst.String("")},
	})
	cp.records.set(formation, rawInstance{
		name: formationKind,
		MixedValues: []interface{}{
			sst.String("v1"),
			sst.String("version description"),
			product,
		},
	})
	cp.records.set(definition, rawInstance{
		name: PRODUCT_DEFINITION,
		MixedValues: []interface{}{
			sst.String("view-1"),
			sst.String("design view"),
			formation,
		},
	})

	return pdmCollapseFixture{
		cp:         cp,
		product:    product,
		formation:  formation,
		definition: definition,
	}
}

func assertPDMCollapsePlan(
	t *testing.T,
	plan pdmCollapsePlan,
	fixture pdmCollapseFixture,
	wantType sst.ElementInformer,
) {
	t.Helper()
	assert.True(t, plan.product == fixture.product)
	assert.True(t, plan.formation == fixture.formation)
	assert.True(t, plan.definition == fixture.definition)
	assert.Equal(t, wantType.VocabularyElement(), plan.combinedType.VocabularyElement())
	assert.Equal(t, "v1", plan.versionID)
	assert.Equal(t, "view-1", plan.viewID)
	assert.Equal(t, "design view", plan.viewDescription)
}

func TestPlanPDMChainCollapsesPlansOneToOneChain(t *testing.T) {
	fixture := newPDMCollapseFixture(t, PRODUCT_DEFINITION_FORMATION, sso.PartDesign)

	plans := fixture.cp.planPDMChainCollapses()

	require.Len(t, plans, 1)
	assertPDMCollapsePlan(t, plans[0], fixture, sso.Part_PartDesign)
}

func TestPlanPDMChainCollapsesSupportsSpecifiedSourceFormation(t *testing.T) {
	fixture := newPDMCollapseFixture(t, PRODUCT_DEFINITION_FORMATION_WITH_SPECIFIED_SOURCE, sso.PartDesign)

	plans := fixture.cp.planPDMChainCollapses()

	require.Len(t, plans, 1)
	assertPDMCollapsePlan(t, plans[0], fixture, sso.Part_PartDesign)
}

func TestPlanPDMChainCollapsesSupportsDefinitionWithAssociatedDocuments(t *testing.T) {
	fixture := newPDMCollapseFixture(t, PRODUCT_DEFINITION_FORMATION, sso.PartDesign)
	definitionValues := fixture.cp.records.get(fixture.definition)
	definitionValues.name = PRODUCT_DEFINITION_WITH_ASSOCIATED_DOCUMENTS
	fixture.cp.records.set(fixture.definition, definitionValues)

	plans := fixture.cp.planPDMChainCollapses()

	require.Len(t, plans, 1)
	assertPDMCollapsePlan(t, plans[0], fixture, sso.Part_PartDesign)
}

func TestPlanPDMChainCollapsesRejectsProductWithTwoFormations(t *testing.T) {
	fixture := newPDMCollapseFixture(t, PRODUCT_DEFINITION_FORMATION, sso.PartDesign)
	secondFormation := fixture.cp.graph.CreateIRINode("second-formation")
	fixture.cp.records.set(secondFormation, rawInstance{
		name: PRODUCT_DEFINITION_FORMATION,
		MixedValues: []interface{}{
			sst.String("v2"),
			sst.String("second version"),
			fixture.product,
		},
	})

	assert.Empty(t, fixture.cp.planPDMChainCollapses())
}

func TestPlanPDMChainCollapsesRejectsFormationWithTwoDefinitions(t *testing.T) {
	fixture := newPDMCollapseFixture(t, PRODUCT_DEFINITION_FORMATION, sso.PartDesign)
	secondDefinition := fixture.cp.graph.CreateIRINode("second-definition", sso.PartDesign)
	fixture.cp.records.set(secondDefinition, rawInstance{
		name: PRODUCT_DEFINITION,
		MixedValues: []interface{}{
			sst.String("view-2"),
			sst.String("second design view"),
			fixture.formation,
		},
	})

	assert.Empty(t, fixture.cp.planPDMChainCollapses())
}

func TestPlanPDMChainCollapsesCountsUnsupportedFormationChain(t *testing.T) {
	fixture := newPDMCollapseFixture(t, PRODUCT_DEFINITION_FORMATION, sso.PartDesign)
	secondFormation := fixture.cp.graph.CreateIRINode("second-formation")
	unsupportedDefinition := fixture.cp.graph.CreateIRINode("unsupported-definition")
	fixture.cp.records.set(secondFormation, rawInstance{
		name: PRODUCT_DEFINITION_FORMATION,
		MixedValues: []interface{}{
			sst.String("v2"),
			sst.String("second version"),
			fixture.product,
		},
	})
	fixture.cp.records.set(unsupportedDefinition, rawInstance{
		name: PRODUCT_DEFINITION,
		MixedValues: []interface{}{
			sst.String("view-2"),
			sst.String("unsupported view"),
			secondFormation,
		},
	})

	assert.Empty(t, fixture.cp.planPDMChainCollapses())
}

func TestPlanPDMChainCollapsesCountsUnsupportedDefinition(t *testing.T) {
	fixture := newPDMCollapseFixture(t, PRODUCT_DEFINITION_FORMATION, sso.PartDesign)
	unsupportedDefinition := fixture.cp.graph.CreateIRINode("unsupported-definition")
	fixture.cp.records.set(unsupportedDefinition, rawInstance{
		name: PRODUCT_DEFINITION,
		MixedValues: []interface{}{
			sst.String("view-2"),
			sst.String("unsupported view"),
			fixture.formation,
		},
	})

	assert.Empty(t, fixture.cp.planPDMChainCollapses())
}

func TestPlanPDMChainCollapsesMapsSupportedPartViews(t *testing.T) {
	tests := []struct {
		name     string
		viewType sst.ElementInformer
		wantType sst.ElementInformer
	}{
		{name: "part design", viewType: sso.PartDesign, wantType: sso.Part_PartDesign},
		{name: "collection definition", viewType: sso.CollectionDefinition, wantType: sso.Part_CollectionDefinition},
		{name: "assembly design", viewType: sso.AssemblyDesign, wantType: sso.Part_AssemblyDesign},
		{
			name:     "wiring harness assembly design",
			viewType: sso.WiringHarnessAssemblyDesign,
			wantType: sso.Part_WiringHarnessAssemblyDesign,
		},
		{name: "mating definition", viewType: sso.MatingDefinition, wantType: sso.Part_MatingDefinition},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fixture := newPDMCollapseFixture(t, PRODUCT_DEFINITION_FORMATION, tt.viewType)

			plans := fixture.cp.planPDMChainCollapses()

			require.Len(t, plans, 1)
			assertPDMCollapsePlan(t, plans[0], fixture, tt.wantType)
		})
	}
}

func TestPlanPDMChainCollapsesSortsByProductKey(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	for _, fragment := range []string{"product-z", "product-a"} {
		product := graph.CreateIRINode(fragment, sso.Part)
		formation := graph.CreateIRINode(fragment + "-formation")
		definition := graph.CreateIRINode(fragment+"-definition", sso.PartDesign)
		cp.records.set(product, rawInstance{name: PRODUCT})
		cp.records.set(formation, rawInstance{
			name:        PRODUCT_DEFINITION_FORMATION,
			MixedValues: []interface{}{sst.String("v1"), sst.String(""), product},
		})
		cp.records.set(definition, rawInstance{
			name:        PRODUCT_DEFINITION,
			MixedValues: []interface{}{sst.String("view-1"), sst.String("design view"), formation},
		})
	}

	plans := cp.planPDMChainCollapses()

	require.Len(t, plans, 2)
	assert.Equal(t, "product-a", plans[0].product.Fragment())
	assert.Equal(t, "product-z", plans[1].product.Fragment())
}

func TestApplyPDMChainCollapses(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	product := graph.CreateIRINode("product", sso.Part)
	formation := graph.CreateIRINode("formation", sso.PartVersion)
	definition := graph.CreateIRINode("definition", sso.PartDesign)
	geometry := graph.CreateIRINode("geometry", rep.Representation)
	occurrence := graph.CreateIRINode("occurrence", sso.SingleOccurrence)
	dynamicSubject := graph.CreateIRINode("dynamic-subject", lci.Individual)
	dynamicObject := graph.CreateIRINode("dynamic-object", lci.Individual)
	formationIncomingSubject := graph.CreateIRINode("formation-incoming-subject", lci.Individual)
	formationIncomingPredicate := graph.CreateIRINode("formation-incoming-predicate", owl.ObjectProperty)
	formationOutgoingPredicate := graph.CreateIRINode("formation-outgoing-predicate", owl.ObjectProperty)
	formationOutgoingObject := graph.CreateIRINode("formation-outgoing-object", lci.Individual)
	definitionOutgoingPredicate := graph.CreateIRINode("definition-outgoing-predicate", owl.ObjectProperty)
	definitionOutgoingObject := graph.CreateIRINode("definition-outgoing-object", lci.Individual)

	product.AddStatement(sso.HasPartVersion, formation)
	formation.AddStatement(sso.HasProductDefinition, definition)
	formation.AddStatement(sso.ViewID, sst.String("swapped-version"))
	formation.AddStatement(sso.ID, sst.String("obsolete-formation-id"))
	formation.AddStatement(rdfs.Label, sst.String("obsolete formation"))
	formation.AddStatement(formationOutgoingPredicate, formationOutgoingObject)
	formationIncomingSubject.AddStatement(formationIncomingPredicate, formation)
	definition.AddStatement(sso.DefiningGeometry, geometry)
	definition.AddStatement(definitionOutgoingPredicate, definitionOutgoingObject)
	definition.AddStatement(sso.VersionID, sst.String("swapped-view"))
	definition.AddStatement(sso.ID, sst.String("obsolete-definition-id"))
	definition.AddStatement(rdfs.Comment, sst.String("obsolete definition comment"))
	definition.AddStatement(rdf.Type, owl.ObjectProperty)
	dynamicSubject.AddStatement(definition, dynamicObject)
	occurrence.AddStatement(lci.IsDefinedBy, definition)

	cp.applyPDMChainCollapses(graph, []pdmCollapsePlan{{
		product:         product,
		formation:       formation,
		definition:      definition,
		combinedType:    sso.Part_PartDesign,
		versionID:       "v1",
		viewID:          "view-1",
		viewDescription: "design view",
	}})

	assert.True(t, product.IsValid())
	assert.False(t, formation.IsValid())
	assert.False(t, definition.IsValid())
	assert.True(t, hasObject(product, rdf.Type, sso.Part_PartDesign))
	assert.False(t, hasObject(product, rdf.Type, sso.Part))
	assert.Contains(t, product.GetObjects(sso.VersionID), sst.String("v1"))
	assert.Contains(t, product.GetObjects(sso.ViewID), sst.String("view-1"))
	assert.Contains(t, product.GetObjects(rdfs.Comment), sst.String("design view"))
	assert.NotContains(t, product.GetObjects(sso.ViewID), sst.String("swapped-version"))
	assert.NotContains(t, product.GetObjects(sso.VersionID), sst.String("swapped-view"))
	assert.NotContains(t, product.GetObjects(sso.ID), sst.String("obsolete-formation-id"))
	assert.NotContains(t, product.GetObjects(sso.ID), sst.String("obsolete-definition-id"))
	assert.NotContains(t, product.GetObjects(rdfs.Label), sst.String("obsolete formation"))
	assert.NotContains(t, product.GetObjects(rdfs.Comment), sst.String("obsolete definition comment"))
	assert.True(t, product.CheckTriple(sso.DefiningGeometry, geometry))
	assert.True(t, product.CheckTriple(formationOutgoingPredicate, formationOutgoingObject))
	assert.True(t, product.CheckTriple(definitionOutgoingPredicate, definitionOutgoingObject))
	assert.True(t, formationIncomingSubject.CheckTriple(formationIncomingPredicate, product))
	assert.True(t, occurrence.CheckTriple(lci.IsDefinedBy, product))
	assert.True(t, hasObject(product, rdf.Type, owl.ObjectProperty))
	assert.True(t, dynamicSubject.CheckTriple(product, dynamicObject))
	assert.False(t, graphHasPredicate(t, graph, sso.HasPartVersion))
	assert.False(t, graphHasPredicate(t, graph, sso.HasProductDefinition))
}

func TestApplyPDMChainCollapsesPreservesCollectionMembers(t *testing.T) {
	tests := []struct {
		name    string
		members func(graph sst.NamedGraph, product, definition sst.IBNode) []sst.Term
		assert  func(t *testing.T, collection sst.TermCollection, product sst.IBNode)
	}{
		{
			name: "order",
			members: func(graph sst.NamedGraph, _ sst.IBNode, definition sst.IBNode) []sst.Term {
				return []sst.Term{
					graph.CreateIRINode("other"), definition, graph.CreateIRINode("other-2"),
				}
			},
			assert: func(t *testing.T, collection sst.TermCollection, product sst.IBNode) {
				members := collection.Members()
				require.Len(t, members, 3)
				assert.Equal(t, "other", members[0].(sst.IBNode).Fragment())
				assert.True(t, members[1] == product)
				assert.Equal(t, "other-2", members[2].(sst.IBNode).Fragment())
			},
		},
		{
			name: "duplicates",
			members: func(_ sst.NamedGraph, product, definition sst.IBNode) []sst.Term {
				return []sst.Term{product, definition}
			},
			assert: func(t *testing.T, collection sst.TermCollection, product sst.IBNode) {
				members := collection.Members()
				require.Len(t, members, 2)
				assert.True(t, members[0] == product)
				assert.True(t, members[1] == product)
			},
		},
		{
			name: "nested",
			members: func(graph sst.NamedGraph, _ sst.IBNode, definition sst.IBNode) []sst.Term {
				return []sst.Term{graph.CreateIRINode("outer"), graph.CreateCollection(
					graph.CreateIRINode("inner"), definition,
				)}
			},
			assert: func(t *testing.T, collection sst.TermCollection, product sst.IBNode) {
				members := collection.Members()
				require.Len(t, members, 2)
				nested, ok := members[1].(sst.TermCollection)
				require.True(t, ok)
				nestedMembers := nested.Members()
				require.Len(t, nestedMembers, 2)
				assert.Equal(t, "inner", nestedMembers[0].(sst.IBNode).Fragment())
				assert.True(t, nestedMembers[1] == product)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			graph := newTestGraph(t)
			cp := newConversionParameters(graph, newTestRecords(graph))
			product := graph.CreateIRINode("product", sso.Part)
			formation := graph.CreateIRINode("formation", sso.PartVersion)
			definition := graph.CreateIRINode("definition", sso.PartDesign)
			owner := graph.CreateIRINode("owner")
			predicate := graph.CreateIRINode("predicate", owl.ObjectProperty)
			collection := graph.CreateCollection(tt.members(graph, product, definition)...)
			owner.AddStatement(predicate, collection)

			cp.applyPDMChainCollapses(graph, []pdmCollapsePlan{{
				product: product, formation: formation, definition: definition,
				combinedType: sso.Part_PartDesign,
			}})

			tt.assert(t, collection, product)
		})
	}
}

func TestParseCollapsesAS1EC214PartChains(t *testing.T) {
	graph := parseAS1EC214Fixture(t)
	assemblyIDs := []string{
		"Assembly AS1",
		"L-Bracket Assembly",
		"Nut-Bolt Assembly",
		"Rod Assembly",
	}
	partIDs := []string{"L-Bracket", "Nut", "Bolt", "Plate", "Rod"}
	exactIDs := func(partType sst.Elementer, count int) []string {
		nodes := nodesOfType(t, graph, partType)
		require.Len(t, nodes, count)
		ids := make([]string, 0, count)
		for _, node := range nodes {
			values := node.GetObjects(sso.ID)
			require.Len(t, values, 1, node.PrefixedFragment())
			id, ok := values[0].(sst.String)
			require.True(t, ok, node.PrefixedFragment())
			ids = append(ids, string(id))
		}
		return ids
	}

	assert.ElementsMatch(t, assemblyIDs, exactIDs(sso.Part_AssemblyDesign, len(assemblyIDs)))
	assert.ElementsMatch(t, partIDs, exactIDs(sso.Part_PartDesign, len(partIDs)))

	for _, id := range assemblyIDs {
		assembly := nodeOfTypeWithLiteral(t, graph, sso.Part_AssemblyDesign, sso.ID, sst.String(id))
		require.NotNil(t, assembly, id)
		assert.False(t, hasObject(assembly, rdf.Type, sso.Part_PartDesign), id)
	}
	for _, id := range partIDs {
		part := nodeOfTypeWithLiteral(t, graph, sso.Part_PartDesign, sso.ID, sst.String(id))
		require.NotNil(t, part, id)
		assert.False(t, hasObject(part, rdf.Type, sso.Part_AssemblyDesign), id)
	}

	topology := map[string]struct{ parent, child string }{
		"1":  {parent: "L-Bracket Assembly", child: "L-Bracket"},
		"2":  {parent: "Nut-Bolt Assembly", child: "Nut"},
		"3":  {parent: "Nut-Bolt Assembly", child: "Bolt"},
		"4":  {parent: "L-Bracket Assembly", child: "Nut-Bolt Assembly"},
		"5":  {parent: "L-Bracket Assembly", child: "Nut-Bolt Assembly"},
		"6":  {parent: "L-Bracket Assembly", child: "Nut-Bolt Assembly"},
		"7":  {parent: "Assembly AS1", child: "L-Bracket Assembly"},
		"8":  {parent: "Assembly AS1", child: "Plate"},
		"9":  {parent: "Assembly AS1", child: "L-Bracket Assembly"},
		"10": {parent: "Rod Assembly", child: "Rod"},
		"11": {parent: "Rod Assembly", child: "Nut"},
		"12": {parent: "Rod Assembly", child: "Nut"},
		"13": {parent: "Assembly AS1", child: "Rod Assembly"},
	}
	occurrences := nodesOfType(t, graph, sso.SingleOccurrence)
	require.Len(t, occurrences, len(topology))
	assemblies := nodesOfType(t, graph, sso.Part_AssemblyDesign)
	partByID := func(id string) sst.IBNode {
		if part := nodeOfTypeWithLiteral(t, graph, sso.Part_PartDesign, sso.ID, sst.String(id)); part != nil {
			return part
		}
		return nodeOfTypeWithLiteral(t, graph, sso.Part_AssemblyDesign, sso.ID, sst.String(id))
	}
	for occurrenceID, expected := range topology {
		occurrence := nodeOfTypeWithLiteral(
			t, graph, sso.SingleOccurrence, sso.ID, sst.String(occurrenceID),
		)
		require.NotNil(t, occurrence, occurrenceID)
		child := partByID(expected.child)
		require.NotNil(t, child, expected.child)
		definitions := occurrence.GetObjects(lci.IsDefinedBy)
		require.Len(t, definitions, 1, occurrenceID)
		assert.True(t, definitions[0] == child, occurrenceID)

		parents := make([]sst.IBNode, 0, 1)
		for _, assembly := range assemblies {
			assembly.ForAll(func(_ int, subject sst.IBNode, _ sst.IBNode, object sst.Term) error {
				if subject == assembly && object == occurrence {
					parents = append(parents, assembly)
				}
				return nil
			})
		}
		require.Len(t, parents, 1, occurrenceID)
		assert.Contains(t, parents[0].GetObjects(sso.ID), sst.String(expected.parent), occurrenceID)
	}

	assert.Empty(t, nodesOfType(t, graph, sso.PartVersion))
	assert.Empty(t, nodesOfType(t, graph, sso.PartDesign))
	assert.Empty(t, nodesOfType(t, graph, sso.AssemblyDesign))
	assert.False(t, graphHasPredicate(t, graph, sso.HasPartVersion))
	assert.False(t, graphHasPredicate(t, graph, sso.HasProductDefinition))
}

func TestParsePartChainCollapseLeavesNoParserScaffolding(t *testing.T) {
	graph, err := Import(
		bufio.NewReader(strings.NewReader(productDefinitionFormationWithSpecifiedSourceP21)),
		log.New(io.Discard, "", 0),
	)
	require.NoError(t, err)

	forbidden := []sst.Elementer{
		ssmeta.EntityInstance,
		ssmeta.EntityInstanceType,
		ssmeta.Entity,
		ssmeta.SingleEntityValue,
		ssmeta.SingleEntityValueType,
		ssmeta.ComplexInstanceValue,
		ssmeta.AttributeValues,
		ssmeta.DefinedType,
		ssmeta.EnumerationValue,
	}
	uses := make([]int, len(forbidden))
	require.NoError(t, graph.ForAllIBNodes(func(node sst.IBNode) error {
		if node.OwningGraph() != graph {
			return nil
		}
		assert.False(t, hasDummyIRType(node, dummyIRClasses{}), node.PrefixedFragment())
		return node.ForAll(func(_ int, subject sst.IBNode, predicate sst.IBNode, object sst.Term) error {
			if subject != node {
				return nil
			}
			for i, element := range forbidden {
				objectNode, objectIsNode := object.(sst.IBNode)
				if subject.Is(element) || predicate.Is(element) || (objectIsNode && objectNode.Is(element)) {
					uses[i]++
				}
			}
			return nil
		})
	}))
	for i, element := range forbidden {
		assert.Zero(t, uses[i], element.VocabularyElement().Name)
	}
	assert.False(t, graphHasPredicate(t, graph, sso.HasPartVersion))
	assert.False(t, graphHasPredicate(t, graph, sso.HasProductDefinition))
}

func TestConvertPDMCollectionHandlesProductDefinitionFormationWithSpecifiedSource(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	product := graph.CreateIRINode("product")
	category := graph.CreateIRINode("category")
	secondCategory := graph.CreateIRINode("second-category")
	formation := graph.CreateIRINode("formation")
	source := graph.CreateIRINode("source")
	definition := graph.CreateIRINode("definition")
	context := graph.CreateIRINode("context")
	approval := graph.CreateIRINode("approval")

	cp.records.set(product, rawInstance{
		name: PRODUCT,
		MixedValues: []interface{}{
			sst.String("d06999-04_end_plate_NX"),
			sst.String("d06999-04_end_plate_NX"),
			sst.String("d06999-04_end_plate_NX"),
		},
	})
	cp.records.set(category, rawInstance{
		name: PRODUCT_RELATED_PRODUCT_CATEGORY,
		MixedValues: []interface{}{
			sst.String(""),
			sst.String(""),
			newRawList(product),
		},
	})
	cp.records.set(secondCategory, rawInstance{
		name: PRODUCT_RELATED_PRODUCT_CATEGORY,
		MixedValues: []interface{}{
			sst.String("part"),
			sst.String(""),
			newRawList(product),
		},
	})
	cp.records.set(formation, rawInstance{
		name: PRODUCT_DEFINITION_FORMATION_WITH_SPECIFIED_SOURCE,
		MixedValues: []interface{}{
			sst.String(""),
			sst.String(""),
			product,
			source,
		},
	})
	cp.records.set(definition, rawInstance{
		name: PRODUCT_DEFINITION,
		MixedValues: []interface{}{
			sst.String(""),
			sst.String(""),
			formation,
			context,
		},
	})
	cp.records.set(approval, rawInstance{
		name:        "CC_DESIGN_APPROVAL",
		MixedValues: []interface{}{source, newRawList(formation)},
	})

	cp.convertPDMCollection(product)

	assert.True(t, hasObject(product, rdf.Type, sso.Part))
	assert.Contains(t, product.GetObjects(sso.HasPartVersion), formation)
	assert.True(t, hasObject(formation, rdf.Type, sso.PartVersion))
	productDefinitions := formation.GetObjects(sso.HasProductDefinition)
	require.Len(t, productDefinitions, 1)
	assert.True(t, productDefinitions[0] == definition)
	assert.True(t, hasObject(definition, rdf.Type, sso.PartDesign))
	assert.False(t, hasObject(approval, rdf.Type, sso.PartDesign))
}

func TestConvertPDMCollectionHandlesProductDefinitionWithAssociatedDocuments(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	product := graph.CreateIRINode("product")
	category := graph.CreateIRINode("category")
	formation := graph.CreateIRINode("formation")
	definition := graph.CreateIRINode("definition")
	context := graph.CreateIRINode("context")
	document := graph.CreateIRINode("document")

	cp.records.set(product, rawInstance{
		name:        PRODUCT,
		MixedValues: []interface{}{sst.String("A0001"), sst.String("Test Part 1"), sst.String("")},
	})
	cp.records.set(category, rawInstance{
		name: PRODUCT_RELATED_PRODUCT_CATEGORY,
		MixedValues: []interface{}{
			sst.String("part"),
			sst.String(""),
			newRawList(product),
		},
	})
	cp.records.set(formation, rawInstance{
		name:        PRODUCT_DEFINITION_FORMATION,
		MixedValues: []interface{}{sst.String("1"), sst.String(""), product},
	})
	cp.records.set(definition, rawInstance{
		name: PRODUCT_DEFINITION_WITH_ASSOCIATED_DOCUMENTS,
		MixedValues: []interface{}{
			sst.String("0"),
			sst.String(""),
			formation,
			context,
			newRawList(document),
		},
	})

	cp.convertPDMCollection(product)

	assert.True(t, hasObject(product, rdf.Type, sso.Part))
	assert.True(t, hasObject(formation, rdf.Type, sso.PartVersion))
	productDefinitions := formation.GetObjects(sso.HasProductDefinition)
	require.Len(t, productDefinitions, 1)
	assert.True(t, productDefinitions[0] == definition)
	assert.True(t, hasObject(definition, rdf.Type, sso.PartDesign))
}

func TestParseLinksDefiningGeometryThroughDefinitionWithAssociatedDocuments(t *testing.T) {
	file, err := os.Open("testdata/AP214miniPartWithAssociatedDocuments.stp")
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, file.Close())
	})

	graph, err := Import(bufio.NewReader(file), log.New(io.Discard, "", 0))
	require.NoError(t, err)

	designs := make([]sst.IBNode, 0, 1)
	require.NoError(t, graph.ForIRINodes(func(node sst.IBNode) error {
		if nodeHasType(node, sso.Part_PartDesign) {
			designs = append(designs, node)
		}
		return nil
	}))
	require.Len(t, designs, 1)

	geometry := designs[0].GetObjects(sso.DefiningGeometry)
	require.Len(t, geometry, 1)
	shapeRepresentation, ok := geometry[0].(sst.IBNode)
	require.True(t, ok)
	assert.True(t, hasObject(shapeRepresentation, rdf.Type, rep.ShapeRepresentation))
}

func TestConvertProductDefinitionArrangesDefaultModelGeometricView(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	formation := graph.CreateIRINode("formation")
	definition := graph.CreateIRINode("definition")
	productDefinitionShape := graph.CreateIRINode("product-definition-shape")
	defaultView := graph.CreateIRINode("default-model-geometric-view", sso.DefaultModelGeometricView)

	cp.records.set(definition, rawInstance{name: PRODUCT_DEFINITION})
	cp.records.set(productDefinitionShape, rawInstance{
		name:        PRODUCT_DEFINITION_SHAPE,
		MixedValues: []interface{}{sst.String(""), sst.String(""), definition},
	})
	cp.records.set(defaultView, rawInstance{
		name:        "DEFAULT_MODEL_GEOMETRIC_VIEW",
		MixedValues: []interface{}{sst.String("view"), productDefinitionShape},
	})

	cp.convertProductDefinition(formation, definition)

	assert.Contains(t, definition.GetObjects(lci.HasArrangedPart), defaultView, "PartDesign should own default model views through the product_definition_shape wrapper")
	assert.Empty(t, defaultView.GetObjects(lci.ArrangedPartOf), "final RDF should keep parent-to-child arranged-part navigation")
}

func hasDummyIRType(node sst.IBNode, dummy dummyIRClasses) bool {
	for _, object := range node.GetObjects(&rdf.Type) {
		typeNode, ok := object.(sst.IBNode)
		if ok && dummy.has(typeNode) {
			return true
		}
	}
	return false
}
