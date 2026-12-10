// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/semanticstep/sst-core/sst"
)

var nativePatternRepeat = regexp.MustCompile(`^\{([0-9]+)(,([0-9]*))?\}`)

func (s *nativeShape) parsePattern() error {
	var flags, pattern string
	for _, parameter := range []struct {
		name string
		text *string
	}{
		{"flags", &flags},
		{"pattern", &pattern},
	} {
		values := s.attributes[parameter.name]
		if len(values) == 0 {
			continue
		}
		literal, ok := values[0].(sst.String)
		if !ok {
			return s.invalid("sh:" + parameter.name + " requires an xsd:string")
		}
		*parameter.text = string(literal)
	}
	if strings.ContainsFunc(flags, func(flag rune) bool { return !strings.ContainsRune("imsx", flag) }) {
		return s.invalid(fmt.Sprintf("sh:flags contains an invalid SPARQL regex flag: %q", flags))
	}
	// sh:flags is optional and only takes effect when sh:pattern is present.
	if len(s.attributes["pattern"]) == 0 {
		return nil
	}
	compiled, err := compileNativePattern(pattern, flags)
	if err != nil {
		return fmt.Errorf("%s sh:pattern %q: %w", s.node, pattern, err)
	}
	s.pattern = compiled
	return nil
}

// Translate the supported XPath regex constructs to Go's linear-time matcher.
func compileNativePattern(pattern, flags string) (*regexp.Regexp, error) {
	if strings.ContainsRune(flags, 'x') {
		pattern = stripNativePatternWhitespace(pattern)
	}
	var translated strings.Builder
	var inClass bool
	for i := 0; i < len(pattern); i++ {
		switch pattern[i] {
		case '\\':
			if i+1 == len(pattern) {
				return nil, fmt.Errorf("%w: unfinished regex escape", ErrInvalidSHACLShape)
			}
			i++
			escape := pattern[i]
			switch escape {
			case 'p', 'P':
				if i+1 == len(pattern) || pattern[i+1] != '{' {
					return nil, fmt.Errorf("%w: regex category escape needs braces", ErrInvalidSHACLShape)
				}
				end := strings.IndexByte(pattern[i+2:], '}')
				if end < 0 {
					return nil, fmt.Errorf("%w: unfinished regex category escape", ErrInvalidSHACLShape)
				}
				end += i + 2
				category := pattern[i+2 : end]
				if strings.HasPrefix(category, "Is") || category == "Cn" {
					return nil, fmt.Errorf("%w: regex category %q", ErrUnsupportedSHACL, category)
				}
				if unicode.Categories[category] == nil || len(category) > 2 {
					return nil, fmt.Errorf("%w: invalid regex category %q", ErrInvalidSHACLShape, category)
				}
				translated.WriteString(pattern[i-1 : end+1])
				i = end
			case 'd':
				translated.WriteString("\\p{Nd}")
			case 'D':
				translated.WriteString("\\P{Nd}")
			case 's', 'S', 'w', 'W':
				chars := " \\t\\r\\n"
				if escape == 'w' || escape == 'W' {
					chars = "\\p{L}\\p{M}\\p{N}\\p{S}"
				}
				negated := escape == 'S' || escape == 'W'
				if inClass && negated {
					return nil, fmt.Errorf("%w: regex escape \\%c inside a character class", ErrUnsupportedSHACL, escape)
				}
				if !inClass {
					translated.WriteByte('[')
					if negated {
						translated.WriteByte('^')
					}
				}
				translated.WriteString(chars)
				if !inClass {
					translated.WriteByte(']')
				}
			case 'i', 'I', 'c', 'C', '1', '2', '3', '4', '5', '6', '7', '8', '9':
				return nil, fmt.Errorf("%w: regex escape \\%c", ErrUnsupportedSHACL, escape)
			default:
				if !strings.ContainsRune("nrt\\|.-?*+{}()[]^$", rune(escape)) {
					return nil, fmt.Errorf("%w: invalid regex escape \\%c", ErrInvalidSHACLShape, escape)
				}
				translated.WriteByte('\\')
				translated.WriteByte(escape)
			}
		case '[':
			if inClass {
				if i > 0 && pattern[i-1] == '-' {
					return nil, fmt.Errorf("%w: regex character class subtraction", ErrUnsupportedSHACL)
				}
				return nil, fmt.Errorf("%w: unexpected '[' in regex character class", ErrInvalidSHACLShape)
			}
			inClass = true
			translated.WriteByte('[')
		case ']':
			if !inClass {
				return nil, fmt.Errorf("%w: unexpected ']' in regex", ErrInvalidSHACLShape)
			}
			inClass = false
			translated.WriteByte(']')
		case '(':
			if !inClass && i+1 < len(pattern) && pattern[i+1] == '?' {
				return nil, fmt.Errorf("%w: invalid SPARQL regex group '(?'", ErrInvalidSHACLShape)
			}
			translated.WriteByte('(')
		case '{':
			if inClass {
				translated.WriteByte('{')
				continue
			}
			parts := nativePatternRepeat.FindStringSubmatch(pattern[i:])
			if parts == nil {
				return nil, fmt.Errorf("%w: invalid regex repetition", ErrInvalidSHACLShape)
			}
			counts := []string{parts[1], parts[3]}
			for index, count := range counts {
				if count == "" {
					continue
				}
				count = strings.TrimLeft(count, "0")
				if count == "" {
					count = "0"
				}
				if len(count) > 4 || (len(count) == 4 && count > "1000") {
					return nil, fmt.Errorf("%w: regex repetition exceeds 1000", ErrUnsupportedSHACL)
				}
				counts[index] = count
			}
			translated.WriteByte('{')
			translated.WriteString(counts[0])
			if parts[2] != "" {
				translated.WriteByte(',')
				translated.WriteString(counts[1])
			}
			translated.WriteByte('}')
			i += len(parts[0]) - 1
		case '}':
			if !inClass {
				return nil, fmt.Errorf("%w: unexpected '}' in regex", ErrInvalidSHACLShape)
			}
			translated.WriteByte('}')
		case '.':
			if inClass {
				translated.WriteByte('.')
			} else if strings.ContainsRune(flags, 's') {
				translated.WriteString("(?s:.)")
			} else {
				translated.WriteString("[^\\r\\n]")
			}
		default:
			translated.WriteByte(pattern[i])
		}
	}
	if inClass {
		return nil, fmt.Errorf("%w: unfinished regex character class", ErrInvalidSHACLShape)
	}
	expression := translated.String()
	mode := strings.ReplaceAll(strings.ReplaceAll(flags, "x", ""), "s", "")
	if mode != "" {
		expression = "(?" + mode + ")" + expression
	}
	compiled, err := regexp.Compile(expression)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidSHACLShape, err)
	}
	return compiled, nil
}

func stripNativePatternWhitespace(pattern string) string {
	var compact strings.Builder
	var inClass, escaped bool
	for _, char := range pattern {
		switch {
		case escaped:
			escaped = false
		case char == '\\':
			escaped = true
		case char == '[':
			inClass = true
		case char == ']':
			inClass = false
		case !inClass && strings.ContainsRune(" \t\r\n", char):
			continue
		}
		compact.WriteRune(char)
	}
	return compact.String()
}
