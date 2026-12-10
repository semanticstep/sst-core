// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	hexenc "encoding/hex"
	"fmt"
	"strconv"
	"strings"

	"github.com/google/uuid"
)

// sameQueryNode matches IRIs without resolving vocabulary references or creating nodes.
// Blank Node identity is confined to its owning NamedGraph and Stage.
func sameQueryNode(stored *ibNode, value Node) bool {
	if value == nil {
		return false
	}
	if stored == value {
		return true
	}
	if node, ok := value.(IBNode); ok && node.IsBlankNode() {
		return stored.IsBlankNode() && stored.OwningGraph() == node.OwningGraph() && stored.ID() == node.ID()
	}
	return stored.IsIRINode() && stored.hasIRI(value.IRI())
}

// hasIRI reports whether t.IRI() == iri without building t's IRI.
func (t *ibNode) hasIRI(iri IRI) bool {
	rest, ok := strings.CutPrefix(string(iri), t.ng.baseIRI)
	if !ok {
		return false
	}
	switch node := t.ibNodeType().(type) {
	case *ibNodeString:
		if node.fragment == "" {
			return rest == ""
		}
		return len(rest) == len(node.fragment)+1 && rest[0] == '#' && rest[1:] == string(node.fragment)
	case *ibNodeUuid:
		var id [36]byte
		encodeUUID(&id, node.id)
		return len(rest) == len(id)+1 && rest[0] == '#' && rest[1:] == string(id[:])
	}
	return t.IRI() == iri
}

// encodeUUID writes id in the form uuid.UUID.String returns.
func encodeUUID(dst *[36]byte, id uuid.UUID) {
	hexenc.Encode(dst[0:8], id[0:4])
	dst[8] = '-'
	hexenc.Encode(dst[9:13], id[4:6])
	dst[13] = '-'
	hexenc.Encode(dst[14:18], id[6:8])
	dst[18] = '-'
	hexenc.Encode(dst[19:23], id[8:10])
	dst[23] = '-'
	hexenc.Encode(dst[24:], id[10:])
}

// sameQueryTerm compares stored RDF Terms precisely. LiteralCollection retains
// the existing SST content-matching contract, rather than identifying an RDF list head.
func sameQueryTerm(stored, value Term) bool {
	if value == nil {
		return false
	}
	switch stored.TermKind() {
	case TermKindIBNode, TermKindTermCollection:
		node, ok := value.(Node)
		return ok && sameQueryNode(stored.(*ibNode), node)
	case TermKindLiteral:
		literal, ok := value.(Literal)
		return ok && sameQueryLiteral(stored.(Literal), literal)
	case TermKindLiteralCollection:
		a := stored.(LiteralCollection)
		b, ok := value.(LiteralCollection)
		if !ok || a.MemberCount() != b.MemberCount() || a.DataType().IRI() != b.DataType().IRI() {
			return false
		}
		for i := 0; i < a.MemberCount(); i++ {
			if !sameQueryLiteral(a.Member(i), b.Member(i)) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func sameQueryLiteral(a, b Literal) bool {
	left, leftOK := queryLiteralIdentity(a)
	right, rightOK := queryLiteralIdentity(b)
	return leftOK && rightOK && left == right
}

type queryLiteralKey struct {
	datatype IRI
	lexical  string
	language string
}

// queryLiteralIdentity describes the value SST actually retains, without display
// rounding. TypedString uses its declared IRI, including datatypes not stored by SST.
func queryLiteralIdentity(literal Literal) (queryLiteralKey, bool) {
	var key queryLiteralKey
	switch value := literal.apiValue().(type) {
	case String:
		key.lexical = string(value)
	case Decimal:
		key.lexical = string(value)
	case Integer:
		key.lexical = value.String()
	case LangString:
		key.lexical, key.language = value.Val, strings.ToLower(value.LangTag)
	case TypedString:
		if value.Type == nil {
			return key, false
		}
		key.datatype, key.lexical = value.Type.IRI(), value.Val
		return key, true
	case Double:
		key.lexical = strconv.FormatFloat(float64(value), 'g', -1, 64)
	case Float:
		key.lexical = strconv.FormatFloat(float64(value), 'g', -1, 32)
	case Boolean:
		key.lexical = strconv.FormatBool(bool(value))
	case Byte, Short, Int, Long, UnsignedByte, UnsignedShort, UnsignedInt, UnsignedLong:
		key.lexical = fmt.Sprint(value)
	case string:
		key.lexical = value // Internal Literal with a datatype-specific lexical value.
	default:
		return key, false
	}
	key.datatype = literal.DataType().IRI()
	return key, true
}

// queryNodeMatcher matches like sameQueryNode, but classifies value and resolves its IRI at most once across calls.
func queryNodeMatcher(value Node) func(*ibNode) bool {
	var blank, classified, resolved bool
	var iri IRI
	return func(stored *ibNode) bool {
		if value == nil {
			return false
		}
		if stored == value {
			return true
		}
		if !classified {
			node, ok := value.(IBNode)
			blank, classified = ok && node.IsBlankNode(), true
		}
		if blank {
			return sameQueryNode(stored, value)
		}
		if !stored.IsIRINode() {
			return false
		}
		if !resolved {
			iri, resolved = value.IRI(), true
		}
		return stored.hasIRI(iri)
	}
}
