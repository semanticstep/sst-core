// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unsafe"
)

// ErrWriterClosed is the error returned from write() when the Triple/Quad-Writer is closed
var ErrWriterClosed = errors.New("writer is closed and cannot write anymore")

// tripleWriter serializes RDF Triples into one of the following formats:
// N-Triples, Turtle, RDF/XML.
//
// For streaming serialization, use the write() method to write a single Triple
// at a time. Or, if you want to write multiple triples in one batch, use writeAll().
// In either case; when done serializing, Close() must be called, to ensure
// that all writes are persisted, since the writer uses buffered IO.
type tripleWriter struct {
	format        RdfFormat         // Serialization format.
	w             *errWriter        // Buffered writer. Set to nil when Writer is closed.
	Namespaces    map[string]string // IRI->prefix custom mappings.
	curSubj       rdfTypeSubject    // Keep track of current subject, to enable encoding of predicate lists.
	curPred       rdfTypePredicate  // Keep track of current subject, to enable encoding of object list.
	OpenStatement bool              // True when triple statement hasn't been closed (i.e. in a predicate/object list)
	// GenerateNamespaces bool              // True to auto generate namespaces, false if you give it some custom namespaces and do not want generated ones
}

// newTripleWriter returns a new TripleWriter capable of serializing into the
// given io.Writer in the given serialization format.
func newTripleWriter(w io.Writer, f RdfFormat) *tripleWriter {
	return &tripleWriter{
		format:     f,
		w:          &errWriter{w: bufio.NewWriter(w)},
		Namespaces: make(map[string]string),
		// ns:         make(map[string]string),
		// GenerateNamespaces: true,
	}
}

// write serializes a single Triple to the io.Writer of the TripleWriter.
func (e *tripleWriter) write(ng NamedGraph, t rdfTriple) error {
	if e.w == nil {
		return ErrWriterClosed
	}
	switch e.format {
	case RdfFormatTurtle, RdfFormatTriG:
		var s, p, o string

		// object is always rendered the same
		o = e.prefixify(ng, t.Obj)

		if e.OpenStatement {
			// potentially predicate/object list
			// curSubj and curPred is set
			if rdfTermsEqual(e.curSubj, t.Subj) {
				// In predicate or object list
				if rdfTermsEqual(e.curPred, t.Pred) {
					// in object list
					s = " ,\n  "
					p = ""
				} else {
					// in predicate list
					p = e.prefixifyPredicate(ng, t.Pred)

					// check if predicate introduced new prefix directive
					if e.OpenStatement {
						// in predicate list
						s = " ;\n "
						e.curPred = t.Pred
					} else {
						// previous statement closed
						e.curSubj = t.Subj
						s = e.prefixify(ng, t.Subj)
						e.curPred = t.Pred
					}
				}
			} else {
				// not in predicate/object list
				// close previous statement
				e.w.write([]byte(" .\n"))
				e.OpenStatement = false
				p = e.prefixifyPredicate(ng, t.Pred)
				e.curSubj = t.Subj
				s = e.prefixify(ng, t.Subj)
				e.curPred = t.Pred
			}
		} else {
			// either first statement, or after a prefix directive
			p = e.prefixifyPredicate(ng, t.Pred)
			s = e.prefixify(ng, t.Subj)
			e.curSubj = t.Subj
			e.curPred = t.Pred
		}

		// always keep statement open, in case next triple can mean predicate/object list
		e.OpenStatement = true

		e.w.write([]byte(s))
		e.w.write([]byte(" "))
		e.w.write([]byte(p))
		e.w.write([]byte(" "))
		e.w.write([]byte(o))

		if e.w.err != nil {
			return e.w.err
		}
	default:
		panic("TODO")
	}
	return nil
}

// writeAll serializes a slice of Triples to the io.Writer of the TripleWriter.
// It will ignore duplicate triples.
//
// Note that this function will modify the given slice of triples by sorting it in-place.
func (e *tripleWriter) writeAll(ts []rdfTriple) error {
	// if e.w == nil {
	// 	return ErrWriterClosed
	// }
	// switch e.format {
	// case RdfFormatTurtle:
	// 	// Sort triples by Subject, then Predicate, to maximize predicate and object lists.
	// 	sort.Sort(bySubjectThenPred(triples(ts)))

	// 	var s, p, o string

	// 	for i, t := range ts {
	// 		// object is always rendered the same
	// 		o = e.prefixify(ng, t.Obj)

	// 		if e.OpenStatement {
	// 			// potentially predicate/object list
	// 			// curSubj and curPred is set
	// 			if rdfTermsEqual(e.curSubj, t.Subj) {
	// 				// In predicate or object list
	// 				if rdfTermsEqual(e.curPred, t.Pred) {
	// 					// in object list

	// 					// check if this triple is a duplicate of the preceding triple
	// 					if i > 0 && rdfTermsEqual(t.Obj, ts[i-1].Obj) {
	// 						continue
	// 					}

	// 					s = " ,\n\t"
	// 					p = ""
	// 				} else {
	// 					// in predicate list
	// 					p = e.prefixify(ng, t.Pred)

	// 					// check if predicate introduced new prefix directive
	// 					if e.OpenStatement {
	// 						// in predicate list
	// 						s = " ;\n"
	// 						e.curPred = t.Pred
	// 					} else {
	// 						// previous statement closed
	// 						e.curSubj = t.Subj
	// 						s = e.prefixify(t.Subj)
	// 						e.curPred = t.Pred
	// 					}
	// 				}
	// 			} else {
	// 				// not in predicate/object list
	// 				// close previous statement
	// 				e.w.write([]byte(" .\n"))
	// 				e.OpenStatement = false
	// 				p = e.prefixify(t.Pred)
	// 				e.curSubj = t.Subj
	// 				s = e.prefixify(t.Subj)
	// 				e.curPred = t.Pred
	// 			}
	// 		} else {
	// 			// either first statement, or after a prefix directive
	// 			p = e.prefixify(t.Pred)
	// 			s = e.prefixify(t.Subj)
	// 			e.curSubj = t.Subj
	// 			e.curPred = t.Pred
	// 		}

	// 		// always keep statement open, in case next triple can mean predicate/object list
	// 		e.OpenStatement = true

	// 		e.w.write([]byte(s))
	// 		e.w.write([]byte("\t"))
	// 		e.w.write([]byte(p))
	// 		e.w.write([]byte("\t"))
	// 		e.w.write([]byte(o))

	// 		if e.w.err != nil {
	// 			return e.w.err
	// 		}
	// 	}
	// default:
	// 	panic("TODO")
	// }
	return nil
}

// close finalizes an s session, ensuring that any concluding tokens are
// written should it be needed (eg.g close the root tag for RDF/XML) and
// flushes the underlying buffered writer.
//
// The writer cannot write anymore when close() has been called.
func (e *tripleWriter) close() error {
	if e.OpenStatement {
		e.w.write([]byte(" .")) // Close final statement
		if e.w.err != nil {
			return e.w.err
		}
	}
	err := e.w.w.Flush()
	e.w = nil
	return err
}

// prefixify converts an rdfTerm into its prefixed form if possible.
// Predicate abbreviations are handled separately; rdf:type is an ordinary IRI here.
// It attempts to split the IRI into a prefix and namespace, and uses custom namespaces if specified.
// If namespaces are to be generated, it creates a new prefix and writes the prefix declaration.
// Literals use shorthand where possible and an available prefix for explicit datatypes.
// The function returns the prefixed form of the term or its serialized form if prefixing is not possible.
func (e *tripleWriter) prefixify(ng NamedGraph, t rdfTerm) string {
	format := e.format
	if format != RdfFormatTurtle && format != RdfFormatTriG {
		format = RdfFormatTurtle
	}

	if t.rdfTermType() == rdfTermIRI {
		base, fragment := t.(IRI).Split()
		if fragment == "" {
			// cannot split into prefix and namespace
			return t.rdfSerialize(format)
		}

		var prefix string
		var ok bool
		// look for base in prefix map
		// in sst logic, this Namespace will be printed out always
		prefix, ok = e.Namespaces[base]
		if !ok {
			// TriG declares its prefixes before any graph blocks.
			if format == RdfFormatTriG {
				return t.rdfSerialize(format)
			}
			if ng != nil && ng.(*namedGraph).ngNumber != 0 && ng.(*namedGraph).ngNumber != -1 {
				prefix = fmt.Sprintf("ns%d", ng.(*namedGraph).ngNumber)
			} else {
				panic(fmt.Sprintf("prefix for %s not found, check if vocabulary is registered", base))
			}
			e.Namespaces[base] = prefix

			if e.OpenStatement {
				e.w.write([]byte(" .\n"))
			}
			e.w.write([]byte(fmt.Sprintf("@prefix %s: <%s#> .\n", prefix, base)))
			e.OpenStatement = false
		}
		return fmt.Sprintf("%s:%s", prefix, escapeLocal(fragment))
	}
	if t.rdfTermType() == rdfTermLiteral {
		literal := t.(rdfTypeLiteral)
		switch literal.DataType {
		case xsdString, xsdInteger, xsdBoolean, rdfLangString:
			return literal.rdfSerialize(format)
		case xsdDecimal:
			if turtleDecimalLexical.MatchString(literal.str) {
				return literal.str
			}
		case xsdDouble:
			if strings.ContainsAny(literal.str, "Ee") && xsdFloatLexical.MatchString(literal.str) {
				return literal.str
			}
		}
		base, fragment := literal.DataType.Split()
		if prefix, ok := e.Namespaces[base]; ok && fragment != "" {
			return fmt.Sprintf("\"%s\"^^%s:%s", escapeLiteral(literal.String()), prefix, escapeLocal(fragment))
		}
	}
	return t.rdfSerialize(format)
}

// escapeLocal escapes a Turtle local name (PN_LOCAL) fragment so it can be
// safely appended after a prefix (e.g. ":foo"). Characters that are only
// valid via PN_LOCAL_ESC are always backslash-escaped. '-' is escaped only
// when it appears as the first character, and '.' is escaped only when it
// appears as the last character, because both are valid inside PN_LOCAL but
// not at those positions.
// See https://www.w3.org/TR/turtle/#grammar-production-PN_LOCAL
func escapeLocal(rest string) string {
	runes := []rune(rest)
	var b bytes.Buffer
	for i, r := range runes {
		needsEscape := false
		if int(r) <= 126 && int(r) >= 33 {
			switch r {
			// Characters only valid via PN_LOCAL_ESC — must always be escaped
			case '~', '!', '$', '&', '\'', '(', ')', '*', '+', ',', ';', '=', '/', '?', '#', '@', '%':
				needsEscape = true
			// '-' is valid in PN_CHARS but not as the first character of PN_LOCAL
			case '-':
				if i == 0 {
					needsEscape = true
				}
			// '.' is valid in the middle of PN_LOCAL but not as the last character
			case '.':
				if i == len(runes)-1 {
					needsEscape = true
				}
			}
		}
		if needsEscape {
			b.WriteRune('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

type triples []rdfTriple

type bySubjectThenPred triples

func (t bySubjectThenPred) Len() int {
	return len(t)
}

func (t bySubjectThenPred) Swap(i, j int) {
	t[i], t[j] = t[j], t[i]
}

func (t bySubjectThenPred) Less(i, j int) bool {
	// todo implement custom compressing function which returns -1 0 1 for less, equal, greater
	// https://groups.google.com/forum/#!topic/golang-nuts/5mMdKvkxWxo
	// see also bytes.Compare
	p, q := t[i].Subj.rdfSerialize(RdfFormatTurtle), t[j].Subj.rdfSerialize(RdfFormatTurtle)
	switch {
	case p < q:
		return true
	case q < p:
		return false
	default:
		// subjects are equal, continue by comparing predicates
		return t[i].Pred.rdfSerialize(RdfFormatTurtle) < t[j].Pred.rdfSerialize(RdfFormatTurtle)
	}
}

type errWriter struct {
	w   *bufio.Writer
	err error
}

func (ew *errWriter) write(buf []byte) {
	if ew.err != nil {
		return
	}
	_, ew.err = ew.w.Write(buf)
}

const (
	termLiteralCollection = rdfTermType(iota + 1024)
	termCollection
	termInlineBlankNode
)

const lineLen = 80

// Turtle DECIMAL requires a point followed by at least one digit.
var turtleDecimalLexical = regexp.MustCompile(`^[+-]?[0-9]*\.[0-9]+$`)

var (
	// ErrUnsupportedLiteral indicates unsupported literal error.
	firstIRI = rdfFirst.IRI()
	restIRI  = rdfRest.IRI()
	nilIRI   = rdfNil.IRI()
)

func (g *namedGraph) RdfWrite(w io.Writer, format RdfFormat) (err error) {
	if format != RdfFormatTurtle && format != RdfFormatTriG {
		return fmt.Errorf("%w: RDF write format %v", ErrUnsupportedRdfFormat, format)
	}
	g.stage.numberNGs()
	writer := newTripleWriter(w, format)
	if format == RdfFormatTriG {
		return toWriterTriG([]NamedGraph{g}, writer)
	}
	return toWriter(g, writer)
}

// RdfWrite writes all NamedGraphs in this Stage to the given writer in the specified RDF format.
// Currently supports RdfFormatTriG which allows exporting multiple named graphs in a single file.
// For RdfFormatTurtle, only the first NamedGraph will be written (use NamedGraph.RdfWrite instead).
func (s *stage) RdfWrite(w io.Writer, format RdfFormat) error {
	if format != RdfFormatTurtle && format != RdfFormatTriG {
		return fmt.Errorf("%w: RDF write format %v", ErrUnsupportedRdfFormat, format)
	}
	s.numberNGs()
	writer := newTripleWriter(w, format)

	// Get all local named graphs
	graphs := s.NamedGraphs()
	if len(graphs) == 0 {
		return nil
	}

	// Sort graphs by IRI to ensure stable output order across runs.
	sort.Slice(graphs, func(i, j int) bool {
		return graphs[i].IRI().String() < graphs[j].IRI().String()
	})

	// Only TriG format supports multiple graphs
	if format != RdfFormatTriG {
		// For non-TriG formats, write only the first graph
		return toWriter(graphs[0], writer)
	}

	// For TriG format, write all graphs with named graph blocks
	return toWriterTriG(graphs, writer)
}

// writerContext preserves output node identities and controls inline RDF syntax.
type writerContext struct {
	writer               *tripleWriter           // Destination, RDF format and namespace state.
	blankNodes           map[IBNode]rdfTypeBlank // Stable output labels; shared Stage nodes reuse the same label.
	collectionCnt        int                     // Generated label counter for expanded collection cells.
	allowCollectionTerms bool                    // Enable inline collection/property-list terms; otherwise emit explicit Triples.
}

// https://www.w3.org/TR/turtle/#grammar-production-PN_LOCAL_ESC
var pnLocalEsc = regexp.MustCompile(`([_~.\-!$&'()*+,;=/?#@%])`)

// Writer is the interface that allows to write rdf.Triple instances in a streaming way.
// Write() is called repeatedly for all triples that should be written.
// Close() is invoked when the writing loop finishes and allows to flush internal buffers.
func toWriter(graph NamedGraph, writer *tripleWriter) (err error) {
	defer func() {
		cErr := writer.close()
		if err == nil {
			err = cErr
		}
	}()

	sortedNodes, err := getSortedTriplesIBNodes(graph.(*namedGraph))
	if err != nil {
		return err
	}

	isTurtle := tripleWriterFormat(writer) == RdfFormatTurtle
	writer.Namespaces[owlVocabulary.BaseIRI] = "owl"
	writer.Namespaces[rdfVocabulary.BaseIRI] = "rdf"
	writer.Namespaces[rdfsVocabulary.BaseIRI] = "rdfs"
	writer.Namespaces[lciVocabulary.BaseIRI] = "lci"
	writer.Namespaces[ssoVocabulary.BaseIRI] = "sso"
	writer.Namespaces[xsdVocabulary.BaseIRI] = "xsd"

	for ns, pfx := range namespaceToPrefixMap {
		writer.Namespaces[ns] = pfx
	}

	var namespaces []string
	namespacesMap := make(map[string]struct{})
	namespaces = append(namespaces, owlVocabulary.BaseIRI)
	namespacesMap[owlVocabulary.BaseIRI] = struct{}{}

	namespaces = append(namespaces, rdfVocabulary.BaseIRI)
	namespacesMap[rdfVocabulary.BaseIRI] = struct{}{}

	namespaces = append(namespaces, xsdVocabulary.BaseIRI)
	namespacesMap[xsdVocabulary.BaseIRI] = struct{}{}

	for _, ng := range graph.Stage().ReferencedGraphs() {
		// if the referenced graph is not added
		if _, ok := namespacesMap[string(ng.IRI())]; !ok {
			// if the referenced graph has prefix in the writer, otherwise it should start with "ns" and handled afterwards
			if _, ok := writer.Namespaces[string(ng.IRI())]; ok {
				namespaces = append(namespaces, string(ng.IRI()))
				namespacesMap[string(ng.IRI())] = struct{}{}
			}
		}
	}

	// write prefixes
	if isTurtle {
		sort.Strings(namespaces)
		for _, base := range namespaces {
			prefix := writer.Namespaces[base]
			if writer.OpenStatement {
				writer.w.write([]byte(" .\n"))
			}
			writer.w.write([]byte(fmt.Sprintf("@prefix %s: <%s#> .\n", prefix, base)))
		}
		// write current NamedGraph
		writer.w.write([]byte(fmt.Sprintf("@prefix %s: <%s#> .\n", "", graph.IRI().String())))
	}

	graphDirectImports := graph.DirectImports()

	graphImportURLs := make([]IRI, 0, len(graphDirectImports))
	for _, ng := range graphDirectImports {
		graphImportURLs = append(graphImportURLs, ng.IRI())
	}
	sort.Slice(graphImportURLs, func(i, j int) bool {
		return strings.Compare(graphImportURLs[i].String(), graphImportURLs[j].String()) < 0
	})
	if isTurtle {
		// write imports
		for _, u := range graphImportURLs {
			importIRI := u

			p, s := importIRI.Split()
			if s != "" {
				pIRI, err := NewIRI(p)
				if err != nil {
					return err
				}
				writer.prefixify(graph, pIRI)
			}
		}
		// write current graph with empty prefix
		writer.Namespaces[graph.IRI().String()] = ""
		writer.prefixify(graph, graph.IRI())
	}

	encFormat := *(*RdfFormat)(unsafe.Pointer(writer))
	wc := writerContext{
		writer:               writer,
		blankNodes:           map[IBNode]rdfTypeBlank{},
		allowCollectionTerms: encFormat == RdfFormatTurtle,
	}
	var triples []rdfTriple

	if err := prepareRdfNamespaces(writer, sortedNodes); err != nil {
		return err
	}

	writeToTripleWriter(writer, ([]byte)("\n"))
	wc.collectionCnt = 0

	// handle NG Node
	for pos, s := range sortedNodes {
		// this is the NG node
		if s.IsIRINode() && s.Fragment() == "" {
			self, _ := graph.IRI().Split()
			selfIRI, err := NewIRI(self)
			// selfIRI := graph.IRI()
			if err != nil {
				return err
			}
			rdfTypeIRI := rdfType.IRI()
			owlOntologyIRI := owlOntology.IRI()
			err = writer.write(graph, rdfTriple{Subj: selfIRI, Pred: rdfTypeIRI, Obj: owlOntologyIRI})
			if err != nil {
				return err
			}
			err = s.ForAll(func(index int, ts, tp IBNode, to Term) error {
				if s == ts { // check for forward references
					if tp.Is(rdfType) && to.TermKind() == TermKindIBNode && to.(IBNode).Is(owlOntology) {
						// do nothing
						// because this triple is written above
					} else {
						triples, err := nodeTripleToRdfTriples(index, ts, tp, to, &wc, triples[:0])
						if err != nil {
							return err
						}
						for _, triple := range triples {
							triple.Subj = selfIRI
							err := writer.write(graph, triple)
							if err != nil {
								return err
							}
						}
						return nil
					}
				}
				return nil
			})
			if err != nil {
				panic(err)
			}

			for _, u := range graphImportURLs {
				importIRIStr := strings.TrimSuffix(u.String(), "#")
				importIRI, err := NewIRI(importIRIStr)
				if err != nil {
					return err
				}
				err = writer.write(graph, rdfTriple{Subj: selfIRI, Pred: owlImports.IRI(), Obj: importIRI})
				if err != nil {
					return err
				}
			}
			sortedNodes = removeElementGeneric(sortedNodes, pos)
			break
		}
	}

	// handle other Nodes
	for _, s := range sortedNodes {
		inlineCol, err := canInlineAsCollection(s)
		if err != nil {
			return err
		}
		if inlineCol && wc.allowCollectionTerms {
			continue
		}
		inlineCol, err = canInlineAsBlankNode(s)
		if err != nil {
			return err
		}
		if inlineCol && wc.allowCollectionTerms {
			continue
		}
		err = s.ForAll(func(index int, ts, tp IBNode, to Term) error {
			if s == ts { // check for forward references
				triples, err := nodeTripleToRdfTriples(index, ts, tp, to, &wc, triples[:0])
				if err != nil {
					return err
				}
				for _, triple := range triples {
					err := writer.write(graph, triple)
					if err != nil {
						return err
					}
				}
				return nil
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// remove an element from a slice
func removeElementGeneric[T any](slice []T, index int) []T {
	if index < 0 || index >= len(slice) {
		return slice
	}
	return append(slice[:index], slice[index+1:]...)
}

// prepareRdfNamespaces visits source Triples before serializing inline terms.
// Nested blank-node properties may use an unregistered external namespace;
// serializing them during discovery would depend on node iteration order.
func prepareRdfNamespaces(writer *tripleWriter, nodes []IBNode) error {
	for _, node := range nodes {
		if err := visitRdfNamespaceNodes(node, func(term IBNode) {
			writer.prefixify(term.OwningGraph(), term.IRI())
		}); err != nil {
			return err
		}
	}
	return nil
}

func visitRdfNamespaceNodes(node IBNode, visit func(IBNode)) error {
	return node.ForAll(func(_ int, subject, predicate IBNode, object Term) error {
		if subject != node {
			return nil
		}
		visit(predicate)
		switch value := object.(type) {
		case IBNode:
			if value.IsIRINode() {
				visit(value)
			}
		case Literal:
			visit(value.DataType())
		case LiteralCollection:
			visit(value.DataType())
		}
		return nil
	})
}

// nodeTripleToRdfTriples expands compact members only for actual SST collections.
// Ordinary first/rest cells keep their individual Triples and observable topology.
func nodeTripleToRdfTriples(
	index int,
	ts, tp IBNode,
	to Term,
	wc *writerContext,
	triples []rdfTriple,
) ([]rdfTriple, error) {
	col, isCollection := ts.AsCollection()
	if isCollection && tp.Is(rdfFirst) && index != 0 {
		return triples, nil
	}
	sub, _, err := toIRIOrBlankNode(ts, wc)
	if err != nil {
		return nil, err
	}
	out, err := toRdfObject(to, wc, triples)
	if err != nil {
		return nil, err
	}
	out[0].Subj = sub
	out[0].Pred = tp.IRI()
	if isCollection && tp.Is(rdfFirst) {
		outL := len(out)
		if wc.allowCollectionTerms {
			oct, err := termFromTermCollection(col, 1, wc)
			if err != nil {
				return nil, err
			}
			out = append(out, rdfTriple{Obj: oct})
		} else {
			out, err = collectionToRdfTriples(func(e func(object Term)) {
				col.ForMembers(func(index int, object Term) {
					if index != 0 {
						e(object)
					}
				})
			}, out, wc)
			if err != nil {
				return nil, err
			}
		}
		sub, _, err := toIRIOrBlankNode(ts, wc)
		if err != nil {
			return nil, err
		}
		out[outL].Subj = sub
		out[outL].Pred = restIRI
	}
	return out, nil
}

// toRdfObject chooses inline syntax or explicit references/Triples without
// bypassing the identity and topology checks for collection and blank nodes.
func toRdfObject(o Term, wc *writerContext, triples []rdfTriple) ([]rdfTriple, error) {
	switch o.TermKind() {
	case TermKindIBNode, TermKindTermCollection:
		o := o.(IBNode)
		inlineCol, err := canInlineAsCollection(o)
		if err != nil {
			return triples, err
		}
		var obj rdfTypeObject
		if inlineCol && wc.allowCollectionTerms {
			objCollection, _ := o.AsCollection()
			obj, err = termFromTermCollection(objCollection, 0, wc)
			if err != nil {
				return nil, err
			}
		} else {
			inlineBlank, err := canInlineAsBlankNode(o)
			if err != nil {
				return nil, err
			}
			if inlineBlank && wc.allowCollectionTerms {
				obj, err = termFromInlineBlankNode(o, wc)
			} else {
				_, obj, err = toIRIOrBlankNode(o, wc)
			}
			if err != nil {
				return nil, err
			}
		}
		return append(triples, rdfTriple{Obj: obj}), err
	case TermKindLiteral:
		l := o.(Literal)
		objLiteral, err := termFromLiteral(l)
		if err != nil {
			return triples, err
		}
		return append(triples, rdfTriple{Obj: objLiteral}), nil
	case TermKindLiteralCollection:
		c := o.(*literalCollection)
		if wc.allowCollectionTerms {
			colTerm, err := termFromLiteralCollection(*c, wc.writer)
			if err != nil {
				return nil, err
			}
			return append(triples, rdfTriple{Obj: colTerm}), nil
		}
		out, err := collectionToRdfTriples(func(e func(o Term)) {
			c.forInternalMembers(func(_ int, l Literal) { e(l.(Term)) })
		}, triples, wc)
		return out, err
	}
	panic(o.TermKind())
}

// used in rdfWrite
func termFromLiteral(l Literal) (rdfTypeLiteral, error) {
	value := l.apiValue()
	dataType := l.DataType()
	dataTypeURI := dataType.IRI()
	var err error
	var objLiteral rdfTypeLiteral
	switch dataType {
	case &literalTypeString.ibNode:
		objLiteral, err = newLiteral(string(value.(String)))
	case &literalTypeDecimal.ibNode:
		objLiteral = rdfNewTypedLiteral(string(value.(Decimal)), dataTypeURI)
	case &literalTypeLangString.ibNode:
		objLiteral, err = rdfNewLangLiteral(value.(LangString).Val, value.(LangString).LangTag)
	case &literalTypeDouble.ibNode:
		objLiteral = rdfNewTypedLiteral(xsdFloatString(float64(value.(Double)), 64), dataTypeURI)
	case &literalTypeFloat.ibNode:
		objLiteral = rdfNewTypedLiteral(xsdFloatString(float64(value.(Float)), 32), dataTypeURI)
	case &literalTypeInteger.ibNode:
		objLiteral = rdfNewTypedLiteral(fmt.Sprint(value), dataTypeURI)
	case &literalTypeBoolean.ibNode:
		objLiteral = rdfNewTypedLiteral(strconv.FormatBool(bool(value.(Boolean))), dataTypeURI)
	case &literalTypeByte.ibNode:
		objLiteral = rdfNewTypedLiteral(strconv.FormatInt(int64(value.(Byte)), 10), dataTypeURI)
	case &literalTypeShort.ibNode:
		objLiteral = rdfNewTypedLiteral(strconv.FormatInt(int64(value.(Short)), 10), dataTypeURI)
	case &literalTypeInt.ibNode:
		objLiteral = rdfNewTypedLiteral(strconv.FormatInt(int64(value.(Int)), 10), dataTypeURI)
	case &literalTypeLong.ibNode:
		objLiteral = rdfNewTypedLiteral(strconv.FormatInt(int64(value.(Long)), 10), dataTypeURI)
	case &literalTypeUnsignedByte.ibNode:
		objLiteral = rdfNewTypedLiteral(strconv.FormatUint(uint64(value.(UnsignedByte)), 10), dataTypeURI)
	case &literalTypeUnsignedShort.ibNode:
		objLiteral = rdfNewTypedLiteral(strconv.FormatUint(uint64(value.(UnsignedShort)), 10), dataTypeURI)
	case &literalTypeUnsignedInt.ibNode:
		objLiteral = rdfNewTypedLiteral(strconv.FormatUint(uint64(value.(UnsignedInt)), 10), dataTypeURI)
	case &literalTypeUnsignedLong.ibNode:
		objLiteral = rdfNewTypedLiteral(strconv.FormatUint(uint64(value.(UnsignedLong)), 10), dataTypeURI)
	case &literalTypeDate.ibNode, &literalTypePositiveInteger.ibNode, &literalTypeNonNegativeInteger.ibNode,
		&literalTypeNegativeInteger.ibNode, &literalTypeNonPositiveInteger.ibNode:
		objLiteral = rdfNewTypedLiteral(value.(TypedString).Val, dataTypeURI)
	case &literalTypeDateTime.ibNode:
		objLiteral = rdfNewTypedLiteral(value.(TypedString).Val, dataTypeURI)
	case &literalTypeDateTimeStamp.ibNode:
		objLiteral = rdfNewTypedLiteral(value.(TypedString).Val, dataTypeURI)
	default:
		err = fmt.Errorf("with literal %v of type %v: %w", l, dataTypeURI, ErrUnsupportedLiteral)
	}
	return objLiteral, err
}

// xsdFloatString emits XSD special values and formats finite doubles with an exponent.
func xsdFloatString(value float64, bits int) string {
	switch {
	case math.IsNaN(value):
		return "NaN"
	case math.IsInf(value, 1):
		return "INF"
	case math.IsInf(value, -1):
		return "-INF"
	default:
		if bits == 64 {
			mantissa, exponent, _ := strings.Cut(strconv.FormatFloat(value, 'E', -1, bits), "E")
			if !strings.Contains(mantissa, ".") {
				mantissa += ".0"
			}
			digits := strings.TrimLeft(exponent[1:], "0")
			switch {
			case digits == "":
				return mantissa + "E0"
			case exponent[0] == '-':
				return mantissa + "E-" + digits
			default:
				return mantissa + "E" + digits
			}
		}
		text := strconv.FormatFloat(value, 'g', -1, bits)
		if !strings.ContainsAny(text, ".eE") {
			text += ".0"
		}
		return text
	}
}

func collectionToRdfTriples(
	forMembers func(e func(o Term)),
	triples []rdfTriple,
	wc *writerContext,
) ([]rdfTriple, error) {
	outL := len(triples)
	out := append(triples, rdfTriple{})
	out[outL].Obj = nilIRI
	var err error
	forMembers(func(l Term) {
		if err != nil {
			return
		}
		rdfList, e := newCollectionBlankNode(wc)
		if e != nil {
			err = e
			return
		}
		out[outL].Obj = rdfList
		outL = len(out)
		out, err = toRdfObject(l, wc, out)
		out[outL].Subj = rdfList
		out[outL].Pred = firstIRI
		outL = len(out)
		out = append(out, rdfTriple{
			Subj: rdfList,
			Pred: restIRI,
			Obj:  nilIRI,
		})
	})
	return out, err
}

func newCollectionBlankNode(wc *writerContext) (rdfTypeBlank, error) {
	b, err := rdfNewBlank(fmt.Sprintf("l%d", wc.collectionCnt))
	wc.collectionCnt++
	return b, err
}

func toIRIOrBlankNode(s IBNode, wc *writerContext) (rdfTypeSubject, rdfTypeObject, error) {
	if s.IsBlankNode() {
		blank, found := wc.blankNodes[s]
		if found {
			return blank, blank, nil
		}
		blank, err := rdfNewBlank(fmt.Sprintf("b%d", len(wc.blankNodes)))
		if err != nil {
			return nil, nil, err
		}
		wc.blankNodes[s] = blank
		return blank, blank, nil
	}
	iri := s.IRI()
	if wc.writer.format == RdfFormatTriG {
		return iri, iri, nil
	}
	if wc.writer.prefixify(s.OwningGraph(), iri) != iri.rdfSerialize(wc.writer.format) {
		prefix, suffix := iri.Split()
		suffix = pnLocalEsc.ReplaceAllStringFunc(suffix, func(s string) string { return s })

		iriString := prefix + "#" + suffix
		iri = *(*IRI)(unsafe.Pointer(&iriString))
	}
	return iri, iri, nil
}

// canInlineAsCollection requires a real collection with one use and no extra
// subject properties, so inline syntax does not discard sharing or metadata.
func canInlineAsCollection(s IBNode) (bool, error) {
	if _, ok := s.AsCollection(); ok {
		var inlineCnt int
		err := s.ForAll(func(_ int, ts, tp IBNode, to Term) error {
			if s == ts {
				if !tp.Is(rdfFirst) {
					inlineCnt += 2
					return errBreakFor
				}
			} else {
				inlineCnt++
				if inlineCnt > 1 {
					return errBreakFor
				}
			}
			return nil
		})
		if err != nil && err != errBreakFor { // nolint:errorlint
			return false, err
		}
		return inlineCnt == 1, nil
	}
	return false, nil
}

// canInlineAsBlankNode checks whether property-list syntax preserves node usage.
// Ordinary list cells remain explicit to preserve topology and avoid cyclic recursion.
func canInlineAsBlankNode(s IBNode) (bool, error) {
	if s.IsBlankNode() {
		var useCnt int
		err := s.ForAll(func(_ int, ts, tp IBNode, _ Term) error {
			// Ordinary RDF list cells retain their identity and topology. In
			// particular, inlining cyclic cells could recurse or omit a cycle.
			if s == ts && !s.IsTermCollection() && (tp.Is(rdfFirst) || tp.Is(rdfRest)) {
				useCnt = 2
				return errBreakFor
			}
			if s != ts {
				useCnt++
				if useCnt > 1 {
					return errBreakFor
				}
			}
			return nil
		})
		if err != nil && err != errBreakFor { // nolint:errorlint
			return false, err
		}
		return useCnt == 1, nil
	}
	return false, nil
}

// Turtle and TriG allow "a" only in predicate position.
func (e *tripleWriter) prefixifyPredicate(ng NamedGraph, predicate rdfTypePredicate) string {
	if predicate == IRI("http://www.w3.org/1999/02/22-rdf-syntax-ns#type") {
		return "a"
	}
	return e.prefixify(ng, predicate)
}

func serializePredicate(predicate rdfTypePredicate, twr *tripleWriter) string {
	if twr != nil {
		return twr.prefixifyPredicate(nil, predicate)
	}
	return predicate.rdfSerialize(RdfFormatTurtle)
}

func serializeTerm(mTerm rdfTerm, twr *tripleWriter) string {
	if twr != nil {
		return twr.prefixify(nil, mTerm)
	}
	return mTerm.rdfSerialize(RdfFormatTurtle)
}

// toWriterTriG writes all NamedGraphs in TriG format.
// TriG is an extension of Turtle that supports named graphs using graph blocks.
func toWriterTriG(graphs []NamedGraph, writer *tripleWriter) (err error) {
	defer func() {
		cErr := writer.close()
		if err == nil {
			err = cErr
		}
	}()

	if err := writeTriGPrefixes(graphs, writer); err != nil {
		return err
	}

	// Share blank-node label scope across all graph blocks.
	// Per RDF 1.1 TriG, a blank node label represents the same blank node
	// throughout the document, so labels must be unique globally.
	wc := &writerContext{
		writer:               writer,
		blankNodes:           map[IBNode]rdfTypeBlank{},
		allowCollectionTerms: true,
	}

	// Process each named graph
	for _, graph := range graphs {
		if err := writeNamedGraphTriG(graph, writer, wc); err != nil {
			return err
		}
	}

	return nil
}

// writeTriGPrefixes declares namespaces used by the exported NamedGraphs.
// Visiting all their IBNodes also covers properties and members serialized inline.
func writeTriGPrefixes(graphs []NamedGraph, writer *tripleWriter) error {
	preferred := map[string]string{
		owlVocabulary.BaseIRI:  "owl",
		rdfVocabulary.BaseIRI:  "rdf",
		rdfsVocabulary.BaseIRI: "rdfs",
		lciVocabulary.BaseIRI:  "lci",
		ssoVocabulary.BaseIRI:  "sso",
		xsdVocabulary.BaseIRI:  "xsd",
	}
	maps.Copy(preferred, namespaceToPrefixMap)

	namespaces := map[string]struct{}{
		owlVocabulary.BaseIRI: {},
		rdfVocabulary.BaseIRI: {},
		xsdVocabulary.BaseIRI: {},
	}
	for _, graph := range graphs {
		namespaces[graph.IRI().String()] = struct{}{}
		if err := graph.ForAllIBNodes(func(node IBNode) error {
			return visitRdfNamespaceNodes(node, func(term IBNode) {
				if base, fragment := term.IRI().Split(); fragment != "" {
					namespaces[base] = struct{}{}
				}
			})
		}); err != nil {
			return err
		}
	}
	bases := slices.Sorted(maps.Keys(namespaces))
	used := make(map[string]bool, len(bases))
	for _, base := range bases {
		if prefix, ok := preferred[base]; ok && !used[prefix] {
			writer.Namespaces[base] = prefix
			used[prefix] = true
		}
	}

	next := 1
	for _, base := range bases {
		prefix, ok := writer.Namespaces[base]
		for !ok {
			prefix = fmt.Sprintf("ns%d", next)
			next++
			ok = !used[prefix]
		}
		writer.Namespaces[base] = prefix
		used[prefix] = true
		writer.w.write([]byte(fmt.Sprintf("@prefix %s: <%s#> .\n", prefix, base)))
	}
	return nil
}

// writeNamedGraphTriG writes a single NamedGraph in TriG format with graph block.
func writeNamedGraphTriG(graph NamedGraph, writer *tripleWriter, wc *writerContext) error {
	// Close any previous statement before starting a new graph block
	if writer.OpenStatement {
		writer.w.write([]byte(" .\n"))
		writer.OpenStatement = false
	}

	writer.w.write([]byte(fmt.Sprintf("\n%s {\n", graph.IRI().rdfSerialize(RdfFormatTriG))))

	// Write the graph content using a modified version of toWriter
	if err := writeGraphContentTriG(graph, writer, wc); err != nil {
		return err
	}

	// Close the graph block
	if writer.OpenStatement {
		writer.w.write([]byte(" .\n"))
		writer.OpenStatement = false
	}
	writer.w.write([]byte("}\n"))

	return nil
}

// writeGraphContentTriG writes the triples of a NamedGraph within a TriG graph block.
func writeGraphContentTriG(graph NamedGraph, writer *tripleWriter, wc *writerContext) error {
	sortedNodes, err := getSortedTriplesIBNodes(graph.(*namedGraph))
	if err != nil {
		return err
	}

	graphDirectImports := graph.DirectImports()

	graphImportURLs := make([]IRI, 0, len(graphDirectImports))
	for _, ng := range graphDirectImports {
		graphImportURLs = append(graphImportURLs, ng.IRI())
	}
	sort.Slice(graphImportURLs, func(i, j int) bool {
		return strings.Compare(graphImportURLs[i].String(), graphImportURLs[j].String()) < 0
	})

	var triples []rdfTriple

	writeToTripleWriter(writer, ([]byte)("\n"))

	// Handle NG Node (the node with empty fragment representing the graph itself)
	for pos, s := range sortedNodes {
		if s.IsIRINode() && s.Fragment() == "" {
			self, _ := graph.IRI().Split()
			selfIRI, err := NewIRI(self)
			if err != nil {
				return err
			}
			rdfTypeIRI := rdfType.IRI()
			owlOntologyIRI := owlOntology.IRI()
			err = writer.write(graph, rdfTriple{Subj: selfIRI, Pred: rdfTypeIRI, Obj: owlOntologyIRI})
			if err != nil {
				return err
			}
			err = s.ForAll(func(index int, ts, tp IBNode, to Term) error {
				if s == ts {
					if tp.Is(rdfType) && to.TermKind() == TermKindIBNode && to.(IBNode).Is(owlOntology) {
						// Skip, already written above
					} else {
						triples, err := nodeTripleToRdfTriples(index, ts, tp, to, wc, triples[:0])
						if err != nil {
							return err
						}
						for _, triple := range triples {
							triple.Subj = selfIRI
							err := writer.write(graph, triple)
							if err != nil {
								return err
							}
						}
						return nil
					}
				}
				return nil
			})
			if err != nil {
				return err
			}

			for _, u := range graphImportURLs {
				importIRIStr := strings.TrimSuffix(u.String(), "#")
				importIRI, err := NewIRI(importIRIStr)
				if err != nil {
					return err
				}
				err = writer.write(graph, rdfTriple{Subj: selfIRI, Pred: owlImports.IRI(), Obj: importIRI})
				if err != nil {
					return err
				}
			}

			sortedNodes = removeElementGeneric(sortedNodes, pos)
			break
		}
	}

	// Handle other Nodes
	for _, s := range sortedNodes {
		inlineCol, err := canInlineAsCollection(s)
		if err != nil {
			return err
		}
		if inlineCol && wc.allowCollectionTerms {
			continue
		}
		inlineCol, err = canInlineAsBlankNode(s)
		if err != nil {
			return err
		}
		if inlineCol && wc.allowCollectionTerms {
			continue
		}
		err = s.ForAll(func(index int, ts, tp IBNode, to Term) error {
			if s == ts {
				triples, err := nodeTripleToRdfTriples(index, ts, tp, to, wc, triples[:0])
				if err != nil {
					return err
				}
				for _, triple := range triples {
					err := writer.write(graph, triple)
					if err != nil {
						return err
					}
				}
				return nil
			}
			return nil
		})
		if err != nil {
			return err
		}
	}

	return nil
}
