// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strings"
	"unsafe"

	"github.com/google/uuid"
	fs "github.com/relab/wrfs"
	"go.uber.org/zap"
)

var (
	ErrHeaderExpected  = errors.New("header expected")
	ErrEOFExpected     = errors.New("eof expected")
	ErrDuplicatedNodes = errors.New("duplicated nodes")
	ErrNoContent       = errors.New("no content")
	errNotaUUID        = errors.New("not a UUID")
)

const maxSSTStringBytes = 64 << 20

type namedGraphAndIndexedNodes = struct {
	graph       NamedGraph
	sortedNodes []IBNode
}

type graphReadingContext struct {
	// Non-nil only at explicit migration entry points.
	migration              *legacySSTReadState
	nodeCount              uint
	contentBytes           func(atLeast int) (int, error) // Bytes of content there are, once atLeast or all; nil reads trusted content without bounds.
	allocated              uint64
	graphOffsets           []int
	sortedNodes            []IBNode
	sortedImportedGraphs   []namedGraphAndIndexedNodes
	sortedReferencedGraphs []namedGraphAndIndexedNodes
}

// SstRead reads a current-encoding SST binary file and returns its main NamedGraph.
// Historical Collection Literal slots must be converted through migration first.
func SstRead(r *bufio.Reader, mode TriplexMode) (NamedGraph, error) {
	var gc graphReadingContext
	return readSstGraph(r, mode, &gc)
}

// sstRead is SstRead, also returning the dictionary as read.
func sstRead(r *bufio.Reader, mode TriplexMode) (NamedGraph, *graphReadingContext, error) {
	return sstReadBounded(r, mode, nil)
}

// sstReadBounded is sstRead for untrusted content: its lists grow only as entries arrive, and its Triplexes are
// allocated only once contentBytes, which may wait for more to arrive, shows enough content to need them.
func sstReadBounded(r *bufio.Reader, mode TriplexMode, contentBytes func(atLeast int) (int, error)) (NamedGraph, *graphReadingContext, error) {
	gc := graphReadingContext{contentBytes: contentBytes}
	ng, err := readSstGraph(r, mode, &gc)
	return ng, &gc, err
}

// capacity is what to reserve for a list content claims n entries for: all of them only where it is trusted.
func (gc *graphReadingContext) capacity(n uint) int {
	if gc.contentBytes != nil && n > 1<<16 {
		return 1 << 16
	}
	return int(n)
}

// allocate counts n more Triplexes claimed, refusing more than a NamedGraph can address.
func (gc *graphReadingContext) allocate(n uint) error {
	if gc.contentBytes != nil && (n > math.MaxUint32 || gc.allocated+uint64(n) > math.MaxUint32) {
		return fmt.Errorf("SST Triplex count exceeds %d", uint64(math.MaxUint32))
	}
	gc.allocated += uint64(n)
	return nil
}

// reserve refuses the Triplexes claimed so far where content of its size cannot need them: a Triple takes 2 bytes
// or more and names at most 3 nodes, so content needs at most 2 per byte.
func (gc *graphReadingContext) reserve() error {
	if gc.contentBytes == nil {
		return nil
	}
	needed := int((gc.allocated + 1) / 2)
	size, err := gc.contentBytes(needed)
	if err != nil {
		return err
	}
	if size < needed {
		return fmt.Errorf("SST Triplex count %d exceeds what %d bytes of content hold", gc.allocated, size)
	}
	return nil
}

// readSstGraph also exposes transient encoding information to Repository maintenance.
func readSstGraph(r *bufio.Reader, mode TriplexMode, gc *graphReadingContext) (result NamedGraph, err error) {
	st := OpenStage(mode)
	if st == nil {
		return nil, wrapError(fmt.Errorf("%w: %d", ErrUnsupportedTriplexMode, mode))
	}
	defer func() {
		if p := recover(); p != nil {
			if cause, ok := p.(error); ok {
				err = wrapError(fmt.Errorf("%w: %w", ErrInvalidSST, cause))
			} else {
				err = wrapError(fmt.Errorf("%w: %v", ErrInvalidSST, p))
			}
		}
		if err != nil {
			st.Close()
			result = nil
		}
	}()
	graphID, graphIRI, err := sstReadGraphID(r)
	if err != nil {
		return nil, err
	}
	GlobalLogger.Debug("SstRead", zap.String("graphIRI", graphIRI))

	var ng NamedGraph
	if graphIRI == "" {
		ng = st.CreateNamedGraph(IRI(graphID.URN()))
	} else {
		ng = st.CreateNamedGraph(IRI(graphIRI))
	}

	err = readHeader(r, st, ng, gc)
	if err != nil {
		return nil, err
	}
	// reads the dictionary section of the binary SST file
	err = readDictionary(r, ng, gc)
	if err != nil {
		return nil, err
	}
	// reads the content section of a binary SST file
	err = readContent(r, gc)
	if err != nil {
		return nil, err
	}
	_, err = r.ReadByte()
	if !errors.Is(err, io.EOF) {
		return ng, ErrEOFExpected
	}
	return ng, nil
}

func sstReadGraphImports(r *bufio.Reader) (NamedGraph, error) {
	graphID, graphIRI, err := sstReadGraphID(r)
	if err != nil {
		return nil, err
	}
	stage := OpenStage(DefaultTriplexMode)

	var graph NamedGraph
	if graphIRI == "" {
		graph = stage.CreateNamedGraph(IRI(graphID.URN()))
	} else {
		graph = stage.CreateNamedGraph(IRI(graphIRI))
	}
	var gc graphReadingContext
	err = readHeaderImports(r, stage, graph, &gc)
	return graph, err
}

// Reads the SST header and NamedGraph IRI.
func sstReadGraphID(r *bufio.Reader) (graphID uuid.UUID, iri string, _ error) {
	err := readHeaderMagic(r)
	if err != nil {
		if errors.Is(err, io.EOF) {
			return graphID, "", ErrNoContent
		}
		return graphID, "", err
	}
	// reads the IRI (i.e. URN-UUID for application NamedGraphs or the standard URL/URN) string
	// of the NamedGraph stored in the SST binary file
	graphURI, err := readString(r)
	if err != nil {
		return graphID, "", err
	}
	graphID, err = getUUID(graphURI)
	var notUUID bool
	if err != nil {
		if !errors.Is(err, errNotaUUID) {
			return graphID, "", err
		}
		notUUID = true
	}
	if notUUID {
		graphIRI, err := NewIRI(graphURI)
		if err != nil {
			return graphID, "", err
		}
		graphID = uuid.NewSHA1(uuid.NameSpaceURL, ([]byte)(graphIRI.String()))
		return graphID, graphURI, nil
	}
	return graphID, "", nil
}

// sstReadGraphURI reads only the NamedGraph IRI from a binary SST file.
// Returns ErrNoContent is the file is otherwise empty.
func sstReadGraphURI(r *bufio.Reader) (graphURI string, _ error) {
	err := readHeaderMagic(r)
	if err != nil {
		if errors.Is(err, io.EOF) {
			return graphURI, ErrNoContent
		}
		return graphURI, err
	}
	return readString(r)
}

// readHeaderMagic checks the SST-1.0 file header.
func readHeaderMagic(r *bufio.Reader) error {
	header := make([]byte, len(sstFileHeader))
	_, err := io.ReadFull(r, header)
	if err != nil {
		return err
	}
	if !bytes.Equal(header, sstFileHeader[:]) {
		return ErrHeaderExpected
	}
	return nil
}

// fills gc.sortedReferencedGraphs
func readHeader(
	r *bufio.Reader, stage Stage, graph NamedGraph, gc *graphReadingContext,
) error {
	err := readHeaderImports(r, stage, graph, gc)
	if err != nil {
		return err
	}
	// number of other referenced NamedGraphs (that are not imported, e.g. rdf, rdfs, owl, lci, ...)
	referencedGraphCount, err := readUint(r)
	if err != nil {
		return err
	}
	gc.sortedReferencedGraphs = make([]namedGraphAndIndexedNodes, 0, gc.capacity(referencedGraphCount))
	// loop over other referenced NamedGraph, sorted alphabetically:
	for i := uint(0); i < referencedGraphCount; i++ {
		// the IRI string of the referenced NamedGraphs
		referencedGraphIRI, err := readString(r)
		if err != nil {
			return err
		}
		eg := stage.referencedGraphByURI(referencedGraphIRI)
		gc.sortedReferencedGraphs = append(gc.sortedReferencedGraphs, namedGraphAndIndexedNodes{graph: eg})
	}
	return nil
}

// fills gc.sortedGraphImports
func readHeaderImports(
	r *bufio.Reader, sourceStage Stage, graph NamedGraph, gc *graphReadingContext,
) error {
	// the number of explicitly **imported** NamedGraphs
	graphImportCount, err := readUint(r)
	if err != nil {
		return err
	}
	gc.sortedImportedGraphs = make([]namedGraphAndIndexedNodes, 0, gc.capacity(graphImportCount))
	// loop over all imported NamedGraph, sorted alphabetically according the IRI (e.g. a URN-UUID)
	for i := uint(0); i < graphImportCount; i++ {
		// the IRI (i.e. URN-UUID for application NamedGraphs or the standard URL/URN) string of the imported NamedGraph;
		// might be an sortedReferencedGraphs IRI managed by another organization
		importURI, err := readString(r)
		if err != nil {
			return err
		}
		ig := sourceStage.referencedGraphByURI(importURI)
		graph.AddImport(ig)
		gc.sortedImportedGraphs = append(gc.sortedImportedGraphs, namedGraphAndIndexedNodes{graph: ig})
	}
	return nil
}

// read urn:uuid: beginning string, extract as uuid
func getUUID(urnStr string) (parsedUUID uuid.UUID, err error) {
	uuidStr := strings.TrimPrefix(urnStr, "urn:uuid:")
	if len(uuidStr) == len(urnStr) {
		err = errNotaUUID
		return
	}
	return uuid.Parse(uuidStr)
}

// Reads the dictionary section of a binary SST file and fills gc.sortedNodes
func readDictionary(r *bufio.Reader, graph NamedGraph, gc *graphReadingContext) error {
	var err error
	iriNodeCount, err := readUint(r)
	if err != nil {
		panic(err)
	}
	GlobalLogger.Debug("readDictionary: ", zap.Uint("iriNodeCount", iriNodeCount))

	blankNodeCount, err := readUint(r)
	if err != nil {
		panic(err)
	}
	GlobalLogger.Debug("readDictionary: ", zap.Uint("blankNodeCount", blankNodeCount))
	var tripleCount int
	tripleCount, gc.sortedNodes, err = gatherTriplesForReading(r, graph.(*namedGraph), iriNodeCount,
		make([]IBNode, 0, gc.capacity(iriNodeCount)+gc.capacity(blankNodeCount)), gc)
	if err != nil {
		return err
	}

	// handle blank nodes
	// SST files do not persist blank node UUIDs. To ensure that multiple reads
	// of the same file produce identical in-memory state (aiding debugging and
	// in-memory diff alignment), each blank node is reconstructed with a
	// deterministic type 5 UUID derived from the graph ID and its index position.
	for i := uint(0); i < blankNodeCount; i++ {
		allocatedTriplexCnt, err := readUint(r)
		if err != nil {
			panic(err)
		}
		if err := gc.allocate(allocatedTriplexCnt); err != nil {
			return err
		}
		var d IBNode
		d, tripleCount = graph.createAllocatedNode("", blankNodeType, tripleCount, int(allocatedTriplexCnt))
		uuidData := [11]byte{'b'}
		uuidDataLen := binary.PutUvarint(uuidData[1:], uint64(i))
		err = d.asUuidIBNode().setFragment(uuid.NewSHA1(graph.ID(), uuidData[0:uuidDataLen+1]))
		if err != nil {
			return err
		}
		gc.sortedNodes = append(gc.sortedNodes, d)
	}
	if err := gc.reserve(); err != nil {
		return err
	}
	graph.allocateTriplexes(tripleCount)
	gc.graphOffsets = make([]int, len(gc.sortedImportedGraphs)+len(gc.sortedReferencedGraphs)+1)
	gc.graphOffsets[0] = 0
	graphOffsetTop := int(iriNodeCount + blankNodeCount)
	// imported NamedGraphs
	for i := range gc.sortedImportedGraphs {
		referencedTreeCount, err := readUint(r)
		if err != nil {
			return err
		}
		importedNamedGraph := gc.sortedImportedGraphs[i].graph
		importedTriplexCount, nodes, err := gatherTriplesForReading(r, importedNamedGraph.(*namedGraph), referencedTreeCount,
			make([]IBNode, 0, gc.capacity(referencedTreeCount)), gc)
		if err != nil {
			return err
		}
		gc.sortedImportedGraphs[i].sortedNodes = nodes
		if err := gc.reserve(); err != nil {
			return err
		}
		importedNamedGraph.allocateTriplexes(importedTriplexCount)
		gc.graphOffsets[i+1], graphOffsetTop = graphOffsetTop, graphOffsetTop+int(referencedTreeCount)
	}
	for i := range gc.sortedReferencedGraphs {
		referencedTreeCount, err := readUint(r)
		if err != nil {
			return err
		}
		ng := gc.sortedReferencedGraphs[i].graph.(*namedGraph)
		tripleCount, nodes, err := gatherTriplesForReading(r, ng, referencedTreeCount, make([]IBNode, 0, gc.capacity(referencedTreeCount)), gc)
		if err != nil {
			return err
		}
		gc.sortedReferencedGraphs[i].sortedNodes = nodes
		if err := gc.reserve(); err != nil {
			return err
		}
		ng.allocateTriplexes(tripleCount)
		gc.graphOffsets[i+len(gc.sortedImportedGraphs)+1], graphOffsetTop = graphOffsetTop, graphOffsetTop+int(referencedTreeCount)
	}
	gc.nodeCount = uint(graphOffsetTop)
	return nil
}

func gatherTriplesForReading(
	r *bufio.Reader,
	ng *namedGraph,
	nodeCount uint,
	sortedNodes []IBNode,
	gc *graphReadingContext,
) (tripleCount int, _ []IBNode, err error) {
	if ng != nil {
		GlobalLogger.Debug("gatherTriplesForReading: ", zap.String("NG BaseIRI", ng.baseIRI))
	} else {
		GlobalLogger.Debug("gatherTriplesForReading with ng == nil")
	}
	for i := uint(0); i < nodeCount; i++ {
		fragment, err := readString(r)
		if err != nil {
			panic(err)
		}

		allocatedTriplexCnt, err := readUint(r)
		if err != nil {
			panic(err)
		}
		if err := gc.allocate(allocatedTriplexCnt); err != nil {
			return 0, nil, err
		}

		var node IBNode
		node, tripleCount = ng.createAllocatedNode(
			fragment,
			iriNodeType,
			tripleCount,
			int(allocatedTriplexCnt),
		)
		sortedNodes = append(sortedNodes, node)
	}
	return tripleCount, sortedNodes, nil
}

// reads the content section of a binary SST file;
// loop over gc.sortedNodes
func readContent(r *bufio.Reader, gc *graphReadingContext) error {
	for _, s := range gc.sortedNodes {
		collection, err := readSstNodeTriples(r, gc, s)
		if err != nil {
			return err
		}
		literalTripleCount, err := readUint(r)
		if err != nil {
			return err
		}
		for i := uint(0); i < literalTripleCount; i++ {
			p, err := readIBNode(r, gc)
			if err != nil {
				return err
			}
			err = readLiteral(r, true, func(o Literal) {
				collection.literal(s, p, o)
			}, func(l LiteralCollection) {
				collection.literal(s, p, l)
			})
			if err != nil {
				return err
			}
		}
		if err := collection.finish(s); err != nil {
			return err
		}
		if gc.migration != nil && collection.migration.used {
			gc.migration.literalSlots = true
		}
	}
	return nil
}

func readSstNodeTriples(r *bufio.Reader, gc *graphReadingContext, s IBNode) (sstCollectionReadState, error) {
	var collection sstCollectionReadState
	if gc.migration != nil {
		collection.migration = &legacyCollectionReadState{}
	}
	nodeTripleCount, err := readUint(r)
	if err != nil {
		return collection, err
	}
	for range nodeTripleCount {
		p, err := readIBNode(r, gc)
		if err != nil {
			return collection, err
		}
		objIndex, err := readUint(r)
		if err != nil {
			return collection, err
		}
		// N denotes a Literal slot, not a Node to restore. In particular,
		// the ordinary (F,F) pair may be the actual rdf:first member.
		var object IBNode
		if objIndex != gc.nodeCount || !p.Is(rdfFirst) {
			object, err = gc.nodeAt(objIndex)
			if err != nil {
				return collection, err
			}
		}
		collection.node(s, p, object)
	}
	return collection, nil
}

func readIBNode(r *bufio.Reader, gc *graphReadingContext) (IBNode, error) {
	index, err := readUint(r)
	if err != nil {
		return nil, err
	}
	return gc.nodeAt(index)
}

func (gc *graphReadingContext) nodeAt(index uint) (IBNode, error) {
	if index >= gc.nodeCount {
		return nil, wrapError(fmt.Errorf("%w: node index %d outside dictionary of %d nodes", ErrInvalidSST, index, gc.nodeCount))
	}
	offset := sort.SearchInts(gc.graphOffsets, int(index))
	if offset >= len(gc.graphOffsets) || gc.graphOffsets[offset] != int(index) {
		offset--
	}
	for offset != len(gc.graphOffsets)-1 && gc.graphOffsets[offset] == gc.graphOffsets[offset+1] {
		offset++
	}
	var returnIB IBNode
	switch {
	case offset == 0:
		returnIB = gc.sortedNodes[index]
	case offset <= len(gc.sortedImportedGraphs):
		returnIB = gc.sortedImportedGraphs[offset-1].sortedNodes[index-uint(gc.graphOffsets[offset])]
	default:
		returnIB = gc.sortedReferencedGraphs[offset-len(gc.sortedImportedGraphs)-1].sortedNodes[index-uint(gc.graphOffsets[offset])]
	}
	return returnIB, nil
}

func readLiteral(r *bufio.Reader, allowCollection bool, literalCallback func(Literal), literalCollectionCallback func(l LiteralCollection)) error {
	lc, cc := literalCallback, literalCollectionCallback
	if lc == nil {
		lc = func(Literal) {}
	}
	if cc == nil {
		cc = func(LiteralCollection) {}
	}
	kind, err := readUint(r)
	if err != nil {
		return err
	}
	switch k := writtenLiteralKind(kind); k {
	case writtenLiteralString:
		value, err := readString(r)
		if err != nil {
			return err
		}
		lc(String(value))

	case writtenLiteralByte:
		value, err := readByte(r)
		if err != nil {
			return err
		}
		lc(Byte(value))
	case writtenLiteralShort:
		value, err := readShort(r)
		if err != nil {
			return err
		}
		lc(Short(value))
	case writtenLiteralInt:
		value, err := readInt(r)
		if err != nil {
			return err
		}
		lc(Int(value))
	case writtenLiteralLong:
		value, err := readLong(r)
		if err != nil {
			return err
		}
		lc(Long(value))
	case writtenLiteralUnsignedByte:
		value, err := readUnsignedByte(r)
		if err != nil {
			return err
		}
		lc(UnsignedByte(value))
	case writtenLiteralUnsignedShort:
		value, err := readUnsignedShort(r)
		if err != nil {
			return err
		}
		lc(UnsignedShort(value))
	case writtenLiteralUnsignedInt:
		value, err := readUnsignedInt(r)
		if err != nil {
			return err
		}
		lc(UnsignedInt(value))
	case writtenLiteralUnsignedLong:
		value, err := readUnsignedLong(r)
		if err != nil {
			return err
		}
		lc(UnsignedLong(value))
	case writtenLiteralLangString:
		value, err := readString(r)
		if err != nil {
			return err
		}
		lang, err := readString(r)
		if err != nil {
			return err
		}
		if !IsValidLangTag(lang) {
			return wrapError(fmt.Errorf("invalid language tag: %q", lang))
		}
		lc(LangString{Val: value, LangTag: lang})
	case writtenLiteralInteger:
		value, err := readInt64(r)
		if err != nil {
			return err
		}
		lc(IntegerOf(value))
	case writtenLiteralIntegerText:
		value, err := readString(r)
		if err != nil {
			return err
		}
		integer, err := NewInteger(value)
		if err != nil {
			return err
		}
		lc(integer)
	case writtenLiteralPositiveInteger, writtenLiteralNonNegativeInteger, writtenLiteralNegativeInteger, writtenLiteralNonPositiveInteger:
		value, err := readString(r)
		if err != nil {
			return err
		}
		integer, err := NewTypedString(value, restrictedIntegerDataType(k))
		if err != nil {
			return err
		}
		lc(integer)
	case writtenLiteralDouble:
		value, err := readFloat64(r)
		if err != nil {
			return err
		}
		lc(Double(value))
	case writtenLiteralDecimal:
		value, err := readString(r)
		if err != nil {
			return err
		}
		decimal, err := NewDecimal(value)
		if err != nil {
			return err
		}
		lc(decimal)
	case writtenLiteralFloat:
		value, err := readFloat32(r)
		if err != nil {
			return err
		}
		lc(Float(value))
	case writtenLiteralBoolean:
		value, err := readUint(r)
		if err != nil {
			return err
		}
		var b bool
		if value != 0 {
			b = true
		}
		lc(Boolean(b))
	case writtenLiteralDate:
		value, err := readString(r)
		if err != nil {
			return err
		}
		lc(TypedString{Val: value, Type: &literalTypeDate.ibNode})
	case writtenLiteralDateTime:
		value, err := readString(r)
		if err != nil {
			return err
		}
		lc(TypedString{Val: value, Type: &literalTypeDateTime.ibNode})
	case writtenLiteralDateTimeStamp:
		value, err := readString(r)
		if err != nil {
			return err
		}
		lc(TypedString{Val: value, Type: &literalTypeDateTimeStamp.ibNode})
	case writtenLiteralCollection:
		if allowCollection {
			memberCount, err := readUint(r)
			if err != nil {
				return err
			}
			// Members grow as read, so a count the content cannot back fails at its end instead of allocating up front.
			var members []Literal
			for range memberCount {
				if err := readLiteral(r, false, func(m Literal) { members = append(members, m) }, nil); err != nil {
					return err
				}
			}
			if len(members) == 0 {
				return wrapError(errors.New("empty LiteralCollection"))
			}
			list := NewLiteralCollection(members[0], members[1:]...)
			cc(list)
			break
		}
		fallthrough
	default:
		panic(fmt.Sprintf("unsupported literal kind %v", k))
	}
	return nil
}

// readString reads a string from a binary SST file
func readString(r *bufio.Reader) (string, error) {
	strLen, err := readUint(r)
	if err != nil {
		panic(err)
	}
	if strLen > maxSSTStringBytes {
		return "", fmt.Errorf("SST string length %d exceeds limit %d", strLen, maxSSTStringBytes)
	}
	strBytes := make([]byte, int(strLen))
	_, err = io.ReadFull(r, strBytes)
	if err != nil {
		panic(err)
	}
	// fmt.Println("readString: ", string(strBytes))

	return *(*string)(unsafe.Pointer(&strBytes)), nil
}

func readInt64(r io.ByteReader) (int64, error) {
	return binary.ReadVarint(r)
}

func readByte(r io.Reader) (int8, error) {
	var buf [1]byte
	_, err := io.ReadFull(r, buf[:])
	if err != nil {
		return 0, err
	}
	return int8(buf[0]), nil
}

func readShort(r io.Reader) (int16, error) {
	var buf [2]byte
	_, err := io.ReadFull(r, buf[:])
	if err != nil {
		return 0, err
	}
	return int16(binary.BigEndian.Uint16(buf[:])), nil
}

func readInt(r io.Reader) (int32, error) {
	var buf [4]byte
	_, err := io.ReadFull(r, buf[:])
	if err != nil {
		return 0, err
	}
	return int32(binary.BigEndian.Uint32(buf[:])), nil
}

func readLong(r io.Reader) (int64, error) {
	var buf [8]byte
	_, err := io.ReadFull(r, buf[:])
	if err != nil {
		return 0, err
	}
	return int64(binary.BigEndian.Uint64(buf[:])), nil
}

func readUnsignedByte(r io.Reader) (uint8, error) {
	var buf [1]byte
	_, err := io.ReadFull(r, buf[:])
	if err != nil {
		return 0, err
	}
	return buf[0], nil
}

func readUnsignedShort(r io.Reader) (uint16, error) {
	var buf [2]byte
	_, err := io.ReadFull(r, buf[:])
	if err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint16(buf[:]), nil
}

func readUnsignedInt(r io.Reader) (uint32, error) {
	var buf [4]byte
	_, err := io.ReadFull(r, buf[:])
	if err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint32(buf[:]), nil
}

func readUnsignedLong(r io.Reader) (uint64, error) {
	var buf [8]byte
	_, err := io.ReadFull(r, buf[:])
	if err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint64(buf[:]), nil
}

func readFloat64(r io.Reader) (float64, error) {
	// New format: read 8 bytes as big-endian IEEE 754
	var buf [8]byte
	_, err := io.ReadFull(r, buf[:])
	if err != nil {
		return 0, err
	}
	u := binary.BigEndian.Uint64(buf[:])
	return math.Float64frombits(u), nil
}

func readFloat32(r io.Reader) (float32, error) {
	// Read 4 bytes as big-endian IEEE 754
	var buf [4]byte
	_, err := io.ReadFull(r, buf[:])
	if err != nil {
		return 0, err
	}
	u := binary.BigEndian.Uint32(buf[:])
	return math.Float32frombits(u), nil
}

// readUint reads a variable length integer value from a binary SST file
func readUint(r io.ByteReader) (uint, error) {
	i, err := binary.ReadUvarint(r)
	// fmt.Println("readUint: ", i, err)
	return uint(i), err
}

// ReadStageFromSstFiles read sst binary SST files in a provided file system directory into a new Stage and returns it.
func ReadStageFromSstFiles(stageDir fs.FS, mode TriplexMode) (Stage, error) {
	st := OpenStage(mode)
	if st == nil {
		return nil, wrapError(fmt.Errorf("%w: %d", ErrUnsupportedTriplexMode, mode))
	}
	var merged bool
	err := fs.WalkDir(stageDir, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if d.IsDir() {
			return nil
		}

		dgFile, err := stageDir.Open(path)
		if err != nil {
			return fmt.Errorf("failed to open SST file %s: %w", path, err)
		}

		ng, readErr := SstRead(bufio.NewReader(dgFile), mode)
		closeErr := dgFile.Close()
		if readErr != nil {
			return fmt.Errorf("failed to read SST file %s: %w", path, readErr)
		}
		if closeErr != nil {
			return fmt.Errorf("failed to close SST file %s: %w", path, closeErr)
		}

		if _, err := st.(*stage).moveAndMerge(context.TODO(), ng.Stage(), false); err != nil {
			return fmt.Errorf("failed to merge SST file %s: %w", path, err)
		}
		merged = true
		return nil
	})
	if err == nil && merged {
		err = st.(*stage).rebuildDerivedTriplexes()
	}
	return st, err
}
