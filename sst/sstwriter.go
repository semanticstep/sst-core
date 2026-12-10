// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strings"

	"github.com/google/uuid"
)

var ErrMissingImports = errors.New("missing import(s)")

type ibNodeWriteCounts = struct {
	termCollectionMemberCount        int // number of members in the collection
	termCollectionLiteralMemberCount int // number of literal and LiteralCollection members in the collection

	nonTermCollectionIBNodeTripleCount      int // number of predicates
	nonTermCollectionLiteralTripleCount     int // number of literals
	nonTermCollectionLiteralCollectionCount int // number of literal collections

	extraCount int // number of references to this IBNode in this NamedGraph
}

type ibNodeWritingContext = struct {
	ibNodeWriteCounts
	index int
}

type countAndIndex = struct {
	count int
	index int
}

type writingNodeContext = struct {
	nodeCountIndexMap map[IBNode]countAndIndex
	sortedNodes       []IBNode
}

type varintBufT = [binary.MaxVarintLen64]byte

type graphWritingContext struct {
	nodeCount          uint
	blankNodeCount     int
	blankNodeSubPred   map[uuid.UUID]string
	blankNodeReadOrder map[uuid.UUID]int

	// for main graph IBNodes
	ibNodeContexts map[IBNode]ibNodeWritingContext
	sortedNodes    []IBNode

	// for imported Graphs IBNodes
	importedNodeContexts    map[uuid.UUID]writingNodeContext
	sortedImportNamedGraphs []NamedGraph

	// for referencedGraph IBNodes
	referencedGraphNodeContexts map[IRI]writingNodeContext
	sortedReferencedGraphs      []NamedGraph

	varintBuf varintBufT
}

// SstWrite writes NamedGraph into given writer using SST file format.
func (graph *namedGraph) SstWrite(w io.Writer) error {
	gc, err := collectGraphContext(graph)
	if err != nil {
		panic(err)
	}
	err = sstWriteDictionary(graph, &gc, w)
	if err != nil {
		panic(err)
	}
	err = sstWriteContent(graph, &gc, w)
	if err != nil {
		panic(err)
	}
	return nil
}

// This function will extract all information about this NamedGraph and put it into graphWritingContext.
func collectGraphContext(graph NamedGraph) (gc graphWritingContext, err error) {
	gc.ibNodeContexts = make(map[IBNode]ibNodeWritingContext, len(graph.(*namedGraph).stringNodes)+len(graph.(*namedGraph).uuidNodes))
	gc.importedNodeContexts = map[uuid.UUID]writingNodeContext{}
	gc.referencedGraphNodeContexts = map[IRI]writingNodeContext{}
	gc.blankNodeSubPred = map[uuid.UUID]string{}

	_ = graph.ForAllIBNodes(func(s IBNode) error {
		if s.IsBlankNode() {
			gc.blankNodeCount++
			gc.blankNodeSubPred[s.ID()] = ""
		}
		tempIBNodeWritingContext := s.(*ibNode).sortAndCountTriplesForSSTWrite(&gc)
		gc.ibNodeContexts[s] = ibNodeWritingContext{
			ibNodeWriteCounts: tempIBNodeWritingContext,
			index:             0, // will be updated by assignWritingNodeIndices
		}
		return nil
	})
	collectModeIndependentWriteState(&gc)
	// Recognize the positional UUIDs assigned by SST readers. When ownership
	// paths tie, preserve the file's dictionary order instead of map order.
	gc.blankNodeReadOrder = make(map[uuid.UUID]int, gc.blankNodeCount)
	for i := 0; i < gc.blankNodeCount; i++ {
		data := [11]byte{'b'}
		n := binary.PutUvarint(data[1:], uint64(i))
		gc.blankNodeReadOrder[uuid.NewSHA1(graph.ID(), data[:n+1])] = i + 1
	}
	// Persist terms used by this graph's Triples, plus its NamedGraph node.
	// Constructing an isolated node adds no RDF content. Foreign references
	// alone must not change this NamedGraphRevision's Hash either.
	// Establish the original Blank Node order above before dropping any nodes.
	for node, context := range gc.ibNodeContexts {
		if node.IsIRINode() && node.Fragment() == "" {
			continue
		}
		if context.termCollectionMemberCount+context.nonTermCollectionIBNodeTripleCount+
			context.nonTermCollectionLiteralTripleCount+context.nonTermCollectionLiteralCollectionCount+
			context.extraCount == 0 {
			delete(gc.ibNodeContexts, node)
			if node.IsBlankNode() {
				gc.blankNodeCount--
			}
		}
	}

	// mapCount := 1
	// for _, val := range gc.blankNodeSubPred {
	// 	fmt.Println("bl"+strconv.Itoa(mapCount), ":", val)
	// 	mapCount++
	// }

	gc.sortedImportNamedGraphs = graph.DirectImports()
	sort.Slice(gc.sortedImportNamedGraphs, func(i, j int) bool {
		return strings.Compare(gc.sortedImportNamedGraphs[i].ID().String(), gc.sortedImportNamedGraphs[j].ID().String()) < 0
	})
	var usedImportCount int
	for _, ngi := range gc.sortedImportNamedGraphs {
		if _, found := gc.importedNodeContexts[ngi.ID()]; found {
			usedImportCount++
		}
	}
	if usedImportCount != len(gc.importedNodeContexts) {
		return gc, ErrMissingImports
	}
	sort.Slice(gc.sortedReferencedGraphs, func(i, j int) bool {
		return strings.Compare(gc.sortedReferencedGraphs[i].IRI().String(), gc.sortedReferencedGraphs[j].IRI().String()) < 0
	})
	return
}

// collectModeIndependentWriteState derives local reference counts and Blank Node
// anchors from subject Triplexes, which are present in every Stage mode.
func collectModeIndependentWriteState(gc *graphWritingContext) {
	type incomingEdge struct {
		owner     IBNode
		predicate *ibNode
	}
	byCore := make(map[*ibNode]IBNode, len(gc.ibNodeContexts))
	incoming := make(map[uuid.UUID][]incomingEdge)
	for node, context := range gc.ibNodeContexts {
		byCore[asIBNode(node)] = node
		context.extraCount = 0
		gc.ibNodeContexts[node] = context
	}
	for owner := range gc.ibNodeContexts {
		core := asIBNode(owner)
		for index := core.triplexStart; index < core.triplexEnd; index++ {
			if triplexKindAtAbs(core.ng, index) != subjectTriplexKind {
				continue
			}
			tx := core.ng.triplexStorage[index]
			if tx.p == nil {
				continue
			}
			if predicate, ok := byCore[tx.p]; ok {
				context := gc.ibNodeContexts[predicate]
				context.extraCount++
				gc.ibNodeContexts[predicate] = context
			}
			if !isResourceTypeIBNode(tx.t) {
				continue
			}
			if object, ok := byCore[tx.t.asIBNode()]; ok {
				context := gc.ibNodeContexts[object]
				context.extraCount++
				gc.ibNodeContexts[object] = context
				if object.IsBlankNode() && (!core.IsBlankNode() || !object.IsTermCollection()) {
					incoming[object.ID()] = append(incoming[object.ID()], incomingEdge{owner, tx.p})
				}
			}
		}
	}
	// Resolve shortest owner paths first. Ties use lexical order, independently
	// of map iteration and of which inverse indexes the Stage maintains.
	for depth := 0; depth < len(incoming); depth++ {
		pending := make(map[uuid.UUID]string)
		for id, edges := range incoming {
			if gc.blankNodeSubPred[id] != "" {
				continue
			}
			best := ""
			for _, edge := range edges {
				anchor := edge.owner.iriOrID()
				if edge.owner.IsBlankNode() {
					anchor = gc.blankNodeSubPred[edge.owner.ID()]
					if anchor == "" {
						continue
					}
				}
				candidate := anchor + edge.predicate.iriOrID()
				if best == "" || candidate < best {
					best = candidate
				}
			}
			if best != "" {
				pending[id] = best
			}
		}
		if len(pending) == 0 {
			break
		}
		for id, anchor := range pending {
			gc.blankNodeSubPred[id] = anchor
		}
	}
}

// sstDictionary is what an SST file's header and dictionary list, in file order.
type sstDictionary struct {
	iri        string
	imports    []string // Each imported graph's base IRI.
	referenced []string // Each referenced graph's IRI.
	iriNodes   int      // How many of nodes are IRI nodes, which come first; the rest are blank.
	nodes      []IBNode
	graphs     [][]IBNode       // The nodes of each imported graph, then of each referenced graph.
	allocated  func(IBNode) int // The Triplexes a node of nodes or graphs holds.
}

// writeSstDictionary writes d as the header and dictionary of an SST file, for SstWrite and the canonical check alike.
func writeSstDictionary(d *sstDictionary, buf *varintBufT, w io.Writer) error {
	if _, err := w.Write(sstFileHeader[:]); err != nil {
		return err
	}
	if err := writeString(d.iri, buf, w); err != nil {
		return err
	}
	for _, iris := range [][]string{d.imports, d.referenced} {
		if err := writeUint(uint(len(iris)), buf, w); err != nil {
			return err
		}
		for _, iri := range iris {
			if err := writeString(iri, buf, w); err != nil {
				return err
			}
		}
	}
	if err := writeUint(uint(d.iriNodes), buf, w); err != nil {
		return err
	}
	if err := writeUint(uint(len(d.nodes)-d.iriNodes), buf, w); err != nil {
		return err
	}
	for i, node := range d.nodes {
		if i < d.iriNodes {
			if err := writeString(node.Fragment(), buf, w); err != nil {
				return err
			}
		}
		if err := writeUint(uint(d.allocated(node)), buf, w); err != nil {
			return err
		}
	}
	for _, nodes := range d.graphs {
		if err := writeUint(uint(len(nodes)), buf, w); err != nil {
			return err
		}
		for _, node := range nodes {
			if err := writeString(node.Fragment(), buf, w); err != nil {
				return err
			}
			if err := writeUint(uint(d.allocated(node)), buf, w); err != nil {
				return err
			}
		}
	}
	return nil
}

func sstWriteDictionary(graph NamedGraph, gc *graphWritingContext, w io.Writer) error {
	sortWritingNodes(gc)
	d := sstDictionary{iri: graph.IRI().String(), iriNodes: len(gc.sortedNodes) - gc.blankNodeCount, nodes: gc.sortedNodes}
	referencedCounts := map[IBNode]int{}
	addGraph := func(rc writingNodeContext) writingNodeContext {
		rc = sortRefIBNodes(rc)
		for node, c := range rc.nodeCountIndexMap {
			referencedCounts[node] = c.count
		}
		d.graphs = append(d.graphs, rc.sortedNodes)
		return rc
	}
	for _, graphImport := range gc.sortedImportNamedGraphs {
		d.imports = append(d.imports, graphImport.(*namedGraph).baseIRI)
		gc.importedNodeContexts[graphImport.ID()] = addGraph(gc.importedNodeContexts[graphImport.ID()])
	}
	for _, referenced := range gc.sortedReferencedGraphs {
		d.referenced = append(d.referenced, referenced.IRI().String())
		gc.referencedGraphNodeContexts[referenced.IRI()] = addGraph(gc.referencedGraphNodeContexts[referenced.IRI()])
	}
	d.allocated = func(node IBNode) int {
		if c, local := gc.ibNodeContexts[node]; local {
			return c.termCollectionMemberCount + c.nonTermCollectionIBNodeTripleCount + c.nonTermCollectionLiteralTripleCount +
				c.nonTermCollectionLiteralCollectionCount + c.extraCount
		}
		return referencedCounts[node]
	}
	return writeSstDictionary(&d, &gc.varintBuf, w)
}

// sortRefIBNodes sorts the nodes of an imported or referenced graph by fragment, which must be unique.
func sortRefIBNodes(rc writingNodeContext) writingNodeContext {
	rc.sortedNodes = make([]IBNode, 0, len(rc.nodeCountIndexMap))
	for t := range rc.nodeCountIndexMap {
		rc.sortedNodes = append(rc.sortedNodes, t)
	}
	var duplicates []string
	sort.Slice(rc.sortedNodes, func(i, j int) bool {
		if rc.sortedNodes[i].Fragment() == rc.sortedNodes[j].Fragment() {
			duplicates = append(duplicates, rc.sortedNodes[i].Fragment())
		}
		return rc.sortedNodes[i].Fragment() < rc.sortedNodes[j].Fragment()
	})
	if len(duplicates) > 0 {
		panic(fmt.Errorf("%w: %s", ErrDuplicatedNodes, duplicates))
	}
	return rc
}

func sortWritingNodes(gc *graphWritingContext) {
	gc.sortedNodes = make([]IBNode, 0, len(gc.ibNodeContexts))
	for t := range gc.ibNodeContexts {
		gc.sortedNodes = append(gc.sortedNodes, t)
	}
	sort.Slice(gc.sortedNodes, func(i, j int) bool {
		return lessIBNodeThan(gc, gc.sortedNodes[i], gc.sortedNodes[j])
	})
}

func sstWriteContent(graph NamedGraph, gc *graphWritingContext, w io.Writer) error {
	assignWritingNodeIndices(gc)
	index := func(n *ibNode) int { return writeNodeIndex(graph, gc, n) }
	for _, s := range gc.sortedNodes {
		sc := gc.ibNodeContexts[s].ibNodeWriteCounts
		node := asIBNode(s)
		subjects := node.ng.triplexStorage[int(node.triplexStart) : int(node.triplexStart)+subjectTriplexCount(sc)]
		if err := writeNodeTriples(node, subjects, sc, index, gc.nodeCount, &gc.varintBuf, w); err != nil {
			return err
		}
	}
	return nil
}

func subjectTriplexCount(sc ibNodeWriteCounts) int {
	return sc.termCollectionMemberCount + sc.nonTermCollectionIBNodeTripleCount + sc.nonTermCollectionLiteralTripleCount + sc.nonTermCollectionLiteralCollectionCount
}

// writeNodeTriples writes the content of s, whose subject Triplexes are sorted for writing, with index giving each node's dictionary position.
func writeNodeTriples(s *ibNode, subjects []triplex, sc ibNodeWriteCounts, index func(*ibNode) int, nodeCount uint, varintBuf *varintBufT, w io.Writer) error {
	members := subjects[:sc.termCollectionMemberCount]
	if len(members) != 0 && s.typeOf != &termCollectionResourceType.ibNode {
		panic("TermCollection expected")
	}
	properties := subjects[len(members) : len(members)+sc.nonTermCollectionIBNodeTripleCount]
	literals := subjects[len(members)+len(properties) : len(members)+len(properties)+sc.nonTermCollectionLiteralTripleCount]
	literalCollections := subjects[len(members)+len(properties)+len(literals):]
	// Blank Node objects follow IRI node objects in file order: their UUIDs change on reading, so cannot order them.
	sort.SliceStable(properties, func(i, j int) bool {
		if order := compareIBNodes(properties[i].p, properties[j].p); order != 0 {
			return order < 0
		}
		a, b := properties[i].t.asIBNode(), properties[j].t.asIBNode()
		if a.IsBlankNode() || b.IsBlankNode() {
			if a.IsBlankNode() && b.IsBlankNode() {
				return index(a) < index(b)
			}
			return b.IsBlankNode()
		}
		return compareIBNodes(a, b) < 0
	})
	writePO := func(p, o *ibNode) error {
		if err := writeUint(uint(index(p)), varintBuf, w); err != nil {
			return err
		}
		return writeUint(uint(index(o)), varintBuf, w)
	}
	if err := writeUint(uint(len(members)+len(properties)), varintBuf, w); err != nil {
		return err
	}
	for _, tx := range members {
		// A literal member's position is rdf:first and nodeCount, which names no node; its value follows among the literals.
		var err error
		if isResourceTypeIBNode(tx.t) {
			err = writePO(tx.p, tx.t.asIBNode())
		} else if err = writeUint(uint(index(tx.p)), varintBuf, w); err == nil {
			err = writeUint(nodeCount, varintBuf, w)
		}
		if err != nil {
			return err
		}
	}
	for _, tx := range properties {
		if err := writePO(tx.p, tx.t.asIBNode()); err != nil {
			return err
		}
	}
	if err := writeUint(uint(sc.termCollectionLiteralMemberCount+len(literals)+len(literalCollections)), varintBuf, w); err != nil {
		return err
	}
	writeLiteralTriple := func(p *ibNode, o Literal) error {
		if err := writeUint(uint(index(p)), varintBuf, w); err != nil {
			return err
		}
		return writeLiteral(o, varintBuf, w)
	}
	writeLiteralCollectionTriple := func(p *ibNode, o *literalCollection) error {
		if err := writeUint(uint(index(p)), varintBuf, w); err != nil {
			return err
		}
		if err := writeUint(uint(writtenLiteralCollection), varintBuf, w); err != nil {
			return err
		}
		if err := writeUint(uint(o.MemberCount()), varintBuf, w); err != nil {
			return err
		}
		var err error
		o.forInternalMembers(func(_ int, l Literal) {
			if err == nil {
				err = writeLiteral(l, varintBuf, w)
			}
		})
		return err
	}
	for _, tx := range members {
		var err error
		switch o := triplexToObject(tx).(type) {
		case Literal:
			err = writeLiteralTriple(tx.p, o)
		case *literalCollection:
			err = writeLiteralCollectionTriple(tx.p, o)
		}
		if err != nil {
			return err
		}
	}
	for _, tx := range literals {
		if err := writeLiteralTriple(tx.p, literalToObject(tx.t.asLiteral()).(Literal)); err != nil {
			return err
		}
	}
	for _, tx := range literalCollections {
		if err := writeLiteralCollectionTriple(tx.p, tx.t.asLiteralCollection()); err != nil {
			return err
		}
	}
	return nil
}

func assignWritingNodeIndices(gc *graphWritingContext) {
	for i, s := range gc.sortedNodes {
		si := gc.ibNodeContexts[s]
		si.index = i
		gc.ibNodeContexts[s] = si
	}
	offset := len(gc.sortedNodes)
	for _, graphImport := range gc.sortedImportNamedGraphs {
		offset = assignWritingRefNodeIndices(gc.importedNodeContexts[graphImport.ID()], offset)
	}
	for _, namedGraph := range gc.sortedReferencedGraphs {
		offset = assignWritingRefNodeIndices(gc.referencedGraphNodeContexts[namedGraph.IRI()], offset)
	}
	gc.nodeCount = uint(offset)
}

func assignWritingRefNodeIndices(refNode writingNodeContext, offset int) int {
	for _, s := range refNode.sortedNodes {
		si := refNode.nodeCountIndexMap[s]
		si.index, offset = offset, offset+1
		refNode.nodeCountIndexMap[s] = si
	}
	return offset
}

func writeNodeIndex(graph NamedGraph, gc *graphWritingContext, s IBNode) int {
	sg := s.OwningGraph()
	if sg != nil {
		if _, found := graph.(*namedGraph).directImports[sg.ID()]; found {
			return gc.importedNodeContexts[sg.ID()].nodeCountIndexMap[s].index
		} else if sg == graph {
			return gc.ibNodeContexts[s].index
		} else {
			return gc.referencedGraphNodeContexts[sg.IRI()].nodeCountIndexMap[s].index
		}
	} else {
		panic("err")
	}
}

func writeLiteral(o Literal, varintBuf *varintBufT, w io.Writer) error {
	switch o.DataType() {
	case &literalTypeString.ibNode:
		err := writeUint(uint(writtenLiteralString), varintBuf, w)
		if err != nil {
			return err
		}
		err = writeString(string(o.apiValue().(String)), varintBuf, w)
		if err != nil {
			return err
		}
	case &literalTypeLangString.ibNode:
		err := writeUint(uint(writtenLiteralLangString), varintBuf, w)
		if err != nil {
			return err
		}
		ls := o.apiValue().(LangString)
		err = writeString(ls.Val, varintBuf, w)
		if err != nil {
			return err
		}
		err = writeString(ls.LangTag, varintBuf, w)
		if err != nil {
			return err
		}
	case &literalTypeInteger.ibNode:
		value := o.apiValue().(Integer)
		small, ok := value.Int64()
		if !ok {
			if err := writeUint(uint(writtenLiteralIntegerText), varintBuf, w); err != nil {
				return err
			}
			return writeString(value.String(), varintBuf, w)
		}
		err := writeUint(uint(writtenLiteralInteger), varintBuf, w)
		if err != nil {
			return err
		}
		err = writeInt64(small, varintBuf, w)
		if err != nil {
			return err
		}
	case &literalTypeDecimal.ibNode:
		if err := writeUint(uint(writtenLiteralDecimal), varintBuf, w); err != nil {
			return err
		}
		return writeString(string(o.apiValue().(Decimal)), varintBuf, w)
	case &literalTypeDate.ibNode:
		if err := writeUint(uint(writtenLiteralDate), varintBuf, w); err != nil {
			return err
		}
		return writeString(o.apiValue().(TypedString).Val, varintBuf, w)
	case &literalTypePositiveInteger.ibNode, &literalTypeNonNegativeInteger.ibNode,
		&literalTypeNegativeInteger.ibNode, &literalTypeNonPositiveInteger.ibNode:
		kind := writtenLiteralPositiveInteger
		switch o.DataType() {
		case &literalTypeNonNegativeInteger.ibNode:
			kind = writtenLiteralNonNegativeInteger
		case &literalTypeNegativeInteger.ibNode:
			kind = writtenLiteralNegativeInteger
		case &literalTypeNonPositiveInteger.ibNode:
			kind = writtenLiteralNonPositiveInteger
		}
		if err := writeUint(uint(kind), varintBuf, w); err != nil {
			return err
		}
		return writeString(o.apiValue().(TypedString).Val, varintBuf, w)
	case &literalTypeDouble.ibNode:
		err := writeUint(uint(writtenLiteralDouble), varintBuf, w)
		if err != nil {
			return err
		}
		err = writeFloat64(float64(o.apiValue().(Double)), varintBuf, w)
		if err != nil {
			return err
		}
	case &literalTypeFloat.ibNode:
		err := writeUint(uint(writtenLiteralFloat), varintBuf, w)
		if err != nil {
			return err
		}
		err = writeFloat32(float32(o.apiValue().(Float)), varintBuf, w)
		if err != nil {
			return err
		}
	case &literalTypeByte.ibNode:
		err := writeUint(uint(writtenLiteralByte), varintBuf, w)
		if err != nil {
			return err
		}
		err = writeByte(int8(o.apiValue().(Byte)), varintBuf, w)
		if err != nil {
			return err
		}
	case &literalTypeShort.ibNode:
		err := writeUint(uint(writtenLiteralShort), varintBuf, w)
		if err != nil {
			return err
		}
		err = writeShort(int16(o.apiValue().(Short)), varintBuf, w)
		if err != nil {
			return err
		}
	case &literalTypeInt.ibNode:
		err := writeUint(uint(writtenLiteralInt), varintBuf, w)
		if err != nil {
			return err
		}
		err = writeInt(int32(o.apiValue().(Int)), varintBuf, w)
		if err != nil {
			return err
		}
	case &literalTypeLong.ibNode:
		err := writeUint(uint(writtenLiteralLong), varintBuf, w)
		if err != nil {
			return err
		}
		err = writeLong(int64(o.apiValue().(Long)), varintBuf, w)
		if err != nil {
			return err
		}
	case &literalTypeUnsignedByte.ibNode:
		err := writeUint(uint(writtenLiteralUnsignedByte), varintBuf, w)
		if err != nil {
			return err
		}
		err = writeUnsignedByte(uint8(o.apiValue().(UnsignedByte)), varintBuf, w)
		if err != nil {
			return err
		}
	case &literalTypeUnsignedShort.ibNode:
		err := writeUint(uint(writtenLiteralUnsignedShort), varintBuf, w)
		if err != nil {
			return err
		}
		err = writeUnsignedShort(uint16(o.apiValue().(UnsignedShort)), varintBuf, w)
		if err != nil {
			return err
		}
	case &literalTypeUnsignedInt.ibNode:
		err := writeUint(uint(writtenLiteralUnsignedInt), varintBuf, w)
		if err != nil {
			return err
		}
		err = writeUnsignedInt(uint32(o.apiValue().(UnsignedInt)), varintBuf, w)
		if err != nil {
			return err
		}
	case &literalTypeUnsignedLong.ibNode:
		err := writeUint(uint(writtenLiteralUnsignedLong), varintBuf, w)
		if err != nil {
			return err
		}
		err = writeUnsignedLong(uint64(o.apiValue().(UnsignedLong)), varintBuf, w)
		if err != nil {
			return err
		}
	case &literalTypeBoolean.ibNode:
		err := writeUint(uint(writtenLiteralBoolean), varintBuf, w)
		if err != nil {
			return err
		}
		var b uint
		if bool(o.apiValue().(Boolean)) {
			b = 1
		}
		err = writeUint(b, varintBuf, w)
		if err != nil {
			return err
		}
	case &literalTypeDateTime.ibNode:
		err := writeUint(uint(writtenLiteralDateTime), varintBuf, w)
		if err != nil {
			return err
		}
		err = writeString(o.apiValue().(TypedString).Val, varintBuf, w)
		if err != nil {
			return err
		}
	case &literalTypeDateTimeStamp.ibNode:
		err := writeUint(uint(writtenLiteralDateTimeStamp), varintBuf, w)
		if err != nil {
			return err
		}
		err = writeString(o.apiValue().(TypedString).Val, varintBuf, w)
		if err != nil {
			return err
		}
	default:
		panic("unsupported literal data type")
	}
	return nil
}

func writeString(str string, varintBuf *varintBufT, w io.Writer) error {
	err := writeUint(uint(len(str)), varintBuf, w)
	if err != nil {
		return err
	}
	_, err = w.Write([]byte(str))
	return err
}

func writeInt64(i int64, varintBuf *varintBufT, w io.Writer) error {
	n := binary.PutVarint(varintBuf[:], i)

	// make sure all data is written successfully,
	// because io.Writer.Write does not make sure that and the err may still be nil.
	off := 0
	for off < n {
		k, err := w.Write(varintBuf[off:n])
		off += k
		if err != nil {
			return err
		}
		if k == 0 {
			return io.ErrUnexpectedEOF
		}
	}
	return nil
}

func writeFloat64(f float64, varintBuf *varintBufT, w io.Writer) error {
	u := math.Float64bits(f)
	binary.BigEndian.PutUint64(varintBuf[:8], u)
	_, err := w.Write(varintBuf[:8])
	return err
}

func writeFloat32(f float32, varintBuf *varintBufT, w io.Writer) error {
	u := math.Float32bits(f)
	binary.BigEndian.PutUint32(varintBuf[:4], u)
	_, err := w.Write(varintBuf[:4])
	return err
}

func writeByte(v int8, varintBuf *varintBufT, w io.Writer) error {
	var buf [1]byte
	buf[0] = byte(v)
	_, err := w.Write(buf[:])
	return err
}

func writeShort(v int16, varintBuf *varintBufT, w io.Writer) error {
	binary.BigEndian.PutUint16(varintBuf[:2], uint16(v))
	_, err := w.Write(varintBuf[:2])
	return err
}

func writeInt(v int32, varintBuf *varintBufT, w io.Writer) error {
	binary.BigEndian.PutUint32(varintBuf[:4], uint32(v))
	_, err := w.Write(varintBuf[:4])
	return err
}

func writeLong(v int64, varintBuf *varintBufT, w io.Writer) error {
	binary.BigEndian.PutUint64(varintBuf[:8], uint64(v))
	_, err := w.Write(varintBuf[:8])
	return err
}

func writeUnsignedByte(v uint8, varintBuf *varintBufT, w io.Writer) error {
	var buf [1]byte
	buf[0] = v
	_, err := w.Write(buf[:])
	return err
}

func writeUnsignedShort(v uint16, varintBuf *varintBufT, w io.Writer) error {
	binary.BigEndian.PutUint16(varintBuf[:2], v)
	_, err := w.Write(varintBuf[:2])
	return err
}

func writeUnsignedInt(v uint32, varintBuf *varintBufT, w io.Writer) error {
	binary.BigEndian.PutUint32(varintBuf[:4], v)
	_, err := w.Write(varintBuf[:4])
	return err
}

func writeUnsignedLong(v uint64, varintBuf *varintBufT, w io.Writer) error {
	binary.BigEndian.PutUint64(varintBuf[:8], v)
	_, err := w.Write(varintBuf[:8])
	return err
}

func writeUint(i uint, varintBuf *varintBufT, w io.Writer) error {
	intLen := binary.PutUvarint(varintBuf[:], uint64(i))
	_, err := w.Write(varintBuf[:intLen])
	return err
}
