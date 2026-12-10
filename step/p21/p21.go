// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

// import STEP file in p21/stp format containing AP242 data (ISO 10303-242) into SST
package p21

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"runtime/debug"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/semanticstep/sst-core/sst"
	_ "github.com/semanticstep/sst-core/vocabularies/dict"
	"github.com/semanticstep/sst-core/vocabularies/lci"
	"github.com/semanticstep/sst-core/vocabularies/owl"
	"github.com/semanticstep/sst-core/vocabularies/rdf"
	"github.com/semanticstep/sst-core/vocabularies/rdfs"
	"github.com/semanticstep/sst-core/vocabularies/rep"
	"github.com/semanticstep/sst-core/vocabularies/ssmeta"
	"github.com/semanticstep/sst-core/vocabularies/sso"
)

// Install ebnf2y with the following command
// > go install modernc.org/ebnf2y@latest
//go:generate -command ebnf2y $GOPATH/bin/ebnf2y

// Install goyacc with the following command
// > go install golang.org/x/tools/cmd/goyacc@latest
//go:generate -command goyacc $GOPATH/bin/goyacc

// Install golex with the following command
// > go install modernc.org/golex@latest
//go:generate -command golex $GOPATH/bin/golex

//-go:generate ebnf2y -start EXCHANGE_FILE -o iso10303p21y2016-template.y iso10303p21y2016.ebnf
//go:generate golex -o iso10303p21y2016lexer.go iso10303p21y2016.l
//go:generate goyacc -l -o iso10303p21y2016parser.go iso10303p21y2016.y

// Parser state used by the yacc/lexer Part 21 import.
type parserInstanceMode int

const (
	parserNoInstanceMode parserInstanceMode = iota
	parserSimpleEntityInstance
	parserComplexEntityInstance
)

type parserKeywordType int

const (
	parserKeywordNoType parserKeywordType = iota
	parserEntity
	parserDefinedType
)

func init() {
	// Name the tokens a syntax error expected. Package-level, so setting it per
	// parse would race between concurrent Import calls.
	yyErrorVerbose = true
}

var ErrParsingFailed = errors.New("parsing failed")

type ErrorReporter interface {
	Println(v ...interface{})
}

type (
	expressObjectKind int
	ontologyKind      int
)

const (
	expressEntity expressObjectKind = iota
	expressEnumerationValue
	expressDefinedType
)

const (
	ontologyUnknown ontologyKind = iota
	ontologyMainClass
	ontologyObjectProperty
)

const (
	SUPER                                              = "SUPER"
	CUBIC                                              = "cubic"
	SQUARE                                             = "square"
	DESIGN                                             = "design"
	PRODUCT                                            = "PRODUCT"
	SI_UNIT                                            = "SI_UNIT"
	DERIVED_UNIT                                       = "DERIVED_UNIT"
	CONVERSION_BASED_UNIT                              = "CONVERSION_BASED_UNIT"
	DERIVED_UNIT_ELEMENT                               = "DERIVED_UNIT_ELEMENT"
	AGGREGATE_ID_ATTRIBUTE                             = "AGGREGATE_ID_ATTRIBUTE"
	DESCRIPTION_ATTRIBUTE                              = "DESCRIPTION_ATTRIBUTE"
	GENERIC_ATTRIBUTE                                  = "GENERIC_ATTRIBUTE"
	GENERIC_ATTRIBUTE_ASSIGNMENT                       = "GENERIC_ATTRIBUTE_ASSIGNMENT"
	GENERIC_ATTRIBUTE_LIST_ASSIGNMENT                  = "GENERIC_ATTRIBUTE_LIST_ASSIGNMENT"
	GENERAL_PROPERTY                                   = "GENERAL_PROPERTY"
	GENERAL_PROPERTY_ASSOCIATION                       = "GENERAL_PROPERTY_ASSOCIATION"
	ID_ATTRIBUTE                                       = "ID_ATTRIBUTE"
	NAME_ATTRIBUTE                                     = "NAME_ATTRIBUTE"
	OBJECT_ROLE                                        = "OBJECT_ROLE"
	ROLE_ASSOCIATION                                   = "ROLE_ASSOCIATION"
	LENGTH_UNIT                                        = "LENGTH_UNIT"
	VERSION                                            = "VERSION"
	NAMED_UNIT                                         = "NAMED_UNIT"
	INTEGER_REPRESENTATION_ITEM                        = "INTEGER_REPRESENTATION_ITEM"
	REAL_REPRESENTATION_ITEM                           = "REAL_REPRESENTATION_ITEM"
	PLANE_ANGLE_UNIT                                   = "PLANE_ANGLE_UNIT"
	SOLID_ANGLE_UNIT                                   = "SOLID_ANGLE_UNIT"
	SHAPE_ASPECT                                       = "SHAPE_ASPECT"
	CHARACTERIZED_ITEM_WITHIN_REPRESENTATION           = "CHARACTERIZED_ITEM_WITHIN_REPRESENTATION"
	PROPERTY_DEFINITION                                = "PROPERTY_DEFINITION"
	PRODUCT_DEFINITION                                 = "PRODUCT_DEFINITION"
	REPRESENTATION                                     = "REPRESENTATION"
	SHAPE_REPRESENTATION                               = "SHAPE_REPRESENTATION"
	PRODUCT_DEFINITION_SHAPE                           = "PRODUCT_DEFINITION_SHAPE"
	PRODUCT_DEFINITION_CONTEXT                         = "PRODUCT_DEFINITION_CONTEXT"
	PRODUCT_DEFINITION_CONTEXT_ROLE                    = "PRODUCT_DEFINITION_CONTEXT_ROLE"
	PRODUCT_DEFINITION_CONTEXT_ASSOCIATION             = "PRODUCT_DEFINITION_CONTEXT_ASSOCIATION"
	REPRESENTATION_RELATIONSHIP                        = "REPRESENTATION_RELATIONSHIP"
	MEASURE_WITH_UNIT                                  = "MEASURE_WITH_UNIT"
	MEASURE_QUALIFICATION                              = "MEASURE_QUALIFICATION"
	MEASURE_REPRESENTATION_ITEM                        = "MEASURE_REPRESENTATION_ITEM"
	ITEM_DEFINED_TRANSFORMATION                        = "ITEM_DEFINED_TRANSFORMATION"
	GLOBAL_UNIT_ASSIGNED_CONTEXT                       = "GLOBAL_UNIT_ASSIGNED_CONTEXT"
	UNCERTAINTY_MEASURE_WITH_UNIT                      = "UNCERTAINTY_MEASURE_WITH_UNIT"
	VALUE_FORMAT_TYPE_QUALIFIER                        = "VALUE_FORMAT_TYPE_QUALIFIER"
	QUALIFIED_REPRESENTATION_ITEM                      = "QUALIFIED_REPRESENTATION_ITEM"
	PRODUCT_DEFINITION_FORMATION                       = "PRODUCT_DEFINITION_FORMATION"
	NEXT_ASSEMBLY_USAGE_OCCURRENCE                     = "NEXT_ASSEMBLY_USAGE_OCCURRENCE"
	SHAPE_DEFINITION_REPRESENTATION                    = "SHAPE_DEFINITION_REPRESENTATION"
	GLOBAL_UNCERTAINTY_ASSIGNED_CONTEXT                = "GLOBAL_UNCERTAINTY_ASSIGNED_CONTEXT"
	PRODUCT_RELATED_PRODUCT_CATEGORY                   = "PRODUCT_RELATED_PRODUCT_CATEGORY"
	SHAPE_REPRESENTATION_RELATIONSHIP                  = "SHAPE_REPRESENTATION_RELATIONSHIP"
	PROPERTY_DEFINITION_REPRESENTATION                 = "PROPERTY_DEFINITION_REPRESENTATION"
	DRAUGHTING_MODEL_ITEM_ASSOCIATION                  = "DRAUGHTING_MODEL_ITEM_ASSOCIATION"
	DRAUGHTING_MODEL_ITEM_ASSOCIATION_WITH_PLACEHOLDER = "DRAUGHTING_MODEL_ITEM_ASSOCIATION_WITH_PLACEHOLDER"
	CONTEXT_DEPENDENT_SHAPE_REPRESENTATION             = "CONTEXT_DEPENDENT_SHAPE_REPRESENTATION"
	REPRESENTATION_RELATIONSHIP_WITH_TRANSFORMATION    = "REPRESENTATION_RELATIONSHIP_WITH_TRANSFORMATION"
	PRODUCT_DEFINITION_FORMATION_WITH_SPECIFIED_SOURCE = "PRODUCT_DEFINITION_FORMATION_WITH_SPECIFIED_SOURCE"
	PRODUCT_DEFINITION_WITH_ASSOCIATED_DOCUMENTS       = "PRODUCT_DEFINITION_WITH_ASSOCIATED_DOCUMENTS"
	DIMENSIONAL_CHARACTERISTIC_REPRESENTATION          = "DIMENSIONAL_CHARACTERISTIC_REPRESENTATION"
	SHAPE_DIMENSION_REPRESENTATION                     = "SHAPE_DIMENSION_REPRESENTATION"
	DESCRIPTIVE_REPRESENTATION_ITEM                    = "DESCRIPTIVE_REPRESENTATION_ITEM"
)

type expressObject struct {
	name       string
	objectType expressObjectKind
}

type rawInstance struct {
	name        string
	MixedValues []interface{}
}

type entityMapping struct {
	name                string
	superType           bool
	ontologyType        ontologyKind
	ontologyObject      sst.IBNode
	attributeOrders     []sst.IBNode
	mainClassCandidates []sst.IBNode
}

// collectionTreeNode stores a raw value plus nested aggregate members.
type collectionTreeNode struct {
	Value    interface{}
	Children []*collectionTreeNode
}

// Conversion state shared by the post-parse passes.
type conversionParameters struct {
	graph               sst.NamedGraph                    // graph being converted in place
	records             *rawRecords                       // the parsed STEP instances
	leftNode            sst.IBNode                        // stands for an aggregate or enumeration value used as a node
	collectComplexNodes map[sst.IBNode][]sst.IBNode       // complex instance node -> ontology classes to type after merge
	qauUnitCache        map[string]sst.IBNode             // normalized QAU unit label -> vocabulary node
	stepEntityMap       map[string]sst.IBNode             // normalized STEP entity name -> ontology node
	ontologyEntityCache map[string]entityMapping          // normalized STEP entity name -> ontology metadata
	rawReferenceIndex   map[sst.IBNode][]sst.IBNode       // referenced instance node -> referencing record nodes
	generalProperties   map[sst.IBNode]sst.IBNode         // property definition -> sole GENERAL_PROPERTY, nil if ambiguous
	attributeMismatches map[string]attributeCountMismatch // STEP entity name -> simple instances with too few values
	singleOccurrenceMap map[sst.IBNode]sst.IBNode         // assembly occurrence relationship -> sso:SingleOccurrence node
	assemblyReifiers    map[sst.IBNode]sst.IBNode         // source STEP relationship -> RDF Reifier
	consumedIRNodes     map[sst.IBNode]bool               // temporary IR nodes removed after normalization
	attributeMappingErr error                             // unsupported values in ontology-mapped SELECT sets
	out                 *sst.GraphBuilder                 // mapped content while passes 3 and 4 run, nil otherwise
}

// newConversionParameters initializes per-import indexes and conversion caches.
func newConversionParameters(graph sst.NamedGraph, records *rawRecords) *conversionParameters {
	cp := new(conversionParameters)
	cp.graph = graph
	cp.records = records
	cp.leftNode = graph.CreateIRINode("")
	cp.collectComplexNodes = make(map[sst.IBNode][]sst.IBNode)
	cp.qauUnitCache = make(map[string]sst.IBNode)
	cp.ontologyEntityCache = make(map[string]entityMapping)
	cp.singleOccurrenceMap = make(map[sst.IBNode]sst.IBNode)
	cp.assemblyReifiers = make(map[sst.IBNode]sst.IBNode)
	cp.consumedIRNodes = make(map[sst.IBNode]bool)

	return cp
}

func dumpParserResult(parserResult parserResultT) {
	s := fmt.Sprintf("%#v", parserResult)
	var buf bytes.Buffer
	subS := s
	var indent int
	for {
		i := strings.IndexAny(subS, "{}")
		if i < 0 {
			break
		}
		buf.WriteString(subS[0 : i+1])
		switch subS[i] {
		case '{':
			indent += 2
			buf.WriteByte('\n')
			for j := 0; j < indent; j++ {
				buf.WriteByte(' ')
			}
		case '}':
			indent -= 2
			buf.WriteByte('\n')
			for j := 0; j < indent; j++ {
				buf.WriteByte(' ')
			}
		}
		subS = subS[i+1:]
	}
	buf.WriteString("\n")
	a := strings.Split(buf.String(), "\n")
	for _, v := range a {
		if strings.HasSuffix(v, "(nil)") || strings.HasSuffix(v, "(nil),") {
			continue
		}

		fmt.Println(v)
	}
}

// Import pipeline.
// The converter keeps parsing into records, ontology mapping, semantic lifting,
// and cleanup as separate passes so temporary IR does not leak into final RDF.
// Import imports a Part 21 stream and returns the converted SST graph.
// Unmappable members of an ontology-split SELECT SET return a conversion error.
// A non-nil errorReporter also receives non-fatal diagnostics for surviving,
// untyped STEP entities without an ontology mapping. Their links are preserved.
func Import(src *bufio.Reader, errorReporter ErrorReporter) (graph sst.NamedGraph, err error) {
	// Pass 1: parse Part 21 into records, with a node per STEP instance in graph.
	graph, records, err := parseRaw(src, errorReporter)
	if err != nil {
		return graph, err
	}

	if graph == nil {
		return graph, fmt.Errorf("graph is nil")
	}

	var convertErr error
	if err = recoverParsePanic(func() { convertErr = convert(graph, records, errorReporter) }); err != nil {
		return graph, err
	}
	return graph, convertErr
}

// convert runs passes 2 to 9 over the records produced by parseRaw.
func convert(graph sst.NamedGraph, records *rawRecords, errorReporter ErrorReporter) error {
	cp := newConversionParameters(graph, records)

	// Pass 2: index the records and cache the ontology mapping of each entity.
	cp.extractMetaData()

	// Pass 3: apply ssmeta mappings into draft ontology triples, collected apart from the graph.
	cp.collectMappedContent(graph)
	// mapSingleEntitiesToDraftOntology converts simple STEP instances using ssmeta entity maps.
	cp.mapSingleEntitiesToDraftOntology()
	// mapComplexEntitiesToDraftOntology merges complex STEP instance members into one draft node.
	cp.mapComplexEntitiesToDraftOntology()
	if cp.attributeMappingErr != nil {
		if errorReporter != nil {
			errorReporter.Println(cp.attributeMappingErr)
		}
		return errors.Join(cp.attributeMappingErr, cp.buildMappedContent())
	}

	// Pass 4: choose final ontology types for merged complex instances.
	// assignComplexOntologyTypes keeps the most specific final classes from complex member types.
	cp.assignComplexOntologyTypes()
	// The mapped content becomes the graph's content.
	if err := cp.buildMappedContent(); err != nil {
		return err
	}

	// Pass 5: lift known product/assembly patterns into SST semantic nodes.
	// mapExplicitSSTSemantics adds semantic Part, PartVersion, PartDesign, and occurrence links.
	cp.mapExplicitSSTSemantics()
	// replaceArrangedPartOfWithHasArrangedPart stores arranged-part navigation on the parent node.
	cp.replaceArrangedPartOfWithHasArrangedPart(graph)

	// Pass 6: lift semantic representations and plan exact PDM chain collapses.
	cp.mapPropertyDefinitionRepresentations()
	cp.qualifyTheoreticalShapeDimensions()
	cp.collapseSingleQuantityShapeDimensions()
	collapsePlans := cp.planPDMChainCollapses()

	// Pass 7: remove consumed draft IR.
	// Move semantic references and metadata off the replaced relationship nodes.
	cp.replaceReifiedAssemblyNodes()
	// removeConsumedIRNodes deletes dummy nodes consumed by normalization rules.
	cp.removeConsumedIRNodes()
	// removeRemainingDummyIRNodes removes leftover dummy IR nodes or their dummy-only type triples.
	cp.removeRemainingDummyIRNodes(graph)

	// Pass 8: collapse planned PDM chains.
	cp.applyPDMChainCollapses(graph, collapsePlans)

	// Pass 9: apply final graph normalizations.
	if err := cp.replaceNamedEnumerationInstances(); err != nil {
		if errorReporter != nil {
			errorReporter.Println(err)
		}
		return err
	}
	// collapseSingleUseObjectPropertyPunning removes one-off predicates after semantic rewrites are complete.
	cp.collapseSingleUseObjectPropertyPunning(graph)
	// removeDisconnectedNodes drops parser helper nodes left with no useful graph connections.
	cp.removeDisconnectedNodes(graph)
	cp.reportUnmappedEntities(errorReporter)
	cp.reportAttributeCountMismatches(errorReporter)
	return nil
}

// recoverParsePanic runs fn and returns a panic raised inside it as an error,
// so a malformed or unexpected file fails the import instead of crashing the
// caller that invoked Import.
func recoverParsePanic(fn func()) (err error) {
	defer func() {
		if e := recover(); e != nil {
			stack := debug.Stack()
			if e, ok := e.(error); ok {
				err = fmt.Errorf("p21.Import failed: %w\n%s", e, stack)
				return
			}
			err = fmt.Errorf("p21.Import failed: %v\n%s", e, stack)
		}
	}()
	fn()
	return nil
}

// Pass 1: Part 21 records.
// parseRaw parses a Part 21 stream into records, creating a node in a new graph for each STEP instance.
func parseRaw(src *bufio.Reader, errorReporter ErrorReporter) (sst.NamedGraph, *rawRecords, error) {
	data, err := io.ReadAll(src)
	if err != nil {
		return nil, nil, err
	}
	// The lexer's end of input is the same zero value, so a stray NUL in a corrupted file would read as
	// EOF. NUL is not part of the Part 21 character repertoire, so nothing valid is dropped.
	if bytes.IndexByte(data, 0) >= 0 {
		data = bytes.ReplaceAll(data, []byte{0}, nil)
	}

	stage := sst.OpenStage(sst.DefaultTriplexMode)
	if stage == nil {
		return nil, nil, fmt.Errorf("stage is nil after OpenStage")
	}

	graph := stage.CreateNamedGraph("")

	if graph == nil {
		return nil, nil, fmt.Errorf("graph is nil after CreateNamedGraph")
	}

	// Every instance definition holds an "=", so their count bounds the records but for complex members.
	records := newRawRecords(graph, len(data), bytes.Count(data, []byte{'='})+1024)
	l := newLexer(data, newRecordParser(records))
	var y int
	if err := recoverParsePanic(func() { y = yyParse(l) }); err != nil {
		return graph, nil, err
	}
	// An action can report an error that leaves the grammar intact, such as an instance defined twice.
	if y != 0 || len(l.errs) > 0 {
		if errorReporter != nil {
			for _, err := range l.errs {
				errorReporter.Println(err)
			}
		}
		return graph, nil, parsingFailed(l.errs)
	}
	return graph, records, nil
}

// maxParseErrorsInError caps the syntax errors carried in the returned error; the reporter still gets all.
const maxParseErrorsInError = 5

// parsingFailed wraps ErrParsingFailed with the first syntax errors, so a caller can tell where the file is malformed.
func parsingFailed(errs []error) error {
	if len(errs) == 0 {
		return ErrParsingFailed
	}
	shown := errs[:min(len(errs), maxParseErrorsInError)]
	msgs := make([]string, 0, len(shown)+1)
	for _, err := range shown {
		msgs = append(msgs, err.Error())
	}
	if more := len(errs) - len(shown); more > 0 {
		msgs = append(msgs, fmt.Sprintf("and %d more", more))
	}
	return fmt.Errorf("%w: %s", ErrParsingFailed, strings.Join(msgs, "; "))
}

// Pass 2: metadata indexes.
// extractMetaData caches the ontology mapping of each STEP entity of the file.
func (cp *conversionParameters) extractMetaData() {
	cp.records.buildIndex()
	for _, entity := range cp.records.entities {
		entity.mapping = cp.ontologyEntity(entity.name)
		if class := entity.mapping.ontologyObject; class != nil {
			entity.dummy = nodeHasType(class, &ssmeta.DummyStepIrClass)
			entity.enumeration = nodeHasType(class, &ssmeta.EnumerationClass)
		}
	}
}

// extractNode reads ontology mapping metadata for one STEP entity class.
// It records class/property kind, inherited attribute order, and explicit supertype order.
func (cp *conversionParameters) extractNode(node sst.IBNode, singleEntity *entityMapping, orderType string) {
	expanded := map[sst.IBNode][]sst.IBNode{}
	cp.extractClass(node, singleEntity, orderType, expanded)
	if nodeHasType(node, &ssmeta.ConnotationalClass) {
		// Reuse the visited hierarchy to type the instance without its connotational class.
		for class := range expanded {
			singleEntity.mainClassCandidates = append(singleEntity.mainClassCandidates, class)
		}
	}
}

// extractClass follows Part 21 attribute order and returns the attributes node
// and its ancestors contribute. Every distinct supertype adds its own positions,
// even when two supertypes map an attribute to the same ontology property; a
// supertype reached twice through a diamond adds them once; and an attribute a
// class redeclares from one of its own ancestors adds no position.
func (cp *conversionParameters) extractClass(
	node sst.IBNode, singleEntity *entityMapping, orderType string, expanded map[sst.IBNode][]sst.IBNode,
) []sst.IBNode {
	if contributed, done := expanded[node]; done {
		return contributed
	}
	expanded[node] = nil // guards against a subclass cycle in the ontology

	var ownAttributeOrders []sst.IBNode
	var superNodes []sst.IBNode
	var orderedSuperNodes []sst.IBNode

	node.ForAll(func(_ int, s, p sst.IBNode, o sst.Term) error {
		if node != s {
			return nil
		}

		if o.TermKind() == sst.TermKindIBNode {
			if o.(sst.IBNode).Is(&ssmeta.MainClass) {
				singleEntity.ontologyType = ontologyMainClass
			}
			if o.(sst.IBNode).Is(&owl.ObjectProperty) {
				singleEntity.ontologyType = ontologyObjectProperty
			}
		}

		if p.Is(&ssmeta.StepImMapAttributeOrder) {
			ownAttributeOrders = cp.extractStepImMapAttributeOrder(o.(sst.IBNode))
		}
		if p.Is(&ssmeta.StepImMapSupertypeOrder) {
			orderedSuperNodes = cp.extractStepImMapAttributeOrder(o.(sst.IBNode))
		}
		if p.Is(&rdfs.SubClassOf) && !o.(sst.IBNode).Is(&lci.Individual) {
			superNodes = append(superNodes, o.(sst.IBNode))
		}
		if p.Is(&rdfs.SubPropertyOf) {
			superNodes = append(superNodes, o.(sst.IBNode))
		}
		return nil
	})

	if len(orderedSuperNodes) > 0 {
		superNodes = orderedSuperNodes
	}

	if len(superNodes) > 0 {
		singleEntity.superType = true
	}
	var inherited []sst.IBNode
	for _, superNode := range superNodes {
		inherited = append(inherited, cp.extractClass(superNode, singleEntity, SUPER, expanded)...)
	}
	contributed := inherited
	for _, attribute := range ownAttributeOrders {
		if !slices.Contains(contributed, attribute) {
			singleEntity.attributeOrders = append(singleEntity.attributeOrders, attribute)
			contributed = append(contributed, attribute)
		}
	}
	expanded[node] = contributed

	if orderType == SUPER && len(ownAttributeOrders) > 0 {
		singleEntity.superType = true
	}
	return contributed
}

func (cp *conversionParameters) extractStepImMapAttributeOrder(node sst.IBNode) []sst.IBNode {
	collection, ok := node.AsCollection()
	if !ok {
		return nil
	}
	var attributeOrders []sst.IBNode
	for _, member := range collection.Members() {
		if attribute, ok := member.(sst.IBNode); ok && !attribute.Is(&rdf.Nil) {
			if (attribute.IsIRINode() && attribute.Fragment() != "") || len(cp.selectSetAlternatives(attribute)) > 0 {
				attributeOrders = append(attributeOrders, attribute)
			}
		}
	}
	return attributeOrders
}

func (cp *conversionParameters) nodeName(node sst.IBNode) string {
	var name string
	cp.forAllTriples(node, func(_, _ sst.IBNode, o sst.Term) {
		if val, ok := stringValue(o); ok {
			name = val
		}
	})
	return name
}

func (cp *conversionParameters) ontologyEntity(name string) entityMapping {
	key := strings.ToUpper(name)
	if cached, ok := cp.ontologyEntityCache[key]; ok {
		cached.name = name
		return cached
	}

	singleEntity := entityMapping{name: name}
	nodeFound := cp.stepEntityOntologyNode(name)
	if nodeFound == nil {
		return singleEntity
	}

	singleEntity.ontologyObject = nodeFound
	cp.extractNode(nodeFound, &singleEntity, "")
	cp.ontologyEntityCache[key] = singleEntity
	return singleEntity
}

func (cp *conversionParameters) stepEntityOntologyNode(name string) sst.IBNode {
	if cp.stepEntityMap == nil {
		stepEntityMapOnce.Do(func() { stepEntityMapCache = cp.loadStepEntityMap() })
		cp.stepEntityMap = stepEntityMapCache
	}

	return cp.stepEntityMap[strings.ToUpper(name)]
}

// The STEP entity map is built from the read-only static dictionary alone, so
// one scan serves every Import, like the enumeration and attribute-map indexes.
var (
	stepEntityMapOnce  sync.Once
	stepEntityMapCache map[string]sst.IBNode
)

func (cp *conversionParameters) loadStepEntityMap() map[string]sst.IBNode {
	entityMap := make(map[string]sst.IBNode)

	addGraphEntityMaps := func(graph sst.NamedGraph, overwrite bool) {
		if graph == nil {
			return
		}

		graph.ForIRINodes(func(node sst.IBNode) error {
			node.ForAll(func(_ int, s, p sst.IBNode, o sst.Term) error {
				val, ok := stringValue(o)
				if !p.Is(&ssmeta.StepImEntityMap) || !ok {
					return nil
				}

				keyValue := strings.ToUpper(val)
				if keyValue == "" {
					return nil
				}
				existing, exists := entityMap[keyValue]
				if !exists || cp.shouldReplaceStepEntityMapNode(existing, s, keyValue, overwrite) {
					entityMap[keyValue] = s
				}
				return nil
			})
			return nil
		})
	}

	dictionary := sst.StaticDictionary()
	repGraph, _ := dictionary.Vocabulary(rep.REPVocabulary)
	addGraphEntityMaps(repGraph, true)
	dictionary.ForNamedGraphs(func(graph sst.NamedGraph) error {
		addGraphEntityMaps(graph, false)
		return nil
	})

	return entityMap
}

func (cp *conversionParameters) shouldReplaceStepEntityMapNode(existing, candidate sst.IBNode, stepName string, overwrite bool) bool {
	if stepEntityMapNodeIsMoreSpecific(candidate, existing) {
		return !cp.stepEntityMapNodeAddsOwnAttributes(candidate)
	}
	if stepEntityMapNodeIsMoreSpecific(existing, candidate) {
		return cp.stepEntityMapNodeAddsOwnAttributes(existing)
	}
	return preferStepEntityMapNode(existing, candidate, stepName, overwrite)
}

// preferStepEntityMapNode settles a STEP entity name claimed by two ontology
// elements that specialize neither each other nor anything in common — twelve
// names in the current ontology. Taking whichever the dictionary traversal
// reached first made the choice a map order, so it differed run to run. An
// element named after the STEP entity itself is the one that entity means, and
// for the few pairs where neither is, the lexicographically smaller name at
// least settles it the same way every time.
func preferStepEntityMapNode(existing, candidate sst.IBNode, stepName string, overwrite bool) bool {
	existingName, candidateName := stepEntityMapNodeName(existing), stepEntityMapNodeName(candidate)
	if existingName == candidateName {
		return overwrite
	}

	wanted := foldStepEntityName(stepName)
	existingMatches := foldStepEntityName(existingName) == wanted
	candidateMatches := foldStepEntityName(candidateName) == wanted
	if existingMatches != candidateMatches {
		return candidateMatches
	}
	return candidateName < existingName
}

func stepEntityMapNodeName(node sst.IBNode) string {
	inVocabulary := node.InVocabulary()
	if inVocabulary == nil {
		return ""
	}
	return inVocabulary.VocabularyElement().Name
}

// foldStepEntityName reduces "DIMENSIONAL_LOCATION" and "dimensionalLocation"
// to one spelling so the two can be compared.
func foldStepEntityName(name string) string {
	return strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			return r
		}
		if r >= 'A' && r <= 'Z' {
			return r - 'A' + 'a'
		}
		return -1
	}, name)
}

func (cp *conversionParameters) stepEntityMapNodeAddsOwnAttributes(node sst.IBNode) bool {
	addsAttributes := false
	node.ForAll(func(_ int, s, p sst.IBNode, o sst.Term) error {
		if addsAttributes || s != node || !p.Is(&ssmeta.StepImMapAttributeOrder) {
			return nil
		}
		if list, ok := o.(sst.IBNode); ok {
			addsAttributes = len(cp.extractStepImMapAttributeOrder(list)) > 0
		}
		return nil
	})
	return addsAttributes
}

func stepEntityMapNodeIsMoreSpecific(candidate, existing sst.IBNode) bool {
	candidateInfo := candidate.InVocabulary()
	existingInfo := existing.InVocabulary()
	if candidateInfo == nil || existingInfo == nil {
		return false
	}

	candidateElement := candidateInfo.VocabularyElement()
	existingElement := existingInfo.VocabularyElement()
	if candidateElement == existingElement {
		return false
	}
	if candidateInfo.IsMainClass(existingElement) {
		return true
	}
	if candidateInfo.IsProperty() && existingInfo.IsProperty() {
		return vocabularyPropertyIsSubPropertyOf(candidateInfo, existingElement, map[sst.Element]bool{})
	}
	return false
}

func vocabularyPropertyIsSubPropertyOf(candidate sst.ElementInformer, existing sst.Element, seen map[sst.Element]bool) bool {
	if candidate == nil {
		return false
	}
	candidateElement := candidate.VocabularyElement()
	if seen[candidateElement] {
		return false
	}
	seen[candidateElement] = true

	parent := candidate.SubPropertyOf()
	if parent == nil {
		return false
	}
	if parent.VocabularyElement() == existing {
		return true
	}
	return vocabularyPropertyIsSubPropertyOf(parent, existing, seen)
}

// Named entities mapped to EnumerationClass become references to their oneOf
// members. Do this after cleanup so parser metadata is not copied to vocabulary nodes.
func (cp *conversionParameters) replaceNamedEnumerationInstances() error {
	replacements := make(map[sst.IBNode]sst.IBNode)
	err := cp.graph.ForIRINodes(func(node sst.IBNode) error {
		if !cp.isEnumerationNode(node) {
			return nil
		}
		values, entity, _ := cp.recordMapping(node)
		if len(values.MixedValues) != 1 {
			return fmt.Errorf("%s requires one enumeration name", values.name)
		}
		name, ok := stringValue(values.MixedValues[0])
		if !ok {
			return fmt.Errorf("%s requires a string enumeration name", values.name)
		}
		var match sst.IBNode
		for _, candidate := range enumerationElementIndex()[normalizeStepName(name)] {
			// The index also includes suffixes; named entities require the full name.
			if !slices.ContainsFunc(candidate.GetObjects(&ssmeta.StepImEnumerationMap), func(term sst.Term) bool {
				mapped, ok := stringValue(term)
				return ok && strings.EqualFold(mapped, name)
			}) {
				continue
			}
			for _, value := range entity.ontologyObject.GetObjects(&owl.OneOf) {
				members, ok := value.(sst.TermCollection)
				if !ok || !members.IsTermCollection() || !slices.Contains(members.Members(), sst.Term(candidate)) {
					continue
				}
				if match != nil && match != candidate {
					return fmt.Errorf("%s has ambiguous enumeration name %q", values.name, name)
				}
				match = candidate
			}
		}
		if match == nil {
			return fmt.Errorf("%s has no enumeration mapping for %q", values.name, name)
		}
		if err := node.ForAll(func(_ int, subject, predicate sst.IBNode, object sst.Term) error {
			if subject == node && !predicate.Is(&rdf.Type) && !(predicate.Is(&rdfs.Label) && object == sst.String(name)) {
				return fmt.Errorf("%s %q has instance metadata that cannot move to a vocabulary individual", values.name, name)
			}
			return nil
		}); err != nil {
			return err
		}
		target, err := cp.graph.Stage().IBNodeByVocabulary(match.InVocabulary().VocabularyElement())
		if err == nil {
			replacements[node] = target
		}
		return err
	})
	if err != nil || len(replacements) == 0 {
		return err
	}
	rewriteCollectionMembers(cp.graph, replacements)
	type reference struct{ subject, predicate, target sst.IBNode }
	var references []reference
	var obsolete []sst.IBNode
	for source, target := range replacements {
		source.ForAll(func(_ int, subject, predicate sst.IBNode, object sst.Term) error {
			if object == source && subject != source {
				references = append(references, reference{subject, predicate, target})
			}
			return nil
		})
		obsolete = append(obsolete, source)
	}
	sst.DeleteNodes(obsolete)
	for _, ref := range references {
		cp.addStatementIfMissing(ref.subject, ref.predicate, ref.target)
	}
	return nil
}

func (cp *conversionParameters) enumerationElement(attribute sst.IBNode, name string) (sst.Element, bool) {
	inVocabulary := attribute.InVocabulary()
	if inVocabulary == nil || inVocabulary.Range() == nil {
		return sst.Element{}, false
	}

	var element sst.Element
	for _, candidate := range enumerationElementIndex()[normalizeStepName(name)] {
		for _, object := range candidate.GetObjects(&rdf.Type) {
			if class, ok := object.(sst.IBNode); ok && class.IsKind(inVocabulary.Range()) {
				match := candidate.InVocabulary().VocabularyElement()
				if element != (sst.Element{}) && element != match {
					return sst.Element{}, false
				}
				element = match
			}
		}
	}
	return element, element != (sst.Element{})
}

var (
	enumerationElementIndexOnce  sync.Once
	enumerationElementIndexCache map[string][]sst.IBNode
)

// enumerationElementIndex groups vocabulary individuals by STEP enum name.
// The read-only dictionary is scanned once; callers check range or owl:oneOf membership.
func enumerationElementIndex() map[string][]sst.IBNode {
	enumerationElementIndexOnce.Do(func() {
		index := make(map[string][]sst.IBNode)
		sst.StaticDictionary().ForNamedGraphs(func(graph sst.NamedGraph) error {
			graph.ForIRINodes(func(candidate sst.IBNode) error {
				var mappedNames []string
				candidate.ForAll(func(_ int, s, p sst.IBNode, o sst.Term) error {
					if s != candidate || !p.Is(&ssmeta.StepImEnumerationMap) {
						return nil
					}
					if literal, ok := o.(sst.String); ok {
						mappedNames = append(mappedNames, string(literal))
					}
					return nil
				})
				if len(mappedNames) == 0 {
					return nil
				}
				inVocabulary := candidate.InVocabulary()
				if inVocabulary == nil {
					return nil
				}
				element := inVocabulary.VocabularyElement()
				if element == (sst.Element{}) {
					return nil
				}
				for _, mappedName := range mappedNames {
					for _, suffix := range stepEnumerationNameSuffixes(mappedName) {
						if !slices.Contains(index[suffix], candidate) {
							index[suffix] = append(index[suffix], candidate)
						}
					}
				}
				return nil
			})
			return nil
		})
		enumerationElementIndexCache = index
	})
	return enumerationElementIndexCache
}

// stepEnumerationNameSuffixes returns every dot-delimited trailing suffix of the
// normalized mapped name, e.g. "a.b.c" -> ["a.b.c", "b.c", "c"], so that an
// enum name matching either in full or on a dot boundary is an index hit.
func stepEnumerationNameSuffixes(mappedName string) []string {
	normalized := normalizeStepName(mappedName)
	parts := strings.Split(normalized, ".")
	suffixes := make([]string, len(parts))
	for i := range parts {
		suffixes[i] = strings.Join(parts[i:], ".")
	}
	return suffixes
}

// Unit and measure normalization.
// These helpers convert STEP unit/measure structures into QAU quantity nodes.
func normalizeStepName(value string) string {
	return strings.ToLower(strings.Trim(strings.TrimSpace(value), "."))
}

// collectMappedContent makes passes 3 and 4 write into a GraphBuilder for graph.
// The graph's own node, STEP instance nodes and the member nodes of complex instances stay, even unmapped:
// later passes may still give them Triples. cp.leftNode leaves the graph, and Triples naming it are dropped.
func (cp *conversionParameters) collectMappedContent(graph sst.NamedGraph) {
	cp.out = sst.NewGraphBuilder(graph)
	if self := graph.GetIRINodeByFragment(""); self != nil {
		cp.out.Keep(self)
	}
	for i := range cp.records.list {
		cp.out.Keep(cp.records.list[i].node)
	}
}

// buildMappedContent writes the collected content as the graph's new content, each
// node once at its final size.
func (cp *conversionParameters) buildMappedContent() error {
	out := cp.out
	cp.out = nil
	return out.Build()
}

// Pass 3a: single-entity ontology mapping.
// mapSingleEntitiesToDraftOntology applies ssmeta mappings for non-complex STEP instances.
// Main classes become typed draft nodes; mapped object-property entities become predicates.
func (cp *conversionParameters) mapSingleEntitiesToDraftOntology() {
	for node, instanceType := range cp.records.simpleInstances() {
		entity := instanceType.mapping
		if entity.ontologyObject == nil {
			continue
		}

		switch entity.ontologyType {
		case ontologyMainClass:
			cp.mapOntologyMainClassInstance(node, entity)
		case ontologyObjectProperty:
			cp.mapOntologyObjectPropertyInstance(node, entity)
		}
	}
}

func (cp *conversionParameters) mapOntologyMainClassInstance(node sst.IBNode, entity entityMapping) {
	if len(entity.mainClassCandidates) > 0 {
		for _, class := range cp.selectOntologyMainClasses(node, entity.mainClassCandidates) {
			cp.addStatementIfMissing(node, &rdf.Type, class.VocabularyElement())
		}
	} else {
		cp.addStatement(node, &rdf.Type, entity.ontologyObject.InVocabulary().VocabularyElement())
	}
	if entity.name == MEASURE_REPRESENTATION_ITEM {
		cp.handleMeasureRepresentationItem(node)
		return
	}
	values := cp.records.get(node).MixedValues
	// A simple instance carries every attribute, so more mapped attributes than
	// values means a wrong mapping; applyMappedAttributes would shift silently.
	if mapped := len(entity.attributeOrders); mapped > len(values) {
		cp.recordAttributeCountMismatch(entity.name, mapped, len(values))
	}
	cp.applyMappedAttributes(node, entity.attributeOrders, values)
}

type attributeCountMismatch struct {
	mapped, values, instances int
}

func (cp *conversionParameters) recordAttributeCountMismatch(entityName string, mapped, values int) {
	if cp.attributeMismatches == nil {
		cp.attributeMismatches = make(map[string]attributeCountMismatch)
	}
	mismatch := cp.attributeMismatches[entityName]
	if mismatch.instances == 0 {
		mismatch.mapped, mismatch.values = mapped, values
	}
	mismatch.instances++
	cp.attributeMismatches[entityName] = mismatch
}

// Pass 3b: complex-entity ontology mapping.
// mapComplexEntitiesToDraftOntology maps complex STEP instances by applying each
// member entity's ontology attributes to the shared complex-instance node.
func (cp *conversionParameters) mapComplexEntitiesToDraftOntology() {
	for node, complexValue := range cp.records.complexInstances() {
		for _, instanceType := range complexValue {
			cp.mapComplexOntologyMember(node, instanceType)
		}
	}
}

func (cp *conversionParameters) mapComplexOntologyMember(node sst.IBNode, instanceType sst.IBNode) {
	rawValues, exists := cp.records.lookup(instanceType)
	if !exists {
		return
	}

	if isMeasureWithUnitName(rawValues.name) {
		cp.applyMeasureWithUnit(node, cp.extractMeasureWithUnit(instanceType))
		return
	}

	entity := cp.records.memberEntity(instanceType)
	switch rawValues.name {
	case GLOBAL_UNIT_ASSIGNED_CONTEXT:
		cp.handleGlobalUnitAssignedContext(node, instanceType)
		return
	case GLOBAL_UNCERTAINTY_ASSIGNED_CONTEXT:
		cp.handleGlobalUncertaintyAssignedContext(node, instanceType)
		return
	case QUALIFIED_REPRESENTATION_ITEM:
		if entity.ontologyObject != nil {
			cp.collectComplexOntologyClass(node, instanceType)
		}
		if len(rawValues.MixedValues) > 0 {
			cp.applyValueQualifiers(node, rawValues.MixedValues[0])
		}
	case REPRESENTATION_RELATIONSHIP,
		SHAPE_REPRESENTATION_RELATIONSHIP,
		REPRESENTATION_RELATIONSHIP_WITH_TRANSFORMATION:
		return
	}

	if entity.ontologyObject == nil {
		return
	}
	cp.collectComplexOntologyClass(node, instanceType)
	cp.applyMappedAttributes(node, entity.attributeOrders, rawValues.MixedValues)
}

func (cp *conversionParameters) collectComplexOntologyClass(node sst.IBNode, instanceType sst.IBNode) {
	ontologyObject := cp.records.memberEntity(instanceType).ontologyObject
	if ontologyObject == nil {
		return
	}
	if !slices.Contains(cp.collectComplexNodes[node], ontologyObject) {
		cp.collectComplexNodes[node] = append(cp.collectComplexNodes[node], ontologyObject)
	}
}

func (cp *conversionParameters) mapOntologyObjectPropertyInstance(node sst.IBNode, entity entityMapping) {
	ontologyObject := entity.ontologyObject
	if ontologyObject == nil {
		return
	}

	inVocabulary := ontologyObject.InVocabulary()
	if inVocabulary == nil || !inVocabulary.IsProperty() {
		return
	}
	if entity.name == CONTEXT_DEPENDENT_SHAPE_REPRESENTATION {
		return // Pass 5b connects the occurrence and shape Reifiers.
	}
	if cp.records.get(node).name == MEASURE_QUALIFICATION {
		cp.mapMeasureQualification(node)
		return
	}
	if cp.mapItemIdentifiedRepresentationUsage(node, ontologyObject) {
		return
	}

	mixedValues := cp.records.get(node).MixedValues
	attributeOrders := entity.attributeOrders
	if len(attributeOrders) == 0 || len(attributeOrders) > len(mixedValues) {
		return
	}

	var subject sst.IBNode
	var object sst.IBNode
	var propertyAttributes []sst.IBNode
	var propertyValues []interface{}
	for i, attribute := range attributeOrders {
		value := mixedValues[i]
		switch {
		case attribute.Is(&rdfs.Label):
			cp.applyLabelOrCommentAtPosition(node, value, 0)
		case attribute.Is(&rdfs.Comment):
			cp.applyLabelOrCommentAtPosition(node, value, 1)
		case attribute.Is(&rdfs.Domain):
			subject = cp.objectPropertyEndpoint(value)
		case attribute.Is(&rdfs.Range):
			object = cp.objectPropertyEndpoint(value)
		case attribute.InVocabulary() != nil && attribute.InVocabulary().IsProperty():
			propertyAttributes = append(propertyAttributes, attribute)
			propertyValues = append(propertyValues, value)
		}
	}
	if subject == nil || object == nil {
		return
	}
	if ontologyObject.Is(&rep.ItemDefinedTransformation) {
		cp.reifyAssemblyRelationship(node, subject, &rep.ItemDefinedTransformation, object)
		return
	}

	cp.addStatement(node, &rdf.Type, &owl.ObjectProperty)
	cp.addStatement(node, &rdfs.SubPropertyOf, inVocabulary.VocabularyElement())
	cp.applyMappedAttributes(node, propertyAttributes, propertyValues)
	cp.applyMappedAttributes(node, cp.directStepAttributeMapAttributes(entity.name), mixedValues[len(attributeOrders):])
	cp.addStatementIfMissing(subject, node, object)
}

func (cp *conversionParameters) mapItemIdentifiedRepresentationUsage(node sst.IBNode, property sst.IBNode) bool {
	if !propertyIsOrSubPropertyOf(property, &sso.RepresentationItemUsage, map[sst.IBNode]bool{}) {
		return false
	}

	mixedValues := cp.records.get(node).MixedValues
	if len(mixedValues) < 5 {
		return false
	}

	subject := cp.objectPropertyEndpoint(mixedValues[2])
	object := cp.objectPropertyEndpoint(mixedValues[4])
	if subject == nil || object == nil {
		return false
	}

	cp.addStatement(node, &rdf.Type, &owl.ObjectProperty)
	cp.addStatement(node, &rdfs.SubPropertyOf, property.InVocabulary().VocabularyElement())
	cp.applyLabelOrCommentAtPosition(node, mixedValues[0], 0)
	cp.applyLabelOrCommentAtPosition(node, mixedValues[1], 1)
	if usedRepresentation := cp.objectPropertyEndpoint(mixedValues[3]); usedRepresentation != nil {
		cp.addStatementIfMissing(node, &sso.ItemIdentifiedRepresentationUsage, usedRepresentation)
	}
	if len(mixedValues) > 5 {
		if placeholder := cp.objectPropertyEndpoint(mixedValues[5]); placeholder != nil {
			cp.addStatementIfMissing(node, &sso.DraughtingModelItemUsage_annotation_placeholder, placeholder)
		}
	}
	cp.addStatementIfMissing(subject, node, object)
	return true
}

func propertyIsOrSubPropertyOf(node sst.IBNode, property sst.Elementer, seen map[sst.IBNode]bool) bool {
	if node == nil || seen[node] {
		return false
	}
	if node.Is(property) {
		return true
	}

	seen[node] = true
	for _, object := range node.GetObjects(&rdfs.SubPropertyOf) {
		parent, ok := object.(sst.IBNode)
		if ok && propertyIsOrSubPropertyOf(parent, property, seen) {
			return true
		}
	}
	return false
}

func (cp *conversionParameters) directStepAttributeMapAttributes(entityName string) []sst.IBNode {
	entries := directStepAttributeMapIndex()[strings.ToLower(entityName)]
	nodes := make([]sst.IBNode, 0, len(entries))
	for _, entry := range entries {
		nodes = append(nodes, entry.node)
	}
	return nodes
}

type stepAttributeMapEntry struct {
	key  string
	node sst.IBNode
}

var (
	directStepAttributeMapIndexOnce  sync.Once
	directStepAttributeMapIndexCache map[string][]stepAttributeMapEntry
)

// directStepAttributeMapIndex groups the dictionary nodes carrying a
// ssmeta:StepImAttributeMap literal under that literal's entity-name prefix,
// each group sorted by the full literal, walking sst.StaticDictionary() once
// rather than once per entity name asked about.
func directStepAttributeMapIndex() map[string][]stepAttributeMapEntry {
	directStepAttributeMapIndexOnce.Do(func() {
		index := make(map[string][]stepAttributeMapEntry)
		sst.StaticDictionary().ForNamedGraphs(func(graph sst.NamedGraph) error {
			graph.ForIRINodes(func(node sst.IBNode) error {
				seenPrefixes := map[string]bool{}
				node.ForAll(func(_ int, subject, predicate sst.IBNode, object sst.Term) error {
					if subject != node || !predicate.Is(&ssmeta.StepImAttributeMap) {
						return nil
					}
					val, ok := stringValue(object)
					if !ok {
						return nil
					}
					key := strings.ToLower(val)
					dot := strings.Index(key, ".")
					if dot < 0 {
						return nil
					}
					prefix := key[:dot]
					if seenPrefixes[prefix] {
						return nil
					}
					seenPrefixes[prefix] = true
					index[prefix] = append(index[prefix], stepAttributeMapEntry{key: key, node: node})
					return nil
				})
				return nil
			})
			return nil
		})
		for prefix, entries := range index {
			sort.Slice(entries, func(i, j int) bool {
				return entries[i].key < entries[j].key
			})
			index[prefix] = entries
		}
		directStepAttributeMapIndexCache = index
	})
	return directStepAttributeMapIndexCache
}

// valueNode returns the node a raw value names. An aggregate or an enumeration value names cp.leftNode,
// so that it takes part in a mapping like a referenced instance, but every Triple naming it is dropped.
func (cp *conversionParameters) valueNode(value interface{}) (sst.IBNode, bool) {
	switch v := value.(type) {
	case sst.IBNode:
		return v, true
	case *rawList, *rawEnum:
		return cp.leftNode, true
	}
	return nil, false
}

func (cp *conversionParameters) objectPropertyEndpoint(value interface{}) sst.IBNode {
	node, ok := cp.valueNode(value)
	if !ok || cp.isSkippedParameterNode(node) {
		return nil
	}
	return cp.resolveDummyIRReference(node)
}

func (cp *conversionParameters) ibNodeAt(values []interface{}, index int) sst.IBNode {
	if index < 0 || index >= len(values) {
		return nil
	}
	node, ok := cp.valueNode(values[index])
	if !ok || cp.isSkippedParameterNode(node) {
		return nil
	}
	return node
}

// Attribute mapping and dummy IR normalization.
// These helpers write mapped attribute triples and preserve dummy wrapper meaning.
func (cp *conversionParameters) applyMappedAttributes(node sst.IBNode, ontologyAttributes []sst.IBNode, mixedValues []interface{}) {
	if len(mixedValues) == 0 || len(ontologyAttributes) == 0 {
		return
	}

	if len(ontologyAttributes) > len(mixedValues) {
		offset := len(ontologyAttributes) - len(mixedValues)
		ontologyAttributes = ontologyAttributes[offset:]
	}

	for i, mixedVal := range mixedValues {
		if i >= len(ontologyAttributes) {
			continue
		}
		attribute := ontologyAttributes[i]
		if attribute.Is(&ssmeta.StepImMapAttributeSpecial) {
			continue
		}
		if alternatives := cp.selectSetAlternatives(attribute); len(alternatives) > 0 {
			if err := cp.applyMappedSelectSet(node, alternatives, mixedVal); err != nil {
				cp.attributeMappingErr = errors.Join(cp.attributeMappingErr, fmt.Errorf("node %s: %w", nodeName(node), err))
			}
			continue
		}
		switch v := mixedVal.(type) {
		case sst.String:
			if cp.isValid(string(v)) {
				cp.addStatement(node, attribute.InVocabulary().VocabularyElement(), v)
			}
		case *rawList:
			cp.applyMappedCollectionAttribute(node, v, attribute)
		case *rawEnum:
			cp.applyMappedEnumAttribute(node, v, attribute)
		case sst.IBNode:
			if !cp.isSkippedParameterNode(v) {
				cp.applyMappedNodeAttribute(node, v, attribute)
			}
		case sst.Double, sst.Integer:
			cp.addStatement(node, attribute.InVocabulary().VocabularyElement(), mixedVal.(sst.Literal))
		}
	}
}

// A nested attribute-order list maps one SET of typed scalar SELECT members to
// separate predicates. Wrapper names, not SET order, select the mapping.
func (cp *conversionParameters) selectSetAlternatives(attribute sst.IBNode) map[string][]sst.IBNode {
	collection, ok := attribute.AsCollection()
	if !ok {
		return nil
	}
	alternatives := make(map[string][]sst.IBNode)
	for _, member := range collection.Members() {
		candidate, ok := member.(sst.IBNode)
		if !ok {
			continue
		}
		for _, mapping := range candidate.GetObjects(&ssmeta.StepImAttributeMap) {
			// Split SELECT entries use entity.attribute.defined_type paths.
			if name, ok := stringValue(mapping); ok && strings.Count(name, ".") == 2 {
				wrapper := strings.ToLower(name[strings.LastIndex(name, ".")+1:])
				if !slices.Contains(alternatives[wrapper], candidate) {
					alternatives[wrapper] = append(alternatives[wrapper], candidate)
				}
			}
		}
	}
	return alternatives
}

func (cp *conversionParameters) applyMappedSelectSet(node sst.IBNode, alternatives map[string][]sst.IBNode, value interface{}) error {
	set, ok := value.(*rawList)
	if !ok {
		return fmt.Errorf("SELECT mapping requires a SET of typed values")
	}
	type assignment struct {
		attribute sst.IBNode
		value     sst.Literal
	}
	var assignments []assignment
	for _, member := range set.members {
		typed, ok := member.(*rawList)
		if !ok {
			return fmt.Errorf("SELECT SET member is not a typed value")
		}
		if len(typed.members) < 2 {
			return fmt.Errorf("SELECT SET member must contain one wrapper and one literal")
		}
		definition, ok := typed.members[0].(*rawDefinedType)
		if !ok {
			return fmt.Errorf("SELECT SET member has no defined-type wrapper")
		}
		// A wrapper chain such as BOX_HEIGHT(POSITIVE_RATIO_MEASURE(3.5)) arrives flattened:
		// the outer wrapper picks the mapping and the literal comes last.
		literal, ok := typed.members[len(typed.members)-1].(sst.Literal)
		if !ok {
			return fmt.Errorf("SELECT %s requires a literal value", definition.name)
		}
		matches := alternatives[strings.ToLower(definition.name)]
		if len(matches) > 1 {
			return fmt.Errorf("SELECT %s has ambiguous ontology attribute mappings", definition.name)
		}
		if len(matches) == 0 || matches[0].InVocabulary() == nil {
			return fmt.Errorf("SELECT %s has no ontology attribute mapping", definition.name)
		}
		assignments = append(assignments, assignment{matches[0], literal})
	}
	// Validate the whole SET before writing any of its values.
	for _, assignment := range assignments {
		cp.addStatement(node, assignment.attribute.InVocabulary().VocabularyElement(), assignment.value)
	}
	return nil
}

func (cp *conversionParameters) applyMappedEnumAttribute(node sst.IBNode, value *rawEnum, attribute sst.IBNode) {
	if element, exists := cp.enumerationElement(attribute, value.name); exists {
		cp.addStatement(node, attribute.InVocabulary().VocabularyElement(), element)
	} else if boolValue, ok := stepBooleanValue(value.name); ok {
		cp.addStatement(node, attribute.InVocabulary().VocabularyElement(), sst.Boolean(boolValue))
	}
}

func (cp *conversionParameters) applyMappedNodeAttribute(node sst.IBNode, ibnodeVal sst.IBNode, attribute sst.IBNode) {
	var predicate sst.Node = attribute.InVocabulary().VocabularyElement()
	if attribute.Is(&rep.CurveWidth) {
		predicate = rep.CurveWidth_node
	} else if attribute.Is(&rep.PointStyle_marker_size) {
		predicate = rep.PointStyle_marker_size_node
	}
	cp.addStatement(node, predicate, cp.resolveDummyIRReference(ibnodeVal))
}

// Dummy IR handling has three hooks:
// references are resolved here, collection structures are normalized in
// applyMappedCollectionAttribute, and leftover dummy nodes are removed in cleanup.
func (cp *conversionParameters) resolveDummyIRReference(node sst.IBNode) sst.IBNode {
	if node == nil {
		return nil
	}

	rawAttrValues, exists := cp.records.lookup(node)
	if !exists {
		return node
	}

	switch rawAttrValues.name {
	case PRODUCT_DEFINITION_SHAPE:
		if definition := cp.ibNodeAt(rawAttrValues.MixedValues, 2); definition != nil {
			return definition
		}
	}
	return node
}

func (cp *conversionParameters) applyMappedCollectionAttribute(node sst.IBNode, collectionNode *rawList, attribute sst.IBNode) {
	// STEP trimming sets can contain both a point and a typed parameter value.
	if attribute.Is(&rep.Trim1) || attribute.Is(&rep.Trim2) {
		var parameter sst.Node = &rep.Trim1Parameter
		if attribute.Is(&rep.Trim2) {
			parameter = &rep.Trim2Parameter
		}
		var terms []sst.Term
		cp.collectCollectionTerms(collectionNode, attribute, &terms)
		for _, term := range terms {
			var predicate sst.Node = attribute.InVocabulary().VocabularyElement()
			switch value := term.(type) {
			case sst.Double:
				predicate = parameter
			case sst.Integer:
				real, _ := value.BigInt().Float64()
				predicate, term = parameter, sst.Double(real)
			}
			cp.addStatement(node, predicate, term)
		}
		return
	}

	// Owner-specific dummy IR normalizers preserve structure before cleanup.
	if attribute.Is(&rep.EdgeList) && cp.normalizePathListsFromOrientedEdgeIR(node, collectionNode) {
		return
	}

	inVocabulary := attribute.InVocabulary()
	if inVocabulary == nil {
		return
	}
	predicate := inVocabulary.VocabularyElement()
	asList := cp.attributeRangeIsRDFList(attribute, collectionNode)

	// The literal paths only take aggregates whose members all share one
	// datatype, so nested and mixed aggregates always reach the Term path.
	if literals := cp.getFloatCollection(collectionNode); len(literals) > 0 {
		cp.addCollectionLiterals(node, predicate, literals, asList)
		return
	}
	if literals := cp.getIntegerCollection(collectionNode); len(literals) > 0 {
		cp.addCollectionLiterals(node, predicate, literals, asList)
		return
	}
	collectionTree := cp.collectionTree(collectionNode)
	if len(collectionTree.Children) == 0 {
		return
	}
	if !asList {
		cp.addCollectionTermsAsStatements(node, attribute, collectionNode)
		return
	}
	if col := cp.createMultiDimensionalCollectionFromTree(collectionTree); col != nil {
		cp.addStatement(node, predicate, col)
	}
}

func (cp *conversionParameters) addCollectionLiterals(node sst.IBNode, predicate sst.Node, literals []sst.Literal, asList bool) {
	if asList {
		cp.addStatement(node, predicate, sst.NewLiteralCollection(literals[0], literals[1:]...))
		return
	}
	cp.addCollectionLiteralsAsStatements(node, predicate, literals)
}

// Path.edge_list stores oriented_edge dummy IR as edgeList plus orientationList.
func (cp *conversionParameters) normalizePathListsFromOrientedEdgeIR(node sst.IBNode, collection *rawList) bool {
	var edges []sst.Term
	var orientations []sst.Literal
	var consumed []sst.IBNode
	for _, member := range collection.members {
		memberNode, ok := member.(sst.IBNode)
		if !ok {
			return false
		}

		edge, orientation, ok := cp.orientedEdgeIRParts(memberNode)
		if !ok {
			return false
		}

		edges = append(edges, edge)
		orientations = append(orientations, orientation)
		consumed = append(consumed, memberNode)
	}

	cp.addStatement(node, &rep.EdgeList, cp.createCollection(edges...))
	cp.addStatement(node, &rep.OrientationList, sst.NewLiteralCollection(orientations[0], orientations[1:]...))
	for _, consumedNode := range consumed {
		cp.consumedIRNodes[consumedNode] = true
	}
	return true
}

// Future oriented_* dummy classes should add owner-specific normalizers.
func (cp *conversionParameters) orientedEdgeIRParts(node sst.IBNode) (sst.IBNode, sst.Literal, bool) {
	return cp.orientedEdgeIRPartsAt(node, 0)
}

// maxOrientedEdgeDepth stops oriented_edges that wrap each other in a cycle.
const maxOrientedEdgeDepth = 64

func (cp *conversionParameters) orientedEdgeIRPartsAt(node sst.IBNode, depth int) (sst.IBNode, sst.Literal, bool) {
	if !cp.isDummyIRNode(node) {
		return nil, nil, false
	}

	edgeValue, ok := cp.rawValueForAttribute(node, &rep.EdgeElement)
	if !ok {
		return nil, nil, false
	}
	edge, ok := cp.valueNode(edgeValue)
	if !ok || cp.isSkippedParameterNode(edge) {
		return nil, nil, false
	}

	orientationValue, ok := cp.rawValueForAttribute(node, &rep.Orientation)
	if !ok {
		return nil, nil, false
	}
	orientation, ok := cp.booleanLiteral(orientationValue)
	if !ok {
		return nil, nil, false
	}
	if !cp.isDummyIRNode(edge) {
		return edge, orientation, true
	}

	// The schema forbids an oriented_edge that wraps another; tolerate it with the edge underneath and the combined sense.
	if depth == maxOrientedEdgeDepth {
		return nil, nil, false
	}
	inner, innerOrientation, ok := cp.orientedEdgeIRPartsAt(edge, depth+1)
	if !ok {
		return nil, nil, false
	}
	return inner, sst.Boolean(orientation == innerOrientation), true
}

// recordMapping returns node's record and the ontology mapping of the entity the record is named after.
func (cp *conversionParameters) recordMapping(node sst.IBNode) (rawInstance, entityMapping, bool) {
	rec := cp.records.record(node)
	switch {
	case rec == nil:
		return rawInstance{}, entityMapping{}, false
	case rec.named != nil:
		return rec.rawInstance, rec.named.mapping, true
	}
	return rec.rawInstance, cp.ontologyEntity(rec.name), true
}

// isEnumerationNode reports whether node's record is named after an entity mapped to an enumeration class.
func (cp *conversionParameters) isEnumerationNode(node sst.IBNode) bool {
	if rec := cp.records.record(node); rec != nil && rec.named != nil {
		return rec.named.enumeration
	}
	_, entity, exists := cp.recordMapping(node)
	return exists && entity.ontologyObject != nil && nodeHasType(entity.ontologyObject, &ssmeta.EnumerationClass)
}

func (cp *conversionParameters) isDummyIRNode(node sst.IBNode) bool {
	if rec := cp.records.record(node); rec != nil && rec.named != nil {
		return rec.named.dummy
	}
	_, entity, exists := cp.recordMapping(node)
	return exists && entity.ontologyObject != nil && nodeHasType(entity.ontologyObject, &ssmeta.DummyStepIrClass)
}

func (cp *conversionParameters) rawValueForAttribute(node sst.IBNode, target sst.Elementer) (interface{}, bool) {
	rawAttrValues, entity, exists := cp.recordMapping(node)
	if !exists {
		return nil, false
	}

	attributes := entity.attributeOrders
	values := rawAttrValues.MixedValues
	if len(attributes) > len(values) {
		attributes = attributes[len(attributes)-len(values):]
	}

	for i, value := range values {
		if i >= len(attributes) {
			continue
		}
		if attributes[i].Is(target) {
			return value, true
		}
	}
	return nil, false
}

func (cp *conversionParameters) booleanLiteral(value interface{}) (sst.Literal, bool) {
	switch v := value.(type) {
	case sst.Boolean:
		return v, true
	case *rawEnum:
		boolValue, ok := stepBooleanValue(v.name)
		if !ok {
			return nil, false
		}
		return sst.Boolean(boolValue), true
	}
	return nil, false
}

func (cp *conversionParameters) collectionHasNestedCollection(collection *rawList) bool {
	return slices.ContainsFunc(collection.members, func(member interface{}) bool {
		_, isCollection := member.(*rawList)
		return isCollection
	})
}

func (cp *conversionParameters) attributeRangeIsRDFList(attribute sst.IBNode, value *rawList) bool {
	inVocab := attribute.InVocabulary()
	if inVocab == nil || inVocab.Range() == nil {
		return false
	}
	if _, ok := inVocab.Range().(rdf.KindList); ok {
		return true
	}
	// A typed SELECT value may itself be a list; an ordinary SET must stay a SET.
	typed := slices.ContainsFunc(value.members, func(member interface{}) bool {
		_, defined := member.(*rawDefinedType)
		return defined
	})
	if !typed || !cp.collectionHasNestedCollection(value) {
		return false
	}
	rangeNode, err := sst.StaticDictionary().IBNodeByVocabulary(inVocab.Range())
	if err != nil {
		return false
	}
	for _, union := range rangeNode.GetObjects(&owl.UnionOf) {
		if alternatives, ok := union.(sst.TermCollection); ok {
			for _, alternative := range alternatives.Members() {
				if node, ok := alternative.(sst.IBNode); ok {
					if _, ok := node.InVocabulary().(rdf.KindList); ok {
						return true
					}
				}
			}
		}
	}
	return false
}

func (cp *conversionParameters) addCollectionLiteralsAsStatements(node sst.IBNode, predicate sst.Node, literals []sst.Literal) {
	terms := make([]sst.Term, len(literals))
	for i, literal := range literals {
		terms[i] = literal
	}
	if err := cp.addStatements(node, predicate, terms); err != nil {
		panic(err)
	}
}

func (cp *conversionParameters) addCollectionTermsAsStatements(node, attribute sst.IBNode, collectionNode *rawList) {
	var terms []sst.Term
	cp.collectCollectionTerms(collectionNode, attribute, &terms)
	if err := cp.addStatements(node, attribute.InVocabulary().VocabularyElement(), terms); err != nil {
		panic(err)
	}
}

// collectCollectionTerms flattens collectionNode and its nested collections into
// terms, dropping members the conversion has already consumed elsewhere.
func (cp *conversionParameters) collectCollectionTerms(collection *rawList, attribute sst.IBNode, terms *[]sst.Term) {
	for _, member := range collection.members {
		switch v := member.(type) {
		case *rawList:
			cp.collectCollectionTerms(v, attribute, terms)
		case *rawEnum:
			if element, ok := cp.enumerationElement(attribute, v.name); ok {
				resolved, err := cp.graph.Stage().IBNodeByVocabulary(element)
				if err != nil {
					panic(err)
				}
				*terms = append(*terms, resolved)
			}
		case sst.IBNode:
			if !cp.isSkippedParameterNode(v) {
				*terms = append(*terms, v)
			}
		case sst.Literal:
			*terms = append(*terms, v)
		}
	}
}

func (cp *conversionParameters) replaceArrangedPartOfWithHasArrangedPart(graph sst.NamedGraph) {
	type arrangedPartLink struct {
		parent sst.IBNode
		child  sst.IBNode
	}

	links := make([]arrangedPartLink, 0)
	var nodes []sst.IBNode
	forPredicateUses(graph, &lci.ArrangedPartOf, func(s sst.IBNode, _ sst.Term) {
		nodes = append(nodes, s)
	})
	sst.ForDeleteTriples(nodes, func(_ int, node sst.IBNode, predicate sst.IBNode, object sst.Term) bool {
		if !predicate.Is(&lci.ArrangedPartOf) {
			return false
		}
		parent, ok := object.(sst.IBNode)
		if !ok {
			return false
		}
		if cp.shouldInvertArrangedPartOf(node, parent) {
			links = append(links, arrangedPartLink{parent: parent, child: node})
		}
		// Every arrangedPartOf goes; Pass 6 links a child that is not an lci:Individual to its owner instead.
		return true
	})

	for _, link := range links {
		cp.addStatementIfMissing(link.parent, &lci.HasArrangedPart, link.child)
	}
}

func (cp *conversionParameters) shouldInvertArrangedPartOf(child sst.IBNode, _ sst.IBNode) bool {
	return nodeHasTypeAssignableTo(child, &lci.Individual)
}

func (cp *conversionParameters) collapseSingleUseObjectPropertyPunning(graph sst.NamedGraph) {
	type propertyUse struct {
		subject   sst.IBNode
		predicate sst.IBNode
		object    sst.Term
	}

	candidates := make(map[sst.IBNode]sst.IBNode)
	typePredicate, objectProperty := stageVocabularyNode(graph, &rdf.Type), stageVocabularyNode(graph, &owl.ObjectProperty)
	if typePredicate == nil || objectProperty == nil {
		return
	}
	forTriples(graph, typePredicate, objectProperty, func(node sst.IBNode, _ sst.Term) bool {
		if !node.IsBlankNode() {
			if baseProperty, ok := metadataFreeObjectPropertyBase(node); ok {
				candidates[node] = baseProperty
			}
		}
		return true
	})

	uses := make(map[sst.IBNode][]propertyUse)
	referencedAsObject := make(map[sst.IBNode]bool)
	for property := range candidates {
		forTriples(graph, property, nil, func(subject sst.IBNode, object sst.Term) bool {
			if !subject.IsBlankNode() {
				uses[property] = append(uses[property], propertyUse{subject: subject, predicate: property, object: object})
			}
			return true
		})
		forTriples(graph, nil, property, func(subject sst.IBNode, _ sst.Term) bool {
			referencedAsObject[property] = !subject.IsBlankNode()
			return !referencedAsObject[property]
		})
	}

	for property := range candidates {
		propertyUses := uses[property]
		if len(propertyUses) != 1 || referencedAsObject[property] {
			continue
		}

		use := propertyUses[0]
		use.subject.ForDelete(func(_ int, subject sst.IBNode, predicate sst.IBNode, _ sst.Term) bool {
			return subject == use.subject && predicate == use.predicate
		})
		baseProperty := candidates[property]
		cp.addStatementIfMissing(use.subject, baseProperty, use.object)
		property.Delete()
	}
}

func metadataFreeObjectPropertyBase(node sst.IBNode) (sst.IBNode, bool) {
	if node.InVocabulary() != nil ||
		!nodeHasObject(node, &rdf.Type, &owl.ObjectProperty) {
		return nil, false
	}

	baseProperties := make([]sst.IBNode, 0, 1)
	metadataFree := true
	node.ForAll(func(_ int, subject sst.IBNode, predicate sst.IBNode, object sst.Term) error {
		if subject != node {
			return nil
		}
		if predicate.Is(&rdf.Type) {
			typeNode, ok := object.(sst.IBNode)
			if ok && typeNode.Is(&owl.ObjectProperty) {
				return nil
			}
		}
		if predicate.Is(&rdfs.SubPropertyOf) {
			parentProperty, ok := object.(sst.IBNode)
			if ok && parentProperty.InVocabulary() != nil && parentProperty.InVocabulary().IsProperty() {
				baseProperties = append(baseProperties, parentProperty)
				return nil
			}
		}
		metadataFree = false
		return nil
	})
	if !metadataFree || len(baseProperties) != 1 {
		return nil, false
	}
	return baseProperties[0], true
}

func nodeHasObject(node sst.IBNode, predicate sst.Node, expected sst.Elementer) bool {
	for _, object := range node.GetObjects(predicate) {
		objectNode, ok := object.(sst.IBNode)
		if ok && objectNode.Is(expected) {
			return true
		}
	}
	return false
}

// isSkippedParameterNode reports whether node stands for an indeterminate, derived or empty-aggregate
// value, which pass 3 treats as a value rather than dereferencing as a STEP instance.
func (cp *conversionParameters) isSkippedParameterNode(node sst.IBNode) bool {
	return node.Is(&ssmeta.IndeterminateValue) ||
		node.Is(&ssmeta.DerivedValue) ||
		node.Is(&ssmeta.EmptyAgggregateValue)
}

// An ontology class node's triplex window is dominated by the incoming rdf:type
// edge of every one of its instances, so a file with many instances of one class
// rescans that same growing window once per instance.
//
// nodeHasTypeCache holds the answer per (node, type) pair for static-dictionary
// nodes only: those are loaded once and never modified, so an entry stays valid
// for the process's lifetime. Nodes of the graph being converted are excluded —
// their types change as the conversion runs. The mutex is there because Import
// can run concurrently.
var (
	nodeHasTypeCache   = map[nodeHasTypeKey]bool{}
	nodeHasTypeCacheMu sync.Mutex
)

type nodeHasTypeKey struct {
	node sst.IBNode
	typ  sst.Element
}

var (
	staticDictionaryGraphsOnce sync.Once
	staticDictionaryGraphSet   map[sst.NamedGraph]bool
)

func staticDictionaryGraphs() map[sst.NamedGraph]bool {
	staticDictionaryGraphsOnce.Do(func() {
		graphs := make(map[sst.NamedGraph]bool)
		sst.StaticDictionary().ForNamedGraphs(func(graph sst.NamedGraph) error {
			graphs[graph] = true
			return nil
		})
		staticDictionaryGraphSet = graphs
	})
	return staticDictionaryGraphSet
}

func nodeHasType(node sst.IBNode, typ sst.Elementer) bool {
	if !staticDictionaryGraphs()[node.OwningGraph()] {
		return nodeHasDirectType(node, typ)
	}

	// A generated vocabulary constant can embed a map, which makes the Elementer
	// interface value unhashable; Element is the comparable identity behind it.
	key := nodeHasTypeKey{node, typ.VocabularyElement()}

	nodeHasTypeCacheMu.Lock()
	result, ok := nodeHasTypeCache[key]
	nodeHasTypeCacheMu.Unlock()
	if ok {
		return result
	}

	result = nodeHasDirectType(node, typ)

	nodeHasTypeCacheMu.Lock()
	nodeHasTypeCache[key] = result
	nodeHasTypeCacheMu.Unlock()
	return result
}

func nodeHasDirectType(node sst.IBNode, typ sst.Elementer) bool {
	for _, object := range node.GetObjects(&rdf.Type) {
		typeNode, ok := object.(sst.IBNode)
		if ok && typeNode.Is(typ) {
			return true
		}
	}
	return false
}

func nodeHasTypeAssignableTo(node sst.IBNode, typ sst.Elementer) bool {
	expected := typ.VocabularyElement()
	for _, object := range node.GetObjects(&rdf.Type) {
		typeNode, ok := object.(sst.IBNode)
		if !ok {
			continue
		}
		if typeNode.Is(typ) {
			return true
		}
		if info := typeNode.InVocabulary(); info != nil && info.IsMainClass(expected) {
			return true
		}
	}
	return false
}

// Passes 3 and 4 write the mapped content into cp.out, which Build turns into the
// graph's new content; later passes edit the graph itself. These helpers pick the target.
// cp.leftNode leaves the graph at Build, which drops collected Triples naming it;
// later Triples naming it are skipped likewise.

// addStatement writes a Triple that must be new, as IBNode.AddStatement does.
func (cp *conversionParameters) addStatement(node sst.IBNode, predicate sst.Node, object sst.Term) {
	if cp.out == nil {
		if !cp.namesNodeThatLeft(node, predicate, object) {
			node.AddStatement(predicate, object)
		}
		return
	}
	if !cp.out.Add(node, predicate, object) {
		panic(sst.ErrDuplicateTriplex)
	}
}

// addStatementIfMissing writes (node, predicate, object) unless already present,
// leaning on the uniqueness check of GraphBuilder.Add or, after Build, AddStatementAlt
// rather than pre-scanning the node's Triples a second time with CheckTriple. Both agree
// on what a duplicate is: literals by value, nodes by identity, which is what p21
// produces as long as it reuses one cached node per STEP instance.
func (cp *conversionParameters) addStatementIfMissing(node sst.IBNode, predicate sst.Node, object sst.Term) {
	if cp.out != nil {
		cp.out.Add(node, predicate, object)
		return
	}
	if cp.namesNodeThatLeft(node, predicate, object) {
		return
	}
	if err := node.AddStatementAlt(predicate, object); err != nil && !errors.Is(err, sst.ErrDuplicateTriplex) {
		panic(err)
	}
}

func (cp *conversionParameters) addStatements(node sst.IBNode, predicate sst.Node, objects []sst.Term) error {
	if cp.out == nil {
		return node.AddStatements(predicate, objects)
	}
	for _, object := range objects {
		cp.out.Add(node, predicate, object)
	}
	return nil
}

func (cp *conversionParameters) createCollection(members ...sst.Term) sst.TermCollection {
	if cp.out == nil {
		return cp.graph.CreateCollection(members...)
	}
	return cp.out.CreateCollection(members...)
}

func (cp *conversionParameters) createIRIReifier(subject sst.Node, predicate sst.Node, object sst.Term) sst.IBNode {
	if cp.out == nil && !cp.namesNodeThatLeft(subject, predicate, object) {
		return cp.graph.CreateIRIReifier("", subject, predicate, object)
	}
	reifier := cp.graph.CreateIRINode("")
	if cp.out != nil {
		cp.out.Keep(reifier)
	}
	cp.addStatement(reifier, &rdf.Type, &rdf.Statement)
	cp.addStatement(reifier, &rdf.Subject, subject)
	cp.addStatement(reifier, &rdf.Predicate, predicate)
	cp.addStatement(reifier, &rdf.Object, object)
	return reifier
}

// namesNodeThatLeft reports whether a term is a node that left the graph at Build.
func (cp *conversionParameters) namesNodeThatLeft(terms ...sst.Term) bool {
	for _, term := range terms {
		if node, ok := term.(sst.IBNode); ok && node.IsValid() {
			if g := node.OwningGraph(); g != cp.graph && g.IRI() == cp.graph.IRI() {
				return true
			}
		}
	}
	return false
}

// forAllTriples is node.ForAll, plus the Triples collected so far with node as subject.
func (cp *conversionParameters) forAllTriples(node sst.IBNode, f func(s, p sst.IBNode, o sst.Term)) {
	node.ForAll(func(_ int, s, p sst.IBNode, o sst.Term) error {
		f(s, p, o)
		return nil
	})
	if cp.out != nil {
		cp.out.ForTriples(node, func(p sst.IBNode, o sst.Term) { f(node, p, o) })
	}
}

// typeObjects returns the rdf:type objects of node, including those collected so far.
func (cp *conversionParameters) typeObjects(node sst.IBNode) []sst.Term {
	types := node.GetObjects(&rdf.Type)
	if cp.out != nil {
		types = append(types, cp.out.Objects(node, &rdf.Type)...)
	}
	return types
}

// Collection conversion helpers.
// These functions preserve scalar and nested STEP aggregate values as RDF collections.
func (cp *conversionParameters) getFloatCollection(value *rawList) []sst.Literal {
	return homogeneousLiteralMembers[sst.Double](value)
}

// homogeneousLiteralMembers returns the members of value only when every one is
// a T. A mixed aggregate, such as a SELECT of measures and entity references,
// yields nil so the caller keeps all of its members as Terms instead of only the
// T literals.
func homogeneousLiteralMembers[T sst.Literal](value *rawList) []sst.Literal {
	members := make([]sst.Literal, 0, len(value.members))
	for _, member := range value.members {
		literal, ok := member.(T)
		if !ok {
			return nil
		}
		members = append(members, literal)
	}
	return members
}

func stepBooleanValue(boolValue string) (bool, bool) {
	switch strings.ToUpper(boolValue) {
	case "T":
		return true, true
	case "F":
		return false, true
	}
	return false, false
}

func (cp *conversionParameters) getIntegerCollection(value *rawList) []sst.Literal {
	return homogeneousLiteralMembers[sst.Integer](value)
}

func (cp *conversionParameters) collectionTree(value *rawList) *collectionTreeNode {
	root := &collectionTreeNode{Value: value}
	cp.appendCollectionTreeChildren(value, root)
	return root
}

func (cp *conversionParameters) appendCollectionTreeChildren(value *rawList, currentNode *collectionTreeNode) {
	for _, member := range value.members {
		child := &collectionTreeNode{Value: member}
		currentNode.Children = append(currentNode.Children, child)
		if nested, isCollection := member.(*rawList); isCollection {
			cp.appendCollectionTreeChildren(nested, child)
		}
	}
}

func (cp *conversionParameters) createMultiDimensionalCollectionFromTree(root *collectionTreeNode) sst.Term {
	if len(root.Children) == 0 {
		switch v := root.Value.(type) {
		case sst.IBNode:
			if cp.isSkippedParameterNode(v) {
				return nil
			}
			return v
		case sst.Literal:
			return v
		}
		return nil
	}

	var innerCols []sst.Term
	definedTypeWrapper := false
	for _, child := range root.Children {
		if _, defined := child.Value.(*rawDefinedType); defined {
			definedTypeWrapper = true
		}
		if col := cp.createMultiDimensionalCollectionFromTree(child); col != nil {
			innerCols = append(innerCols, col)
		}
	}

	if len(innerCols) == 0 {
		return nil
	}
	if definedTypeWrapper && len(innerCols) == 1 {
		return innerCols[0]
	}
	return cp.createCollection(innerCols...)
}

// Pass 4: complex-instance type finalization.
// assignComplexOntologyTypes assigns final types for complex instances after all
// member attributes were mapped, keeping the most specific compatible main classes.
func (cp *conversionParameters) assignComplexOntologyTypes() {
	parentMap := make(map[sst.IBNode]sst.IBNode)
	hierarchyLevelMap := make(map[sst.IBNode]int)

	// Build a local class hierarchy for complex member type selection.
	for _, arrayOfNode := range cp.collectComplexNodes {
		for _, node := range arrayOfNode {
			node.ForAll(func(_ int, s, p sst.IBNode, o sst.Term) error {
				if o.TermKind() == sst.TermKindIBNode || o.TermKind() == sst.TermKindTermCollection {
					if p.Is(&rdfs.SubClassOf) && o.(sst.IBNode) != node {
						parentMap[node] = o.(sst.IBNode)
					}
				}
				return nil
			})
		}
	}

	for node := range parentMap {
		hierarchyLevelMap[node] = cp.getHierarchyLevel(node, parentMap)
	}

	cp.sortAndReverseNodes(hierarchyLevelMap)

	for selectedNode, arrayOfNode := range cp.collectComplexNodes {
		mainClasses := cp.selectOntologyMainClasses(selectedNode, arrayOfNode)
		for _, mainClass := range mainClasses {
			cp.addStatement(selectedNode, &rdf.Type, mainClass.VocabularyElement())
		}
		if len(mainClasses) == 0 && !cp.hasMappedMeasureQuantityType(selectedNode) {
			continue
		}
		for _, node := range arrayOfNode {
			if nodeHasType(node, &ssmeta.OptionClass) {
				cp.addStatementIfMissing(selectedNode, &rdf.Type, node.InVocabulary().VocabularyElement())
			}
		}
	}
}

func (cp *conversionParameters) selectOntologyMainClasses(selectedNode sst.IBNode, arrayOfNode []sst.IBNode) []sst.ElementInformer {
	var mainClasses []sst.ElementInformer
	for _, node := range arrayOfNode {
		inVocabulary := node.InVocabulary()
		if inVocabulary == nil || !inVocabulary.IsMainClass(sst.Element{}) || nodeHasType(node, &ssmeta.ConnotationalClass) {
			continue
		}
		if nodeHasType(node, &ssmeta.OptionClass) && !nodeHasType(node, &ssmeta.MainClass) {
			continue
		}
		if cp.shouldSkipMeasureRepresentationMainClass(selectedNode, node, arrayOfNode) {
			continue
		}

		candidate := inVocabulary.VocabularyElement()
		skipCandidate := false
		keptMainClasses := mainClasses[:0]
		for _, existing := range mainClasses {
			existingElement := existing.VocabularyElement()
			switch {
			case existingElement == candidate:
				skipCandidate = true
				keptMainClasses = append(keptMainClasses, existing)
			case inVocabulary.IsMainClass(existingElement):
				// Candidate is more specific than the existing main class.
			case existing.IsMainClass(candidate):
				// Existing main class is more specific than the candidate.
				skipCandidate = true
				keptMainClasses = append(keptMainClasses, existing)
			default:
				keptMainClasses = append(keptMainClasses, existing)
			}
		}
		mainClasses = keptMainClasses
		if !skipCandidate {
			mainClasses = append(mainClasses, inVocabulary)
		}
	}
	return mainClasses
}

func (cp *conversionParameters) sortAndReverseNodes(hierarchyLevelMap map[sst.IBNode]int) {
	for key, arrayOfNode := range cp.collectComplexNodes {
		sort.Slice(arrayOfNode, func(i, j int) bool {
			return hierarchyLevelMap[arrayOfNode[i]] < hierarchyLevelMap[arrayOfNode[j]]
		})
		for i, j := 0, len(arrayOfNode)-1; i < j; i, j = i+1, j-1 {
			arrayOfNode[i], arrayOfNode[j] = arrayOfNode[j], arrayOfNode[i]
		}
		cp.collectComplexNodes[key] = arrayOfNode
	}
}

func (cp *conversionParameters) getHierarchyLevel(node sst.IBNode, parentMap map[sst.IBNode]sst.IBNode) int {
	level := 0
	for ; parentMap[node] != nil; node = parentMap[node] {
		level++
	}
	return level
}

// Pass 5: explicit SST semantic lifting.
// These helpers add SST concepts that are not direct ssmeta attribute mappings.
// mapExplicitSSTSemantics runs the explicit PDM, measure, and occurrence mappers.
func (cp *conversionParameters) mapExplicitSSTSemantics() {
	cp.applyBasicAttributes()
	for node, instanceType := range cp.records.simpleInstances() {
		if instanceType.mapping.ontologyObject != nil {
			continue
		}
		if cp.isMeasureWithUnitNode(node) {
			cp.applyMeasureWithUnit(node, cp.extractMeasureWithUnit(node))
		}
		cp.mapExplicitSSTEntity(node, instanceType)
	}
}

// applyBasicAttributes moves attributes added through the STEP BASIC_ATTRIBUTE
// schema onto the entities they describe.
func (cp *conversionParameters) applyBasicAttributes() {
	var addText func(interface{}, sst.Node, string)
	addText = func(targetValue interface{}, predicate sst.Node, text string) {
		if !cp.isValid(text) {
			return
		}
		switch target := targetValue.(type) {
		case *rawList:
			for _, member := range target.members {
				addText(member, predicate, text)
			}
		case sst.IBNode:
			// An attribute describing an omitted value resolves to a shared
			// vocabulary placeholder: nothing to describe, and not writable.
			if target != nil && !cp.isSkippedParameterNode(target) {
				cp.addStatementIfMissing(target, predicate, sst.String(text))
			}
		}
	}

	addGenericAttributes := func(attributeValue interface{}, targetValue interface{}) {
		if collection, ok := attributeValue.(*rawList); ok {
			for _, member := range collection.members {
				if attributeNode, ok := member.(sst.IBNode); ok {
					values := cp.records.get(attributeNode)
					if values.name == GENERIC_ATTRIBUTE && len(values.MixedValues) > 0 {
						if text, ok := stringValue(values.MixedValues[0]); ok {
							addText(targetValue, &rdfs.Comment, text)
						}
					}
				}
			}
			return
		}
		attribute, ok := attributeValue.(sst.IBNode)
		if !ok || attribute == nil {
			return
		}
		values := cp.records.get(attribute)
		if values.name == GENERIC_ATTRIBUTE && len(values.MixedValues) > 0 {
			if text, ok := stringValue(values.MixedValues[0]); ok {
				addText(targetValue, &rdfs.Comment, text)
			}
		}
	}

	for _, values := range cp.records.all() {
		if len(values.MixedValues) < 2 {
			continue
		}

		switch values.name {
		case AGGREGATE_ID_ATTRIBUTE, ID_ATTRIBUTE:
			if text, ok := stringValue(values.MixedValues[0]); ok {
				addText(values.MixedValues[1], &sso.ID, text)
			}
		case DESCRIPTION_ATTRIBUTE:
			if text, ok := stringValue(values.MixedValues[0]); ok {
				addText(values.MixedValues[1], &rdfs.Comment, text)
			}
		case NAME_ATTRIBUTE:
			if text, ok := stringValue(values.MixedValues[0]); ok {
				addText(values.MixedValues[1], &rdfs.Label, text)
			}
		case GENERIC_ATTRIBUTE_ASSIGNMENT:
			addGenericAttributes(values.MixedValues[0], values.MixedValues[1])
		case GENERIC_ATTRIBUTE_LIST_ASSIGNMENT:
			if len(values.MixedValues) > 2 {
				addGenericAttributes(values.MixedValues[2], values.MixedValues[1])
			}
		case OBJECT_ROLE, ROLE_ASSOCIATION:
			// These entities route role metadata but do not define an RDF predicate.
		}
	}
}

func (cp *conversionParameters) mapExplicitSSTEntity(node sst.IBNode, instanceType *rawEntity) {
	switch instanceType.name {
	case PRODUCT:
		cp.convertPDMCollection(node)
	case INTEGER_REPRESENTATION_ITEM:
		cp.convertIntegerRepresentationItem(node)
	case NEXT_ASSEMBLY_USAGE_OCCURRENCE:
		cp.convertNextOccurrence(node)
	}
}

func (cp *conversionParameters) convertIntegerRepresentationItem(node sst.IBNode) {
	rawAttrValues, ok := cp.records.lookup(node)
	if !ok || len(rawAttrValues.MixedValues) < 2 {
		return
	}

	cp.addStatementIfMissing(node, &rdf.Type, &rep.ValueRepresentationItem)
	if label, ok := stringValue(rawAttrValues.MixedValues[0]); ok && cp.isValid(label) {
		cp.addStatementIfMissing(node, &rdfs.Label, sst.String(label))
	}
	if value, ok := integerValue(rawAttrValues.MixedValues[1]); ok {
		cp.addStatementIfMissing(node, &rdf.Value, value)
	}
}

func stringValue(value interface{}) (string, bool) {
	if v, ok := value.(sst.String); ok {
		return string(v), true
	}
	return "", false
}

func integerValue(value interface{}) (sst.Integer, bool) {
	switch v := value.(type) {
	case sst.Integer:
		return v, true
	case sst.Double:
		return integerFromFloat(float64(v))
	default:
		return sst.Integer{}, false
	}
}

func integerFromFloat(value float64) (sst.Integer, bool) {
	integer := int64(value)
	if float64(integer) != value {
		return sst.Integer{}, false
	}
	return sst.IntegerOf(integer), true
}

// Pass 5b: assembly occurrence and representation relationship lifting.
// convertNextOccurrence maps a NEXT_ASSEMBLY_USAGE_OCCURRENCE into the SST
// asserted occurrence relationship, its Reifier, and its sso:SingleOccurrence.
func (cp *conversionParameters) convertNextOccurrence(node sst.IBNode) {
	singleInstance := cp.singleOccurrenceForNextOccurrence(node)
	cp.populateSingleOccurrence(node, singleInstance)
	cp.attachContextDependentShapeRepresentations(node)
}

func (cp *conversionParameters) populateSingleOccurrence(node sst.IBNode, singleInstance sst.IBNode) {
	for i, nextOccurrence := range cp.records.get(node).MixedValues {
		nextText, _ := stringValue(nextOccurrence)
		if cp.isValid(nextText) {
			switch i {
			case 0, 5:
				cp.addStatementIfMissing(singleInstance, &sso.ID, sst.String(nextText))
			case 1:
				cp.addStatementIfMissing(singleInstance, &rdfs.Label, sst.String(nextText))
			case 2:
				cp.addStatementIfMissing(singleInstance, &rdfs.Comment, sst.String(nextText))
			}
		}
		if nextIbnode, ok := cp.valueNode(nextOccurrence); ok {
			if i == 3 {
				cp.reifyAssemblyRelationship(node, nextIbnode, &sso.NextAssemblyOccurrenceUsage, singleInstance)
			}
			if i == 4 {
				cp.addStatementIfMissing(singleInstance, lci.IsDefinedBy, nextIbnode)
			}
		}
	}
}

func (cp *conversionParameters) attachContextDependentShapeRepresentations(node sst.IBNode) {
	occurrence := cp.assemblyReifiers[node]
	if occurrence == nil {
		return
	}
	for _, shape := range cp.rawNodesReferencing(node) {
		if cp.records.get(shape).name != PRODUCT_DEFINITION_SHAPE {
			continue
		}
		for _, context := range cp.rawNodesReferencing(shape) {
			values := cp.records.get(context)
			if values.name != CONTEXT_DEPENDENT_SHAPE_REPRESENTATION {
				continue
			}
			if relationship := cp.mapShapeRepresentationRelationship(cp.ibNodeAt(values.MixedValues, 0)); relationship != nil {
				cp.addStatementIfMissing(occurrence, &sso.ContextDependentShapeRepresentation, relationship)
			}
		}
	}
}

func (cp *conversionParameters) singleOccurrenceForNextOccurrence(node sst.IBNode) sst.IBNode {
	if cp.singleOccurrenceMap == nil {
		cp.singleOccurrenceMap = make(map[sst.IBNode]sst.IBNode)
	}
	if singleOccurrence := cp.singleOccurrenceMap[node]; singleOccurrence != nil {
		return singleOccurrence
	}

	singleOccurrence := cp.graph.CreateIRINode("", &sso.SingleOccurrence)
	cp.singleOccurrenceMap[node] = singleOccurrence
	return singleOccurrence
}

func (cp *conversionParameters) mapShapeRepresentationRelationship(complexNode sst.IBNode) sst.IBNode {
	var values []interface{}
	var operator sst.IBNode
	for _, member := range cp.records.members(complexNode) {
		raw := cp.records.get(member)
		switch raw.name {
		case REPRESENTATION_RELATIONSHIP:
			values = raw.MixedValues
		case REPRESENTATION_RELATIONSHIP_WITH_TRANSFORMATION:
			operator = cp.ibNodeAt(raw.MixedValues, 0)
		}
	}
	reifier := cp.reifyAssemblyRelationship(complexNode,
		cp.ibNodeAt(values, 3), &rep.ShapeRepresentationRelationshipWithPlacementTransformation, cp.ibNodeAt(values, 2))
	if reifier == nil {
		return nil
	}
	for i, value := range values {
		cp.applyLabelOrCommentAtPosition(reifier, value, i)
	}
	// Pass 3 already converted ITEM_DEFINED_TRANSFORMATION; other operators stay as nodes.
	if operator != nil {
		if mapped := cp.assemblyReifiers[operator]; mapped != nil {
			operator = mapped
		}
		cp.addStatementIfMissing(reifier, &rep.TransformationOperator, operator)
	}
	return reifier
}

// Source identity distinguishes repeated STEP relationships with identical endpoints.
// Creating a Reifier does not assert its Triple, so both operations are required.
func (cp *conversionParameters) reifyAssemblyRelationship(source, subject sst.IBNode, predicate sst.Node, object sst.Term) sst.IBNode {
	if subject == nil || object == nil {
		return nil
	}
	if reifier := cp.assemblyReifiers[source]; reifier != nil {
		return reifier
	}
	cp.addStatementIfMissing(subject, predicate, object)
	reifier := cp.createIRIReifier(subject, predicate, object)
	cp.assemblyReifiers[source] = reifier
	return reifier
}

// After raw attribute collections are removed, only semantic references remain.
// Transfer them and the relationship metadata before deleting the old nodes.
func (cp *conversionParameters) replaceReifiedAssemblyNodes() {
	if len(cp.assemblyReifiers) == 0 {
		return
	}
	rewriteCollectionMembers(cp.graph, cp.assemblyReifiers)
	type triple struct {
		subject   sst.IBNode
		predicate sst.IBNode
		object    sst.Term
	}
	var rewrites []triple
	for source := range cp.assemblyReifiers {
		source.ForAll(func(_ int, subject, predicate sst.IBNode, object sst.Term) error {
			if reifier := cp.assemblyReifiers[subject]; reifier != nil {
				if predicate.Is(&rdf.Type) {
					return nil
				}
				subject = reifier
			}
			if target, ok := object.(sst.IBNode); ok {
				if reifier := cp.assemblyReifiers[target]; reifier != nil {
					object = reifier
				}
			}
			rewrites = append(rewrites, triple{subject, predicate, object})
			return nil
		})
	}
	sources := make([]sst.IBNode, 0, len(cp.assemblyReifiers))
	for source := range cp.assemblyReifiers {
		sources = append(sources, source)
	}
	sst.DeleteNodes(sources)
	for _, rewrite := range rewrites {
		cp.addStatementIfMissing(rewrite.subject, rewrite.predicate, rewrite.object)
	}
}

// Pass 6: property-definition representation lifting.
// An exact PROPERTY_DEFINITION becomes the predicate connecting its semantic
// product owner directly to the represented value or representation.
func (cp *conversionParameters) mapPropertyDefinitionRepresentations() {
	for relationship, values := range cp.records.all() {
		if (values.name != PROPERTY_DEFINITION_REPRESENTATION && values.name != SHAPE_DEFINITION_REPRESENTATION) ||
			len(values.MixedValues) < 2 {
			continue
		}

		property := cp.ibNodeAt(values.MixedValues, 0)
		representation := cp.ibNodeAt(values.MixedValues, 1)
		if property == nil || representation == nil || cp.records.get(property).name != PROPERTY_DEFINITION {
			continue
		}

		owner := cp.propertyDefinitionOwner(property)
		if owner == nil {
			continue
		}

		cp.addStatementIfMissing(property, &rdf.Type, &lci.PropertyDefinition)
		cp.applyPropertyDefinitionMetadata(property)

		if cp.collapsePlainPMIValueRepresentation(owner, property, relationship, representation) {
			continue
		}

		cp.addStatementIfMissing(owner, property, representation)
		cp.consumedIRNodes[relationship] = true
	}
}

// Shared or annotated representations must retain their identity and metadata.
func (cp *conversionParameters) collapsibleShapeDimension(relationship sst.IBNode, values rawInstance) (sst.IBNode, sst.IBNode) {
	if values.name != DIMENSIONAL_CHARACTERISTIC_REPRESENTATION || len(values.MixedValues) != 2 {
		return nil, nil
	}
	dimension := cp.ibNodeAt(values.MixedValues, 0)
	representation := cp.ibNodeAt(values.MixedValues, 1)
	if dimension == nil || representation == nil || !dimension.CheckTriple(relationship, representation) ||
		!cp.rawNodeIsReferencedOnlyBy(representation, relationship) {
		return nil, nil
	}
	representationValues := cp.records.get(representation)
	if representationValues.name != SHAPE_DIMENSION_REPRESENTATION || len(representationValues.MixedValues) != 3 {
		return nil, nil
	}
	name, ok := stringValue(representationValues.MixedValues[0])
	if !ok || name != "" {
		return nil, nil
	}
	return dimension, representation
}

// A theoretical dimensional note qualifies the quantity independently of wrapper removal.
func (cp *conversionParameters) qualifyTheoreticalShapeDimensions() {
	for relationship, values := range cp.records.all() {
		_, representation := cp.collapsibleShapeDimension(relationship, values)
		if representation == nil {
			continue
		}
		items := representation.GetObjects(&rep.Item)
		if len(items) != 2 {
			continue
		}
		quantity, quantityOK := items[0].(sst.IBNode)
		note, noteOK := items[1].(sst.IBNode)
		if !quantityOK || !noteOK {
			continue
		}
		if cp.hasMappedMeasureQuantityType(note) {
			quantity, note = note, quantity
		}
		if !cp.hasMappedMeasureQuantityType(quantity) || nodeHasTypeAssignableTo(quantity, &rep.GeometricRepresentationItem) ||
			!cp.rawNodeIsReferencedOnlyBy(quantity, representation) || !cp.rawNodeIsReferencedOnlyBy(note, representation) {
			continue
		}
		noteValues := cp.records.get(note)
		if noteValues.name != DESCRIPTIVE_REPRESENTATION_ITEM || len(noteValues.MixedValues) != 2 {
			continue
		}
		label, _ := stringValue(noteValues.MixedValues[0])
		comment, _ := stringValue(noteValues.MixedValues[1])
		if label != "dimensional note" || comment != "theoretical" {
			continue
		}

		representation.ForDelete(func(_ int, subject, predicate sst.IBNode, object sst.Term) bool {
			return subject == representation && predicate.Is(&rep.Item) && object == note
		})
		cp.addStatementIfMissing(quantity, &rdf.Type, &lci.TheoreticalExactQuantity)
		cp.consumedIRNodes[note] = true
	}
}

func (cp *conversionParameters) collapseSingleQuantityShapeDimensions() {
	for relationship, values := range cp.records.all() {
		dimension, representation := cp.collapsibleShapeDimension(relationship, values)
		if representation == nil {
			continue
		}
		items := representation.GetObjects(&rep.Item)
		if len(items) != 1 {
			continue
		}
		quantity, ok := items[0].(sst.IBNode)
		if !ok || !cp.hasMappedMeasureQuantityType(quantity) || nodeHasTypeAssignableTo(quantity, &rep.GeometricRepresentationItem) ||
			!cp.rawNodeIsReferencedOnlyBy(quantity, representation) {
			continue
		}
		dimension.ForDelete(func(_ int, subject, predicate sst.IBNode, object sst.Term) bool {
			return subject == dimension && predicate == relationship && object == representation
		})
		cp.addStatementIfMissing(dimension, relationship, quantity)
		cp.consumedIRNodes[representation] = true
	}
}

type pmiValueProjection struct {
	predicate       sst.IBNode
	source          sst.IBNode
	value           sst.Term
	valuePredicates []sst.Elementer
	consumeSource   bool
}

func (cp *conversionParameters) collapsePlainPMIValueRepresentation(
	owner, property, relationship, representation sst.IBNode,
) bool {
	if cp.records.get(representation).name != REPRESENTATION ||
		!cp.rawNodeIsReferencedOnlyBy(representation, relationship) {
		return false
	}

	items := representation.GetObjects(&rep.Item)
	if len(items) == 0 {
		return false
	}

	projections := make([]pmiValueProjection, 0, len(items))
	for _, term := range items {
		item, ok := term.(sst.IBNode)
		if !ok || nodeHasTypeAssignableTo(item, &rep.GeometricRepresentationItem) ||
			!cp.rawNodeIsReferencedOnlyBy(item, representation) {
			return false
		}
		projection, ok := cp.pmiValueProjection(property, item, len(items) == 1)
		if !ok {
			return false
		}
		projections = append(projections, projection)
	}

	for _, projection := range projections {
		if cp.hasMappedMeasureQuantityType(projection.source) {
			projection.source.ForDelete(func(_ int, _ sst.IBNode, predicate sst.IBNode, object sst.Term) bool {
				typeNode, ok := object.(sst.IBNode)
				return predicate.Is(&rdf.Type) && ok && typeNode.Is(&rep.MeasureRepresentationItem)
			})
		}
		for _, predicate := range projection.valuePredicates {
			projection.source.ForDelete(func(_ int, _ sst.IBNode, candidate sst.IBNode, _ sst.Term) bool {
				return candidate.Is(predicate)
			})
		}
		if projection.predicate == projection.source {
			cp.addStatementIfMissing(projection.source, &rdf.Type, &lci.PropertyDefinition)
		}
		cp.addStatementIfMissing(owner, projection.predicate, projection.value)
		if projection.consumeSource {
			cp.consumedIRNodes[projection.source] = true
		}
	}

	cp.consumedIRNodes[relationship] = true
	cp.consumedIRNodes[representation] = true
	return true
}

func (cp *conversionParameters) applyPropertyDefinitionMetadata(property sst.IBNode) {
	values := cp.records.get(property).MixedValues
	generalProperty := cp.generalPropertyFor(property)
	if generalProperty != nil {
		property.ForDelete(func(_ int, _ sst.IBNode, predicate sst.IBNode, _ sst.Term) bool {
			return predicate.Is(&sso.ID) || predicate.Is(&rdfs.Label) || predicate.Is(&rdfs.Comment)
		})
		values = cp.records.get(generalProperty).MixedValues
		cp.addPropertyDefinitionText(property, values, &sso.ID, 0)
		cp.addPropertyDefinitionText(property, values, &rdfs.Label, 1)
		cp.addPropertyDefinitionText(property, values, &rdfs.Comment, 2)
		return
	}

	cp.addPropertyDefinitionText(property, values, &rdfs.Label, 0)
	cp.addPropertyDefinitionText(property, values, &rdfs.Comment, 1)
}

// generalPropertyFor returns the one GENERAL_PROPERTY associated with property,
// or nil when there is none or more than one. The associations are indexed on
// first use rather than rescanning every raw instance per property definition.
func (cp *conversionParameters) generalPropertyFor(property sst.IBNode) sst.IBNode {
	if cp.generalProperties == nil {
		cp.generalProperties = cp.buildGeneralPropertyIndex()
	}
	return cp.generalProperties[property]
}

// buildGeneralPropertyIndex maps each property definition to its associated
// GENERAL_PROPERTY; an ambiguous property definition maps to nil.
func (cp *conversionParameters) buildGeneralPropertyIndex() map[sst.IBNode]sst.IBNode {
	index := make(map[sst.IBNode]sst.IBNode)
	for _, values := range cp.records.all() {
		if values.name != GENERAL_PROPERTY_ASSOCIATION || len(values.MixedValues) < 4 {
			continue
		}
		property := cp.ibNodeAt(values.MixedValues, 3)
		candidate := cp.ibNodeAt(values.MixedValues, 2)
		if property == nil || candidate == nil || cp.records.get(candidate).name != GENERAL_PROPERTY {
			continue
		}
		if existing, seen := index[property]; seen && existing != candidate {
			index[property] = nil
			continue
		}
		index[property] = candidate
	}
	return index
}

func (cp *conversionParameters) addPropertyDefinitionText(
	property sst.IBNode,
	values []interface{},
	predicate sst.Node,
	position int,
) {
	if position >= len(values) {
		return
	}
	text, ok := stringValue(values[position])
	if ok && cp.isValid(text) {
		cp.addStatementIfMissing(property, predicate, sst.String(text))
	}
}

func (cp *conversionParameters) pmiValueProjection(property, item sst.IBNode, singleItem bool) (pmiValueProjection, bool) {
	if cp.hasMappedMeasureQuantityType(item) {
		return pmiValueProjection{predicate: property, source: item, value: item}, true
	}

	values := cp.records.get(item)
	if values.name != INTEGER_REPRESENTATION_ITEM && values.name != REAL_REPRESENTATION_ITEM {
		return pmiValueProjection{}, false
	}
	value, ok := pmiRealValue(values.MixedValues)
	if !ok {
		return pmiValueProjection{}, false
	}

	predicate := item
	if singleItem {
		predicate = property
	}
	valuePredicates := []sst.Elementer{&rep.DoubleValue}
	if values.name == INTEGER_REPRESENTATION_ITEM {
		valuePredicates = []sst.Elementer{&rep.IntegerRepresentationItem_value, &rdf.Value}
	}
	return pmiValueProjection{
		predicate:       predicate,
		source:          item,
		value:           value,
		valuePredicates: valuePredicates,
		consumeSource:   singleItem,
	}, true
}

func pmiRealValue(values []interface{}) (sst.Double, bool) {
	if len(values) < 2 {
		return 0, false
	}
	switch value := values[1].(type) {
	case sst.Double:
		return value, true
	case sst.Integer:
		real, _ := value.BigInt().Float64()
		return sst.Double(real), true
	default:
		return 0, false
	}
}

func (cp *conversionParameters) rawNodeIsReferencedOnlyBy(node, owner sst.IBNode) bool {
	references := cp.rawNodesReferencing(node)
	return len(references) == 1 && references[0] == owner
}

func (cp *conversionParameters) propertyDefinitionOwner(property sst.IBNode) sst.IBNode {
	definition := cp.ibNodeAt(cp.records.get(property).MixedValues, 2)
	if definition == nil {
		return nil
	}
	if nodeHasTypeAssignableTo(definition, &sso.ShapeElement) {
		return definition
	}

	switch cp.records.get(definition).name {
	case CHARACTERIZED_ITEM_WITHIN_REPRESENTATION:
		if nodeHasTypeAssignableTo(definition, &rep.CharacterizedItemWithinRepresentation) {
			return definition
		}
	case PRODUCT_DEFINITION, PRODUCT_DEFINITION_WITH_ASSOCIATED_DOCUMENTS:
		if existingSupportedPartViewType(definition) != nil {
			return definition
		}
	case PRODUCT_DEFINITION_SHAPE:
		owner := cp.ibNodeAt(cp.records.get(definition).MixedValues, 2)
		if owner == nil {
			return nil
		}
		switch cp.records.get(owner).name {
		case PRODUCT_DEFINITION, PRODUCT_DEFINITION_WITH_ASSOCIATED_DOCUMENTS:
			if existingSupportedPartViewType(owner) != nil {
				return owner
			}
		case NEXT_ASSEMBLY_USAGE_OCCURRENCE:
			occurrence := cp.singleOccurrenceMap[owner]
			if occurrence != nil && nodeHasType(occurrence, &sso.SingleOccurrence) {
				return occurrence
			}
		}
	}
	return nil
}

func (cp *conversionParameters) applyLabelOrCommentAtPosition(node sst.IBNode, value interface{}, position int) {
	text, ok := stringValue(value)
	if !ok || !cp.isValid(text) {
		return
	}

	switch position {
	case 0:
		cp.addStatementIfMissing(node, &rdfs.Label, sst.String(text))
	case 1:
		cp.addStatementIfMissing(node, &rdfs.Comment, sst.String(text))
	}
}

func (cp *conversionParameters) rawNodesReferencing(node sst.IBNode) []sst.IBNode {
	if cp.rawReferenceIndex == nil {
		if referrers, ok := cp.records.referencing(node); ok {
			return referrers
		}
		cp.rawReferenceIndex = cp.buildRawReferenceIndex()
	}
	return cp.rawReferenceIndex[node]
}

// buildRawReferenceIndex maps referenced entities to owners; owners come one at a time, so only the last listed can repeat.
func (cp *conversionParameters) buildRawReferenceIndex() map[sst.IBNode][]sst.IBNode {
	references := make(map[sst.IBNode][]sst.IBNode, len(cp.records.list))
	addUniqueFast := func(key, owner sst.IBNode) {
		owners := references[key]
		if len(owners) > 0 && owners[len(owners)-1] == owner {
			return
		}
		references[key] = append(owners, owner)
	}
	// A reference inside a nested aggregate, such as a LIST OF LIST of control
	// points, is still a reference by owner.
	var addReferences func(owner sst.IBNode, value interface{})
	addReferences = func(owner sst.IBNode, value interface{}) {
		switch referenced := value.(type) {
		case *rawList:
			for _, member := range referenced.members {
				addReferences(owner, member)
			}
		case sst.IBNode:
			addUniqueFast(referenced, owner)
		}
	}
	for owner, values := range cp.records.all() {
		for _, value := range values.MixedValues {
			addReferences(owner, value)
		}
	}
	return references
}

func (cp *conversionParameters) isValid(s string) bool {
	switch strings.TrimSpace(s) {
	case "", "NONE", "none", "/NULL", "-":
		return false
	}
	return true
}

// forPredicateUses calls f for every Triple of graph with predicate, found through the predicate's index.
func forPredicateUses(graph sst.NamedGraph, predicate sst.Elementer, f func(subject sst.IBNode, object sst.Term)) {
	if node := stageVocabularyNode(graph, predicate); node != nil {
		forTriples(graph, node, nil, func(subject sst.IBNode, object sst.Term) bool {
			f(subject, object)
			return true
		})
	}
}

// stageVocabularyNode returns the Stage's node for e, or nil when nothing in the Stage uses e.
func stageVocabularyNode(graph sst.NamedGraph, e sst.Elementer) sst.IBNode {
	element := e.VocabularyElement()
	base := sst.IRI(element.Vocabulary.BaseIRI)
	vocabulary := graph.Stage().NamedGraph(base)
	if vocabulary == nil {
		vocabulary = graph.Stage().ReferencedGraph(base)
	}
	if vocabulary == nil {
		return nil
	}
	return vocabulary.GetIRINodeByFragment(element.Name)
}

// forTriples calls f, until it returns false, for graph's Triples matching the optional predicate and object.
func forTriples(graph sst.NamedGraph, predicate sst.IBNode, object sst.Term, f func(subject sst.IBNode, object sst.Term) bool) {
	var p sst.Node
	if predicate != nil {
		p = predicate
	}
	if err := graph.ForEachTriple(context.Background(), nil, p, object, func(s, _ sst.Node, o sst.Term) (bool, error) {
		// The graph's own metadata may name a subject that has no node.
		subject, ok := s.(sst.IBNode)
		return !ok || f(subject, o), nil
	}); err != nil {
		panic(fmt.Errorf("querying the Triples of %s: %w", graph.IRI(), err))
	}
}

// nodeName names node in a message without building an IRI a blank node does not have.
func nodeName(node sst.IBNode) string {
	if node.IsBlankNode() {
		return "_:" + node.ID().String()
	}
	return node.IRI().String()
}

func (cp *conversionParameters) removeConsumedIRNodes() {
	nodes := make([]sst.IBNode, 0, len(cp.consumedIRNodes))
	for node := range cp.consumedIRNodes {
		if !cp.namesNodeThatLeft(node) {
			nodes = append(nodes, node)
		}
	}
	sst.DeleteNodes(nodes)
}

// dummyIRClasses answers "is this node a dummy IR class" once per class. One
// class stands for every instance carrying it and holds their incoming rdf:type
// edges, so asking per instance rescans a window that grows with the file. The
// pass below only deletes, so no class gains a type while it runs.
type dummyIRClasses map[sst.IBNode]bool

func (d dummyIRClasses) has(typeNode sst.IBNode) bool {
	if answer, seen := d[typeNode]; seen {
		return answer
	}
	answer := nodeHasType(typeNode, &ssmeta.DummyStepIrClass)
	d[typeNode] = answer
	return answer
}

// Final safety net for dummy IR nodes whose meaning was already resolved or consumed.
// The candidates are the records of dummy entities and the subjects of rdf:type Triples naming a dummy
// class, found through the predicate's index rather than by reading the types of every node.
func (cp *conversionParameters) removeRemainingDummyIRNodes(graph sst.NamedGraph) {
	dummy := dummyIRClasses{}
	seen := make(map[sst.IBNode]bool)
	var candidates []sst.IBNode
	addCandidate := func(node sst.IBNode) {
		if !seen[node] {
			seen[node] = true
			candidates = append(candidates, node)
		}
	}
	for i := range cp.records.list {
		if node := cp.records.list[i].node; cp.isDummyIRNode(node) {
			addCandidate(node)
		}
	}
	forPredicateUses(graph, &rdf.Type, func(subject sst.IBNode, object sst.Term) {
		if typeNode, ok := object.(sst.IBNode); ok && dummy.has(typeNode) {
			addCandidate(subject)
		}
	})

	nodesToDelete := make([]sst.IBNode, 0)
	for _, node := range candidates {
		if !node.IsValid() || node.OwningGraph() != graph || node.InVocabulary() != nil {
			continue
		}
		if hasFinalNonDummyOntologyType(node, dummy) {
			removeDummyIRTypeStatements(node, dummy)
			continue
		}
		nodesToDelete = append(nodesToDelete, node)
	}

	sst.DeleteNodes(nodesToDelete)
}

func hasFinalNonDummyOntologyType(node sst.IBNode, dummy dummyIRClasses) bool {
	for _, object := range node.GetObjects(&rdf.Type) {
		typeNode, ok := object.(sst.IBNode)
		if !ok || dummy.has(typeNode) {
			continue
		}
		inVocabulary := typeNode.InVocabulary()
		if typeNode.Is(&owl.ObjectProperty) ||
			(inVocabulary != nil && inVocabulary.IsMainClass(sst.Element{})) {
			return true
		}
	}
	return false
}

func removeDummyIRTypeStatements(node sst.IBNode, dummy dummyIRClasses) {
	node.ForDelete(func(_ int, _ sst.IBNode, p sst.IBNode, o sst.Term) bool {
		typeNode, ok := o.(sst.IBNode)
		return p.Is(&rdf.Type) && ok && dummy.has(typeNode)
	})
}

// Pass 9: final graph normalization.
// Check surviving nodes, not raw instances: semantic lifting can handle entities
// without an entity mapping, and cleanup removes their temporary nodes.
func (cp *conversionParameters) reportUnmappedEntities(reporter ErrorReporter) {
	if reporter == nil {
		return
	}
	unmapped := make(map[string][]string)
	cp.graph.ForIRINodes(func(node sst.IBNode) error {
		name := cp.records.get(node).name
		if name != "" && len(node.GetObjects(&rdf.Type)) == 0 && cp.stepEntityOntologyNode(name) == nil {
			unmapped[name] = append(unmapped[name], node.Fragment())
		}
		return nil
	})
	names := make([]string, 0, len(unmapped))
	for name := range unmapped {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		nodes := unmapped[name]
		sort.Strings(nodes)
		var message strings.Builder
		fmt.Fprintf(&message, "WARNING: missing ontology mapping\n  STEP entity: %s\n  Affected nodes: %d\n", name, len(nodes))
		message.WriteString("  Cause: no STEP entity mapping in the loaded dictionary.\n")
		message.WriteString("  Impact: nodes have no rdf:type; their STEP attributes are not fully converted. Existing links are preserved.\n")
		message.WriteString("  Action: add the ontology entity/attribute mappings and regenerate the dictionary.\n")
		fmt.Fprintf(&message, "  Turtle graph: <%s>\n  Affected Turtle nodes:\n", cp.graph.IRI())
		for _, fragment := range nodes {
			fmt.Fprintf(&message, "    :%s\n", fragment)
		}
		message.WriteString("  Conversion continued; ontology mapping remains incomplete.")
		reporter.Println(message.String())
	}
}

func (cp *conversionParameters) reportAttributeCountMismatches(reporter ErrorReporter) {
	if reporter == nil {
		return
	}
	names := make([]string, 0, len(cp.attributeMismatches))
	for name := range cp.attributeMismatches {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		mismatch := cp.attributeMismatches[name]
		var message strings.Builder
		fmt.Fprintf(&message, "WARNING: attribute count mismatch\n  STEP entity: %s\n  Affected instances: %d\n", name, mismatch.instances)
		fmt.Fprintf(&message, "  Cause: mapped attributes: %d, values: %d; a valid instance carries every attribute.\n",
			mismatch.mapped, mismatch.values)
		message.WriteString("  Impact: values were aligned to the trailing mapped attributes and may be assigned to the wrong ones.\n")
		message.WriteString("  Action: check the file against the schema, or the ontology attribute order for this entity.")
		reporter.Println(message.String())
	}
}

func (cp *conversionParameters) removeDisconnectedNodes(graph sst.NamedGraph) {
	nodesToDelete := make([]sst.IBNode, 0)
	graph.ForAllIBNodes(func(node sst.IBNode) error {
		if node.IsIRINode() && node.Fragment() == "" {
			return nil
		}
		if node.TripleCount() == 0 {
			nodesToDelete = append(nodesToDelete, node)
		}
		return nil
	})

	sst.DeleteNodes(nodesToDelete)
}
