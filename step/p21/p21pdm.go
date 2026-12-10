// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package p21

import (
	"sort"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/vocabularies/lci"
	"github.com/semanticstep/sst-core/vocabularies/rdf"
	"github.com/semanticstep/sst-core/vocabularies/rdfs"
	"github.com/semanticstep/sst-core/vocabularies/rep"
	"github.com/semanticstep/sst-core/vocabularies/sso"
)

// Pass 5a: PDM semantic lifting.
// convertPDMCollection follows product references and creates the SST PDM chain:
// product -> Part, formation -> PartVersion, definition -> a supported PartView type.
func (cp *conversionParameters) convertPDMCollection(node sst.IBNode) {
	productReferences := cp.rawNodesReferencing(node)
	for _, reference := range productReferences {
		if reference == nil {
			continue
		}
		switch cp.records.get(reference).name {
		case PRODUCT_RELATED_PRODUCT_CATEGORY:
			cp.convertProductToPart(node)
		case PRODUCT_DEFINITION_FORMATION, PRODUCT_DEFINITION_FORMATION_WITH_SPECIFIED_SOURCE:
			cp.convertProductFormation(node, reference)
		}
	}
}

// product_definition_with_associated_documents adds a documentation list after the four
// attributes it inherits, so it carries a design exactly as product_definition does.
func isProductDefinition(name string) bool {
	return name == PRODUCT_DEFINITION || name == PRODUCT_DEFINITION_WITH_ASSOCIATED_DOCUMENTS
}

func (cp *conversionParameters) convertProductToPart(product sst.IBNode) {
	cp.addStatementIfMissing(product, &rdf.Type, &sso.Part)
	cp.applyPDMIdentityText(product, "")
}

func (cp *conversionParameters) convertProductFormation(product sst.IBNode, formation sst.IBNode) {
	cp.addStatementIfMissing(formation, &rdf.Type, &sso.PartVersion)
	cp.addStatementIfMissing(product, &sso.HasPartVersion, formation)
	cp.applyPDMIdentityText(formation, VERSION)

	for _, definition := range cp.rawNodesReferencing(formation) {
		if !isProductDefinition(cp.records.get(definition).name) {
			continue
		}
		cp.convertProductDefinition(formation, definition)
	}
}

func (cp *conversionParameters) convertProductDefinition(formation sst.IBNode, definition sst.IBNode) {
	if definition == nil {
		return
	}

	cp.addStatementIfMissing(formation, &sso.HasProductDefinition, definition)
	cp.applyPDMIdentityText(definition, DESIGN)
	cp.addDefiningGeometry(definition)

	partViewType := cp.productDefinitionPartViewType(definition)
	if partViewType == nil {
		return
	}
	removeBroadPartViewTypes(definition)
	cp.addStatementIfMissing(definition, &rdf.Type, partViewType)
}

func (cp *conversionParameters) addDefiningGeometry(definition sst.IBNode) {
	for _, reference := range cp.rawNodesReferencing(definition) {
		if reference == nil {
			continue
		}
		if cp.records.get(reference).name == PRODUCT_DEFINITION_SHAPE {
			cp.addSemanticRepresentationFromProductDefinitionShape(definition, reference)
			cp.addArrangedShapeElementsFromProductDefinitionShape(definition, reference)
		}
	}
}

var supportedPartViews = [...]struct {
	partView sst.ElementInformer
	combined sst.ElementInformer
}{
	{partView: &sso.MatingDefinition, combined: &sso.Part_MatingDefinition},
	{partView: &sso.WiringHarnessAssemblyDesign, combined: &sso.Part_WiringHarnessAssemblyDesign},
	{partView: &sso.CollectionDefinition, combined: &sso.Part_CollectionDefinition},
	{partView: &sso.AssemblyDesign, combined: &sso.Part_AssemblyDesign},
	{partView: &sso.PartDesign, combined: &sso.Part_PartDesign},
}

type pdmCollapsePlan struct {
	product         sst.IBNode
	formation       sst.IBNode
	definition      sst.IBNode
	combinedType    sst.ElementInformer
	versionID       string
	viewID          string
	viewDescription string
}

// Pass 6: plan exact one-to-one PDM chains before parser scaffolding is removed.
func (cp *conversionParameters) planPDMChainCollapses() []pdmCollapsePlan {
	plans := make([]pdmCollapsePlan, 0)
	for product, productValues := range cp.records.all() {
		if productValues.name != PRODUCT || !nodeHasType(product, &sso.Part) {
			continue
		}

		formations := make([]sst.IBNode, 0, 1)
		for _, formation := range cp.rawNodesReferencing(product) {
			formationValues := cp.records.get(formation)
			if (formationValues.name == PRODUCT_DEFINITION_FORMATION ||
				formationValues.name == PRODUCT_DEFINITION_FORMATION_WITH_SPECIFIED_SOURCE) &&
				cp.ibNodeAt(formationValues.MixedValues, 2) == product {
				formations = append(formations, formation)
			}
		}
		if len(formations) != 1 {
			continue
		}

		formation := formations[0]
		definitions := make([]sst.IBNode, 0, 1)
		for _, definition := range cp.rawNodesReferencing(formation) {
			definitionValues := cp.records.get(definition)
			if isProductDefinition(definitionValues.name) &&
				cp.ibNodeAt(definitionValues.MixedValues, 2) == formation {
				definitions = append(definitions, definition)
			}
		}
		if len(definitions) != 1 {
			continue
		}

		definition := definitions[0]
		if hasUnsupportedPartViewType(definition) {
			continue
		}
		combinedType := combinedPartType(existingSupportedPartViewType(definition))
		if combinedType == nil {
			continue
		}
		plans = append(plans, pdmCollapsePlan{
			product:         product,
			formation:       formation,
			definition:      definition,
			combinedType:    combinedType,
			versionID:       cp.validRawStringAt(formation, 0),
			viewID:          cp.validRawStringAt(definition, 0),
			viewDescription: cp.validRawStringAt(definition, 1),
		})
	}

	sort.Slice(plans, func(i, j int) bool {
		return plans[i].product.PrefixedFragment() < plans[j].product.PrefixedFragment()
	})
	return plans
}

// Pass 8: replace each planned PDM chain with its combined Part/PartView node.
func (cp *conversionParameters) applyPDMChainCollapses(graph sst.NamedGraph, plans []pdmCollapsePlan) {
	if len(plans) == 0 {
		return
	}

	type triple struct {
		subject   sst.IBNode
		predicate sst.IBNode
		object    sst.Term
	}

	replacements := make(map[sst.IBNode]sst.IBNode, len(plans)*2)
	for _, plan := range plans {
		replacements[plan.formation] = plan.product
		replacements[plan.definition] = plan.product
	}
	rewriteCollectionMembers(graph, replacements)

	// Every Triple naming a replaced node is in that node's own window; one naming two is rewritten alike twice.
	rewrites := make([]triple, 0)
	for replaced := range replacements {
		_ = replaced.ForAll(func(_ int, subject sst.IBNode, predicate sst.IBNode, object sst.Term) error {
			if subject.OwningGraph() != graph {
				return nil
			}
			if predicate.Is(&sso.HasPartVersion) || predicate.Is(&sso.HasProductDefinition) {
				return nil
			}
			if subject.IsTermCollection() && predicate.Is(&rdf.First) {
				return nil
			}

			mappedSubject, subjectReplaced := replacements[subject]
			if subjectReplaced && collapseDropsOutgoingTriple(predicate, object) {
				return nil
			}
			mappedPredicate, predicateReplaced := replacements[predicate]
			objectNode, objectIsNode := object.(sst.IBNode)
			mappedObject, objectReplaced := replacements[objectNode]
			if !subjectReplaced && !predicateReplaced && !(objectIsNode && objectReplaced) {
				return nil
			}
			if !subjectReplaced {
				mappedSubject = subject
			}
			if !predicateReplaced {
				mappedPredicate = predicate
			}
			if objectIsNode && objectReplaced {
				object = mappedObject
			}
			rewrites = append(rewrites, triple{mappedSubject, mappedPredicate, object})
			return nil
		})
	}

	obsoletes := make([]sst.IBNode, 0, len(replacements))
	for obsolete := range replacements {
		obsoletes = append(obsoletes, obsolete)
	}
	sst.DeleteNodes(obsoletes)
	for _, plan := range plans {
		plan.product.ForDelete(func(_ int, _ sst.IBNode, predicate sst.IBNode, object sst.Term) bool {
			typeNode, isTypeNode := object.(sst.IBNode)
			return predicate.Is(&sso.HasPartVersion) || predicate.Is(&sso.HasProductDefinition) ||
				(predicate.Is(&rdf.Type) && isTypeNode && typeNode.Is(&sso.Part))
		})
	}
	for _, rewrite := range rewrites {
		cp.addStatementIfMissing(rewrite.subject, rewrite.predicate, rewrite.object)
	}
	for _, plan := range plans {
		cp.addStatementIfMissing(plan.product, &rdf.Type, plan.combinedType)
		if plan.versionID != "" {
			cp.addStatementIfMissing(plan.product, &sso.VersionID, sst.String(plan.versionID))
		}
		if plan.viewID != "" {
			cp.addStatementIfMissing(plan.product, &sso.ViewID, sst.String(plan.viewID))
		}
		if plan.viewDescription != "" {
			cp.addStatementIfMissing(plan.product, &rdfs.Comment, sst.String(plan.viewDescription))
		}
	}
}

func rewriteCollectionMembers(graph sst.NamedGraph, replacements map[sst.IBNode]sst.IBNode) {
	collections := make([]sst.TermCollection, 0, graph.TermCollectionCount())
	_ = graph.ForTermCollection(func(collection sst.TermCollection) error {
		collections = append(collections, collection)
		return nil
	})
	for _, collection := range collections {
		members := collection.Members()
		changed := false
		for i, member := range members {
			node, ok := member.(sst.IBNode)
			if replacement, replaced := replacements[node]; ok && replaced {
				members[i] = replacement
				changed = true
			}
		}
		if changed {
			collection.SetMembers(members...)
		}
	}
}

func collapseDropsOutgoingTriple(predicate sst.IBNode, object sst.Term) bool {
	if predicate.Is(&sso.ID) || predicate.Is(&sso.VersionID) || predicate.Is(&sso.ViewID) ||
		predicate.Is(&rdfs.Label) || predicate.Is(&rdfs.Comment) {
		return true
	}
	if !predicate.Is(&rdf.Type) {
		return false
	}
	typeNode, ok := object.(sst.IBNode)
	if !ok {
		return false
	}
	if typeNode.Is(&sso.PartVersion) {
		return true
	}
	for _, mapping := range supportedPartViews {
		if typeNode.Is(mapping.partView) {
			return true
		}
	}
	return false
}

func combinedPartType(partViewType sst.ElementInformer) sst.ElementInformer {
	if partViewType == nil {
		return nil
	}
	for _, mapping := range supportedPartViews {
		if partViewType.VocabularyElement() == mapping.partView.VocabularyElement() {
			return mapping.combined
		}
	}
	return nil
}

func (cp *conversionParameters) validRawStringAt(node sst.IBNode, index int) string {
	values := cp.records.get(node).MixedValues
	if index < 0 || index >= len(values) {
		return ""
	}
	value, ok := stringValue(values[index])
	if !ok || !cp.isValid(value) {
		return ""
	}
	return value
}

func existingSupportedPartViewType(definition sst.IBNode) sst.ElementInformer {
	for _, mapping := range supportedPartViews {
		if nodeHasType(definition, mapping.partView) {
			return mapping.partView
		}
	}
	return nil
}

func (cp *conversionParameters) productDefinitionPartViewType(definition sst.IBNode) sst.ElementInformer {
	if hasUnsupportedPartViewType(definition) {
		return nil
	}
	if existing := existingSupportedPartViewType(definition); existing != nil &&
		existing.VocabularyElement() != sso.AssemblyDesign.VocabularyElement() &&
		existing.VocabularyElement() != sso.PartDesign.VocabularyElement() {
		return existing
	}
	if cp.productDefinitionIsAssemblyDesign(definition) {
		return &sso.AssemblyDesign
	}
	return &sso.PartDesign
}

func hasUnsupportedPartViewType(definition sst.IBNode) bool {
	for _, object := range definition.GetObjects(&rdf.Type) {
		typeNode, ok := object.(sst.IBNode)
		if !ok || !typeNode.IsKind(&sso.PartDefinition) {
			continue
		}
		supported := false
		for _, mapping := range supportedPartViews {
			if typeNode.Is(mapping.partView) {
				supported = true
				break
			}
		}
		if !supported {
			return true
		}
	}
	return false
}

func removeBroadPartViewTypes(definition sst.IBNode) {
	definition.ForDelete(func(_ int, _ sst.IBNode, predicate sst.IBNode, object sst.Term) bool {
		partViewType, ok := object.(sst.IBNode)
		return predicate.Is(&rdf.Type) && ok &&
			(partViewType.Is(&sso.AssemblyDesign) || partViewType.Is(&sso.PartDesign))
	})
}

func (cp *conversionParameters) productDefinitionIsAssemblyDesign(definition sst.IBNode) bool {
	return cp.hasAssemblyDefinitionContext(definition) || cp.isNAUORelatingDefinition(definition)
}

func (cp *conversionParameters) hasAssemblyDefinitionContext(definition sst.IBNode) bool {
	for _, association := range cp.rawNodesReferencing(definition) {
		values := cp.records.get(association)
		if values.name != PRODUCT_DEFINITION_CONTEXT_ASSOCIATION || cp.ibNodeAt(values.MixedValues, 0) != definition {
			continue
		}

		context := cp.ibNodeAt(values.MixedValues, 1)
		role := cp.ibNodeAt(values.MixedValues, 2)
		if context != nil && role != nil &&
			cp.records.get(context).name == PRODUCT_DEFINITION_CONTEXT &&
			cp.records.get(role).name == PRODUCT_DEFINITION_CONTEXT_ROLE &&
			cp.rawStringEquals(context, 0, "assembly definition") &&
			cp.rawStringEquals(role, 0, "part definition type") {
			return true
		}
	}
	return false
}

func (cp *conversionParameters) isNAUORelatingDefinition(definition sst.IBNode) bool {
	for _, occurrence := range cp.rawNodesReferencing(definition) {
		values := cp.records.get(occurrence)
		if values.name == NEXT_ASSEMBLY_USAGE_OCCURRENCE && cp.ibNodeAt(values.MixedValues, 3) == definition {
			return true
		}
	}
	return false
}

func (cp *conversionParameters) rawStringEquals(node sst.IBNode, index int, expected string) bool {
	return cp.validRawStringAt(node, index) == expected
}

func (cp *conversionParameters) addSemanticRepresentationFromProductDefinitionShape(
	definition sst.IBNode,
	productDefinitionShape sst.IBNode,
) {
	for _, representation := range cp.rawNodesReferencing(productDefinitionShape) {
		if cp.records.get(representation).name != SHAPE_DEFINITION_REPRESENTATION {
			continue
		}
		if shapeRep := cp.ibNodeAt(cp.records.get(representation).MixedValues, 1); shapeRep != nil {
			if nodeHasTypeAssignableTo(shapeRep, &rep.EdgeBasedTopologicalRepresentationWithLengthConstraint) {
				cp.addStatementIfMissing(definition, &sso.Topology, shapeRep)
				continue
			}
			cp.addStatementIfMissing(definition, &sso.DefiningGeometry, shapeRep)
		}
	}
}

func (cp *conversionParameters) addArrangedShapeElementsFromProductDefinitionShape(definition sst.IBNode, productDefinitionShape sst.IBNode) {
	for _, reference := range cp.rawNodesReferencing(productDefinitionShape) {
		if reference == nil || !nodeHasTypeAssignableTo(reference, &sso.ShapeElement) {
			continue
		}
		cp.addStatementIfMissing(definition, &lci.HasArrangedPart, reference)
	}
}

func (cp *conversionParameters) applyPDMIdentityText(node sst.IBNode, partType string) {
	for i, partData := range cp.records.get(node).MixedValues {
		part, ok := stringValue(partData)
		if !ok || !cp.isValid(part) {
			continue
		}

		switch i {
		case 0:
			switch partType {
			case VERSION:
				cp.addStatementIfMissing(node, &sso.VersionID, sst.String(part))
			case DESIGN:
				cp.addStatementIfMissing(node, &sso.ViewID, sst.String(part))
			default:
				cp.addStatementIfMissing(node, &sso.ID, sst.String(part))
			}
		case 1:
			cp.addStatementIfMissing(node, &rdfs.Label, sst.String(part))
		case 2:
			cp.addStatementIfMissing(node, &rdfs.Comment, sst.String(part))
		}
	}
}
