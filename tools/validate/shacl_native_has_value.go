// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"context"

	"github.com/semanticstep/sst-core/sst"
)

func (s *nativeShape) parseRequiredValues(ctx context.Context, heads map[nativeLiteralOccurrence]*nativeLiteralCollectionTarget) error {
	required := s.attributes["hasValue"]
	if len(required) == 0 {
		return nil
	}
	s.requiredValues = make(map[any]struct{}, len(required))
	for _, value := range required {
		if err := ctx.Err(); err != nil {
			return err
		}
		term, err := nativeCollectionHead(s.node, sst.IRI(nativeSH+"hasValue"), value, heads)
		if err != nil {
			return err
		}
		key, err := nativeValueKey(term)
		if err != nil {
			return err
		}
		s.requiredValues[key] = struct{}{}
	}
	return nil
}

func (r *nativeValidation) reportMissingValues(ctx context.Context, root sst.IBNode, rule *nativeShape, focus sst.Term, remaining int) error {
	for range remaining {
		// A missing value is not a value node and does not appear as sh:value.
		if err := r.addResult(ctx, root, rule, focus, "HasValueConstraintComponent", nil); err != nil {
			return err
		}
	}
	return ctx.Err()
}
