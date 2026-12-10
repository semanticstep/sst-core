// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"context"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"

	"github.com/semanticstep/sst-core/sst"
)

type nativeOrderKind uint8

const (
	nativeUnordered nativeOrderKind = iota
	nativeNumericOrder
	nativeStringOrder
	nativeBooleanOrder
	nativeDateOrder
	nativeDateTimeOrder
)

// Ordering is separate from RDF Term identity. Exact numbers retain arbitrary
// precision; floating operands use SPARQL's float/double promotion rules.
type nativeOrderedValue struct {
	kind     nativeOrderKind
	exact    *big.Rat
	floating float64
	rank     uint8 // 0: integer/decimal, 1: float, 2: double.
	text     string
	boolean  bool
	instant  *big.Rat // Calendar seconds with an arbitrary-size Gregorian year.
	zoned    bool
}

func (r *nativeValidation) checkValueRanges(ctx context.Context, root sst.IBNode, rule *nativeShape, focus, value sst.Term) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if rule.minInclusive == nil && rule.minExclusive == nil && rule.maxInclusive == nil && rule.maxExclusive == nil {
		return nil
	}
	actual, err := nativeOrderedTerm(value)
	if err != nil {
		return err
	}
	for _, constraint := range []struct {
		bound     *nativeOrderedValue
		component string
		inclusive bool
		maximum   bool
	}{
		{rule.minInclusive, "MinInclusiveConstraintComponent", true, false},
		{rule.minExclusive, "MinExclusiveConstraintComponent", false, false},
		{rule.maxInclusive, "MaxInclusiveConstraintComponent", true, true},
		{rule.maxExclusive, "MaxExclusiveConstraintComponent", false, true},
	} {
		if constraint.bound == nil {
			continue
		}
		comparison, comparable := nativeCompareOrdered(*constraint.bound, actual)
		if constraint.maximum {
			comparison = -comparison // An upper bound reverses the accepted ordering.
		}
		if comparable && (comparison < 0 || (constraint.inclusive && comparison == 0)) {
			continue
		}
		if err := r.addResult(ctx, root, rule, focus, constraint.component, value); err != nil {
			return err
		}
	}
	return ctx.Err()
}

// Non-literals, language strings and ill-typed or incompatible values have no
// relational ordering. They yield violations rather than a fabricated ordering.
func nativeOrderedTerm(source sst.Term) (nativeOrderedValue, error) {
	if _, ok := source.(sst.Literal); !ok {
		return nativeOrderedValue{}, nil
	}
	term, err := nativeTermFromSST(source)
	if err != nil {
		return nativeOrderedValue{}, err
	}
	value := nativeOrderedValue{}
	lexical := strings.Trim(term.lexical, " \t\r\n")
	switch term.datatype {
	case nativeXSD + "string":
		value.kind, value.text = nativeStringOrder, term.lexical
	case nativeXSD + "boolean":
		value.boolean, err = strconv.ParseBool(lexical)
		if err == nil {
			value.kind = nativeBooleanOrder
		}
	case nativeXSD + "float", nativeXSD + "double":
		bits := 64
		value.rank = 2
		if term.datatype == nativeXSD+"float" {
			bits, value.rank = 32, 1
		}
		switch lexical {
		case "INF", "+INF":
			value.floating = math.Inf(1)
		case "-INF":
			value.floating = math.Inf(-1)
		case "NaN":
			value.floating = math.NaN()
		default:
			value.floating, err = strconv.ParseFloat(lexical, bits)
			if err != nil {
				return nativeOrderedValue{}, nil
			}
		}
		value.kind = nativeNumericOrder
	case nativeXSD + "decimal":
		if _, err := sst.NewDecimal(lexical); err == nil {
			value.exact, _ = new(big.Rat).SetString(lexical)
			value.kind = nativeNumericOrder
		}
	case nativeXSD + "integer", nativeXSD + "byte", nativeXSD + "short", nativeXSD + "int", nativeXSD + "long",
		nativeXSD + "unsignedByte", nativeXSD + "unsignedShort", nativeXSD + "unsignedInt", nativeXSD + "unsignedLong",
		nativeXSD + "positiveInteger", nativeXSD + "nonNegativeInteger", nativeXSD + "negativeInteger", nativeXSD + "nonPositiveInteger":
		if text, ok := source.(sst.TypedString); ok {
			if _, err := sst.NewTypedString(text.Val, text.Type); err != nil {
				return nativeOrderedValue{}, nil
			}
		}
		integer, err := sst.NewInteger(lexical)
		if err == nil {
			value.kind, value.exact = nativeNumericOrder, new(big.Rat).SetInt(integer.BigInt())
		}
	case nativeXSD + "date", nativeXSD + "dateTime", nativeXSD + "dateTimeStamp":
		if _, err := sst.NewTypedString(term.lexical, sst.IRI(term.datatype)); err != nil {
			return nativeOrderedValue{}, nil
		}
		value.kind = nativeDateTimeOrder
		if term.datatype == nativeXSD+"date" {
			value.kind = nativeDateOrder
		}
		value.instant, value.zoned = nativeCalendarPoint(lexical)
	}
	return value, nil
}

func nativeCompareOrdered(a, b nativeOrderedValue) (int, bool) {
	if a.kind == nativeUnordered || a.kind != b.kind {
		return 0, false
	}
	switch a.kind {
	case nativeNumericOrder:
		rank := max(a.rank, b.rank)
		if rank == 0 {
			return a.exact.Cmp(b.exact), true
		}
		x, y := a.promoteFloat(rank), b.promoteFloat(rank)
		if math.IsNaN(x) || math.IsNaN(y) {
			return 0, false
		}
		if x < y {
			return -1, true
		}
		if x > y {
			return 1, true
		}
		return 0, true
	case nativeStringOrder:
		return strings.Compare(a.text, b.text), true
	case nativeBooleanOrder:
		if a.boolean == b.boolean {
			return 0, true
		}
		if !a.boolean {
			return -1, true
		}
		return 1, true
	case nativeDateOrder, nativeDateTimeOrder:
		if a.zoned == b.zoned {
			return a.instant.Cmp(b.instant), true
		}
		// XSD calendar ordering uses the possible +/-14-hour timezone range
		// when only one operand has a timezone. Overlap is indeterminate.
		amin, amax := a.calendarInterval()
		bmin, bmax := b.calendarInterval()
		if amax.Cmp(bmin) < 0 {
			return -1, true
		}
		if amin.Cmp(bmax) > 0 {
			return 1, true
		}
		return 0, false
	case nativeUnordered:
		return 0, false
	}
	return 0, false
}

func (v nativeOrderedValue) promoteFloat(rank uint8) float64 {
	if v.rank != 0 {
		return v.floating // float was already rounded to its binary32 value.
	}
	if rank == 1 {
		value, _ := v.exact.Float32()
		return float64(value)
	}
	value, _ := v.exact.Float64()
	return value
}

func (v nativeOrderedValue) calendarInterval() (*big.Rat, *big.Rat) {
	if v.zoned {
		return v.instant, v.instant
	}
	margin := big.NewRat(14*3600, 1)
	return new(big.Rat).Sub(v.instant, margin), new(big.Rat).Add(v.instant, margin)
}

// Grammar and calendar bounds are checked by SST before extracting these fields.
var nativeCalendarLexical = regexp.MustCompile(`^(-?[0-9]{4,})-([0-9]{2})-([0-9]{2})(?:T([0-9]{2}):([0-9]{2}):([0-9]{2})(\.[0-9]+)?)?(Z|[+-][0-9]{2}:[0-9]{2})?$`)

func nativeCalendarPoint(lexical string) (*big.Rat, bool) {
	parts := nativeCalendarLexical.FindStringSubmatch(lexical)
	year, _ := new(big.Int).SetString(parts[1], 10)
	month, _ := strconv.Atoi(parts[2])
	day, _ := strconv.Atoi(parts[3])
	// Count Gregorian days relative to March 1 of year zero. Euclidean
	// division also handles negative years; the era remainder is 0..399.
	monthIndex := month - 3
	if month <= 2 {
		year.Sub(year, big.NewInt(1))
		monthIndex = month + 9
	}
	era, remainder := new(big.Int), new(big.Int)
	era.DivMod(year, big.NewInt(400), remainder)
	y := remainder.Int64()
	days := new(big.Int).Mul(era, big.NewInt(146097))
	days.Add(days, big.NewInt(365*y+y/4-y/100+int64((153*monthIndex+2)/5+day-1)))
	seconds := new(big.Int).Mul(days, big.NewInt(86400))
	hour, _ := strconv.Atoi(parts[4])
	minute, _ := strconv.Atoi(parts[5])
	second, _ := strconv.Atoi(parts[6])
	seconds.Add(seconds, big.NewInt(int64(hour*3600+minute*60+second)))
	point := new(big.Rat).SetInt(seconds)
	if parts[7] != "" {
		fraction, _ := new(big.Rat).SetString("0" + parts[7])
		point.Add(point, fraction)
	}
	zone := parts[8]
	if zone != "" && zone != "Z" {
		hours, _ := strconv.Atoi(zone[1:3])
		minutes, _ := strconv.Atoi(zone[4:6])
		offset := int64(hours*3600 + minutes*60)
		if zone[0] == '-' {
			offset = -offset
		}
		point.Sub(point, big.NewRat(offset, 1))
	}
	return point, zone != ""
}
