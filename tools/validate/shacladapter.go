// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/semanticstep/sst-core/sst"
	_ "github.com/semanticstep/sst-core/vocabularies/dict"
	"github.com/google/uuid"
	"github.com/tggo/goRDFlib/shacl"
)

// SHACLResult owns Report.Stage(); the caller must close it. Origins maps engine Terms
// back to the input SST Terms, including shared Blank Nodes and Collection heads.
type SHACLResult struct {
	Report  sst.NamedGraph
	Engine  shacl.ValidationReport
	Origins map[string]sst.Term
}

// ValidateSHACL checks one data NamedGraph and explicitly selected reference NamedGraphs.
// References are unioned into the data graph. Shapes remain a separate graph.
// Invalid numeric Shape parameters and engine errors return no report.
func ValidateSHACL(ctx context.Context, data, shapes sst.NamedGraph, references ...sst.NamedGraph) (*SHACLResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dc := newConverter("data")
	sc := newConverter("shapes")
	for _, graph := range append([]sst.NamedGraph{data}, references...) {
		if err := dc.addGraph(graph); err != nil {
			return nil, err
		}
	}
	if err := sc.addGraph(shapes); err != nil {
		return nil, err
	}
	if err := checkSHACLNumericParameters(sc.graph); err != nil {
		return nil, err
	}
	var engineError error
	engine, err := shacl.ValidateContext(ctx, dc.graph, sc.graph, shacl.WithErrorHandler(func(err error) {
		engineError = errors.Join(engineError, err)
	}))
	if err = errors.Join(err, engineError); err != nil {
		return nil, err
	}
	report, err := reportGraph(engine, sc.graph)
	if err != nil {
		return nil, err
	}
	for key, source := range sc.origins {
		if _, exists := dc.origins[key]; !exists {
			dc.origins[key] = source
		}
	}
	return &SHACLResult{Report: report, Engine: engine, Origins: dc.origins}, nil
}

// ErrInvalidSHACLShape identifies malformed supported Shape syntax. The adapter
// checks numeric parameters; the native entry point checks its supported subset.
var ErrInvalidSHACLShape = errors.New("invalid SHACL Shape")

// The engine converts malformed integers to zero. Reject them before evaluation.
// This checks numeric parameters only; it is not a complete Shapes syntax validator.
func checkSHACLNumericParameters(graph *shacl.Graph) error {
	for _, name := range []string{"minCount", "maxCount", "minLength", "maxLength", "qualifiedMinCount", "qualifiedMaxCount"} {
		predicate := shacl.IRI(shacl.SH + name)
		seen := make(map[string]bool)
		for _, triple := range graph.All(nil, &predicate, nil) {
			value := triple.Object
			n, err := strconv.Atoi(value.Value())
			if seen[triple.Subject.TermKey()] || !value.IsLiteral() || value.Datatype() != shacl.XSD+"integer" || err != nil || n < 0 {
				return fmt.Errorf("%w: %s sh:%s requires exactly one non-negative xsd:integer within the supported int range (got %s)", ErrInvalidSHACLShape, triple.Subject, name, value)
			}
			seen[triple.Subject.TermKey()] = true
		}
	}
	return nil
}

type converter struct {
	graph        *shacl.Graph
	prefix       string
	expanded     map[string]bool
	origins      map[string]sst.Term
	literalLists int
}

func newConverter(prefix string) *converter {
	return &converter{graph: shacl.NewGraph(), prefix: prefix, expanded: map[string]bool{}, origins: map[string]sst.Term{}}
}

func (c *converter) addGraph(graph sst.NamedGraph) error {
	if graph == nil || !graph.IsValid() {
		return fmt.Errorf("invalid input NamedGraph")
	}
	if graph.IsReferenced() {
		return fmt.Errorf("NamedGraph %s is not loaded", graph.IRI())
	}
	// SST stores the NamedGraph's Ontology type implicitly, outside its Triplexes.
	root, err := c.term(graph.GetIRINodeByFragment(""))
	if err != nil {
		return err
	}
	c.graph.Add(root, shacl.IRI(shacl.RDFType), shacl.IRI(shacl.OWL+"Ontology"))
	return graph.ForAllIBNodes(func(node sst.IBNode) error {
		return node.ForAll(func(_ int, s, p sst.IBNode, o sst.Term) error {
			if s != node {
				return nil
			}
			if _, collection := node.AsCollection(); collection && (p.IRI().String() == shacl.RDFFirst || p.IRI().String() == shacl.RDFRest) {
				return nil // Expand SST's compact Collection once, using actual RDF list cells.
			}
			subject, err := c.term(s)
			if err != nil {
				return err
			}
			object, err := c.term(o)
			if err != nil {
				return err
			}
			c.graph.Add(subject, shacl.IRI(p.IRI().String()), object)
			return nil
		})
	})
}

func (c *converter) term(source sst.Term) (shacl.Term, error) {
	switch source.TermKind() {
	case sst.TermKindIBNode, sst.TermKindTermCollection:
		node := source.(sst.IBNode)
		var term shacl.Term
		if node.IsBlankNode() {
			term = shacl.BlankNode(c.prefix + "_" + node.OwningGraph().ID().String() + "_" + node.ID().String())
		} else {
			term = shacl.IRI(node.IRI().String())
		}
		c.origins[term.TermKey()] = source
		if collection, ok := node.AsCollection(); ok && !c.expanded[term.TermKey()] {
			c.expanded[term.TermKey()] = true
			return c.list(term, collection.Members())
		}
		return term, nil
	case sst.TermKindLiteralCollection:
		collection := source.(sst.LiteralCollection)
		members := make([]sst.Term, collection.MemberCount())
		for i := range members {
			members[i] = collection.Member(i)
		}
		c.literalLists++
		head := shacl.BlankNode(fmt.Sprintf("%s_literals_%d", c.prefix, c.literalLists))
		c.origins[head.TermKey()] = source
		return c.list(head, members)
	case sst.TermKindLiteral:
		literal := source.(sst.Literal)
		var value, language string
		switch v := literal.(type) {
		case sst.String:
			value = string(v)
		case sst.Decimal:
			value = string(v)
		case sst.LangString:
			value, language = v.Val, v.LangTag
		case sst.TypedString:
			value = v.Val
		case sst.Double:
			value = floatLexical(float64(v), 64)
		case sst.Float:
			value = floatLexical(float64(v), 32)
		case sst.Boolean:
			value = strconv.FormatBool(bool(v))
		case sst.Integer, sst.Byte, sst.Short, sst.Int, sst.Long, sst.UnsignedByte, sst.UnsignedShort, sst.UnsignedInt, sst.UnsignedLong:
			value = fmt.Sprint(v)
		default:
			return shacl.Term{}, fmt.Errorf("unsupported SST Literal %T", literal)
		}
		term := shacl.Literal(value, literal.DataType().IRI().String(), language)
		c.origins[term.TermKey()] = source
		return term, nil
	default:
		return shacl.Term{}, fmt.Errorf("unsupported SST Term kind %v", source.TermKind())
	}
}

func floatLexical(value float64, bits int) string {
	return strings.ReplaceAll(strconv.FormatFloat(value, 'g', -1, bits), "Inf", "INF")
}

func (c *converter) list(head shacl.Term, members []sst.Term) (shacl.Term, error) {
	if len(members) == 0 {
		return shacl.IRI(shacl.RDFNil), nil
	}
	cell := head
	for i, member := range members {
		value, err := c.term(member)
		if err != nil {
			return shacl.Term{}, err
		}
		next := shacl.IRI(shacl.RDFNil)
		if i+1 < len(members) {
			next = shacl.BlankNode(fmt.Sprintf("%s_cell_%d", head.Value(), i+1))
		}
		c.graph.Add(cell, shacl.IRI(shacl.RDFFirst), value)
		c.graph.Add(cell, shacl.IRI(shacl.RDFRest), next)
		cell = next
	}
	return head, nil
}

// reportGraph renders the engine report as RDF and imports it into a fresh Stage.
// Blank Node property paths also need their shape-graph triples in the report.
func reportGraph(report shacl.ValidationReport, shapes *shacl.Graph) (sst.NamedGraph, error) {
	base := "urn:uuid:" + uuid.NewString()
	root := "<" + base + "#report>"
	var ttl strings.Builder
	fmt.Fprintf(&ttl, "<%s> a <http://www.w3.org/2002/07/owl#Ontology> .\n", base)
	write := func(s, p string, o shacl.Term) {
		if !o.IsNone() {
			fmt.Fprintf(&ttl, "%s <%s> %s .\n", s, shacl.SH+p, rdfTerm(o))
		}
	}
	fmt.Fprintf(&ttl, "%s a <%sValidationReport> .\n", root, shacl.SH)
	write(root, "conforms", shacl.Literal(strconv.FormatBool(report.Conforms), shacl.XSD+"boolean", ""))
	var resultCount int
	var addResult func(shacl.ValidationResult) shacl.Term
	addResult = func(result shacl.ValidationResult) shacl.Term {
		resultCount++
		node := shacl.BlankNode(fmt.Sprintf("report_result_%d", resultCount))
		s := rdfTerm(node)
		fmt.Fprintf(&ttl, "%s a <%sValidationResult> .\n", s, shacl.SH)
		write(s, "focusNode", result.FocusNode)
		write(s, "resultPath", result.ResultPath)
		write(s, "value", result.Value)
		write(s, "sourceShape", result.SourceShape)
		write(s, "sourceConstraintComponent", result.SourceConstraintComponent)
		write(s, "sourceConstraint", result.SourceConstraint)
		write(s, "resultSeverity", result.ResultSeverity)
		for _, message := range result.ResultMessages {
			write(s, "resultMessage", message)
		}
		for _, detail := range result.Details {
			write(s, "detail", addResult(detail))
		}
		return node
	}
	for _, result := range report.Results {
		write(root, "result", addResult(result))
	}
	// Copy Blank Node path definitions without merging unrelated Shapes into the report.
	seen := map[string]bool{}
	var copyPath func(shacl.Term)
	copyPath = func(node shacl.Term) {
		if !node.IsBlank() || seen[node.TermKey()] {
			return
		}
		seen[node.TermKey()] = true
		for _, triple := range shapes.All(&node, nil, nil) {
			fmt.Fprintf(&ttl, "%s %s %s .\n", rdfTerm(triple.Subject), rdfTerm(triple.Predicate), rdfTerm(triple.Object))
			copyPath(triple.Object)
		}
	}
	var copyResultPaths func(shacl.ValidationResult)
	copyResultPaths = func(result shacl.ValidationResult) {
		copyPath(result.ResultPath)
		for _, detail := range result.Details {
			copyResultPaths(detail)
		}
	}
	for _, result := range report.Results {
		copyResultPaths(result)
	}
	stage, err := sst.RdfRead(bufio.NewReader(strings.NewReader(ttl.String())), sst.RdfFormatTurtle, sst.StrictHandler, sst.DefaultTriplexMode)
	if err != nil {
		if stage != nil {
			stage.Close()
		}
		return nil, err
	}
	return stage.NamedGraph(sst.IRI(base)), nil
}

func rdfTerm(term shacl.Term) string {
	if !term.IsLiteral() {
		return term.String()
	}
	quoted, _ := json.Marshal(term.Value())
	if term.Language() != "" {
		return string(quoted) + "@" + term.Language()
	}
	return string(quoted) + "^^<" + term.Datatype() + ">"
}
