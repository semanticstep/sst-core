// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"errors"
	"fmt"
	"strings"
)

// rdfGraphBuilder resolves RDF list relationships before inserting Triples into
// a Stage. Each instance buffers one NamedGraph's parsed data; syntax-generated
// and explicit lists use the same analysis before any final Triples are inserted.
type rdfGraphBuilder struct {
	// Full parsed input for this NamedGraph, filtered for ownership before analysis.
	triples []rdfTriple
	// List cells and ordinary blank nodes needed for cycle analysis.
	nodes map[rdfTypeSubject]*rdfListNodeState
	// Duplicate first/rest statements, aligned with triples; compacted nodes are checked separately.
	skipDuplicateListTriples []bool
	// Select graph-aware TriG term conversion rather than Turtle conversion.
	isTriG bool
	// Parsed graph context; empty allows initializeGraph to infer or create the destination.
	graphIRI IRI
	// Actual destination, initialized before final insertion.
	graph NamedGraph
}

// rdfListNodeState is temporary topology and resolution state, not a Stage
// IBNode. Ordinary blank nodes also have records so dependencies through their
// properties can prevent unsafe collection construction.
type rdfListNodeState struct {
	// first holds distinct member values; rest holds distinct next-cell/nil targets.
	// Keeping all values exposes missing or ambiguous structure instead of overwriting it.
	first, rest   []rdfTypeObject
	restNeighbors []*rdfListNodeState // Undirected rest links for preserving an entire connected list.
	dependencies  []*rdfListNodeState // Directed object references, including members and metadata, for cycle detection.
	// incomingRestCount counts deduplicated incoming rest edges; more than one means a shared tail.
	// useMultiplicity classifies distinct non-rest uses as 0, 1 or 2 (at least two), not an exact count.
	incomingRestCount, useMultiplicity int
	firstUseSubject                    rdfTypeSubject   // First non-rest use's subject, recorded when useMultiplicity becomes 1.
	firstUsePredicate                  rdfTypePredicate // Paired with firstUseSubject to distinguish duplicate and shared uses.
	// hasExtraProperties means properties beyond first/rest; preserveRDFStructure requires ordinary RDF structure.
	// Compact heads with metadata require a TermCollection; tail metadata requires preservation.
	hasExtraProperties, preserveRDFStructure bool
	invalidFirstLiteral                      bool  // Recover already handled a bad first Literal; insertion must not report it again.
	visitState                               uint8 // Dependency DFS state: 0 = unseen, 1 = active, 2 = finished.
	dfsStackIndex                            int   // Active DFS stack position used to identify the cyclic segment.
	// collectionHead is the compactable component's head: self for a head, another node for a tail,
	// nil for an unassigned/preserved cell. This is not NamedGraph ownership.
	collectionHead     *rdfListNodeState
	firstLiteral       Literal // Valid first Literal converted during analysis and reused during resolution.
	resolvedCollection Term    // Lazily constructed head collection, cached to preserve shared-head identity.
}

// nodeState finds analysis state for an IRI or blank node; Literals have no node state.
func (b *rdfGraphBuilder) nodeState(term rdfTerm) *rdfListNodeState {
	subject, ok := term.(rdfTypeSubject)
	if !ok {
		return nil
	}
	return b.nodes[subject]
}

// appendRdfListObject ignores duplicate structural Triples, including typed
// literals whose cached Go values are not comparable.
func appendRdfListObject(objects *[]rdfTypeObject, object rdfTypeObject) bool {
	for _, existing := range *objects {
		same := false
		switch value := existing.(type) {
		case IRI:
			same = object == value
		case rdfTypeBlank:
			same = object == value
		case rdfTypeLiteral:
			other, ok := object.(rdfTypeLiteral)
			same = ok && value.str == other.str && value.lang == other.lang && value.DataType == other.DataType
		}
		if same {
			return false
		}
	}
	*objects = append(*objects, object)
	return true
}

// analyze collects topology and uses, checks safety, detects dependency cycles,
// then propagates preservation and assigns safe list components to their heads.
// It converts eligible Literals but creates no temporary list-cell Triplexes.
func (b *rdfGraphBuilder) analyze(readError readErrorHandler) error {
	first, rest, nilIRI := rdfFirst.IRI(), rdfRest.IRI(), rdfNil.IRI()
	b.nodes = map[rdfTypeSubject]*rdfListNodeState{}
	b.skipDuplicateListTriples = make([]bool, len(b.triples))
	ensureNodeState := func(subject rdfTypeSubject) *rdfListNodeState {
		nodeState := b.nodes[subject]
		if nodeState == nil {
			nodeState = &rdfListNodeState{}
			b.nodes[subject] = nodeState
		}
		return nodeState
	}
	for i, triple := range b.triples {
		// Include ordinary blank nodes in dependency analysis: a list can
		// depend on itself through a blank property-list member or metadata.
		if _, blank := triple.Subj.(rdfTypeBlank); blank {
			ensureNodeState(triple.Subj)
		}
		if blank, ok := triple.Obj.(rdfTypeBlank); ok {
			ensureNodeState(blank)
		}
		if triple.Pred != first && triple.Pred != rest {
			continue
		}
		nodeState := ensureNodeState(triple.Subj)
		objects := &nodeState.first
		if triple.Pred == rest {
			objects = &nodeState.rest
		}
		b.skipDuplicateListTriples[i] = !appendRdfListObject(objects, triple.Obj)
	}
	for i, triple := range b.triples {
		if b.skipDuplicateListTriples[i] {
			continue
		}
		source, target := b.nodes[triple.Subj], b.nodeState(triple.Obj)
		if source != nil && triple.Pred != first && triple.Pred != rest {
			source.hasExtraProperties = true
			// A main-class declaration can change the node's internal type;
			// retain its ordinary RDF representation rather than retagging it.
			if triple.Pred == rdfType.IRI() {
				source.preserveRDFStructure = true
			}
		}
		if target != nil {
			if source != nil {
				source.dependencies = append(source.dependencies, target)
			}
			if triple.Pred == rest {
				target.incomingRestCount++
				source.restNeighbors = append(source.restNeighbors, target)
				target.restNeighbors = append(target.restNeighbors, source)
			} else {
				// RDF is a set of Triples. Duplicate uses must not force an
				// otherwise unshared literal list into a TermCollection.
				if target.useMultiplicity == 0 {
					target.useMultiplicity = 1
					target.firstUseSubject, target.firstUsePredicate = triple.Subj, triple.Pred
				} else if target.firstUseSubject != triple.Subj || target.firstUsePredicate != triple.Pred {
					target.useMultiplicity = 2
				}
			}
		}
	}
	for subject, nodeState := range b.nodes {
		_, blank := subject.(rdfTypeBlank)
		// Keep observable identities, ambiguous links, shared/referenced/annotated
		// tails and unreferenced, unannotated heads. Compact collections cannot represent these faithfully.
		nodeState.preserveRDFStructure = nodeState.preserveRDFStructure || !blank || len(nodeState.first) != 1 || len(nodeState.rest) != 1 ||
			nodeState.incomingRestCount > 1 || (nodeState.incomingRestCount > 0 && (nodeState.useMultiplicity > 0 || nodeState.hasExtraProperties)) ||
			(nodeState.incomingRestCount == 0 && nodeState.useMultiplicity == 0 && !nodeState.hasExtraProperties)
		if len(nodeState.rest) == 1 && nodeState.rest[0] != nilIRI && b.nodeState(nodeState.rest[0]) == nil {
			nodeState.preserveRDFStructure = true
		}
		if !nodeState.preserveRDFStructure {
			if literal, ok := nodeState.first[0].(rdfTypeLiteral); ok {
				value, err := convertLiteral(literal)
				if err != nil {
					if err = readError(err); err != nil {
						return err
					}
					nodeState.preserveRDFStructure = true
					nodeState.invalidFirstLiteral = true
				} else {
					nodeState.firstLiteral = value.(Literal)
				}
			}
		}
	}
	// Detect cycles through both list links and nested/metadata references.
	// Never recursively construct a collection that depends on itself.
	var stack []*rdfListNodeState
	var visit func(*rdfListNodeState)
	visit = func(nodeState *rdfListNodeState) {
		if nodeState.visitState == 2 {
			return
		}
		if nodeState.visitState == 1 {
			for _, cyclic := range stack[nodeState.dfsStackIndex:] {
				cyclic.preserveRDFStructure = true
			}
			return
		}
		nodeState.visitState, nodeState.dfsStackIndex = 1, len(stack)
		stack = append(stack, nodeState)
		for _, dependency := range nodeState.dependencies {
			visit(dependency)
		}
		stack = stack[:len(stack)-1]
		nodeState.visitState = 2
	}
	for _, nodeState := range b.nodes {
		visit(nodeState)
	}
	// Internal cell identities, shared tails and tail annotations cannot be
	// expressed by flat SST collections. Retain their complete rest component.
	var preserved []*rdfListNodeState
	for _, nodeState := range b.nodes {
		if nodeState.preserveRDFStructure {
			preserved = append(preserved, nodeState)
		}
	}
	for i := 0; i < len(preserved); i++ {
		for _, neighbor := range preserved[i].restNeighbors {
			if !neighbor.preserveRDFStructure {
				neighbor.preserveRDFStructure = true
				preserved = append(preserved, neighbor)
			}
		}
	}
	// Only complete, acyclic, unpreserved rest chains receive a collectionHead.
	// Final insertion uses this assignment to omit their original structural Triples.
	for _, head := range b.nodes {
		if !head.preserveRDFStructure && head.incomingRestCount == 0 {
			for nodeState := head; nodeState != nil; nodeState = b.nodeState(nodeState.rest[0]) {
				nodeState.collectionHead = head
			}
		}
	}
	return nil
}

// initializeGraph resolves or creates the destination NamedGraph, inferring its
// IRI from an IRI subject when no explicit graph context is available.
func (b *rdfGraphBuilder) initializeGraph(st Stage) error {
	if b.graph != nil || len(b.triples) == 0 {
		return nil
	}
	if strings.Contains(b.graphIRI.String(), "#") {
		return wrapError(fmt.Errorf("NamedGraph IRI %q must not contain a fragment", b.graphIRI))
	}
	iri := b.graphIRI
	if iri == "" {
		if !b.isTriG {
			if graph := st.getFirstLoadedGraph(); graph != nil {
				b.graph = graph
				return nil
			}
		}
		for _, triple := range b.triples {
			if subject, ok := triple.Subj.(IRI); ok {
				base, _ := subject.Split()
				iri = IRI(base)
				break
			}
		}
	}
	if iri != "" {
		parsed, err := NewIRI(iri.String())
		if err != nil {
			return wrapError(err)
		}
		if _, err = iriToUUID(parsed); err != nil {
			return wrapError(err)
		}
		iri = parsed
		b.graph = st.NamedGraph(iri)
	}
	if b.graph == nil {
		b.graph = st.CreateNamedGraph(iri)
	}
	return nil
}

// subject redirects head properties to the final TermCollection IBNode.
// Other subjects retain the normal Turtle/TriG conversion and identity rules.
func (b *rdfGraphBuilder) subject(subject rdfTypeSubject, st Stage, context readToStageContext) (IBNode, error) {
	if nodeState := b.nodes[subject]; nodeState != nil && nodeState.collectionHead == nodeState {
		term, err := b.object(subject.(rdfTypeObject), st, context)
		if err != nil {
			return nil, err
		}
		return term.(IBNode), nil // Subject metadata requires a TermCollection.
	}
	if b.isTriG {
		return convertTripleSubjectInTriG(subject, b.graph.IRI().String(), st, context)
	}
	return convertTripleSubjectInStage(subject, st, context)
}

// object resolves a safe head once, following rest order and resolving nested
// members recursively. Preserved cells and ordinary terms use existing converters.
func (b *rdfGraphBuilder) object(object rdfTypeObject, st Stage, context readToStageContext) (Term, error) {
	head := b.nodeState(object)
	if head == nil || head.collectionHead != head {
		if b.isTriG {
			return convertTripleObjectInTriG(object, b.graph.IRI().String(), st, context)
		}
		return convertTripleObjectInStage(object, st, context)
	}
	if head.resolvedCollection != nil {
		return head.resolvedCollection, nil
	}
	var members []Term
	var literals []Literal
	// LiteralCollections cannot carry subject properties or be shared across Triples.
	// All members must additionally have the same Literal datatype.
	allLiterals := !head.hasExtraProperties && head.useMultiplicity == 1
	for nodeState := head; nodeState != nil; nodeState = b.nodeState(nodeState.rest[0]) {
		var member Term = nodeState.firstLiteral
		if nodeState.firstLiteral == nil {
			var err error
			member, err = b.object(nodeState.first[0], st, context)
			if err != nil {
				return nil, err
			}
		}
		members = append(members, member)
		if literal, ok := member.(Literal); ok {
			if len(literals) > 0 && literal.DataType() != literals[0].DataType() {
				allLiterals = false
			}
			literals = append(literals, literal)
		} else {
			allLiterals = false
		}
	}
	if allLiterals {
		head.resolvedCollection = NewLiteralCollection(literals[0], literals[1:]...)
	} else {
		head.resolvedCollection = b.graph.CreateCollection(members...)
		// Later references and head properties must reach this same IBNode.
		context.blankNodes[object.(rdfTypeBlank).key()] = head.resolvedCollection.(IBNode)
	}
	return head.resolvedCollection, nil
}

// addToStage inserts final data only, omitting duplicates and consumed list
// structure. Existing statement/collection APIs maintain the requested indexes;
// valid root imports go directly through AddImport instead of indexed temporary Triples.
func (b *rdfGraphBuilder) addToStage(st Stage, context readToStageContext, readError readErrorHandler) error {
	first, rest := rdfFirst.IRI(), rdfRest.IRI()
	for i, triple := range b.triples {
		if b.skipDuplicateListTriples[i] {
			continue
		}
		if nodeState := b.nodes[triple.Subj]; nodeState != nil && nodeState.collectionHead != nil && (triple.Pred == first || triple.Pred == rest) {
			continue
		}
		if nodeState := b.nodes[triple.Subj]; nodeState != nil && nodeState.invalidFirstLiteral && triple.Pred == first {
			continue // RecoverHandler already discarded this invalid member.
		}
		err := func() error {
			subject, err := b.subject(triple.Subj, st, context)
			if err != nil {
				return err
			}
			if subject.IsIRINode() && subject.Fragment() == "" && triple.Pred == rdfType.IRI() && triple.Obj == owlOntology.IRI() {
				return nil // CreateNamedGraph provides the root Ontology type.
			}
			if subject.IsIRINode() && subject.Fragment() == "" && triple.Pred == owlImports.IRI() {
				if target, ok := triple.Obj.(IRI); ok {
					base, fragment := target.Split()
					if fragment != "" {
						return wrapError(fmt.Errorf("imported NamedGraph IRI %q must not contain a fragment", target))
					}
					iri, err := NewIRI(base)
					if err != nil {
						return wrapError(err)
					}
					if _, err = iriToUUID(iri); err != nil {
						return wrapError(err)
					}
					imported := st.NamedGraph(iri)
					if imported == nil {
						imported = st.referencedGraphByURI(iri.String())
					}
					// Imports are Stage metadata, not temporary Triples to index
					// and delete. Prefer the local NamedGraph when it is present.
					err = b.graph.AddImport(imported)
					if errors.Is(err, ErrNamedGraphAlreadyImported) {
						return nil
					}
					return err
				}
			}
			object, err := b.object(triple.Obj, st, context)
			if err != nil {
				return err
			}
			predicate := iriToNodeInStage(triple.Pred.(IRI), st)
			err = subject.AddStatementAlt(predicate, object)
			if errors.Is(err, ErrDuplicateTriplex) {
				return nil
			}
			return err
		}()
		if err != nil {
			if err = readError(err); err != nil {
				return err
			}
		}
	}
	return nil
}

// buildRdfGraphs initializes all graphs, validates and analyzes each
// builder, then inserts final data. Initializing graphs first lets imports
// resolve to local targets regardless of their order in the document.
func buildRdfGraphs(builders []*rdfGraphBuilder, st Stage, context readToStageContext, readError readErrorHandler) error {
	for _, b := range builders {
		if err := b.initializeGraph(st); err != nil {
			if err = readError(err); err != nil {
				return err
			}
			b.triples = nil
		}
	}
	// Claim all blank nodes before optimizing away any list cells. Explicit
	// labels remain document-scoped and must not cross NamedGraph boundaries.
	// This document-wide NamedGraph ownership map is separate from collectionHead.
	owners := map[rdfTypeBlank]NamedGraph{}
	for _, b := range builders {
		triples := b.triples[:0]
		for _, triple := range b.triples {
			var conflict error
			if iri, ok := triple.Subj.(IRI); ok {
				base, _ := iri.Split()
				if IRI(base) != b.graph.IRI() {
					conflict = wrapError(fmt.Errorf("with subject %v: %w", iri, ErrIllegalTripleSubject))
				}
			}
			for _, term := range []rdfTerm{triple.Subj, triple.Obj} {
				if blank, ok := term.(rdfTypeBlank); ok && owners[blank] != nil && owners[blank] != b.graph {
					conflict = wrapError(fmt.Errorf("blank node %q appears in multiple NamedGraphs: %w", blank.String(), ErrBlankNodeInMultipleGraphs))
					break
				}
			}
			if conflict != nil {
				if err := readError(conflict); err != nil {
					return err
				}
				continue
			}
			for _, term := range []rdfTerm{triple.Subj, triple.Obj} {
				if blank, ok := term.(rdfTypeBlank); ok {
					owners[blank] = b.graph
				}
			}
			triples = append(triples, triple)
		}
		b.triples = triples
		if err := b.analyze(readError); err != nil {
			return err
		}
	}
	for _, b := range builders {
		if err := b.addToStage(st, context, readError); err != nil {
			return err
		}
	}
	return nil
}
