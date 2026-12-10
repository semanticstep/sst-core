// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/vocabularies/rdf"
	"github.com/stretchr/testify/require"
	"github.com/tggo/goRDFlib/shacl"
)

// Audit the compiled business Shapes; optionally compare the original ontology.
func TestAuditSHACLP0Dictionary(t *testing.T) {
	var business *shacl.Graph
	for _, graph := range sst.StaticDictionary().NamedGraphs() {
		if graph.IsReferenced() || graph.IRI().String() == "http://www.w3.org/ns/shacl" {
			continue
		}
		c := newConverter("dictionary")
		require.NoError(t, c.addGraph(graph))
		found := false
		for _, triple := range c.graph.All(nil, nil, nil) {
			if strings.HasPrefix(triple.Predicate.Value(), shacl.SH) || triple.Object == shacl.IRI(shacl.SH+"NodeShape") || triple.Object == shacl.IRI(shacl.SH+"PropertyShape") {
				t.Logf("Dictionary: %s %s %s .", triple.Subject, triple.Predicate, triple.Object)
				found = true
			}
		}
		if found {
			require.Nil(t, business, "review additional business Shape graph")
			require.Equal(t, "http://ontology.semanticstep.net/rep", graph.IRI().String())
			business = c.graph
		}
	}
	require.NotNil(t, business)
	if path := os.Getenv("SST_SHACL_REP_SOURCE"); path != "" {
		content, err := os.ReadFile(path)
		require.NoError(t, err)
		source, err := shacl.LoadTurtle(strings.NewReader(string(content)), "http://ontology.semanticstep.net/rep")
		require.NoError(t, err)
		root := shacl.IRI("http://ontology.semanticstep.net/rep#CartesianPoint")
		checkIsomorphic(t, auditShapeTree(source, root), auditShapeTree(business, root))
		t.Log("Source and compiled CartesianPoint Shape trees are RDF-isomorphic.")
	}
}

func auditShapeTree(graph *shacl.Graph, root shacl.Term) *shacl.Graph {
	result := shacl.NewGraph()
	queue := []shacl.Term{root}
	seen := map[string]bool{}
	for len(queue) > 0 {
		node := queue[0]
		queue = queue[1:]
		if seen[node.TermKey()] {
			continue
		}
		seen[node.TermKey()] = true
		for _, triple := range graph.All(&node, nil, nil) {
			if node == root && !strings.HasPrefix(triple.Predicate.Value(), shacl.SH) && !(triple.Predicate == shacl.IRI(shacl.RDFType) && triple.Object == shacl.IRI(shacl.SH+"NodeShape")) {
				continue
			}
			result.Add(triple.Subject, triple.Predicate, triple.Object)
			if triple.Object.IsBlank() {
				queue = append(queue, triple.Object)
			}
		}
	}
	return result
}

// TestAuditSHACLP0Fidelity preserves the formerly lossy Decimal fixtures exactly.
func TestAuditSHACLP0Fidelity(t *testing.T) {
	content, err := os.ReadFile("testdata/w3c/adapter-limitations.json")
	require.NoError(t, err)
	var limitations map[string]struct{ Category string }
	require.NoError(t, json.Unmarshal(content, &limitations))
	for _, name := range []string{
		"core/node/maxExclusive-001.ttl",
		"core/node/maxInclusive-001.ttl",
		"core/node/minExclusive-001.ttl",
		"core/property/lessThan-001.ttl",
		"core/property/lessThanOrEquals-001.ttl",
		"core/property/not-001.ttl",
	} {
		t.Run(name, func(t *testing.T) {
			require.NotContains(t, limitations, name)
			data, _, _ := w3cAction(t, loadW3C(t, name))
			data = w3cWithoutHarness(data)
			var declarations strings.Builder
			bases := map[string]bool{}
			for _, triple := range data.graph.All(nil, nil, nil) {
				if triple.Subject.IsIRI() {
					base, fragment := sst.IRI(triple.Subject.Value()).Split()
					require.NotEmpty(t, fragment)
					bases[base] = true
				}
			}
			for base := range bases {
				fmt.Fprintf(&declarations, "<%s> a <%sOntology> .\n", base, shacl.OWL)
			}
			stage, err := sst.RdfRead(bufio.NewReader(strings.NewReader(declarations.String()+data.ttl)), sst.RdfFormatTurtle, sst.StrictHandler, sst.DefaultTriplexMode)
			require.NoError(t, err)
			defer stage.Close()
			converted := newConverter("audit")
			for _, graph := range stage.NamedGraphs() {
				if !graph.IsReferenced() {
					require.NoError(t, converted.addGraph(graph))
					data.graph.Add(shacl.IRI(graph.IRI().String()), shacl.IRI(shacl.RDFType), shacl.IRI(shacl.OWL+"Ontology"))
				}
			}
			require.True(t, graphsIsomorphic(data.graph, converted.graph), "Decimal datatype, lexical form, and graph structure must survive conversion")
		})
	}
}

// Measure each existing adapter phase separately, with the Stage built outside timing.
func BenchmarkSHACLP0Phases(b *testing.B) {
	for _, size := range []int{100, 1000, 10000} {
		b.Run(fmt.Sprintf("nodes-%d", size), func(b *testing.B) {
			stage, data, shapes := auditPhaseInputs(b, size)
			defer stage.Close()
			dc, sc := newConverter("data"), newConverter("shapes")
			require.NoError(b, dc.addGraph(data))
			require.NoError(b, sc.addGraph(shapes))
			engine, err := shacl.ValidateContext(context.Background(), dc.graph, sc.graph)
			require.NoError(b, err)
			require.Len(b, engine.Results, size)
			phases := map[string]func(){
				"convert-data": func() { require.NoError(b, newConverter("data").addGraph(data)) },
				"evaluate": func() {
					_, err := shacl.ValidateContext(context.Background(), dc.graph, sc.graph)
					require.NoError(b, err)
				},
				"report": func() { graph, err := reportGraph(engine, sc.graph); require.NoError(b, err); graph.Stage().Close() },
				"end-to-end": func() {
					result, err := ValidateSHACL(context.Background(), data, shapes)
					require.NoError(b, err)
					result.Report.Stage().Close()
				},
			}
			for name, run := range phases {
				b.Run(name, func(b *testing.B) {
					b.ReportAllocs()
					for i := 0; i < b.N; i++ {
						run()
					}
				})
			}
		})
	}
}

func auditPhaseInputs(t testing.TB, size int) (sst.Stage, sst.NamedGraph, sst.NamedGraph) {
	t.Helper()
	stage := sst.OpenStage(sst.DefaultTriplexMode)
	data := stage.CreateNamedGraph(sst.IRI(dataBase))
	person := data.CreateIRINode("Person")
	for i := 0; i < size; i++ {
		node := data.CreateIRINode(fmt.Sprintf("Person%d", i))
		node.AddStatement(rdf.Type, person)
	}
	shapes := readGraph(
		t, shapeBase, `
:Shape a sh:NodeShape .
:Shape sh:targetClass <`+dataBase+`#Person> .
:Shape sh:property :LabelShape .
:LabelShape sh:path <`+dataBase+`#label> .
:LabelShape sh:minCount 1 .
`,
	)
	return stage, data, shapes
}
