// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/google/uuid"

	"go.uber.org/zap"
)

// diffTriplesForSnapshots derives display Triples without changing a directional payload.
func diffTriplesForSnapshots(from, to []byte) ([]DiffTriple, error) {
	var info sstDiffWriteInfo
	rows, err := writeSstDiffPayload(bufio.NewReader(bytes.NewReader(from)), bufio.NewReader(bytes.NewReader(to)), io.Discard, true, &info, nil)
	if err != nil {
		return nil, err
	}
	if !info.hasBlankNodes {
		return rows, nil
	}
	return diffViewTriplesForSnapshots(from, to)
}

// diffViewTriplesForSnapshots renders Blank-Node-aware rows from complete snapshots.
func diffViewTriplesForSnapshots(from, to []byte) ([]DiffTriple, error) {
	oldView, err := readDiffView(from)
	if err != nil {
		return nil, err
	}
	defer oldView.graph.Stage().Close()
	newView, err := readDiffView(to)
	if err != nil {
		return nil, err
	}
	defer newView.graph.Stage().Close()
	return renderDiffViews(oldView, newView), nil
}

// applySstDelta applies a delta while preserving the NamedGraph IRI and cleaning up on errors.
func applySstDelta(mode TriplexMode, rBase *bufio.Reader, rDiff *bufio.Reader) (result NamedGraph, err error) {
	defer diffRecover(&err)
	if !isSupportedTriplexMode(mode) {
		return nil, wrapError(fmt.Errorf("%w: %d", ErrUnsupportedTriplexMode, mode))
	}
	var graphIRI string
	if rBase != nil {
		err := readHeaderMagic(rBase)
		if err != nil {
			return nil, err
		}
		graphURL, err := readString(rBase)
		if err != nil {
			return nil, err
		}
		GlobalLogger.Debug("readString from base", zap.String("graphURL", graphURL))
		graphIRI = graphURL
	} else {
		return nil, ErrMissingBaseFile
	}

	st := OpenStage(mode)
	defer func() {
		if p := recover(); p != nil {
			err = diffPanicError(p)
		}
		if err != nil {
			st.Close()
			result = nil
		}
	}()
	// create the NamedGraph for the base sst file
	ng := st.CreateNamedGraph(IRI(graphIRI))

	var gc graphDiffReadingContext
	GlobalLogger.Debug("diffReadHeader start")
	err = diffReadHeader(ng, &gc, rBase, rDiff)
	if err != nil {
		return ng, err
	}

	GlobalLogger.Debug("diffReadDictionary start")
	err = diffReadDictionary(ng, &gc, rBase, rDiff)
	if err != nil {
		return ng, err
	}
	// Use the same positional identities as SstRead so equal ownership paths
	// retain the reconstructed target dictionary order on serialization.
	blankIndex := uint64(0)
	for _, node := range gc.sortedNodes {
		if node.IsBlankNode() {
			data := [11]byte{'b'}
			n := binary.PutUvarint(data[1:], blankIndex)
			if err = node.asUuidIBNode().setFragment(uuid.NewSHA1(ng.ID(), data[:n+1])); err != nil {
				return ng, err
			}
			blankIndex++
		}
	}

	GlobalLogger.Debug("diffReadContent start")
	err = diffReadContent(&gc, rBase, rDiff)
	if err != nil {
		return ng, err
	}

	// check if bufio.Reader still has left content to be read
	_, err = rBase.ReadByte()
	if !errors.Is(err, io.EOF) {
		return nil, wrapError(ErrEOFExpected)
	}

	_, err = rDiff.ReadByte()
	if !errors.Is(err, io.EOF) {
		return nil, wrapError(ErrEOFExpected)
	}

	return ng, nil
}

// readDiffLiteral decodes a Literal or LiteralCollection for the corrected Diff codec.
func readDiffLiteral(r *bufio.Reader, readerSource int) (n sstDiffLiteralT, err error) {
	k, err := readUint(r)
	if err != nil {
		return
	}
	if readerSource == 0 {
		GlobalLogger.Debug("read from from", zap.Uint("literal kind", k))
	} else {
		GlobalLogger.Debug("read from to", zap.Uint("literal kind", k))
	}

	n.kind = writtenLiteralKind(k)
	switch n.kind {
	case writtenLiteralString, writtenLiteralDecimal, writtenLiteralDate, writtenLiteralDateTime, writtenLiteralDateTimeStamp, writtenLiteralIntegerText:
		n.value, err = readString(r)
		if err != nil {
			return
		}
		if readerSource == 0 {
			GlobalLogger.Debug("read from from", zap.String("string", n.value.(string)))
		} else {
			GlobalLogger.Debug("read from to", zap.String("string", n.value.(string)))
		}
	case writtenLiteralPositiveInteger, writtenLiteralNonNegativeInteger, writtenLiteralNegativeInteger, writtenLiteralNonPositiveInteger:
		n.value, err = readString(r)
		if err != nil {
			return n, err
		}
	case writtenLiteralLangString:
		var value, lang string
		value, err = readString(r)
		if err != nil {
			return
		}
		lang, err = readString(r)
		if err != nil {
			return
		}
		if !IsValidLangTag(lang) {
			return n, wrapError(fmt.Errorf("invalid language tag: %q", lang))
		}
		n.value = LangString{Val: value, LangTag: lang}
	case writtenLiteralInteger:
		n.value, err = readInt64(r)
		if err != nil {
			return
		}
	case writtenLiteralDouble:
		n.value, err = readFloat64(r)
		if err != nil {
			return
		}
	case writtenLiteralFloat:
		n.value, err = readFloat32(r)
		if err != nil {
			return
		}

	case writtenLiteralByte:
		n.value, err = readByte(r)
		if err != nil {
			return
		}
	case writtenLiteralShort:
		n.value, err = readShort(r)
		if err != nil {
			return
		}
	case writtenLiteralInt:
		n.value, err = readInt(r)
		if err != nil {
			return
		}
	case writtenLiteralLong:
		n.value, err = readLong(r)
		if err != nil {
			return
		}
	case writtenLiteralUnsignedByte:
		n.value, err = readUnsignedByte(r)
		if err != nil {
			return
		}
	case writtenLiteralUnsignedShort:
		n.value, err = readUnsignedShort(r)
		if err != nil {
			return
		}
	case writtenLiteralUnsignedInt:
		n.value, err = readUnsignedInt(r)
		if err != nil {
			return
		}
	case writtenLiteralUnsignedLong:
		n.value, err = readUnsignedLong(r)
		if err != nil {
			return
		}
	case writtenLiteralBoolean:
		n.value, err = readUint(r)
		if err != nil {
			return
		}
	case writtenLiteralCollection:
		var memberCnt uint
		memberCnt, err = readUint(r)
		if err != nil {
			return
		}
		lc := make([]sstDiffLiteralT, memberCnt)
		for i := uint(0); i < memberCnt; i++ {
			lc[i], err = readDiffLiteral(r, readerSource)
			if err != nil {
				return
			}
		}
		n.value = lc
	default:
		err = fmt.Errorf("unsupported literal kind: %d", n.kind)
		return
	}
	return
}

// writeCorrectedLiteralTriples writes Literal changes and optionally records their display Triples.
func writeCorrectedLiteralTriples(fragment string, removed, added uint, d *sstDiffWriteContext, w io.Writer) error {
	err := writeUint((removed<<diffIdenticalOrModifiedOffset)|diffModifiedFlag, &d.varintBuf, w)
	if err != nil {
		return err
	}
	err = writeUint(added, &d.varintBuf, w)
	if err != nil {
		return err
	}
	GlobalLogger.Debug("writeDiff literal triples", zap.Uint("removed", removed), zap.Uint("shifted", (removed<<diffIdenticalOrModifiedOffset|diffModifiedFlag)), zap.Uint("added", added))
	// Unchanged Literal content is read from the base, without a diff span.
	if removed+added == 0 {
		d.literalTripleBuf = d.literalTripleBuf[:0]
		return nil
	}
	for _, lt := range d.literalTripleBuf {
		flag := lt.pred & diffSameRemovedOrAddedMask
		// if (lt.pred & diffSameRemovedOrAddedMask) == 0, it means this value a same triple counts
		if flag == 0 {
			err := writeUint(lt.pred, &d.varintBuf, w)
			GlobalLogger.Debug("writeDiff literal triple", zap.Uint("same triple counts", lt.pred>>diffSameRemovedOrAddedOffset), zap.Uint("shifted", lt.pred))
			if err != nil {
				return err
			}
		} else {
			err = writeUint(lt.pred, &d.varintBuf, w)
			GlobalLogger.Debug("writeDiff literal triple", zap.Uint("pred index", lt.pred>>diffSameRemovedOrAddedOffset), zap.Uint("shifted", lt.pred))
			if err != nil {
				return err
			}
			err = writeDiffLiteralValue(lt.sstDiffLiteralT, &d.varintBuf, w)
			GlobalLogger.Debug("writeDiff literal triple", zap.Uint("objKind", uint(lt.sstDiffLiteralT.kind)), zap.String("ObjKind", literalKindUintToString(lt.sstDiffLiteralT.kind)), zap.String("objValue", fmt.Sprintf("%v", lt.sstDiffLiteralT.value)))
			if err != nil {
				return err
			}
			if !d.recordTriples {
				continue
			}
			li, err := diffLiteralTerm(lt.sstDiffLiteralT)
			if err != nil {
				return err
			}
			switch flag {
			case diffRemovedFlag:
				d.sstDiffLiteralTripleIndex = append(d.sstDiffLiteralTripleIndex, sstDiffLiteralTripleIndex{
					flag: TripleRemoved,
					subj: fragment,
					// sub:         st.subIndex,
					pred: lt.pred >> diffSameRemovedOrAddedOffset,
					obj:  li,
				})
			case diffAddedFlag:
				d.sstDiffLiteralTripleIndex = append(d.sstDiffLiteralTripleIndex, sstDiffLiteralTripleIndex{
					flag: TripleAdded,
					subj: fragment,
					// sub:         st.subIndex,
					pred: lt.pred >> diffSameRemovedOrAddedOffset,
					obj:  li,
				})
			}
		}
	}
	d.literalTripleBuf = d.literalTripleBuf[:0]
	return nil
}
