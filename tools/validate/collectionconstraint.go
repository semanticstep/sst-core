// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"fmt"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/vocabularies/owl"
	"github.com/semanticstep/sst-core/vocabularies/rdf"
	"github.com/semanticstep/sst-core/vocabularies/rdfs"
	"github.com/semanticstep/sst-core/vocabularies/ssmeta"
)

// collectionMatchesConstraint checks a complete collection against each union
// alternative. All members must satisfy the same list alternative's ofType.
// A nil term checks only whether the constraint has a list alternative.
func collectionMatchesConstraint(term sst.Term, constraint propertyConstraint, idx *graphIndex, visited map[string]struct{}) bool {
	node := constraint.node
	if constraint.early != nil {
		var err error
		node, err = sst.StaticDictionary().Element(constraint.early.VocabularyElement())
		if err != nil {
			return false
		}
	} else if info := node.InVocabulary(); info != nil {
		if dictionaryNode, err := sst.StaticDictionary().Element(info.VocabularyElement()); err == nil {
			node = dictionaryNode
		}
	}
	key := fmt.Sprintf("%s:%p", ibNodeKey(node), term)
	if _, found := visited[key]; found {
		return false
	}
	visited[key] = struct{}{}
	defer delete(visited, key)

	var alternatives []sst.IBNode
	_ = node.ForAll(func(_ int, s, p sst.IBNode, o sst.Term) error {
		if s == node && p.Is(owl.UnionOf) && o.TermKind() == sst.TermKindTermCollection {
			o.(sst.TermCollection).ForMembers(func(_ int, member sst.Term) {
				if member.TermKind() == sst.TermKindIBNode {
					alternatives = append(alternatives, member.(sst.IBNode))
				}
			})
		}
		return nil
	})
	if len(alternatives) > 0 {
		for _, alternative := range alternatives {
			if collectionMatchesConstraint(term, propertyConstraint{node: alternative}, idx, visited) {
				return true
			}
		}
		return false
	}
	list, err := sst.StaticDictionary().Element(rdf.List.Element)
	if err != nil || !isKindFromGraph(idx, node, list) {
		return false
	}
	if term == nil {
		return true
	}
	constraints := collectionMemberConstraints(node, make(map[string]struct{}))
	valid := true
	checkMember := func(member sst.Term) {
		for _, memberConstraint := range constraints {
			if member.TermKind() == sst.TermKindTermCollection || member.TermKind() == sst.TermKindLiteralCollection {
				valid = valid && collectionMatchesConstraint(member, memberConstraint, idx, visited)
			} else {
				valid = valid && termMatchesConstraint(member, memberConstraint, idx)
			}
		}
	}
	switch term.TermKind() {
	case sst.TermKindTermCollection:
		term.(sst.TermCollection).ForMembers(func(_ int, member sst.Term) { checkMember(member) })
	case sst.TermKindLiteralCollection:
		term.(sst.LiteralCollection).ForMembers(func(_ int, member sst.Literal) { checkMember(member) })
	default:
		return false
	}
	return valid
}

// collectionMemberConstraints includes ofType declarations inherited from list superclasses.
func collectionMemberConstraints(node sst.IBNode, visited map[string]struct{}) []propertyConstraint {
	key := ibNodeKey(node)
	if _, found := visited[key]; found {
		return nil
	}
	visited[key] = struct{}{}
	var constraints []propertyConstraint
	if info := node.InVocabulary(); info != nil {
		if member := info.CollectionMember(); member != nil {
			constraints = append(constraints, propertyConstraint{early: member})
		}
	}
	_ = node.ForAll(func(_ int, s, p sst.IBNode, o sst.Term) error {
		if s != node || o.TermKind() != sst.TermKindIBNode {
			return nil
		}
		if p.Is(ssmeta.OfType) {
			constraints = append(constraints, propertyConstraint{node: o.(sst.IBNode)})
		} else if p.Is(rdfs.SubClassOf) {
			constraints = append(constraints, collectionMemberConstraints(o.(sst.IBNode), visited)...)
		}
		return nil
	})
	return constraints
}
