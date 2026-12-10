// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package p21

import (
	"slices"
	"strings"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/vocabularies/lci"
	"github.com/semanticstep/sst-core/vocabularies/qau"
	"github.com/semanticstep/sst-core/vocabularies/rdf"
	"github.com/semanticstep/sst-core/vocabularies/rdfs"
	"github.com/semanticstep/sst-core/vocabularies/rep"
)

var p21MeasureTypeMap = map[string]sst.ElementInformer{
	"mass_measure":                      &qau.Mass,
	"area_measure":                      &qau.Area,
	"time_measure":                      &qau.Time,
	"force_measure":                     &qau.Force,
	"plane_angle_measure":               &qau.Angle,
	"positive_plane_angle_measure":      &qau.Angle,
	"power_measure":                     &qau.Power,
	"volume_measure":                    &qau.Volume,
	"energy_measure":                    &qau.Energy,
	"length_measure":                    &qau.Length,
	"non_negative_length_measure":       &qau.Length,
	"positive_length_measure":           &qau.Length,
	"radioactivity_measure":             &qau.Activity,
	"velocity_measure":                  &qau.Velocity,
	"frequency_measure":                 &qau.Frequency,
	"solid_angle_measure":               &qau.SolidAngle,
	"resistance_measure":                &qau.Resistance,
	"inductance_measure":                &qau.Inductance,
	"illuminance_measure":               &qau.Illuminance,
	"luminous_flux_measure":             &qau.LuminousFlux,
	"conductance_measure":               &qau.Conductance,
	"magnetic_flux_measure":             &qau.MagneticFlux,
	"capacitance_measure":               &qau.Capacitance,
	"acceleration_measure":              &qau.Acceleration,
	"absorbed_dose_measure":             &qau.AbsorbedDose,
	"count_measure":                     &qau.CountQuantity,
	"pressure_measure":                  &qau.StaticPressure,
	"electric_charge_measure":           &qau.ElectricCharge,
	"dose_equivalent_measure":           &qau.DoseEquivalent,
	"electric_current_measure":          &qau.ElectricCurrent,
	"luminous_intensity_measure":        &qau.LuminousIntensity,
	"electric_potential_measure":        &qau.ElectricPotential,
	"amount_of_substance_measure":       &qau.AmountOfSubstance,
	"celsius_temperature_measure":       &qau.ThermodynamicTemperature,
	"magnetic_flux_density_measure":     &qau.MagneticFluxDensity,
	"thermodynamic_temperature_measure": &qau.ThermodynamicTemperature,
	"ratio_measure":                     &lci.NumericQuantityValue,
	"parameter_value":                   &lci.NumericQuantityValue,
	"numeric_measure":                   &lci.NumericQuantityValue,
	"positive_ratio_measure":            &lci.NumericQuantityValue,
}

type measureWithUnit struct {
	measureType  string
	measureUnit  string
	measureValue float64
	hasValue     bool
}

func (cp *conversionParameters) qauNodeByLabel(unitName string) sst.IBNode {
	unitName = strings.ReplaceAll(normalizeUnitPart(unitName), " ", "")
	if result, found := cp.qauUnitCache[unitName]; found {
		return result
	}

	var result sst.IBNode
	var resultName string
	Vocgraph, _ := sst.StaticDictionary().Vocabulary(qau.QAUVocabulary)
	Vocgraph.ForIRINodes(func(node sst.IBNode) error {
		node.ForAll(func(_ int, s, p sst.IBNode, o sst.Term) error {
			if p.Is(&rdfs.Label) {
				var keyValue string
				if literal, ok := o.(sst.Literal); ok {
					switch l := literal.(type) {
					case sst.String:
						keyValue = string(l)
					case sst.LangString:
						keyValue = l.Val
					default:
						return nil
					}
				} else {
					return nil
				}
				keyValue = strings.ReplaceAll(normalizeUnitPart(keyValue), " ", "")
				if keyValue != "" && unitName == keyValue {
					if candidateName := s.IRI().VocabularyElement().Name; result == nil || preferredQAUName(unitName, candidateName, resultName) {
						result, resultName = s, candidateName
					}
				}
			}
			return nil
		})
		return nil
	})
	cp.qauUnitCache[unitName] = result
	return result
}

// preferredQAUName breaks a tie between qau elements sharing one rdfs:label —
// "second" belongs to both angleSecond and second — which ForIRINodes' order
// would otherwise settle differently from run to run. An element named after the
// label wins; the rest sort by name.
func preferredQAUName(label, candidate, current string) bool {
	if strings.EqualFold(candidate, label) != strings.EqualFold(current, label) {
		return strings.EqualFold(candidate, label)
	}
	return candidate < current
}

func (cp *conversionParameters) qauElementForLabel(label string) (sst.Element, bool) {
	getReferenceNode := cp.qauNodeByLabel(strings.TrimSpace(label))
	if getReferenceNode == nil || !getReferenceNode.IsIRINode() {
		return sst.Element{}, false
	}
	return getReferenceNode.IRI().VocabularyElement(), true
}

func (cp *conversionParameters) hasMappedMeasureQuantityType(node sst.IBNode) bool {
	for _, object := range cp.typeObjects(node) {
		typeNode, ok := object.(sst.IBNode)
		if !ok {
			continue
		}
		info := typeNode.InVocabulary()
		if info != nil && info.IsClass() && info.IsMainClass(lci.PhysicalQuantity.VocabularyElement()) {
			return true
		}
	}
	return false
}

func (cp *conversionParameters) handleGlobalUnitAssignedContext(parentNode sst.IBNode, node sst.IBNode) {
	cp.collectComplexOntologyClass(parentNode, node)

	rawAttrValues, exists := cp.records.lookup(node)
	if !exists || rawAttrValues.MixedValues == nil {
		return
	}
	for _, v := range rawAttrValues.MixedValues {
		units, ok := v.(*rawList)
		if !ok {
			continue
		}
		for _, unit := range units.members {
			switch unit.(type) {
			case sst.IBNode, *rawList:
				if unitElement, ok := cp.globalUnitElement(unit); ok {
					cp.addStatementIfMissing(parentNode, &rep.GlobalUnit, unitElement)
				}
			}
		}
	}
}

// A unit is given as an sst.IBNode or a *rawList of them.
func (cp *conversionParameters) globalUnitElement(unitNode interface{}) (sst.Element, bool) {
	if unitLabel := cp.structuralUnitName(unitNode); unitLabel != "" {
		return cp.qauElementForLabel(unitLabel)
	}

	for _, group := range cp.unitLabelPartGroups(unitNode) {
		if unitElement, ok := cp.qauElementForLabel(unitLabelFromParts(group)); ok {
			return unitElement, true
		}
	}

	return sst.Element{}, false
}

func (cp *conversionParameters) structuralUnitName(unitNode interface{}) string {
	var hasUnitKind bool
	var unitLabel string

	for _, candidate := range cp.unitComponentNodes(unitNode) {
		rawAttrValues := cp.records.get(candidate)
		switch rawAttrValues.name {
		case LENGTH_UNIT, PLANE_ANGLE_UNIT, SOLID_ANGLE_UNIT:
			hasUnitKind = true
		case SI_UNIT:
			unitLabel = cp.siUnitName(rawAttrValues)
		case CONVERSION_BASED_UNIT:
			unitLabel = conversionBasedUnitName(rawAttrValues)
		}
	}

	if !hasUnitKind {
		return ""
	}
	return unitLabel
}

// conversionBasedUnitName returns a conversion_based_unit's own name attribute,
// the only place a non-SI unit such as INCH or DEGREE spells itself out.
func conversionBasedUnitName(rawAttrValues rawInstance) string {
	for _, value := range rawAttrValues.MixedValues {
		if name, ok := stringValue(value); ok {
			return normalizeUnitPart(name)
		}
	}
	return ""
}

func (cp *conversionParameters) unitComponentNodes(unitNode interface{}) []sst.IBNode {
	switch unit := unitNode.(type) {
	case sst.IBNode:
		return append([]sst.IBNode{unit}, cp.records.members(unit)...)
	case *rawList:
		var candidates []sst.IBNode
		for _, member := range unit.members {
			if memberNode, ok := member.(sst.IBNode); ok {
				candidates = append(candidates, memberNode)
				candidates = append(candidates, cp.records.members(memberNode)...)
			}
		}
		return candidates
	}
	return nil
}

// unitLabelPartGroups returns the strings of each instance a unit is linked to, one group per link.
// The instances are the members of a *rawList, or the objects of an sst.IBNode's Triples; while passes 3
// and 4 run, they also include a complex instance's members, and a node referenced by any record itself.
func (cp *conversionParameters) unitLabelPartGroups(unitNode interface{}) [][]string {
	var groupedStrings [][]string
	addGroup := func(linked sst.IBNode) {
		var currentGroup []string
		for _, v := range cp.records.get(linked).MixedValues {
			currentGroup = append(currentGroup, cp.valueStrings(v)...)
		}
		if len(currentGroup) > 0 {
			groupedStrings = append(groupedStrings, currentGroup)
		}
	}

	switch unit := unitNode.(type) {
	case *rawList:
		for _, member := range unit.members {
			if memberNode, ok := member.(sst.IBNode); ok {
				addGroup(memberNode)
			}
		}
	case sst.IBNode:
		if cp.out != nil {
			if len(cp.rawNodesReferencing(unit)) > 0 {
				addGroup(unit)
			}
			for _, member := range cp.records.members(unit) {
				addGroup(member)
			}
		}
		cp.forAllTriples(unit, func(_, _ sst.IBNode, o sst.Term) {
			if o.TermKind() == sst.TermKindIBNode || o.TermKind() == sst.TermKindTermCollection {
				addGroup(o.(sst.IBNode))
			}
		})
	}
	return groupedStrings
}

// valueStrings returns a raw value's own strings: a string, the strings of an aggregate, the name of an
// enumeration value, or the string objects of a node's Triples.
func (cp *conversionParameters) valueStrings(value interface{}) []string {
	var parts []string
	switch v := value.(type) {
	case sst.String:
		parts = append(parts, string(v))
	case *rawList:
		for _, member := range v.members {
			if s, ok := member.(sst.String); ok {
				parts = append(parts, string(s))
			}
		}
	case *rawEnum:
		parts = append(parts, v.name)
	case sst.IBNode:
		cp.forAllTriples(v, func(_, _ sst.IBNode, o sst.Term) {
			if s, ok := o.(sst.String); ok {
				parts = append(parts, string(s))
			}
		})
	}
	return parts
}

func (cp *conversionParameters) handleGlobalUncertaintyAssignedContext(parentNode sst.IBNode, node sst.IBNode) {
	cp.collectComplexOntologyClass(parentNode, node)

	rawAttrValues, exists := cp.records.lookup(node)
	if !exists {
		return
	}

	addUncertainty := func(value interface{}) {
		node, ok := value.(sst.IBNode)
		if !ok || cp.isSkippedParameterNode(node) {
			return
		}
		cp.handleUncertaintyMeasureWithUnit(node)
		cp.addStatementIfMissing(parentNode, &rep.GlobalUncertainty, node)
	}
	for _, value := range rawAttrValues.MixedValues {
		if uncertainties, ok := value.(*rawList); ok {
			for _, member := range uncertainties.members {
				addUncertainty(member)
			}
			continue
		}
		addUncertainty(value)
	}
}

func (cp *conversionParameters) handleUncertaintyMeasureWithUnit(node sst.IBNode) {
	rawAttrValues, exists := cp.records.lookup(node)
	if !exists || rawAttrValues.name != UNCERTAINTY_MEASURE_WITH_UNIT {
		return
	}

	cp.addStatementIfMissing(node, &rdf.Type, &rep.UncertaintyMeasureWithUnit)
	measure := cp.extractMeasureWithUnit(node)
	cp.applyMeasureWithUnit(node, measure)

	for i, value := range rawAttrValues.MixedValues {
		if i >= 2 {
			cp.applyLabelOrCommentAtPosition(node, value, i-2)
		}
	}
}

func (cp *conversionParameters) applyMeasureWithUnit(node sst.IBNode, measure measureWithUnit) {
	unitElement, unitFound := cp.qauElementForLabel(measure.measureUnit)

	quantityType := p21MeasureTypeMap[strings.ToLower(strings.TrimSpace(measure.measureType))]
	if quantityType != nil && !quantityType.IsClass() {
		quantityType = nil
	}
	if quantityType == nil && unitFound {
		unitInfo, err := unitElement.Vocabulary.ElementInformer(unitElement.Name)
		if err == nil && unitInfo.Domain() != nil && unitInfo.Domain().IsClass() {
			quantityType = unitInfo.Domain()
		}
	}
	if quantityType != nil {
		cp.addStatementIfMissing(node, &rdf.Type, quantityType)
	}
	if !measure.hasValue {
		return
	}
	if unitFound {
		cp.addStatementIfMissing(node, unitElement, sst.Double(measure.measureValue))
		return
	}
	cp.addStatementIfMissing(node, &lci.NumericQuantityValue, sst.Double(measure.measureValue))
}

func (cp *conversionParameters) extractMeasureWithUnit(node sst.IBNode) measureWithUnit {
	var measure measureWithUnit

	for _, value := range cp.records.get(node).MixedValues {
		switch v := value.(type) {
		case *rawList:
			hasMeasureLiteral := false
			for _, member := range v.members {
				switch m := member.(type) {
				case sst.Double:
					measure.measureValue = float64(m)
					measure.hasValue = true
					hasMeasureLiteral = true
				case sst.Integer:
					measure.measureValue, _ = m.BigInt().Float64()
					measure.hasValue = true
					hasMeasureLiteral = true
				case *rawDefinedType:
					measure.measureType = strings.ToLower(m.name)
				}
			}
			if !hasMeasureLiteral && measure.measureUnit == "" {
				measure.measureUnit = cp.measureUnitName(v)
			}
		case sst.IBNode:
			if !cp.isSkippedParameterNode(v) && measure.measureUnit == "" {
				measure.measureUnit = cp.measureUnitName(v)
			}
		}
	}

	return measure
}

// A unit is given as an sst.IBNode or a *rawList of them.
func (cp *conversionParameters) measureUnitName(unitNode interface{}) string {
	if node, ok := unitNode.(sst.IBNode); ok {
		if unitLabel := cp.derivedUnitName(node); unitLabel != "" {
			cp.consumedIRNodes[node] = true
			return unitLabel
		}
	}

	if unitLabel := cp.structuralUnitName(unitNode); unitLabel != "" {
		return unitLabel
	}

	for _, candidate := range cp.unitComponentNodes(unitNode) {
		rawAttrValues := cp.records.get(candidate)
		if rawAttrValues.name != SI_UNIT {
			continue
		}
		if unitLabel := cp.siUnitName(rawAttrValues); unitLabel != "" {
			return unitLabel
		}
	}

	for _, group := range cp.unitLabelPartGroups(unitNode) {
		if unitLabel := unitLabelFromParts(group); unitLabel != "" {
			return unitLabel
		}
	}
	return ""
}

func (cp *conversionParameters) derivedUnitName(unitNode sst.IBNode) string {
	rawAttrValues := cp.records.get(unitNode)
	if len(rawAttrValues.MixedValues) == 0 {
		return ""
	}

	// Every value other than a literal counts as an element, even one that names no instance.
	var element interface{}
	elementCount := 0
	for _, value := range rawAttrValues.MixedValues {
		switch v := value.(type) {
		case *rawList:
			for _, member := range v.members {
				if _, isLiteral := member.(sst.Literal); !isLiteral {
					element = member
					elementCount++
				}
			}
		case sst.IBNode, *rawEnum:
			element = v
			elementCount++
		}
	}
	elementNode, ok := element.(sst.IBNode)
	if elementCount != 1 || !ok {
		return ""
	}

	rawAttrValues = cp.records.get(elementNode)
	if rawAttrValues.name != DERIVED_UNIT_ELEMENT || len(rawAttrValues.MixedValues) < 2 {
		return ""
	}

	baseUnitNode := cp.ibNodeAt(rawAttrValues.MixedValues, 0)
	if baseUnitNode == nil {
		return ""
	}
	baseUnitName := cp.measureUnitName(baseUnitNode)
	if baseUnitName == "" {
		return ""
	}

	exponent, ok := integerValue(rawAttrValues.MixedValues[1])
	if !ok || exponent.BigInt().Sign() < 1 {
		return ""
	}
	if exponent == sst.IntegerOf(1) {
		return baseUnitName
	}
	switch exponent {
	case sst.IntegerOf(2):
		return unitLabelFromParts([]string{SQUARE, baseUnitName})
	case sst.IntegerOf(3):
		return unitLabelFromParts([]string{CUBIC, baseUnitName})
	}
	return ""
}

func (cp *conversionParameters) siUnitName(rawAttrValues rawInstance) string {
	var parts []string
	for _, value := range rawAttrValues.MixedValues {
		part := cp.unitPartName(value)
		if part != "" {
			parts = append(parts, part)
		}
	}
	return strings.Join(parts, " ")
}

func (cp *conversionParameters) unitPartName(value interface{}) string {
	switch v := value.(type) {
	case string:
		return normalizeUnitPart(v)
	case sst.String:
		return normalizeUnitPart(string(v))
	case *rawEnum:
		return normalizeUnitPart(v.name)
	case *rawList:
		// An aggregate is named by its last string, as a node is by its last string object.
		var name string
		for _, member := range v.members {
			if s, ok := member.(sst.String); ok {
				name = string(s)
			}
		}
		return normalizeUnitPart(name)
	case sst.IBNode:
		if cp.isSkippedParameterNode(v) {
			return ""
		}
		return normalizeUnitPart(cp.nodeName(v))
	}
	return ""
}

func unitLabelFromParts(parts []string) string {
	var normalizedParts []string
	for _, part := range parts {
		if normalizedPart := normalizeUnitPart(part); normalizedPart != "" {
			normalizedParts = append(normalizedParts, normalizedPart)
		}
	}
	return strings.Join(normalizedParts, " ")
}

func normalizeUnitPart(value string) string {
	value = strings.TrimSpace(strings.ToLower(strings.ReplaceAll(value, "_", " ")))
	if value == "*" || value == "$" {
		return ""
	}
	return value
}

func (cp *conversionParameters) handleMeasureRepresentationItem(node sst.IBNode) {
	for _, value := range cp.records.get(node).MixedValues {
		if label, ok := stringValue(value); ok && cp.isValid(label) {
			cp.addStatementIfMissing(node, &rdfs.Label, sst.String(label))
		}
	}

	cp.applyMeasureWithUnit(node, cp.extractMeasureWithUnit(node))
	if !cp.hasMappedMeasureQuantityType(node) {
		cp.addStatementIfMissing(node, &rdf.Type, &rep.RepresentationItem)
	}
}

func (cp *conversionParameters) mapMeasureQualification(node sst.IBNode) {
	rawAttrValues := cp.records.get(node)
	if len(rawAttrValues.MixedValues) < 4 {
		return
	}

	measureNode := cp.ibNodeAt(rawAttrValues.MixedValues, 2)
	if measureNode == nil {
		return
	}

	cp.applyMeasureWithUnit(measureNode, cp.extractMeasureWithUnit(measureNode))
	cp.applyLabelOrCommentAtPosition(measureNode, rawAttrValues.MixedValues[0], 0)
	cp.applyLabelOrCommentAtPosition(measureNode, rawAttrValues.MixedValues[1], 1)
	cp.applyValueQualifiers(measureNode, rawAttrValues.MixedValues[3])
}

func (cp *conversionParameters) applyValueQualifiers(node sst.IBNode, value interface{}) {
	switch v := value.(type) {
	case *rawList:
		for _, member := range v.members {
			if memberNode, ok := member.(sst.IBNode); ok {
				cp.applyValueQualifierNode(node, memberNode)
			}
		}
	case sst.IBNode:
		if !cp.isSkippedParameterNode(v) {
			cp.applyValueQualifierNode(node, v)
		}
	}
}

func (cp *conversionParameters) applyValueQualifierNode(node sst.IBNode, qualifier sst.IBNode) {
	rawAttrValues, exists := cp.records.lookup(qualifier)
	if !exists || rawAttrValues.name != VALUE_FORMAT_TYPE_QUALIFIER || len(rawAttrValues.MixedValues) == 0 {
		return
	}

	text, ok := stringValue(rawAttrValues.MixedValues[0])
	if ok && cp.isValid(text) {
		cp.addStatementIfMissing(node, &rep.ValueFormatTypeQualifier, sst.String(text))
	}
}

func (cp *conversionParameters) shouldSkipMeasureRepresentationMainClass(selectedNode sst.IBNode, classNode sst.IBNode, complexClasses []sst.IBNode) bool {
	if !cp.hasMappedMeasureQuantityType(selectedNode) || !slices.ContainsFunc(complexClasses, func(node sst.IBNode) bool {
		return node.Is(&rep.MeasureRepresentationItem)
	}) {
		return false
	}
	if classNode.Is(&rep.MeasureRepresentationItem) {
		return false
	}

	inVocabulary := classNode.InVocabulary()
	return classNode.Is(&rep.RepresentationItem) ||
		(inVocabulary != nil && inVocabulary.IsMainClass(rep.RepresentationItem.Element))
}

func (cp *conversionParameters) isMeasureWithUnitNode(node sst.IBNode) bool {
	rawAttrValues, exists := cp.records.lookup(node)
	if !exists {
		return false
	}
	return isMeasureWithUnitName(rawAttrValues.name)
}

func isMeasureWithUnitName(name string) bool {
	name = strings.ToUpper(name)
	return name == MEASURE_WITH_UNIT || strings.HasSuffix(name, "_MEASURE_WITH_UNIT")
}
