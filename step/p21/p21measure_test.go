// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package p21

import (
	"bufio"
	"fmt"
	"io"
	"log"
	"strings"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/vocabularies/lci"
	"github.com/semanticstep/sst-core/vocabularies/qau"
	"github.com/semanticstep/sst-core/vocabularies/rdf"
	"github.com/semanticstep/sst-core/vocabularies/rdfs"
	"github.com/semanticstep/sst-core/vocabularies/rep"
	"github.com/semanticstep/sst-core/vocabularies/sso"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseMapsGlobalUnitsFromOntology(t *testing.T) {
	graph := parseAS1EC214Fixture(t)

	contexts := nodesOfType(t, graph, rep.GlobalUnitAssignedContext)
	require.Len(t, contexts, 9, "fixture should contain nine global_unit_assigned_context layers")

	for _, context := range contexts {
		assert.True(t, hasObject(context, rep.GlobalUnit, qau.MilliMetre), "%s should use millimetre as length global unit", context.PrefixedFragment())
		assert.True(t, hasObject(context, rep.GlobalUnit, qau.Radian), "%s should record radian as its plane angle global unit", context.PrefixedFragment())
		assert.True(t, hasObject(context, rep.GlobalUnit, qau.Steradian), "%s should record steradian as its solid angle global unit", context.PrefixedFragment())
	}
}

func TestQAUElementForLabelResolvesSharedLabels(t *testing.T) {
	graph := newTestGraph(t)

	// Each of these labels is carried by more than one qau element, so without a
	// tie-break the winner is whichever ForIRINodes happens to reach last.
	for label, expected := range map[string]sst.Elementer{
		"second":             qau.Second,
		"minute":             qau.Minute,
		"day":                qau.Day,
		"kilogram per metre": qau.KilogramPerMetre,
	} {
		for attempt := 0; attempt < 3; attempt++ {
			element, ok := newConversionParameters(graph, newTestRecords(graph)).qauElementForLabel(label)
			require.True(t, ok, "%q should resolve", label)
			assert.Equal(t, expected.VocabularyElement(), element, "%q should resolve to the unit that carries it as its own name", label)
		}
	}
}

func TestGlobalUnitElementUsesConversionBasedUnitName(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))

	planeAngleUnit := graph.CreateIRINode("plane-angle-unit")
	namedUnit := graph.CreateIRINode("named-unit")
	conversionUnit := graph.CreateIRINode("conversion-based-unit")
	factor := graph.CreateIRINode("plane-angle-measure-with-unit")
	unit := graph.CreateIRINode("unit")

	cp.records.set(planeAngleUnit, rawInstance{name: PLANE_ANGLE_UNIT})
	cp.records.set(namedUnit, rawInstance{name: NAMED_UNIT})
	cp.records.set(conversionUnit, rawInstance{
		name:        CONVERSION_BASED_UNIT,
		MixedValues: []interface{}{sst.String("DEGREE"), factor},
	})
	cp.records.setMembers(unit, planeAngleUnit, namedUnit, conversionUnit)

	unitElement, ok := cp.globalUnitElement(unit)

	require.True(t, ok, "a conversion_based_unit names itself and has no SI_UNIT component to fall back on")
	assert.Equal(t, qau.AngleDegree.Element, unitElement)
}

const singleUnitContextP21 = `ISO-10303-21;
HEADER;
FILE_DESCRIPTION(('one global unit'), '2;1');
FILE_NAME('demo','2000-01-01T00:00:00',('SST'),('SST'),' ','SST',' ');
FILE_SCHEMA (('AUTOMOTIVE_DESIGN { 1 0 10303 214 0 1 1 1 }'));
ENDSEC;
DATA;
#1=%s;
#5=(GEOMETRIC_REPRESENTATION_CONTEXT(3) GLOBAL_UNIT_ASSIGNED_CONTEXT((#1)) REPRESENTATION_CONTEXT('ctx','test'));
ENDSEC;
END-ISO-10303-21;
`

// A base angle unit is recorded exactly as a base length unit is: both are
// lci:LinearScale scales carrying no conversion factor, and a consumer reading
// an angle needs to tell "declared radians" from "declared nothing".
func TestParseRecordsABaseAngleUnitAsItRecordsABaseLengthUnit(t *testing.T) {
	for _, tt := range []struct {
		name string
		unit string
		want sst.Elementer
	}{
		{"length", "(LENGTH_UNIT() NAMED_UNIT(*) SI_UNIT($,.METRE.))", qau.Metre},
		{"plane angle", "(NAMED_UNIT(*) PLANE_ANGLE_UNIT() SI_UNIT($,.RADIAN.))", qau.Radian},
		{"solid angle", "(NAMED_UNIT(*) SI_UNIT($,.STERADIAN.) SOLID_ANGLE_UNIT())", qau.Steradian},
	} {
		t.Run(tt.name, func(t *testing.T) {
			source := fmt.Sprintf(singleUnitContextP21, tt.unit)
			graph, err := Import(bufio.NewReader(strings.NewReader(source)), log.New(io.Discard, "", 0))
			require.NoError(t, err)

			contexts := nodesOfType(t, graph, rep.GlobalUnitAssignedContext)
			require.Len(t, contexts, 1)
			assert.True(t, hasObject(contexts[0], rep.GlobalUnit, tt.want),
				"a context declaring one base unit should record it")
		})
	}
}

// A context declaring no angle unit stays distinguishable from one declaring
// radians, which is the whole point of recording the latter.
func TestParseLeavesAnUndeclaredAngleUnitAbsent(t *testing.T) {
	source := fmt.Sprintf(singleUnitContextP21, "(LENGTH_UNIT() NAMED_UNIT(*) SI_UNIT($,.METRE.))")
	graph, err := Import(bufio.NewReader(strings.NewReader(source)), log.New(io.Discard, "", 0))
	require.NoError(t, err)

	contexts := nodesOfType(t, graph, rep.GlobalUnitAssignedContext)
	require.Len(t, contexts, 1)
	assert.False(t, hasObject(contexts[0], rep.GlobalUnit, qau.Radian))
	assert.False(t, hasObject(contexts[0], rep.GlobalUnit, qau.Steradian))
}

func TestGlobalUnitElementUsesUnitEntityStructure(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))

	lengthUnit := graph.CreateIRINode("length-unit")
	namedUnit := graph.CreateIRINode("named-unit")
	siUnit := graph.CreateIRINode("si-unit")
	milli := &rawEnum{name: "MILLI"}
	metre := &rawEnum{name: "METRE"}
	unit := graph.CreateIRINode("unit")

	cp.records.set(lengthUnit, rawInstance{name: LENGTH_UNIT})
	cp.records.set(namedUnit, rawInstance{name: NAMED_UNIT})
	cp.records.set(siUnit, rawInstance{
		name:        SI_UNIT,
		MixedValues: []interface{}{milli, metre},
	})
	cp.records.setMembers(unit, lengthUnit, namedUnit, siUnit)

	unitElement, ok := cp.globalUnitElement(unit)

	require.True(t, ok)
	assert.Equal(t, qau.MilliMetre.Element, unitElement)
}

func TestUnitLabelPartGroupsIgnoresNumericConversionValues(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))

	unit := graph.CreateIRINode("unit")
	conversionBasedUnit := graph.CreateIRINode("conversion-based-unit")
	conversionFactor := graph.CreateIRINode("conversion-factor")
	unit.AddStatement(rdf.Value, conversionBasedUnit)
	conversionBasedUnit.AddStatement(rdfs.Label, sst.String("inch"))
	conversionFactor.AddStatement(rdf.Value, sst.Double(25.4))
	cp.records.set(conversionBasedUnit, rawInstance{
		MixedValues: []interface{}{conversionBasedUnit, conversionFactor},
	})

	assert.Equal(t, [][]string{{"inch"}}, cp.unitLabelPartGroups(unit))
}

func TestQAUNodeByLabelMatchesCompactUnitLabel(t *testing.T) {
	cp := newTestConversionParameters(t)

	unit := cp.qauNodeByLabel("MILLIMETRE")

	require.NotNil(t, unit)
	assert.True(t, unit.Is(qau.MilliMetre))
}

func TestQAUNodeByLabelCachesMissingUnit(t *testing.T) {
	cp := newTestConversionParameters(t)

	assert.Nil(t, cp.qauNodeByLabel("not a known unit"))
	unit, cached := cp.qauUnitCache["notaknownunit"]
	assert.True(t, cached)
	assert.Nil(t, unit)
}

func TestHandleMeasureRepresentationItemUsesComplexLengthUnit(t *testing.T) {
	for _, collecting := range []bool{false, true} {
		t.Run(fmt.Sprintf("collecting-%v", collecting), func(t *testing.T) {
			testHandleMeasureRepresentationItemUsesComplexLengthUnit(t, collecting)
		})
	}
}

// While mapping collects into the builder, the item's quantity type is not yet in the graph.
func testHandleMeasureRepresentationItemUsesComplexLengthUnit(t *testing.T, collecting bool) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))

	measureItem := graph.CreateIRINode("measure-item")
	lengthMeasure := &rawDefinedType{name: "LENGTH_MEASURE"}
	lengthUnit := graph.CreateIRINode("length-unit")
	namedUnit := graph.CreateIRINode("named-unit")
	siUnit := graph.CreateIRINode("si-unit")
	milli := &rawEnum{name: "MILLI"}
	metre := &rawEnum{name: "METRE"}
	unit := graph.CreateIRINode("unit")

	cp.records.set(measureItem, rawInstance{
		name: MEASURE_REPRESENTATION_ITEM,
		MixedValues: []interface{}{
			sst.String("tessellated curve length"),
			newRawList(lengthMeasure, sst.Double(118.731752270833)),
			unit,
		},
	})
	cp.records.set(lengthUnit, rawInstance{name: LENGTH_UNIT})
	cp.records.set(namedUnit, rawInstance{name: NAMED_UNIT})
	cp.records.set(siUnit, rawInstance{
		name:        SI_UNIT,
		MixedValues: []interface{}{milli, metre},
	})
	cp.records.setMembers(unit, lengthUnit, namedUnit, siUnit)

	if collecting {
		cp.collectMappedContent(graph)
	}
	cp.handleMeasureRepresentationItem(measureItem)
	if collecting {
		require.NoError(t, cp.buildMappedContent())
	}

	assert.True(t, hasObject(measureItem, rdf.Type, qau.Length))
	assert.False(t, hasObject(measureItem, rdf.Type, lci.PhysicalQuantity), "qau:Length already carries the physical quantity meaning")
	assert.False(t, hasObject(measureItem, rdf.Type, rep.RepresentationItem), "qau:Length is the final main type")
	assert.Empty(t, measureItem.GetObjects(rep.MeasureValue), "measure value should be applied to the item itself")
	assert.Contains(t, measureItem.GetObjects(qau.MilliMetre), sst.Double(118.731752270833))
}

func TestHandleMeasureRepresentationItemUsesDerivedAreaUnit(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))

	measureItem := graph.CreateIRINode("measure-item")
	areaMeasure := &rawDefinedType{name: "AREA_MEASURE"}
	derivedUnit := graph.CreateIRINode("derived-unit")
	derivedElement := graph.CreateIRINode("derived-unit-element")
	nameAttribute := graph.CreateIRINode("name-attribute")
	unit := graph.CreateIRINode("unit")
	lengthUnit := graph.CreateIRINode("length-unit")
	namedUnit := graph.CreateIRINode("named-unit")
	siUnit := graph.CreateIRINode("si-unit")
	milli := &rawEnum{name: "MILLI"}
	metre := &rawEnum{name: "METRE"}

	cp.records.set(measureItem, rawInstance{
		name: MEASURE_REPRESENTATION_ITEM,
		MixedValues: []interface{}{
			sst.String("affected area"),
			newRawList(areaMeasure, sst.Double(6567.1634)),
			derivedUnit,
		},
	})
	cp.records.set(derivedUnit, rawInstance{
		name:        DERIVED_UNIT,
		MixedValues: []interface{}{newRawList(derivedElement)},
	})
	cp.records.set(derivedElement, rawInstance{
		name:        DERIVED_UNIT_ELEMENT,
		MixedValues: []interface{}{unit, sst.Double(2)},
	})
	cp.records.set(nameAttribute, rawInstance{
		name:        NAME_ATTRIBUTE,
		MixedValues: []interface{}{sst.String("SQUARE MILLIMETRE"), derivedUnit},
	})
	cp.records.set(lengthUnit, rawInstance{name: LENGTH_UNIT})
	cp.records.set(namedUnit, rawInstance{name: NAMED_UNIT})
	cp.records.set(siUnit, rawInstance{
		name:        SI_UNIT,
		MixedValues: []interface{}{milli, metre},
	})
	cp.records.setMembers(unit, lengthUnit, namedUnit, siUnit)

	cp.handleMeasureRepresentationItem(measureItem)

	assert.True(t, hasObject(measureItem, rdf.Type, qau.Area))
	assert.False(t, hasObject(measureItem, rdf.Type, rep.RepresentationItem), "qau:Area is the final main type")
	assert.Contains(t, measureItem.GetObjects(qau.SquareMilliMetre), sst.Double(6567.1634))
	assert.Contains(t, measureItem.GetObjects(rdfs.Label), sst.String("affected area"))

	cp.applyBasicAttributes()
	assert.Contains(t, derivedUnit.GetObjects(rdfs.Label), sst.String("SQUARE MILLIMETRE"))
	cp.removeConsumedIRNodes()
	derivedUnitExists := false
	require.NoError(t, graph.ForAllIBNodes(func(node sst.IBNode) error {
		derivedUnitExists = derivedUnitExists || node == derivedUnit
		return nil
	}))
	assert.False(t, derivedUnitExists, "resolved derived-unit wrappers must not survive as label-only nodes")
}

func TestDerivedUnitNameAcceptsTypedUnitWrappers(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	wrapper := graph.CreateIRINode("wrapper")
	element := graph.CreateIRINode("element")
	unit := graph.CreateIRINode("unit")
	lengthUnit := graph.CreateIRINode("length-unit")
	siUnit := graph.CreateIRINode("si-unit")
	milli := &rawEnum{name: "MILLI"}
	metre := &rawEnum{name: "METRE"}

	cp.records.set(lengthUnit, rawInstance{name: LENGTH_UNIT})
	cp.records.set(siUnit, rawInstance{name: SI_UNIT, MixedValues: []interface{}{milli, metre}})
	cp.records.setMembers(unit, lengthUnit, siUnit)

	for _, tc := range []struct {
		name     string
		exponent float64
		expected string
	}{
		{"AREA_UNIT", 2, "square milli metre"},
		{"VOLUME_UNIT", 3, "cubic milli metre"},
	} {
		cp.records.set(wrapper, rawInstance{
			name:        tc.name,
			MixedValues: []interface{}{newRawList(element)},
		})
		cp.records.set(element, rawInstance{
			name:        DERIVED_UNIT_ELEMENT,
			MixedValues: []interface{}{unit, sst.Double(tc.exponent)},
		})
		assert.Equal(t, tc.expected, cp.derivedUnitName(wrapper))
	}
}

func TestMappedCollectionUnwrapsDefinedTypeMembers(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	target := graph.CreateIRINode("trimmed-curve")
	parameterValue := &rawDefinedType{name: "PARAMETER_VALUE"}

	rawCollection := newRawList(
		newRawList(parameterValue, sst.Double(270)),
		newRawList(parameterValue, sst.Double(360)),
	)
	nodeCount := 0
	require.NoError(t, graph.ForAllIBNodes(func(sst.IBNode) error {
		nodeCount++
		return nil
	}))

	cp.applyMappedCollectionAttribute(target, rawCollection, vocabularyNode(t, graph, rep.Trim1))

	assert.Empty(t, target.GetObjects(rep.Trim1))
	values := target.GetObjects(rep.Trim1Parameter)
	require.Len(t, values, 2)
	for i, expected := range []sst.Double{270, 360} {
		value, ok := values[i].(sst.Double)
		if !ok {
			t.Fatalf("value %d has type %T, want sst.Double", i, values[i])
		}
		assert.Equal(t, expected, value)
	}
	nodeCountAfterMapping := 0
	require.NoError(t, graph.ForAllIBNodes(func(sst.IBNode) error {
		nodeCountAfterMapping++
		return nil
	}))
	assert.Equal(t, nodeCount, nodeCountAfterMapping, "mapping a non-list aggregate must not create RDF list nodes")
}

func TestHandleMeasureRepresentationItemAddsRepresentationItemMainType(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	measureItem := graph.CreateIRINode("measure-item")

	cp.records.set(measureItem, rawInstance{
		name:        MEASURE_REPRESENTATION_ITEM,
		MixedValues: []interface{}{sst.String("affected area")},
	})

	cp.handleMeasureRepresentationItem(measureItem)

	assert.True(t, hasObject(measureItem, rdf.Type, rep.RepresentationItem), "standalone measure items need a final main class")
}

func TestParseMapsGlobalUncertaintyMeasures(t *testing.T) {
	graph := parseAS1EC214Fixture(t)

	contexts := nodesOfType(t, graph, rep.GlobalUncertaintyAssignedContext)
	require.Len(t, contexts, 9, "fixture should contain nine global_uncertainty_assigned_context layers")

	for _, context := range contexts {
		uncertainties := context.GetObjects(rep.GlobalUncertainty)
		require.Len(t, uncertainties, 1, "%s should link one global uncertainty measure", context.PrefixedFragment())

		uncertainty, ok := uncertainties[0].(sst.IBNode)
		require.True(t, ok, "%s global uncertainty should be an RDF node", context.PrefixedFragment())
		assert.True(t, hasObject(uncertainty, rdf.Type, qau.Length), "%s should type uncertainty as qau:Length", uncertainty.PrefixedFragment())
		assert.Contains(t, uncertainty.GetObjects(qau.MilliMetre), sst.Double(1e-07), "%s should keep the millimetre uncertainty value", uncertainty.PrefixedFragment())
		assert.Contains(t, uncertainty.GetObjects(rdfs.Label), sst.String("distance_accuracy_value"), "%s should keep the uncertainty label", uncertainty.PrefixedFragment())
		assert.Contains(t, uncertainty.GetObjects(rdfs.Comment), sst.String("confusion accuracy"), "%s should keep the uncertainty description", uncertainty.PrefixedFragment())
	}
}

func TestParseKeepsToleranceValueMeasureBounds(t *testing.T) {
	graph, err := Import(bufio.NewReader(strings.NewReader(toleranceValueWithMeasureUnitsP21)), log.New(io.Discard, "", 0))
	require.NoError(t, err)

	toleranceValues := nodesOfType(t, graph, sso.ToleranceValue)
	require.Len(t, toleranceValues, 1)

	lowerBounds := toleranceValues[0].GetObjects(sso.ToleranceValueLowerBound)
	require.Len(t, lowerBounds, 1)
	assertLengthMeasureNode(t, lowerBounds[0], -0.1)

	upperBounds := toleranceValues[0].GetObjects(sso.ToleranceValueUpperBound)
	require.Len(t, upperBounds, 1)
	assertLengthMeasureNode(t, upperBounds[0], 0.1)
}

func TestParseResolvesConversionBasedUnitForToleranceBounds(t *testing.T) {
	graph, err := Import(bufio.NewReader(strings.NewReader(toleranceValueWithConversionBasedUnitP21)), log.New(io.Discard, "", 0))
	require.NoError(t, err)

	toleranceValues := nodesOfType(t, graph, sso.ToleranceValue)
	require.Len(t, toleranceValues, 1)

	lowerBounds := toleranceValues[0].GetObjects(sso.ToleranceValueLowerBound)
	require.Len(t, lowerBounds, 1)
	assert.Contains(t, lowerBounds[0].(sst.IBNode).GetObjects(qau.Inch), sst.Double(-0.005))

	upperBounds := toleranceValues[0].GetObjects(sso.ToleranceValueUpperBound)
	require.Len(t, upperBounds, 1)
	assert.Contains(t, upperBounds[0].(sst.IBNode).GetObjects(qau.Inch), sst.Double(0.005))
}

func TestParseTypesQAUQuantitiesByMeasureShape(t *testing.T) {
	graph := parseAS1EC214Fixture(t)

	var quantityCount int
	for _, quantityType := range []sst.Elementer{qau.Area, qau.Length, qau.Volume} {
		for _, quantity := range allNodesOfType(t, graph, quantityType) {
			quantityCount++
			assert.False(t, hasObject(quantity, rdf.Type, lci.PhysicalQuantity), "%s should use its QAU class as the quantity main type", quantity.PrefixedFragment())
		}
	}

	require.Equal(t, 27, quantityCount, "fixture should contain QAU area, length, and volume quantity nodes")
}

func TestApplyMeasureWithUnitOmitsPhysicalQuantitySupertype(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	node := graph.CreateIRINode("measure")

	cp.applyMeasureWithUnit(node, measureWithUnit{
		measureType:  "length_measure",
		measureUnit:  "millimetre",
		measureValue: 1,
		hasValue:     true,
	})

	assert.True(t, hasObject(node, rdf.Type, qau.Length))
	assert.False(t, hasObject(node, rdf.Type, lci.PhysicalQuantity))
	assert.Contains(t, node.GetObjects(qau.MilliMetre), sst.Double(1))
}

func TestApplyMeasureWithUnitUsesUnitDomainForUnknownMeasureType(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	node := graph.CreateIRINode("measure")

	cp.applyMeasureWithUnit(node, measureWithUnit{
		measureType:  "future_length_measure",
		measureUnit:  "millimetre",
		measureValue: 2,
		hasValue:     true,
	})

	assert.True(t, hasObject(node, rdf.Type, qau.Length))
	assert.Contains(t, node.GetObjects(qau.MilliMetre), sst.Double(2))
}

func TestApplyMeasureWithUnitPrefersExplicitMeasureTypeOverGenericUnitDomain(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	node := graph.CreateIRINode("measure")

	cp.applyMeasureWithUnit(node, measureWithUnit{
		measureType:  "plane_angle_measure",
		measureUnit:  "radian",
		measureValue: 0.0174532925,
		hasValue:     true,
	})

	assert.True(t, hasObject(node, rdf.Type, qau.Angle))
	assert.False(t, hasObject(node, rdf.Type, lci.Quantity))
	assert.Contains(t, node.GetObjects(qau.Radian), sst.Double(0.0174532925))
}

func TestApplyMeasureWithUnitUsesNumericQuantityValueAsPredicate(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	node := graph.CreateIRINode("measure")

	cp.applyMeasureWithUnit(node, measureWithUnit{
		measureType:  "ratio_measure",
		measureValue: 0.5,
		hasValue:     true,
	})

	assert.False(t, hasObject(node, rdf.Type, lci.NumericQuantityValue))
	assert.Contains(t, node.GetObjects(lci.NumericQuantityValue), sst.Double(0.5))
}

func TestMapMeasureQualificationAppliesValueFormatQualifierToMeasure(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	qualification := graph.CreateIRINode("measure-qualification")
	measure := graph.CreateIRINode("measure")
	lengthMeasure := &rawDefinedType{name: "LENGTH_MEASURE"}
	unit := graph.CreateIRINode("unit")
	lengthUnit := graph.CreateIRINode("length-unit")
	namedUnit := graph.CreateIRINode("named-unit")
	siUnit := graph.CreateIRINode("si-unit")
	milli := &rawEnum{name: "MILLI"}
	metre := &rawEnum{name: "METRE"}
	qualifier := graph.CreateIRINode("value-format")

	cp.records.set(qualification, rawInstance{
		name: MEASURE_QUALIFICATION,
		MixedValues: []interface{}{
			sst.String(""),
			sst.String(""),
			measure,
			newRawList(qualifier),
		},
	})
	cp.records.set(measure, rawInstance{
		name:        MEASURE_WITH_UNIT,
		MixedValues: []interface{}{newRawList(lengthMeasure, sst.Double(-0.1)), unit},
	})
	cp.records.set(lengthUnit, rawInstance{name: LENGTH_UNIT})
	cp.records.set(namedUnit, rawInstance{name: NAMED_UNIT})
	cp.records.set(siUnit, rawInstance{name: SI_UNIT, MixedValues: []interface{}{milli, metre}})
	cp.records.setMembers(unit, lengthUnit, namedUnit, siUnit)
	cp.records.set(qualifier, rawInstance{
		name:        VALUE_FORMAT_TYPE_QUALIFIER,
		MixedValues: []interface{}{sst.String("NR2 1.2")},
	})

	entity := cp.ontologyEntity(MEASURE_QUALIFICATION)
	require.NotNil(t, entity.ontologyObject)

	cp.mapOntologyObjectPropertyInstance(qualification, entity)

	assert.False(t, hasObject(measure, rdf.Type, lci.PhysicalQuantity))
	assert.True(t, hasObject(measure, rdf.Type, qau.Length))
	assert.False(t, hasObject(measure, rdf.Type, rep.ValueQualifierSubjects))
	assert.Contains(t, measure.GetObjects(qau.MilliMetre), sst.Double(-0.1))
	assert.Contains(t, measure.GetObjects(rep.ValueFormatTypeQualifier), sst.String("NR2 1.2"))
}

func TestQualifiedRepresentationItemAppliesValueFormatQualifier(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	representationItem := graph.CreateIRINode("representation-item", rep.RepresentationItem)
	qualifiedRepresentationItem := graph.CreateIRINode("qualified-representation-item")
	qualifier := graph.CreateIRINode("value-format")

	cp.records.set(qualifiedRepresentationItem, rawInstance{
		name:        QUALIFIED_REPRESENTATION_ITEM,
		MixedValues: []interface{}{newRawList(qualifier)},
	})
	cp.records.set(qualifier, rawInstance{
		name:        VALUE_FORMAT_TYPE_QUALIFIER,
		MixedValues: []interface{}{sst.String("NR2 3.1")},
	})
	cp.records.setMemberEntity(qualifiedRepresentationItem, cp.ontologyEntity(QUALIFIED_REPRESENTATION_ITEM))

	cp.mapComplexOntologyMember(representationItem, qualifiedRepresentationItem)

	assert.False(t, hasObject(representationItem, rdf.Type, rep.ValueQualifierSubjects))
	assert.Contains(t, representationItem.GetObjects(rep.ValueFormatTypeQualifier), sst.String("NR2 3.1"))
}

func TestComplexMeasureRepresentationItemUsesSameQuantityNode(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	measureItem := graph.CreateIRINode("measure-item")
	measureWithUnit := graph.CreateIRINode("measure-with-unit")
	measureRepresentationItem := graph.CreateIRINode("measure-representation-item")
	representationItem := graph.CreateIRINode("representation-item")
	qualifiedRepresentationItem := graph.CreateIRINode("qualified-representation-item")
	lengthMeasure := &rawDefinedType{name: "POSITIVE_LENGTH_MEASURE"}
	unit := graph.CreateIRINode("unit")
	lengthUnit := graph.CreateIRINode("length-unit")
	namedUnit := graph.CreateIRINode("named-unit")
	siUnit := graph.CreateIRINode("si-unit")
	milli := &rawEnum{name: "MILLI"}
	metre := &rawEnum{name: "METRE"}
	qualifier := graph.CreateIRINode("value-format")

	cp.records.set(measureWithUnit, rawInstance{
		name:        MEASURE_WITH_UNIT,
		MixedValues: []interface{}{newRawList(lengthMeasure, sst.Double(0.05)), unit},
	})
	cp.records.set(measureRepresentationItem, rawInstance{name: MEASURE_REPRESENTATION_ITEM})
	cp.records.set(representationItem, rawInstance{
		name:        "REPRESENTATION_ITEM",
		MixedValues: []interface{}{sst.String("nominal value")},
	})
	cp.records.set(qualifiedRepresentationItem, rawInstance{
		name:        QUALIFIED_REPRESENTATION_ITEM,
		MixedValues: []interface{}{newRawList(qualifier)},
	})
	cp.records.set(qualifier, rawInstance{
		name:        VALUE_FORMAT_TYPE_QUALIFIER,
		MixedValues: []interface{}{sst.String("NR2 1.2")},
	})
	cp.records.set(lengthUnit, rawInstance{name: LENGTH_UNIT})
	cp.records.set(namedUnit, rawInstance{name: NAMED_UNIT})
	cp.records.set(siUnit, rawInstance{name: SI_UNIT, MixedValues: []interface{}{milli, metre}})
	cp.records.setMembers(unit, lengthUnit, namedUnit, siUnit)
	cp.records.setMemberEntity(measureRepresentationItem, cp.ontologyEntity(MEASURE_REPRESENTATION_ITEM))
	cp.records.setMemberEntity(representationItem, cp.ontologyEntity("REPRESENTATION_ITEM"))
	cp.records.setMemberEntity(qualifiedRepresentationItem, cp.ontologyEntity(QUALIFIED_REPRESENTATION_ITEM))

	cp.mapComplexOntologyMember(measureItem, measureWithUnit)
	cp.mapComplexOntologyMember(measureItem, measureRepresentationItem)
	cp.mapComplexOntologyMember(measureItem, qualifiedRepresentationItem)
	cp.mapComplexOntologyMember(measureItem, representationItem)
	cp.assignComplexOntologyTypes()

	assert.True(t, hasObject(measureItem, rdf.Type, qau.Length))
	assert.True(t, hasObject(measureItem, rdf.Type, rep.MeasureRepresentationItem))
	assert.False(t, hasObject(measureItem, rdf.Type, rep.ValueQualifierSubjects))
	assert.False(t, hasObject(measureItem, rdf.Type, rep.QualifiedRepresentationItem))
	assert.False(t, hasObject(measureItem, rdf.Type, rep.RepresentationItem))
	assert.False(t, hasObject(measureItem, rdf.Type, lci.PhysicalQuantity))
	assert.Empty(t, measureItem.GetObjects(rep.MeasureValue))
	assert.Contains(t, measureItem.GetObjects(qau.MilliMetre), sst.Double(0.05))
	assert.Contains(t, measureItem.GetObjects(rep.ValueFormatTypeQualifier), sst.String("NR2 1.2"))
	assert.Contains(t, measureItem.GetObjects(rdfs.Label), sst.String("nominal value"))
}

func TestHandleUncertaintyMeasureWithUnitAddsUncertaintyType(t *testing.T) {
	graph := newTestGraph(t)
	cp := newConversionParameters(graph, newTestRecords(graph))
	uncertainty := graph.CreateIRINode("uncertainty")
	lengthMeasure := &rawDefinedType{name: "LENGTH_MEASURE"}
	unit := graph.CreateIRINode("unit")
	lengthUnit := graph.CreateIRINode("length-unit")
	namedUnit := graph.CreateIRINode("named-unit")
	siUnit := graph.CreateIRINode("si-unit")
	milli := &rawEnum{name: "MILLI"}
	metre := &rawEnum{name: "METRE"}

	cp.records.set(uncertainty, rawInstance{
		name: UNCERTAINTY_MEASURE_WITH_UNIT,
		MixedValues: []interface{}{
			newRawList(lengthMeasure, sst.Double(0.0508)),
			unit,
			sst.String("distance_accuracy_value"),
			sst.String("confusion accuracy"),
		},
	})
	cp.records.set(lengthUnit, rawInstance{name: LENGTH_UNIT})
	cp.records.set(namedUnit, rawInstance{name: NAMED_UNIT})
	cp.records.set(siUnit, rawInstance{name: SI_UNIT, MixedValues: []interface{}{milli, metre}})
	cp.records.setMembers(unit, lengthUnit, namedUnit, siUnit)

	cp.handleUncertaintyMeasureWithUnit(uncertainty)

	assert.True(t, hasObject(uncertainty, rdf.Type, rep.UncertaintyMeasureWithUnit))
	assert.False(t, hasObject(uncertainty, rdf.Type, lci.PhysicalQuantity))
	assert.True(t, hasObject(uncertainty, rdf.Type, qau.Length))
	assert.Contains(t, uncertainty.GetObjects(qau.MilliMetre), sst.Double(0.0508))
}
