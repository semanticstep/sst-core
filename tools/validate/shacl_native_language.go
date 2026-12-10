// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"context"
	"regexp"
	"strings"

	"github.com/semanticstep/sst-core/sst"
)

// RFC 4647 section 2.1. A range need not itself be a complete language tag.
var nativeBasicLanguageRange = regexp.MustCompile(`^(\*|[A-Za-z]{1,8}(-[A-Za-z0-9]{1,8})*)$`)

func (s *nativeShape) parseLanguageIn(ctx context.Context, graph sst.NamedGraph) error {
	values := s.attributes["languageIn"]
	if len(values) == 0 {
		return nil
	}
	s.languageRanges = []string{}
	return s.forEachListMember(ctx, graph, "languageIn", values[0], func(_ sst.Node, member sst.Term) error {
		text, ok := member.(sst.String)
		if !ok || !nativeBasicLanguageRange.MatchString(string(text)) {
			return s.invalid("sh:languageIn list members must be xsd:string literals containing basic language ranges")
		}
		s.languageRanges = append(s.languageRanges, strings.ToLower(string(text)))
		return nil
	})
}

func (r *nativeValidation) checkLanguageIn(ctx context.Context, root sst.IBNode, rule *nativeShape, focus, value sst.Term) error {
	if rule.languageRanges == nil {
		return nil
	}
	if literal, ok := value.(sst.LangString); ok && literal.LangTag != "" {
		tag := strings.ToLower(literal.LangTag)
		for _, languageRange := range rule.languageRanges {
			if err := ctx.Err(); err != nil {
				return err
			}
			tail, matches := strings.CutPrefix(tag, languageRange)
			if languageRange == "*" || (matches && (tail == "" || tail[0] == '-')) {
				return nil
			}
		}
	}
	return r.addResult(ctx, root, rule, focus, "LanguageInConstraintComponent", value)
}
