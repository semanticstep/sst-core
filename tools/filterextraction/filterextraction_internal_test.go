// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package filterextraction

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	_ "github.com/semanticstep/sst-core/vocabularies/dict"
	"github.com/semanticstep/sst-core/vocabularies/lci"
	"github.com/semanticstep/sst-core/vocabularies/rep"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSearchRootNodes_AllGeometricRepresentationContexts(t *testing.T) {
	const input = `
@prefix : <urn:uuid:11111111-1111-4111-8111-111111111111#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix rep: <http://ontology.semanticstep.net/rep#> .

<urn:uuid:11111111-1111-4111-8111-111111111111> a owl:Ontology .
:context2D a rep:GeometricRepresentationContext ;
  rep:coordinateSpaceDimension 2 .
:representation2D a rep:Representation ;
  rep:contextOfItems :context2D ;
  rep:item :placement2D .
:placement2D a rep:Axis2Placement2D .

:context3D a rep:GeometricRepresentationContext ;
  rep:coordinateSpaceDimension 3 ;
  rep:representationsInContext :representation3D .
:representation3D a rep:Representation ;
  rep:item :placement3D .
:placement3D a rep:Axis2Placement3D .
`
	_, root := readTurtle(t, input)

	groups, err := SearchRootNodes(root)
	require.NoError(t, err)
	require.Len(t, groups, 2)
	for _, group := range groups {
		_, ok := vocabularyType(group.rootNode).(rep.KindGeometricRepresentationContext)
		assert.True(t, ok)
	}
}

func TestSearchRootNodes_UnregisteredPredicateDoesNotPanic(t *testing.T) {
	const input = `
@prefix : <urn:uuid:13131313-1313-4313-8313-131313131313#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix sso: <http://ontology.semanticstep.net/sso#> .

<urn:uuid:13131313-1313-4313-8313-131313131313> a owl:Ontology .
:part a sso:Part ; :localPredicate :helper .
:localPredicate a owl:ObjectProperty .
:helper a owl:Thing .
`
	_, root := readTurtle(t, input)
	groups, err := SearchRootNodes(root)
	require.NoError(t, err)
	assert.Len(t, groups, 1)
}

func TestSearchRootNodes_RejectsPredicateCycles(t *testing.T) {
	const input = `
@prefix : <urn:uuid:31313131-3131-4131-8131-313131313131#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix rdfs: <http://www.w3.org/2000/01/rdf-schema#> .
@prefix sso: <http://ontology.semanticstep.net/sso#> .
<urn:uuid:31313131-3131-4131-8131-313131313131> a owl:Ontology .
:part a sso:Part ; :a :helper .
:helper a owl:Thing .
`
	for name, cycle := range map[string]string{
		"self": ":a rdfs:subPropertyOf :a .",
		"pair": ":a rdfs:subPropertyOf :b . :b rdfs:subPropertyOf :a .",
	} {
		t.Run(name, func(t *testing.T) {
			stage, root := readTurtle(t, input+cycle)
			_, err := SearchRootNodes(root)
			require.ErrorContains(t, err, "cyclic rdfs:subPropertyOf")
			assert.Len(t, stage.NamedGraphs(), 1)
		})
	}
}

func TestExtractImportedGraphs_ReservesPartRootAcrossMereology(t *testing.T) {
	const input = `
@prefix : <urn:uuid:29292929-2929-4929-8929-292929292929#> .
@prefix lci: <http://ontology.semanticstep.net/lci#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix rdfs: <http://www.w3.org/2000/01/rdf-schema#> .
@prefix sso: <http://ontology.semanticstep.net/sso#> .

<urn:uuid:29292929-2929-4929-8929-292929292929> a owl:Ontology .
:parent a sso:Part_AssemblyDesign ;
  :usage :occurrence .
:usage a owl:ObjectProperty ;
  rdfs:subPropertyOf sso:nextAssemblyOccurrenceUsage .
:occurrence a sso:SingleOccurrence ;
  lci:isDefinedBy :child .
:child a sso:Part_AssemblyDesign ;
  lci:hasPart :childData ;
  sso:nextAssemblyOccurrenceUsage :grandchildOccurrence .
:childData a lci:Individual .
:grandchildOccurrence a sso:SingleOccurrence ;
  lci:isDefinedBy :grandchild .
:grandchild a sso:Part_PartDesign .
RELATION
`
	tests := []struct {
		name     string
		relation string
	}{
		{name: "hasPart", relation: ":parent lci:hasPart :child ."},
		{name: "partOf", relation: ":child lci:partOf :parent . :grandchild lci:partOf :child ."},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, root := readTurtle(t, strings.Replace(input, "RELATION", test.relation, 1))
			parent := mustNode(t, root, "parent")
			child := mustNode(t, root, "child")
			childData := mustNode(t, root, "childData")
			grandchild := mustNode(t, root, "grandchild")
			extractGraph(t, root)

			assert.Equal(t, root.IRI(), parent.OwningGraph().IRI())
			assert.NotEqual(t, root.IRI(), child.OwningGraph().IRI())
			assert.Equal(t, child.OwningGraph().IRI(), childData.OwningGraph().IRI())
			assert.Contains(t, directImportIRIs(root), child.OwningGraph().IRI())
			assert.NotContains(t, directImportIRIs(root), grandchild.OwningGraph().IRI())
			assert.Contains(t, directImportIRIs(child.OwningGraph()), grandchild.OwningGraph().IRI())
		})
	}
}

func TestSearchRootNodes_GeometryGraphIDsUseContextIdentity(t *testing.T) {
	const input = `
@prefix : <urn:uuid:14141414-1414-4414-8414-141414141414#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix rep: <http://ontology.semanticstep.net/rep#> .

<urn:uuid:14141414-1414-4414-8414-141414141414> a owl:Ontology .
:a a rep:GeometricRepresentationContext .
:bc a rep:Representation ; rep:contextOfItems :a .
:ab a rep:GeometricRepresentationContext .
:c a rep:Representation ; rep:contextOfItems :ab .
`
	_, root := readTurtle(t, input)

	groups, err := SearchRootNodes(root)
	require.NoError(t, err)
	require.Len(t, groups, 2)
	assert.NotEqual(t, groups[0].ID, groups[1].ID)
}

func TestExtractImportedGraphs_RetainsSemanticRootPart(t *testing.T) {
	const input = `
@prefix : <urn:uuid:15151515-1515-4515-8515-151515151515#> .
@prefix lci: <http://ontology.semanticstep.net/lci#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix rdfs: <http://www.w3.org/2000/01/rdf-schema#> .
@prefix rep: <http://ontology.semanticstep.net/rep#> .
@prefix sso: <http://ontology.semanticstep.net/sso#> .

<urn:uuid:15151515-1515-4515-8515-151515151515> a owl:Ontology .
:organization a lci:Organization .
:rootPart a sso:Part_AssemblyDesign ;
  sso:definingGeometry :rootRepresentation ;
  :usage :occurrence .
:usage a owl:ObjectProperty ;
  sso:contextDependentShapeRepresentation :shapeLink ;
  rdfs:subPropertyOf sso:nextAssemblyOccurrenceUsage .
:occurrence a sso:SingleOccurrence ;
  lci:isDefinedBy :childPart .

:childPart a sso:Part_PartDesign ;
  sso:definingGeometry :childRepresentation .

:rootContext a rep:GeometricRepresentationContext ;
  rep:globalUncertainty :uncertainty .
:uncertainty a rep:UncertaintyMeasureWithUnit .
:rootRepresentation a rep:ShapeRepresentation ;
  rep:contextOfItems :rootContext ;
  :shapeLink :childRepresentation .
:shapeLink a owl:ObjectProperty ;
  rdfs:subPropertyOf rep:shapeRepresentationRelationshipWithPlacementTransformation .

:childContext a rep:GeometricRepresentationContext .
:childRepresentation a rep:AdvancedBrepShapeRepresentation ;
  rep:contextOfItems :childContext ;
  rep:item :solid .
:solid a rep:ManifoldSolidBrep .
`
	stage, root := readTurtle(t, input)
	organization := mustNode(t, root, "organization")
	rootPart := mustNode(t, root, "rootPart")
	occurrence := mustNode(t, root, "occurrence")
	childPart := mustNode(t, root, "childPart")
	rootContext := mustNode(t, root, "rootContext")
	uncertainty := mustNode(t, root, "uncertainty")
	childContext := mustNode(t, root, "childContext")
	extractGraph(t, root)

	assert.Equal(t, root.IRI(), rootPart.OwningGraph().IRI())
	assert.Equal(t, root.IRI(), organization.OwningGraph().IRI())
	assert.Equal(t, root.IRI(), occurrence.OwningGraph().IRI())
	assert.NotEqual(t, root.IRI(), childPart.OwningGraph().IRI())
	assert.NotEqual(t, root.IRI(), rootContext.OwningGraph().IRI())
	assert.Equal(t, rootContext.OwningGraph().IRI(), uncertainty.OwningGraph().IRI())
	assert.NotEqual(t, rootContext.OwningGraph().IRI(), childContext.OwningGraph().IRI())
	assert.Contains(t, directImportIRIs(root), childPart.OwningGraph().IRI())
	assert.Contains(t, directImportIRIs(root), rootContext.OwningGraph().IRI())
	assert.Contains(t, directImportIRIs(childPart.OwningGraph()), childContext.OwningGraph().IRI())
	assert.Len(t, stage.NamedGraphs(), 4)
}

func TestExtractImportedGraphs_DoesNotMoveReferencedVocabularyNodes(t *testing.T) {
	const input = `
@prefix : <urn:uuid:16161616-1616-4616-8616-161616161616#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix qau: <http://ontology.semanticstep.net/qau#> .
@prefix rep: <http://ontology.semanticstep.net/rep#> .

<urn:uuid:16161616-1616-4616-8616-161616161616> a owl:Ontology .
:context a rep:GeometricRepresentationContext ,
    rep:GlobalUncertaintyAssignedContext ,
    rep:GlobalUnitAssignedContext ;
  rep:globalUncertainty :uncertainty ;
  rep:globalUnit qau:milliMetre .
:uncertainty a qau:Length , rep:UncertaintyMeasureWithUnit ;
  qau:milliMetre 1e-07 .
`
	stage, root := readTurtle(t, input)
	uncertainty := mustNode(t, root, "uncertainty")
	var milliMetre sst.IBNode
	require.NoError(t, uncertainty.ForAll(func(_ int, subject, predicate sst.IBNode, _ sst.Term) error {
		if subject == uncertainty && predicate.IRI() == sst.IRI("http://ontology.semanticstep.net/qau#milliMetre") {
			milliMetre = predicate
		}
		return nil
	}))
	require.NotNil(t, milliMetre)
	require.True(t, milliMetre.OwningGraph().IsReferenced())

	extractGraph(t, root)

	assert.Equal(t, sst.IRI("http://ontology.semanticstep.net/qau#milliMetre"), milliMetre.IRI())
	assert.True(t, milliMetre.OwningGraph().IsReferenced())
	for _, graph := range stage.NamedGraphs() {
		assert.Nil(t, graph.GetIRINodeByFragment("milliMetre"))
	}
}

func TestExtractImportedGraphs_GeometryOverridesPartTraversal(t *testing.T) {
	const input = `
@prefix : <urn:uuid:22222222-2222-4222-8222-222222222222#> .
@prefix lci: <http://ontology.semanticstep.net/lci#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix rdfs: <http://www.w3.org/2000/01/rdf-schema#> .
@prefix rep: <http://ontology.semanticstep.net/rep#> .
@prefix sso: <http://ontology.semanticstep.net/sso#> .

<urn:uuid:22222222-2222-4222-8222-222222222222> a owl:Ontology .
:part a sso:Part ;
  lci:hasPart :association , :representation .
:association a lci:Individual ;
  rdfs:seeAlso :representation ;
  :pdmPredicate :representation .
:context a rep:GeometricRepresentationContext .
:representation a rep:Representation ;
  rep:contextOfItems :context ;
  rep:item ( ( :founded :placement ) ) ;
  :geometryPredicate :placement .
:pdmPredicate a owl:ObjectProperty .
:geometryPredicate a owl:ObjectProperty ;
  :metadataPredicate :placement .
:metadataPredicate a owl:ObjectProperty .
:founded a rep:CompositeCurveSegment .
:placement a rep:Axis2Placement3D .
`
	_, root := readTurtle(t, input)
	part := mustNode(t, root, "part")
	association := mustNode(t, root, "association")
	context := mustNode(t, root, "context")
	representation := mustNode(t, root, "representation")
	founded := mustNode(t, root, "founded")
	placement := mustNode(t, root, "placement")
	pdmPredicate := mustNode(t, root, "pdmPredicate")
	geometryPredicate := mustNode(t, root, "geometryPredicate")
	metadataPredicate := mustNode(t, root, "metadataPredicate")

	collections := representationCollections(t, representation)
	require.Len(t, collections, 2)
	extractGraph(t, root)

	geometryGraph := context.OwningGraph()
	partGraph := part.OwningGraph()
	assert.NotEqual(t, geometryGraph, part.OwningGraph())
	assert.Equal(t, root.IRI(), partGraph.IRI())
	assert.Equal(t, partGraph, association.OwningGraph())
	assert.Equal(t, partGraph.IRI(), pdmPredicate.OwningGraph().IRI())
	assert.Equal(t, geometryGraph.IRI(), geometryPredicate.OwningGraph().IRI())
	assert.Equal(t, geometryGraph.IRI(), metadataPredicate.OwningGraph().IRI())
	for _, node := range append(collections, representation, founded, placement) {
		assert.Equal(t, geometryGraph, node.OwningGraph())
	}
	assert.NotContains(t, directImportIRIs(root), partGraph.IRI())
	assert.Contains(t, directImportIRIs(root), geometryGraph.IRI())
}

func TestExtractImportedGraphs_RejectsTargetCollisionBeforeMoving(t *testing.T) {
	const input = `
@prefix : <urn:uuid:26262626-2626-4626-8626-262626262626#> .
@prefix lci: <http://ontology.semanticstep.net/lci#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix rdfs: <http://www.w3.org/2000/01/rdf-schema#> .
@prefix sso: <http://ontology.semanticstep.net/sso#> .

<urn:uuid:26262626-2626-4626-8626-262626262626> a owl:Ontology .
:rootPart a sso:Part_AssemblyDesign ;
  :usage :occurrence .
:usage a owl:ObjectProperty ;
  rdfs:subPropertyOf sso:nextAssemblyOccurrenceUsage .
:occurrence a sso:SingleOccurrence ;
  lci:isDefinedBy :part .
:part a sso:Part_PartDesign .
`
	stage, root := readTurtle(t, input)
	part := mustNode(t, root, "part")
	predicateUsages, err := CollectNodeAsPredicateUsages(root)
	require.NoError(t, err)
	groups, err := SearchRootNodes(root)
	require.NoError(t, err)
	require.Len(t, groups, 2)
	var partGroup nodeGroup
	for _, group := range groups {
		if group.rootNode == part {
			partGroup = group
		}
	}
	require.NotNil(t, partGroup.rootNode)
	stage.CreateNamedGraph(sst.IRI(partGroup.ID.URN()))

	extractErr := ExtractImportedGraphs(root, groups, predicateUsages)
	require.ErrorContains(t, extractErr, "already exists")
	assert.Equal(t, root.IRI(), part.OwningGraph().IRI())
}

// One context holds the assembly and the solid; the component maps from one and relates to the other.
func TestExtractImportedGraphs_MergesContextsThatDependOnEachOther(t *testing.T) {
	const input = `
@prefix : <urn:uuid:23232323-2323-4323-8323-232323232323#> .
@prefix lci: <http://ontology.semanticstep.net/lci#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix rep: <http://ontology.semanticstep.net/rep#> .

<urn:uuid:23232323-2323-4323-8323-232323232323> a owl:Ontology .
:shared a rep:GeometricRepresentationContext .
:representation_assembly a rep:ShapeRepresentation ;
  rep:contextOfItems :shared ;
  rep:item :mapped, :mapped_other .
:mapped a rep:MappedItem ;
  rep:mappingSource :map .
:map a rep:RepresentationMap ;
  rep:mappedRepresentation :representation_component ;
  rep:mappingOrigin :origin .
:representation_solid a rep:AdvancedBrepShapeRepresentation ;
  rep:contextOfItems :shared .
:component a rep:GeometricRepresentationContext .
:representation_component a rep:ShapeRepresentation ;
  rep:contextOfItems :component ;
  rep:item :origin ;
  lci:hasPart :representation_solid .
:origin a rep:Axis2Placement3D .
:mapped_other a rep:MappedItem ;
  rep:mappingSource :map_other .
:map_other a rep:RepresentationMap ;
  rep:mappedRepresentation :representation_other .
:other a rep:GeometricRepresentationContext .
:representation_other a rep:ShapeRepresentation ;
  rep:contextOfItems :other .
`
	contexts := []string{"shared", "component", "other"}
	var first string
	for _, order := range permutations(len(contexts)) {
		stage, root := readTurtle(t, input)
		shared, component, other := mustNode(t, root, "shared"), mustNode(t, root, "component"), mustNode(t, root, "other")
		predicateUsages, err := CollectNodeAsPredicateUsages(root)
		require.NoError(t, err)
		groups := searchContexts(t, root, contexts[order[0]], contexts[order[1]], contexts[order[2]])
		scenario := fmt.Sprintf("processed %s, %s, %s", contexts[order[0]], contexts[order[1]], contexts[order[2]])
		require.NoError(t, ExtractImportedGraphs(root, groups, predicateUsages), scenario)

		assert.Equal(t, shared.OwningGraph().IRI(), component.OwningGraph().IRI(), scenario)
		assert.NotEqual(t, shared.OwningGraph().IRI(), other.OwningGraph().IRI(), scenario)
		assert.Equal(t, []sst.IRI{other.OwningGraph().IRI()}, directImportIRIs(shared.OwningGraph()), scenario)
		assert.Len(t, stage.NamedGraphs(), 3, scenario)
		assert.Empty(t, unreachableReferences(stage), scenario)
		written := writeGraphs(t, stage)
		if first == "" {
			first = written
		}
		assert.Equal(t, first, written, scenario)
	}
}

func TestExtractImportedGraphs_DuplicatesSharedRepresentationItems(t *testing.T) {
	const input = `
@prefix : <urn:uuid:27272727-2727-4727-8727-272727272727#> .
@prefix lci: <http://ontology.semanticstep.net/lci#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix rep: <http://ontology.semanticstep.net/rep#> .

<urn:uuid:27272727-2727-4727-8727-272727272727> a owl:Ontology .
:contextA a rep:GeometricRepresentationContext .
:representationA a rep:Representation ;
  rep:contextOfItems :contextA ;
  rep:item :sharedPlacement , ( :beforeA :sharedPlacement :afterA ) .
:contextB a rep:GeometricRepresentationContext .
:representationB a rep:Representation ;
  rep:contextOfItems :contextB ;
  rep:item :sharedPlacement , ( :beforeB :sharedPlacement :afterB ) .
:beforeA a rep:CartesianPoint .
:afterA a rep:CartesianPoint .
:beforeB a rep:CartesianPoint .
:afterB a rep:CartesianPoint .
:sharedPlacement a rep:Axis2Placement3D ;
  lci:hasPart :sharedPoint .
:sharedPoint a rep:CartesianPoint ;
  rep:coordinates ( 1.0e0 -2.0e0 3.5e0 ) .
`
	stage, root := readTurtle(t, input)
	contextA := mustNode(t, root, "contextA")
	contextB := mustNode(t, root, "contextB")
	representationA := mustNode(t, root, "representationA")
	representationB := mustNode(t, root, "representationB")
	sharedPlacement := mustNode(t, root, "sharedPlacement")
	sharedPoint := mustNode(t, root, "sharedPoint")
	extractGraph(t, root)

	geometryA := contextA.OwningGraph()
	geometryB := contextB.OwningGraph()
	placementA := mustNode(t, geometryA, sharedPlacement.Fragment())
	placementB := mustNode(t, geometryB, sharedPlacement.Fragment())
	pointA := mustNode(t, geometryA, sharedPoint.Fragment())
	pointB := mustNode(t, geometryB, sharedPoint.Fragment())
	for _, point := range []sst.IBNode{pointA, pointB} {
		coordinates := point.GetObjects(rep.Coordinates)
		require.Len(t, coordinates, 1)
		collection, ok := coordinates[0].(sst.LiteralCollection)
		require.True(t, ok)
		var values []sst.Literal
		collection.ForMembers(func(_ int, value sst.Literal) { values = append(values, value) })
		assert.Equal(t, []sst.Literal{sst.Double(1), sst.Double(-2), sst.Double(3.5)}, values)
	}

	assert.Contains(t, representationA.GetObjects(rep.Item), placementA)
	assert.Contains(t, representationB.GetObjects(rep.Item), placementB)
	assert.Contains(t, placementA.GetObjects(lci.HasPart), pointA)
	assert.Contains(t, placementB.GetObjects(lci.HasPart), pointB)
	for i, representation := range []sst.IBNode{representationA, representationB} {
		graph := representation.OwningGraph()
		suffix := []string{"A", "B"}[i]
		collections := representationCollections(t, representation)
		require.Len(t, collections, 1)
		var members []sst.IRI
		collections[0].(sst.TermCollection).ForMembers(func(_ int, member sst.Term) {
			members = append(members, member.(sst.IBNode).IRI())
		})
		assert.Equal(t, []sst.IRI{
			mustNode(t, graph, "before"+suffix).IRI(), mustNode(t, graph, "sharedPlacement").IRI(),
			mustNode(t, graph, "after"+suffix).IRI(),
		}, members)
	}
	assert.Empty(t, geometryA.DirectImports())
	assert.Empty(t, geometryB.DirectImports())
	assert.Len(t, stage.NamedGraphs(), 3)
}

// Contexts are searched in a fixed order, so each shared item has a known owner, then
// processed in every order: each context must end up holding its own copy of the
// geometry it uses, never a reference into another context.
func TestExtractImportedGraphs_CopiesSharedGeometryInAnyOrder(t *testing.T) {
	const prefixes = `
@prefix : <urn:uuid:28282828-2828-4828-8828-282828282828#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix rep: <http://ontology.semanticstep.net/rep#> .

<urn:uuid:28282828-2828-4828-8828-282828282828> a owl:Ontology .
`
	context := func(name, item string) string {
		return fmt.Sprintf(`
:%[1]s a rep:GeometricRepresentationContext .
:representation_%[1]s a rep:Representation ;
  rep:contextOfItems :%[1]s ;
  rep:item :%[2]s .
`, name, item)
	}
	for _, c := range []struct {
		name     string
		input    string
		searched []string
		holds    map[string][]string
	}{{
		// The consumer copies the owner's placement, whose axis is owned by a third context.
		name: "placement axis",
		input: context("axisOwner", "axis") + context("owner", "placement") + context("consumer", "placement") + `
:placement a rep:Axis2Placement3D ;
  rep:axis :axis .
:axis a rep:Direction ;
  rep:directionRatios ( 0.0e0 0.0e0 1.0e0 ) .
`,
		searched: []string{"axisOwner", "owner", "consumer"},
		holds: map[string][]string{
			"axisOwner": {"axis"}, "owner": {"placement", "axis"}, "consumer": {"placement", "axis"},
		},
	}, {
		// The owner's polyline lists a point owned by a third context.
		name: "polyline member",
		input: context("pointOwner", "shared") + context("owner", "polyline") + context("consumer", "polyline") + `
:polyline a rep:Polyline ;
  rep:points ( :shared :own ) .
:shared a rep:CartesianPoint .
:own a rep:CartesianPoint .
`,
		searched: []string{"pointOwner", "owner", "consumer"},
		holds: map[string][]string{
			"pointOwner": {"shared"}, "owner": {"polyline", "shared", "own"},
			"consumer": {"polyline", "shared", "own"},
		},
	}, {
		// The owner's line reaches a vector in a third context and its direction in a fourth.
		name: "chain across four contexts",
		input: context("directionOwner", "direction") + context("vectorOwner", "vector") +
			context("owner", "line") + context("consumer", "line") + `
:line a rep:Line ;
  rep:dir :vector .
:vector a rep:Vector ;
  rep:orientation :direction .
:direction a rep:Direction ;
  rep:directionRatios ( 1.0e0 0.0e0 0.0e0 ) .
`,
		searched: []string{"directionOwner", "vectorOwner", "owner", "consumer"},
		holds: map[string][]string{
			"directionOwner": {"direction"}, "vectorOwner": {"vector", "direction"},
			"owner": {"line", "vector", "direction"}, "consumer": {"line", "vector", "direction"},
		},
	}} {
		t.Run(c.name, func(t *testing.T) {
			for _, order := range permutations(len(c.searched)) {
				_, root := readTurtle(t, prefixes+c.input)
				predicateUsages, err := CollectNodeAsPredicateUsages(root)
				require.NoError(t, err)
				groups := searchContexts(t, root, c.searched...)
				ordered := make([]nodeGroup, 0, len(groups))
				for _, i := range order {
					ordered = append(ordered, groups[i])
				}
				require.NoError(t, ExtractImportedGraphs(root, ordered, predicateUsages))

				for name, fragments := range c.holds {
					graph := groups[slices.Index(c.searched, name)].rootNode.OwningGraph()
					assert.Empty(t, graph.DirectImports(), "%s in order %v", name, order)
					for _, fragment := range fragments {
						assertHoldsGeometry(t, graph, fragment, fmt.Sprintf("%s in order %v", name, order))
					}
				}
			}
		})
	}
}

// The assembly's Representation refers to the component's, so the assembly imports the component.
// Whichever context is found or processed first, the split must come out the same.
func TestExtractImportedGraphs_SplitsSharedDataAlikeInAnyOrder(t *testing.T) {
	const prefixes = `
@prefix : <urn:uuid:32323232-3232-4232-8232-323232323232#> .
@prefix lci: <http://ontology.semanticstep.net/lci#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix qau: <http://ontology.semanticstep.net/qau#> .
@prefix rdf: <http://www.w3.org/1999/02/22-rdf-syntax-ns#> .
@prefix rdfs: <http://www.w3.org/2000/01/rdf-schema#> .
@prefix rep: <http://ontology.semanticstep.net/rep#> .

<urn:uuid:32323232-3232-4232-8232-323232323232> a owl:Ontology .
:assembly a rep:GeometricRepresentationContext %[1]s .
:representation_assembly a rep:Representation ;
  rep:contextOfItems :assembly ;
  lci:hasPart :representation_component %[2]s .
:component a rep:GeometricRepresentationContext %[1]s .
:representation_component a rep:Representation ;
  rep:contextOfItems :component %[2]s .
`
	const transformation = `
:origin a rep:Axis2Placement3D ;
  rdfs:seeAlso :placement .
:placement a rep:Axis2Placement3D .
:transformation a rdf:Statement ;
  rdf:subject :origin ;
  rdf:predicate rdfs:seeAlso ;
  rdf:object :placement ;
  rdfs:label "transformation" .
`
	for _, c := range []struct {
		name  string
		input string
		holds []string
	}{{
		// An uncertainty is not a RepresentationItem; both context roots reference it.
		name: "uncertainty",
		input: fmt.Sprintf(prefixes, "; rep:globalUncertainty :uncertainty", "") + `
:uncertainty a qau:Length ;
  rdfs:label "accuracy" .
`,
		holds: []string{"uncertainty"},
	}, {
		// Nothing references the Reifier of the shared placement's Triple.
		name:  "reifier of a shared item",
		input: fmt.Sprintf(prefixes, "", "; rep:item :origin") + transformation,
		holds: []string{"origin", "placement", "transformation"},
	}, {
		// The component's relationship uses the Reifier, which the assembly may own.
		name: "reifier used by the other context",
		input: fmt.Sprintf(prefixes, "", "; rep:item :origin") + transformation + `
:relationship a rdf:Statement ;
  rdf:subject :representation_component ;
  rdf:predicate rdfs:label ;
  rdf:object "relationship" ;
  rep:transformationOperator :transformation .
`,
		holds: []string{"origin", "placement", "transformation"},
	}, {
		// A colour is no RepresentationItem, yet both contexts' geometry needs it.
		name: "data an item references",
		input: fmt.Sprintf(prefixes, "", "; rep:item :styled") + `
:styled a rep:StyledItem ;
  rdfs:seeAlso :colour .
:colour a lci:Individual ;
  rdfs:label "red" .
`,
		holds: []string{"styled", "colour"},
	}, {
		// The Reifier's subject is no RepresentationItem, but is copied with the item that references it.
		name: "reifier of data an item references",
		input: fmt.Sprintf(prefixes, "", "; rep:item :styled") + `
:styled a rep:StyledItem ;
  rdfs:seeAlso :colour .
:colour a lci:Individual ;
  rdfs:seeAlso :shade .
:shade a lci:Individual .
:note a rdf:Statement ;
  rdf:subject :colour ;
  rdf:predicate rdfs:seeAlso ;
  rdf:object :shade ;
  rdfs:label "note" .
`,
		holds: []string{"styled", "colour", "shade", "note"},
	}, {
		// The component's reference to that Reifier is pointed at its own copy, not imported.
		name: "reifier of item data used by the other context",
		input: fmt.Sprintf(prefixes, "", "; rep:item :styled") + `
:styled a rep:StyledItem ;
  rdfs:seeAlso :colour .
:colour a lci:Individual ;
  rdfs:seeAlso :shade .
:shade a lci:Individual .
:note a rdf:Statement ;
  rdf:subject :colour ;
  rdf:predicate rdfs:seeAlso ;
  rdf:object :shade ;
  rdfs:label "note" .
:relationship a rdf:Statement ;
  rdf:subject :representation_component ;
  rdf:predicate rdfs:label ;
  rdf:object "relationship" ;
  rep:transformationOperator :note .
`,
		holds: []string{"styled", "colour", "shade", "note"},
	}} {
		t.Run(c.name, func(t *testing.T) {
			contexts := []string{"assembly", "component"}
			var first string
			for _, searched := range permutations(len(contexts)) {
				for _, order := range permutations(len(contexts)) {
					stage, root := readTurtle(t, c.input)
					assemblyContext, componentContext := mustNode(t, root, "assembly"), mustNode(t, root, "component")
					predicateUsages, err := CollectNodeAsPredicateUsages(root)
					require.NoError(t, err)
					groups := searchContexts(t, root, contexts[searched[0]], contexts[searched[1]])
					ordered := []nodeGroup{groups[order[0]], groups[order[1]]}
					scenario := fmt.Sprintf("found %s first, processed %s first",
						groups[0].rootNode.Fragment(), ordered[0].rootNode.Fragment())
					require.NoError(t, ExtractImportedGraphs(root, ordered, predicateUsages), scenario)

					assembly, component := assemblyContext.OwningGraph(), componentContext.OwningGraph()
					assert.Equal(t, []sst.IRI{component.IRI()}, directImportIRIs(assembly), scenario)
					assert.Empty(t, component.DirectImports(), scenario)
					for _, graph := range []sst.NamedGraph{assembly, component} {
						for _, fragment := range c.holds {
							assertHoldsGeometry(t, graph, fragment, scenario)
						}
					}
					assert.Empty(t, unreachableReferences(stage), scenario)
					written := writeGraphs(t, stage)
					if first == "" {
						first = written
					}
					assert.Equal(t, first, written, scenario)
				}
			}
		})
	}
}

// A map is no item of the Representations using it: it stays with the Representation it maps, origin included.
func TestExtractImportedGraphs_KeepsRepresentationMapWithItsMappedRepresentation(t *testing.T) {
	const input = `
@prefix : <urn:uuid:36363636-3636-4636-8636-363636363636#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix rep: <http://ontology.semanticstep.net/rep#> .

<urn:uuid:36363636-3636-4636-8636-363636363636> a owl:Ontology .
:assembly a rep:GeometricRepresentationContext .
:representation_assembly a rep:ShapeRepresentation ;
  rep:contextOfItems :assembly ;
  rep:item :mapped .
:mapped a rep:MappedItem ;
  rep:mappingSource :map ;
  rep:mappingTarget :target .
:target a rep:Axis2Placement3D .
:other a rep:GeometricRepresentationContext .
:representation_other a rep:ShapeRepresentation ;
  rep:contextOfItems :other ;
  rep:item :mapped_other .
:mapped_other a rep:MappedItem ;
  rep:mappingSource :map ;
  rep:mappingTarget :target_other .
:target_other a rep:Axis2Placement3D .
:map a rep:RepresentationMap ;
  rep:mappedRepresentation :representation_component ;
  rep:mappingOrigin :origin .
:component a rep:GeometricRepresentationContext .
:representation_component a rep:ShapeRepresentation ;
  rep:contextOfItems :component ;
  rep:item :origin .
:origin a rep:Axis2Placement3D .
`
	contexts := []string{"assembly", "other", "component"}
	var first string
	for _, searched := range permutations(len(contexts)) {
		for _, order := range permutations(len(contexts)) {
			stage, root := readTurtle(t, input)
			assemblyContext := mustNode(t, root, "assembly")
			otherContext := mustNode(t, root, "other")
			componentContext := mustNode(t, root, "component")
			predicateUsages, err := CollectNodeAsPredicateUsages(root)
			require.NoError(t, err)
			groups := searchContexts(t, root, contexts[searched[0]], contexts[searched[1]], contexts[searched[2]])
			ordered := []nodeGroup{groups[order[0]], groups[order[1]], groups[order[2]]}
			scenario := fmt.Sprintf("found %s first, processed %s first",
				groups[0].rootNode.Fragment(), ordered[0].rootNode.Fragment())
			require.NoError(t, ExtractImportedGraphs(root, ordered, predicateUsages), scenario)

			component := componentContext.OwningGraph()
			assert.NotNil(t, component.GetIRINodeByFragment("map"), scenario)
			assert.NotNil(t, component.GetIRINodeByFragment("origin"), scenario)
			assert.Empty(t, component.DirectImports(), scenario)
			for _, user := range []sst.NamedGraph{assemblyContext.OwningGraph(), otherContext.OwningGraph()} {
				assert.Nil(t, user.GetIRINodeByFragment("map"), scenario)
				assert.Nil(t, user.GetIRINodeByFragment("origin"), scenario)
				assert.Equal(t, []sst.IRI{component.IRI()}, directImportIRIs(user), scenario)
			}
			assert.Empty(t, unreachableReferences(stage), scenario)
			written := writeGraphs(t, stage)
			if first == "" {
				first = written
			}
			assert.Equal(t, first, written, scenario)
		}
	}
}

// Where the mapped Representation names no geometry context, the map is placed as the shape of the link allows.
func TestExtractImportedGraphs_PlacesRepresentationMapByHowItsContextIsKnown(t *testing.T) {
	const users = `
@prefix : <urn:uuid:39393939-3939-4939-8939-393939393939#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix rep: <http://ontology.semanticstep.net/rep#> .

<urn:uuid:39393939-3939-4939-8939-393939393939> a owl:Ontology .
:assembly a rep:GeometricRepresentationContext .
:representation_assembly a rep:ShapeRepresentation ;
  rep:contextOfItems :assembly ;
  rep:item :mapped .
:mapped a rep:MappedItem ;
  rep:mappingSource :map ;
  rep:mappingTarget :target .
:target a rep:Axis2Placement3D .
:other a rep:GeometricRepresentationContext .
:representation_other a rep:ShapeRepresentation ;
  rep:contextOfItems :other ;
  rep:item :mapped_other .
:mapped_other a rep:MappedItem ;
  rep:mappingSource :map ;
  rep:mappingTarget :target_other .
:target_other a rep:Axis2Placement3D .
:map a rep:RepresentationMap ;
  rep:mappedRepresentation :representation_component ;
  rep:mappingOrigin :origin .
:origin a rep:Axis2Placement3D .
`
	for _, c := range []struct {
		name      string
		input     string
		contexts  []string
		mapWith   []string // contexts whose NamedGraph holds the map or its copy
		reachable bool     // also alike in every order; a root Representation naming a shared item is not
	}{{
		// The P21 import leaves a Representation of a type it does not know without any Triple.
		name:      "mapped Representation without context",
		input:     users,
		contexts:  []string{"assembly", "other"},
		mapWith:   []string{"assembly", "other"},
		reachable: true,
	}, {
		name: "mapped Representation in a plain context",
		input: users + `
:component a rep:RepresentationContext .
:representation_component a rep:ShapeRepresentation ;
  rep:contextOfItems :component ;
  rep:item :origin .
`,
		contexts: []string{"assembly", "other"},
		mapWith:  []string{"assembly", "other"},
	}, {
		name: "context listing its Representations",
		input: users + `
:component a rep:GeometricRepresentationContext ;
  rep:representationsInContext ( :representation_component ) .
:representation_component a rep:ShapeRepresentation ;
  rep:item :origin .
`,
		contexts:  []string{"assembly", "other", "component"},
		mapWith:   []string{"component"},
		reachable: true,
	}} {
		t.Run(c.name, func(t *testing.T) {
			var first string
			for _, searched := range permutations(len(c.contexts)) {
				for _, order := range permutations(len(c.contexts)) {
					stage, root := readTurtle(t, c.input)
					nodes := map[string]sst.IBNode{}
					for _, context := range c.contexts {
						nodes[context] = mustNode(t, root, context)
					}
					predicateUsages, err := CollectNodeAsPredicateUsages(root)
					require.NoError(t, err)
					found := make([]string, len(searched))
					for i, s := range searched {
						found[i] = c.contexts[s]
					}
					groups := searchContexts(t, root, found...)
					ordered := make([]nodeGroup, len(order))
					for i, o := range order {
						ordered[i] = groups[o]
					}
					scenario := fmt.Sprintf("found %v, processed %v", searched, order)
					require.NoError(t, ExtractImportedGraphs(root, ordered, predicateUsages), scenario)

					for _, context := range c.contexts {
						holds := nodes[context].OwningGraph().GetIRINodeByFragment("map") != nil
						assert.Equal(t, slices.Contains(c.mapWith, context), holds, "%s holds the map: %s", context, scenario)
					}
					if !c.reachable {
						continue
					}
					assert.Empty(t, unreachableReferences(stage), scenario)
					written := writeGraphs(t, stage)
					if first == "" {
						first = written
					}
					assert.Equal(t, first, written, scenario)
				}
			}
		})
	}
}

// With one context, the mapping Representation, the map and the mapped Representation share one NamedGraph.
func TestExtractImportedGraphs_KeepsMappingWithinOneContextTogether(t *testing.T) {
	const input = `
@prefix : <urn:uuid:38383838-3838-4838-8838-383838383838#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix rep: <http://ontology.semanticstep.net/rep#> .

<urn:uuid:38383838-3838-4838-8838-383838383838> a owl:Ontology .
:context a rep:GeometricRepresentationContext .
:representation_mapping a rep:ShapeRepresentation ;
  rep:contextOfItems :context ;
  rep:item :mapped .
:mapped a rep:MappedItem ;
  rep:mappingSource :map ;
  rep:mappingTarget :target .
:target a rep:Axis2Placement3D .
:map a rep:RepresentationMap ;
  rep:mappedRepresentation :representation_mapped ;
  rep:mappingOrigin :origin .
:representation_mapped a rep:ShapeRepresentation ;
  rep:contextOfItems :context ;
  rep:item :origin .
:origin a rep:Axis2Placement3D .
`
	stage, root := readTurtle(t, input)
	context := mustNode(t, root, "context")
	predicateUsages, err := CollectNodeAsPredicateUsages(root)
	require.NoError(t, err)
	require.NoError(t, ExtractImportedGraphs(root, searchContexts(t, root, "context"), predicateUsages))

	graph := context.OwningGraph()
	assert.NotEqual(t, root.IRI(), graph.IRI())
	for _, fragment := range []string{"representation_mapping", "mapped", "target", "map", "representation_mapped", "origin"} {
		assert.NotNil(t, graph.GetIRINodeByFragment(fragment), fragment)
	}
	assert.Empty(t, graph.DirectImports())
	assert.Empty(t, unreachableReferences(stage))
}

// A Part reaches the point too, but taking it would make the context import the Part that imports it.
func TestExtractImportedGraphs_GeometryClaimsItemsBeforeParts(t *testing.T) {
	const input = `
@prefix : <urn:uuid:37373737-3737-4737-8737-373737373737#> .
@prefix lci: <http://ontology.semanticstep.net/lci#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix rdfs: <http://www.w3.org/2000/01/rdf-schema#> .
@prefix rep: <http://ontology.semanticstep.net/rep#> .
@prefix sso: <http://ontology.semanticstep.net/sso#> .

<urn:uuid:37373737-3737-4737-8737-373737373737> a owl:Ontology .
:assembly a sso:Part_AssemblyDesign ;
  lci:hasPart :occurrence .
:occurrence a sso:SingleOccurrence ;
  lci:isDefinedBy :part .
:part a sso:Part_PartDesign ;
  sso:definingGeometry :shape ;
  rdfs:seeAlso :point .
:context a rep:GeometricRepresentationContext .
:shape a rep:ShapeRepresentation ;
  rep:contextOfItems :context ;
  rep:item :placement .
:placement a rep:Axis2Placement3D ;
  rdfs:seeAlso :point .
:point a rep:CartesianPoint .
`
	stage, root := readTurtle(t, input)
	part, context, point := mustNode(t, root, "part"), mustNode(t, root, "context"), mustNode(t, root, "point")
	extractGraph(t, root)

	assert.Equal(t, context.OwningGraph().IRI(), point.OwningGraph().IRI())
	assert.Equal(t, []sst.IRI{context.OwningGraph().IRI()}, directImportIRIs(part.OwningGraph()))
	assert.Empty(t, context.OwningGraph().DirectImports())
	assert.Empty(t, unreachableReferences(stage))
}

// unreachableReferences lists references to a node of a NamedGraph the referring one does not import.
func unreachableReferences(stage sst.Stage) []string {
	var unreachable []string
	for _, graph := range stage.NamedGraphs() {
		imported := map[sst.NamedGraph]bool{}
		pending := []sst.NamedGraph{graph}
		for len(pending) != 0 {
			next := pending[len(pending)-1]
			pending = pending[:len(pending)-1]
			if !imported[next] {
				imported[next] = true
				pending = append(pending, next.DirectImports()...)
			}
		}
		_ = graph.ForAllIBNodes(func(node sst.IBNode) error {
			return node.ForAll(func(_ int, subject, _ sst.IBNode, object sst.Term) error {
				target, ok := object.(sst.IBNode)
				if !ok || subject != node {
					return nil
				}
				if owner := target.OwningGraph(); owner != nil && !owner.IsReferenced() && !imported[owner] {
					unreachable = append(unreachable, fmt.Sprintf("%s -> %s", node.Fragment(), target.Fragment()))
				}
				return nil
			})
		})
	}
	return unreachable
}

// Parts keep their own property Representations apart, though one plain context joins them.
func TestExtractImportedGraphs_KeepsPartRepresentationsOfSharedContextApart(t *testing.T) {
	const input = `
@prefix : <urn:uuid:33333333-3333-4333-8333-333333333333#> .
@prefix lci: <http://ontology.semanticstep.net/lci#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix rdfs: <http://www.w3.org/2000/01/rdf-schema#> .
@prefix rep: <http://ontology.semanticstep.net/rep#> .
@prefix sso: <http://ontology.semanticstep.net/sso#> .

<urn:uuid:33333333-3333-4333-8333-333333333333> a owl:Ontology .
:assembly a sso:Part_AssemblyDesign ;
  lci:hasPart :occurrence_cable, :occurrence_cover .
:occurrence_cable a sso:SingleOccurrence ;
  lci:isDefinedBy :cable .
:occurrence_cover a sso:SingleOccurrence ;
  lci:isDefinedBy :cover .
:cable a sso:Part_PartDesign ;
  rdfs:seeAlso :notes_cable .
:cover a sso:Part_PartDesign ;
  rdfs:seeAlso :notes_cover .
:parameters a rep:RepresentationContext .
:notes_cable a rep:Representation ;
  rep:contextOfItems :parameters ;
  rep:item :note_cable .
:note_cable a rep:DescriptiveRepresentationItem .
:notes_cover a rep:Representation ;
  rep:contextOfItems :parameters ;
  rep:item :note_cover .
:note_cover a rep:DescriptiveRepresentationItem .
`
	parts := []string{"assembly", "cable", "cover"}
	var first string
	for _, order := range permutations(len(parts)) {
		stage, root := readTurtle(t, input)
		nodes := map[string]sst.IBNode{}
		for _, fragment := range []string{"cable", "cover", "parameters", "notes_cable", "note_cable", "notes_cover", "note_cover"} {
			nodes[fragment] = mustNode(t, root, fragment)
		}
		predicateUsages, err := CollectNodeAsPredicateUsages(root)
		require.NoError(t, err)
		groups := searchContexts(t, root, parts[order[0]], parts[order[1]], parts[order[2]])
		scenario := fmt.Sprintf("processed %s, %s, %s", parts[order[0]], parts[order[1]], parts[order[2]])
		require.NoError(t, ExtractImportedGraphs(root, groups, predicateUsages), scenario)

		cable, cover := nodes["cable"].OwningGraph(), nodes["cover"].OwningGraph()
		assert.NotEqual(t, cable.IRI(), cover.IRI(), scenario)
		assert.Equal(t, root.IRI(), nodes["parameters"].OwningGraph().IRI(), scenario)
		for _, fragment := range []string{"notes_cable", "note_cable"} {
			assert.Equal(t, cable.IRI(), nodes[fragment].OwningGraph().IRI(), "%s: %s", scenario, fragment)
		}
		for _, fragment := range []string{"notes_cover", "note_cover"} {
			assert.Equal(t, cover.IRI(), nodes[fragment].OwningGraph().IRI(), "%s: %s", scenario, fragment)
		}
		assert.Empty(t, cable.DirectImports(), scenario)
		assert.Empty(t, cover.DirectImports(), scenario)
		written := writeGraphs(t, stage)
		if first == "" {
			first = written
		}
		assert.Equal(t, first, written, scenario)
	}
}

func TestExtractImportedGraphs_RejectsCyclicAssemblyBeforeMoving(t *testing.T) {
	const input = `
@prefix : <urn:uuid:34343434-3434-4434-8434-343434343434#> .
@prefix lci: <http://ontology.semanticstep.net/lci#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix sso: <http://ontology.semanticstep.net/sso#> .

<urn:uuid:34343434-3434-4434-8434-343434343434> a owl:Ontology .
:top a sso:Part_AssemblyDesign ;
  sso:id "TOP" ;
  lci:hasPart :occurrence_frame .
:occurrence_frame a sso:SingleOccurrence ;
  lci:isDefinedBy :frame .
:frame a sso:Part_AssemblyDesign ;
  sso:id "FRAME" ;
  lci:hasPart :occurrence_bracket .
:occurrence_bracket a sso:SingleOccurrence ;
  lci:isDefinedBy :bracket .
:bracket a sso:Part_AssemblyDesign ;
  sso:id "BRACKET" ;
  lci:hasPart :occurrence_frame_again .
:occurrence_frame_again a sso:SingleOccurrence ;
  lci:isDefinedBy :frame .
`
	parts := []string{"top", "frame", "bracket"}
	for _, order := range permutations(len(parts)) {
		stage, root := readTurtle(t, input)
		predicateUsages, err := CollectNodeAsPredicateUsages(root)
		require.NoError(t, err)
		groups := searchContexts(t, root, parts[order[0]], parts[order[1]], parts[order[2]])
		err = ExtractImportedGraphs(root, groups, predicateUsages)
		require.ErrorIs(t, err, ErrCyclicAssembly)
		assert.EqualError(t, err, "cyclic assembly: BRACKET contains FRAME contains BRACKET")
		assert.Len(t, stage.NamedGraphs(), 1)
	}
}

// A blank node cannot be referred to from another NamedGraph, so it moves with what uses it.
func TestExtractImportedGraphs_KeepsBlankContextsWithTheirRepresentations(t *testing.T) {
	const input = `
@prefix : <urn:uuid:35353535-3535-4535-8535-353535353535#> .
@prefix lci: <http://ontology.semanticstep.net/lci#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix rdfs: <http://www.w3.org/2000/01/rdf-schema#> .
@prefix rep: <http://ontology.semanticstep.net/rep#> .
@prefix sso: <http://ontology.semanticstep.net/sso#> .

<urn:uuid:35353535-3535-4535-8535-353535353535> a owl:Ontology .
:assembly a sso:Part_AssemblyDesign ;
  lci:hasPart :occurrence .
:occurrence a sso:SingleOccurrence ;
  lci:isDefinedBy :cable .
:cable a sso:Part_PartDesign ;
  rdfs:seeAlso :notes ;
  sso:definingGeometry :shape .
:notes a rep:Representation ;
  rep:contextOfItems [ a rep:RepresentationContext ] .
:shape a rep:ShapeRepresentation ;
  rep:contextOfItems _:geometry .
_:geometry a rep:GeometricRepresentationContext .
`
	_, root := readTurtle(t, input)
	cable, notes, shape := mustNode(t, root, "cable"), mustNode(t, root, "notes"), mustNode(t, root, "shape")
	extractGraph(t, root)

	assert.NotEqual(t, root.IRI(), cable.OwningGraph().IRI())
	assert.Equal(t, cable.OwningGraph().IRI(), notes.OwningGraph().IRI())
	for _, representation := range []sst.IBNode{notes, shape} {
		contexts := representation.GetObjects(rep.ContextOfItems)
		require.Len(t, contexts, 1)
		assert.Equal(t, representation.OwningGraph().IRI(), contexts[0].(sst.IBNode).OwningGraph().IRI())
	}
}

// writeGraphs writes every NamedGraph of stage as Turtle, in IRI order, with generated prefix names made alike.
func writeGraphs(t *testing.T, stage sst.Stage) string {
	t.Helper()
	graphs := stage.NamedGraphs()
	slices.SortFunc(graphs, func(a, b sst.NamedGraph) int { return strings.Compare(a.IRI().String(), b.IRI().String()) })
	var written strings.Builder
	for _, graph := range graphs {
		require.NoError(t, graph.RdfWrite(&written, sst.RdfFormatTurtle))
	}
	return regexp.MustCompile(`ns\d+:`).ReplaceAllString(written.String(), "ns:")
}

// searchContexts groups the named contexts in this order; SearchRootNodes' order
// varies between reads, and the first context to reach a shared item owns it.
func searchContexts(t *testing.T, root sst.NamedGraph, contexts ...string) []nodeGroup {
	t.Helper()
	groupedNodes := map[sst.IBNode]int{}
	topPredicates := topPredicateCache{}
	var groups []nodeGroup
	for _, context := range contexts {
		var err error
		groups, err = appendGroups(root, mustNode(t, root, context), groups, groupedNodes, topPredicates)
		require.NoError(t, err)
	}
	return groups
}

func permutations(n int) [][]int {
	if n == 0 {
		return [][]int{{}}
	}
	var orders [][]int
	for _, order := range permutations(n - 1) {
		for i := 0; i <= len(order); i++ {
			orders = append(orders, slices.Insert(slices.Clone(order), i, n-1))
		}
	}
	return orders
}

// assertHoldsGeometry checks that graph has fragment and that every RepresentationItem
// it references, directly or as a collection member, is in graph too.
func assertHoldsGeometry(t *testing.T, graph sst.NamedGraph, fragment, context string) {
	t.Helper()
	node := graph.GetIRINodeByFragment(fragment)
	if !assert.NotNil(t, node, "%s holds %s", context, fragment) {
		return
	}
	_ = node.ForAll(func(_ int, subject, _ sst.IBNode, object sst.Term) error {
		if subject != node {
			return nil
		}
		objects := []sst.Term{object}
		if collection, ok := object.(sst.TermCollection); ok {
			objects = collection.Members()
		}
		for _, object := range objects {
			if item, ok := object.(sst.IBNode); ok && isRepresentationItem(item) {
				assert.Equal(t, graph, item.OwningGraph(), "%s: %s references %s", context, fragment, item.Fragment())
			}
		}
		return nil
	})
}

// Setting a collection's members again moves each member's link back to it and scans
// the member's Triples, so a collection holding no copied member must be left alone.
func TestRewriteGeometryReferences_LeavesUnchangedCollectionsAlone(t *testing.T) {
	const input = `
@prefix : <urn:uuid:29292929-2929-4929-8929-292929292929#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix rep: <http://ontology.semanticstep.net/rep#> .

<urn:uuid:29292929-2929-4929-8929-292929292929> a owl:Ontology .
:before rep:item :point .
:polyline rep:points ( :point :other ) .
:after rep:item :point .
:point a rep:CartesianPoint .
:copied a rep:CartesianPoint .
:copy a rep:CartesianPoint .
`
	_, root := readTurtle(t, input)
	point := mustNode(t, root, "point")
	points := mustNode(t, root, "polyline").GetObjects(rep.Points)
	require.Len(t, points, 1)
	collection := points[0].(sst.IBNode)
	links := func() []string {
		var links []string
		_ = point.ForAll(func(i int, subject, predicate sst.IBNode, _ sst.Term) error {
			from := "collection"
			if subject != collection {
				from = subject.Fragment()
			}
			links = append(links, fmt.Sprintf("%d %s %s", i, from, predicate.Fragment()))
			return nil
		})
		return links
	}
	before := links()

	group := &nodeGroup{group: map[sst.IBNode]struct{}{collection: {}}}
	rewriteGeometryReferences(group, map[sst.IBNode]sst.IBNode{
		mustNode(t, root, "copied"): mustNode(t, root, "copy"),
	})

	assert.Equal(t, before, links())
}

func TestExtractImportedGraphs_RootImportsUnreferencedGeometry(t *testing.T) {
	const input = `
@prefix : <urn:uuid:30303030-3030-4030-8030-303030303030#> .
@prefix lci: <http://ontology.semanticstep.net/lci#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix rep: <http://ontology.semanticstep.net/rep#> .
@prefix sso: <http://ontology.semanticstep.net/sso#> .
<urn:uuid:30303030-3030-4030-8030-303030303030> a owl:Ontology .
:part a sso:Part_PartDesign .
:contextA a rep:GeometricRepresentationContext .
:representationA a rep:Representation ;
  rep:contextOfItems :contextA ;
  lci:hasPart :representationB .
:contextB a rep:GeometricRepresentationContext .
:representationB a rep:Representation ; rep:contextOfItems :contextB .
`
	_, root := readTurtle(t, input)
	contextA := mustNode(t, root, "contextA")
	contextB := mustNode(t, root, "contextB")
	extractGraph(t, root)

	geometryA := contextA.OwningGraph()
	geometryB := contextB.OwningGraph()
	require.NotEqual(t, root, geometryA)
	require.NotEqual(t, root, geometryB)
	assert.Equal(t, []sst.IRI{geometryA.IRI()}, directImportIRIs(root))
	assert.Equal(t, []sst.IRI{geometryB.IRI()}, directImportIRIs(geometryA))
}

func TestExtractImportedGraphs_RootImportsUnreferencedGeometryWithoutRetainedPart(t *testing.T) {
	const input = `
@prefix : <urn:uuid:31313131-3131-4131-8131-313131313131#> .
@prefix lci: <http://ontology.semanticstep.net/lci#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix rdfs: <http://www.w3.org/2000/01/rdf-schema#> .
@prefix rep: <http://ontology.semanticstep.net/rep#> .
@prefix sso: <http://ontology.semanticstep.net/sso#> .
<urn:uuid:31313131-3131-4131-8131-313131313131> a owl:Ontology .
:occurrence a sso:SingleOccurrence ; lci:isDefinedBy :part .
:part a sso:Part_PartDesign .
:context a rep:GeometricRepresentationContext .
:representation a rep:Representation ;
  rep:contextOfItems :context ;
  rdfs:seeAlso :part .
`
	_, root := readTurtle(t, input)
	part := mustNode(t, root, "part")
	context := mustNode(t, root, "context")
	extractGraph(t, root)

	partGraph := part.OwningGraph()
	geometry := context.OwningGraph()
	require.NotEqual(t, root, partGraph)
	require.NotEqual(t, root, geometry)
	assert.Contains(t, directImportIRIs(root), geometry.IRI())
	assert.Equal(t, []sst.IRI{partGraph.IRI()}, directImportIRIs(geometry))
}

func TestExtractImportedGraphs_RejectsSharedBlankGeometry(t *testing.T) {
	const input = `
@prefix : <urn:uuid:28282828-2828-4828-8828-282828282828#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix rep: <http://ontology.semanticstep.net/rep#> .

<urn:uuid:28282828-2828-4828-8828-282828282828> a owl:Ontology .
:contextA a rep:GeometricRepresentationContext .
:representationA a rep:Representation ;
  rep:contextOfItems :contextA ;
  rep:item _:sharedPlacement .
:contextB a rep:GeometricRepresentationContext .
:representationB a rep:Representation ;
  rep:contextOfItems :contextB ;
  rep:item _:sharedPlacement .
_:sharedPlacement a rep:Axis2Placement3D .
`
	stage, root := readTurtle(t, input)
	contextA := mustNode(t, root, "contextA")
	contextB := mustNode(t, root, "contextB")

	predicateUsages, err := CollectNodeAsPredicateUsages(root)
	require.NoError(t, err)
	groups, err := SearchRootNodes(root)
	require.NoError(t, err)
	err = ExtractImportedGraphs(root, groups, predicateUsages)
	require.ErrorContains(t, err, "shared geometry node")

	// Planning must fail before any NamedGraph is created or IBNode is moved.
	assert.Len(t, stage.NamedGraphs(), 1)
	assert.Equal(t, root, contextA.OwningGraph())
	assert.Equal(t, root, contextB.OwningGraph())
}

func TestExtractImportedGraphs_LeavesAssociationOutsideGeometry(t *testing.T) {
	const input = `
@prefix : <urn:uuid:24242424-2424-4424-8424-242424242424#> .
@prefix lci: <http://ontology.semanticstep.net/lci#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix rdfs: <http://www.w3.org/2000/01/rdf-schema#> .
@prefix rep: <http://ontology.semanticstep.net/rep#> .

<urn:uuid:24242424-2424-4424-8424-242424242424> a owl:Ontology .
:context a rep:GeometricRepresentationContext .
:representation a rep:Representation ;
  rep:contextOfItems :context ;
  rdfs:seeAlso :association , [ a lci:Individual ] .
:association a lci:Individual .
`
	_, root := readTurtle(t, input)
	context := mustNode(t, root, "context")
	representation := mustNode(t, root, "representation")
	association := mustNode(t, root, "association")
	var blankAssociation sst.IBNode
	require.NoError(t, root.ForAllIBNodes(func(node sst.IBNode) error {
		if node.IsBlankNode() && !node.IsTermCollection() {
			blankAssociation = node
		}
		return nil
	}))
	require.NotNil(t, blankAssociation)

	extractGraph(t, root)

	assert.Equal(t, root.IRI(), association.OwningGraph().IRI())
	// A referenced blank node must remain in the same NamedGraph as its subject.
	assert.Equal(t, context.OwningGraph().IRI(), blankAssociation.OwningGraph().IRI())
	assert.Equal(t, context.OwningGraph().IRI(), representation.OwningGraph().IRI())
}

func TestExtractImportedGraphs_HandlesCollectionValuedContextLink(t *testing.T) {
	const input = `
@prefix : <urn:uuid:25252525-2525-4525-8525-252525252525#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix rep: <http://ontology.semanticstep.net/rep#> .

<urn:uuid:25252525-2525-4525-8525-252525252525> a owl:Ontology .
:context a rep:GeometricRepresentationContext ;
  rep:representationsInContext ( :representationA :representationB ) .
:representationA a rep:Representation .
:representationB a rep:Representation .
`
	_, root := readTurtle(t, input)
	context := mustNode(t, root, "context")
	representationA := mustNode(t, root, "representationA")
	representationB := mustNode(t, root, "representationB")
	extractGraph(t, root)

	assert.Equal(t, context.OwningGraph().IRI(), representationA.OwningGraph().IRI())
	assert.Equal(t, context.OwningGraph().IRI(), representationB.OwningGraph().IRI())
}

func TestRun_ReturnsMalformedTurtleError(t *testing.T) {
	inputDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(inputDir, "broken.ttl"), []byte("not Turtle"), 0o600))

	repo, err := sst.CreateLocalFlatRepository(filepath.Join(t.TempDir(), "repository"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, repo.Close()) })

	runErr := Run(repo, inputDir)
	require.Error(t, runErr)
}

func readTurtle(t *testing.T, input string) (sst.Stage, sst.NamedGraph) {
	t.Helper()
	stage, err := sst.RdfRead(
		bufio.NewReader(strings.NewReader(input)),
		sst.RdfFormatTurtle,
		sst.StrictHandler,
		sst.DefaultTriplexMode,
	)
	require.NoError(t, err)
	t.Cleanup(stage.Close)
	return stage, stage.NamedGraphs()[0]
}

func extractGraph(t *testing.T, root sst.NamedGraph) {
	t.Helper()
	predicateUsages, err := CollectNodeAsPredicateUsages(root)
	require.NoError(t, err)
	groups, err := SearchRootNodes(root)
	require.NoError(t, err)
	require.NoError(t, ExtractImportedGraphs(root, groups, predicateUsages))
}

func mustNode(t *testing.T, graph sst.NamedGraph, fragment string) sst.IBNode {
	t.Helper()
	node := graph.GetIRINodeByFragment(fragment)
	require.NotNil(t, node)
	return node
}

func representationCollections(t *testing.T, representation sst.IBNode) []sst.IBNode {
	t.Helper()
	collections := make([]sst.IBNode, 0, 2)
	var collect func(sst.Term)
	collect = func(term sst.Term) {
		if term.TermKind() != sst.TermKindTermCollection {
			return
		}
		collection, ok := term.(sst.TermCollection)
		require.True(t, ok)
		ibnode, ok := term.(sst.IBNode)
		require.True(t, ok)
		collections = append(collections, ibnode)
		collection.ForMembers(func(_ int, member sst.Term) { collect(member) })
	}
	require.NoError(t, representation.ForAll(func(_ int, subject, predicate sst.IBNode, object sst.Term) error {
		if subject == representation && predicate.Is(rep.Item) {
			collect(object)
		}
		return nil
	}))
	return collections
}

func directImportIRIs(graph sst.NamedGraph) []sst.IRI {
	imports := graph.DirectImports()
	iris := make([]sst.IRI, 0, len(imports))
	for _, imported := range imports {
		iris = append(iris, imported.IRI())
	}
	return iris
}

func TestDirectReferencesMatchSubjectReferencesNode(t *testing.T) {
	const input = `
@prefix : <urn:uuid:26262626-2626-4626-8626-262626262626#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix rep: <http://ontology.semanticstep.net/rep#> .

<urn:uuid:26262626-2626-4626-8626-262626262626> a owl:Ontology .
:context a rep:GeometricRepresentationContext ;
  rep:coordinateSpaceDimension 3 ;
  rep:representationsInContext :direct , ( :listed ( :nested ) ) .
:direct a rep:Representation .
:listed a rep:Representation .
:nested a rep:Representation .
:back a rep:Representation ;
  rep:contextOfItems :context ;
  rep:item :item .
:item a rep:Axis2Placement3D .
`
	_, root := readTurtle(t, input)
	context := mustNode(t, root, "context")
	references, err := directReferences(context)
	require.NoError(t, err)
	for _, fragment := range []string{"direct", "listed", "nested"} {
		assert.Contains(t, references, mustNode(t, root, fragment), fragment)
	}
	require.NoError(t, root.ForAllIBNodes(func(node sst.IBNode) error {
		want, err := subjectReferencesNode(context, node)
		require.NoError(t, err)
		_, got := references[node]
		label := "blank node"
		if node.IsIRINode() {
			label = node.IRI().String()
		}
		assert.Equal(t, want, got, label)
		return nil
	}))
}

// An edge list that lost its members is an empty collection node, whose copy is rdf:nil.
func TestExtractImportedGraphs_CopiesItemWithEmptyCollection(t *testing.T) {
	const input = `
@prefix : <urn:uuid:38383838-3838-4838-8838-383838383838#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix rep: <http://ontology.semanticstep.net/rep#> .

<urn:uuid:38383838-3838-4838-8838-383838383838> a owl:Ontology .
:first a rep:GeometricRepresentationContext .
:representation_first a rep:ShapeRepresentation ;
  rep:contextOfItems :first ;
  rep:item :loop .
:second a rep:GeometricRepresentationContext .
:representation_second a rep:ShapeRepresentation ;
  rep:contextOfItems :second ;
  rep:item :loop .
:loop a rep:EdgeLoop ;
  rep:edgeList ( :edge ) .
:edge a rep:EdgeCurve .
`
	contexts := []string{"first", "second"}
	var first string
	for _, order := range permutations(len(contexts)) {
		stage, root := readTurtle(t, input)
		mustNode(t, root, "edge").Delete()
		edgeList := mustNode(t, root, "loop").GetObjects(&rep.EdgeList)[0].(sst.TermCollection)
		require.Zero(t, edgeList.MemberCount())
		predicateUsages, err := CollectNodeAsPredicateUsages(root)
		require.NoError(t, err)
		groups := searchContexts(t, root, contexts...)
		ordered := []nodeGroup{groups[order[0]], groups[order[1]]}
		scenario := fmt.Sprintf("processed %s first", ordered[0].rootNode.Fragment())
		require.NoError(t, ExtractImportedGraphs(root, ordered, predicateUsages), scenario)

		assert.Empty(t, unreachableReferences(stage), scenario)
		written := writeGraphs(t, stage)
		if first == "" {
			first = written
		}
		assert.Equal(t, first, written, scenario)
	}
}

// The component's copy of the note refers to the assembly, which maps the component.
func TestExtractImportedGraphs_JoinsContextsACopiedReifierMakesDependent(t *testing.T) {
	const input = `
@prefix : <urn:uuid:39393939-3939-4939-8939-393939393939#> .
@prefix lci: <http://ontology.semanticstep.net/lci#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix rdf: <http://www.w3.org/1999/02/22-rdf-syntax-ns#> .
@prefix rdfs: <http://www.w3.org/2000/01/rdf-schema#> .
@prefix rep: <http://ontology.semanticstep.net/rep#> .

<urn:uuid:39393939-3939-4939-8939-393939393939> a owl:Ontology .
:assembly a rep:GeometricRepresentationContext .
:representation_assembly a rep:ShapeRepresentation ;
  rep:contextOfItems :assembly ;
  rep:item :styled, :mapped .
:component a rep:GeometricRepresentationContext .
:representation_component a rep:ShapeRepresentation ;
  rep:contextOfItems :component ;
  rep:item :styled, :origin .
:styled a rep:StyledItem ;
  rdfs:seeAlso :colour .
:colour a lci:Individual ;
  rdfs:seeAlso :shade .
:shade a lci:Individual .
:note a rdf:Statement ;
  rdf:subject :colour ;
  rdf:predicate rdfs:seeAlso ;
  rdf:object :shade ;
  rdfs:seeAlso :representation_assembly .
:mapped a rep:MappedItem ;
  rep:mappingSource :map ;
  rep:mappingTarget :target .
:target a rep:Axis2Placement3D .
:map a rep:RepresentationMap ;
  rep:mappedRepresentation :representation_component ;
  rep:mappingOrigin :origin .
:origin a rep:Axis2Placement3D .
`
	contexts := []string{"assembly", "component"}
	var first string
	for _, searched := range permutations(len(contexts)) {
		for _, order := range permutations(len(contexts)) {
			stage, root := readTurtle(t, input)
			assembly, component := mustNode(t, root, "assembly"), mustNode(t, root, "component")
			predicateUsages, err := CollectNodeAsPredicateUsages(root)
			require.NoError(t, err)
			groups := searchContexts(t, root, contexts[searched[0]], contexts[searched[1]])
			ordered := []nodeGroup{groups[order[0]], groups[order[1]]}
			scenario := fmt.Sprintf("found %s first, processed %s first",
				groups[0].rootNode.Fragment(), ordered[0].rootNode.Fragment())
			require.NoError(t, ExtractImportedGraphs(root, ordered, predicateUsages), scenario)

			assert.Equal(t, assembly.OwningGraph().IRI(), component.OwningGraph().IRI(), scenario)
			assert.Empty(t, unreachableReferences(stage), scenario)
			written := writeGraphs(t, stage)
			if first == "" {
				first = written
			}
			assert.Equal(t, first, written, scenario)
		}
	}
}
