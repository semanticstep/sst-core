// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"math/bits"

	"go.uber.org/zap"
)

// Migration decoding is isolated from ordinary SST and Diff reads.
type legacySSTReadState struct {
	literalSlots bool
}

type legacyCollectionReadState struct {
	explicitSlots bool
	used          bool
}

func (l *legacyCollectionReadState) literal(c *sstCollectionReadState, value Term) {
	for c.nextLiteral < len(c.members) {
		i := c.nextLiteral
		c.nextLiteral++
		member := c.members[i]
		if member == nil || !l.explicitSlots && member.(IBNode).Is(rdfFirst) {
			c.members[i] = value
			l.used = !l.explicitSlots
			return
		}
	}
	c.err = wrapError(fmt.Errorf("%w: Collection Literal without a position slot", ErrInvalidSST))
}

func (l *legacyCollectionReadState) validate(members []Term) error {
	if l.used {
		for _, member := range members {
			if node, ok := member.(IBNode); ok && node.Is(rdfFirst) {
				return wrapError(fmt.Errorf("%w: unfilled legacy Collection Literal slot", ErrInvalidSST))
			}
		}
	}
	return nil
}

// ReadLegacySST reads SST files with the current float encoding and historical
// Collection Literal slots.
//
// Deprecated: Use SstRead for current SST files. Retained for migration of
// historical Collection Literal slots to the current encoding.
func ReadLegacySST(r *bufio.Reader, mode TriplexMode) (NamedGraph, error) {
	gc := graphReadingContext{migration: &legacySSTReadState{}}
	return readSstGraph(r, mode, &gc)
}

// A private migration view can read old content while restoring the index after
// an upgrade rollback. It shares the DB and must never escape or be closed.
func (r *localFullRepository) upgradeReadView() *localFullRepository {
	view := &localFullRepository{
		db: r.db, url: r.url, config: r.config, authInfo: r.authInfo, accessRight: r.accessRight,
		migrationGraphReader: ReadLegacySST,
	}
	view.state.Store(int32(stateOpen))
	return view
}

func readFloat64Old(r io.ByteReader) (float64, error) {
	i, err := binary.ReadUvarint(r)
	if err != nil {
		return 0, err
	}
	return bitsToFloat64(i), nil
}

// Copied from encoding/gob/float64FromBits.
func bitsToFloat64(u uint64) float64 {
	v := bits.ReverseBytes64(u)
	return math.Float64frombits(v)
}

// SstReadOld reads SST files with the historical Uvarint float64 encoding.
//
// Deprecated: Use SstRead for current SST files. Retained for migration of SST
// files with the historical float64 encoding.
//
//nolint:revive // Preserve the existing public migration reader name.
func SstReadOld(r *bufio.Reader, mode TriplexMode) (NamedGraph, error) {
	st := OpenStage(mode)
	if st == nil {
		return nil, wrapError(fmt.Errorf("%w: %d", ErrUnsupportedTriplexMode, mode))
	}
	graphID, graphIRI, err := sstReadGraphID(r)
	if err != nil {
		return nil, err
	}
	GlobalLogger.Debug("SstReadOld", zap.String("graphIRI", graphIRI))

	var ng NamedGraph
	if graphIRI == "" {
		ng = st.CreateNamedGraph(IRI(graphID.URN()))
	} else {
		ng = st.CreateNamedGraph(IRI(graphIRI))
	}

	gc := graphReadingContext{migration: &legacySSTReadState{}}
	err = readHeader(r, st, ng, &gc)
	if err != nil {
		panic(err)
	}
	// reads the dictionary section of the binary SST file
	err = readDictionary(r, ng, &gc)
	if err != nil {
		panic(err)
	}
	// reads the content section of a binary SST file (using old float64 format)
	err = readContentOld(r, &gc)
	if err != nil {
		panic(err)
	}
	_, err = r.ReadByte()
	if !errors.Is(err, io.EOF) {
		return ng, ErrEOFExpected
	}
	return ng, nil
}

// readContentOld is identical to readContent but uses readLiteralOld instead of readLiteral.
// This is used for reading legacy SST files that used the old float64 encoding.
func readContentOld(r *bufio.Reader, gc *graphReadingContext) error {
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
			err = readLiteralOld(r, true, func(o Literal) {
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
	}
	return nil
}

// readLiteralOld is the migration decoder for historical float64 encoding.
func readLiteralOld(r *bufio.Reader, allowCollection bool, literalCallback func(Literal), literalCollectionCallback func(l LiteralCollection)) error {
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
	case writtenLiteralDouble:
		value, err := readFloat64Old(r)
		if err != nil {
			return err
		}
		lc(Double(value))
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
				if err := readLiteralOld(r, false, func(m Literal) { members = append(members, m) }, nil); err != nil {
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
