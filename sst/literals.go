// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

// This source file provides means to set sst literal values.
// Notice that it should never be assumed that literals of types in this package
// are returned from sst.IBNode triple accessing methods. The interface sst.Literal
// and it's specializations should be used instead.

package sst

import (
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// String is a wrapper for the build-in string type that implements the Literal interface.
// It represents the xsd:string data type.
//
//	value := sst.String("Hello")
type String string

var (
	_ Term    = (*String)(nil)
	_ Literal = (*String)(nil)
)

// TermKind implements sst.Object.TermKind().
func (String) TermKind() TermKind {
	return TermKindLiteral
}

// DataType implements Literal.DataType() that returns an internal const IBNode for the String data type.
// e.g.
// String.DataType().IRI() will return http://www.w3.org/2001/XMLSchema#string, or in short xsd:string
func (String) DataType() IBNode {
	return &literalTypeString.ibNode
}

// apiValue implements Literal.apiValue().
func (s String) apiValue() interface{} {
	return s
}

// Byte is a wrapper for the built-in int8 type that implements the Literal interface.
// It represents the xsd:byte data type.
//
//	value := sst.Byte(-12)
type Byte int8

var (
	_ Term    = (*Byte)(nil)
	_ Literal = (*Byte)(nil)
)

// TermKind implements sst.Object.TermKind().
func (Byte) TermKind() TermKind {
	return TermKindLiteral
}

// DataType implements Literal.DataType() that returns an internal const IBNode for the Byte data type.
// e.g.
// Byte.DataType().IRI() will return http://www.w3.org/2001/XMLSchema#byte, or in short xsd:byte
func (Byte) DataType() IBNode {
	return &literalTypeByte.ibNode
}

// apiValue implements Literal.apiValue().
func (b Byte) apiValue() interface{} {
	return b
}

// Short is a wrapper for the built-in int16 type that implements the Literal interface.
// It represents the xsd:short data type.
//
//	value := sst.Short(-1234)
type Short int16

var (
	_ Term    = (*Short)(nil)
	_ Literal = (*Short)(nil)
)

// TermKind implements sst.Object.TermKind().
func (Short) TermKind() TermKind {
	return TermKindLiteral
}

// DataType implements Literal.DataType() that returns an internal const IBNode for the Short data type.
// e.g.
// Short.DataType().IRI() will return http://www.w3.org/2001/XMLSchema#short, or in short xsd:short
func (Short) DataType() IBNode {
	return &literalTypeShort.ibNode
}

// apiValue implements Literal.apiValue().
func (s Short) apiValue() interface{} {
	return s
}

// Int is a wrapper for the built-in int32 type that implements the Literal interface.
// It represents the xsd:int data type.
//
//	value := sst.Int(-123456)
type Int int32

var (
	_ Term    = (*Int)(nil)
	_ Literal = (*Int)(nil)
)

// TermKind implements sst.Object.TermKind().
func (Int) TermKind() TermKind {
	return TermKindLiteral
}

// DataType implements Literal.DataType() that returns an internal const IBNode for the Int data type.
// e.g.
// Int.DataType().IRI() will return http://www.w3.org/2001/XMLSchema#int, or in short xsd:int
func (Int) DataType() IBNode {
	return &literalTypeInt.ibNode
}

// apiValue implements Literal.apiValue().
func (i Int) apiValue() interface{} {
	return i
}

// Long is a wrapper for the built-in int64 type that implements the Literal interface.
// It represents the xsd:long data type.
//
//	value := sst.Long(-1234567890123)
type Long int64

var (
	_ Term    = (*Long)(nil)
	_ Literal = (*Long)(nil)
)

// TermKind implements sst.Object.TermKind().
func (Long) TermKind() TermKind {
	return TermKindLiteral
}

// DataType implements Literal.DataType() that returns an internal const IBNode for the Long data type.
// e.g.
// Long.DataType().IRI() will return http://www.w3.org/2001/XMLSchema#long, or in short xsd:long
func (Long) DataType() IBNode {
	return &literalTypeLong.ibNode
}

// apiValue implements Literal.apiValue().
func (l Long) apiValue() interface{} {
	return l
}

// Integer is an immutable, arbitrary-precision xsd:integer Literal.
// Its zero value represents zero. Use [NewInteger] to parse decimal text or
// [IntegerOf] to construct a value from an int64.
//
// # From int64
//
//	value := sst.IntegerOf(42)
//
// # From decimal text
//
//	value, err := sst.NewInteger("123456789012345678901234567890")
//	if err != nil {
//		return err
//	}
type Integer struct {
	digits string
}

var (
	_ Term    = (*Integer)(nil)
	_ Literal = (*Integer)(nil)
)

// NewInteger parses an arbitrary-size XSD integer into its canonical representation.
// See [Integer] for construction examples.
func NewInteger(lexical string) (Integer, error) {
	value := strings.Trim(lexical, " \t\r\n")
	if !xsdIntegerLexical.MatchString(value) {
		return Integer{}, wrapError(fmt.Errorf("%w: %q for datatype %s", ErrInvalidLiteral, lexical, literalTypeInteger.IRI()))
	}
	integer, _ := new(big.Int).SetString(value, 10)
	if integer.Sign() == 0 {
		return Integer{}, nil
	}
	return Integer{digits: integer.String()}, nil
}

// IntegerOf constructs an xsd:integer from an int64 without loss of precision.
// See [Integer] for construction examples.
func IntegerOf(value int64) Integer {
	if value == 0 {
		return Integer{}
	}
	return Integer{digits: strconv.FormatInt(value, 10)}
}

// TermKind implements Term.TermKind.
func (Integer) TermKind() TermKind { return TermKindLiteral }

// DataType returns the xsd:integer datatype.
func (Integer) DataType() IBNode { return &literalTypeInteger.ibNode }

// String returns the canonical base-10 representation of the integer.
func (value Integer) String() string {
	if value.digits == "" {
		return "0"
	}
	return value.digits
}

func (value Integer) apiValue() interface{} {
	return value
}

// BigInt returns an independent arbitrary-precision value that the caller may modify.
func (value Integer) BigInt() *big.Int {
	integer, _ := new(big.Int).SetString(value.String(), 10)
	return integer
}

// Int64 returns the integer and true when it fits in int64, or zero and false otherwise.
func (value Integer) Int64() (int64, bool) {
	integer, err := strconv.ParseInt(value.String(), 10, 64)
	if err != nil {
		return 0, false
	}
	return integer, true
}

// MarshalText encodes the integer as canonical decimal text.
func (value Integer) MarshalText() ([]byte, error) {
	return []byte(value.String()), nil
}

// UnmarshalText parses decimal text, updating the integer only on success.
func (value *Integer) UnmarshalText(text []byte) error {
	integer, err := NewInteger(string(text))
	if err != nil {
		return err
	}
	*value = integer
	return nil
}

// MarshalJSON encodes the integer as a JSON number without a precision limit.
func (value Integer) MarshalJSON() ([]byte, error) {
	return value.MarshalText()
}

// UnmarshalJSON parses an integer number or decimal string.
// A JSON null leaves the value unchanged.
func (value *Integer) UnmarshalJSON(text []byte) error {
	lexical := strings.TrimSpace(string(text))
	if lexical == "null" {
		return nil
	}
	if strings.HasPrefix(lexical, "\"") {
		unquoted, err := strconv.Unquote(lexical)
		if err != nil {
			return wrapError(err)
		}
		lexical = unquoted
	}
	return value.UnmarshalText([]byte(lexical))
}

// integerFromStorage distinguishes the existing eight-byte representation from
// canonical text outside int64, which needs at least 19 characters.
func integerFromStorage(value string) Integer {
	if len(value) == 8 {
		return IntegerOf(int64FromBytes(value))
	}
	return Integer{digits: value}
}

func validRestrictedInteger(lexical string, datatype *ibNode) bool {
	value, err := NewInteger(lexical)
	if err != nil {
		return false
	}
	text := value.String()
	negative, zero := strings.HasPrefix(text, "-"), text == "0"
	switch datatype {
	case &literalTypePositiveInteger.ibNode:
		return !negative && !zero
	case &literalTypeNonNegativeInteger.ibNode:
		return !negative
	case &literalTypeNegativeInteger.ibNode:
		return negative
	case &literalTypeNonPositiveInteger.ibNode:
		return negative || zero
	default:
		return false
	}
}

func restrictedIntegerDataType(kind writtenLiteralKind) *ibNode {
	switch kind {
	case writtenLiteralPositiveInteger:
		return &literalTypePositiveInteger.ibNode
	case writtenLiteralNonNegativeInteger:
		return &literalTypeNonNegativeInteger.ibNode
	case writtenLiteralNegativeInteger:
		return &literalTypeNegativeInteger.ibNode
	case writtenLiteralNonPositiveInteger:
		return &literalTypeNonPositiveInteger.ibNode
	default:
		panic("unsupported restricted Integer kind")
	}
}

// UnsignedByte is a wrapper for the built-in uint8 type that implements the Literal interface.
// It represents the xsd:unsignedByte data type.
//
//	value := sst.UnsignedByte(255)
type UnsignedByte uint8

var (
	_ Term    = (*UnsignedByte)(nil)
	_ Literal = (*UnsignedByte)(nil)
)

// TermKind implements sst.Object.TermKind().
func (UnsignedByte) TermKind() TermKind {
	return TermKindLiteral
}

// DataType implements Literal.DataType() that returns an internal const IBNode for the UnsignedByte data type.
// e.g.
// UnsignedByte.DataType().IRI() will return http://www.w3.org/2001/XMLSchema#unsignedByte, or in short xsd:unsignedByte
func (UnsignedByte) DataType() IBNode {
	return &literalTypeUnsignedByte.ibNode
}

// apiValue implements Literal.apiValue().
func (ub UnsignedByte) apiValue() interface{} {
	return ub
}

// UnsignedShort is a wrapper for the built-in uint16 type that implements the Literal interface.
// It represents the xsd:unsignedShort data type.
//
//	value := sst.UnsignedShort(65535)
type UnsignedShort uint16

var (
	_ Term    = (*UnsignedShort)(nil)
	_ Literal = (*UnsignedShort)(nil)
)

// TermKind implements sst.Object.TermKind().
func (UnsignedShort) TermKind() TermKind {
	return TermKindLiteral
}

// DataType implements Literal.DataType() that returns an internal const IBNode for the UnsignedShort data type.
// e.g.
// UnsignedShort.DataType().IRI() will return http://www.w3.org/2001/XMLSchema#unsignedShort, or in short xsd:unsignedShort
func (UnsignedShort) DataType() IBNode {
	return &literalTypeUnsignedShort.ibNode
}

// apiValue implements Literal.apiValue().
func (us UnsignedShort) apiValue() interface{} {
	return us
}

// UnsignedInt is a wrapper for the built-in uint32 type that implements the Literal interface.
// It represents the xsd:unsignedInt data type.
//
//	value := sst.UnsignedInt(4294967295)
type UnsignedInt uint32

var (
	_ Term    = (*UnsignedInt)(nil)
	_ Literal = (*UnsignedInt)(nil)
)

// TermKind implements sst.Object.TermKind().
func (UnsignedInt) TermKind() TermKind {
	return TermKindLiteral
}

// DataType implements Literal.DataType() that returns an internal const IBNode for the UnsignedInt data type.
// e.g.
// UnsignedInt.DataType().IRI() will return http://www.w3.org/2001/XMLSchema#unsignedInt, or in short xsd:unsignedInt
func (UnsignedInt) DataType() IBNode {
	return &literalTypeUnsignedInt.ibNode
}

// apiValue implements Literal.apiValue().
func (ui UnsignedInt) apiValue() interface{} {
	return ui
}

// UnsignedLong is a wrapper for the built-in uint64 type that implements the Literal interface.
// It represents the xsd:unsignedLong data type.
//
//	value := sst.UnsignedLong(18446744073709551615)
type UnsignedLong uint64

var (
	_ Term    = (*UnsignedLong)(nil)
	_ Literal = (*UnsignedLong)(nil)
)

// TermKind implements sst.Object.TermKind().
func (UnsignedLong) TermKind() TermKind {
	return TermKindLiteral
}

// DataType implements Literal.DataType() that returns an internal const IBNode for the UnsignedLong data type.
// e.g.
// UnsignedLong.DataType().IRI() will return http://www.w3.org/2001/XMLSchema#unsignedLong, or in short xsd:unsignedLong
func (UnsignedLong) DataType() IBNode {
	return &literalTypeUnsignedLong.ibNode
}

// apiValue implements Literal.apiValue().
func (ul UnsignedLong) apiValue() interface{} {
	return ul
}

// LangString is a struct for rdf:langString that implements the Literal interface.
// It represents the rdf:langString data type.
//
//	value := sst.LangStringOf("Hallo", "de")
type LangString struct {
	Val     string
	LangTag string
}

// LangStringOf constructs LangString from given value and language.
// See [LangString] for a construction example.
func LangStringOf(val, langTag string) LangString {
	return LangString{
		Val:     val,
		LangTag: langTag,
	}
}

// RFC 5646 section 2.1 ABNF. Captures separate variants and extensions so their
// uniqueness can be checked without consulting the IANA subtag registry.
var (
	languageTagLexical        = regexp.MustCompile(`(?i)^(?:[a-z]{2,3}(?:-[a-z]{3}){0,3}|[a-z]{4}|[a-z]{5,8})(?:-[a-z]{4})?(?:-(?:[a-z]{2}|[0-9]{3}))?((?:-(?:[a-z0-9]{5,8}|[0-9][a-z0-9]{3}))*)((?:-[0-9a-wy-z](?:-[a-z0-9]{2,8})+)*)(?:-x(?:-[a-z0-9]{1,8})+)?$`)
	privateLanguageTagLexical = regexp.MustCompile(`(?i)^x(?:-[a-z0-9]{1,8})+$`)
)

// IsValidLangTag reports whether langTag is well-formed BCP 47, as a stored LangString's must be.
func IsValidLangTag(langTag string) bool {
	for index := range len(langTag) {
		if langTag[index] >= utf8.RuneSelf {
			return false // BCP 47 uses ASCII; Unicode case folding must not admit other letters.
		}
	}
	langTag = strings.ToLower(langTag)
	switch langTag {
	case "en-gb-oed", "i-ami", "i-bnn", "i-default", "i-enochian", "i-hak", "i-klingon", "i-lux", "i-mingo", "i-navajo", "i-pwn", "i-tao", "i-tay", "i-tsu", "sgn-be-fr", "sgn-be-nl", "sgn-ch-de", "art-lojban", "cel-gaulish", "no-bok", "no-nyn", "zh-guoyu", "zh-hakka", "zh-min", "zh-min-nan", "zh-xiang":
		return true
	}
	if privateLanguageTagLexical.MatchString(langTag) {
		return true
	}
	parts := languageTagLexical.FindStringSubmatch(langTag)
	if parts == nil {
		return false
	}
	seen := make(map[string]bool)
	for _, variant := range strings.Split(strings.TrimPrefix(parts[1], "-"), "-") {
		if variant != "" && seen[variant] {
			return false
		}
		seen[variant] = true
	}
	for _, subtag := range strings.Split(parts[2], "-") {
		if len(subtag) == 1 {
			if seen[subtag] {
				return false
			}
			seen[subtag] = true
		}
	}
	return true
}

var (
	_ Term    = (*LangString)(nil)
	_ Literal = (*LangString)(nil)
)

// TermKind implements sst.Object.TermKind().
func (LangString) TermKind() TermKind {
	return TermKindLiteral
}

// DataType implements Literal.DataType() that returns an internal const IBNode for the LangString data type.
// e.g.
// LangString.DataType().IRI() will return http://www.w3.org/1999/02/22-rdf-syntax-ns#langString, or in short rdf:langString
func (LangString) DataType() IBNode {
	return &literalTypeLangString.ibNode
}

// apiValue implements Literal.apiValue().
func (s LangString) apiValue() interface{} {
	return s
}

// encodeLangString separates text and tag inside the existing string storage.
// A well-formed language tag cannot contain NUL; the text can contain any Unicode character.
func encodeLangString(value LangString) string {
	if !IsValidLangTag(value.LangTag) {
		panic(wrapError(fmt.Errorf("invalid language tag: %q", value.LangTag)))
	}
	return value.Val + "\x00" + value.LangTag
}

func decodeLangString(value string) LangString {
	boundary := strings.LastIndexByte(value, 0)
	if boundary < 0 {
		panic("invalid internal language-tagged Literal")
	}
	return LangString{Val: value[:boundary], LangTag: value[boundary+1:]}
}

// TypedString is a struct that holds a string value together with an explicit data type Node.
// It implements the Literal interface.
// Use [NewTypedString] for checked construction and handle its error before storing
// the Literal. The following examples use the sst and vocabularies/xsd packages.
//
// # Date
//
//	value, err := sst.NewTypedString("2026-02-25", xsd.Date)
//	if err != nil {
//		return err
//	}
//
// # DateTime
//
//	value, err := sst.NewTypedString("2026-02-25T11:35:51", xsd.DateTime)
//	if err != nil {
//		return err
//	}
//
// # DateTimeStamp
//
// A timezone is required, such as Z or +08:00.
//
//	value, err := sst.NewTypedString("2026-02-25T11:35:51Z", xsd.DateTimeStamp)
//	if err != nil {
//		return err
//	}
//
// # PositiveInteger
//
// The integer value must be greater than zero.
//
//	value, err := sst.NewTypedString("42", xsd.PositiveInteger)
//	if err != nil {
//		return err
//	}
//
// # NonNegativeInteger
//
// The integer value must be at least zero.
//
//	value, err := sst.NewTypedString("0", xsd.NonNegativeInteger)
//	if err != nil {
//		return err
//	}
//
// # NegativeInteger
//
// The integer value must be less than zero.
//
//	value, err := sst.NewTypedString("-42", xsd.NegativeInteger)
//	if err != nil {
//		return err
//	}
//
// # NonPositiveInteger
//
// The integer value must be at most zero.
//
//	value, err := sst.NewTypedString("0", xsd.NonPositiveInteger)
//	if err != nil {
//		return err
//	}
type TypedString struct {
	Val  string
	Type Node
}

// TypedStringOf constructs a TypedString with the given value and datatype.
// Supported datatypes are the calendar and restricted-integer datatypes accepted by NewTypedString.
// The value retains its lexical form and is not validated by this constructor.
// Use NewTypedString for checked construction.
func TypedStringOf(val string, t Node) TypedString {
	return TypedString{
		Val:  val,
		Type: t,
	}
}

// NewTypedString constructs a TypedString after validating its datatype and lexical form.
// It supports Date, DateTime, DateTimeStamp, and the four sign-restricted Integer datatypes.
// The original legal lexical form is retained.
// See [TypedString] for construction examples of each supported datatype.
func NewTypedString(val string, t Node) (TypedString, error) {
	datatype, err := typedStringDataType(t)
	if err != nil {
		return TypedString{}, err
	}
	valid := validDateTime(val, datatype == &literalTypeDateTimeStamp.ibNode)
	if datatype == &literalTypeDate.ibNode {
		valid = validDate(val)
	}
	switch datatype {
	case &literalTypePositiveInteger.ibNode, &literalTypeNonNegativeInteger.ibNode,
		&literalTypeNegativeInteger.ibNode, &literalTypeNonPositiveInteger.ibNode:
		valid = validRestrictedInteger(val, datatype)
	}
	if !valid {
		return TypedString{}, wrapError(fmt.Errorf("%w: %q for datatype %s", ErrInvalidLiteral, val, datatype.IRI()))
	}
	return TypedString{Val: val, Type: datatype}, nil
}

var (
	_ Term    = (*TypedString)(nil)
	_ Literal = (*TypedString)(nil)
)

// TermKind implements sst.Object.TermKind().
func (TypedString) TermKind() TermKind {
	return TermKindLiteral
}

func (ts TypedString) DataType() IBNode {
	datatype, err := typedStringDataType(ts.Type)
	if err != nil {
		panic(err)
	}
	return datatype
}

// typedStringDataType resolves supported datatype Nodes to canonical storage Nodes.
func typedStringDataType(node Node) (*ibNode, error) {
	if node == nil || node.IsTermCollection() {
		return nil, wrapError(fmt.Errorf("%w: TypedString requires an IRI datatype", ErrUnsupportedLiteral))
	}
	if ib, ok := node.(IBNode); ok && !ib.IsIRINode() {
		return nil, wrapError(fmt.Errorf("%w: TypedString requires an IRI datatype", ErrUnsupportedLiteral))
	}
	datatype := node.IRI()
	switch datatype {
	case literalTypePositiveInteger.IRI():
		return &literalTypePositiveInteger.ibNode, nil
	case literalTypeNonNegativeInteger.IRI():
		return &literalTypeNonNegativeInteger.ibNode, nil
	case literalTypeNegativeInteger.IRI():
		return &literalTypeNegativeInteger.ibNode, nil
	case literalTypeNonPositiveInteger.IRI():
		return &literalTypeNonPositiveInteger.ibNode, nil
	case literalTypeDate.IRI():
		return &literalTypeDate.ibNode, nil
	case literalTypeDateTime.IRI():
		return &literalTypeDateTime.ibNode, nil
	case literalTypeDateTimeStamp.IRI():
		return &literalTypeDateTimeStamp.ibNode, nil
	default:
		return nil, wrapError(fmt.Errorf("%w: TypedString datatype %s", ErrUnsupportedLiteral, datatype))
	}
}

// apiValue implements Literal.apiValue().
func (s TypedString) apiValue() interface{} {
	return s
}

// Calendar bounds are checked separately from the XSD lexical grammar.
var dateTimeLexical = regexp.MustCompile(`^(-?[0-9]{4,})-([0-9]{2})-([0-9]{2})T([0-9]{2}):([0-9]{2}):([0-9]{2})(\.[0-9]+)?(Z|[+-][0-9]{2}:[0-9]{2})?$`)

var dateLexical = regexp.MustCompile(`^(-?[0-9]{4,})-([0-9]{2})-([0-9]{2})(Z|[+-][0-9]{2}:[0-9]{2})?$`)

func validDate(lexical string) bool {
	parts := dateLexical.FindStringSubmatch(strings.Trim(lexical, " \t\r\n"))
	return parts != nil && validCalendarDate(parts[1], parts[2], parts[3]) && validTimezone(parts[4], false)
}

// validDateTime implements XSD 1.1 calendar and timezone checks without Go time limits.
// XSD allows year zero, arbitrarily long years and fractions, and 24:00:00.
// See https://www.w3.org/TR/xmlschema11-2/#dateTime and #dateTimeStamp.
func validDateTime(lexical string, requireTimezone bool) bool {
	parts := dateTimeLexical.FindStringSubmatch(strings.Trim(lexical, " \t\r\n"))
	if parts == nil {
		return false
	}
	if !validCalendarDate(parts[1], parts[2], parts[3]) {
		return false
	}
	hour, _ := strconv.Atoi(parts[4])
	minute, _ := strconv.Atoi(parts[5])
	second, _ := strconv.Atoi(parts[6])
	if hour > 24 || minute > 59 || second > 59 {
		return false
	}
	if hour == 24 && (minute != 0 || second != 0 || strings.Trim(parts[7], ".0") != "") {
		return false
	}
	return validTimezone(parts[8], requireTimezone)
}

func validCalendarDate(yearText, monthText, dayText string) bool {
	year := strings.TrimPrefix(yearText, "-")
	if len(year) > 4 && year[0] == '0' {
		return false
	}
	// The last four digits determine divisibility by 4, 100 and 400 without overflow.
	yearTail, _ := strconv.Atoi(year[len(year)-4:])
	month, _ := strconv.Atoi(monthText)
	day, _ := strconv.Atoi(dayText)
	if month < 1 || month > 12 || day < 1 {
		return false
	}
	days := [12]int{31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}
	if yearTail%400 == 0 || (yearTail%4 == 0 && yearTail%100 != 0) {
		days[1] = 29
	}
	return day <= days[month-1]
}

func validTimezone(zone string, requireTimezone bool) bool {
	if zone == "" {
		return !requireTimezone
	}
	if zone == "Z" {
		return true
	}
	zoneHour, _ := strconv.Atoi(zone[1:3])
	zoneMinute, _ := strconv.Atoi(zone[4:6])
	return zoneMinute <= 59 && (zoneHour < 14 || (zoneHour == 14 && zoneMinute == 0))
}

// Decimal represents an exact xsd:decimal Literal using its lexical form.
// [NewDecimal] validates a value before use. Storage also validates direct conversions.
//
//	value, err := sst.NewDecimal("12.50")
//	if err != nil {
//		return err
//	}
type Decimal string

// NewDecimal constructs an exact Decimal while retaining its legal lexical form.
// See [Decimal] for a construction example.
func NewDecimal(value string) (Decimal, error) {
	if !xsdDecimalLexical.MatchString(strings.Trim(value, " \t\r\n")) {
		return "", wrapError(fmt.Errorf("%w: %q for datatype %s", ErrInvalidLiteral, value, literalTypeDecimal.IRI()))
	}
	return Decimal(value), nil
}

// TermKind implements Term.TermKind.
func (Decimal) TermKind() TermKind { return TermKindLiteral }

// DataType returns the xsd:decimal datatype.
func (Decimal) DataType() IBNode { return &literalTypeDecimal.ibNode }

func (value Decimal) apiValue() interface{} { return value }

// Double is a wrapper for the build-in float64 type that implements the Literal interface.
// It represents the xsd:double data type.
//
//	value := sst.Double(3.141592653589793)
type Double float64

var (
	_ Term    = (*Double)(nil)
	_ Literal = (*Double)(nil)
)

// TermKind implements sst.Object.TermKind().
func (Double) TermKind() TermKind {
	return TermKindLiteral
}

// DataType implements Literal.DataType() that returns an internal const IBNode for the Double data type.
// e.g.
// Double.DataType().IRI() will return http://www.w3.org/2001/XMLSchema#double, or in short xsd:double
func (Double) DataType() IBNode {
	return &literalTypeDouble.ibNode
}

// apiValue implements Literal.apiValue().
func (d Double) apiValue() interface{} {
	return d
}

// Float is a wrapper for the build-in float32 type that implements the Literal interface.
// It represents the xsd:float data type.
//
//	value := sst.Float(1.25)
type Float float32

var (
	_ Term    = (*Float)(nil)
	_ Literal = (*Float)(nil)
)

// TermKind implements sst.Object.TermKind().
func (Float) TermKind() TermKind {
	return TermKindLiteral
}

// DataType implements Literal.DataType() that returns an internal const IBNode for the Float data type.
// e.g.
// Float.DataType().IRI() will return http://www.w3.org/2001/XMLSchema#float, or in short xsd:float
func (Float) DataType() IBNode {
	return &literalTypeFloat.ibNode
}

// apiValue implements Literal.apiValue().
func (f Float) apiValue() interface{} {
	return f
}

// Boolean is a wrapper for the build-in bool type that implements the Literal interface.
// It represents the xsd:boolean data type.
//
//	value := sst.Boolean(true)
type Boolean bool

var (
	_ Term    = (*Boolean)(nil)
	_ Literal = (*Boolean)(nil)
)

// TermKind implements sst.Object.TermKind().
func (Boolean) TermKind() TermKind {
	return TermKindLiteral
}

// DataType implements Literal.DataType() that returns an internal const IBNode for the Boolean data type.
// e.g.
// Boolean.DataType().IRI() will return http://www.w3.org/2001/XMLSchema#boolean, or in short xsd:boolean
// question: can we use in go switch statement:
// case xsd.Boolean
func (Boolean) DataType() IBNode {
	return &literalTypeBoolean.ibNode
}

// apiValue implements Literal.apiValue().
func (i Boolean) apiValue() interface{} {
	return i
}
