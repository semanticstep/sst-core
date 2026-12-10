// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"context"

	"github.com/semanticstep/sst-core/sst"
)

const nativeXSD = "http://www.w3.org/2001/XMLSchema#"

// Datatype IRIs must match exactly; an integer subtype does not match xsd:integer.
// Numeric SST values already have checked machine representations. TypedString
// dates retain their original lexical form and therefore need validation here.
func (r *nativeValidation) checkDatatype(ctx context.Context, root sst.IBNode, rule *nativeShape, focus, value sst.Term) error {
	if rule.datatype == "" {
		return ctx.Err()
	}
	literal, ok := value.(sst.Literal)
	matches := ok && literal.DataType().IRI().String() == rule.datatype
	if matches && (rule.datatype == nativeXSD+"date" || rule.datatype == nativeXSD+"dateTime" || rule.datatype == nativeXSD+"dateTimeStamp") {
		date, ok := literal.(sst.TypedString)
		matches = false
		if ok {
			_, err := sst.NewTypedString(date.Val, date.Type)
			matches = err == nil
		}
	}
	if matches {
		return ctx.Err()
	}
	return r.addResult(ctx, root, rule, focus, "DatatypeConstraintComponent", value)
}
