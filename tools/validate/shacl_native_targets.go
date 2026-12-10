// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"context"

	"github.com/semanticstep/sst-core/sst"
)

// These predicates need the RDF list view, not SST's compact member layout.
func nativeListPredicate(node sst.Node) bool {
	iri := node.IRI().String()
	return iri == nativeRDFFirst || iri == nativeRDFRest
}

// A LiteralCollection has a distinct RDF head per Triple occurrence, even when
// an application reuses the same storage handle. The view reads the original
// members without copying them; Origins retains the original storage handle.
type nativeLiteralCollectionTarget struct {
	sst.LiteralCollection
	reportNode sst.IBNode
	subject    sst.Node // Originating Triple, needed for inverse paths to this occurrence.
	predicate  sst.Node
}

type nativeLiteralOccurrence struct {
	subject    nativeTermKey
	predicate  string
	collection sst.LiteralCollection
}

// Both target selection and property checks must use the same occurrence view.
func nativeCollectionHead(subject, predicate sst.Node, object sst.Term, heads map[nativeLiteralOccurrence]*nativeLiteralCollectionTarget) (sst.Term, error) {
	if _, ok := object.(*nativeLiteralCollectionTarget); ok {
		return object, nil
	}
	collection, ok := object.(sst.LiteralCollection)
	if !ok {
		return object, nil
	}
	key, err := nativeCountKey(subject)
	if err != nil {
		return nil, err
	}
	occurrence := nativeLiteralOccurrence{key, predicate.IRI().String(), collection}
	head := heads[occurrence]
	if head == nil {
		head = &nativeLiteralCollectionTarget{LiteralCollection: collection, subject: subject, predicate: predicate}
		heads[occurrence] = head
	}
	return head, nil
}

// Union all supported targets by RDF identity within one data NamedGraph.
// Keep the head map for the entire validation so different Shapes report the
// same LiteralCollection occurrence with the same Blank Node identity.
func (s *nativeShape) selectTargets(ctx context.Context, data sst.NamedGraph, heads map[nativeLiteralOccurrence]*nativeLiteralCollectionTarget) ([]sst.Term, error) {
	if len(s.targetClasses) == 0 && len(s.targetSubjects) == 0 && len(s.targetObjects) == 0 {
		return s.targets, ctx.Err()
	}
	var targets []sst.Term
	seen := make(map[any]bool)
	add := func(term sst.Term) error {
		var key any
		if head, ok := term.(*nativeLiteralCollectionTarget); ok {
			key = head
		} else {
			var err error
			key, err = nativeCountKey(term)
			if err != nil {
				return err
			}
		}
		if !seen[key] {
			seen[key] = true
			targets = append(targets, term)
		}
		return nil
	}
	for _, target := range s.targets {
		if err := add(target); err != nil {
			return nil, err
		}
	}
	for _, class := range s.targetClasses {
		err := nativeWalkClasses(ctx, data, class, true, func(subclass sst.Node) (bool, error) {
			err := data.ForEachTriple(ctx, nil, sst.IRI(nativeRDFType), subclass, func(subject, _ sst.Node, _ sst.Term) (bool, error) {
				return true, add(subject)
			})
			return true, err
		})
		if err != nil {
			return nil, err
		}
	}
	for _, selector := range []struct {
		predicates []sst.Node
		objects    bool
	}{
		{s.targetSubjects, false},
		{s.targetObjects, true},
	} {
		// RDF already forbids duplicate parameter Triples; retain this guard for
		// repeated callbacks without assigning another head to the same occurrence.
		predicates := make(map[string]bool)
		for _, predicate := range selector.predicates {
			if predicates[predicate.IRI().String()] {
				continue
			}
			predicates[predicate.IRI().String()] = true
			err := data.ForEachTriple(ctx, nil, predicate, nil, func(subject, predicate sst.Node, object sst.Term) (bool, error) {
				if !selector.objects {
					return true, add(subject)
				}
				value, err := nativeCollectionHead(subject, predicate, object, heads)
				if err != nil {
					return false, err
				}
				return true, add(value)
			})
			if err != nil {
				return nil, err
			}
		}
	}
	return targets, ctx.Err()
}
