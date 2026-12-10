// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

// Package filterextraction splits a bigger NamedGraph into smaller ones
// according to the needs of SST Ontologies and to support SST Repositories.
//
// SearchRootNodes discovers ownership without moving data. ExtractImportedGraphs
// completes that plan, moves IBNodes, copies what geometry contexts share, and adds imports.
// The semantic root Part stays in the Dataset root; other Parts and geometry
// contexts get separate NamedGraphs. Run also commits the result to a Repository.
package filterextraction

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"
	"sync"

	"github.com/semanticstep/sst-core/sst"
	_ "github.com/semanticstep/sst-core/vocabularies/dict" // register vocabulary map
	"github.com/semanticstep/sst-core/vocabularies/lci"
	"github.com/semanticstep/sst-core/vocabularies/rdf"
	"github.com/semanticstep/sst-core/vocabularies/rdfs"
	"github.com/semanticstep/sst-core/vocabularies/rep"
	"github.com/semanticstep/sst-core/vocabularies/sso"
	"github.com/google/uuid"
	"go.uber.org/zap"
)

// ErrCyclicAssembly reports Parts that contain each other through their occurrences; no split of them is acyclic.
var ErrCyclicAssembly = errors.New("cyclic assembly")

// CollectNodeAsPredicateUsages maps each local predicate to its local usage subjects.
// STEP relationship predicates can carry their own data, so they need an owner
// just like the entity instances that use them.
func CollectNodeAsPredicateUsages(graph sst.NamedGraph) (map[sst.IBNode]map[sst.IBNode]struct{}, error) {
	var nodes []sst.IBNode
	if err := graph.ForAllIBNodes(func(d sst.IBNode) error {
		nodes = append(nodes, d)
		return nil
	}); err != nil {
		return nil, err
	}
	partial := make([]map[sst.IBNode]map[sst.IBNode]struct{}, chunkCount(len(nodes)))
	err := inParallel(len(nodes), len(partial), func(chunk, start, end int) error {
		usages := map[sst.IBNode]map[sst.IBNode]struct{}{}
		partial[chunk] = usages
		for _, d := range nodes[start:end] {
			if err := d.ForAll(func(_ int, s, p sst.IBNode, o sst.Term) error {
				if s == d && p.OwningGraph() == graph {
					u, found := usages[p]
					if !found {
						u = map[sst.IBNode]struct{}{}
						usages[p] = u
					}
					u[d] = struct{}{}
				}
				return nil
			}); err != nil {
				return err
			}
		}
		return nil
	})
	usages := partial[0]
	for _, more := range partial[1:] {
		for p, subjects := range more {
			if u, found := usages[p]; found {
				maps.Copy(u, subjects)
			} else {
				usages[p] = subjects
			}
		}
	}
	return usages, err
}

// minChunk keeps parallel work from splitting below the size where goroutines and merging pay off; tests lower it.
var minChunk = 1 << 14

func chunkCount(n int) int {
	return max(1, min(runtime.GOMAXPROCS(0), n/minChunk))
}

// inParallel runs work over [0, n) split into chunks contiguous ranges, one goroutine each; a single
// chunk runs on the caller's goroutine.
// Workers only read the Stage. It returns the failure of the lowest failing chunk, a panic raised
// again on the caller's goroutine as a workerPanic however many chunks there are, so that what
// comes back is what running the chunks in order would have stopped at, and a caller that
// recovers panics still can.
func inParallel(n, chunks int, work func(chunk, start, end int) error) error {
	if chunks <= 1 {
		defer func() {
			if v := recover(); v != nil {
				panic(workerPanic{value: v, stack: debug.Stack()})
			}
		}()
		return work(0, 0, n)
	}
	errs := make([]error, chunks)
	panics := make([]*workerPanic, chunks)
	var wg sync.WaitGroup
	for chunk := range chunks {
		wg.Go(func() {
			defer func() {
				if v := recover(); v != nil {
					panics[chunk] = &workerPanic{value: v, stack: debug.Stack()}
				}
			}()
			errs[chunk] = work(chunk, n*chunk/chunks, n*(chunk+1)/chunks)
		})
	}
	wg.Wait()
	for chunk := range chunks {
		if panics[chunk] != nil {
			panic(*panics[chunk])
		}
		if errs[chunk] != nil {
			return errs[chunk]
		}
	}
	return nil
}

// workerPanic is a worker's panic raised again on the caller's goroutine, with the stack it began on.
// It is an error wrapping the value where that is one, so a caller recovering it still tells what was raised.
type workerPanic struct {
	value any
	stack []byte
}

func (p workerPanic) Error() string { return fmt.Sprintf("%v\n\n%s", p.value, p.stack) }

func (p workerPanic) Unwrap() error {
	err, _ := p.value.(error)
	return err
}

// nodeGroup is an ownership plan, not a NamedGraph until extraction applies it.
// Passing it by value still shares its maps; field replacements require a pointer.
type nodeGroup struct {
	rootNode       sst.IBNode
	retainInSource bool                    // Keep this group's data in the Dataset root.
	duplicates     []sst.IBNode            // Nodes owned by another context that this context copies, with what they reach.
	group          map[sst.IBNode]struct{} // Nodes this group owns, including copies after extraction.
	outsideNodes   map[sst.IBNode]struct{} // Dependencies outside group; rebuilt as ownership changes.
	ID             uuid.UUID
	importedGraph  sst.NamedGraph    // Nil during planning; source or target NamedGraph after movement.
	topPredicates  topPredicateCache // Shared by all groups of one extraction run.
	// rootReferences caches what a geometry root references directly, which planning asks per candidate; nil if not collected.
	rootReferences map[sst.IBNode]struct{}
	// itemData collects what a geometry group's items reference, whatever its type: styles' colours, measures, operators.
	itemData map[sst.IBNode]struct{}
	// placedMaps holds the RepresentationMaps given to their mapped Representation's context; nil before planning, shared by all groups.
	placedMaps map[sst.IBNode]struct{}
	// search holds the owners SearchRootNodes found, for planning to continue from; shared by all groups.
	search *searchResult
}

type searchResult struct {
	owners map[sst.IBNode]int // Each node's index into the groups.
	groups int
	// throughDesigns maps an occurrence to the Parts whose versions hold the design it is defined by.
	throughDesigns map[sst.IBNode][]sst.IBNode
}

// topPredicateCache memoizes findVocabularyTopPredicate. Each lookup scans every
// Triple touching the predicate, so heavily used predicates such as rdf:type
// would otherwise cost O(N) per Triple. Extraction never changes subPropertyOf links.
type topPredicateCache struct {
	shared map[sst.IBNode]sst.ElementInformer
	// local takes a parallel worker's new entries, so shared stays read-only while workers run.
	local map[sst.IBNode]sst.ElementInformer
	// attached maps each Representation that splits with a design's shape to that shape; see attachRelatedRepresentations.
	attached map[sst.IBNode]sst.IBNode
	// copiedFor maps a Representation several design shapes share to those shapes, each taking a copy outside its context.
	copiedFor map[sst.IBNode]map[sst.IBNode]bool
}

func newTopPredicateCache() topPredicateCache {
	return topPredicateCache{shared: map[sst.IBNode]sst.ElementInformer{}}
}

func (c topPredicateCache) top(p sst.IBNode) (sst.ElementInformer, error) {
	if top, found := c.shared[p]; found {
		return top, nil
	}
	if top, found := c.local[p]; found {
		return top, nil
	}
	top, err := findVocabularyTopPredicate(p)
	if err == nil {
		if c.local != nil {
			c.local[p] = top
		} else if c.shared != nil {
			c.shared[p] = top
		}
	}
	return top, err
}

func (c topPredicateCache) forWorker() topPredicateCache {
	return topPredicateCache{shared: c.shared, local: map[sst.IBNode]sst.ElementInformer{}, attached: c.attached, copiedFor: c.copiedFor}
}

// relation is a Triple's top predicate for mereology, reading a plain shape relationship within an attached group, or from a shared Representation to its shapes, as partOf.
func (c topPredicateCache) relation(subject, predicate sst.IBNode, object sst.Term) (sst.ElementInformer, error) {
	top, err := c.top(predicate)
	if err != nil || len(c.attached) == 0 && len(c.copiedFor) == 0 {
		return top, err
	}
	target, ok := object.(sst.IBNode)
	if !ok {
		return top, nil
	}
	subjectAnchor, subjectAttached := c.attached[subject]
	objectAnchor, objectAttached := c.attached[target]
	shared := c.copiedFor[subject][target]
	switch {
	case !subjectAttached && !objectAttached && !shared, !plainShapeRelationship(predicate):
		return top, nil
	case shared, subjectAttached && (target == subjectAnchor || objectAttached && objectAnchor == subjectAnchor):
		return lci.PartOf, nil
	case objectAttached && subject == objectAnchor:
		return lci.HasPart, nil
	default:
		return top, nil
	}
}

func plainShapeRelationship(predicate sst.IBNode) bool {
	switch predicate.InVocabulary().(type) {
	case rep.KindRepresentationRelationshipWithTransformation:
		return false
	case rep.KindShapeRepresentationRelationship:
		return true
	default:
		return false
	}
}

func (c topPredicateCache) keep(worker topPredicateCache) {
	if c.shared != nil {
		maps.Copy(c.shared, worker.local)
	}
}

func (g nodeGroup) isGeometry() bool {
	_, ok := vocabularyType(g.rootNode).(rep.KindGeometricRepresentationContext)
	return ok
}

// findVocabularyTopPredicate follows local subPropertyOf links, then vocabulary
// parents, so custom STEP predicates use the same hasPart/partOf rules.
func findVocabularyTopPredicate(p sst.IBNode) (sst.ElementInformer, error) {
	visited := map[sst.IBNode]bool{}
	for {
		if visited[p] {
			return nil, fmt.Errorf("cyclic rdfs:subPropertyOf chain at %s", p.IRI())
		}
		visited[p] = true
		var superProperty sst.IBNode
		err := p.ForAll(func(_ int, ts, tp sst.IBNode, to sst.Term) error {
			if p == ts && tp.Is(rdfs.SubPropertyOf) && sst.IsKindIBNode(to) {
				superProperty = to.(sst.IBNode)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		if superProperty == nil {
			break
		}
		p = superProperty
	}
	dt := p.InVocabulary()
	for dt != nil && dt.IsObjectProperty() {
		superProperty := dt.SubPropertyOf()
		if superProperty == nil {
			break
		}
		dt = superProperty
	}
	return dt, nil
}

// loopNodes processes part-whole relationships (mereology).
// Both parent hasPart child and child partOf parent walk from parent to child.
// An assembly therefore owns its used occurrences, but traversal stops at the
// child Part definition so that Part can be extracted separately.
func loopNodes(graph sst.NamedGraph, ib sst.IBNode, group nodeGroup) error {
	return loopNodesVisited(graph, ib, group, map[sst.IBNode]struct{}{})
}

// loopNodesVisited takes a visited node to be a member; predicates holds the members joined only as a predicate, not yet visited.
func loopNodesVisited(
	graph sst.NamedGraph,
	ib sst.IBNode,
	group nodeGroup,
	predicates map[sst.IBNode]struct{},
) error {
	// Referenced vocabulary nodes are dependencies, not extraction-owned data.
	if ib.OwningGraph() != graph {
		return nil
	}
	// Another extraction root owns its own mereological closure.
	if ib != group.rootNode {
		switch vocabularyType(ib).(type) {
		case sso.KindPart, lci.KindOrganization, sso.KindShapeFeatureDefinition,
			rep.KindGeometricRepresentationContext:
			return nil
		}
	}
	if _, member := group.group[ib]; member {
		if _, onlyPredicate := predicates[ib]; !onlyPredicate {
			return nil
		}
	}
	excluded, err := excludedFromGeometryGroup(ib, group)
	if err != nil {
		return err
	}
	if excluded {
		return nil
	}
	delete(predicates, ib)
	group.group[ib] = struct{}{}
	if collection, ok := ib.(sst.TermCollection); ok && ib.IsTermCollection() {
		for _, member := range collection.Members() {
			memberNode, ok := member.(sst.IBNode)
			if !ok {
				continue
			}
			if err := loopNodesVisited(graph, memberNode, group, predicates); err != nil {
				return err
			}
		}
	}

	err = ib.ForAll(func(_ int, s, p sst.IBNode, o sst.Term) error {
		dt, err := group.topPredicates.relation(s, p, o)
		if err != nil {
			return err
		}
		switch dt.(type) {
		case lci.IsPartOf:
			if o == ib {
				if p.OwningGraph() == graph {
					joinAsPredicate(group, p, predicates)
				}
				err := loopNodesVisited(graph, s, group, predicates)
				if err != nil {
					return err
				}
			}
		case lci.IsHasPart:
			if s == ib {
				if p.OwningGraph() == graph {
					joinAsPredicate(group, p, predicates)
				}
				node, ok := o.(sst.IBNode)
				if !ok {
					return nil
				}
				err := loopNodesVisited(graph, node, group, predicates)
				if err != nil {
					return err
				}
			}
		default:
		}
		return nil
	})
	return err
}

func joinAsPredicate(group nodeGroup, p sst.IBNode, predicates map[sst.IBNode]struct{}) {
	if _, member := group.group[p]; !member {
		group.group[p] = struct{}{}
		predicates[p] = struct{}{}
	}
}

// excludedFromGeometryGroup allows blank nodes, direct context references,
// this context's Representations, RepresentationItems, FoundedItems,
// and what the group's items reference, but no shape aspect.
// Other nodes remain outside the geometry group.
func excludedFromGeometryGroup(node sst.IBNode, group nodeGroup) (bool, error) {
	if !group.isGeometry() || node == group.rootNode {
		return false, nil
	}
	if node.IsBlankNode() || node.IsTermCollection() {
		return false, nil
	}
	if aspectNotItem(node) {
		// If claimed where a file names a context as an aspect's shape, its properties' shapes
		// would make the context's graph import a Part's, which imports it.
		return true, nil
	}
	if anchor, attached := group.topPredicates.attached[node]; attached {
		_, member := group.group[anchor]
		return !member, nil
	}
	var directlyIncluded bool
	var err error
	if group.rootReferences != nil {
		_, directlyIncluded = group.rootReferences[node]
	} else {
		directlyIncluded, err = subjectReferencesNode(group.rootNode, node)
	}
	if err != nil || directlyIncluded {
		return !directlyIncluded, err
	}

	switch vocabularyType(node).(type) {
	case rep.KindRepresentation:
		usesContext, err := representationUsesContext(node, group.rootNode)
		return !usesContext, err
	case rep.KindRepresentationItem, rep.KindFoundedItem:
		return false, nil
	case rep.KindRepresentationMap:
		// A map no context can take goes with the item using it, as an item would.
		_, placed := group.placedMaps[node]
		return group.placedMaps == nil || placed, nil
	default:
		_, itemData := group.itemData[node]
		return !itemData, nil
	}
}

// aspectNotItem reports whether node is a shape aspect and no representation item, as some
// harness elements are both.
func aspectNotItem(node sst.IBNode) bool {
	kind := vocabularyType(node)
	_, aspect := kind.(sso.KindShapeElement)
	_, item := kind.(rep.KindRepresentationItem)
	return aspect && !item
}

func subjectReferencesNode(subject, target sst.IBNode) (bool, error) {
	var found bool
	err := subject.ForAll(func(_ int, tripleSubject, _ sst.IBNode, object sst.Term) error {
		if tripleSubject == subject && termContainsIBNode(object, target, map[sst.IBNode]struct{}{}) {
			found = true
		}
		return nil
	})
	return found, err
}

func vocabularyType(node sst.IBNode) sst.ElementInformer {
	if node == nil || node.TypeOf() == nil {
		return nil
	}
	return node.TypeOf().InVocabulary()
}

// representationUsesContext accepts either direction of the context relationship,
// including a collection-valued representationsInContext link.
func representationUsesContext(representation, context sst.IBNode) (bool, error) {
	var found bool
	err := representation.ForAll(func(_ int, subject, predicate sst.IBNode, object sst.Term) error {
		if _, ok := predicate.InVocabulary().(rep.IsContextOfItems); ok {
			found = found || subject == representation && object == context
		}
		return nil
	})
	if err != nil || found {
		return found, err
	}
	err = context.ForAll(func(_ int, subject, predicate sst.IBNode, object sst.Term) error {
		if _, ok := predicate.InVocabulary().(rep.IsRepresentationsInContext); ok {
			found = found || subject == context && termContainsIBNode(object, representation, map[sst.IBNode]struct{}{})
		}
		return nil
	})
	return found, err
}

// directReferences collects every node subject references in a Triple of its own, as
// subjectReferencesNode would find it.
func directReferences(subject sst.IBNode) (map[sst.IBNode]struct{}, error) {
	references := map[sst.IBNode]struct{}{}
	visited := map[sst.IBNode]struct{}{}
	err := subject.ForAll(func(_ int, tripleSubject, _ sst.IBNode, object sst.Term) error {
		if tripleSubject == subject {
			collectIBNodes(object, references, visited)
		}
		return nil
	})
	return references, err
}

// collectIBNodes adds term and, through collections, every member termContainsIBNode would match.
func collectIBNodes(term sst.Term, into, visited map[sst.IBNode]struct{}) {
	node, isNode := term.(sst.IBNode)
	if isNode {
		into[node] = struct{}{}
	}
	collection, isCollection := term.(sst.TermCollection)
	if !isCollection {
		return
	}
	if isNode {
		if _, found := visited[node]; found {
			return
		}
		visited[node] = struct{}{}
	}
	collection.ForMembers(func(_ int, member sst.Term) {
		collectIBNodes(member, into, visited)
	})
}

func termContainsIBNode(term sst.Term, target sst.IBNode, visited map[sst.IBNode]struct{}) bool {
	node, isNode := term.(sst.IBNode)
	if isNode && node == target {
		return true
	}
	collection, isCollection := term.(sst.TermCollection)
	if !isCollection {
		return false
	}
	if isNode {
		if _, found := visited[node]; found {
			return false
		}
		visited[node] = struct{}{}
	}

	var found bool
	collection.ForMembers(func(_ int, member sst.Term) {
		if !found {
			found = termContainsIBNode(member, target, visited)
		}
	})
	return found
}

func processRootNodes(graph sst.NamedGraph, rootIB sst.IBNode, topPredicates topPredicateCache) (nodeGroup, error) {
	returnedGroup := nodeGroup{
		rootNode:      rootIB,
		group:         map[sst.IBNode]struct{}{},
		topPredicates: topPredicates,
	}
	if returnedGroup.isGeometry() {
		references, err := directReferences(rootIB)
		if err != nil {
			return returnedGroup, err
		}
		returnedGroup.rootReferences = references
		returnedGroup.itemData = map[sst.IBNode]struct{}{}
	}
	err := loopNodes(graph, rootIB, returnedGroup)
	if err != nil {
		return returnedGroup, err
	}
	if returnedGroup.isGeometry() {
		// Context identity keeps the target IRI independent of shared-item ownership.
		var contextIdentity string
		if rootIB.IsBlankNode() {
			contextIdentity = "blank:" + rootIB.ID().String()
		} else {
			contextIdentity = "iri:" + rootIB.IRI().String()
		}
		geometryNamespace := uuid.NewSHA1(uuid.NameSpaceURL, []byte("filterextraction/geometry-context"))
		returnedGroup.ID = uuid.NewSHA1(geometryNamespace, []byte(contextIdentity))
	} else {
		groupFragments := make([]string, 0, len(returnedGroup.group))
		for d := range returnedGroup.group {
			if !d.IsBlankNode() {
				groupFragments = append(groupFragments, d.Fragment())
			}
		}
		sort.Strings(groupFragments)
		returnedGroup.ID = uuid.NewSHA1(uuid.NameSpaceURL, []byte(strings.Join(groupFragments, "")))
	}
	return returnedGroup, nil
}

// SearchRootNodes plans one group per extraction root without modifying the Stage.
// It reserves separate Part and context roots before dependency planning can claim them.
func SearchRootNodes(graph sst.NamedGraph) ([]nodeGroup, error) {
	semanticRoots := newSemanticRootParts()
	groupedNodes := map[sst.IBNode]int{}
	topPredicates := newTopPredicateCache()
	attached, copiedFor, err := attachRelatedRepresentations(graph)
	if err != nil {
		return nil, err
	}
	topPredicates.attached, topPredicates.copiedFor = attached, copiedFor
	var groups []nodeGroup
	err = graph.ForAllIBNodes(func(d sst.IBNode) error {
		kind := vocabularyType(d)
		semanticRoots.note(d, kind)
		switch kind.(type) {
		case sso.KindPart, lci.KindOrganization, sso.KindShapeFeatureDefinition,
			rep.KindGeometricRepresentationContext:
			var err error
			groups, err = appendGroups(graph, d, groups, groupedNodes, topPredicates)
			return err
		}
		return nil
	})
	if err != nil {
		return groups, err
	}
	found := make(map[sst.IBNode]int, len(groups))
	for i := range groups {
		groups[i].retainInSource = semanticRoots.isRoot(groups[i].rootNode)
		found[groups[i].rootNode] = i
	}
	sort.Slice(groups, func(i, j int) bool {
		g1, g2 := groups[i], groups[j]
		return rootNodePriority(g1.rootNode) < rootNodePriority(g2.rootNode)
	})
	// Planning starts from these owners, renumbered for the sorted groups.
	sorted := make([]int, len(groups))
	moved := false
	for i := range groups {
		sorted[found[groups[i].rootNode]] = i
		moved = moved || found[groups[i].rootNode] != i
	}
	if moved {
		for node, owner := range groupedNodes {
			groupedNodes[node] = sorted[owner]
		}
	}
	search := &searchResult{owners: groupedNodes, groups: len(groups), throughDesigns: semanticRoots.throughDesigns}
	for i := range groups {
		groups[i].search = search
	}
	return groups, nil
}

// attachRelatedRepresentations maps what one design's shape alone reaches through plain shape relationships, across contexts, to that shape, and what several reach directly to those shapes.
func attachRelatedRepresentations(graph sst.NamedGraph) (map[sst.IBNode]sst.IBNode, map[sst.IBNode]map[sst.IBNode]bool, error) {
	var anchors []sst.IBNode
	related := map[sst.IBNode][]sst.IBNode{}
	err := graph.ForAllIBNodes(func(node sst.IBNode) error {
		if _, ok := vocabularyType(node).(rep.KindRepresentation); !ok {
			return nil
		}
		var anchor bool
		err := node.ForAll(func(_ int, subject, predicate sst.IBNode, object sst.Term) error {
			incoming := subject != node
			other := subject
			if !incoming {
				other, _ = object.(sst.IBNode)
			} else if object != sst.Term(node) {
				return nil
			}
			if _, defines := predicate.InVocabulary().(sso.KindDefiningGeometry); defines && incoming {
				anchor = true
			}
			if other == nil || other == node || other.OwningGraph() != graph || !plainShapeRelationship(predicate) {
				return nil
			}
			if _, ok := vocabularyType(other).(rep.KindRepresentation); ok {
				related[node] = append(related[node], other)
			}
			return nil
		})
		if anchor {
			anchors = append(anchors, node)
		}
		return err
	})
	if err != nil || len(related) == 0 {
		return nil, nil, err
	}

	isAnchor := make(map[sst.IBNode]bool, len(anchors))
	for _, anchor := range anchors {
		isAnchor[anchor] = true
	}
	// A nil anchor marks a Representation more than one design's reaches.
	reachedFrom := map[sst.IBNode]sst.IBNode{}
	components := make(map[sst.IBNode][]sst.IBNode, len(anchors))
	for _, anchor := range anchors {
		seen := map[sst.IBNode]bool{anchor: true}
		pending := []sst.IBNode{anchor}
		for len(pending) != 0 {
			node := pending[len(pending)-1]
			pending = pending[:len(pending)-1]
			for _, other := range related[node] {
				if seen[other] || isAnchor[other] {
					continue
				}
				seen[other] = true
				pending = append(pending, other)
				components[anchor] = append(components[anchor], other)
				if previous, reached := reachedFrom[other]; reached && previous != anchor {
					reachedFrom[other] = nil
				} else {
					reachedFrom[other] = anchor
				}
			}
		}
	}

	attached := map[sst.IBNode]sst.IBNode{}
	for _, anchor := range anchors {
		context := geometricContext(anchor)
		if context == nil {
			continue
		}
		var own []sst.IBNode
		crossesContexts := false
		for _, node := range components[anchor] {
			if reachedFrom[node] != anchor {
				continue
			}
			own = append(own, node)
			usesContext, err := representationUsesContext(node, context)
			if err != nil {
				return nil, nil, err
			}
			crossesContexts = crossesContexts || !usesContext
		}
		if crossesContexts {
			for _, node := range own {
				attached[node] = anchor
			}
		}
	}

	copiedFor := map[sst.IBNode]map[sst.IBNode]bool{}
	for node, anchor := range reachedFrom {
		if anchor != nil {
			continue
		}
		shapes, err := sharingShapes(node, related[node], isAnchor)
		if err != nil {
			return nil, nil, err
		}
		if shapes != nil {
			copiedFor[node] = shapes
		}
	}
	return attached, copiedFor, nil
}

// sharingShapes returns the design shapes that are all a Representation is related to, unreified, when one lies in another context.
func sharingShapes(node sst.IBNode, related []sst.IBNode, isAnchor map[sst.IBNode]bool) (map[sst.IBNode]bool, error) {
	shapes := map[sst.IBNode]bool{}
	for _, other := range related {
		if !isAnchor[other] {
			return nil, nil
		}
		shapes[other] = true
	}
	reified := false
	if err := node.ForAll(func(_ int, subject, predicate sst.IBNode, object sst.Term) error {
		reified = reified || subject != node && object == sst.Term(node) && predicate.Is(rdf.Subject)
		return nil
	}); err != nil || reified || len(shapes) < 2 {
		return nil, err
	}
	crossesContexts := false
	for shape := range shapes {
		context := geometricContext(shape)
		if context == nil {
			return nil, nil
		}
		usesContext, err := representationUsesContext(node, context)
		if err != nil {
			return nil, err
		}
		crossesContexts = crossesContexts || !usesContext
	}
	if !crossesContexts {
		return nil, nil
	}
	return shapes, nil
}

// geometricContext returns a Representation's one context when it is geometric, else nil.
func geometricContext(representation sst.IBNode) sst.IBNode {
	contexts := representation.GetObjects(rep.ContextOfItems)
	if len(contexts) != 1 {
		return nil
	}
	context, ok := contexts[0].(sst.IBNode)
	if _, geometric := vocabularyType(context).(rep.KindGeometricRepresentationContext); !ok || !geometric {
		return nil
	}
	return context
}

// semanticRootParts collects Parts that are not definitions of any occurrence, and the Parts
// whose designs occurrences are defined by instead, for releaseDesignedParts.
// It follows SingleOccurrence -> lci:isDefinedBy -> Part, not labels or UUIDs.
// More than one Part may qualify; all are retained in the Dataset root.
type semanticRootParts struct {
	parts, referenced map[sst.IBNode]struct{}
	throughDesigns    map[sst.IBNode][]sst.IBNode
	// holding memoizes partsHolding, which walks all of a design's Triples, for each design.
	holding map[sst.IBNode][]sst.IBNode
}

func newSemanticRootParts() semanticRootParts {
	return semanticRootParts{
		parts:          map[sst.IBNode]struct{}{},
		referenced:     map[sst.IBNode]struct{}{},
		throughDesigns: map[sst.IBNode][]sst.IBNode{},
		holding:        map[sst.IBNode][]sst.IBNode{},
	}
}

func (r semanticRootParts) note(node sst.IBNode, kind sst.ElementInformer) {
	switch kind.(type) {
	case sso.KindPart:
		r.parts[node] = struct{}{}
	case sso.KindSingleOccurrence:
		for _, definition := range node.GetObjects(lci.IsDefinedBy) {
			design, ok := definition.(sst.IBNode)
			if !ok {
				continue
			}
			if _, ok := vocabularyType(design).(sso.KindPart); ok {
				r.referenced[design] = struct{}{}
				continue
			}
			parts, known := r.holding[design]
			if !known {
				parts = partsHolding(design)
				r.holding[design] = parts
			}
			if len(parts) > 0 {
				r.throughDesigns[node] = append(r.throughDesigns[node], parts...)
			}
		}
	}
}

// releaseDesignedParts drops retention from each Part whose design an occurrence of an
// extracted Part's group is defined by: kept in the Dataset root, that design would be out of
// the occurrence's reach, as a graph never imports the Dataset root back.
func releaseDesignedParts(nodegroups []nodeGroup, owners map[sst.IBNode]int) {
	if len(nodegroups) == 0 || nodegroups[0].search == nil {
		return
	}
	partGroup := map[sst.IBNode]int{}
	for i := range nodegroups {
		partGroup[nodegroups[i].rootNode] = i
	}
	for changed := true; changed; {
		changed = false
		for occurrence, parts := range nodegroups[0].search.throughDesigns {
			owner, owned := owners[occurrence]
			if !owned || nodegroups[owner].retainInSource {
				continue
			}
			if _, part := vocabularyType(nodegroups[owner].rootNode).(sso.KindPart); !part {
				continue
			}
			for _, part := range parts {
				if i, found := partGroup[part]; found && nodegroups[i].retainInSource {
					nodegroups[i].retainInSource = false
					changed = true
				}
			}
		}
	}
}

// partsHolding is the Parts whose versions hold design.
func partsHolding(design sst.IBNode) []sst.IBNode {
	var parts []sst.IBNode
	for _, version := range stating(design, sso.HasProductDefinition) {
		for _, part := range stating(version, sso.HasPartVersion) {
			if _, ok := vocabularyType(part).(sso.KindPart); ok {
				parts = append(parts, part)
			}
		}
	}
	return parts
}

// stating returns the subjects of predicate whose object is object.
func stating(object sst.IBNode, predicate sst.Elementer) []sst.IBNode {
	var subjects []sst.IBNode
	_ = object.ForAll(func(_ int, s, p sst.IBNode, o sst.Term) error {
		if s != object && o == sst.Term(object) && p.Is(predicate) {
			subjects = append(subjects, s)
		}
		return nil
	})
	return subjects
}

func (r semanticRootParts) isRoot(part sst.IBNode) bool {
	_, isPart := r.parts[part]
	_, referenced := r.referenced[part]
	return isPart && !referenced
}

func appendGroups(
	graph sst.NamedGraph,
	rootNode sst.IBNode,
	groups []nodeGroup,
	groupedNodes map[sst.IBNode]int,
	topPredicates topPredicateCache,
) ([]nodeGroup, error) {
	nodegroup, err := processRootNodes(graph, rootNode, topPredicates)
	if err != nil {
		return groups, err
	}
	groups = append(groups, nodegroup)
	newGroup := len(groups) - 1
	// Keep one owner per node, with geometry taking precedence over PDM.
	for d := range nodegroup.group {
		if owner, found := groupedNodes[d]; found {
			if nodegroup.isGeometry() && !groups[owner].isGeometry() {
				delete(groups[owner].group, d)
				groupedNodes[d] = newGroup
				continue
			}
			delete(nodegroup.group, d)
		} else {
			groupedNodes[d] = newGroup
		}
	}
	return groups, nil
}

func rootNodePriority(root sst.IBNode) int {
	switch vocabularyType(root).(type) {
	case sso.KindPart, lci.KindOrganization:
		return 0
	default:
		return 100
	}
}

// searchOwners returns the owners SearchRootNodes found, or nil once the groups no longer stand where it put them.
// Every root is a member of its own group alone, so a moved group shows at its root.
func searchOwners(nodegroups []nodeGroup) map[sst.IBNode]int {
	if len(nodegroups) == 0 {
		return nil
	}
	search := nodegroups[0].search
	if search == nil || search.groups != len(nodegroups) {
		return nil
	}
	for i, group := range nodegroups {
		if owner, found := search.owners[group.rootNode]; !found || owner != i || group.search != search {
			return nil
		}
	}
	return search.owners
}

func groupOwners(nodegroups []nodeGroup) map[sst.IBNode]int {
	owners := make(map[sst.IBNode]int)
	for i, nodegroup := range nodegroups {
		for node := range nodegroup.group {
			owners[node] = i
		}
	}
	return owners
}

// planNodeGroups completes transitive group ownership without changing the Stage, and returns each owned node's group.
// It repeatedly claims unowned local dependencies. Predicate ownership is resolved next.
func planNodeGroups(graph sst.NamedGraph, nodegroups []nodeGroup) (map[sst.IBNode]int, error) {
	owners := searchOwners(nodegroups)
	if owners == nil {
		owners = groupOwners(nodegroups)
	}
	if err := claimRepresentationMaps(graph, nodegroups, owners); err != nil {
		return nil, err
	}

	if err := refreshOutsideNodes(nodegroups); err != nil {
		return nil, err
	}
	// Geometry claims what it reaches first: a Part that took an item would have its context import the Part.
	order := make([]int, 0, len(nodegroups))
	for _, geometry := range []bool{true, false} {
		for i := range nodegroups {
			if nodegroups[i].isGeometry() == geometry {
				order = append(order, i)
			}
		}
	}
	for _, i := range order {
		nodegroup := &nodegroups[i]
		for {
			var nodeAdded bool
			for node := range nodegroup.outsideNodes {
				if node.OwningGraph() != graph {
					continue
				}
				if owner, found := owners[node]; found {
					if owner == i {
						delete(nodegroup.outsideNodes, node)
					}
					continue
				}
				excluded, err := excludedFromGeometryGroup(node, *nodegroup)
				if err != nil {
					return nil, err
				}
				if excluded || isSharedContext(node) {
					continue
				}

				owners[node] = i
				nodegroup.group[node] = struct{}{}
				delete(nodegroup.outsideNodes, node)
				if err := collectOutsideNodes(*nodegroup, node); err != nil {
					return nil, err
				}
				nodeAdded = true
			}
			if !nodeAdded {
				break
			}
		}
	}
	return owners, nil
}

// isSharedContext reports whether node is a context other NamedGraphs can refer to, which a blank node is not.
func isSharedContext(node sst.IBNode) bool {
	_, ok := vocabularyType(node).(rep.KindRepresentationContext)
	return ok && node.IsIRINode()
}

// claimRepresentationMaps gives each RepresentationMap to the context of the Representation it maps, which never refers to it.
func claimRepresentationMaps(graph sst.NamedGraph, nodegroups []nodeGroup, owners map[sst.IBNode]int) error {
	contexts := map[sst.IBNode]int{}
	listed := map[sst.IBNode]int{}
	for i := range nodegroups {
		if !nodegroups[i].isGeometry() {
			continue
		}
		root := nodegroups[i].rootNode
		contexts[root] = i
		members := map[sst.IBNode]struct{}{}
		err := root.ForAll(func(_ int, subject, predicate sst.IBNode, object sst.Term) error {
			if _, ok := predicate.InVocabulary().(rep.IsRepresentationsInContext); ok && subject == root {
				collectIBNodes(object, members, map[sst.IBNode]struct{}{})
			}
			return nil
		})
		if err != nil {
			return err
		}
		for member := range members {
			listed[member] = i
		}
	}
	placed := map[sst.IBNode]struct{}{}
	for i := range nodegroups {
		nodegroups[i].placedMaps = placed
	}
	return graph.ForAllIBNodes(func(node sst.IBNode) error {
		if _, ok := vocabularyType(node).(rep.KindRepresentationMap); !ok {
			return nil
		}
		if _, owned := owners[node]; owned {
			return nil
		}
		owner, found := -1, false
		err := node.ForAll(func(_ int, subject, predicate sst.IBNode, object sst.Term) error {
			if _, ok := predicate.InVocabulary().(rep.IsMappedRepresentation); !ok || subject != node || found {
				return nil
			}
			representation, ok := object.(sst.IBNode)
			if !ok {
				return nil
			}
			if owner, found = listed[representation]; found {
				return nil
			}
			return representation.ForAll(func(_ int, subject, predicate sst.IBNode, object sst.Term) error {
				if _, ok := predicate.InVocabulary().(rep.IsContextOfItems); !ok || subject != representation || found {
					return nil
				}
				if context, ok := object.(sst.IBNode); ok {
					owner, found = contexts[context]
				}
				return nil
			})
		})
		if err != nil || !found {
			return err
		}
		owners[node] = owner
		placed[node] = struct{}{}
		nodegroups[owner].group[node] = struct{}{}
		return nil
	})
}

func refreshOutsideNodes(nodegroups []nodeGroup) error {
	for i := range nodegroups {
		if err := refreshGroupOutsideNodes(&nodegroups[i]); err != nil {
			return err
		}
	}
	return nil
}

// refreshGroupOutsideNodes rebuilds one group's outsideNodes and completes its itemData, spreading the members over the CPUs.
func refreshGroupOutsideNodes(group *nodeGroup) error {
	group.outsideNodes = map[sst.IBNode]struct{}{}
	chunks := chunkCount(len(group.group))
	if chunks == 1 {
		if err := inParallel(len(group.group), 1, func(int, int, int) error {
			for node := range group.group {
				if err := collectOutsideNodes(*group, node); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
		return closeItemData(*group)
	}
	members := group.members()
	workers := make([]nodeGroup, chunks)
	for chunk := range workers {
		workers[chunk] = *group
		workers[chunk].outsideNodes = map[sst.IBNode]struct{}{}
		workers[chunk].topPredicates = group.topPredicates.forWorker()
		if group.collectsItemData() {
			workers[chunk].itemData = map[sst.IBNode]struct{}{}
		}
	}
	err := inParallel(len(members), chunks, func(chunk, start, end int) error {
		for _, node := range members[start:end] {
			if err := collectOutsideNodes(workers[chunk], node); err != nil {
				return err
			}
		}
		return nil
	})
	for _, worker := range workers {
		maps.Copy(group.outsideNodes, worker.outsideNodes)
		group.topPredicates.keep(worker.topPredicates)
		if group.collectsItemData() {
			maps.Copy(group.itemData, worker.itemData)
		}
	}
	if err != nil {
		return err
	}
	return closeItemData(*group)
}

// closeItemData follows the members in itemData to what they name, until nothing new enters.
// Blank nodes, items and Representations name item data whatever the order members are visited in;
// a member that is item data only because another names it does so once that other is visited,
// so following them all makes itemData the same in every visiting order.
func closeItemData(group nodeGroup) error {
	if !group.collectsItemData() {
		return nil
	}
	follows := func(node sst.IBNode) bool {
		_, member := group.group[node]
		return member && !node.IsBlankNode() && !isRepresentationItem(node)
	}
	var pending []sst.IBNode
	for node := range group.itemData {
		if follows(node) {
			pending = append(pending, node)
		}
	}
	for len(pending) != 0 {
		node := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if err := node.ForAll(func(_ int, subject, _ sst.IBNode, object sst.Term) error {
			target, ok := object.(sst.IBNode)
			if subject != node || !ok {
				return nil
			}
			if _, known := group.itemData[target]; known || !group.recordsItemData(target) {
				return nil
			}
			group.itemData[target] = struct{}{}
			if follows(target) {
				pending = append(pending, target)
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

func (g nodeGroup) members() []sst.IBNode {
	members := make([]sst.IBNode, 0, len(g.group))
	for node := range g.group {
		members = append(members, node)
	}
	return members
}

// collectsItemData reports whether collectOutsideNodes still grows itemData; it steers planning and copying, which are over once nodes move.
func (g nodeGroup) collectsItemData() bool {
	return g.itemData != nil && g.importedGraph == nil
}

// planGeometryDuplicates finds what more than one geometry group uses: geometry, its Reifiers, item and context data.
// Its original stays with its first owner; every other consumer receives a copy.
// Representations, contexts and RepresentationMaps remain cross-graph dependencies, not copy candidates.
func planGeometryDuplicates(nodegroups []nodeGroup, owners map[sst.IBNode]int) error {
	for i, nodegroup := range nodegroups {
		if !nodegroup.isGeometry() {
			continue
		}
		for node := range nodegroup.outsideNodes {
			owner, found := owners[node]
			if !found || owner == i {
				continue
			}
			if !nodegroups[owner].isGeometry() {
				continue
			}
			if !nodegroup.copies(node, nodegroups[owner]) {
				continue
			}
			// ponytail: STEP entity instances are IRIs; keep shared blank roots unsupported.
			if !node.IsIRINode() {
				if !isRepresentationItem(node) {
					continue
				}
				return fmt.Errorf("shared geometry node %s must be an IRI node", node.ID())
			}
			nodegroups[i].duplicates = append(nodegroups[i].duplicates, node)
		}
	}
	return nil
}

// copies reports whether g takes its own copy of node, which owner holds, instead of importing owner for it.
func (g nodeGroup) copies(node sst.IBNode, owner nodeGroup) bool {
	_, itemData := owner.itemData[node]
	if g.neverCopied(node) {
		// Only lendContexts makes a context item data.
		_, context := vocabularyType(node).(rep.KindRepresentationContext)
		return context && itemData || g.holdsSharingShape(node)
	}
	return isRepresentationItem(node) || isItemReifier(node) || g.isContextData(node) || itemData
}

// holdsSharingShape reports whether g holds a design shape that takes its own copy of a shared Representation.
func (g nodeGroup) holdsSharingShape(node sst.IBNode) bool {
	for shape := range g.topPredicates.copiedFor[node] {
		if _, member := g.group[shape]; member {
			return true
		}
	}
	return false
}

// lendContexts makes an attached or shared Representation's context item data of its owner, so a group taking it copies it rather than import it.
func lendContexts(nodegroups []nodeGroup, owners map[sst.IBNode]int) error {
	if len(nodegroups) == 0 {
		return nil
	}
	lent := map[int]bool{}
	topPredicates := nodegroups[0].topPredicates
	for node := range topPredicates.attached {
		lent = lendContext(nodegroups, owners, node, false, lent)
	}
	for node := range topPredicates.copiedFor {
		lent = lendContext(nodegroups, owners, node, true, lent)
	}
	for owner := range lent {
		if err := closeItemData(nodegroups[owner]); err != nil {
			return err
		}
	}
	return nil
}

// lendContext lends node's contexts owned by another geometry group than node's, or by node's own when it is copied.
func lendContext(nodegroups []nodeGroup, owners map[sst.IBNode]int, node sst.IBNode, copied bool, lent map[int]bool) map[int]bool {
	holder, found := owners[node]
	if !found || !nodegroups[holder].isGeometry() {
		return lent
	}
	for _, object := range node.GetObjects(rep.ContextOfItems) {
		context, ok := object.(sst.IBNode)
		if !ok || !context.IsIRINode() {
			continue
		}
		owner, found := owners[context]
		if !found || owner == holder && !copied || !nodegroups[owner].collectsItemData() {
			continue
		}
		nodegroups[owner].itemData[context] = struct{}{}
		lent[owner] = true
	}
	return lent
}

// mergeDependentContexts joins geometry groups that would import each other into one group, and returns the groups' owners.
func mergeDependentContexts(nodegroups []nodeGroup, owners map[sst.IBNode]int) ([]nodeGroup, map[sst.IBNode]int, error) {
	imports := make([][]int, len(nodegroups))
	for i, nodegroup := range nodegroups {
		if !nodegroup.isGeometry() {
			continue
		}
		// A copy refers to what its original does, so what it brings along counts as well.
		copied := map[sst.IBNode]struct{}{}
		var follow func(sst.IBNode) error
		follow = func(node sst.IBNode) error {
			if _, seen := copied[node]; seen {
				return nil
			}
			copied[node] = struct{}{}
			return node.ForAll(func(_ int, subject, predicate sst.IBNode, object sst.Term) error {
				target, ok := object.(sst.IBNode)
				if subject != node {
					if ok && target == node && predicate.Is(rdf.Subject) {
						target = subject
					} else {
						return nil
					}
				}
				owner, found := owners[target]
				if !ok || !found || owner == i || !nodegroups[owner].isGeometry() {
					return nil
				}
				// The Reifier of a copied node's Triple is copied with it, whatever it reifies.
				_, itemData := nodegroups[owner].itemData[target]
				if subject != node || itemData || target.IsBlankNode() || isRepresentationItem(target) || isItemReifier(target) {
					return follow(target)
				}
				top, err := nodegroup.topPredicates.relation(node, predicate, target)
				if _, isPartOf := top.(lci.IsPartOf); err == nil && !isPartOf {
					imports[i] = append(imports[i], owner)
				}
				return err
			})
		}
		for node := range nodegroup.outsideNodes {
			owner, found := owners[node]
			if !found || owner == i || !nodegroups[owner].isGeometry() {
				continue
			}
			if nodegroup.copies(node, nodegroups[owner]) {
				if err := follow(node); err != nil {
					return nil, nil, err
				}
			}
		}
		for node := range nodegroup.outsideNodes {
			owner, found := owners[node]
			if !found || owner == i || !nodegroups[owner].isGeometry() {
				continue
			}
			// A reference to what the copies bring along is pointed at the copy, so it needs no import.
			if _, isCopied := copied[node]; isCopied {
				continue
			}
			needed, err := nodegroup.importsFor(node)
			if err != nil {
				return nil, nil, err
			}
			if needed {
				imports[i] = append(imports[i], owner)
			}
		}
	}

	// Tarjan's strongly connected components; each one becomes a single group.
	const unvisited = -1
	index := make([]int, len(nodegroups))
	low := make([]int, len(nodegroups))
	onStack := make([]bool, len(nodegroups))
	component := make([]int, len(nodegroups))
	for i := range index {
		index[i], component[i] = unvisited, i
	}
	var stack []int
	next := 0
	merged := false
	var visit func(int)
	visit = func(i int) {
		index[i], low[i] = next, next
		next++
		stack = append(stack, i)
		onStack[i] = true
		for _, j := range imports[i] {
			if index[j] == unvisited {
				visit(j)
				low[i] = min(low[i], low[j])
			} else if onStack[j] {
				low[i] = min(low[i], index[j])
			}
		}
		if low[i] != index[i] {
			return
		}
		var members []int
		for {
			j := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			onStack[j] = false
			members = append(members, j)
			if j == i {
				break
			}
		}
		if len(members) == 1 {
			return
		}
		merged = true
		// The member with the smallest ID stands for all, whatever order they were found in.
		sort.Slice(members, func(a, b int) bool {
			return nodegroups[members[a]].ID.String() < nodegroups[members[b]].ID.String()
		})
		for _, j := range members {
			component[j] = members[0]
		}
	}
	for i := range nodegroups {
		if nodegroups[i].isGeometry() && index[i] == unvisited {
			visit(i)
		}
	}
	if !merged {
		return nodegroups, owners, nil
	}

	ids := map[int][]string{}
	for i, target := range component {
		ids[target] = append(ids[target], nodegroups[i].ID.String())
		if target == i {
			continue
		}
		for node := range nodegroups[i].group {
			nodegroups[target].group[node] = struct{}{}
		}
		for node := range nodegroups[i].rootReferences {
			nodegroups[target].rootReferences[node] = struct{}{}
		}
		for node := range nodegroups[i].itemData {
			nodegroups[target].itemData[node] = struct{}{}
		}
	}
	kept := make([]nodeGroup, 0, len(nodegroups))
	namespace := uuid.NewSHA1(uuid.NameSpaceURL, []byte("filterextraction/geometry-contexts"))
	for i, target := range component {
		if target != i {
			continue
		}
		if len(ids[i]) > 1 {
			sort.Strings(ids[i])
			nodegroups[i].ID = uuid.NewSHA1(namespace, []byte(strings.Join(ids[i], " ")))
		}
		kept = append(kept, nodegroups[i])
	}
	return kept, groupOwners(kept), refreshOutsideNodes(kept)
}

// importsFor reports whether a node of g refers to target so that g's NamedGraph imports target's.
// A child that is partOf target is imported by target's NamedGraph, not the other way round.
func (g nodeGroup) importsFor(target sst.IBNode) (bool, error) {
	var needed bool
	err := target.ForAll(func(_ int, subject, predicate sst.IBNode, object sst.Term) error {
		if needed {
			return nil
		}
		if predicate == target {
			_, needed = g.group[subject]
			return nil
		}
		top, err := g.topPredicates.relation(subject, predicate, object)
		if err != nil {
			return err
		}
		_, isPartOf := top.(lci.IsPartOf)
		switch {
		case object == sst.Term(target) && !isPartOf:
			_, needed = g.group[subject]
		case subject == target && isPartOf:
			if parent, ok := object.(sst.IBNode); ok {
				_, needed = g.group[parent]
			}
		}
		return nil
	})
	return needed, err
}

// isContextData reports whether the context root itself references node, as it does its uncertainty.
func (g nodeGroup) isContextData(node sst.IBNode) bool {
	if _, referenced := g.rootReferences[node]; !referenced || !node.IsIRINode() {
		return false
	}
	switch vocabularyType(node).(type) {
	case rep.KindRepresentation, rep.KindGeometricRepresentationContext:
		return false
	default:
		return true
	}
}

// isItemReifier reports whether node reifies a Triple of a RepresentationItem, such as a transformation.
func isItemReifier(node sst.IBNode) bool {
	if !node.IsIRINode() {
		return false
	}
	for _, triple := range node.ReifiedTriples() {
		if subject, ok := triple.Subject().(sst.IBNode); ok && isRepresentationItem(subject) {
			return true
		}
	}
	return false
}

func isRepresentationItem(node sst.IBNode) bool {
	switch vocabularyType(node).(type) {
	case rep.KindRepresentationItem, rep.KindFoundedItem:
		return true
	default:
		return false
	}
}

// contextCopy holds what one consuming context copies of the geometry it shares, read from the Stage
// before any copy is written so that contexts can be read in parallel.
type contextCopy struct {
	target         *nodeGroup
	geometryGraphs map[sst.NamedGraph]*nodeGroup
	copies         []plannedCopy
	// Reuse copies within this context, never across consuming contexts.
	byOriginal map[sst.IBNode]copyRef
	byFragment map[string]int32
	// moved holds the shared Representations' relationships the copies take over from their originals.
	moved []movedTriple
}

type movedTriple struct {
	subject, predicate, object sst.IBNode
}

// copyRef is a Term kept as it is, or the index of a planned copy when term is nil.
type copyRef struct {
	term sst.Term
	copy int32
}

type plannedCopy struct {
	blank, collection, itemData bool
	fragment                    string
	members                     []copyRef
	predicates                  []sst.IBNode
	objects                     []copyRef
	created                     sst.IBNode
}

func newContextCopy(target *nodeGroup, geometryGraphs map[sst.NamedGraph]*nodeGroup) *contextCopy {
	return &contextCopy{
		target: target, geometryGraphs: geometryGraphs,
		byOriginal: map[sst.IBNode]copyRef{}, byFragment: map[string]int32{},
	}
}

// node plans the copy of an item's outgoing data and its Triples' Reifiers into the consuming context.
// IRI fragments stay unchanged, but the target NamedGraph gives each copy a new full IRI.
func (c *contextCopy) node(original sst.IBNode) (copyRef, error) {
	if ref, ok := c.byOriginal[original]; ok {
		return ref, nil
	}
	target := c.target.importedGraph
	if collection, ok := original.(sst.TermCollection); ok && original.IsTermCollection() {
		members := collection.Members()
		refs := make([]copyRef, len(members))
		for i, member := range members {
			ref, err := c.term(member)
			if err != nil {
				return copyRef{}, err
			}
			refs[i] = ref
		}
		// Planned after its members, so it is created after them.
		ref := c.add(plannedCopy{collection: true, members: refs})
		c.byOriginal[original] = ref
		return ref, nil
	}

	planned := plannedCopy{blank: original.IsBlankNode()}
	if !planned.blank {
		planned.fragment = original.Fragment()
		if existing := target.GetIRINodeByFragment(planned.fragment); existing != nil {
			c.byOriginal[original] = copyRef{term: existing}
			return c.byOriginal[original], nil
		}
		if i, ok := c.byFragment[planned.fragment]; ok {
			c.byOriginal[original] = copyRef{copy: i}
			return c.byOriginal[original], nil
		}
	}
	// A later consumer may copy this copy, and must recognise it as its owner did the original.
	if owner := c.geometryGraphs[original.OwningGraph()]; owner != nil {
		_, planned.itemData = owner.itemData[original]
	}
	// Register before following objects so repeated references reuse this copy.
	ref := c.add(planned)
	c.byOriginal[original] = ref
	if !planned.blank {
		c.byFragment[planned.fragment] = ref.copy
	}

	var reifiers, predicates []sst.IBNode
	var objects []copyRef
	shapes := c.target.topPredicates.copiedFor[original]
	err := original.ForAll(func(_ int, subject, predicate sst.IBNode, object sst.Term) error {
		if subject != original {
			if object == sst.Term(original) && predicate.Is(rdf.Subject) {
				reifiers = append(reifiers, subject)
			}
			return nil
		}
		// A shared Representation's copy relates only to the shapes of its own context, taking that relationship over.
		if shape, ok := object.(sst.IBNode); ok && shapes[shape] && plainShapeRelationship(predicate) {
			if shape.OwningGraph() != target {
				return nil
			}
			c.moved = append(c.moved, movedTriple{original, predicate, shape})
		}
		copied, err := c.term(object)
		if err != nil {
			return err
		}
		predicates = append(predicates, predicate)
		objects = append(objects, copied)
		return nil
	})
	if err != nil {
		return copyRef{}, err
	}
	c.copies[ref.copy].predicates, c.copies[ref.copy].objects = predicates, objects
	// Every context holding the node holds its Triples' Reifiers too, whatever its type and whoever owns the original.
	for _, reifier := range reifiers {
		ng := reifier.OwningGraph()
		if _, geometry := c.geometryGraphs[ng]; !geometry || ng == target {
			continue
		}
		if _, err := c.node(reifier); err != nil {
			return copyRef{}, err
		}
	}
	return ref, nil
}

func (c *contextCopy) term(term sst.Term) (copyRef, error) {
	if collection, ok := term.(sst.LiteralCollection); ok {
		// SST LiteralCollections belong to a single Triple and cannot be reused.
		members := make([]sst.Literal, collection.MemberCount())
		collection.ForMembers(func(i int, member sst.Literal) { members[i] = member })
		return copyRef{term: sst.NewLiteralCollection(members[0], members[1:]...)}, nil
	}
	node, ok := term.(sst.IBNode)
	if !ok {
		return copyRef{term: term}, nil
	}
	// Follow geometry into any other context: an owner points its references at its
	// own copies only on its turn, so stopping at its graph would depend on group order.
	ng := node.OwningGraph()
	owner, geometry := c.geometryGraphs[ng]
	if !geometry || ng == c.target.importedGraph {
		return copyRef{term: term}, nil
	}
	if _, itemData := owner.itemData[node]; !itemData && !node.IsBlankNode() && !isRepresentationItem(node) && !isItemReifier(node) {
		return copyRef{term: term}, nil
	}
	return c.node(node)
}

func (c *contextCopy) add(planned plannedCopy) copyRef {
	c.copies = append(c.copies, planned)
	return copyRef{copy: int32(len(c.copies) - 1)}
}

func (c *contextCopy) resolve(ref copyRef) sst.Term {
	if ref.term != nil {
		return ref.term
	}
	return c.copies[ref.copy].created
}

// write creates the planned copies, then adds all their Triples in one call, which sizes every copy
// for its own Triples and for those that name it.
func (c *contextCopy) write() {
	target := c.target.importedGraph
	for i := range c.copies {
		planned := &c.copies[i]
		switch {
		case planned.collection:
			members := make([]sst.Term, len(planned.members))
			for j, member := range planned.members {
				members[j] = c.resolve(member)
			}
			planned.created = target.CreateCollection(members...).(sst.IBNode)
		case planned.blank:
			planned.created = target.CreateBlankNode()
		default:
			planned.created = target.CreateIRINode(planned.fragment)
		}
	}
	var subjects, predicates []sst.IBNode
	var objects []sst.Term
	for i := range c.copies {
		planned := &c.copies[i]
		for j, object := range planned.objects {
			subjects = append(subjects, planned.created)
			predicates = append(predicates, planned.predicates[j])
			objects = append(objects, c.resolve(object))
		}
		// An empty collection copies to rdf:nil, which no group owns.
		if planned.created.OwningGraph() == target {
			c.target.group[planned.created] = struct{}{}
		}
		if planned.itemData {
			c.target.itemData[planned.created] = struct{}{}
		}
	}
	sst.AddTriples(subjects, predicates, objects)
}

func (c *contextCopy) replacements() map[sst.IBNode]sst.IBNode {
	replacements := make(map[sst.IBNode]sst.IBNode, len(c.byOriginal))
	for original, ref := range c.byOriginal {
		replacements[original] = c.resolve(ref).(sst.IBNode)
	}
	return replacements
}

// contextBatch is how many consuming contexts are read in parallel before they are written; 0 means
// GOMAXPROCS. Tests set it to 1 to copy one context at a time.
var contextBatch = 0

func applyGeometryDuplicates(nodegroups []nodeGroup) error {
	geometryGraphs := map[sst.NamedGraph]*nodeGroup{}
	var targets []int
	for i := range nodegroups {
		if nodegroups[i].isGeometry() {
			geometryGraphs[nodegroups[i].importedGraph] = &nodegroups[i]
		}
		if len(nodegroups[i].duplicates) != 0 {
			targets = append(targets, i)
		}
	}
	batch := contextBatch
	if batch <= 0 {
		batch = runtime.GOMAXPROCS(0)
	}
	// Only a batch's plans are held at once; each context is written and re-pointed before the next batch is read.
	for from := 0; from < len(targets); from += batch {
		copies := make([]*contextCopy, min(batch, len(targets)-from))
		for i := range copies {
			copies[i] = newContextCopy(&nodegroups[targets[from+i]], geometryGraphs)
		}
		if err := inParallel(len(copies), len(copies), func(_, start, end int) error {
			for _, c := range copies[start:end] {
				for _, original := range c.target.duplicates {
					if _, err := c.node(original); err != nil {
						return err
					}
				}
			}
			return nil
		}); err != nil {
			return err
		}
		for _, c := range copies {
			c.write()
			for _, moved := range c.moved {
				moved.subject.ForDelete(func(_ int, subject, predicate sst.IBNode, object sst.Term) bool {
					return subject == moved.subject && predicate == moved.predicate && object == sst.Term(moved.object)
				})
			}
			rewriteGeometryReferences(c.target, c.replacements())
		}
	}
	return refreshOutsideNodes(nodegroups)
}

func rewriteGeometryReferences(group *nodeGroup, replacements map[sst.IBNode]sst.IBNode) {
	sst.ReplaceObjects(group.members(), func(_, _, object sst.IBNode) sst.IBNode {
		return replacements[object]
	})
}

// assignRelationshipOwners keeps local predicates and Reifiers with their subjects.
// If no common owner can be resolved, its existing ownership stays unchanged.
// Relationship nodes can themselves be subjects of other relationships, so resolve
// those ownership chains before changing any group's membership.
func assignRelationshipOwners(
	graph sst.NamedGraph,
	nodegroups []nodeGroup,
	predicateUsages map[sst.IBNode]map[sst.IBNode]struct{},
	owners map[sst.IBNode]int,
) error {
	subjectUsages := make(map[sst.IBNode]map[sst.IBNode]struct{}, len(predicateUsages))
	for node, subjects := range predicateUsages {
		subjectUsages[node] = subjects
	}
	if err := graph.ForAllIBNodes(func(node sst.IBNode) error {
		if triples := node.ReifiedTriples(); len(triples) != 0 {
			subjects := map[sst.IBNode]struct{}{}
			for _, triple := range triples {
				if subject, ok := triple.Subject().(sst.IBNode); ok {
					subjects[subject] = struct{}{}
				}
			}
			subjectUsages[node] = subjects
		}
		return nil
	}); err != nil {
		return err
	}

	resolvedOwners := make(map[sst.IBNode]int)
	resolving := make(map[sst.IBNode]struct{})
	var resolveOwner func(sst.IBNode) (int, bool)
	resolveOwner = func(node sst.IBNode) (int, bool) {
		if owner, found := resolvedOwners[node]; found {
			return owner, true
		}
		if _, found := resolving[node]; found {
			return 0, false
		}
		resolving[node] = struct{}{}
		defer delete(resolving, node)

		owner := -1 // -1 means the subject remains in the source graph.
		ownerSet := false
		subjects := subjectUsages[node]
		for subject := range subjects {
			candidate, found := owners[subject]
			_, isRelationship := subjectUsages[subject]
			if isRelationship {
				candidate, found = resolveOwner(subject)
			} else if !found {
				candidate = -1
				found = true
			}
			if !found || ownerSet && candidate != owner {
				return 0, false
			}
			owner = candidate
			ownerSet = true
		}
		if !ownerSet {
			return 0, false
		}
		resolvedOwners[node] = owner
		return owner, true
	}

	for node := range subjectUsages {
		resolveOwner(node)
	}

	lost := map[int]bool{}
	gained := map[int][]sst.IBNode{}
	for node, owner := range resolvedOwners {
		current, found := owners[node]
		if found && current == owner {
			continue
		}
		if found {
			delete(nodegroups[current].group, node)
			delete(owners, node)
			lost[current] = true
		}
		if owner >= 0 {
			nodegroups[owner].group[node] = struct{}{}
			owners[node] = owner
			gained[owner] = append(gained[owner], node)
		}
	}
	// What a lost member alone referred to leaves outsideNodes, which only a full refresh tells;
	// a gained member only leaves outsideNodes itself and adds its own references.
	for i := range nodegroups {
		group := &nodegroups[i]
		if lost[i] {
			if err := refreshGroupOutsideNodes(group); err != nil {
				return err
			}
			continue
		}
		for _, node := range gained[i] {
			delete(group.outsideNodes, node)
		}
		for _, node := range gained[i] {
			if err := collectOutsideNodes(*group, node); err != nil {
				return err
			}
		}
		if err := closeItemData(*group); err != nil {
			return err
		}
	}
	return nil
}

// rejectCyclicAssemblies fails with the Parts of one cycle, named alike whatever the group order.
func rejectCyclicAssemblies(nodegroups []nodeGroup, owners map[sst.IBNode]int) error {
	names := make([]string, len(nodegroups))
	uses := make([][]int, len(nodegroups))
	var through map[sst.IBNode][]sst.IBNode
	if len(nodegroups) > 0 && nodegroups[0].search != nil {
		through = nodegroups[0].search.throughDesigns
	}
	for i, group := range nodegroups {
		names[i] = partName(group.rootNode)
	}
	for i, group := range nodegroups {
		for node := range group.group {
			if _, ok := vocabularyType(node).(sso.KindSingleOccurrence); !ok {
				continue
			}
			for _, definition := range node.GetObjects(lci.IsDefinedBy) {
				part, ok := definition.(sst.IBNode)
				if !ok {
					continue
				}
				if used, found := owners[part]; found && used != i && nodegroups[used].rootNode == part {
					uses[i] = append(uses[i], used)
				}
			}
			for _, part := range through[node] {
				// A retained Part's design is not imported, so closes no import cycle.
				if used, found := owners[part]; found && used != i && nodegroups[used].rootNode == part &&
					!nodegroups[used].retainInSource {
					uses[i] = append(uses[i], used)
				}
			}
		}
		sort.Slice(uses[i], func(a, b int) bool { return names[uses[i][a]] < names[uses[i][b]] })
	}
	order := make([]int, len(nodegroups))
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(a, b int) bool { return names[order[a]] < names[order[b]] })

	const unvisited, onPath, done = 0, 1, 2
	state := make([]int, len(nodegroups))
	var path []int
	var visit func(int) []int
	visit = func(i int) []int {
		state[i] = onPath
		path = append(path, i)
		for _, used := range uses[i] {
			switch state[used] {
			case onPath:
				for start := range path {
					if path[start] == used {
						return path[start:]
					}
				}
			case unvisited:
				if cycle := visit(used); cycle != nil {
					return cycle
				}
			}
		}
		state[i] = done
		path = path[:len(path)-1]
		return nil
	}
	for _, i := range order {
		if state[i] != unvisited {
			continue
		}
		if cycle := visit(i); cycle != nil {
			parts := make([]string, 0, len(cycle)+1)
			for _, member := range append(cycle, cycle[0]) {
				parts = append(parts, names[member])
			}
			return fmt.Errorf("%w: %s", ErrCyclicAssembly, strings.Join(parts, " contains "))
		}
	}
	return nil
}

// partName prefers the Part's id, which a reader of the source file recognises.
func partName(part sst.IBNode) string {
	for _, id := range part.GetObjects(sso.ID) {
		if literal, ok := id.(sst.Literal); ok {
			if name := fmt.Sprint(literal); name != "" {
				return name
			}
		}
	}
	if part.IsBlankNode() {
		return part.ID().String()
	}
	return part.IRI().String()
}

func validateTargetGraphs(graph sst.NamedGraph, nodegroups []nodeGroup) error {
	seen := make(map[uuid.UUID]struct{}, len(nodegroups))
	for _, nodegroup := range nodegroups {
		if nodegroup.retainInSource {
			continue
		}
		if _, found := seen[nodegroup.ID]; found {
			return fmt.Errorf("target NamedGraph %s is planned more than once", nodegroup.ID.URN())
		}
		seen[nodegroup.ID] = struct{}{}

		iri := sst.IRI(nodegroup.ID.URN())
		if graph.Stage().NamedGraph(iri) != nil || graph.Stage().ReferencedGraph(iri) != nil {
			return fmt.Errorf("target NamedGraph %s already exists", iri)
		}
	}
	return nil
}

// ExtractImportedGraphs separates planned groups without moving data during discovery.
// Use groups and predicate usages collected from the same, unchanged source graph.
// Errors after movement starts do not roll back the Stage; discard it on failure.
func ExtractImportedGraphs(
	graph sst.NamedGraph,
	nodegroups []nodeGroup,
	predicateUsages map[sst.IBNode]map[sst.IBNode]struct{},
) error {
	// Step 1: Complete node and predicate ownership, join contexts that depend on each other, then plan geometry copies.
	// No data moves yet: discovery still needs each node's original OwningGraph.
	owners, err := planNodeGroups(graph, nodegroups)
	if err != nil {
		return err
	}
	if err := assignRelationshipOwners(graph, nodegroups, predicateUsages, owners); err != nil {
		return err
	}
	if err := lendContexts(nodegroups, owners); err != nil {
		return err
	}
	nodegroups, owners, err = mergeDependentContexts(nodegroups, owners)
	if err != nil {
		return err
	}
	if err := planGeometryDuplicates(nodegroups, owners); err != nil {
		return err
	}

	// Step 2: Choose groups to retain in the source and validate target graph IDs.
	// Keep semantic root Parts and PDM groups with no incoming group references.
	// Reject duplicate or already-existing targets before moving any data.
	referencedGroups := map[int]bool{}
	for _, group := range nodegroups {
		for node := range group.outsideNodes {
			if owner, found := owners[node]; found {
				referencedGroups[owner] = true
			}
		}
	}
	hasPDMGroups := false
	for i := range nodegroups {
		nodegroup := &nodegroups[i]
		if !nodegroup.isGeometry() {
			hasPDMGroups = true
			nodegroup.retainInSource = nodegroup.retainInSource || !referencedGroups[i]
		}
	}
	releaseDesignedParts(nodegroups, owners)
	hasRetainedGroup := false
	for _, nodegroup := range nodegroups {
		hasRetainedGroup = hasRetainedGroup || nodegroup.retainInSource
	}
	if err := validateTargetGraphs(graph, nodegroups); err != nil {
		return err
	}
	if err := rejectCyclicAssemblies(nodegroups, owners); err != nil {
		return err
	}

	// Step 3: Create each target NamedGraph and move its planned nodes once.
	// Retained groups stay in the source. With no retained group, the root imports
	// PDM groups directly, or all geometry groups for geometry-only input.
	for i := range nodegroups {
		nodegroup := &nodegroups[i]
		if nodegroup.retainInSource {
			// Retained Parts and metadata use the source as their final NamedGraph.
			// They remain in the plan so step 5 also adds their dependency imports.
			nodegroup.importedGraph = graph
			continue
		}

		currentNodeGroupNG := graph.Stage().CreateNamedGraph(sst.IRI(nodegroup.ID.URN()))

		if !hasRetainedGroup && (!nodegroup.isGeometry() || !hasPDMGroups) {
			if err := graph.AddImport(currentNodeGroupNG); err != nil {
				return fmt.Errorf(
					"add import from %s to %s: %w",
					graph.IRI(), currentNodeGroupNG.IRI(), err,
				)
			}
		}

		nodegroup.importedGraph = currentNodeGroupNG

		currentNodeGroupNG.MoveIBNodes(nodegroup.members())
	}

	// Step 4: Copy shared items, their Reifiers, and shared item and context data into consuming contexts.
	// Each original stays with its planned owner. Rewrite consumers' references to
	// their local copies, then rebuild outsideNodes for the remaining dependencies.
	if err := applyGeometryDuplicates(nodegroups); err != nil {
		return err
	}

	// Step 5: Add imports for the remaining cross-group dependencies, including
	// Part-to-Part, Part-to-geometry, and assembly-to-child geometry references.
	// Skip imports back to the Dataset root; report other import cycles as errors.
	for _, nodegroup := range nodegroups {
		for outsideNode := range nodegroup.outsideNodes {
			ng := outsideNode.OwningGraph()
			// Root metadata is already in the Dataset; importing the root back from
			// a descendant would create a cycle once the root imports that descendant.
			if ng == nil || ng.IsReferenced() || ng == graph || ng == nodegroup.importedGraph {
				continue
			}
			err := nodegroup.importedGraph.AddImport(ng)
			if errors.Is(err, sst.ErrNamedGraphAlreadyImported) {
				continue
			}
			if err != nil {
				return fmt.Errorf(
					"add import from %s to %s: %w",
					nodegroup.importedGraph.IRI(), ng.IRI(), err,
				)
			}
		}
	}

	// Step 6: A Dataset is the root's import closure, so the root imports every extracted
	// NamedGraph nothing else imports, such as contexts STEP reaches only inversely.
	imported := map[sst.NamedGraph]bool{}
	for _, ng := range graph.Stage().NamedGraphs() {
		for _, dependency := range ng.DirectImports() {
			imported[dependency] = true
		}
	}
	for _, group := range nodegroups {
		ng := group.importedGraph
		if ng == graph || imported[ng] {
			continue
		}
		if err := graph.AddImport(ng); err != nil {
			return fmt.Errorf("add import from %s to %s: %w", graph.IRI(), ng.IRI(), err)
		}
		imported[ng] = true
	}

	// Step 7: Check that every planned NamedGraph is reachable from the Dataset root.
	// Follow direct and indirect imports; reject any extracted graph a checkout
	// would omit. This validates reachability, not individual RDF references.
	reachable := map[sst.NamedGraph]bool{}
	pending := []sst.NamedGraph{graph}
	for len(pending) != 0 {
		ng := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if !reachable[ng] {
			reachable[ng] = true
			pending = append(pending, ng.DirectImports()...)
		}
	}
	for _, group := range nodegroups {
		if !reachable[group.importedGraph] {
			return fmt.Errorf(
				"filterextraction invariant broken: extracted NamedGraph %s is unreachable from Dataset root %s",
				group.importedGraph.IRI(), graph.IRI(),
			)
		}
	}
	return nil
}

// collectOutsideNodes serves ownership planning first, then import construction.
// For child partOf parent, the RDF Triple stays on the child, but the import goes
// from parent to child, just as it does for parent hasPart child.
func collectOutsideNodes(group nodeGroup, ib sst.IBNode) error {
	moved := group.importedGraph != nil
	// A moved group owns exactly what its NamedGraph holds; retained groups share theirs with what no group owns.
	ownedByGraph := moved && !group.retainInSource
	addOutside := func(node sst.IBNode) {
		ng := node.OwningGraph()
		if ng == nil || ng.IsReferenced() {
			return
		}
		if ownedByGraph {
			if ng != group.importedGraph {
				group.outsideNodes[node] = struct{}{}
			}
			return
		}
		if _, found := group.group[node]; !found {
			group.outsideNodes[node] = struct{}{}
		}
	}
	collectItemData := group.collectsItemData()
	// What a blank node or an item names is item data whatever the predicate; so is a Representation's item.
	var itemSubject, representation bool
	if collectItemData {
		itemSubject = ib.IsBlankNode() || isRepresentationItem(ib)
		_, representation = vocabularyType(ib).(rep.KindRepresentation)
	}

	return ib.ForAll(func(_ int, s, p sst.IBNode, o sst.Term) error {
		top, err := group.topPredicates.relation(s, p, o)
		if err != nil {
			return err
		}
		_, isPartOf := top.(lci.IsPartOf)
		if s != ib {
			if isPartOf && o == ib {
				addOutside(s)
			}
			return nil
		}
		addOutside(p)
		// Planning needs every reference to assign ownership. Once moved, partOf
		// supplies the parent's dependency above, not a child-to-parent import.
		if moved && isPartOf {
			return nil
		}
		if node, ok := o.(sst.IBNode); ok {
			addOutside(node)
			if collectItemData && referencesItemData(group, ib, p, itemSubject, representation) && group.recordsItemData(node) {
				group.itemData[node] = struct{}{}
			}
		}
		return nil
	})
}

// recordsItemData leaves out what is never copied, and items, which every item data check accepts by type anyway.
func (g nodeGroup) recordsItemData(node sst.IBNode) bool {
	switch vocabularyType(node).(type) {
	case rep.KindRepresentation, rep.KindRepresentationContext:
		return false
	case rep.KindRepresentationMap:
		_, placed := g.placedMaps[node]
		return !placed
	case rep.KindRepresentationItem, rep.KindFoundedItem:
		return false
	default:
		return true
	}
}

// neverCopied names what stays a dependency between NamedGraphs, so what refers to it never founds it.
func (g nodeGroup) neverCopied(node sst.IBNode) bool {
	switch vocabularyType(node).(type) {
	case rep.KindRepresentation, rep.KindRepresentationContext:
		return true
	case rep.KindRepresentationMap:
		_, placed := g.placedMaps[node]
		return placed
	default:
		return false
	}
}

// referencesItemData reports whether what subject names through predicate belongs to the geometry as an item does.
func referencesItemData(group nodeGroup, subject, predicate sst.IBNode, itemSubject, representation bool) bool {
	if itemSubject {
		return true
	}
	if _, data := group.itemData[subject]; data {
		return true
	}
	return representation && predicate.Is(rep.Item)
}

// commitData merges into the existing default Branch when the Dataset already
// exists, allowing repeated imports into the same Repository.
func commitData(sourceGraph sst.NamedGraph, targetRepository sst.Repository) error {
	if sourceGraph == nil {
		return errors.New("commit extraction: source NamedGraph is nil")
	}
	if targetRepository == nil {
		return errors.New("commit extraction: Repository is nil")
	}

	sourceIRI := sourceGraph.IRI()
	dataset, err := targetRepository.Dataset(context.TODO(), sourceIRI)
	var targetStage sst.Stage
	switch {
	case errors.Is(err, sst.ErrDatasetNotFound):
		targetStage = targetRepository.OpenStage(sst.DefaultTriplexMode)
	case err != nil:
		return fmt.Errorf("open target Dataset %s: %w", sourceIRI, err)
	default:
		targetStage, err = dataset.CheckoutBranch(context.TODO(), sst.DefaultBranch, sst.DefaultTriplexMode)
		if err != nil {
			return fmt.Errorf("checkout target Dataset %s: %w", sourceIRI, err)
		}
	}
	defer targetStage.Close()

	if _, err := targetStage.MoveAndMerge(context.TODO(), sourceGraph.Stage()); err != nil {
		return fmt.Errorf("merge extracted Dataset %s: %w", sourceIRI, err)
	}
	if _, _, err := targetStage.Commit(
		context.TODO(),
		fmt.Sprintf("filtered graph %s", sourceIRI),
		sst.DefaultBranch,
	); err != nil {
		return fmt.Errorf("commit extracted Dataset %s: %w", sourceIRI, err)
	}
	return nil
}

// Run processes the Turtle files at path and commits each extracted Dataset to repo.
func Run(repo sst.Repository, path string) error {
	if repo == nil {
		return errors.New("filter extraction: Repository is nil")
	}
	return filepath.WalkDir(path, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && strings.HasPrefix(d.Name(), "_") {
			return filepath.SkipDir
		}
		if !d.IsDir() && !strings.HasPrefix(d.Name(), "_") && strings.HasSuffix(d.Name(), ".ttl") {
			return processFile(repo, path)
		}
		return nil
	})
}

func processFile(repo sst.Repository, path string) (err error) {
	sst.GlobalLogger.Debug("filterextract processing file", zap.String("path", path))
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close %s: %w", path, closeErr))
		}
	}()

	stage, err := sst.RdfRead(bufio.NewReader(file), sst.RdfFormatTurtle, sst.StrictHandler, sst.DefaultTriplexMode)
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	defer stage.Close()
	graphs := stage.NamedGraphs()
	if len(graphs) != 1 {
		return fmt.Errorf("read %s: expected exactly one local NamedGraph, got %d", path, len(graphs))
	}
	graph := graphs[0]

	predicateUsages, err := CollectNodeAsPredicateUsages(graph)
	if err != nil {
		return fmt.Errorf("collect predicate usages for %s: %w", path, err)
	}
	groups, err := SearchRootNodes(graph)
	if err != nil {
		return fmt.Errorf("search extraction roots for %s: %w", path, err)
	}
	if err := ExtractImportedGraphs(graph, groups, predicateUsages); err != nil {
		return fmt.Errorf("extract %s: %w", path, err)
	}
	if err := commitData(graph, repo); err != nil {
		return fmt.Errorf("commit extraction for %s: %w", path, err)
	}
	return nil
}
