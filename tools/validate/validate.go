// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

// Package validate contains the code to validate SST data contained in a Stage.
package validate

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"strings"

	"github.com/semanticstep/sst-core/sst"
	_ "github.com/semanticstep/sst-core/vocabularies/dict"
	"github.com/semanticstep/sst-core/vocabularies/owl"
	"github.com/semanticstep/sst-core/vocabularies/rdf"
	"github.com/semanticstep/sst-core/vocabularies/rdfs"
	"github.com/semanticstep/sst-core/vocabularies/ssmeta"
	"github.com/semanticstep/sst-core/vocabularies/xsd"
	"go.uber.org/zap"
)

var (
	ErrRDFTypeMissing      = &tripleFormatterError{message: "rdf:type missing", format: "missing%*s%*s%*s rdf:type"}
	ErrDomainMismatch      = &tripleFormatterError{message: "domain mismatch", format: "domain mismatch%*s%*s%*s"}
	ErrRangeMismatch       = &tripleFormatterError{message: "range mismatch", format: "range mismatch%*s%*s%*s"}
	ErrIrreflexiveProperty = &tripleFormatterError{
		message: "irreflexive property self-reference",
		format:  "irreflexive property self-reference%*s%*s%*s",
	}
	errBreakFor = errors.New("break for")
)

type ValidationName string

// copyStageInto copies all local NamedGraphs from src into dst by serialising
// each graph to Turtle and reading it back into dst.  The temporary stages
// created during copying are discarded afterwards, so only dst is modified.
func copyStageInto(dst, src sst.Stage) error {
	for _, ng := range src.NamedGraphs() {
		if ng == nil || !ng.IsValid() {
			continue
		}
		var buf bytes.Buffer
		if err := ng.RdfWrite(&buf, sst.RdfFormatTurtle); err != nil {
			return err
		}
		tempStage, err := sst.RdfRead(bufio.NewReader(&buf), sst.RdfFormatTurtle, sst.StrictHandler, sst.DefaultTriplexMode)
		if err != nil {
			return err
		}
		_, err = dst.MoveAndMerge(context.Background(), tempStage)
		if err != nil {
			return err
		}
	}
	return nil
}

// ValidateAll runs all validation kinds on the given stage and returns a report.
// validationStage contains the data to be validated.
// referenceStages contains additional data that might be referenced from the validationStage
// and might be needed to perform the validation. For example, a property with its domain
// and range might be defined in a reference stage and used in the validationStage.
// Neither validationStage nor referenceStages are modified.
func ValidateAll(validationStage sst.Stage, referenceStages ...sst.Stage) (*ValidateReport, error) {
	// Remember original named graphs from validationStage
	originalGraphs := validationStage.NamedGraphs()
	originalIRIs := make([]sst.IRI, len(originalGraphs))
	for i, ng := range originalGraphs {
		originalIRIs[i] = ng.IRI()
	}

	// Build a working stage so we never mutate the inputs.
	workingStage := sst.OpenStage(sst.DefaultTriplexMode)

	if err := copyStageInto(workingStage, validationStage); err != nil {
		return nil, err
	}
	for _, refStage := range referenceStages {
		if refStage == nil || !refStage.IsValid() {
			continue
		}
		if err := copyStageInto(workingStage, refStage); err != nil {
			return nil, err
		}
	}

	kinds := []ValidationKind{KindRdfType, KindDomainRange, KindFunctionalProperty, KindIrreflexiveProperty}
	report := NewReport(kinds...)
	for _, iri := range originalIRIs {
		graph := workingStage.NamedGraph(iri)
		if graph == nil || !graph.IsValid() {
			continue
		}
		for _, s := range kinds {
			switch s {
			case KindRdfType:
				err := RdfType(graph, &report, outputLog{graph})
				if err != nil {
					return &report, err
				}
			case KindDomainRange:
				err := DomainAndRange(graph, &report, outputLog{graph})
				if err != nil {
					return &report, err
				}
			case KindFunctionalProperty:
				err := FunctionalProperty(graph, &report, outputLog{graph})
				if err != nil {
					return &report, err
				}
			case KindIrreflexiveProperty:
				err := IrreflexiveProperty(graph, &report, outputLog{graph})
				if err != nil {
					return &report, err
				}
			}
		}
	}
	return &report, nil
}

type predicateObject struct {
	p sst.IBNode
	o sst.Term
}

func elementInformerString(ei sst.ElementInformer) string {
	if ei == nil {
		return "<nil>"
	}
	el := ei.VocabularyElement()
	if pfx, found := sst.NamespaceToPrefix(el.Vocabulary.BaseIRI); found {
		return pfx + ":" + el.Name
	}
	return "<" + el.Vocabulary.BaseIRI + "#" + el.Name + ">"
}

func ibNodeString(graph sst.NamedGraph, n sst.IBNode) string {
	if n == nil || !n.IsValid() {
		return "<nil>"
	}
	s := graphPrefixedFragment(graph, n)
	if s != "" {
		return s
	}
	if n.IsBlankNode() {
		return "_:" + n.ID().String()
	}
	return "<" + string(n.IRI()) + ">"
}

func ibNodeListString(graph sst.NamedGraph, nodes []sst.IBNode) string {
	if len(nodes) == 0 {
		return "(none)"
	}
	var parts []string
	for _, n := range nodes {
		parts = append(parts, ibNodeString(graph, n))
	}
	return strings.Join(parts, ", ")
}

func ibNodeTypesString(graph sst.NamedGraph, n sst.IBNode) string {
	var types []sst.IBNode
	_ = n.ForAll(func(_ int, s, p sst.IBNode, o sst.Term) error {
		if n != s {
			return nil
		}
		if p.Is(rdf.Type) && (o.TermKind() == sst.TermKindIBNode || o.TermKind() == sst.TermKindTermCollection) {
			types = append(types, o.(sst.IBNode))
		}
		return nil
	})
	return ibNodeListString(graph, types)
}

func FunctionalProperty(graph sst.NamedGraph, report *ValidateReport, log Logger) error {
	const validationName = ValidationName("FunctionalProperty")
	err := log.LogForGraph(InfoEnterLevel, graph, validationName)
	if err != nil {
		return err
	}

	inverseFunctionalPropMap := make(map[predicateObject]int)

	err = graph.ForAllIBNodes(func(d sst.IBNode) error {
		err := log.Log(InfoLevel, d)
		if err != nil {
			return err
		}
		// skip NG Node
		if d.IsIRINode() && d.Fragment() == "" {
			return nil
		}

		functionalPropMap := make(map[sst.IBNode]int)
		sst.GlobalLogger.Debug("functional map empty")

		err = d.ForAll(func(_ int, s, p sst.IBNode, o sst.Term) error {
			if d != s {
				return nil
			}
			sst.GlobalLogger.Debug("", zap.String("subj", ibNodeString(graph, s)), zap.String("pred", ibNodeString(graph, p)))
			// if p is dictionary vocabulary, replace it, so it can get all infomation from vocabulary
			if p.InVocabulary() != nil {
				p, err = sst.StaticDictionary().IBNodeByVocabulary(p.InVocabulary())
				if err != nil {
					return err
				}
			}
			// sst.DebugIBNode(p)
			if isFunctionalProperty(p, functionalPropMap) {
				for key, val := range functionalPropMap {
					if val > 1 {
						err := log.Log(ErrorLevel, d, ErrDomainMismatch, p, o)
						if err != nil {
							return err
						}
						report.Error(string(graph.IRI()), Finding{
							Kind:    KindFunctionalProperty,
							Rule:    RulePredicateFunctionalProperty,
							Message: "FunctionalProperty " + key.PrefixedFragment() + " must be used only once for a subject",
							S:       ibNodeValuesToLogString(graph, d),
							P:       ibNodeValuesToLogString(graph, p),
							O:       valuesToLogString(graph, o),
						})
					}
				}
			} else {
				sst.GlobalLogger.Debug("Not a functionalProperty", zap.String("", p.Fragment()))
			}

			if isInverseFunctionalProperty(p, o, inverseFunctionalPropMap) {
				for key, val := range inverseFunctionalPropMap {
					if val > 1 {
						err := log.Log(ErrorLevel, d, ErrDomainMismatch, p, o)
						if err != nil {
							return err
						}
						report.Error(string(graph.IRI()), Finding{
							Kind:    KindFunctionalProperty,
							Rule:    RulePredicateInverseFunctionalProperty,
							Message: "InverseFunctionalProperty " + key.p.PrefixedFragment() + " must be used only once for an object",
							S:       ibNodeValuesToLogString(graph, d),
							P:       ibNodeValuesToLogString(graph, p),
							O:       valuesToLogString(graph, o),
						})
					}
				}
			} else {
				sst.GlobalLogger.Debug("Not a InverseFunctionalProperty", zap.String("", p.Fragment()))
			}
			return nil
		})
		if err != nil {
			return err
		}

		return nil
	})
	if err != nil {
		return err
	}

	return log.LogForGraph(InfoLeaveLevel, graph, validationName)
}

// IrreflexiveProperty reports triples whose irreflexive predicate relates a node to itself.
func IrreflexiveProperty(graph sst.NamedGraph, report *ValidateReport, log Logger) error {
	const validationName = ValidationName("IrreflexiveProperty")
	if err := log.LogForGraph(InfoEnterLevel, graph, validationName); err != nil {
		return err
	}

	err := graph.ForAllIBNodes(func(d sst.IBNode) error {
		return d.ForAll(func(_ int, s, p sst.IBNode, o sst.Term) error {
			if d != s || o.TermKind() != sst.TermKindIBNode || s != o.(sst.IBNode) ||
				!isIrreflexiveProperty(p, make(map[string]struct{})) {
				return nil
			}
			if err := log.Log(ErrorLevel, s, ErrIrreflexiveProperty, p, o); err != nil {
				return err
			}
			report.Error(string(graph.IRI()), Finding{
				Kind:    KindIrreflexiveProperty,
				Rule:    RuleIrreflexivePropertySelfReference,
				Message: ibNodeValuesToLogString(graph, p) + " is irreflexive and must not relate a node to itself",
				S:       ibNodeValuesToLogString(graph, s),
				P:       ibNodeValuesToLogString(graph, p),
				O:       ibNodeValuesToLogString(graph, o.(sst.IBNode)),
			})
			return nil
		})
	})
	if err != nil {
		return err
	}
	return log.LogForGraph(InfoLeaveLevel, graph, validationName)
}

func isIrreflexiveProperty(p sst.IBNode, visited map[string]struct{}) bool {
	key := "irreflexive-property:" + p.IRI().String()
	if _, found := visited[key]; found {
		return false
	}
	visited[key] = struct{}{}

	if info := p.InVocabulary(); info != nil && isIrreflexivePropertyInfo(info, visited) {
		return true
	}

	found := false
	_ = p.ForAll(func(_ int, s, predicate sst.IBNode, o sst.Term) error {
		if p != s || o.TermKind() != sst.TermKindIBNode {
			return nil
		}
		object := o.(sst.IBNode)
		if predicate.Is(rdf.Type) && object.Is(owl.IrreflexiveProperty) {
			found = true
			return errBreakFor
		}
		if predicate.Is(rdfs.SubPropertyOf) && isIrreflexiveProperty(object, visited) {
			found = true
			return errBreakFor
		}
		return nil
	})
	return found
}

func isIrreflexivePropertyInfo(info sst.ElementInformer, visited map[string]struct{}) bool {
	element := info.VocabularyElement()
	key := "irreflexive-property-info:" + element.IRI().String()
	if _, found := visited[key]; found {
		return false
	}
	visited[key] = struct{}{}
	if info.IsIrreflexiveProperty() {
		return true
	}
	if superProperty := info.SubPropertyOf(); superProperty != nil {
		return isIrreflexivePropertyInfo(superProperty, visited)
	}
	return false
}

func RdfType(graph sst.NamedGraph, report *ValidateReport, log Logger) error {
	const validationName = ValidationName("ValidateRdfType")
	err := log.LogForGraph(InfoEnterLevel, graph, validationName)
	if err != nil {
		return err
	}
	err = graph.ForAllIBNodes(func(d sst.IBNode) error {
		err := log.Log(InfoLevel, d)
		if err != nil {
			return err
		}

		var types []sst.IBNode
		err = d.ForAll(func(_ int, s, p sst.IBNode, o sst.Term) error {
			if d != s {
				return nil
			}
			if p.Is(rdf.Type) && (o.TermKind() == sst.TermKindIBNode || o.TermKind() == sst.TermKindTermCollection) {
				types = append(types, o.(sst.IBNode))
				return nil
			}
			return nil
		})
		if err != nil {
			return err
		}

		// skip NG Node
		if d.IsIRINode() && d.Fragment() == "" {
			return nil
		}

		// skip TermCollection rdf:type checking
		if d.IsTermCollection() {
			return nil
		}

		if len(types) == 0 {
			err := log.Log(ErrorLevel, d, ErrRDFTypeMissing)
			if err != nil {
				return err
			}
			report.Error(string(graph.IRI()), Finding{
				Kind:    KindRdfType,
				Rule:    RuleRdfTypeMissing,
				Message: ibNodeValuesToLogString(graph, d) + " has no rdf:type",
				S:       ibNodeValuesToLogString(graph, d),
			})
		} else {
			isMainClass := false
			isPropertyType := false
			hasAbstractClass := false

			// skip class definitions
			for _, t := range types {
				if t.Is(owl.Class) {
					return nil
				}
			}

			for _, t := range types {
				if isAbstractClassNode(t) {
					hasAbstractClass = true
					report.Error(string(graph.IRI()), Finding{
						Kind: KindRdfType,
						Rule: RuleAbstractClassUsedAsRdfType,
						Message: ibNodeValuesToLogString(graph, d) + " must not use abstract class " +
							ibNodeValuesToLogString(graph, t) + " as rdf:type",
						S: ibNodeValuesToLogString(graph, d),
						P: "rdf:type",
						O: ibNodeValuesToLogString(graph, t),
					})
				}
				if isMainClassNode(t) {
					isMainClass = true
				}
			}

			// a rdf:Property, owl:ObjectProperty or owl:DatatypeProperty together with a statement
			// that the subject is a rdfs:subPropertyOf of a property defined in one of the SST Vocabularies or any subProperty of these.
			// The answer has to be found within the current dataset, otherwise it is an error.
			isPropertyType = isValidProperty(d)

			if isMainClass {
				sst.GlobalLogger.Debug("isMainClass found", zap.String("node", ibNodeValuesToLogString(graph, d)))
			}

			if isPropertyType {
				sst.GlobalLogger.Debug("isPropertyType found", zap.String("node", ibNodeValuesToLogString(graph, d)))
			}

			if !hasAbstractClass && !isMainClass && !isPropertyType {
				err := log.Log(ErrorLevel, d, ErrRDFTypeMissing)
				if err != nil {
					return err
				}
				report.Error(string(graph.IRI()), Finding{
					Kind:    KindRdfType,
					Rule:    RuleRdfTypeWrong,
					Message: ibNodeValuesToLogString(graph, d) + " does not contain a type that is either property or main class",
					S:       ibNodeValuesToLogString(graph, d),
				})
			}

		}
		return nil
	})
	if err != nil {
		return err
	}
	return log.LogForGraph(InfoLeaveLevel, graph, validationName)
}

// value pass.
func isFunctionalProperty(subj sst.IBNode, all map[sst.IBNode]int) bool {
	isFunctionalPropBool := false
	subj.ForAll(func(_ int, s, predPred sst.IBNode, o sst.Term) error {
		if subj == s {
			if predPred.Is(rdf.Type) && o.TermKind() == sst.TermKindIBNode {
				if o.(sst.IBNode).Is(owl.FunctionalProperty) {
					_, ok := all[subj]
					if ok {
						all[subj]++
					} else {
						all[subj] = 1
					}
					// sst.DebugIBNode(subj)
					sst.GlobalLogger.Debug("functional map modified", zap.String("", subj.Fragment()), zap.Int("", all[subj]))
					isFunctionalPropBool = true
					return nil
				}
			}
		}
		return nil
	})

	// if !isFunctionalPropBool {
	subj.ForAll(func(_ int, s, predPred sst.IBNode, oo sst.Term) (err error) {
		if subj == s {
			if predPred.Is(rdfs.SubPropertyOf) && oo.TermKind() == sst.TermKindIBNode {
				if oo.(sst.IBNode).InVocabulary() != nil {
					oo, err = sst.StaticDictionary().IBNodeByVocabulary(oo.(sst.IBNode).InVocabulary())
					if err != nil {
						return err
					}
				}
				isFunctionalPropBool = isFunctionalPropBool || isFunctionalProperty(oo.(sst.IBNode), all)
			}
		}
		return nil
	})
	// }

	return isFunctionalPropBool
}

func isInverseFunctionalProperty(subj sst.IBNode, obj sst.Term, all map[predicateObject]int) bool {
	isInverseFunctionalPropBool := false
	subj.ForAll(func(_ int, s, predPred sst.IBNode, o sst.Term) error {
		if subj == s {
			if predPred.Is(rdf.Type) && o.TermKind() == sst.TermKindIBNode {
				if o.(sst.IBNode).Is(owl.InverseFunctionalProperty) {
					_, ok := all[predicateObject{subj, obj}]
					if ok {
						all[predicateObject{subj, obj}]++
					} else {
						all[predicateObject{subj, obj}] = 1
					}

					sst.GlobalLogger.Debug("inverseFunctional map modified",
						zap.String("", subj.Fragment()), zap.String("", obj.(sst.IBNode).Fragment()),
						zap.Int("", all[predicateObject{subj, obj}]))
					isInverseFunctionalPropBool = true
					return nil
				}
			}
		}
		return nil
	})

	// if !isInverseFunctionalPropBool {
	subj.ForAll(func(_ int, s, predPred sst.IBNode, oo sst.Term) (err error) {
		if subj == s {
			if predPred.Is(rdfs.SubPropertyOf) && oo.TermKind() == sst.TermKindIBNode {
				if oo.(sst.IBNode).InVocabulary() != nil {
					oo, err = sst.StaticDictionary().IBNodeByVocabulary(oo.(sst.IBNode).InVocabulary())
					if err != nil {
						return err
					}
				}
				isInverseFunctionalPropBool = isInverseFunctionalPropBool || isInverseFunctionalProperty(oo.(sst.IBNode), obj, all)
			}
		}
		return nil
	})
	// }

	return isInverseFunctionalPropBool
}

func isMainClassNode(t sst.IBNode) bool {
	if tElementInfo := t.InVocabulary(); tElementInfo != nil {
		return tElementInfo.IsMainClass(sst.Element{})
	}

	isMainClass := false
	t.ForAll(func(_ int, s, p sst.IBNode, o sst.Term) error {
		if t != s {
			return nil
		}
		if p.Is(rdf.Type) && o.TermKind() == sst.TermKindIBNode {
			if o.(sst.IBNode).Is(ssmeta.MainClass) {
				isMainClass = true
				return errBreakFor
			}
		}
		if p.Is(rdfs.SubClassOf) && o.TermKind() == sst.TermKindIBNode {
			oo := o.(sst.IBNode)
			if isMainClassNode(oo) {
				isMainClass = true
				return errBreakFor
			}
		}
		return nil
	})
	return isMainClass
}

func isAbstractClassNode(t sst.IBNode) bool {
	if info := t.InVocabulary(); info != nil {
		return info.IsAbstractClass()
	}

	isAbstractClass := false
	_ = t.ForAll(func(_ int, s, p sst.IBNode, o sst.Term) error {
		if t == s && p.Is(rdf.Type) && o.TermKind() == sst.TermKindIBNode && o.(sst.IBNode).Is(ssmeta.AbstractClass) {
			isAbstractClass = true
			return errBreakFor
		}
		return nil
	})
	return isAbstractClass
}

// isPropertyClass reports whether class is rdf:Property or a subclass of it.
// Compiled vocabularies expose the transitive class hierarchy through IsKind;
// classes defined in application data are followed through rdfs:subClassOf.
func isPropertyClass(class sst.IBNode, visited map[string]struct{}) bool {
	key := "class:" + ibNodeKey(class)
	if _, found := visited[key]; found {
		return false
	}
	visited[key] = struct{}{}

	if class.Is(rdf.Property) || class.Is(owl.ObjectProperty) || class.Is(owl.DatatypeProperty) ||
		class.IsKind(rdf.Property) {
		return true
	}

	found := false
	_ = class.ForAll(func(_ int, s, p sst.IBNode, o sst.Term) error {
		if class != s || !p.Is(rdfs.SubClassOf) || o.TermKind() != sst.TermKindIBNode {
			return nil
		}
		if isPropertyClass(o.(sst.IBNode), visited) {
			found = true
			return errBreakFor
		}
		return nil
	})
	return found
}

// isValidProperty reports whether subj is an RDF Property. Besides direct
// rdf:Property/owl property declarations, it applies the RDFS entailments from
// rdf:type plus rdfs:subClassOf and from rdfs:subPropertyOf. The visited set
// prevents malformed cyclic application definitions from recursing forever.
func isValidProperty(subj sst.IBNode) bool {
	return isValidPropertyWithVisited(subj, make(map[string]struct{}))
}

func isValidPropertyWithVisited(subj sst.IBNode, visited map[string]struct{}) bool {
	key := "property:" + ibNodeKey(subj)
	if _, found := visited[key]; found {
		return false
	}
	visited[key] = struct{}{}

	if info := subj.InVocabulary(); info != nil && info.IsProperty() {
		return true
	}

	found := false
	_ = subj.ForAll(func(_ int, s, p sst.IBNode, o sst.Term) error {
		if subj != s || o.TermKind() != sst.TermKindIBNode {
			return nil
		}

		object := o.(sst.IBNode)
		switch {
		case p.Is(rdf.Type):
			if isPropertyClass(object, visited) {
				found = true
				return errBreakFor
			}
		case p.Is(rdfs.SubPropertyOf):
			if isValidPropertyWithVisited(object, visited) {
				found = true
				return errBreakFor
			}
		}
		return nil
	})
	return found
}

func literalCheck(rang sst.ElementInformer, li sst.Literal) (expected string, real string, ok bool) {
	expected = elementInformerString(rang)
	dt := li.DataType()
	if dt != nil {
		if datatype := dt.InVocabulary(); datatype != nil && dt.IsKind(rang) {
			real = elementInformerString(datatype)
			return expected, real, true
		}
	}

	// rdfs:Literal matches any literal
	if _, isLiteral := rang.(rdfs.KindLiteral); isLiteral {
		return expected, real, true
	}

	switch li.(type) {
	case sst.LangString:
		_, ok = rang.(rdf.KindLangString)
		real = "rdf:langString"
	case sst.String:
		_, ok = rang.(xsd.KindString)
		real = "xsd:string"
	case sst.Double:
		_, ok = rang.(xsd.KindDouble)
		real = "xsd:double"
	case sst.Decimal:
		_, ok = rang.(xsd.KindDecimal)
		real = "xsd:decimal"
	case sst.Float:
		_, ok = rang.(xsd.KindFloat)
		real = "xsd:float"
	case sst.Integer:
		_, ok = rang.(xsd.KindInteger)
		real = "xsd:integer"
	case sst.Int:
		_, ok = rang.(xsd.KindInt)
		real = "xsd:int"
	case sst.Long:
		_, ok = rang.(xsd.KindLong)
		real = "xsd:long"
	case sst.Short:
		_, ok = rang.(xsd.KindShort)
		real = "xsd:short"
	case sst.Byte:
		_, ok = rang.(xsd.KindByte)
		real = "xsd:byte"
	case sst.Boolean:
		_, ok = rang.(xsd.KindBoolean)
		real = "xsd:boolean"
	default:
		if dt != nil && dt.IsValid() {
			real = dt.PrefixedFragment()
			if real == "" {
				real = string(dt.IRI())
			}
		}
		if real == "" {
			real = "(unknown)"
		}
	}

	return
}

// isDatatypeProperty reports whether a compiled or late-bound predicate is a DatatypeProperty.
func isDatatypeProperty(pred sst.ElementInformer, node sst.IBNode, idx *graphIndex) bool {
	if isCompiledPropertyKind(pred, sst.ElementInformer.IsDatatypeProperty) {
		return true
	}
	if isDatatypePropertyFromGraph(idx, node) {
		return true
	}
	return isPropertyKindNode(node, sst.ElementInformer.IsDatatypeProperty, owl.DatatypeProperty, make(map[string]struct{}))
}

// isObjectProperty reports whether a compiled or late-bound predicate is an ObjectProperty.
func isObjectProperty(pred sst.ElementInformer, node sst.IBNode, idx *graphIndex) bool {
	if isCompiledPropertyKind(pred, sst.ElementInformer.IsObjectProperty) {
		return true
	}
	if isObjectPropertyFromGraph(idx, node) {
		return true
	}
	return isPropertyKindNode(node, sst.ElementInformer.IsObjectProperty, owl.ObjectProperty, make(map[string]struct{}))
}

func isCompiledPropertyKind(pred sst.ElementInformer, matches func(sst.ElementInformer) bool) bool {
	visited := make(map[string]struct{})
	for pred != nil {
		key := string(pred.IRI())
		if _, found := visited[key]; found {
			return false
		}
		visited[key] = struct{}{}
		if matches(pred) {
			return true
		}
		pred = pred.SubPropertyOf()
	}
	return false
}

// isPropertyKindNode follows late-bound subPropertyOf statements to an explicit property-kind declaration.
func isPropertyKindNode(
	node sst.IBNode,
	matches func(sst.ElementInformer) bool,
	kind sst.ElementInformer,
	visited map[string]struct{},
) bool {
	key := ibNodeKey(node)
	if _, found := visited[key]; found {
		return false
	}
	visited[key] = struct{}{}
	found := false
	_ = node.ForAll(func(_ int, s, p sst.IBNode, o sst.Term) error {
		if node != s || o.TermKind() != sst.TermKindIBNode {
			return nil
		}
		object := o.(sst.IBNode)
		if p.Is(rdf.Type) && object.Is(kind) {
			found = true
			return errBreakFor
		}
		if !p.Is(rdfs.SubPropertyOf) {
			return nil
		}
		if info := object.InVocabulary(); info != nil {
			found = isCompiledPropertyKind(info, matches)
		} else {
			found = isPropertyKindNode(object, matches, kind, visited)
		}
		if found {
			return errBreakFor
		}
		return nil
	})
	return found
}

// propertyConstraint represents either a compiled or late-bound domain or range constraint.
type propertyConstraint struct {
	early sst.ElementInformer
	node  sst.IBNode
}

// additionalPropertyConstraints collects constraints not handled by the predicate's primary metadata.
func additionalPropertyConstraints(pred sst.ElementInformer, node sst.IBNode, idx *graphIndex) (domains, ranges []propertyConstraint) {
	seenProperties := make(map[string]struct{})
	seenConstraints := make(map[string]struct{})
	addConstraint := func(kind string, constraint propertyConstraint) {
		key := kind + ":"
		if constraint.early != nil {
			key += string(constraint.early.IRI())
		} else {
			key += ibNodeKey(constraint.node)
		}
		if _, found := seenConstraints[key]; found {
			return
		}
		seenConstraints[key] = struct{}{}
		if kind == "domain" {
			domains = append(domains, constraint)
		} else {
			ranges = append(ranges, constraint)
		}
	}

	// The compiler has already folded the constraints of super-properties and
	// inverses into a compiled ElementInformer. Only late-bound (punned)
	// properties need graph traversal here.
	if pred != nil {
		return nil, nil
	}

	key := ibNodeKey(node)
	if domains := idx.domainOf[key]; len(domains) > 1 {
		for _, domain := range domains[1:] {
			addConstraint("domain", propertyConstraint{node: domain})
		}
	}
	if ranges := idx.rangeOf[key]; len(ranges) > 1 {
		for _, rang := range ranges[1:] {
			addConstraint("range", propertyConstraint{node: rang})
		}
	}

	var walkGraph func(sst.IBNode)
	walkGraph = func(property sst.IBNode) {
		key := ibNodeKey(property)
		if _, found := seenProperties[key]; found {
			return
		}
		seenProperties[key] = struct{}{}
		var directDomains, directRanges, supers []sst.IBNode
		_ = property.ForAll(func(_ int, s, p sst.IBNode, o sst.Term) error {
			if property != s || o.TermKind() != sst.TermKindIBNode {
				return nil
			}
			switch {
			case p.Is(rdfs.Domain):
				directDomains = append(directDomains, o.(sst.IBNode))
			case p.Is(rdfs.Range):
				directRanges = append(directRanges, o.(sst.IBNode))
			case p.Is(rdfs.SubPropertyOf):
				supers = append(supers, o.(sst.IBNode))
			}
			return nil
		})
		if property != node || len(idx.domainOf[key]) == 0 {
			for _, domain := range directDomains {
				addConstraint("domain", propertyConstraint{node: domain})
			}
		}
		if property != node || len(idx.rangeOf[key]) == 0 {
			for _, rang := range directRanges {
				addConstraint("range", propertyConstraint{node: rang})
			}
		}
		for _, indexedSuper := range idx.subPropertyOf[key] {
			found := false
			for _, super := range supers {
				found = found || ibNodeKey(super) == ibNodeKey(indexedSuper)
			}
			if !found {
				supers = append(supers, indexedSuper)
			}
		}
		for _, super := range supers {
			if info := super.InVocabulary(); info != nil {
				if domain := info.Domain(); domain != nil {
					addConstraint("domain", propertyConstraint{early: domain})
				}
				if rang := info.Range(); rang != nil {
					addConstraint("range", propertyConstraint{early: rang})
				}
				continue
			}
			for _, domain := range idx.domainOf[ibNodeKey(super)] {
				addConstraint("domain", propertyConstraint{node: domain})
			}
			for _, rang := range idx.rangeOf[ibNodeKey(super)] {
				addConstraint("range", propertyConstraint{node: rang})
			}
			walkGraph(super)
		}
	}
	walkGraph(node)
	return domains, ranges
}

// nodeHasEarlyType reports whether node has a type compatible with a compiled constraint.
func nodeHasEarlyType(node sst.IBNode, expected sst.ElementInformer, idx *graphIndex) bool {
	expectedNode, _ := sst.StaticDictionary().Element(expected.VocabularyElement())
	found := false
	_ = node.ForAll(func(_ int, s, p sst.IBNode, o sst.Term) error {
		if node != s || !p.Is(rdf.Type) || o.TermKind() != sst.TermKindIBNode {
			return nil
		}
		typeNode := o.(sst.IBNode)
		if info := typeNode.InVocabulary(); info != nil {
			if dictionaryNode, err := sst.StaticDictionary().IBNodeByVocabulary(info); err == nil {
				typeNode = dictionaryNode
			}
		}
		if typeNode.IsKind(expected) || (expectedNode != nil && isKindFromGraph(idx, typeNode, expectedNode)) {
			found = true
			return errBreakFor
		}
		return nil
	})
	return found
}

// termMatchesConstraint reports whether a Term satisfies a compiled or late-bound constraint.
func termMatchesConstraint(term sst.Term, constraint propertyConstraint, idx *graphIndex) bool {
	if term.TermKind() == sst.TermKindTermCollection || term.TermKind() == sst.TermKindLiteralCollection {
		return collectionMatchesConstraint(term, constraint, idx, make(map[string]struct{}))
	}
	if constraint.early == nil && constraint.node.InVocabulary() != nil {
		constraint.early = constraint.node.InVocabulary()
	}
	if term.TermKind() == sst.TermKindIBNode {
		expected := constraint.node
		if constraint.early != nil {
			if node, err := sst.StaticDictionary().Element(constraint.early.VocabularyElement()); err == nil {
				expected = node
			}
		}
		if expected != nil && propertyMatchesConstraint(idx, term.(sst.IBNode), expected, make(map[string]struct{})) {
			return true
		}
	}
	if expected := constraint.early; expected != nil {
		switch term.TermKind() {
		case sst.TermKindIBNode:
			return nodeHasEarlyType(term.(sst.IBNode), expected, idx)
		case sst.TermKindLiteral:
			_, _, ok := literalCheck(expected, term.(sst.Literal))
			return ok
		case sst.TermKindLiteralCollection:
			_, _, ok := literalCheck(expected, term.(sst.LiteralCollection).Member(0))
			return ok
		}
		return false
	}

	switch term.TermKind() {
	case sst.TermKindIBNode:
		node := term.(sst.IBNode)
		found := false
		_ = node.ForAll(func(_ int, s, p sst.IBNode, o sst.Term) error {
			if node == s && p.Is(rdf.Type) && o.TermKind() == sst.TermKindIBNode &&
				isKindFromGraph(idx, o.(sst.IBNode), constraint.node) {
				found = true
				return errBreakFor
			}
			return nil
		})
		return found
	case sst.TermKindLiteral:
		return isKindFromGraph(idx, term.(sst.Literal).DataType(), constraint.node)
	case sst.TermKindLiteralCollection:
		return isKindFromGraph(idx, term.(sst.LiteralCollection).DataType(), constraint.node)
	}
	return false
}

// propertyConstraintString returns a readable name for a domain or range constraint.
func propertyConstraintString(graph sst.NamedGraph, constraint propertyConstraint) string {
	if constraint.early != nil {
		return elementInformerString(constraint.early)
	}
	return ibNodeString(graph, constraint.node)
}

// isLiteralValuedTerm reports whether a Term contains only Literal values in SST collection form.
func isLiteralValuedTerm(term sst.Term) bool {
	switch term.TermKind() {
	case sst.TermKindLiteral, sst.TermKindLiteralCollection:
		return true
	case sst.TermKindTermCollection:
		valid := true
		term.(sst.TermCollection).ForMembers(func(_ int, member sst.Term) {
			valid = valid && isLiteralValuedTerm(member)
		})
		return valid
	default:
		return false
	}
}

// isNodeValuedTerm reports whether a Term is a Node in the SST data model.
func isNodeValuedTerm(term sst.Term) bool {
	return term.TermKind() == sst.TermKindIBNode || term.TermKind() == sst.TermKindTermCollection
}

// isValidObjectPropertyObject reports whether a Term can represent the value of an owl:ObjectProperty.
func isValidObjectPropertyObject(pred sst.ElementInformer, property sst.IBNode, term sst.Term, idx *graphIndex) bool {
	if isNodeValuedTerm(term) {
		return true
	}
	if term.TermKind() != sst.TermKindLiteralCollection {
		return false
	}
	if pred != nil && pred.Range() != nil {
		return collectionMatchesConstraint(nil, propertyConstraint{early: pred.Range()}, idx, make(map[string]struct{}))
	}
	if rang := rangeFromGraph(idx, property); rang != nil {
		return collectionMatchesConstraint(nil, propertyConstraint{node: rang}, idx, make(map[string]struct{}))
	}
	_, ranges := additionalPropertyConstraints(pred, property, idx)
	for _, rang := range ranges {
		if collectionMatchesConstraint(nil, rang, idx, make(map[string]struct{})) {
			return true
		}
	}
	return false
}

func DomainAndRange(graph sst.NamedGraph, report *ValidateReport, log Logger) error {
	const validationName = ValidationName("ValidateDomainAndRange")
	err := log.LogForGraph(InfoEnterLevel, graph, validationName)
	if err != nil {
		return err
	}

	// Build an in-memory index of rdfs:domain, rdfs:range and rdfs:subClassOf
	// declared inside the graph itself so that late-binding validation works
	// for predicates/classes that are not part of a compiled vocabulary.
	idx := buildGraphIndex(graph)

	err = graph.ForAllIBNodes(func(d sst.IBNode) error {
		var types []sst.IBNode
		type predicateObject struct {
			p sst.IBNode
			o sst.Term
		}
		var predicateObjectTuples []predicateObject
		err = d.ForAll(func(_ int, s, p sst.IBNode, o sst.Term) error {
			if d != s {
				return nil
			}

			// skip TermCollection rdf:type checking
			// if d.IsTermCollection() {
			// return nil
			// }

			if p.Is(rdf.Type) && (o.TermKind() == sst.TermKindIBNode || o.TermKind() == sst.TermKindTermCollection) {
				types = append(types, o.(sst.IBNode))
				return nil
			}
			predicateObjectTuples = append(predicateObjectTuples, predicateObject{p: p, o: o})

			pElementInfo := p.InVocabulary()
			pIsProperty := false

			// check in compiled vocabulary (early binding)
			if pElementInfo != nil && pElementInfo.IsProperty() {
				pIsProperty = true
			}

			// check in graph triples (late binding)
			if !pIsProperty {
				pIsProperty = isValidProperty(p)
			}

			if !pIsProperty {
				err := log.Log(ErrorLevel, d, ErrDomainMismatch, p, o)
				if err != nil {
					return err
				}
				report.Error(string(graph.IRI()), Finding{
					Kind:    KindDomainRange,
					Rule:    RulePredicateNotProperty,
					Message: "the predicate is not a valid property, found types " + ibNodeTypesString(graph, p),
					S:       ibNodeValuesToLogString(graph, d),
					P:       ibNodeValuesToLogString(graph, p),
					O:       valuesToLogString(graph, o),
				})
			}

			return nil
		})
		if err != nil {
			return err
		}
		for _, po := range predicateObjectTuples {
			// when p is rdf.first, means the subject is the TermCollection BlankNode, so skip checking its domain
			if po.p.Is(rdf.First) {
				continue
			}
			pred := po.p.InVocabulary()
			additionalDomains, additionalRanges := additionalPropertyConstraints(pred, po.p, idx)
			for _, domain := range additionalDomains {
				if termMatchesConstraint(d, domain, idx) {
					continue
				}
				report.Error(string(graph.IRI()), Finding{
					Kind:    KindDomainRange,
					Rule:    RuleDomainMismatch,
					Message: "domain mismatch inherited from super-property, expected " + propertyConstraintString(graph, domain),
					S:       ibNodeValuesToLogString(graph, d),
					P:       ibNodeValuesToLogString(graph, po.p),
					O:       valuesToLogString(graph, po.o),
				})
			}
			for _, rang := range additionalRanges {
				if termMatchesConstraint(po.o, rang, idx) {
					continue
				}
				report.Error(string(graph.IRI()), Finding{
					Kind:    KindDomainRange,
					Rule:    RuleRangeMismatch,
					Message: "range mismatch inherited from super-property, expected " + propertyConstraintString(graph, rang),
					S:       ibNodeValuesToLogString(graph, d),
					P:       ibNodeValuesToLogString(graph, po.p),
					O:       valuesToLogString(graph, po.o),
				})
			}
			if isDatatypeProperty(pred, po.p, idx) && !isLiteralValuedTerm(po.o) {
				err := log.Log(ErrorLevel, d, ErrRangeMismatch, po.p, po.o)
				if err != nil {
					return err
				}
				report.Error(string(graph.IRI()), Finding{
					Kind:    KindDomainRange,
					Rule:    RuleRangeMismatch,
					Message: "range mismatch, owl:DatatypeProperty requires a literal object",
					S:       ibNodeValuesToLogString(graph, d),
					P:       ibNodeValuesToLogString(graph, po.p),
					O:       valuesToLogString(graph, po.o),
				})
				continue
			}
			if isObjectProperty(pred, po.p, idx) && !isValidObjectPropertyObject(pred, po.p, po.o, idx) {
				err := log.Log(ErrorLevel, d, ErrRangeMismatch, po.p, po.o)
				if err != nil {
					return err
				}
				report.Error(string(graph.IRI()), Finding{
					Kind:    KindDomainRange,
					Rule:    RuleRangeMismatch,
					Message: "range mismatch, owl:ObjectProperty requires a node object",
					S:       ibNodeValuesToLogString(graph, d),
					P:       ibNodeValuesToLogString(graph, po.p),
					O:       valuesToLogString(graph, po.o),
				})
				continue
			}
			if pred != nil {
				// === Early binding: predicate is in compiled vocabulary ===
				if domain := pred.Domain(); domain != nil {
					err := log.Log(InfoLevel, d, "domain", po.p, po.o)
					if err != nil {
						return err
					}
					found := termMatchesConstraint(d, propertyConstraint{early: domain}, idx)
					if !found {
						err := log.Log(ErrorLevel, d, ErrDomainMismatch, po.p, po.o)
						if err != nil {
							return err
						}
						report.Error(string(graph.IRI()), Finding{
							Kind:    KindDomainRange,
							Rule:    RuleDomainMismatch,
							Message: "domain mismatch, expected " + elementInformerString(domain) + ", found " + ibNodeListString(graph, types),
							S:       ibNodeValuesToLogString(graph, d),
							P:       ibNodeValuesToLogString(graph, po.p),
							O:       valuesToLogString(graph, po.o),
						})
					}
				}
				if rang := pred.Range(); rang != nil {
					switch po.o.TermKind() {
					case sst.TermKindIBNode:
						o := po.o.(sst.IBNode)
						if o.OwningGraph().IsReferenced() {
							if vocab := o.InVocabulary(); vocab != nil {
								v, err := sst.StaticDictionary().Element(vocab.VocabularyElement())
								if v != nil && err == nil {
									o = v
								}
							}
						}
						if !o.OwningGraph().IsReferenced() {
							err := log.Log(InfoLevel, d, "range", po.p, po.o)
							if err != nil {
								return err
							}
							found := termMatchesConstraint(o, propertyConstraint{early: rang}, idx)
							if !found {
								err := log.Log(ErrorLevel, d, ErrRangeMismatch, po.p, o)
								if err != nil {
									return err
								}
								report.Error(string(graph.IRI()), Finding{
									Kind:    KindDomainRange,
									Rule:    RuleRangeMismatch,
									Message: "range mismatch, expected " + elementInformerString(rang) + ", found " + ibNodeTypesString(graph, o),
									S:       ibNodeValuesToLogString(graph, d),
									P:       ibNodeValuesToLogString(graph, po.p),
									O:       valuesToLogString(graph, po.o),
								})
							}
						}

					case sst.TermKindTermCollection, sst.TermKindLiteralCollection:
						if !termMatchesConstraint(po.o, propertyConstraint{early: rang}, idx) {
							if err := log.Log(ErrorLevel, d, ErrRangeMismatch, po.p, po.o); err != nil {
								return err
							}
							// Keep direct-list diagnostics attached to the offending
							// members rather than to the collection's runtime UUID.
							objects := []sst.Term{nil}
							if _, isList := rang.(rdf.KindList); isList && rang.CollectionMember() != nil {
								objects = nil
								memberConstraint := propertyConstraint{early: rang.CollectionMember()}
								if po.o.TermKind() == sst.TermKindLiteralCollection {
									objects = append(objects, po.o)
								} else {
									po.o.(sst.TermCollection).ForMembers(func(_ int, member sst.Term) {
										if !termMatchesConstraint(member, memberConstraint, idx) {
											objects = append(objects, member)
										}
									})
								}
							}
							if len(objects) == 0 {
								objects = append(objects, nil)
							}
							for _, object := range objects {
								objectString := ""
								if object != nil {
									objectString = valuesToLogString(graph, object)
								}
								report.Error(string(graph.IRI()), Finding{
									Kind:    KindDomainRange,
									Rule:    RuleRangeMismatch,
									Message: "collection range mismatch, expected " + elementInformerString(rang),
									S:       ibNodeValuesToLogString(graph, d),
									P:       ibNodeValuesToLogString(graph, po.p),
									O:       objectString,
								})
							}
						}
					case sst.TermKindLiteral:
						err := log.Log(InfoLevel, d, "range", po.p, po.o)
						if err != nil {
							return err
						}

						expected, real, ok := literalCheck(rang, po.o.(sst.Literal))

						if !ok {
							err := log.Log(ErrorLevel, d, ErrRangeMismatch, po.p, po.o)
							if err != nil {
								return err
							}
							report.Error(string(graph.IRI()), Finding{
								Kind:    KindDomainRange,
								Rule:    RuleRangeMismatch,
								Message: "range mismatch, expected " + expected + ", found " + real,
								S:       ibNodeValuesToLogString(graph, d),
								P:       ibNodeValuesToLogString(graph, po.p),
								O:       valuesToLogString(graph, po.o),
							})
						}

					}
				}
			} else {
				// === Late binding: predicate not in compiled vocabulary ===
				if domain := domainFromGraph(idx, po.p); domain != nil {
					err := log.Log(InfoLevel, d, "domain", po.p, po.o)
					if err != nil {
						return err
					}
					found := termMatchesConstraint(d, propertyConstraint{node: domain}, idx)
					if !found {
						err := log.Log(ErrorLevel, d, ErrDomainMismatch, po.p, po.o)
						if err != nil {
							return err
						}
						report.Error(string(graph.IRI()), Finding{
							Kind:    KindDomainRange,
							Rule:    RuleDomainMismatch,
							Message: "domain mismatch (late binding), expected " + ibNodeString(graph, domain) + ", found " + ibNodeListString(graph, types),
							S:       ibNodeValuesToLogString(graph, d),
							P:       ibNodeValuesToLogString(graph, po.p),
							O:       valuesToLogString(graph, po.o),
						})
					}
				}
				if rang := rangeFromGraph(idx, po.p); rang != nil {
					switch po.o.TermKind() {
					case sst.TermKindIBNode:
						o := po.o.(sst.IBNode)
						err := log.Log(InfoLevel, d, "range", po.p, po.o)
						if err != nil {
							return err
						}
						found := termMatchesConstraint(o, propertyConstraint{node: rang}, idx)
						if !found {
							err := log.Log(ErrorLevel, d, ErrRangeMismatch, po.p, o)
							if err != nil {
								return err
							}
							report.Error(string(graph.IRI()), Finding{
								Kind:    KindDomainRange,
								Rule:    RuleRangeMismatch,
								Message: "range mismatch (late binding), expected " + ibNodeString(graph, rang) + ", found " + ibNodeTypesString(graph, o),
								S:       ibNodeValuesToLogString(graph, d),
								P:       ibNodeValuesToLogString(graph, po.p),
								O:       valuesToLogString(graph, po.o),
							})
						}
					case sst.TermKindLiteral, sst.TermKindTermCollection, sst.TermKindLiteralCollection:
						if !termMatchesConstraint(po.o, propertyConstraint{node: rang}, idx) {
							report.Error(string(graph.IRI()), Finding{
								Kind:    KindDomainRange,
								Rule:    RuleRangeMismatch,
								Message: "range mismatch (late binding), expected " + ibNodeString(graph, rang),
								S:       ibNodeValuesToLogString(graph, d),
								P:       ibNodeValuesToLogString(graph, po.p),
								O:       valuesToLogString(graph, po.o),
							})
						}
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return log.LogForGraph(InfoLeaveLevel, graph, validationName)
}

func ExperimentalNamedGraphForTypeDefinitions(graph sst.NamedGraph, log Logger) error {
	const validationName = ValidationName("ValidateNamedGraphForTypeDefinitions")
	err := log.LogForGraph(InfoEnterLevel, graph, validationName)
	if err != nil {
		return err
	}
	err = graph.ForIRINodes(func(ibS sst.IBNode) error {
		var isClass bool
		var isDatatypeProp bool
		var isObjectProperty bool
		var isIndividual bool
		var out []string
		err := ibS.ForAll(func(_ int, s, p sst.IBNode, o sst.Term) error {
			if s == ibS { // not inverse
				switch o.TermKind() {
				case sst.TermKindIBNode, sst.TermKindTermCollection:
					o := o.(sst.IBNode)
					if p.Is(rdf.Type) {
						isIndividual = true
						if o.Is(owl.DatatypeProperty) {
							isDatatypeProp = true
						}
						if o.Is(owl.ObjectProperty) {
							isObjectProperty = true
						}
						if o.Is(owl.Class) {
							isClass = true
						}
					}
					if p.Is(rdfs.SubClassOf) {
						isIndividual = true
					}
					if p.Is(rdfs.SubPropertyOf) {
						isObjectProperty = true
					}
				case sst.TermKindLiteral, sst.TermKindLiteralCollection:
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		if isIndividual {
			out = append(out, "individual")
		}
		if isClass {
			out = append(out, "class")
		}
		if isObjectProperty {
			out = append(out, "objectProperty")
		}
		if isDatatypeProp {
			out = append(out, "class")
		}
		return log.Log(InfoLevel, ibS, strings.Join(out, " "))
	})
	if err != nil {
		return err
	}
	return log.LogForGraph(InfoLeaveLevel, graph, validationName)
}

func ExperimentalNamedGraphForAcyclic(graph sst.NamedGraph, log Logger) error {
	const validationName = ValidationName("ValidateNamedGraphForAcyclic")
	err := log.LogForGraph(InfoEnterLevel, graph, validationName)
	if err != nil {
		return err
	}
	err = graph.ForIRINodes(func(ibS sst.IBNode) error {
		return ibS.ForAll(func(_ int, s, p sst.IBNode, o sst.Term) error {
			if s == ibS { // not inverse
				switch o.TermKind() {
				case sst.TermKindIBNode, sst.TermKindTermCollection:
					err := log.Logf(InfoLevel, ibS, "%s %s", p.IRI(), o.(sst.IBNode).IRI())
					if err != nil {
						return err
					}
				case sst.TermKindLiteral:
					err := log.Logf(InfoLevel, ibS, "%s %q^^%s", p.IRI(), o.(sst.Literal), o.(sst.Literal).DataType().IRI())
					if err != nil {
						return err
					}
				case sst.TermKindLiteralCollection:
					err := log.Logf(InfoLevel, ibS, "%s %q^^%s\n", p.IRI(), o.(sst.LiteralCollection).Values(), o.(sst.LiteralCollection).Member(0).DataType().IRI())
					if err != nil {
						return err
					}
				}
			}
			return nil
		})
	})
	if err != nil {
		return err
	}
	return log.LogForGraph(InfoLeaveLevel, graph, validationName)
}

func wave(done map[sst.IBNode]int, ib sst.IBNode, iGraph int) (int, error) {
	var count int
	_, found := done[ib]
	if !found { // not done yet?
		done[ib] = iGraph // mark done
		count++
		err := ib.ForAll(func(_ int, s, p sst.IBNode, o sst.Term) error {
			if ib.OwningGraph() == p.OwningGraph() {
				c, err := wave(done, p, iGraph)
				if err != nil {
					return err
				}
				count += c
			}
			if s == ib { // not inverse
				switch o.TermKind() {
				case sst.TermKindIBNode, sst.TermKindTermCollection:
					if ib.OwningGraph() == o.(sst.IBNode).OwningGraph() {
						c, err := wave(done, o.(sst.IBNode), iGraph)
						if err != nil {
							return err
						}
						count += c
					}
				case sst.TermKindLiteral, sst.TermKindLiteralCollection:
				}
			} else if ib.OwningGraph() == s.OwningGraph() {
				c, err := wave(done, s, iGraph)
				if err != nil {
					return err
				}
				count += c
			}
			return nil
		})
		if err != nil {
			return 0, err
		}
	}
	return count, nil
}

func ExperimentalNamedGraphForConnectedGraph(graph sst.NamedGraph, log Logger) error {
	const validationName = ValidationName("ValidateNamedGraphForConnectedGraph")
	err := log.LogForGraph(InfoEnterLevel, graph, validationName)
	if err != nil {
		return err
	}
	var iGraph int
	done := make(map[sst.IBNode]int)
	err = graph.ForIRINodes(func(ibS sst.IBNode) error {
		_, found := done[ibS]
		if !found {
			iGraph++
			count, err := wave(done, ibS, iGraph)
			if err != nil {
				return err
			}
			err = log.Logf(InfoLevel, ibS, "%d ", count)
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	err = log.LogfForGraph(InfoLevel, graph, "No of connected graphs = %d ", iGraph)
	if err != nil {
		return err
	}
	err = graph.ForIRINodes(func(ibS sst.IBNode) error {
		i, found := done[ibS]
		if !found {
			i = 0
		}
		err := log.Logf(InfoLevel, ibS, "%d", i)
		if err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	return log.LogForGraph(InfoLeaveLevel, graph, validationName)
}
