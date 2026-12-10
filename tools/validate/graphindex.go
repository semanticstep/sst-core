// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/vocabularies/owl"
	"github.com/semanticstep/sst-core/vocabularies/rdf"
	"github.com/semanticstep/sst-core/vocabularies/rdfs"
)

// ibNodeKey returns a string key that uniquely identifies an IBNode.
// Blank nodes use their UUID prefixed with "_:", while IRI nodes use their full IRI.
func ibNodeKey(n sst.IBNode) string {
	if n.IsBlankNode() {
		return "_:" + n.ID().String()
	}
	return string(n.IRI())
}

// graphIndex holds pre-computed domain/range/subClassOf information
// extracted from a NamedGraph so that late-binding validation can be
// performed without scanning the whole graph repeatedly.
type graphIndex struct {
	domainOf         map[string][]sst.IBNode // property key -> domain classes
	rangeOf          map[string][]sst.IBNode // property key -> range classes
	subClassOf       map[string][]sst.IBNode // class key -> direct superclasses
	subPropertyOf    map[string][]sst.IBNode // property key -> direct super-properties
	unionOf          map[string][]sst.IBNode // class key -> union members
	datatypeProperty map[string]bool         // property key -> owl:DatatypeProperty
	objectProperty   map[string]bool         // property key -> owl:ObjectProperty
}

// buildGraphIndex scans all triples in the given graph and populates
// domain, range and subClassOf lookup tables.
func buildGraphIndex(graph sst.NamedGraph) *graphIndex {
	idx := &graphIndex{
		domainOf:         make(map[string][]sst.IBNode),
		rangeOf:          make(map[string][]sst.IBNode),
		subClassOf:       make(map[string][]sst.IBNode),
		subPropertyOf:    make(map[string][]sst.IBNode),
		unionOf:          make(map[string][]sst.IBNode),
		datatypeProperty: make(map[string]bool),
		objectProperty:   make(map[string]bool),
	}

	_ = graph.ForAllIBNodes(func(s sst.IBNode) error {
		_ = s.ForAll(func(_ int, subj, pred sst.IBNode, obj sst.Term) error {
			if s != subj {
				return nil
			}
			switch {
			case pred.Is(rdfs.Domain) && obj.TermKind() == sst.TermKindIBNode:
				idx.domainOf[ibNodeKey(s)] = append(idx.domainOf[ibNodeKey(s)], obj.(sst.IBNode))
			case pred.Is(rdfs.Range) && obj.TermKind() == sst.TermKindIBNode:
				idx.rangeOf[ibNodeKey(s)] = append(idx.rangeOf[ibNodeKey(s)], obj.(sst.IBNode))
			case pred.Is(rdfs.SubClassOf) && obj.TermKind() == sst.TermKindIBNode:
				idx.subClassOf[ibNodeKey(s)] = append(idx.subClassOf[ibNodeKey(s)], obj.(sst.IBNode))
			case pred.Is(rdfs.SubPropertyOf) && obj.TermKind() == sst.TermKindIBNode:
				idx.subPropertyOf[ibNodeKey(s)] = append(idx.subPropertyOf[ibNodeKey(s)], obj.(sst.IBNode))
			case pred.Is(owl.UnionOf) && obj.TermKind() == sst.TermKindTermCollection:
				obj.(sst.TermCollection).ForMembers(func(_ int, member sst.Term) {
					if member.TermKind() == sst.TermKindIBNode {
						idx.unionOf[ibNodeKey(s)] = append(idx.unionOf[ibNodeKey(s)], member.(sst.IBNode))
					}
				})
			case pred.Is(rdf.Type) && obj.TermKind() == sst.TermKindIBNode && obj.(sst.IBNode).Is(owl.DatatypeProperty):
				idx.datatypeProperty[ibNodeKey(s)] = true
			case pred.Is(rdf.Type) && obj.TermKind() == sst.TermKindIBNode && obj.(sst.IBNode).Is(owl.ObjectProperty):
				idx.objectProperty[ibNodeKey(s)] = true
			}
			return nil
		})
		return nil
	})

	return idx
}

// isObjectPropertyFromGraph reports whether p is or inherits an indexed ObjectProperty.
func isObjectPropertyFromGraph(idx *graphIndex, p sst.IBNode) bool {
	return isPropertyKindFromGraph(idx, p, idx.objectProperty, make(map[string]struct{}))
}

// domainFromGraph returns the rdfs:domain of property p as declared
// inside the graph itself. If no domain is declared, nil is returned.
func domainFromGraph(idx *graphIndex, p sst.IBNode) sst.IBNode {
	domains := idx.domainOf[ibNodeKey(p)]
	if len(domains) == 0 {
		return nil
	}
	return domains[0]
}

// rangeFromGraph returns the rdfs:range of property p as declared
// inside the graph itself. If no range is declared, nil is returned.
func rangeFromGraph(idx *graphIndex, p sst.IBNode) sst.IBNode {
	ranges := idx.rangeOf[ibNodeKey(p)]
	if len(ranges) == 0 {
		return nil
	}
	return ranges[0]
}

// isDatatypePropertyFromGraph reports whether p is or inherits an indexed DatatypeProperty.
func isDatatypePropertyFromGraph(idx *graphIndex, p sst.IBNode) bool {
	return isPropertyKindFromGraph(idx, p, idx.datatypeProperty, make(map[string]struct{}))
}

func isPropertyKindFromGraph(
	idx *graphIndex,
	p sst.IBNode,
	propertyKind map[string]bool,
	visited map[string]struct{},
) bool {
	key := ibNodeKey(p)
	if _, found := visited[key]; found {
		return false
	}
	visited[key] = struct{}{}
	if propertyKind[key] {
		return true
	}
	for _, super := range idx.subPropertyOf[key] {
		if isPropertyKindFromGraph(idx, super, propertyKind, visited) {
			return true
		}
	}
	return false
}

// isKindFromGraph reports whether t is the same class as kind or is a
// subclass of kind according to rdfs:subClassOf chains found in the
// graph.
func isKindFromGraph(idx *graphIndex, t, kind sst.IBNode) bool {
	return isKindFromGraphVisited(idx, t, kind, make(map[string]struct{}))
}

// propertyMatchesConstraint matches a punned property through subPropertyOf,
// including property alternatives in a union. It does not treat class inheritance
// as property inheritance or infer an instance type from a property's Domain.
func propertyMatchesConstraint(idx *graphIndex, node, expected sst.IBNode, visited map[string]struct{}) bool {
	key := ibNodeKey(node) + "->" + ibNodeKey(expected)
	if _, found := visited[key]; found {
		return false
	}
	visited[key] = struct{}{}
	if info := expected.InVocabulary(); info != nil {
		if actual := node.InVocabulary(); actual != nil && actual.IsProperty() && node.IsKind(info) {
			return true
		}
		if definition, err := sst.StaticDictionary().Element(info.VocabularyElement()); err == nil {
			expected = definition
		}
	}
	if ibNodeKey(node) == ibNodeKey(expected) && isValidProperty(expected) {
		return true
	}
	for _, alternative := range idx.unionOf[ibNodeKey(expected)] {
		if propertyMatchesConstraint(idx, node, alternative, visited) {
			return true
		}
	}
	matched := false
	_ = expected.ForAll(func(_ int, s, p sst.IBNode, o sst.Term) error {
		if s == expected && p.Is(owl.UnionOf) && o.TermKind() == sst.TermKindTermCollection {
			o.(sst.TermCollection).ForMembers(func(_ int, member sst.Term) {
				if !matched && member.TermKind() == sst.TermKindIBNode {
					matched = propertyMatchesConstraint(idx, node, member.(sst.IBNode), visited)
				}
			})
		}
		return nil
	})
	if matched {
		return true
	}
	if info := node.InVocabulary(); info != nil && info.SubPropertyOf() != nil {
		if super, err := sst.StaticDictionary().Element(info.SubPropertyOf().VocabularyElement()); err == nil &&
			propertyMatchesConstraint(idx, super, expected, visited) {
			return true
		}
	}
	for _, super := range idx.subPropertyOf[ibNodeKey(node)] {
		if propertyMatchesConstraint(idx, super, expected, visited) {
			return true
		}
	}
	_ = node.ForAll(func(_ int, s, p sst.IBNode, o sst.Term) error {
		if !matched && s == node && p.Is(rdfs.SubPropertyOf) && o.TermKind() == sst.TermKindIBNode {
			matched = propertyMatchesConstraint(idx, o.(sst.IBNode), expected, visited)
		}
		return nil
	})
	return matched
}

// isKindFromGraphVisited resolves subclass and union membership while preventing cycles.
func isKindFromGraphVisited(idx *graphIndex, t, kind sst.IBNode, visited map[string]struct{}) bool {
	if ibNodeKey(t) == ibNodeKey(kind) {
		return true
	}
	if expected := kind.InVocabulary(); expected != nil && t.InVocabulary() != nil && t.IsKind(expected) {
		return true
	}
	visitKey := ibNodeKey(t) + "->" + ibNodeKey(kind)
	if _, found := visited[visitKey]; found {
		return false
	}
	visited[visitKey] = struct{}{}
	for _, member := range idx.unionOf[ibNodeKey(kind)] {
		if isKindFromGraphVisited(idx, t, member, visited) {
			return true
		}
	}
	matched := false
	_ = kind.ForAll(func(_ int, s, p sst.IBNode, o sst.Term) error {
		if kind != s || !p.Is(owl.UnionOf) || o.TermKind() != sst.TermKindTermCollection {
			return nil
		}
		o.(sst.TermCollection).ForMembers(func(_ int, member sst.Term) {
			if !matched && member.TermKind() == sst.TermKindIBNode &&
				isKindFromGraphVisited(idx, t, member.(sst.IBNode), visited) {
				matched = true
			}
		})
		return nil
	})
	if matched {
		return true
	}
	for _, super := range idx.subClassOf[ibNodeKey(t)] {
		if isKindFromGraphVisited(idx, super, kind, visited) {
			return true
		}
	}
	_ = t.ForAll(func(_ int, s, p sst.IBNode, o sst.Term) error {
		if t == s && p.Is(rdfs.SubClassOf) && o.TermKind() == sst.TermKindIBNode &&
			isKindFromGraphVisited(idx, o.(sst.IBNode), kind, visited) {
			matched = true
		}
		return nil
	})
	if matched {
		return true
	}
	return false
}
