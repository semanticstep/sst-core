%{
// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package p21

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

// lexer conditions, see http://dinosaur.compilertools.net/flex/flex_11.html
//  see abbreviations in func (l *lexer) Lex(lval *yySymType) int {...}
const (
	lexerStartConditionInitial = iota
	lexerStartConditionEOF
	lexerStartConditionUnexpectedEOF
	lexerStartConditionCode
	lexerStartConditionComment
	lexerStartConditionData
	lexerStartConditionTag
	lexerStartConditionSignature
	lexerStartConditionSigncontent
)

type parserResultT interface{}

type lexer struct {
	c            int
	col          int
	errs         []error
	i            int
	lcol         int
	line         int
	ncol         int
	nline        int
	sc           int
	prevSC       int
	endSC        int
	src          []byte
	pos          int // offset of the byte after l.c
	start        int // offset of the current token
	parserResult parserResultT  // added by VN
	rp           *recordParser
}

func newLexer(src []byte, rp *recordParser) (l *lexer) {
	l = &lexer{
		src:   src,
		nline: 1,
		ncol:  0,
		sc:    lexerStartConditionCode,
		rp:    rp,
	}
	l.next()
	return
}

func yylexer(yylex yyLexer) *lexer {
	return yylex.(*lexer)
}

func (l *lexer) next() int {
	l.c = 0
	if l.pos < len(l.src) {
		b := l.src[l.pos]
		l.pos++
		l.c = int(b)
		if b == '\n' {
			l.lcol = l.ncol
			l.nline++
			l.ncol = 0
		} else {
			l.ncol++
		}
	} else {
		switch l.sc {
		case lexerStartConditionCode, lexerStartConditionData, lexerStartConditionSignature, lexerStartConditionSigncontent:
			l.endSC = lexerStartConditionEOF
		default:
			l.endSC = lexerStartConditionUnexpectedEOF
		}
	}
	if l.endSC > 0 {
		l.sc = l.endSC
	}
	return l.c
}

// text returns the current token: the bytes read since it started, without the lookahead byte l.c.
func (l *lexer) text() []byte {
	end := l.pos
	if l.c != 0 {
		end--
	}
	return l.src[l.start:end]
}

func (l *lexer) err(s string, arg ...interface{}) {
	err := fmt.Errorf(fmt.Sprintf("%d:%d ", l.line, l.col)+s, arg...)
	l.errs = append(l.errs, err)
}

func (l *lexer) Error(s string) {
	l.err(s)
}

func (l *lexer) Lex(lval *yySymType) int {
	const (
		INITIAL     = lexerStartConditionInitial
		eof         = lexerStartConditionEOF
		code        = lexerStartConditionCode
		comment     = lexerStartConditionComment
		data        = lexerStartConditionData
		tag         = lexerStartConditionTag
		signature   = lexerStartConditionSignature
		signcontent = lexerStartConditionSigncontent
	)
	BEGIN := func(sc int) {
		if l.endSC == 0 || sc < code {
			l.sc = sc
		}
	}

	c := l.c
%}

/* Table 1 — WSN defining subsets of the basic alphabet */

space    " "

digit   [0-9]

lower   [a-z]

upper   [A-Z_]

special [!\"\*\$%&\.#+,\-\(\)\?/:;<=>@\[\]{\|}\^\`~]

hex     [0-9A-F]

reverse_solidus \\

apostrophe  "'"

latin_codepoint {space}|{digit}|{lower}|{upper}|{special}|{reverse_solidus}|{apostrophe}

/* Table 2 — WSN of token definitions */

user_defined_keyword    "!"{upper}({upper}|{digit})*

standard_keyword        {upper}({upper}|{digit})*

sign                    \+|\-

integer                 {sign}?{digit}+

real                    {sign}?{digit}*"."{digit}*(E{sign}?{digit}+)?

hex_one                 {hex}{hex}

hex_two                 {hex_one}{hex_one}

hex_four                {hex_two}{hex_two}

page                    {reverse_solidus}S{reverse_solidus}{latin_codepoint}

alphabet                {reverse_solidus}P{upper}{reverse_solidus}

end_extended            {reverse_solidus}X0{reverse_solidus}

extended2               {reverse_solidus}X2{reverse_solidus}{hex_two}+{end_extended}

extended4               {reverse_solidus}X4{reverse_solidus}{hex_four}+{end_extended}

arbitrary               {reverse_solidus}X{reverse_solidus}{hex_one}

extended2_unterminated  {reverse_solidus}X2{reverse_solidus}{hex_two}+

extended4_unterminated  {reverse_solidus}X4{reverse_solidus}{hex_four}+

control_directive       {page}|{alphabet}|{extended2}|{extended4}|{arbitrary}|{extended2_unterminated}|{extended4_unterminated}

print_control_directive {reverse_solidus}(N|F){reverse_solidus}

/* Exporters emit raw control characters where Part 21 wants a \X\ escape;
   tolerating them keeps one stray byte from failing a whole file. */
string                  {apostrophe}([^\x01-\x1F\\']|[\x01-\x1F]|{apostrophe}{apostrophe}|{reverse_solidus}{reverse_solidus}|{control_directive}|{print_control_directive}|{reverse_solidus})*{apostrophe}

entity_instance_name    #{digit}+

value_instance_name     @{digit}+

constant_entity_name    #{upper}({upper}|{digit})*

constant_value_name     @{upper}({upper}|{digit})*

uri_upper               [A-Z]
uri_safe                $|-|_|@|\.|&
uri_extra               !|\*|\"|\'|\(|\)|,
uri_hex                 [0-9a-fA-F]
uri_escape              "%"{uri_hex}{uri_hex}
uri_xalpha              {lower}|{uri_upper}|{digit}|{uri_safe}|{uri_extra}|{uri_escape}
uri_scheme              {lower}|{uri_upper}|{uri_xalpha}*
uri_fragment_identifier {uri_xalpha}+
universal_resource_identifier   {uri_scheme}:({uri_xalpha}|\/)*

anchor_name             "<"{uri_fragment_identifier}">"

tag_name                ({upper}|{lower})({upper}|{lower}|{digit})*

resource                "<"{universal_resource_identifier}">"

enumeration             "."{upper}({upper}|{digit})*"."

binary                  "\""[0-3]{hex}*"\""

base64                  [0-9a-zA-Z+/\r\n]+(=\r?\n?)?(=\r?\n?)?(=\r?\n?)?

signature_content       {base64}

%yyc c
%yyn c = l.next()
%yyt l.sc

%x eof unexpected code comment data tag signature signcontent

%%
		// code be executed for each token
		l.start = l.pos
		if l.c != 0 {
			l.start--
		}
		l.line, l.col = l.nline, l.ncol
		lval.item = nil

<eof>\0 return 0
<unexpected>\0  {
        BEGIN(eof)
        return unicode.ReplacementChar  // indicate illegal condition
    }

<code,data,tag,signature,signcontent>{print_control_directive}

<code,data,tag,signature,signcontent>[ \t\n\r]+

<code,tag>{anchor_name} {
		val := l.text()
		lval.item = string(val[1:len(val)-1])
		return ANCHOR_NAME
	}

<code,tag>{binary} return l.bin(lval)

<code,tag>{constant_entity_name} {
		lval.item = string(l.text()[1:])
		return CONSTANT_ENTITY_NAME
	}

<code,tag>{constant_value_name} {
		lval.item = string(l.text()[1:])
		return CONSTANT_VALUE_NAME
	}

<code,tag>{entity_instance_name} return l.instanceName(lval, ENTITY_INSTANCE_NAME)

<code,tag>{enumeration} {
		val := l.text()
		l.rp.enumValue = l.rp.enum(val[1:len(val)-1])
		return ENUMERATION
	}

<code,tag>{integer} {
    	if l.joinIntegerAcrossLineWrap() {
	    	return l.realToken(lval)
    	}
    	n, err := parseInteger(l.text())
	    if err != nil {
		    l.err("integer literal: %v", err)
    		return int(unicode.ReplacementChar)
	    }
       	l.rp.integerValue = n
	    return INTEGER
    }

<code,tag>{real} {
    	l.joinRealAcrossLineWrap()
    	return l.realToken(lval)
    }

<code,tag>{resource} {
		val := l.text()
		lval.item = string(val[1:len(val)-1])
		return RESOURCE
	}

<code>{standard_keyword} {
        l.joinAcrossLineWrap(isKeywordChar)
        l.rp.keywordValue = l.rp.keyword(l.text())
		return STANDARD_KEYWORD
	}

<code,tag>{string} {
	decoded, err := decodeP21StringToken(l.text())
	if err != nil {
		l.err("string literal: %v", err)
		return int(unicode.ReplacementChar)
	}
	l.rp.stringValue = decoded
	return STRING
	}

<tag>{tag_name} {
		lval.item = string(l.text())
		return TAG_NAME
	}

<code>{user_defined_keyword} {
		l.joinAcrossLineWrap(isKeywordChar)
		l.rp.keywordValue = l.rp.keyword(l.text())
		return USER_DEFINED_KEYWORD
	}

<code,tag>{value_instance_name} return l.instanceName(lval, VALUE_INSTANCE_NAME)

<code,data>"ANCHOR;" {
        BEGIN(tag) // to allow tags inside of anchor section
        return ANCHOR
    }

<data>"DATA" {
        BEGIN(code) //
        return DATA
    }

<code,data>"END-ISO-10303-21;" {
        BEGIN(signature)
        return ENDISO1030321
    }

<code,tag>"ENDSEC;" {
        BEGIN(data)
        return ENDSEC
    }

<code>"HEADER;" return HEADER

<code>"ISO-10303-21;" return ISO1030321

<code,data>"REFERENCE;" {
        BEGIN(code)
        return REFERENCE
    }

<signature>"SIGNATURE" {
        BEGIN(signcontent)
        return SIGNATURE
    }

<signature>.|\n

<signcontent>"ENDSEC;" return ENDSEC

<signcontent>{signature_content} return SIGNATURE_CONTENT

<code,data,tag,signature,signcontent>"/*"  {
        l.prevSC = l.sc
        BEGIN(comment)
    }

<code,tag>. return int(l.text()[0])

<comment>"*/" BEGIN(l.prevSC)

<comment>.|\n

%%
	BEGIN(code)
	l.next()
	return int(unicode.ReplacementChar)
}

// stripEmbeddedWhitespace drops the raw whitespace joinAcrossLineWrap pulled
// into a literal, leaving text that parses as a single value.
func stripEmbeddedWhitespace(b []byte) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\t', '\r', '\n':
			return -1
		default:
			return r
		}
	}, string(b))
}

func isASCIIDigit(c int) bool {
	return c >= '0' && c <= '9'
}

func isKeywordChar(c int) bool {
	return (c >= 'A' && c <= 'Z') || c == '_' || isASCIIDigit(c)
}

func isJoiningWhitespace(c int) bool {
	switch c {
	case ' ', '\t', '\r', '\n':
		return true
	default:
		return false
	}
}

// joinAcrossLineWrap extends a matched integer, real or keyword token past a
// run of raw whitespace when more of the same kind of character follows, so a
// token split by a hard line wrap lexes as one. It lives here rather than as a
// trailing-whitespace alternative in the rules above because golex's scanner
// has no backtracking: there, a failed extension aborts the whole token.
func (l *lexer) joinAcrossLineWrap(isContinuation func(int) bool) (wrapped bool) {
	for isJoiningWhitespace(l.c) {
		wrapped = true
		l.skipJoiningWhitespace()
		if !isContinuation(l.c) {
			return wrapped
		}
		for isContinuation(l.c) {
			l.next()
		}
	}
	return wrapped
}

// skipJoiningWhitespace pulls raw whitespace into the matched token, from which
// stripEmbeddedWhitespace drops it again.
func (l *lexer) skipJoiningWhitespace() {
	for isJoiningWhitespace(l.c) {
		l.next()
	}
}

// joinRealAcrossLineWrap extends a real past a hard line wrap, over the rest of
// its mantissa and its exponent.
func (l *lexer) joinRealAcrossLineWrap() {
	if l.joinAcrossLineWrap(isASCIIDigit) {
		l.joinRealTailAcrossLineWrap()
	}
}

// joinIntegerAcrossLineWrap extends a matched integer past a hard line wrap and
// reports whether it turned into a real: a "." never legally follows an integer,
// so one seen across the wrap is the decimal point the wrap split off.
func (l *lexer) joinIntegerAcrossLineWrap() (isReal bool) {
	if !l.joinAcrossLineWrap(isASCIIDigit) || l.c != '.' {
		return false
	}
	l.next()
	l.joinRealTailAcrossLineWrap()
	return true
}

// joinRealTailAcrossLineWrap consumes the mantissa and exponent that a hard line
// wrap kept {real} from matching, tolerating further wraps between the parts. A
// real is never legally followed by "E", so an E seen here is its own exponent.
func (l *lexer) joinRealTailAcrossLineWrap() {
	for isASCIIDigit(l.c) {
		l.next()
	}
	l.joinAcrossLineWrap(isASCIIDigit)
	if l.c != 'E' || bytes.IndexByte(l.text(), 'E') >= 0 {
		return
	}
	l.next()
	l.skipJoiningWhitespace()
	if l.c == '+' || l.c == '-' {
		l.next()
		l.skipJoiningWhitespace()
	}
	for isASCIIDigit(l.c) {
		l.next()
	}
	l.joinAcrossLineWrap(isASCIIDigit)
}

func (l *lexer) realToken(lval *yySymType) int {
	n, err := parseReal(l.text())
	if err != nil {
		l.err("float literal: %v", err)
		return int(unicode.ReplacementChar)
	}
	l.rp.realValue = n
	return REAL
}

func (l *lexer) instanceName(lval *yySymType, expectedToken int) int {
	l.joinAcrossLineWrap(isASCIIDigit)
	digits := l.text()[1:]
	n, ok := parseInstanceNumber(digits)
	if !ok {
		var err error
		if n, err = strconv.ParseInt(stripEmbeddedWhitespace(digits), 10, 64); err != nil {
			l.err("instance name: %v", err)
			return int(unicode.ReplacementChar)
		}
	}
	l.rp.instanceValue, l.rp.instanceNumber = l.rp.instance(n), n
	return expectedToken
}

func (l *lexer) bin(lval *yySymType) int {
	lval.item = string(l.text())
	return BINARY
}
