// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"context"

	"github.com/semanticstep/sst-core/sst"
)

// Walk a Shapes list without projecting compact data Collections as RDF paths.
func (s *nativeShape) forEachListMember(ctx context.Context, graph sst.NamedGraph, parameter string, head sst.Term, visit func(sst.Node, sst.Term) error) error {
	visitMember := func(subject sst.Node, member sst.Term) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return visit(subject, member)
	}
	// Walk explicit cells iteratively. Turtle lists may also be compacted,
	// including a compact tail reached from an explicit cell.
	current := head
	seen := make(map[sst.IBNode]bool)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		switch current.TermKind() {
		case sst.TermKindLiteralCollection:
			list := current.(sst.LiteralCollection)
			for i, count := 0, list.MemberCount(); i < count; i++ {
				if err := visitMember(nil, list.Member(i)); err != nil {
					return err
				}
			}
			return ctx.Err()
		case sst.TermKindTermCollection:
			list := current.(sst.TermCollection)
			for i, count := 0, list.MemberCount(); i < count; i++ {
				if err := visitMember(list, list.Member(i)); err != nil {
					return err
				}
			}
			return ctx.Err()
		}

		node, ok := current.(sst.IBNode)
		if !ok {
			return s.invalid("sh:" + parameter + " requires an RDF list")
		}
		if seen[node] {
			return s.invalid("sh:" + parameter + " list contains a cycle")
		}
		seen[node] = true
		var first, rest sst.Term
		err := graph.ForEachTriple(ctx, node, nil, nil, func(_, predicate sst.Node, value sst.Term) (bool, error) {
			var slot *sst.Term
			switch predicate.IRI().String() {
			case nativeRDFFirst:
				slot = &first
			case nativeRDFRest:
				slot = &rest
			default:
				return true, nil
			}
			if *slot != nil {
				return false, s.invalid("sh:" + parameter + " list cell must have exactly one rdf:first and rdf:rest")
			}
			*slot = value
			return true, nil
		})
		if err != nil {
			return err
		}
		if node.IsIRINode() && node.IRI().String() == nativeRDFNil {
			if first != nil || rest != nil {
				return s.invalid("sh:" + parameter + " list terminator rdf:nil cannot have rdf:first or rdf:rest")
			}
			return ctx.Err()
		}
		if first == nil || rest == nil {
			return s.invalid("sh:" + parameter + " list cell must have exactly one rdf:first and rdf:rest")
		}
		if err := visitMember(node, first); err != nil {
			return err
		}
		current = rest
	}
}
