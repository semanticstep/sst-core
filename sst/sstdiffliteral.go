// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bufio"
	"fmt"
	"io"
	"strings"
)

// readDiffLiteralTriple decodes a Literal Triple and translates its predicate index.
func readDiffLiteralTriple(r *bufio.Reader, readerSource int, translations []originToTranslated) (n sstDiffPredicateIndexWithLiteralT, err error) {
	n.pred, err = readUint(r)
	if err != nil {
		return n, err
	}
	n.pred = diffTranslateNode(n.pred, translations)
	n.sstDiffLiteralT, err = readDiffLiteral(r, readerSource)
	return n, err
}

// writeDiffLiteralValue encodes Literal values with corrected Long and LiteralCollection handling.
func writeDiffLiteralValue(value sstDiffLiteralT, scratch *varintBufT, w io.Writer) error {
	if value.kind == writtenLiteralLong {
		if err := writeUint(uint(value.kind), scratch, w); err != nil {
			return err
		}
		return writeLong(value.value.(int64), scratch, w)
	}
	if value.kind == writtenLiteralCollection {
		if err := writeUint(uint(value.kind), scratch, w); err != nil {
			return err
		}
		members := value.value.([]sstDiffLiteralT)
		if err := writeUint(uint(len(members)), scratch, w); err != nil {
			return err
		}
		for _, member := range members {
			if err := writeDiffLiteralValue(member, scratch, w); err != nil {
				return err
			}
		}
		return nil
	}
	return diffWriteCombinedLiteral(value, scratch, w)
}

// compareDiffLiteral orders Literal values, including language tags and collection member datatypes.
func compareDiffLiteral(a, b interface{}) (int, error) {
	if a, ok := a.(LangString); ok {
		b := b.(LangString)
		if order := strings.Compare(a.Val, b.Val); order != 0 {
			return order, nil
		}
		return strings.Compare(a.LangTag, b.LangTag), nil
	}
	if a, ok := a.([]sstDiffLiteralT); ok {
		b := b.([]sstDiffLiteralT)
		for i := 0; i < min(len(a), len(b)); i++ {
			if a[i].kind < b[i].kind {
				return -1, nil
			}
			if a[i].kind > b[i].kind {
				return 1, nil
			}
			order, err := compareDiffLiteral(a[i].value, b[i].value)
			if order != 0 || err != nil {
				return order, err
			}
		}
		switch {
		case len(a) < len(b):
			return -1, nil
		case len(a) > len(b):
			return 1, nil
		default:
			return 0, nil
		}
	}
	return diffCompareLiteralValue(a, b)
}

// diffLiteralTerm preserves the encoded datatype when preparing display values.
func diffLiteralTerm(value sstDiffLiteralT) (Term, error) {
	switch value.kind {
	case writtenLiteralString:
		return String(value.value.(string)), nil
	case writtenLiteralDecimal:
		return NewDecimal(value.value.(string))
	case writtenLiteralDate:
		return TypedString{Val: value.value.(string), Type: &literalTypeDate.ibNode}, nil
	case writtenLiteralLangString:
		return value.value.(LangString), nil
	case writtenLiteralBoolean:
		return Boolean(value.value.(uint) != 0), nil
	case writtenLiteralInteger:
		return IntegerOf(value.value.(int64)), nil
	case writtenLiteralIntegerText:
		return NewInteger(value.value.(string))
	case writtenLiteralPositiveInteger, writtenLiteralNonNegativeInteger, writtenLiteralNegativeInteger, writtenLiteralNonPositiveInteger:
		return NewTypedString(value.value.(string), restrictedIntegerDataType(value.kind))
	case writtenLiteralLong:
		return Long(value.value.(int64)), nil
	case writtenLiteralInt:
		return Int(value.value.(int32)), nil
	case writtenLiteralShort:
		return Short(value.value.(int16)), nil
	case writtenLiteralByte:
		return Byte(value.value.(int8)), nil
	case writtenLiteralUnsignedLong:
		return UnsignedLong(value.value.(uint64)), nil
	case writtenLiteralUnsignedInt:
		return UnsignedInt(value.value.(uint32)), nil
	case writtenLiteralUnsignedShort:
		return UnsignedShort(value.value.(uint16)), nil
	case writtenLiteralUnsignedByte:
		return UnsignedByte(value.value.(uint8)), nil
	case writtenLiteralDouble:
		return Double(value.value.(float64)), nil
	case writtenLiteralFloat:
		return Float(value.value.(float32)), nil
	case writtenLiteralDateTime:
		return TypedString{Val: value.value.(string), Type: &literalTypeDateTime.ibNode}, nil
	case writtenLiteralDateTimeStamp:
		return TypedString{Val: value.value.(string), Type: &literalTypeDateTimeStamp.ibNode}, nil
	case writtenLiteralCollection:
		values := value.value.([]sstDiffLiteralT)
		if len(values) == 0 {
			return nil, wrapError(fmt.Errorf("%w: empty LiteralCollection", ErrInvalidDiff))
		}
		members := make([]Literal, len(values))
		for i, value := range values {
			term, err := diffLiteralTerm(value)
			if err != nil {
				return nil, err
			}
			member, ok := term.(Literal)
			if !ok {
				return nil, wrapError(fmt.Errorf("%w: nested LiteralCollection", ErrInvalidDiff))
			}
			members[i] = member
		}
		return NewLiteralCollection(members[0], members[1:]...), nil
	default:
		return nil, wrapError(fmt.Errorf("unsupported diff Literal kind: %d", value.kind))
	}
}

// diffLiteralText uses the common precision-preserving Literal display.
func diffLiteralText(value Literal) string {
	return literalToString(value)
}
