// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"context"
	"fmt"

	"github.com/semanticstep/sst-core/sst"
)

func (s *nativeShape) parseClosed(ctx context.Context, graph sst.NamedGraph) error {
	for _, name := range []string{"closed", "ignoredProperties"} {
		if len(s.attributes[name]) > 1 {
			return s.invalid("sh:" + name + " must have at most one value")
		}
	}
	if values := s.attributes["closed"]; len(values) == 1 {
		value, ok := values[0].(sst.Boolean)
		if !ok {
			return s.invalid("sh:closed requires an xsd:boolean")
		}
		s.closed = bool(value)
	}
	values := s.attributes["ignoredProperties"]
	if s.closed || len(values) != 0 {
		s.allowedProperties = make(map[string]bool)
	}
	if len(values) == 0 {
		return ctx.Err()
	}
	if node, ok := nativeIsIRI(values[0]); ok && node.IRI().String() == nativeRDFNil {
		return ctx.Err() // The empty RDF list is valid, with no extra predicates.
	}
	if list, ok := values[0].(sst.TermCollection); ok && list.IsTermCollection() {
		for i := 0; i < list.MemberCount(); i++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			predicate, ok := nativeIsIRI(list.Member(i))
			if !ok {
				return s.invalid("sh:ignoredProperties list members must be IRIs")
			}
			s.allowedProperties[predicate.IRI().String()] = true
		}
		return ctx.Err()
	}
	// Do not silently read an unprojected explicit list as an empty allowlist.
	if node, ok := values[0].(sst.IBNode); ok && node.IsBlankNode() {
		rawList := false
		err := graph.ForEachTriple(ctx, node, nil, nil, func(_, predicate sst.Node, _ sst.Term) (bool, error) {
			rawList = rawList || nativeListPredicate(predicate)
			return true, nil
		})
		if err != nil {
			return err
		}
		if rawList {
			return fmt.Errorf("%w: explicit sh:ignoredProperties RDF lists require additional support", ErrUnsupportedSHACL)
		}
	}
	return s.invalid("sh:ignoredProperties requires an RDF list of IRIs")
}

// Only this Shape's direct predicate paths and ignoredProperties are allowed.
// There is no implicit rdf:type exemption or inheritance from other Shapes.
func (r *nativeValidation) checkClosed(ctx context.Context, data sst.NamedGraph, root sst.IBNode, rule *nativeShape, focus, value sst.Term, heads map[nativeLiteralOccurrence]*nativeLiteralCollectionTarget) error {
	if !rule.closed {
		return ctx.Err()
	}
	if value.TermKind() == sst.TermKindTermCollection || value.TermKind() == sst.TermKindLiteralCollection {
		return fmt.Errorf("%w: sh:closed on a compact Collection requires RDF list projection", ErrUnsupportedSHACL)
	}
	subject, ok := value.(sst.Node)
	if !ok {
		return ctx.Err() // Literals have no outgoing RDF Triples.
	}
	return data.ForEachTriple(ctx, subject, nil, nil, func(s, predicate sst.Node, object sst.Term) (bool, error) {
		if rule.allowedProperties[predicate.IRI().String()] {
			return true, nil
		}
		object, err := nativeCollectionHead(s, predicate, object, heads)
		if err != nil {
			return false, err
		}
		return true, r.addResultAtPath(ctx, root, rule, focus, "ClosedConstraintComponent", object, predicate.IRI())
	})
}
