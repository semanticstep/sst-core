// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/semanticstep/sst-core/sst"
	"github.com/google/uuid"
)

const (
	nativeSH         = "http://www.w3.org/ns/shacl#"
	nativeRDFType    = "http://www.w3.org/1999/02/22-rdf-syntax-ns#type"
	nativeSubclassOf = "http://www.w3.org/2000/01/rdf-schema#subClassOf"
	nativeRDFSClass  = "http://www.w3.org/2000/01/rdf-schema#Class"
)

// ErrUnsupportedSHACL identifies features outside the native validator's current subset.
var ErrUnsupportedSHACL = errors.New("unsupported native SHACL feature")

// NativeSHACLResult owns Report.Stage(); the caller must close it. Origins maps
// report Blank Nodes to their input Shapes, values or Collection heads without copying subgraphs.
// Separate LiteralCollection occurrences may map to the same original storage handle.
// Keep input Stages open while using Origins. Result order and report IDs are unspecified.
type NativeSHACLResult struct {
	Report   sst.NamedGraph
	Conforms bool
	Origins  map[sst.IBNode]sst.Term
}

// ValidateSHACLNative validates one loaded data NamedGraph against one loaded
// Shapes NamedGraph, without converting data to an external RDF graph. Imports
// are not traversed. Supported: targetNode, targetClass, implicit class targets,
// targetSubjectsOf and targetObjectsOf (except rdf:first/rest until list projection),
// property, all seven Core path forms (within the documented SST list boundary),
// minCount, maxCount, nodeKind, datatype, class, all four value-range constraints,
// minLength, maxLength, pattern and flags (within the documented regex subset),
// languageIn, uniqueLang, equals, disjoint, lessThan, lessThanOrEquals, hasValue,
// in, node, not, and, or, xone, closed,
// ignoredProperties (compact Collection value nodes require RDF list projection), deactivated,
// severity and message. Class hierarchies are read from the relevant input graph.
// Other SHACL predicates fail explicitly, including on inactive Shapes.
// Malformed supported rules wrap ErrInvalidSHACLShape; unsupported features wrap
// ErrUnsupportedSHACL. Errors return no report. Inputs are read-only and must
// remain open and unmodified throughout validation. This is not full SHACL Core.
func ValidateSHACLNative(ctx context.Context, data, shapes sst.NamedGraph) (*NativeSHACLResult, error) {
	if ctx == nil {
		return nil, errors.New("native SHACL requires a context")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for _, graph := range []sst.NamedGraph{data, shapes} {
		if err := nativeGraphInput(graph); err != nil {
			return nil, err
		}
	}
	heads := make(map[nativeLiteralOccurrence]*nativeLiteralCollectionTarget)
	rules, err := parseNativeShapes(ctx, shapes, heads)
	if err != nil {
		return nil, err
	}
	stage := sst.OpenStage(sst.DefaultTriplexMode)
	result := &NativeSHACLResult{
		Report:   stage.CreateNamedGraph(sst.IRI("urn:uuid:" + uuid.NewString())),
		Conforms: true, Origins: make(map[sst.IBNode]sst.Term),
	}
	// A fresh report Stage is closed on every error, including cancellation.
	success := false
	defer func() {
		if !success {
			stage.Close()
		}
	}()
	root := result.Report.CreateIRINode("report", sst.IRI(nativeSH+"ValidationReport"))
	validation := nativeValidation{NativeSHACLResult: result, nodeChecks: make(map[nativeNodeCheck]nativeNodeStatus)}
	for _, rule := range rules {
		if rule.deactivated {
			continue
		}
		targets, err := rule.selectTargets(ctx, data, heads)
		if err != nil {
			return nil, err
		}
		for _, focus := range targets {
			clear(validation.nodeChecks)
			if err := validation.checkFocus(ctx, data, root, rule, focus, heads); err != nil {
				return nil, err
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root.AddStatement(sst.IRI(nativeSH+"conforms"), sst.Boolean(result.Conforms))
	success = true
	return result, nil
}

type nativeShape struct {
	node              sst.Node
	attributes        map[string][]sst.Term
	targets           []sst.Term
	targetClasses     []sst.Node
	targetSubjects    []sst.Node
	targetObjects     []sst.Node
	classes           []sst.Node
	closed            bool
	allowedProperties map[string]bool
	properties        []*nativeShape
	nodeShapes        []*nativeShape
	notShapes         []*nativeShape
	andShapes         [][]*nativeShape
	orShapes          [][]*nativeShape
	xoneShapes        [][]*nativeShape
	path              *nativePath
	minCount          *int64
	maxCount          *int64
	minInclusive      *nativeOrderedValue
	minExclusive      *nativeOrderedValue
	maxInclusive      *nativeOrderedValue
	maxExclusive      *nativeOrderedValue
	minLength         *big.Int
	maxLength         *big.Int
	pattern           *regexp.Regexp
	languageRanges    []string // nil means absent; an empty configured list matches nothing.
	uniqueLang        bool
	equals            []sst.Node
	disjoint          []sst.Node
	lessThan          []sst.Node
	lessThanOrEquals  []sst.Node
	requiredValues    map[any]struct{}
	allowedValues     map[any]struct{}
	nodeKind          string
	datatype          string
	deactivated       bool
	severity          sst.Node
	messages          []sst.Term
	isNode            bool
	isProperty        bool
}

func (s *nativeShape) invalid(reason string) error {
	return fmt.Errorf("%w: %s: %s", ErrInvalidSHACLShape, s.node, reason)
}

// Retain only Shape definitions; no data Triple cache or reverse index is built.
func parseNativeShapes(ctx context.Context, graph sst.NamedGraph, heads map[nativeLiteralOccurrence]*nativeLiteralCollectionTarget) ([]*nativeShape, error) {
	var rules []*nativeShape
	byNode := make(map[sst.Node]*nativeShape)
	get := func(node sst.Node) *nativeShape {
		if rule := byNode[node]; rule != nil {
			return rule
		}
		rule := &nativeShape{node: node, attributes: make(map[string][]sst.Term)}
		byNode[node] = rule
		rules = append(rules, rule)
		return rule
	}
	err := graph.ForEachTriple(ctx, nil, nil, nil, func(s, p sst.Node, o sst.Term) (bool, error) {
		predicate := p.IRI().String()
		if predicate == nativeRDFType {
			get(s) // Shape types may be inherited through the Shapes graph's hierarchy.
			return true, nil
		}
		if !strings.HasPrefix(predicate, nativeSH) {
			return true, nil // Non-SHACL annotations do not introduce constraints.
		}
		name := strings.TrimPrefix(predicate, nativeSH)
		switch name {
		case "targetNode", "targetClass", "targetSubjectsOf", "targetObjectsOf", "property", "node", "not", "and", "or", "xone", "path", "minCount", "maxCount", "nodeKind", "datatype", "class", "minInclusive", "minExclusive", "maxInclusive", "maxExclusive", "minLength", "maxLength", "pattern", "flags", "languageIn", "uniqueLang", "equals", "disjoint", "lessThan", "lessThanOrEquals", "hasValue", "in", "closed", "ignoredProperties", "deactivated", "severity", "message":
			get(s).attributes[name] = append(get(s).attributes[name], o)
		case "name", "description", "order", "group", "defaultValue":
			// Non-validating characteristics do not affect results.
		case "inversePath", "alternativePath", "zeroOrOnePath", "zeroOrMorePath", "oneOrMorePath":
			// Path definitions are checked when referenced by sh:path.
		default:
			return false, fmt.Errorf("%w: %s uses sh:%s", ErrUnsupportedSHACL, s, name)
		}
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	for _, rule := range rules {
		if err := rule.readShapeTypes(ctx, graph); err != nil {
			return nil, err
		}
	}
	// Resolve Shape references before checking rules. A sh:property link
	// requires a path even when the referenced Shape has no explicit rdf:type.
	for index := 0; index < len(rules); index++ {
		rule := rules[index]
		for _, value := range rule.attributes["property"] {
			node, ok := value.(sst.Node)
			if !ok || node.IsTermCollection() {
				return nil, rule.invalid("sh:property requires an IRI or Blank Node Shape")
			}
			property := get(node)
			property.isProperty = true
			rule.properties = append(rule.properties, property)
		}
		for _, reference := range []struct {
			name   string
			shapes *[]*nativeShape
		}{
			{"node", &rule.nodeShapes},
			{"not", &rule.notShapes},
		} {
			for _, value := range rule.attributes[reference.name] {
				node, ok := value.(sst.Node)
				if !ok || node.IsTermCollection() {
					return nil, rule.invalid("sh:" + reference.name + " requires an IRI or Blank Node Shape")
				}
				*reference.shapes = append(*reference.shapes, get(node))
			}
		}
		for _, reference := range []struct {
			name   string
			groups *[][]*nativeShape
		}{
			{"and", &rule.andShapes},
			{"or", &rule.orShapes},
			{"xone", &rule.xoneShapes},
		} {
			for _, list := range rule.attributes[reference.name] {
				var members []*nativeShape
				err := rule.forEachListMember(ctx, graph, reference.name, list, func(_ sst.Node, value sst.Term) error {
					node, ok := value.(sst.Node)
					if !ok || node.IsTermCollection() {
						return rule.invalid("sh:" + reference.name + " list members must be IRI or Blank Node Shapes")
					}
					members = append(members, get(node))
					return nil
				})
				if err != nil {
					return nil, err
				}
				*reference.groups = append(*reference.groups, members)
			}
		}
	}
	for _, rule := range rules {
		if err := rule.parse(ctx, graph); err != nil {
			return nil, err
		}
		if err := rule.parseRequiredValues(ctx, heads); err != nil {
			return nil, err
		}
		if err := rule.parseIn(ctx, graph, heads); err != nil {
			return nil, err
		}
	}
	// All referenced PropertyShapes must have their paths parsed first. Even a
	// deactivated PropertyShape declares an allowed predicate for its parent.
	for _, rule := range rules {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for _, nested := range rule.nodeShapes {
			if nested.isProperty || nested.path != nil {
				return nil, rule.invalid("sh:node requires a NodeShape, found a PropertyShape")
			}
		}
		if rule.closed {
			for _, property := range rule.properties {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				if property.path.isPredicate() {
					rule.allowedProperties[property.path.node.IRI().String()] = true
				}
			}
		}
	}
	return rules, nil
}

func nativeIsIRI(term sst.Term) (sst.Node, bool) {
	node, ok := term.(sst.Node)
	if !ok || node.IsTermCollection() {
		return nil, false
	}
	if ib, ok := node.(sst.IBNode); ok && !ib.IsIRINode() {
		return nil, false
	}
	return node, true
}

func (s *nativeShape) parse(ctx context.Context, graph sst.NamedGraph) error {
	for _, parameter := range []struct {
		name   string
		values *[]sst.Node
	}{
		{"class", &s.classes},
		{"equals", &s.equals},
		{"disjoint", &s.disjoint},
		{"lessThan", &s.lessThan},
		{"lessThanOrEquals", &s.lessThanOrEquals},
		{"targetClass", &s.targetClasses},
		{"targetSubjectsOf", &s.targetSubjects},
		{"targetObjectsOf", &s.targetObjects},
	} {
		for _, value := range s.attributes[parameter.name] {
			node, ok := nativeIsIRI(value)
			if !ok {
				return s.invalid("sh:" + parameter.name + " requires an IRI")
			}
			if (parameter.name == "targetSubjectsOf" || parameter.name == "targetObjectsOf") && nativeListPredicate(node) {
				return fmt.Errorf("%w: sh:%s with rdf:first/rest requires RDF list projection", ErrUnsupportedSHACL, parameter.name)
			}
			*parameter.values = append(*parameter.values, node)
		}
	}
	for _, name := range []string{"path", "minCount", "maxCount", "nodeKind", "datatype", "minInclusive", "minExclusive", "maxInclusive", "maxExclusive", "minLength", "maxLength", "pattern", "flags", "languageIn", "uniqueLang", "deactivated", "severity"} {
		if len(s.attributes[name]) > 1 {
			return s.invalid("sh:" + name + " must have at most one value")
		}
	}
	if values := s.attributes["path"]; len(values) == 1 {
		if s.isNode {
			return s.invalid("a NodeShape cannot have sh:path")
		}
		var err error
		s.path, err = parseNativePath(ctx, graph, values[0])
		if err != nil {
			return fmt.Errorf("%s: %w", s.node, err)
		}
	}
	if s.isProperty && s.path == nil {
		return s.invalid("a PropertyShape requires exactly one sh:path")
	}
	if len(s.lessThan) != 0 && s.path == nil {
		return s.invalid("sh:lessThan is only allowed on a PropertyShape")
	}
	if len(s.lessThanOrEquals) != 0 && s.path == nil {
		return s.invalid("sh:lessThanOrEquals is only allowed on a PropertyShape")
	}
	if values := s.attributes["uniqueLang"]; len(values) == 1 {
		if s.path == nil {
			return s.invalid("sh:uniqueLang is only allowed on a PropertyShape")
		}
		value, ok := values[0].(sst.Boolean)
		if !ok {
			return s.invalid("sh:uniqueLang requires an xsd:boolean")
		}
		s.uniqueLang = bool(value)
	}
	var err error
	s.minCount, err = s.parseCount("minCount")
	if err != nil {
		return err
	}
	s.maxCount, err = s.parseCount("maxCount")
	if err != nil {
		return err
	}
	for _, parameter := range []struct {
		name string
		out  **big.Int
	}{
		{"minLength", &s.minLength},
		{"maxLength", &s.maxLength},
	} {
		values := s.attributes[parameter.name]
		if len(values) == 0 {
			continue
		}
		if values[0].TermKind() != sst.TermKindLiteral {
			return s.invalid("sh:" + parameter.name + " requires an xsd:integer")
		}
		term, err := nativeTermFromSST(values[0])
		if err != nil || term.datatype != nativeXSD+"integer" {
			return s.invalid("sh:" + parameter.name + " requires an xsd:integer")
		}
		bound, err := sst.NewInteger(term.lexical)
		if err != nil {
			return s.invalid("sh:" + parameter.name + " requires a valid xsd:integer")
		}
		*parameter.out = bound.BigInt()
	}
	if err := s.parsePattern(); err != nil {
		return err
	}
	if err := s.parseLanguageIn(ctx, graph); err != nil {
		return err
	}
	for _, parameter := range []struct {
		name string
		out  **nativeOrderedValue
	}{
		{"minInclusive", &s.minInclusive},
		{"minExclusive", &s.minExclusive},
		{"maxInclusive", &s.maxInclusive},
		{"maxExclusive", &s.maxExclusive},
	} {
		if values := s.attributes[parameter.name]; len(values) == 1 {
			if _, ok := values[0].(sst.Literal); !ok {
				return s.invalid("sh:" + parameter.name + " requires a Literal")
			}
			bound, err := nativeOrderedTerm(values[0])
			if err != nil {
				return err
			}
			*parameter.out = &bound
		}
	}
	if values := s.attributes["nodeKind"]; len(values) == 1 {
		kind, ok := nativeIsIRI(values[0])
		if !ok {
			return s.invalid("sh:nodeKind requires one of the six SHACL node kinds")
		}
		switch kind.IRI().String() {
		case nativeSH + "IRI", nativeSH + "BlankNode", nativeSH + "Literal", nativeSH + "BlankNodeOrIRI", nativeSH + "BlankNodeOrLiteral", nativeSH + "IRIOrLiteral":
			s.nodeKind = strings.TrimPrefix(kind.IRI().String(), nativeSH)
		default:
			return s.invalid("sh:nodeKind requires one of the six SHACL node kinds")
		}
	}
	if values := s.attributes["datatype"]; len(values) == 1 {
		datatype, ok := nativeIsIRI(values[0])
		if !ok {
			return s.invalid("sh:datatype requires an IRI")
		}
		s.datatype = datatype.IRI().String()
	}
	if values := s.attributes["deactivated"]; len(values) == 1 {
		value, ok := values[0].(sst.Boolean)
		if !ok {
			return s.invalid("sh:deactivated requires an xsd:boolean")
		}
		s.deactivated = bool(value)
	}
	s.severity = sst.IRI(nativeSH + "Violation")
	if values := s.attributes["severity"]; len(values) == 1 {
		var ok bool
		s.severity, ok = nativeIsIRI(values[0])
		if !ok {
			return s.invalid("sh:severity requires an IRI")
		}
	}
	for _, value := range s.attributes["message"] {
		literal, ok := value.(sst.Literal)
		if !ok || (literal.DataType().IRI() != sst.IRI("http://www.w3.org/2001/XMLSchema#string") &&
			literal.DataType().IRI() != sst.IRI("http://www.w3.org/1999/02/22-rdf-syntax-ns#langString")) {
			return s.invalid("sh:message requires a string or language-tagged Literal")
		}
		s.messages = append(s.messages, value)
	}
	seen := make(map[nativeTermKey]bool)
	for _, value := range s.attributes["targetNode"] {
		if _, ok := nativeIsIRI(value); !ok && value.TermKind() != sst.TermKindLiteral {
			return s.invalid("sh:targetNode requires an IRI or Literal")
		}
		key, err := nativeCountKey(value)
		if err != nil {
			return err
		}
		if !seen[key] {
			seen[key] = true
			s.targets = append(s.targets, value)
		}
	}
	return s.parseClosed(ctx, graph)
}

// SHACL 2017 requires xsd:integer, without a non-negative syntax restriction.
// Negative bounds and minCount > maxCount retain their ordinary comparison semantics.
func (s *nativeShape) parseCount(name string) (*int64, error) {
	values := s.attributes[name]
	if len(values) == 0 {
		return nil, nil
	}
	if s.path == nil {
		return nil, s.invalid("sh:" + name + " is only allowed on a PropertyShape")
	}
	if values[0].TermKind() != sst.TermKindLiteral {
		return nil, s.invalid("sh:" + name + " requires an xsd:integer")
	}
	term, err := nativeTermFromSST(values[0])
	if err != nil || term.kind != nativeLiteralKind || term.datatype != "http://www.w3.org/2001/XMLSchema#integer" {
		return nil, s.invalid("sh:" + name + " requires an xsd:integer")
	}
	bound, err := strconv.ParseInt(term.lexical, 10, 64)
	if err != nil {
		return nil, s.invalid("sh:" + name + " exceeds the supported xsd:integer range")
	}
	return &bound, nil
}

// A compact Collection is one property value (its head), not its member count.
// LiteralCollections cannot be shared and are counted per object occurrence.
func nativeCountKey(term sst.Term) (nativeTermKey, error) {
	if node, ok := term.(sst.IBNode); ok && node.IsTermCollection() {
		graph := node.OwningGraph()
		return nativeTermKey{kind: nativeBlankKind, stage: graph.Stage(), graph: graph.ID(), blank: node.ID()}, nil
	}
	if node, ok := nativeIsIRI(term); ok {
		return nativeIRI(node.IRI().String()), nil
	}
	return nativeTermFromSST(term)
}

// Continue until both bounds are decided, or the query exhausts its values.
// In particular, reaching minCount does not establish that maxCount is satisfied.
func (s *nativeShape) needsMoreValues(count int64) bool {
	return (s.minCount != nil && count < *s.minCount) ||
		(s.maxCount != nil && count <= *s.maxCount)
}

func (s *nativeShape) hasValueConstraints() bool {
	return s.nodeKind != "" || s.datatype != "" || len(s.classes) != 0 ||
		s.minInclusive != nil || s.minExclusive != nil || s.maxInclusive != nil || s.maxExclusive != nil ||
		s.minLength != nil || s.maxLength != nil || s.pattern != nil || s.languageRanges != nil ||
		s.allowedValues != nil || s.closed || s.hasShapeReferences()
}

// Check value constraints, counts, language uniqueness and required values in one traversal.
// A NodeShape uses the focus as its value.
func (r *nativeValidation) checkShape(ctx context.Context, data sst.NamedGraph, root sst.IBNode, rule *nativeShape, focus sst.Term, heads map[nativeLiteralOccurrence]*nativeLiteralCollectionTarget) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if rule.deactivated {
		return nil
	}
	if rule.path == nil {
		if err := r.checkValue(ctx, data, root, rule, focus, focus, heads); err != nil {
			return err
		}
		remaining := len(rule.requiredValues)
		if !rule.hasPropertyComparisons() && remaining == 0 {
			return ctx.Err()
		}
		key, err := nativeValueKey(focus)
		if err != nil {
			return err
		}
		if _, required := rule.requiredValues[key]; required {
			remaining--
		}
		if err := r.reportMissingValues(ctx, root, rule, focus, remaining); err != nil || !rule.hasPropertyComparisons() {
			return err
		}
		return r.checkPropertyComparisons(ctx, data, root, rule, focus, map[any]sst.Term{key: focus}, heads)
	}
	if rule.path.isPredicate() && (focus.TermKind() == sst.TermKindTermCollection || focus.TermKind() == sst.TermKindLiteralCollection) && nativeListPredicate(rule.path.node) {
		return fmt.Errorf("%w: rdf:first/rest path on a compact Collection requires RDF list projection", ErrUnsupportedSHACL)
	}
	var count int64
	hasValueConstraints := rule.hasValueConstraints()
	var comparedValues map[any]sst.Term
	if rule.hasPropertyComparisons() {
		comparedValues = make(map[any]sst.Term)
	}
	needsAllValues := hasValueConstraints || rule.uniqueLang || comparedValues != nil
	remaining := len(rule.requiredValues)
	if needsAllValues || remaining != 0 || rule.needsMoreValues(count) {
		seen := make(map[any]bool)
		var languages map[string]bool // Entries record whether a duplicate has been reported.
		if rule.uniqueLang {
			languages = make(map[string]bool)
		}
		err := rule.path.forEachValue(ctx, data, focus, heads, func(s, p sst.Node, object sst.Term) (bool, error) {
			if hasValueConstraints || comparedValues != nil || remaining != 0 {
				var err error
				object, err = nativeCollectionHead(s, p, object, heads)
				if err != nil {
					return false, err
				}
			}
			_, occurrence := object.(*nativeLiteralCollectionTarget)
			if object.TermKind() != sst.TermKindLiteralCollection || occurrence {
				key, err := nativeValueKey(object)
				if err != nil {
					return false, err
				}
				if seen[key] {
					return true, nil
				}
				seen[key] = true
				if _, required := rule.requiredValues[key]; required {
					remaining--
				}
				if comparedValues != nil {
					comparedValues[key] = object
				}
			}
			count++
			if rule.uniqueLang {
				literal, tagged := object.(sst.LangString)
				if tagged && literal.LangTag != "" {
					tag := strings.ToLower(literal.LangTag)
					reported, seenTag := languages[tag]
					switch {
					case !seenTag:
						languages[tag] = false
					case !reported:
						languages[tag] = true
						if err := r.addResult(ctx, root, rule, focus, "UniqueLangConstraintComponent", nil); err != nil {
							return false, err
						}
					}
				}
			}
			if err := r.checkValue(ctx, data, root, rule, focus, object, heads); err != nil {
				return false, err
			}
			return needsAllValues || remaining != 0 || rule.needsMoreValues(count), nil
		})
		if err != nil {
			return err
		}
	}
	if err := r.reportMissingValues(ctx, root, rule, focus, remaining); err != nil {
		return err
	}
	if comparedValues != nil {
		if err := r.checkPropertyComparisons(ctx, data, root, rule, focus, comparedValues, heads); err != nil {
			return err
		}
	}
	if rule.minCount != nil && count < *rule.minCount {
		if err := r.addResult(ctx, root, rule, focus, "MinCountConstraintComponent", nil); err != nil {
			return err
		}
	}
	if rule.maxCount != nil && count > *rule.maxCount {
		return r.addResult(ctx, root, rule, focus, "MaxCountConstraintComponent", nil)
	}
	return ctx.Err()
}

// Each applicable component produces its own result for the same offending value.
func (r *nativeValidation) checkValue(ctx context.Context, data sst.NamedGraph, root sst.IBNode, rule *nativeShape, focus, value sst.Term, heads map[nativeLiteralOccurrence]*nativeLiteralCollectionTarget) error {
	if err := r.checkNodeKind(ctx, root, rule, focus, value); err != nil {
		return err
	}
	if err := r.checkDatatype(ctx, root, rule, focus, value); err != nil {
		return err
	}
	if err := r.checkClass(ctx, data, root, rule, focus, value); err != nil {
		return err
	}
	if err := r.checkValueRanges(ctx, root, rule, focus, value); err != nil {
		return err
	}
	if err := r.checkStringConstraints(ctx, root, rule, focus, value); err != nil {
		return err
	}
	if err := r.checkLanguageIn(ctx, root, rule, focus, value); err != nil {
		return err
	}
	if err := r.checkIn(ctx, root, rule, focus, value); err != nil {
		return err
	}
	if err := r.checkReferencedShapes(ctx, data, root, rule, focus, value, heads); err != nil {
		return err
	}
	if err := r.checkClosed(ctx, data, root, rule, focus, value, heads); err != nil {
		return err
	}
	for _, property := range rule.properties {
		if err := r.checkFocus(ctx, data, root, property, value, heads); err != nil {
			return err
		}
	}
	return nil
}

func (r *nativeValidation) checkStringConstraints(ctx context.Context, root sst.IBNode, rule *nativeShape, focus, value sst.Term) error {
	if rule.minLength == nil && rule.maxLength == nil && rule.pattern == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var lexical string
	hasText := true
	if value.TermKind() == sst.TermKindLiteral {
		term, err := nativeTermFromSST(value)
		if err != nil {
			return err
		}
		lexical = term.lexical
		if term.datatype == nativeXSD+"float" || term.datatype == nativeXSD+"double" {
			// Use a decimal point for integral floating values in text constraints.
			switch lexical {
			case "+INF":
				lexical = "INF"
			case "-INF", "NaN":
			default:
				if !strings.ContainsAny(lexical, ".eE") {
					lexical += ".0"
				}
			}
		}
	} else if iri, ok := nativeIsIRI(value); ok {
		lexical = iri.IRI().String()
	} else {
		// Blank Nodes, including compact Collection heads, have no STR value.
		hasText = false
	}
	if rule.minLength != nil || rule.maxLength != nil {
		length := big.NewInt(int64(utf8.RuneCountInString(lexical)))
		if rule.minLength != nil && (!hasText || length.Cmp(rule.minLength) < 0) {
			if err := r.addResult(ctx, root, rule, focus, "MinLengthConstraintComponent", value); err != nil {
				return err
			}
		}
		if rule.maxLength != nil && (!hasText || length.Cmp(rule.maxLength) > 0) {
			if err := r.addResult(ctx, root, rule, focus, "MaxLengthConstraintComponent", value); err != nil {
				return err
			}
		}
	}
	if rule.pattern != nil && (!hasText || !rule.pattern.MatchString(lexical)) {
		return r.addResult(ctx, root, rule, focus, "PatternConstraintComponent", value)
	}
	return ctx.Err()
}

// Collections are RDF Blank Node heads; rdf:nil remains an IRI.
func (r *nativeValidation) checkNodeKind(ctx context.Context, root sst.IBNode, rule *nativeShape, focus, value sst.Term) error {
	if rule.nodeKind == "" {
		return ctx.Err()
	}
	kind := nativeBlankKind
	if value.TermKind() == sst.TermKindLiteral {
		kind = nativeLiteralKind
	} else if _, ok := nativeIsIRI(value); ok {
		kind = nativeIRIKind
	}
	var matches bool
	switch rule.nodeKind {
	case "IRI":
		matches = kind == nativeIRIKind
	case "BlankNode":
		matches = kind == nativeBlankKind
	case "Literal":
		matches = kind == nativeLiteralKind
	case "BlankNodeOrIRI":
		matches = kind != nativeLiteralKind
	case "BlankNodeOrLiteral":
		matches = kind != nativeIRIKind
	case "IRIOrLiteral":
		matches = kind != nativeBlankKind
	}
	if matches {
		return ctx.Err()
	}
	return r.addResult(ctx, root, rule, focus, "NodeKindConstraintComponent", value)
}

// Cardinality results have no value; ordinary NodeShape results have no path.
func (r *nativeValidation) addResult(ctx context.Context, root sst.IBNode, rule *nativeShape, focus sst.Term, component string, value sst.Term) error {
	if root == nil {
		r.Conforms = false
		return ctx.Err()
	}
	var path sst.Term
	if rule.path != nil {
		var err error
		path, err = r.reportPath(ctx, rule.path)
		if err != nil {
			return err
		}
	}
	return r.addResultAtPath(ctx, root, rule, focus, component, value, path)
}

// Closed results identify the offending predicate, including on NodeShapes,
// instead of the PropertyShape path used to reach the checked value node.
func (r *nativeValidation) addResultAtPath(ctx context.Context, root sst.IBNode, rule *nativeShape, focus sst.Term, component string, value, path sst.Term) error {
	r.Conforms = false
	if root == nil {
		return ctx.Err()
	}
	row := r.Report.CreateBlankNode(sst.IRI(nativeSH + "ValidationResult"))
	root.AddStatement(sst.IRI(nativeSH+"result"), row)
	row.AddStatement(sst.IRI(nativeSH+"focusNode"), r.reportTerm(focus))
	if path != nil {
		row.AddStatement(sst.IRI(nativeSH+"resultPath"), path)
	}
	if value != nil {
		row.AddStatement(sst.IRI(nativeSH+"value"), r.reportTerm(value))
	}
	row.AddStatement(sst.IRI(nativeSH+"sourceShape"), r.reportTerm(rule.node))
	row.AddStatement(sst.IRI(nativeSH+"sourceConstraintComponent"), sst.IRI(nativeSH+component))
	row.AddStatement(sst.IRI(nativeSH+"resultSeverity"), rule.severity.IRI())
	for _, message := range rule.messages {
		row.AddStatement(sst.IRI(nativeSH+"resultMessage"), message)
	}
	return ctx.Err()
}

// Keep input Blank Node/head identity in the report without copying data Triples.
// Stored LiteralCollection handles identify their object occurrence, not their members.
func (r *NativeSHACLResult) reportTerm(source sst.Term) sst.Term {
	if head, ok := source.(*nativeLiteralCollectionTarget); ok {
		if head.reportNode == nil {
			head.reportNode = r.Report.CreateBlankNode()
			r.Origins[head.reportNode] = head.LiteralCollection
		}
		return head.reportNode
	}
	if source.TermKind() == sst.TermKindLiteral {
		return source
	}
	if node, ok := nativeIsIRI(source); ok {
		return node.IRI()
	}
	for reportNode, original := range r.Origins {
		if original == source {
			return reportNode
		}
	}
	reportNode := r.Report.CreateBlankNode()
	r.Origins[reportNode] = source
	return reportNode
}

type nativeTermKind uint8

const (
	nativeIRIKind nativeTermKind = iota + 1
	nativeBlankKind
	nativeLiteralKind
)

// Identity is RDF identity, not numeric value equality. Stage scopes keep Blank
// Nodes separate even when two Stages load the same NamedGraph revision.
type nativeTermKey struct {
	kind     nativeTermKind
	iri      string
	stage    sst.Stage
	graph    uuid.UUID
	blank    uuid.UUID
	lexical  string
	datatype string
	language string
}

func nativeIRI(iri string) nativeTermKey {
	return nativeTermKey{kind: nativeIRIKind, iri: iri}
}

func nativeTermFromSST(source sst.Term) (nativeTermKey, error) {
	if source == nil {
		return nativeTermKey{}, errors.New("native SHACL graph: nil Term")
	}
	var term nativeTermKey
	switch source.TermKind() {
	case sst.TermKindIBNode:
		node := source.(sst.IBNode)
		if !node.IsValid() {
			return nativeTermKey{}, errors.New("native SHACL graph: invalid IBNode")
		}
		if node.IsBlankNode() {
			graph := node.OwningGraph()
			term = nativeTermKey{kind: nativeBlankKind, stage: graph.Stage(), graph: graph.ID(), blank: node.ID()}
		} else {
			term = nativeIRI(node.IRI().String())
		}
	case sst.TermKindTermCollection, sst.TermKindLiteralCollection:
		return nativeTermKey{}, errors.New("native SHACL term identity: Collection requires head or occurrence identity")
	case sst.TermKindLiteral:
		literal := source.(sst.Literal)
		key := nativeTermKey{kind: nativeLiteralKind, datatype: literal.DataType().IRI().String()}
		switch value := literal.(type) {
		case sst.String:
			key.lexical = string(value)
		case sst.Decimal:
			key.lexical = string(value)
		case sst.LangString:
			key.lexical, key.language = value.Val, strings.ToLower(value.LangTag)
		case sst.TypedString:
			key.lexical = value.Val
		case sst.Double:
			key.lexical = strings.ReplaceAll(strconv.FormatFloat(float64(value), 'g', -1, 64), "Inf", "INF")
		case sst.Float:
			key.lexical = strings.ReplaceAll(strconv.FormatFloat(float64(value), 'g', -1, 32), "Inf", "INF")
		case sst.Boolean:
			key.lexical = strconv.FormatBool(bool(value))
		case sst.Integer, sst.Byte, sst.Short, sst.Int, sst.Long, sst.UnsignedByte, sst.UnsignedShort, sst.UnsignedInt, sst.UnsignedLong:
			key.lexical = fmt.Sprint(value)
		default:
			return nativeTermKey{}, fmt.Errorf("native SHACL graph: unsupported Literal %T", literal)
		}
		term = key
	default:
		return nativeTermKey{}, fmt.Errorf("native SHACL graph: unsupported Term kind %v", source.TermKind())
	}
	return term, nil
}

func nativeGraphInput(graph sst.NamedGraph) error {
	if graph == nil || !graph.IsValid() {
		return errors.New("native SHACL graph: invalid NamedGraph")
	}
	if graph.IsReferenced() {
		return fmt.Errorf("native SHACL graph: NamedGraph %s is not loaded", graph.IRI())
	}
	return nil
}
