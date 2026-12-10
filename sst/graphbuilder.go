// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"errors"
	"strconv"
	"strings"
)

// ErrGraphBuilderForeignTriples reports another local NamedGraph with Triples naming the NamedGraph's
// nodes, which a GraphBuilder cannot carry over.
var ErrGraphBuilderForeignTriples = errors.New("GraphBuilder: another local NamedGraph has Triples naming the NamedGraph's nodes")

// GraphBuilder replaces the content of a local NamedGraph, writing every node's Triplexes once,
// into a window of its final size.
//
// Add and CreateCollection collect Triples in plain slices. Build then counts each node's
// Triples and the references it receives, allocates the NamedGraph's Triplex storage once and
// fills it, so that no window grows, moves or keeps holes.
//
// The new content replaces the old one entirely. The nodes passed to Keep and the collections made
// by CreateCollection stay in the NamedGraph, keep their identity and lose their previous Triples.
// Every other node of the NamedGraph leaves it at Build, and an added Triple naming one is dropped,
// as deleting the node would drop it. A node that left still answers queries about its previous
// Triples, so that data the new content is derived from can be read to the end, but it can no
// longer be modified, belongs to no Stage, and is no longer found through the NamedGraph.
//
// A GraphBuilder is not safe for concurrent use. The NamedGraph must not be modified between
// NewGraphBuilder and Build, except by creating nodes without types; their Triples go through Add.
type GraphBuilder struct {
	g           *namedGraph
	nodes       []builderNode
	collections []*ibNodeUuid
	dedup       map[int32]map[builderKey]struct{}
	lastNode    *ibNode
	lastIdx     int32
	rdfFirst    *ibNode
	built       bool
}

type builderNode struct {
	node    *ibNode
	triples []builderTriplex
	kept    bool
	limit   triplexOffset // the node's readTriplexLimit before the builder took it over
}

// builderTriplex is a Subject Triplex with the builder indexes of its object and predicate:
// an index for a node of the NamedGraph, or one of the negative values below.
type builderTriplex struct {
	triplex
	object, predicate int32
}

const (
	builderOutside     = -1 // a predicate of another NamedGraph, or an object that is no node
	builderForeignNode = -2 // an object node of another NamedGraph
)

// builderKey identifies a Triple by the equality triplexesEqual applies.
type builderKey struct {
	p, node, typ *ibNode
	value        string
	collection   bool
}

// A node's Triples are compared one by one up to this count; beyond it a map takes over.
const builderDedupScanLimit = 16

// NewGraphBuilder returns a GraphBuilder that replaces the content of graph.
func NewGraphBuilder(graph NamedGraph) *GraphBuilder {
	g := graph.(*namedGraph)
	if err := g.assertAccess(); err != nil {
		panic(err)
	}
	if g.IsReferenced() {
		panic(ErrNodeNotModifiable)
	}
	// Most nodes of the NamedGraph usually stay, so its node count sizes the node list.
	return &GraphBuilder{g: g, lastIdx: -1, nodes: make([]builderNode, 0, len(g.stringNodes)+len(g.uuidNodes))}
}

// Keep makes node, a node of the NamedGraph, stay in it. An existing TermCollection kept this way
// loses its members.
func (b *GraphBuilder) Keep(node IBNode) {
	b.assertOpen()
	idx := b.register(b.ownNode(node))
	b.nodes[idx].kept = true
}

// Add adds the Triple (s, predicate, object), where s is a node of the NamedGraph. Predicates and
// objects are given as for IBNode.AddStatement. It reports false, adding nothing, if the Triple
// was added before.
func (b *GraphBuilder) Add(s IBNode, predicate Node, object Term) bool {
	b.assertOpen()
	subject := b.ownNode(s)
	p, o := subject.fromStatementPredObj(predicate, object)
	if p == nil {
		panic(ErrTriplePredicateNotSet)
	}
	if o == nil {
		panic(ErrTripleObjectNotSet)
	}
	if p.isVocabularyElement(rdfFirst) {
		panic(ErrCannotSetCollectionMemberPredicate)
	}
	idx := b.subjectIndex(subject)
	tx := b.triplexFor(p, o)
	if b.contains(idx, tx) {
		return false
	}
	b.append(idx, tx)
	return true
}

// CreateCollection returns a new TermCollection of the NamedGraph with the given members; it joins
// the NamedGraph at Build. Without members it returns rdf:nil, as NamedGraph.CreateCollection does.
func (b *GraphBuilder) CreateCollection(members ...Term) TermCollection {
	b.assertOpen()
	if len(members) == 0 {
		nilNode, err := b.g.stage.IBNodeByVocabulary(rdfNil)
		if err != nil {
			panic(err)
		}
		return nilNode.(*ibNode)
	}
	d := newUuidNode(b.g, newNodeID(), &termCollectionResourceType.ibNode, blankNodeType|uuidNode)
	b.collections = append(b.collections, d)
	idx := b.register(&d.ibNode)
	b.nodes[idx].kept = true
	first := b.collectionMemberPredicate()
	for _, member := range members {
		_, o := d.fromStatementPredObj(nil, member)
		if o == nil {
			panic(ErrTripleObjectNotSet)
		}
		b.append(idx, b.triplexFor(first, o))
	}
	return &d.ibNode
}

// ForTriples calls f for every Triple added so far with subject s, in the order added, including
// those Build will drop.
func (b *GraphBuilder) ForTriples(s IBNode, f func(predicate IBNode, object Term)) {
	b.assertOpen()
	idx, found := b.indexOf(s.(*ibNode))
	if !found {
		return
	}
	for _, tx := range b.nodes[idx].triples {
		f(tx.p, triplexToObject(tx.triplex))
	}
}

// Objects returns the objects of the Triples added so far with subject s and the given predicate.
func (b *GraphBuilder) Objects(s IBNode, predicate Node) []Term {
	b.assertOpen()
	idx, found := b.indexOf(s.(*ibNode))
	if !found {
		return nil
	}
	n := &b.nodes[idx]
	p, _ := n.node.fromStatementPredObj(predicate, nil)
	var objects []Term
	for _, tx := range n.triples {
		if tx.p == p {
			objects = append(objects, triplexToObject(tx.triplex))
		}
	}
	return objects
}

func (b *GraphBuilder) assertOpen() {
	if b.built {
		panic(errors.New("GraphBuilder: already built"))
	}
}

func (b *GraphBuilder) ownNode(node IBNode) *ibNode {
	n := node.(*ibNode)
	if n.ng != b.g {
		panic(ErrStagesAreNotTheSame)
	}
	return n
}

// While the builder collects, a node's index in b.nodes lives in its readTriplexLimit, which
// only an SST reader uses and which Build sets to the window end, as the reader does.
func (b *GraphBuilder) indexOf(n *ibNode) (int32, bool) {
	idx := n.readTriplexLimit
	return int32(idx), int(idx) < len(b.nodes) && b.nodes[idx].node == n
}

func (b *GraphBuilder) register(n *ibNode) int32 {
	if idx, found := b.indexOf(n); found {
		return idx
	}
	idx := int32(len(b.nodes))
	b.nodes = append(b.nodes, builderNode{node: n, limit: n.readTriplexLimit})
	n.readTriplexLimit = triplexOffset(idx)
	return idx
}

// subjectIndex registers n; consecutive Triples of one subject skip the lookup.
func (b *GraphBuilder) subjectIndex(n *ibNode) int32 {
	if n != b.lastNode {
		b.lastNode, b.lastIdx = n, b.register(n)
	}
	return b.lastIdx
}

func (b *GraphBuilder) collectionMemberPredicate() *ibNode {
	if b.rdfFirst == nil {
		rdfGraph := b.g.stage.referencedGraphByURI(rdfFirst.Vocabulary.BaseIRI)
		first := rdfGraph.GetIRINodeByFragment(rdfFirst.Name)
		if first == nil {
			first = rdfGraph.CreateIRINode(rdfFirst.Name)
		}
		b.rdfFirst = first.(*ibNode)
	}
	return b.rdfFirst
}

func (b *GraphBuilder) triplexFor(p *ibNode, object Term) builderTriplex {
	if p.ng != &staticRdfGraph && p.ng.stage != b.g.stage {
		panic(ErrStagesAreNotTheSame)
	}
	tx := builderTriplex{triplex: triplex{p: p}, object: builderOutside, predicate: builderOutside}
	if p.ng == b.g {
		tx.predicate = b.register(p)
	}
	switch object.TermKind() {
	case TermKindIBNode, TermKindTermCollection:
		var o *ibNode
		switch v := object.(type) {
		case *ibNode:
			o = v
		case *ibNodeUuid:
			o = &v.ibNode
		case *ibNodeString:
			o = &v.ibNode
		default:
			panicf("unexpected node type %T", object)
		}
		if !o.isPredefinedIBNode() && o.ng.stage != b.g.stage {
			panic(ErrStagesAreNotTheSame)
		}
		tx.t = &o.typedResource
		if o.ng == b.g {
			tx.object = b.register(o)
		} else {
			tx.object = builderForeignNode
		}
	case TermKindLiteral:
		tx.t = &objectToLiteral(object.(Literal)).typedResource
	case TermKindLiteralCollection:
		tx.t = &object.(*literalCollection).typedResource
	default:
		panicf("unexpected term kind %v", object.TermKind())
	}
	return tx
}

func (b *GraphBuilder) append(idx int32, tx builderTriplex) {
	n := &b.nodes[idx]
	n.triples = append(n.triples, tx)
	if seen := b.dedup[idx]; seen != nil {
		seen[builderKeyOf(tx.triplex)] = struct{}{}
	}
}

func (b *GraphBuilder) contains(idx int32, tx builderTriplex) bool {
	triples := b.nodes[idx].triples
	if len(triples) < builderDedupScanLimit {
		for _, existing := range triples {
			if triplexesEqual(existing.triplex, tx.triplex, false) {
				return true
			}
		}
		return false
	}
	seen := b.dedup[idx]
	if seen == nil {
		if b.dedup == nil {
			b.dedup = make(map[int32]map[builderKey]struct{})
		}
		seen = make(map[builderKey]struct{}, 2*len(triples))
		for _, existing := range triples {
			if !existing.p.isVocabularyElement(rdfFirst) {
				seen[builderKeyOf(existing.triplex)] = struct{}{}
			}
		}
		b.dedup[idx] = seen
	}
	_, found := seen[builderKeyOf(tx.triplex)]
	return found
}

func builderKeyOf(tx triplex) builderKey {
	key := builderKey{p: tx.p}
	switch resourceTypeRecursive(tx.t) {
	case resourceTypeIBNode:
		key.node = tx.t.asIBNode()
	case resourceTypeLiteral:
		key.typ, key.value = tx.t.typeOf, tx.t.asLiteral().value
	case resourceTypeLiteralCollection:
		c := tx.t.asLiteralCollection()
		var members strings.Builder
		for _, m := range c.members {
			members.WriteString(strconv.Itoa(len(m)))
			members.WriteByte(':')
			members.WriteString(m)
		}
		key.typ, key.node, key.value, key.collection = tx.t.typeOf, c.dataType, members.String(), true
	}
	return key
}

// ibNodeFlagBuilderKept marks, during Build, the nodes the builder writes.
const ibNodeFlagBuilderKept ibNodeFlag = 1 << 4

// Build replaces the NamedGraph's content with the added Triples. The GraphBuilder cannot be used
// afterwards. On ErrGraphBuilderForeignTriples the NamedGraph is left as it was.
func (b *GraphBuilder) Build() error {
	b.assertOpen()
	b.built = true
	g := b.g
	for i := range b.nodes {
		if b.nodes[i].kept {
			b.nodes[i].node.flags |= ibNodeFlagBuilderKept
		}
	}
	defer func() {
		for i := range b.nodes {
			b.nodes[i].node.flags &^= ibNodeFlagBuilderKept
		}
	}()

	oldNodes, peers, err := b.collectOldNodes()
	if err != nil {
		for i := range b.nodes {
			b.nodes[i].node.readTriplexLimit = b.nodes[i].limit
		}
		return err
	}
	for _, d := range b.collections {
		g.uuidNodes[d.id] = d
	}
	b.dropTriplesNamingLeavers()
	derived := b.countTriplexes()

	// Other NamedGraphs drop the Triplexes indexing the old content and make room for the new.
	for _, rg := range g.stage.referencedGraphs {
		if derived.receives[rg] || rg.triplexStorage != nil {
			compactReferencedGraph(rg, g, derived.foreign)
		}
	}
	purgeLocalPeers(g, peers)

	b.detach(oldNodes)

	// Give every node its window, then write Subject Triplexes before the derived ones.
	storage := make([]triplex, derived.total)
	g.triplexStorage, g.triplexKinds = storage, make([]uint, derived.total>>triplexKindShiftOffset+1)
	offset := triplexOffset(0)
	for i := range b.nodes {
		n := b.nodes[i].node
		n.triplexStart, n.triplexEnd = offset, offset
		offset += triplexOffset(derived.sizes[i])
		n.readTriplexLimit = offset
		if n.typeOf != &termCollectionResourceType.ibNode {
			n.typeOf = nil
		}
	}
	for i := range b.nodes {
		n := b.nodes[i].node
		for _, tx := range b.nodes[i].triples {
			storage[n.triplexEnd] = tx.triplex
			n.triplexEnd++
			if tx.object != builderOutside {
				indexIBNodeVocabulary(n, tx.p, tx.t.asIBNode())
			}
		}
	}
	for i := range b.nodes {
		n := b.nodes[i].node
		for _, tx := range b.nodes[i].triples {
			if derived.objects && tx.object != builderOutside {
				if tx.object >= 0 {
					writeBuilderTriplex(b.nodes[tx.object].node, triplex{p: tx.p, t: &n.typedResource}, objectTriplexKind)
				} else if o := tx.t.asIBNode(); !o.isPredefinedIBNode() {
					writeForeignTriplex(o, triplex{p: tx.p, t: &n.typedResource}, objectTriplexKind)
				}
			}
			if tx.predicate >= 0 {
				if derived.predicates {
					writeBuilderTriplex(b.nodes[tx.predicate].node, triplex{p: n, t: tx.t}, predicateTriplexKind)
				}
			} else if derived.tracked[tx.p.ng] && !tx.p.isPredefinedIBNode() {
				writeForeignTriplex(tx.p, triplex{p: n, t: tx.t}, predicateTriplexKind)
			}
		}
	}
	g.markModified()
	return nil
}

// dropTriplesNamingLeavers removes the Triples whose subject, predicate or object is a node of the
// NamedGraph that does not stay, and leaves only staying nodes in b.nodes.
func (b *GraphBuilder) dropTriplesNamingLeavers() {
	remap := make([]int32, len(b.nodes))
	kept := 0
	for i := range b.nodes {
		if b.nodes[i].kept {
			remap[i] = int32(kept)
			kept++
		} else {
			remap[i] = -1
		}
	}
	if kept == len(b.nodes) {
		return
	}
	stays := func(idx int32) bool { return idx < 0 || remap[idx] >= 0 }
	nodes := make([]builderNode, 0, kept)
	for i := range b.nodes {
		n := b.nodes[i]
		if !n.kept {
			continue
		}
		triples := n.triples[:0]
		for _, tx := range n.triples {
			if stays(tx.object) && stays(tx.predicate) {
				if tx.object >= 0 {
					tx.object = remap[tx.object]
				}
				if tx.predicate >= 0 {
					tx.predicate = remap[tx.predicate]
				}
				triples = append(triples, tx)
			}
		}
		n.triples = triples
		nodes = append(nodes, n)
	}
	b.nodes = nodes
}

// builderCounts holds the window sizes Build needs: per builder node, and per node of another
// NamedGraph that receives derived Triplexes.
type builderCounts struct {
	sizes               []int32
	total               int
	foreign             map[*ibNode]int32
	receives            map[*namedGraph]bool // other NamedGraphs that get any derived Triplex
	tracked             map[*namedGraph]bool // other NamedGraphs whose predicates get Predicate Triplexes
	objects, predicates bool
}

func (b *GraphBuilder) countTriplexes() builderCounts {
	c := builderCounts{
		sizes:      make([]int32, len(b.nodes)),
		foreign:    make(map[*ibNode]int32),
		receives:   make(map[*namedGraph]bool),
		tracked:    make(map[*namedGraph]bool),
		objects:    b.g.stage.tracksObjectTriplexes(),
		predicates: b.g.stage.tracksPredicateTriplexes(),
	}
	for i := range b.nodes {
		c.sizes[i] += int32(len(b.nodes[i].triples))
		for _, tx := range b.nodes[i].triples {
			if c.objects && tx.object != builderOutside {
				if tx.object >= 0 {
					c.sizes[tx.object]++
				} else if o := tx.t.asIBNode(); !o.isPredefinedIBNode() {
					c.foreign[o]++
					c.receives[o.ng] = true
					c.tracked[o.ng] = c.predicates
				}
			}
			if c.predicates {
				if tx.predicate >= 0 {
					c.sizes[tx.predicate]++
				} else if !tx.p.isPredefinedIBNode() && tx.p.ng.IsReferenced() {
					c.tracked[tx.p.ng] = true
				}
			}
		}
	}
	// A NamedGraph indexes its predicates once it holds any Triplex, as arePredicateTriplexesTracked has it.
	// Referenced NamedGraphs whose predicates the content uses get a complete index now, so that a later
	// first Triplex in one of them cannot start an index that misses the Triples written here.
	if c.predicates {
		for _, rg := range b.g.stage.referencedGraphs {
			if rg.triplexStorage != nil {
				c.tracked[rg] = true
			}
		}
		for _, lg := range b.g.stage.localGraphs {
			if lg != b.g && lg.triplexStorage != nil {
				c.tracked[lg] = true
			}
		}
		for i := range b.nodes {
			for _, tx := range b.nodes[i].triples {
				if tx.predicate < 0 && c.tracked[tx.p.ng] && !tx.p.isPredefinedIBNode() {
					c.foreign[tx.p]++
					c.receives[tx.p.ng] = true
				}
			}
		}
	}
	for _, size := range c.sizes {
		c.total += int(size)
	}
	return c
}

func writeBuilderTriplex(n *ibNode, tx triplex, kind triplexKind) {
	n.ng.triplexStorage[n.triplexEnd] = tx
	setTriplexKindAbs(n.ng, n.triplexEnd, kind)
	n.triplexEnd++
}

// writeForeignTriplex writes into the room compactReferencedGraph left, or grows a window of
// another local NamedGraph.
func writeForeignTriplex(n *ibNode, tx triplex, kind triplexKind) {
	if n.ng.IsReferenced() {
		writeBuilderTriplex(n, tx, kind)
		return
	}
	addTriplexAtOrAfter(n, 0, tx, kind)
}

// collectOldNodes returns every node of the NamedGraph's current content: all of them are in
// its maps. With other local NamedGraphs in the Stage, it also returns their nodes that hold
// Triplexes derived from it, and rejects Triples of theirs naming its nodes.
func (b *GraphBuilder) collectOldNodes() (nodes []*ibNode, peers []*ibNode, err error) {
	g := b.g
	nodes = make([]*ibNode, 0, len(g.stringNodes)+len(g.uuidNodes))
	for _, n := range g.stringNodes {
		nodes = append(nodes, &n.ibNode)
	}
	for _, n := range g.uuidNodes {
		nodes = append(nodes, &n.ibNode)
	}
	if len(g.stage.localGraphs) <= 1 {
		return nodes, nil, nil
	}
	// g's own Object and Predicate Triplexes reveal other graphs' Triples only where the Stage writes them.
	if st := g.stage; !st.tracksObjectTriplexes() || !st.tracksPredicateTriplexes() || g.triplexStorage == nil {
		if err := b.findForeignTriples(); err != nil {
			return nil, nil, err
		}
	}
	if g.triplexStorage == nil {
		return nodes, nil, nil
	}
	seenPeers := make(map[*ibNode]struct{})
	addPeer := func(n *ibNode) {
		if n.ng == g || n.isPredefinedIBNode() || n.ng.IsReferenced() {
			return
		}
		if _, found := seenPeers[n]; !found {
			seenPeers[n] = struct{}{}
			peers = append(peers, n)
		}
	}
	for _, n := range nodes {
		for j, tx := range g.triplexStorage[n.triplexStart:n.triplexEnd] {
			if tx.p == nil {
				continue
			}
			switch n.triplexKindAt(j) {
			case subjectTriplexKind:
				addPeer(tx.p)
				if isResourceTypeIBNode(tx.t) {
					addPeer(tx.t.asIBNode())
				}
			case objectTriplexKind:
				if tx.t.asIBNode().ng != g {
					return nil, nil, ErrGraphBuilderForeignTriples
				}
			case predicateTriplexKind:
				if tx.p.ng != g {
					return nil, nil, ErrGraphBuilderForeignTriples
				}
			}
		}
	}
	return nodes, peers, nil
}

// findForeignTriples fails if a Triple of another local NamedGraph names a node of the NamedGraph.
func (b *GraphBuilder) findForeignTriples() error {
	g := b.g
	names := func(n *ibNode) bool {
		for j, tx := range n.ng.triplexStorage[n.triplexStart:n.triplexEnd] {
			if tx.p != nil && n.triplexKindAt(j) == subjectTriplexKind &&
				(tx.p.ng == g || isResourceTypeIBNode(tx.t) && tx.t.asIBNode().ng == g) {
				return true
			}
		}
		return false
	}
	for _, lg := range g.stage.localGraphs {
		if lg == g || lg.triplexStorage == nil {
			continue
		}
		for _, n := range lg.stringNodes {
			if names(&n.ibNode) {
				return ErrGraphBuilderForeignTriples
			}
		}
		for _, n := range lg.uuidNodes {
			if names(&n.ibNode) {
				return ErrGraphBuilderForeignTriples
			}
		}
	}
	return nil
}

// detach moves the old nodes the builder does not write into a NamedGraph of their own that keeps
// the old Triplex storage, so their previous Triples stay readable.
func (b *GraphBuilder) detach(nodes []*ibNode) {
	g := b.g
	remnant := &namedGraph{
		id:             g.id,
		baseIRI:        g.baseIRI,
		triplexStorage: g.triplexStorage,
		triplexKinds:   g.triplexKinds,
		flags:          namedGraphFlags{isReferenced: true},
	}
	for _, n := range nodes {
		if n.flags&ibNodeFlagBuilderKept != 0 || n.ng != g {
			continue
		}
		n.ng = remnant
		switch v := n.ibNodeType().(type) {
		case *ibNodeString:
			delete(g.stringNodes, v.fragment)
		case *ibNodeUuid:
			delete(g.uuidNodes, v.id)
		}
	}
}

// refersToGraph reports whether a derived Triplex on a node of another NamedGraph indexes a Triple of g.
func refersToGraph(tx triplex, kind triplexKind, g *namedGraph) bool {
	switch kind {
	case objectTriplexKind:
		return tx.t.asIBNode().ng == g
	case predicateTriplexKind:
		return tx.p.ng == g
	}
	return false
}

// compactReferencedGraph rewrites a referenced NamedGraph's storage without the Triplexes indexing
// g's old content, leaving room at the end of each window for the derived Triplexes it receives.
func compactReferencedGraph(fg, g *namedGraph, room map[*ibNode]int32) {
	type window struct {
		n    *ibNode
		keep int
	}
	windows := make([]window, 0, len(fg.stringNodes)+len(fg.uuidNodes))
	total := 0
	collect := func(n *ibNode) {
		keep := 0
		if fg.triplexStorage != nil {
			for j, tx := range fg.triplexStorage[n.triplexStart:n.triplexEnd] {
				if tx.p != nil && !refersToGraph(tx, n.triplexKindAt(j), g) {
					keep++
				}
			}
		}
		windows = append(windows, window{n, keep})
		total += keep + int(room[n])
	}
	for _, n := range fg.stringNodes {
		collect(&n.ibNode)
	}
	for _, n := range fg.uuidNodes {
		collect(&n.ibNode)
	}
	storage := make([]triplex, total)
	kinds := make([]uint, total>>triplexKindShiftOffset+1)
	offset := triplexOffset(0)
	for _, w := range windows {
		n := w.n
		start := offset
		if fg.triplexStorage != nil {
			for j, tx := range fg.triplexStorage[n.triplexStart:n.triplexEnd] {
				if kind := n.triplexKindAt(j); tx.p != nil && !refersToGraph(tx, kind, g) {
					storage[offset] = tx
					setTriplexKindIn(kinds, offset, kind)
					offset++
				}
			}
		}
		n.triplexStart, n.triplexEnd = start, offset
		offset += triplexOffset(room[n])
		n.readTriplexLimit = offset
	}
	fg.triplexStorage, fg.triplexKinds = storage, kinds
}

// purgeLocalPeers drops, in place, the derived Triplexes that nodes of other local NamedGraphs hold
// for g's old content.
func purgeLocalPeers(g *namedGraph, peers []*ibNode) {
	for _, n := range peers {
		_ = n.forAllTriplexes(func(index int, tx triplex, kind triplexKind) (triplex, error) {
			if refersToGraph(tx, kind, g) {
				n.deleteTriplexAt(index)
			}
			return triplex{}, nil
		})
	}
}

func setTriplexKindIn(kinds []uint, absIndex triplexOffset, kind triplexKind) {
	if kind == subjectTriplexKind {
		return
	}
	pos := int(absIndex) >> triplexKindShiftOffset
	shift := (absIndex & triplexKindShiftMask) << (triplexKindBitCount - 1)
	kinds[pos] |= uint(kind) << shift
}
