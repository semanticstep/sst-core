// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"context"

	"github.com/semanticstep/sst-core/sst"
)

func (s *nativeShape) parseIn(ctx context.Context, graph sst.NamedGraph, heads map[nativeLiteralOccurrence]*nativeLiteralCollectionTarget) error {
	values := s.attributes["in"]
	if len(values) == 0 {
		return nil
	}
	if len(values) != 1 {
		return s.invalid("sh:in must have at most one value")
	}
	// A configured empty list rejects every value, so keep it distinct from nil.
	s.allowedValues = make(map[any]struct{})
	return s.forEachListMember(ctx, graph, "in", values[0], func(subject sst.Node, member sst.Term) error {
		member, err := nativeCollectionHead(subject, sst.IRI(nativeRDFFirst), member, heads)
		if err != nil {
			return err
		}
		key, err := nativeValueKey(member)
		if err != nil {
			return err
		}
		s.allowedValues[key] = struct{}{}
		return nil
	})
}

func (r *nativeValidation) checkIn(ctx context.Context, root sst.IBNode, rule *nativeShape, focus, value sst.Term) error {
	if rule.allowedValues == nil {
		return nil
	}
	key, err := nativeValueKey(value)
	if err != nil {
		return err
	}
	if _, allowed := rule.allowedValues[key]; allowed {
		return ctx.Err()
	}
	return r.addResult(ctx, root, rule, focus, "InConstraintComponent", value)
}
