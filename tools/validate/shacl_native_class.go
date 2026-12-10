// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"context"
	"fmt"

	"github.com/semanticstep/sst-core/sst"
)

// Follow only rdfs:subClassOf in this graph. Reverse traversal finds subclasses
// for target selection; forward traversal finds superclasses for type checks.
// A visited set handles cycles and diamonds without recursion or graph copies.
func nativeWalkClasses(ctx context.Context, graph sst.NamedGraph, start sst.Node, reverse bool, visit func(sst.Node) (bool, error)) error {
	pending := []sst.Node{start}
	seen := make(map[nativeTermKey]bool)
	for len(pending) != 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		node := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		key, err := nativeCountKey(node)
		if err != nil {
			return err
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		more, err := visit(node)
		if err != nil {
			return err
		}
		if !more {
			return ctx.Err()
		}
		var subject sst.Node = node
		var object sst.Term
		if reverse {
			subject, object = nil, node
		}
		err = graph.ForEachTriple(ctx, subject, sst.IRI(nativeSubclassOf), object, func(s, _ sst.Node, o sst.Term) (bool, error) {
			if reverse {
				pending = append(pending, s)
			} else if parent, ok := o.(sst.Node); ok {
				pending = append(pending, parent)
			}
			return true, nil
		})
		if err != nil {
			return err
		}
	}
	return ctx.Err()
}

// SHACL instance membership is rdf:type/rdfs:subClassOf*, not SST's main type
// or OWL inference. Literals and compact LiteralCollection heads have no types.
func nativeInstanceOf(ctx context.Context, graph sst.NamedGraph, value sst.Term, class sst.Node) (bool, error) {
	node, ok := value.(sst.Node)
	if !ok {
		return false, ctx.Err()
	}
	want, err := nativeCountKey(class)
	if err != nil {
		return false, err
	}
	found := false
	err = graph.ForEachTriple(ctx, node, sst.IRI(nativeRDFType), nil, func(_, _ sst.Node, object sst.Term) (bool, error) {
		typeNode, ok := object.(sst.Node)
		if !ok {
			return true, nil
		}
		err := nativeWalkClasses(ctx, graph, typeNode, false, func(parent sst.Node) (bool, error) {
			key, err := nativeCountKey(parent)
			found = key == want
			return !found, err
		})
		return !found, err
	})
	return found, err
}

// Shape classification uses only the Shapes graph; data class membership below
// uses only the data graph. Referencing a PropertyShape does not imply rdf:type.
func (s *nativeShape) readShapeTypes(ctx context.Context, shapes sst.NamedGraph) error {
	for _, kind := range []struct {
		iri  string
		flag *bool
	}{
		{nativeSH + "NodeShape", &s.isNode},
		{nativeSH + "PropertyShape", &s.isProperty},
	} {
		matches, err := nativeInstanceOf(ctx, shapes, s.node, sst.IRI(kind.iri))
		if err != nil {
			return err
		}
		*kind.flag = matches
	}
	component, err := nativeInstanceOf(ctx, shapes, s.node, sst.IRI(nativeSH+"ConstraintComponent"))
	if err != nil {
		return err
	}
	if component {
		return fmt.Errorf("%w: custom constraint components", ErrUnsupportedSHACL)
	}
	if s.isNode || s.isProperty {
		isClass, err := nativeInstanceOf(ctx, shapes, s.node, sst.IRI(nativeRDFSClass))
		if err != nil {
			return err
		}
		if isClass {
			node, ok := nativeIsIRI(s.node)
			if !ok {
				return s.invalid("an implicit class target requires an IRI Shape")
			}
			s.targetClasses = append(s.targetClasses, node)
		}
	}
	return nil
}

// Multiple sh:class values are independent constraints and all must hold.
func (r *nativeValidation) checkClass(ctx context.Context, data sst.NamedGraph, root sst.IBNode, rule *nativeShape, focus, value sst.Term) error {
	for _, class := range rule.classes {
		matches, err := nativeInstanceOf(ctx, data, value, class)
		if err != nil {
			return err
		}
		if !matches {
			if err := r.addResult(ctx, root, rule, focus, "ClassConstraintComponent", value); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}
