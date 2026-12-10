// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"context"
	"fmt"

	"github.com/semanticstep/sst-core/sst"
)

const (
	nativeRDFFirst = "http://www.w3.org/1999/02/22-rdf-syntax-ns#first"
	nativeRDFRest  = "http://www.w3.org/1999/02/22-rdf-syntax-ns#rest"
	nativeRDFNil   = "http://www.w3.org/1999/02/22-rdf-syntax-ns#nil"
)

// Paths are parsed per validation. Shared subpaths retain their identity;
// reportNode caches the report's definition without modifying the Shapes graph.
type nativePath struct {
	node        sst.Node
	inverse     *nativePath
	sequence    []*nativePath // Ordered members of a sequence path.
	alternative *nativePath   // Parameter list; its members are evaluated as alternatives.
	zeroOrOne   *nativePath   // Identity route unioned with one evaluation of this path.
	zeroOrMore  *nativePath   // Reflexive transitive closure of this path.
	oneOrMore   *nativePath   // At least one operand evaluation; cycles may reach the start.
	reportNode  sst.IBNode
}

func (p *nativePath) isPredicate() bool {
	return p.inverse == nil && p.alternative == nil && p.zeroOrOne == nil && p.zeroOrMore == nil && p.oneOrMore == nil && len(p.sequence) == 0
}

// Parse paths with an explicit DFS stack: active nodes detect cycles, while
// completed nodes can be reused by several sequence members or inverse paths.
func parseNativePath(ctx context.Context, graph sst.NamedGraph, value sst.Term) (*nativePath, error) {
	type frame struct {
		value sst.Term
		out   **nativePath
		leave bool
		key   nativeTermKey
		list  bool // alternativePath requires a list, rather than any path expression.
	}
	var root *nativePath
	stack := []frame{{value: value, out: &root}}
	parsed := make(map[nativeTermKey]*nativePath)
	active := make(map[nativeTermKey]bool)
	for len(stack) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		item := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if item.leave {
			delete(active, item.key)
			continue
		}
		if item.list {
			collection, ok := item.value.(sst.TermCollection)
			if !ok || !collection.IsTermCollection() {
				if node, ok := item.value.(sst.IBNode); ok && node.IsBlankNode() {
					rawList := false
					err := graph.ForEachTriple(ctx, node, nil, nil, func(_, predicate sst.Node, _ sst.Term) (bool, error) {
						rawList = rawList || nativeListPredicate(predicate)
						return true, nil
					})
					if err != nil {
						return nil, err
					}
					if rawList {
						return nil, fmt.Errorf("%w: explicit RDF path lists require additional support", ErrUnsupportedSHACL)
					}
				}
				return nil, fmt.Errorf("%w: sh:alternativePath requires a list of at least two paths", ErrInvalidSHACLShape)
			}
		}
		if node, ok := nativeIsIRI(item.value); ok {
			*item.out = &nativePath{node: node}
			continue
		}
		node, ok := item.value.(sst.Node)
		if !ok {
			return nil, fmt.Errorf("%w: a path requires an IRI or a well-formed path Blank Node", ErrInvalidSHACLShape)
		}
		key, err := nativeCountKey(node)
		if err != nil {
			return nil, err
		}
		if active[key] {
			return nil, fmt.Errorf("%w: cyclic property path", ErrInvalidSHACLShape)
		}
		if previous := parsed[key]; previous != nil {
			*item.out = previous
			continue
		}
		path := &nativePath{node: node}
		*item.out, parsed[key], active[key] = path, path, true
		stack = append(stack, frame{leave: true, key: key})
		if collection, ok := node.(sst.TermCollection); ok && node.IsTermCollection() {
			var members []sst.Term
			collection.ForMembers(func(_ int, member sst.Term) {
				if ctx.Err() == nil {
					members = append(members, member)
				}
			})
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if len(members) < 2 {
				return nil, fmt.Errorf("%w: a sequence path requires at least two members", ErrInvalidSHACLShape)
			}
			path.sequence = make([]*nativePath, len(members))
			for i := len(members) - 1; i >= 0; i-- {
				stack = append(stack, frame{value: members[i], out: &path.sequence[i]})
			}
			continue
		}
		var operand sst.Term
		triples, operators := 0, 0
		operator := ""
		otherPath := false
		err = graph.ForEachTriple(ctx, node, nil, nil, func(_, predicate sst.Node, object sst.Term) (bool, error) {
			triples++
			switch predicate.IRI().String() {
			case nativeSH + "inversePath", nativeSH + "alternativePath", nativeSH + "zeroOrOnePath", nativeSH + "zeroOrMorePath", nativeSH + "oneOrMorePath":
				operand, operators = object, operators+1
				operator = predicate.IRI().String()
			case nativeRDFFirst, nativeRDFRest:
				otherPath = true
			}
			return true, nil
		})
		if err != nil {
			return nil, err
		}
		if operators == 0 && otherPath {
			return nil, fmt.Errorf("%w: this path operator or explicit RDF list needs additional support", ErrUnsupportedSHACL)
		}
		if triples != 1 || operators != 1 {
			return nil, fmt.Errorf("%w: an operator path requires exactly one Triple with a supported SHACL path operator", ErrInvalidSHACLShape)
		}
		switch operator {
		case nativeSH + "alternativePath":
			stack = append(stack, frame{value: operand, out: &path.alternative, list: true})
		case nativeSH + "zeroOrOnePath":
			stack = append(stack, frame{value: operand, out: &path.zeroOrOne})
		case nativeSH + "zeroOrMorePath":
			stack = append(stack, frame{value: operand, out: &path.zeroOrMore})
		case nativeSH + "oneOrMorePath":
			stack = append(stack, frame{value: operand, out: &path.oneOrMore})
		default:
			stack = append(stack, frame{value: operand, out: &path.inverse})
		}
	}
	// Compound paths involving first/rest require an RDF list view of the data.
	// Inspect shared definitions once; their compact member encoding is not that view.
	if !root.isPredicate() {
		pending, seen := []*nativePath{root}, make(map[*nativePath]bool)
		for len(pending) > 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			path := pending[len(pending)-1]
			pending = pending[:len(pending)-1]
			if seen[path] {
				continue
			}
			seen[path] = true
			if path.isPredicate() && nativeListPredicate(path.node) {
				return nil, fmt.Errorf("%w: compound rdf:first/rest paths require RDF list projection", ErrUnsupportedSHACL)
			}
			pending = append(pending, path.sequence...)
			if path.inverse != nil {
				pending = append(pending, path.inverse)
			}
			if path.alternative != nil {
				pending = append(pending, path.alternative)
			}
			if path.zeroOrOne != nil {
				pending = append(pending, path.zeroOrOne)
			}
			if path.zeroOrMore != nil {
				pending = append(pending, path.zeroOrMore)
			}
			if path.oneOrMore != nil {
				pending = append(pending, path.oneOrMore)
			}
		}
	}
	return root, nil
}

// Collection occurrence views are RDF heads; equal member values do not merge
// distinct heads, while repeated routes to the same head must deduplicate.
func nativeValueKey(value sst.Term) (any, error) {
	if head, ok := value.(*nativeLiteralCollectionTarget); ok {
		return head, nil
	}
	return nativeCountKey(value)
}

// Union values at an intermediate step or across alternative branches.
type nativePathValues struct {
	terms []sst.Term
	seen  map[any]bool
}

func (v *nativePathValues) add(term sst.Term) error {
	key, err := nativeValueKey(term)
	if err != nil {
		return err
	}
	if v.seen == nil {
		v.seen = make(map[any]bool)
	}
	if !v.seen[key] {
		v.seen[key] = true
		v.terms = append(v.terms, term)
	}
	return nil
}

// Frames retain the next operations and reached Terms. Alternative branches
// share an output set before a following step; terminal branches stream results.
func (p *nativePath) forEachValue(ctx context.Context, data sst.NamedGraph, focus sst.Term,
	heads map[nativeLiteralOccurrence]*nativeLiteralCollectionTarget,
	visit func(sst.Node, sst.Node, sst.Term) (bool, error),
) error {
	type operation struct {
		path    *nativePath
		reverse bool
	}
	// Each active closure expands a reached Term once. Its pending frontier and
	// RDF identity set are local to this operation, direction and validation.
	type repetition struct {
		operand   operation
		pending   []sst.Term
		seen      map[any]bool
		scheduled map[any]bool // One-or-more seeds need expansion before they count as results.
		emit      func(sst.Node, sst.Node, sst.Term) (bool, error)
	}
	type frame struct {
		pending   []operation
		frontier  []sst.Term
		input     *nativePathValues // Branch union to consume when this frame resumes.
		output    *nativePathValues // Nil streams directly to the constraint checker.
		normalize bool              // Preserve Collection occurrences for compound paths.
		visit     func(sst.Node, sst.Node, sst.Term) (bool, error)
		repeat    *repetition
	}
	frames := []*frame{{pending: []operation{{path: p}}, frontier: []sst.Term{focus}}}
	for len(frames) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		current := frames[len(frames)-1]
		if state := current.repeat; state != nil {
			if len(state.pending) == 0 {
				frames[len(frames)-1] = nil
				frames = frames[:len(frames)-1]
			} else {
				last := len(state.pending) - 1
				start := state.pending[last]
				state.pending[last] = nil
				state.pending = state.pending[:last]
				frames = append(frames, &frame{
					pending: []operation{state.operand}, frontier: []sst.Term{start},
					normalize: true, visit: state.emit,
				})
			}
			continue
		}
		if current.input != nil {
			current.frontier, current.input = current.input.terms, nil
		}
		if len(current.pending) == 0 || len(current.frontier) == 0 {
			frames[len(frames)-1] = nil
			frames = frames[:len(frames)-1]
			continue
		}
		sink := current.visit
		if sink == nil {
			sink = visit
		}
		op := current.pending[len(current.pending)-1]
		current.pending = current.pending[:len(current.pending)-1]
		if op.path.inverse != nil {
			current.pending = append(current.pending, operation{op.path.inverse, !op.reverse})
			continue
		}
		if op.path.zeroOrMore != nil || op.path.oneOrMore != nil {
			output := current.output
			if len(current.pending) != 0 {
				output = new(nativePathValues)
				current.input, current.normalize = output, true
			} else {
				frames[len(frames)-1] = nil
				frames = frames[:len(frames)-1]
			}
			operand := op.path.zeroOrMore
			if operand == nil {
				operand = op.path.oneOrMore
			}
			state := &repetition{operand: operation{operand, op.reverse}, seen: make(map[any]bool)}
			if op.path.oneOrMore != nil {
				state.scheduled = make(map[any]bool)
			}
			state.emit = func(subject, predicate sst.Node, value sst.Term) (bool, error) {
				if err := ctx.Err(); err != nil {
					return false, err
				}
				key, err := nativeValueKey(value)
				if err != nil {
					return false, err
				}
				if state.seen[key] {
					return true, nil
				}
				state.seen[key] = true
				if state.scheduled == nil || !state.scheduled[key] {
					if state.scheduled != nil {
						state.scheduled[key] = true
					}
					state.pending = append(state.pending, value)
				}
				if output != nil {
					return true, output.add(value)
				}
				// Stream findings before expanding the next Term, so a count-only
				// check can stop within a high-degree node's outgoing Triples.
				return sink(subject, predicate, value)
			}
			for _, start := range current.frontier {
				if state.scheduled != nil {
					if err := ctx.Err(); err != nil {
						return err
					}
					key, err := nativeValueKey(start)
					if err != nil {
						return err
					}
					if !state.scheduled[key] {
						state.scheduled[key] = true
						state.pending = append(state.pending, start)
					}
					continue // A seed is a result only if an operand reaches it.
				}
				more, err := state.emit(nil, nil, start)
				if err != nil {
					return err
				}
				if !more {
					return ctx.Err()
				}
			}
			frames = append(frames, &frame{repeat: state})
			continue
		}
		if op.path.zeroOrOne != nil {
			output := current.output
			if len(current.pending) != 0 {
				// Merge both routes before the next step, so a self-link or
				// converging routes do not repeat downstream queries.
				output = new(nativePathValues)
				current.input, current.normalize = output, true
			} else {
				frames[len(frames)-1] = nil
				frames = frames[:len(frames)-1]
			}
			for _, start := range current.frontier {
				if err := ctx.Err(); err != nil {
					return err
				}
				if output != nil {
					if err := output.add(start); err != nil {
						return err
					}
				} else {
					// The zero-length route has no originating Triple. Collection
					// occurrences are already normalized by the preceding step.
					more, err := sink(nil, nil, start)
					if err != nil {
						return err
					}
					if !more {
						return ctx.Err()
					}
				}
			}
			frames = append(frames, &frame{
				pending: []operation{{op.path.zeroOrOne, op.reverse}}, frontier: current.frontier,
				output: output, normalize: true, visit: sink,
			})
			continue
		}
		if op.path.alternative != nil {
			output := current.output
			if len(current.pending) != 0 {
				output = new(nativePathValues)
				current.input, current.normalize = output, true
			} else {
				frames[len(frames)-1] = nil
				frames = frames[:len(frames)-1]
			}
			// Repeated shared subpaths need one traversal, while their original
			// list entries remain intact for the report's path definition.
			var choices []*nativePath
			seen := make(map[any]bool)
			for _, choice := range op.path.alternative.sequence {
				var key any = choice
				if choice.isPredicate() {
					key = choice.node.IRI().String()
				}
				if !seen[key] {
					seen[key] = true
					choices = append(choices, choice)
				}
			}
			for i := len(choices) - 1; i >= 0; i-- {
				frames = append(frames, &frame{
					pending: []operation{{choices[i], op.reverse}}, frontier: current.frontier,
					output: output, normalize: true, visit: sink,
				})
			}
			continue
		}
		if len(op.path.sequence) > 0 {
			current.normalize = true
			for i := 0; i < len(op.path.sequence); i++ {
				index := len(op.path.sequence) - 1 - i
				if op.reverse {
					index = i // Inverse of (a b) evaluates inverse(b), then inverse(a).
				}
				current.pending = append(current.pending, operation{op.path.sequence[index], op.reverse})
			}
			continue
		}
		if !current.normalize && len(current.pending) == 0 {
			// Keep the allocation-light predicate/inverse-predicate query path.
			return op.path.forEachPredicate(ctx, data, focus, op.reverse, sink)
		}
		var next nativePathValues
		stopped := false
		for _, start := range current.frontier {
			err := op.path.forEachPredicate(ctx, data, start, op.reverse, func(subject, predicate sst.Node, object sst.Term) (bool, error) {
				object, err := nativeCollectionHead(subject, predicate, object, heads)
				if err != nil {
					return false, err
				}
				if len(current.pending) != 0 {
					return true, next.add(object)
				}
				if current.output != nil {
					return true, current.output.add(object)
				}
				more, err := sink(subject, predicate, object)
				stopped = !more
				return more, err
			})
			if err != nil {
				return err
			}
			if stopped {
				return ctx.Err()
			}
		}
		current.frontier = next.terms
	}
	return ctx.Err()
}

// Use existing SST indexes; a LiteralCollection head has one exact owner Triple.
func (p *nativePath) forEachPredicate(ctx context.Context, data sst.NamedGraph, focus sst.Term, reverse bool,
	visit func(sst.Node, sst.Node, sst.Term) (bool, error),
) error {
	if reverse {
		if head, ok := focus.(*nativeLiteralCollectionTarget); ok {
			if p.node.IRI() == head.predicate.IRI() {
				if _, err := visit(head.subject, head.predicate, head.subject); err != nil {
					return err
				}
			}
			return ctx.Err()
		}
		return data.ForEachTriple(ctx, nil, p.node, focus, func(subject, predicate sst.Node, _ sst.Term) (bool, error) {
			return visit(subject, predicate, subject)
		})
	}
	if subject, ok := focus.(sst.Node); ok {
		return data.ForEachTriple(ctx, subject, p.node, nil, visit)
	}
	return ctx.Err()
}

// Copy path syntax in child-before-parent order, using ordinary RDF list cells
// for sequences. Origins retains the original path heads from the Shapes graph.
func (r *NativeSHACLResult) reportPath(ctx context.Context, path *nativePath) (sst.Term, error) {
	type frame struct {
		path  *nativePath
		leave bool
	}
	term := func(p *nativePath) sst.Term {
		if p.isPredicate() {
			return p.node.IRI()
		}
		return p.reportNode
	}
	stack := []frame{{path: path}}
	for len(stack) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		item := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		p := item.path
		if p.isPredicate() || p.reportNode != nil {
			continue
		}
		if !item.leave {
			stack = append(stack, frame{p, true})
			if p.inverse != nil {
				stack = append(stack, frame{path: p.inverse})
			}
			if p.alternative != nil {
				stack = append(stack, frame{path: p.alternative})
			}
			if p.zeroOrOne != nil {
				stack = append(stack, frame{path: p.zeroOrOne})
			}
			if p.zeroOrMore != nil {
				stack = append(stack, frame{path: p.zeroOrMore})
			}
			if p.oneOrMore != nil {
				stack = append(stack, frame{path: p.oneOrMore})
			}
			for i := len(p.sequence) - 1; i >= 0; i-- {
				stack = append(stack, frame{path: p.sequence[i]})
			}
			continue
		}
		p.reportNode = r.reportTerm(p.node).(sst.IBNode)
		if p.inverse != nil || p.alternative != nil || p.zeroOrOne != nil || p.zeroOrMore != nil || p.oneOrMore != nil {
			predicate, child := sst.IRI(nativeSH+"inversePath"), p.inverse
			if p.alternative != nil {
				predicate, child = sst.IRI(nativeSH+"alternativePath"), p.alternative
			}
			if p.zeroOrOne != nil {
				predicate, child = sst.IRI(nativeSH+"zeroOrOnePath"), p.zeroOrOne
			}
			if p.zeroOrMore != nil {
				predicate, child = sst.IRI(nativeSH+"zeroOrMorePath"), p.zeroOrMore
			}
			if p.oneOrMore != nil {
				predicate, child = sst.IRI(nativeSH+"oneOrMorePath"), p.oneOrMore
			}
			target := term(child)
			if !p.reportNode.CheckTriple(predicate, target) {
				p.reportNode.AddStatement(predicate, target)
			}
			continue
		}
		if len(p.reportNode.GetObjects(sst.IRI(nativeRDFFirst))) != 0 {
			continue // Another Shape has already copied this shared input path.
		}
		cell := p.reportNode
		for i, member := range p.sequence {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			cell.AddStatement(sst.IRI(nativeRDFFirst), term(member))
			var tail sst.Node = sst.IRI(nativeRDFNil)
			if i+1 < len(p.sequence) {
				tail = r.Report.CreateBlankNode()
			}
			cell.AddStatement(sst.IRI(nativeRDFRest), tail)
			if next, ok := tail.(sst.IBNode); ok {
				cell = next
			}
		}
	}
	return term(path), ctx.Err()
}
