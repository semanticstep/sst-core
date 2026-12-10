// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"context"
	"errors"
	"reflect"
)

func (g *namedGraph) ForEachTriple(ctx context.Context, subject Node, predicate Node, object Term,
	visit func(Node, Node, Term) (bool, error),
) error {
	if err := g.assertAccess(); err != nil {
		return err
	}
	if ctx == nil || visit == nil {
		return wrapError(errors.New("ForEachTriple requires a context and callback"))
	}
	for _, value := range []Term{subject, predicate, object} {
		if err := validateTripleQueryTerm(value); err != nil {
			return err
		}
	}
	if node, ok := predicate.(IBNode); ok && node.IsBlankNode() {
		return wrapError(errors.New("Triple predicate must be an IRI"))
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if g.IsReferenced() {
		return nil
	}
	// Resolve IRI/vocabulary filters once; repeated comparisons can then use
	// existing node components rather than building full IRI strings per Triple.
	subject, predicate = g.localQueryFilter(subject), g.localQueryFilter(predicate)
	if node, ok := object.(Node); ok {
		object = g.localQueryFilter(node)
	}

	emit := func(s, p Node, o Term) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !tripleQueryNodeMatches(s, subject) || !tripleQueryNodeMatches(p, predicate) ||
			!tripleQueryTermMatches(o, object) {
			return nil
		}
		more, err := visit(s, p, o)
		if err != nil {
			return err
		}
		if !more {
			return errBreakFor
		}
		return ctx.Err()
	}
	err := g.forEachQueryTriple(ctx, subject, predicate, object, emit)
	// Only the private sentinel represents a successful early stop. Callback
	// errors, including wrapped errors, otherwise propagate unchanged.
	if err == errBreakFor { //nolint:errorlint // Deliberate identity check for the private sentinel.
		return nil
	}
	return err
}

func validateTripleQueryTerm(value Term) error {
	if value == nil {
		return nil
	}
	if v := reflect.ValueOf(value); v.Kind() == reflect.Pointer && v.IsNil() {
		return wrapError(ErrNodeDeletedOrInvalid)
	}
	if node, ok := value.(IBNode); ok && !node.IsValid() {
		return wrapError(ErrNodeDeletedOrInvalid)
	}
	return nil
}

func tripleQueryNodeMatches(stored, query Node) bool {
	if query == nil {
		return true
	}
	if node, ok := stored.(*ibNode); ok {
		// Compare IRI components before constructing full IRI strings. Scanning
		// thousands of unrelated predicates should not allocate strings per row.
		if other, ok := query.(*ibNode); ok && node.IsIRINode() && other.IsIRINode() {
			if node.ng.baseIRI != other.ng.baseIRI {
				return false
			}
			if node.flags&structTypeBitMask == stringNode && other.flags&structTypeBitMask == stringNode {
				return node.asStringIBNode().fragment == other.asStringIBNode().fragment
			}
		}
		return sameQueryNode(node, query)
	}
	if node, ok := query.(IBNode); ok && node.IsBlankNode() {
		return false
	}
	return stored.IRI() == query.IRI()
}

func tripleQueryTermMatches(stored, query Term) bool {
	if query == nil {
		return true
	}
	if node, ok := stored.(Node); ok {
		other, ok := query.(Node)
		return ok && tripleQueryNodeMatches(node, other)
	}
	return sameQueryTerm(stored, query)
}

func (g *namedGraph) forEachQueryTriple(ctx context.Context, subject, predicate Node, object Term,
	emit func(Node, Node, Term) error,
) error {
	// Metadata has no required Triplex or referenced vocabulary nodes. Emit it
	// separately, then suppress corresponding explicit Subject Triplexes below.
	var root Node = g.IRI()
	if node := g.GetIRINodeByFragment(""); node != nil {
		root = node
	}
	if err := emit(root, rdfType.IRI(), owlOntology.IRI()); err != nil {
		return err
	}
	for _, imported := range g.directImports {
		if err := emit(root, owlImports.IRI(), imported.IRI()); err != nil {
			return err
		}
	}

	stored := func(s, p *ibNode, o Term) error {
		if s.ng != g || g.isQueryMetadata(s, p, o) {
			return nil
		}
		return emit(s, p, o)
	}
	if subject != nil {
		if node := g.resolveQueryNode(subject); node != nil && node.ng == g {
			return forQueryTriplexes(ctx, node, subjectTriplexKind, predicate, object, stored)
		}
		return nil
	}
	if node, kind := g.queryTripleIndex(predicate, object); node != nil {
		return forQueryTriplexes(ctx, node, kind, predicate, object, stored)
	}
	return g.forAllIBNodes(func(node *ibNode) error {
		return forQueryTriplexes(ctx, node, subjectTriplexKind, predicate, object, stored)
	})
}

// resolveQueryNode finds existing Stage nodes without vocabulary resolution,
// which would create missing referenced graphs and nodes.
func (g *namedGraph) resolveQueryNode(value Node) *ibNode {
	if node, ok := value.(*ibNode); ok {
		if node.ng.stage == g.stage {
			return node
		}
		if node.IsBlankNode() {
			return nil
		}
	}
	iri := value.IRI()
	base, fragment := iri.Split()
	graph := g.stage.NamedGraph(IRI(base))
	if graph == nil {
		graph = g.stage.ReferencedGraph(IRI(base))
	}
	if graph != nil {
		if node := graph.GetIRINodeByFragment(fragment); node != nil && node.IRI() == iri {
			return node.(*ibNode)
		}
	}
	return nil
}

func (g *namedGraph) localQueryFilter(value Node) Node {
	if value != nil {
		if node := g.resolveQueryNode(value); node != nil {
			return node
		}
	}
	return value
}

// queryTripleIndex chooses one direction, avoiding duplicate mirrored entries.
func (g *namedGraph) queryTripleIndex(predicate Node, object Term) (*ibNode, triplexKind) {
	if value, ok := object.(Node); ok && !queryMayUsePredefinedNode(value) && g.stage.tracksObjectTriplexes() {
		if node := g.resolveQueryNode(value); node != nil && !node.isPredefinedIBNode() {
			return node, objectTriplexKind
		}
	}
	if predicate != nil && !queryMayUsePredefinedNode(predicate) && g.stage.tracksPredicateTriplexes() {
		if node := g.resolveQueryNode(predicate); node != nil && node.arePredicateTriplexesTracked() {
			return node, predicateTriplexKind
		}
	}
	return nil, subjectTriplexKind
}

// Predefined nodes do not carry reverse indexes, and can coexist with Stage
// nodes having the same IRI. Such filters must not use a partial reverse index.
func queryMayUsePredefinedNode(node Node) bool {
	if ib, ok := node.(IBNode); ok && ib.IsBlankNode() {
		return false
	}
	iri := node.IRI()
	base, _ := iri.Split()
	return base == staticXSDGraph.baseIRI || base == staticSSTGraph.baseIRI ||
		iri == rdfFirstProperty.IRI() || iri == literalTypeLangString.IRI()
}

func forQueryTriplexes(ctx context.Context, node *ibNode, kind triplexKind, predicate Node, object Term,
	emit func(*ibNode, *ibNode, Term) error,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return node.forAllTriplexes(func(_ int, tx triplex, k triplexKind) (_ triplex, err error) {
		if err = ctx.Err(); err != nil || k != kind {
			return
		}
		// Reject nonmatching predicates and object kinds before allocating public
		// Literal values. In an Object Triplex, tx.t is the subject instead.
		p := tx.p
		if k == predicateTriplexKind {
			p = node
		}
		if predicate != nil && !tripleQueryNodeMatches(p, predicate) {
			return
		}
		if object != nil && k != objectTriplexKind {
			_, wantNode := object.(Node)
			if wantNode && resourceTypeRecursive(tx.t) != resourceTypeIBNode {
				return
			}
		}
		switch k {
		case subjectTriplexKind:
			err = emit(node, tx.p, triplexToObject(tx))
		case objectTriplexKind:
			err = emit(tx.t.asIBNode(), tx.p, node)
		case predicateTriplexKind:
			err = emit(tx.p, node, triplexToObject(tx))
		}
		return
	})
}

func (g *namedGraph) isQueryMetadata(s, p *ibNode, o Term) bool {
	if s.flags&structTypeBitMask != stringNode || s.asStringIBNode().fragment != "" {
		return false
	}
	if tripleQueryNodeMatches(p, rdfType) && tripleQueryTermMatches(o, owlOntology) {
		return true
	}
	if tripleQueryNodeMatches(p, owlImports) {
		if node, ok := o.(Node); ok {
			for _, imported := range g.directImports {
				if tripleQueryNodeMatches(node, imported.IRI()) {
					return true
				}
			}
		}
	}
	return false
}
