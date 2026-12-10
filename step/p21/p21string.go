// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package p21

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
)

// stringLineBreaks is built once: a Replacer allocates kilobytes on first use.
var stringLineBreaks = strings.NewReplacer("\r", "", "\n", "")

// iso8859Parts are the ISO 8859 parts \PA\ to \PI\ select.
var iso8859Parts = []*charmap.Charmap{
	charmap.ISO8859_1, charmap.ISO8859_2, charmap.ISO8859_3,
	charmap.ISO8859_4, charmap.ISO8859_5, charmap.ISO8859_6,
	charmap.ISO8859_7, charmap.ISO8859_8, charmap.ISO8859_9,
}

// decodeP21StringToken decodes a string token, apostrophes included, dropping the raw line breaks in it.
func decodeP21StringToken(token []byte) (string, error) {
	content := token[1 : len(token)-1]
	if bytes.IndexAny(content, "\\'\r\n") < 0 {
		return string(content), nil
	}
	return decodeP21String(stringLineBreaks.Replace(string(content)))
}

// decodeP21String converts ISO 10303-21 string escapes into UTF-8.
// It decodes ”, \\, \X\hh, \X2\hhhh...\X0\, \X4\hhhhhhhh...\X0\, and \S\c
// in the ISO 8859 part the string's last \PA\ to \PI\ selects.
// Other sequences, including PMI \w, are preserved.
func decodeP21String(value string) (string, error) {
	var decoded strings.Builder
	page := charmap.ISO8859_1

	for index := 0; index < len(value); {
		switch {
		case isAlphabetDirective(value[index:]):
			page = iso8859Parts[value[index+2]-'A']
			index += 4
		case strings.HasPrefix(value[index:], `\S\`):
			character, width := pageCharacter(value[index+3:])
			if width == 0 {
				decoded.WriteString(`\S\`)
				index += 3
				continue
			}
			decoded.WriteRune(page.DecodeByte(character + 0x80))
			index += 3 + width
		case strings.HasPrefix(value[index:], "''"):
			decoded.WriteByte('\'')
			index += 2
		case strings.HasPrefix(value[index:], `\\`):
			decoded.WriteByte('\\')
			index += 2
		case strings.HasPrefix(value[index:], `\X2\`):
			next, err := decodeP21HexRunes(&decoded, value, index, 4, 4)
			if err != nil {
				return "", err
			}
			index = next
		case strings.HasPrefix(value[index:], `\X4\`):
			next, err := decodeP21HexRunes(&decoded, value, index, 4, 8)
			if err != nil {
				return "", err
			}
			index = next
		case strings.HasPrefix(value[index:], `\X\`):
			if index+5 > len(value) {
				return "", fmt.Errorf("incomplete \\X\\ escape at byte %d", index)
			}
			character, err := parseP21Rune(value[index+3:index+5], index)
			if err != nil {
				return "", err
			}
			decoded.WriteRune(character)
			index += 5
		default:
			decoded.WriteByte(value[index])
			index++
		}
	}

	return decoded.String(), nil
}

func isAlphabetDirective(value string) bool {
	return len(value) >= 4 && value[0] == '\\' && value[1] == 'P' &&
		value[2] >= 'A' && value[2] <= 'I' && value[3] == '\\'
}

// pageCharacter reads the basic alphabet character a \S\ directive shifts,
// with an apostrophe or reverse solidus still doubled as the string holds it.
// A width of zero means no such character follows.
func pageCharacter(value string) (byte, int) {
	switch {
	case strings.HasPrefix(value, "''"), strings.HasPrefix(value, `\\`):
		return value[0], 2
	case value == "", value[0] == '\'', value[0] == '\\', value[0] < 0x20, value[0] > 0x7e:
		return 0, 0
	}
	return value[0], 1
}

func decodeP21HexRunes(decoded *strings.Builder, value string, start int, prefixLength int, runeWidth int) (int, error) {
	payloadStart := start + prefixLength
	// A run left open at the string's close is an exporter defect whose payload
	// is still intact, so it ends where the string does.
	terminated := true
	payloadEnd := strings.Index(value[payloadStart:], `\X0\`)
	if payloadEnd < 0 {
		terminated = false
		payloadEnd = len(value) - payloadStart
	}
	payloadEnd += payloadStart
	payload := value[payloadStart:payloadEnd]
	if len(payload) == 0 {
		return 0, fmt.Errorf("invalid extended escape length at byte %d", start)
	}
	// Exporters drop the leading zeros of the first code point, leaving a run
	// short of a whole rune; the digits that are there still read big-endian.
	if remainder := len(payload) % runeWidth; remainder != 0 {
		payload = strings.Repeat("0", runeWidth-remainder) + payload
	}

	for offset := 0; offset < len(payload); offset += runeWidth {
		character, err := parseP21Rune(payload[offset:offset+runeWidth], payloadStart+offset)
		if err != nil {
			return 0, err
		}
		decoded.WriteRune(character)
	}

	if !terminated {
		return payloadEnd, nil
	}
	return payloadEnd + len(`\X0\`), nil
}

func parseP21Rune(value string, offset int) (rune, error) {
	codePoint, err := strconv.ParseUint(value, 16, 32)
	if err != nil {
		return 0, fmt.Errorf("invalid hexadecimal escape at byte %d: %w", offset, err)
	}
	character := rune(codePoint)
	if !utf8.ValidRune(character) {
		return 0, fmt.Errorf("invalid Unicode code point U+%X at byte %d", codePoint, offset)
	}
	return character, nil
}
