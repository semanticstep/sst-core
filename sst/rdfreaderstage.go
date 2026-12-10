// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"fmt"

	"github.com/google/uuid"
)

type (
	referencedGraphMapWithIBNodes = map[NamedGraph][]IBNode
	blankNodeT                    = map[string]IBNode
)

// readToStageContext preserves blank-node identity across term conversions.
type readToStageContext struct {
	// Keys distinguish generated and explicit labels. Values are ordinary IBNodes
	// or resolved TermCollection heads; LiteralCollections are not IBNodes.
	blankNodes blankNodeT
}

// convertTripleSubjectInStage resolves an ordinary subject in the Turtle destination.
func convertTripleSubjectInStage(sub rdfTypeSubject, stage Stage, context readToStageContext) (IBNode, error) {
	switch sub.rdfTermType() {
	case rdfTermIRI:
		var ng NamedGraph
		var ib IBNode
		var err error

		// split the IRI into baseIRI and fragment
		base, fragment := sub.(IRI).Split()

		// for subject IBNode, the NamedGraph is searched and created in the state of local NamedGraph
		ng = stage.NamedGraph(IRI(base))
		if ng == nil {
			// if not found and there is no local graphs in the Stage, create a new local NamedGraph
			if len(stage.NamedGraphs()) == 0 {
				ng = stage.CreateNamedGraph(IRI(base))
			} else {
				// if not found and there is already local graph in the Stage, return an error
				// because current RDFRead only support one NamedGraph in one TTL file
				return nil, fmt.Errorf("with subject %v %w", sub, ErrIllegalTripleSubject)
			}
		}

		// if fragment is empty, this IBNode is the NG Node of this NamedGraph
		// otherwise, this IBNode is the normal IRI IBNode
		if fragment == "" {
			ib = ng.GetIRINodeByFragment("")
			if ib == nil {
				ib, err = ng.(*namedGraph).createIRIStringNode("")
				if err != nil {
					return nil, err
				}
			}
		} else {
			// get the IBNode by Fragment
			ib = nodeForFragment(ng, fragment)
		}

		return ib, nil
	case rdfTermBlank:
		return blankToIBNodeInStage(sub.(rdfTypeBlank), stage, context), nil
	case rdfTermLiteral:
		fallthrough
	default:
		return nil, fmt.Errorf("with subject %v: %w", sub, ErrIllegalTripleSubject)
	}
}

// convertTripleObjectInStage converts an ordinary object while reusing node identities.
func convertTripleObjectInStage(obj rdfTypeObject, stage Stage, context readToStageContext) (Term, error) {
	switch obj.rdfTermType() {
	case rdfTermIRI:
		o := iriToNodeInStage(obj.(IRI), stage)
		return o, nil
	case rdfTermBlank:
		o := blankToIBNodeInStage(obj.(rdfTypeBlank), stage, context)
		return o, nil
	case rdfTermLiteral:
		l := obj.(rdfTypeLiteral)
		return convertLiteral(l)
	default:
		panic(obj)
	}
}

// convertLiteral preserves supported XSD datatypes for objects and Collection members,
// Numeric lexical forms and bounds are checked before constructing storage values.
func convertLiteral(l rdfTypeLiteral) (Term, error) {
	switch l.DataType {
	case xsdString:
		return String(l.String()), nil
	case xsdDecimal:
		return NewDecimal(l.String())
	case xsdInteger:
		return NewInteger(l.String())
	case IRI("http://www.w3.org/2001/XMLSchema#positiveInteger"), IRI("http://www.w3.org/2001/XMLSchema#nonNegativeInteger"),
		IRI("http://www.w3.org/2001/XMLSchema#negativeInteger"), IRI("http://www.w3.org/2001/XMLSchema#nonPositiveInteger"):
		return NewTypedString(l.String(), l.DataType)
	case rdfLangString:
		if !IsValidLangTag(l.Lang()) {
			return nil, wrapError(fmt.Errorf("invalid language tag: %q", l.Lang()))
		}
		return LangStringOf(l.String(), l.Lang()), nil
	case xsdDateTime:
		return TypedStringOf(l.String(), &literalTypeDateTime.ibNode), nil
	case xsdDate:
		return TypedStringOf(l.String(), &literalTypeDate.ibNode), nil
	case IRI("http://www.w3.org/2001/XMLSchema#dateTimeStamp"):
		return TypedStringOf(l.String(), &literalTypeDateTimeStamp.ibNode), nil
	}
	value, err := l.Typed()
	if err != nil {
		return nil, wrapError(fmt.Errorf("with literal %q of type %s: %w", l.String(), l.DataType, err))
	}
	switch l.DataType {
	case xsdDouble:
		return Double(value.(float64)), nil
	case xsdFloat:
		return Float(value.(float64)), nil
	case xsdByte:
		return Byte(value.(int64)), nil
	case xsdShort:
		return Short(value.(int64)), nil
	case xsdInt:
		return Int(value.(int64)), nil
	case xsdLong:
		return Long(value.(int64)), nil
	case xsdUnsignedByte:
		return UnsignedByte(value.(uint64)), nil
	case xsdUnsignedShort:
		return UnsignedShort(value.(uint64)), nil
	case xsdUnsignedInt:
		return UnsignedInt(value.(uint64)), nil
	case xsdUnsignedLong:
		return UnsignedLong(value.(uint64)), nil
	case xsdBoolean:
		return Boolean(value.(bool)), nil
	default:
		return nil, wrapError(fmt.Errorf("with literal %v of type %v: %w", l, l.DataType, ErrUnsupportedLiteral))
	}
}

func iriToNodeInStage(iri IRI, stage Stage) IBNode {
	var ng NamedGraph
	var ib IBNode

	// split the IRI into baseIRI and fragment
	base, fragment := iri.Split()

	// search the NamedGraph in the state of local NamedGraph
	ng = stage.NamedGraph(IRI(base))
	if ng == nil {
		// if not found in local, search the NamedGraph in the state of referenced NamedGraph
		// if not found in referenced, create a new referenced NamedGraph
		ng = stage.referencedGraphByURI(base)
	}

	// if fragment is empty, this IBNode is the NG Node of this NamedGraph
	// otherwise, this IBNode is the normal IRI IBNode
	if fragment == "" {
		ib = ng.GetIRINodeByFragment("")
		if ib == nil {
			panic("NG Node not found")
		}
	} else {
		// get the IBNode by Fragment
		ib = nodeForFragment(ng, fragment)
	}
	return ib
}

// blankToIBNodeInStage reuses or creates a blank IBNode in the Turtle destination.
// The unified builder validates NamedGraph ownership before converting terms.
func blankToIBNodeInStage(blank rdfTypeBlank, stage Stage, context readToStageContext) IBNode {
	bGraph := stage.getFirstLoadedGraph()
	if bGraph == nil {
		panic("No main NamedGraph found in the provided TTL file")
	}
	blankLabel := blank.key()
	var d IBNode
	if d, found := context.blankNodes[blankLabel]; found {
		return d
	}
	blankUUID, err := uuid.Parse(blankLabel)
	if err == nil {
		d, err = bGraph.createBlankUuidNode(blankUUID)
		if err != nil {
			panic(err)
		}
	} else {
		d = bGraph.CreateBlankNode()
	}

	context.blankNodes[blankLabel] = d
	return d
}

func nodeForFragment(eg NamedGraph, fragment string) IBNode {
	s := eg.GetIRINodeByFragment(fragment)

	if s == nil {
		s = eg.CreateIRINode(fragment)
	}

	return s
}
