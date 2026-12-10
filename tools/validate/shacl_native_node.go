// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"context"
	"fmt"

	"github.com/semanticstep/sst-core/sst"
)

type nativeValidation struct {
	*NativeSHACLResult
	nodeChecks map[nativeNodeCheck]nativeNodeStatus
}

type nativeNodeCheck struct {
	shape *nativeShape
	value any // RDF Term identity, including distinct Collection occurrences.
}

type nativeNodeStatus uint8

const (
	nativeNodeActive nativeNodeStatus = iota + 1
	nativeNodeConforms
	nativeNodeViolates
)

var errNativeRecursiveShape = fmt.Errorf("%w: recursive Shape evaluation for the same value", ErrUnsupportedSHACL)

func (s *nativeShape) hasShapeReferences() bool {
	return len(s.properties) != 0 || len(s.nodeShapes) != 0 || len(s.notShapes) != 0 ||
		len(s.andShapes) != 0 || len(s.orShapes) != 0 || len(s.xoneShapes) != 0
}

// The caller selects the focus. Nested checks do not use the referenced Shape's targets.
func (r *nativeValidation) checkFocus(ctx context.Context, data sst.NamedGraph, root sst.IBNode, rule *nativeShape, focus sst.Term, heads map[nativeLiteralOccurrence]*nativeLiteralCollectionTarget) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if rule.deactivated {
		return nil
	}
	if rule.hasShapeReferences() {
		identity, err := nativeValueKey(focus)
		if err != nil {
			return err
		}
		key := nativeNodeCheck{shape: rule, value: identity}
		previous := r.nodeChecks[key]
		if previous == nativeNodeActive {
			return errNativeRecursiveShape
		}
		r.nodeChecks[key] = nativeNodeActive
		defer func() {
			// A previous probe result cannot replace a direct, report-producing check.
			if previous == 0 {
				delete(r.nodeChecks, key)
			} else {
				r.nodeChecks[key] = previous
			}
		}()
	}
	if rule.path != nil || rule.hasValueConstraints() || rule.hasPropertyComparisons() || len(rule.requiredValues) != 0 {
		return r.checkShape(ctx, data, root, rule, focus, heads)
	}
	return nil
}

func (r *nativeValidation) checkReferencedShapes(ctx context.Context, data sst.NamedGraph, root sst.IBNode, rule *nativeShape, focus, value sst.Term, heads map[nativeLiteralOccurrence]*nativeLiteralCollectionTarget) error {
	for _, constraint := range []struct {
		component     string
		shapes        []*nativeShape
		rejectMatches bool
	}{
		{"NodeConstraintComponent", rule.nodeShapes, false},
		{"NotConstraintComponent", rule.notShapes, true},
	} {
		for _, nested := range constraint.shapes {
			conforms, err := r.nodeConforms(ctx, data, nested, value, heads)
			if err != nil {
				return err
			}
			if conforms == constraint.rejectMatches {
				if err := r.addResult(ctx, root, rule, focus, constraint.component, value); err != nil {
					return err
				}
			}
		}
	}
	for _, constraint := range []struct {
		component string
		groups    [][]*nativeShape
		conforms  func(matches, total int) bool
	}{
		{"AndConstraintComponent", rule.andShapes, func(matches, total int) bool { return matches == total }},
		{"OrConstraintComponent", rule.orShapes, func(matches, _ int) bool { return matches > 0 }},
		{"XoneConstraintComponent", rule.xoneShapes, func(matches, _ int) bool { return matches == 1 }},
	} {
		for _, group := range constraint.groups {
			matches := 0
			// Count list positions, including repeated references. Evaluate all
			// members so errors propagate even when the outcome is known.
			for _, nested := range group {
				conforms, err := r.nodeConforms(ctx, data, nested, value, heads)
				if err != nil {
					return err
				}
				if conforms {
					matches++
				}
			}
			if !constraint.conforms(matches, len(group)) {
				if err := r.addResult(ctx, root, rule, focus, constraint.component, value); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (r *nativeValidation) nodeConforms(ctx context.Context, data sst.NamedGraph, rule *nativeShape, value sst.Term, heads map[nativeLiteralOccurrence]*nativeLiteralCollectionTarget) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if rule.deactivated {
		return true, nil
	}
	identity, err := nativeValueKey(value)
	if err != nil {
		return false, err
	}
	key := nativeNodeCheck{shape: rule, value: identity}
	switch r.nodeChecks[key] {
	case nativeNodeActive:
		return false, errNativeRecursiveShape
	case nativeNodeConforms:
		return true, nil
	case nativeNodeViolates:
		return false, nil
	}
	// A nil report root records conformance without creating child results.
	probe := nativeValidation{NativeSHACLResult: &NativeSHACLResult{Conforms: true}, nodeChecks: r.nodeChecks}
	if err := probe.checkFocus(ctx, data, nil, rule, value, heads); err != nil {
		return false, err
	}
	if probe.Conforms {
		r.nodeChecks[key] = nativeNodeConforms
	} else {
		r.nodeChecks[key] = nativeNodeViolates
	}
	return probe.Conforms, ctx.Err()
}
