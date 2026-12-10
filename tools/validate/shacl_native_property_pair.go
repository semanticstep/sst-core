// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"context"
	"fmt"

	"github.com/semanticstep/sst-core/sst"
)

func (s *nativeShape) hasPropertyComparisons() bool {
	return len(s.equals) != 0 || len(s.disjoint) != 0 || len(s.lessThan) != 0 || len(s.lessThanOrEquals) != 0
}

func (r *nativeValidation) checkPropertyComparisons(ctx context.Context, data sst.NamedGraph, root sst.IBNode, rule *nativeShape, focus sst.Term, values map[any]sst.Term, heads map[nativeLiteralOccurrence]*nativeLiteralCollectionTarget) error {
	for _, constraint := range []struct {
		name, component string
		predicates      []sst.Node
	}{
		{"equals", "EqualsConstraintComponent", rule.equals},
		{"disjoint", "DisjointConstraintComponent", rule.disjoint},
	} {
		for _, predicate := range constraint.predicates {
			equal := constraint.name == "equals"
			err := r.checkPropertyPair(ctx, data, root, rule, focus, predicate, constraint.name, constraint.component, equal, values, heads)
			if err != nil {
				return err
			}
		}
	}
	return r.checkPropertyOrdering(ctx, data, root, rule, focus, values, heads)
}

// Each predicate reports a symmetric difference for equals, or an intersection for disjoint.
func (r *nativeValidation) checkPropertyPair(ctx context.Context, data sst.NamedGraph, root sst.IBNode, rule *nativeShape, focus sst.Term, predicate sst.Node, parameter, component string, equal bool, values map[any]sst.Term, heads map[nativeLiteralOccurrence]*nativeLiteralCollectionTarget) error {
	matched := make(map[any]bool)
	err := forEachNativeComparisonValue(ctx, data, focus, predicate, parameter, heads, func(key any, value sst.Term) error {
		_, present := values[key]
		if equal && present {
			matched[key] = true
		}
		// Equality reports unmatched values. Disjointness reports shared values.
		if present != equal {
			return r.addResult(ctx, root, rule, focus, component, value)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if equal {
		for key, value := range values {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !matched[key] {
				if err := r.addResult(ctx, root, rule, focus, component, value); err != nil {
					return err
				}
			}
		}
	}
	return ctx.Err()
}

func forEachNativeComparisonValue(ctx context.Context, data sst.NamedGraph, focus sst.Term, predicate sst.Node, parameter string, heads map[nativeLiteralOccurrence]*nativeLiteralCollectionTarget, visit func(any, sst.Term) error) error {
	if nativeListPredicate(predicate) && (focus.TermKind() == sst.TermKindTermCollection || focus.TermKind() == sst.TermKindLiteralCollection) {
		return fmt.Errorf("%w: sh:%s with rdf:first/rest on a compact Collection requires RDF list projection", ErrUnsupportedSHACL, parameter)
	}
	seen := make(map[any]bool)
	comparison := nativePath{node: predicate}
	return comparison.forEachPredicate(ctx, data, focus, false, func(subject, predicate sst.Node, object sst.Term) (bool, error) {
		value, err := nativeCollectionHead(subject, predicate, object, heads)
		if err != nil {
			return false, err
		}
		key, err := nativeValueKey(value)
		if err != nil {
			return false, err
		}
		if seen[key] {
			return true, nil
		}
		seen[key] = true
		return true, visit(key, value)
	})
}

// Check every pair independently. Several right values can violate the same left value.
func (r *nativeValidation) checkPropertyOrdering(ctx context.Context, data sst.NamedGraph, root sst.IBNode, rule *nativeShape, focus sst.Term, values map[any]sst.Term, heads map[nativeLiteralOccurrence]*nativeLiteralCollectionTarget) error {
	if (len(rule.lessThan) == 0 && len(rule.lessThanOrEquals) == 0) || len(values) == 0 {
		return ctx.Err()
	}
	type orderedTerm struct {
		term  sst.Term
		value nativeOrderedValue
	}
	left := make([]orderedTerm, 0, len(values))
	for _, value := range values {
		if err := ctx.Err(); err != nil {
			return err
		}
		ordered, err := nativeOrderedTerm(value)
		if err != nil {
			return err
		}
		left = append(left, orderedTerm{value: ordered, term: value})
	}
	for _, constraint := range []struct {
		name, component string
		predicates      []sst.Node
		inclusive       bool
	}{
		{"lessThan", "LessThanConstraintComponent", rule.lessThan, false},
		{"lessThanOrEquals", "LessThanOrEqualsConstraintComponent", rule.lessThanOrEquals, true},
	} {
		for _, predicate := range constraint.predicates {
			err := forEachNativeComparisonValue(ctx, data, focus, predicate, constraint.name, heads, func(_ any, right sst.Term) error {
				orderedRight, err := nativeOrderedTerm(right)
				if err != nil {
					return err
				}
				for _, item := range left {
					if err := ctx.Err(); err != nil {
						return err
					}
					order, comparable := nativeCompareOrdered(item.value, orderedRight)
					if !comparable || order > 0 || (order == 0 && !constraint.inclusive) {
						if err := r.addResult(ctx, root, rule, focus, constraint.component, item.term); err != nil {
							return err
						}
					}
				}
				return nil
			})
			if err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}
