// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/vocabularies/lci"
	"github.com/semanticstep/sst-core/vocabularies/rdfs"
	"github.com/stretchr/testify/require"
	"github.com/tggo/goRDFlib/shacl"
)

const (
	dataBase      = "urn:uuid:92500000-0000-0000-0000-000000000001"
	shapeBase     = "urn:uuid:92500000-0000-0000-0000-000000000002"
	referenceBase = "urn:uuid:92500000-0000-0000-0000-000000000003"
)

func readGraph(t testing.TB, base, body string) sst.NamedGraph {
	t.Helper()
	prefixes := `
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix rdf: <http://www.w3.org/1999/02/22-rdf-syntax-ns#> .
@prefix rdfs: <http://www.w3.org/2000/01/rdf-schema#> .
@prefix xsd: <http://www.w3.org/2001/XMLSchema#> .
@prefix sh: <http://www.w3.org/ns/shacl#> .
@prefix data: <` + dataBase + `#> .
@prefix ref: <` + referenceBase + `#> .
@prefix : <` + base + `#> .
<` + base + `> a owl:Ontology .
`
	stage, err := sst.RdfRead(bufio.NewReader(strings.NewReader(prefixes+body)), sst.RdfFormatTurtle, sst.StrictHandler, sst.DefaultTriplexMode)
	require.NoError(t, err)
	t.Cleanup(stage.Close)
	graph := stage.NamedGraph(sst.IRI(base))
	if test, ok := t.(*testing.T); ok {
		checkConvertedGraph(test, graph, prefixes+body)
	}
	return graph
}

func checkResult(t *testing.T, result *SHACLResult, count int) {
	t.Helper()
	t.Cleanup(result.Report.Stage().Close)
	require.Equal(t, count == 0, result.Engine.Conforms)
	require.Len(t, result.Engine.Results, count)
	// Confirm that the returned NamedGraph is a usable RDF report, not just a Go struct.
	var output bytes.Buffer
	require.NoError(t, result.Report.RdfWrite(&output, sst.RdfFormatTurtle))
	serialized := output.String()
	t.Logf("Actual report (conforms=%v, results=%d):\n%s", result.Engine.Conforms, len(result.Engine.Results), serialized)
	reloaded, err := shacl.LoadTurtle(&output, "")
	require.NoError(t, err, "serialized report:\n%s", serialized)
	root := shacl.IRI(result.Report.IRI().String() + "#report")
	checkReportGraph(t, result.Engine, reloaded, root, result.Origins)
	require.Equal(t, []shacl.Term{shacl.Literal(resultBool(count == 0), shacl.XSD+"boolean", "")}, reloaded.Objects(root, shacl.IRI(shacl.SH+"conforms")))
	require.Len(t, reloaded.Objects(root, shacl.IRI(shacl.SH+"result")), count)
	for _, row := range result.Engine.Results {
		require.False(t, row.FocusNode.IsNone())
		require.False(t, row.SourceConstraintComponent.IsNone())
		require.Contains(t, result.Origins, row.FocusNode.TermKey())
	}
}

func resultBool(value bool) string {
	if value {
		return "true"
	}
	return "false"
}

func TestBasicConstraints(t *testing.T) {
	const shape = `
:Shape a sh:NodeShape .
:Shape sh:targetNode data:Root .
:Shape sh:property _:property .
_:property sh:path data:label .
_:property sh:minCount 1 .
_:property sh:maxCount 1 .
_:property sh:datatype xsd:string .
`
	for _, tt := range []struct {
		name, data, component string
		count                 int
	}{
		{"valid string", `:Root :label "Alice" .`, "", 0},
		{"missing value", `:Root a :Thing .`, "MinCountConstraintComponent", 1},
		{"wrong datatype", `:Root :label 42 .`, "DatatypeConstraintComponent", 1},
		{"language string is not xsd string", `:Root :label "Alice"@en .`, "DatatypeConstraintComponent", 1},
		{"too many values", `:Root :label "Alice" .
:Root :label "Bob" .`, "MaxCountConstraintComponent", 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			data := readGraph(t, dataBase, tt.data)
			shapes := readGraph(t, shapeBase, shape)
			result, err := ValidateSHACL(context.Background(), data, shapes)
			require.NoError(t, err)
			checkResult(t, result, tt.count)
			if tt.count != 0 {
				row := result.Engine.Results[0]
				require.Equal(t, shacl.IRI(dataBase+"#Root"), row.FocusNode)
				require.Same(t, data.GetIRINodeByFragment("Root"), result.Origins[row.FocusNode.TermKey()])
				require.Equal(t, shacl.IRI(dataBase+"#label"), row.ResultPath)
				require.Equal(t, shacl.IRI(shacl.SH+tt.component), row.SourceConstraintComponent)
			}
		})
	}
}

func TestSharedAndNestedBlankNodes(t *testing.T) {
	const dataTTL = `
:Root :child _:shared .
:Other :child _:shared .
_:shared :child _:inner .
_:inner :name "inner" .
`
	data := readGraph(t, dataBase, dataTTL)
	c := newConverter("data")
	require.NoError(t, c.addGraph(data))
	child := shacl.IRI(dataBase + "#child")
	shared := c.graph.Objects(shacl.IRI(dataBase+"#Root"), child)[0]
	require.True(t, shared.IsBlank())
	require.Equal(t, []shacl.Term{shared}, c.graph.Objects(shacl.IRI(dataBase+"#Other"), child))
	inner := c.graph.Objects(shared, child)[0]
	require.True(t, inner.IsBlank())
	require.Equal(t, []shacl.Term{shacl.Literal("inner", shacl.XSD+"string", "")}, c.graph.Objects(inner, shacl.IRI(dataBase+"#name")))
	shapes := readGraph(
		t, shapeBase, `
:Shape a sh:NodeShape .
:Shape sh:targetObjectsOf data:child .
:Shape sh:property _:property .
_:property sh:path data:name .
_:property sh:minCount 1 .
`,
	)
	result, err := ValidateSHACL(context.Background(), data, shapes)
	require.NoError(t, err)
	checkResult(t, result, 1) // Only shared lacks name; inner satisfies the shape.
	require.Equal(t, shared, result.Engine.Results[0].FocusNode)
	require.Same(t, c.origins[shared.TermKey()], result.Origins[shared.TermKey()])
}

func TestCollections(t *testing.T) {
	stage := sst.OpenStage(sst.DefaultTriplexMode)
	t.Cleanup(stage.Close)
	data := stage.CreateNamedGraph(sst.IRI(dataBase))
	root := data.CreateIRINode("Root", lci.Person)
	predicate := data.CreateIRINode("items")
	other := data.CreateIRINode("otherItems")
	one := data.CreateIRINode("One", lci.Person)
	two := data.CreateIRINode("Two", lci.Person)
	inner := data.CreateCollection(two, sst.String("nested"))
	list := data.CreateCollection(one, one, inner)
	root.AddStatement(predicate, list)
	root.AddStatement(other, list)
	root.AddStatement(rdfs.Label, sst.NewLiteralCollection(sst.IntegerOf(1), sst.IntegerOf(2)))
	checkConvertedGraph(
		t, data, `
@prefix : <`+dataBase+`#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix lci: <http://ontology.semanticstep.net/lci#> .
@prefix rdfs: <http://www.w3.org/2000/01/rdf-schema#> .
<`+dataBase+`> a owl:Ontology .
:Root a lci:Person .
:One a lci:Person .
:Two a lci:Person .
:Root :items _:list .
:Root :otherItems _:list .
_:list <http://www.w3.org/1999/02/22-rdf-syntax-ns#first> :One .
_:list <http://www.w3.org/1999/02/22-rdf-syntax-ns#rest> ( :One ( :Two "nested" ) ) .
:Root rdfs:label ( 1 2 ) .
`,
	)
	c := newConverter("data")
	require.NoError(t, c.addGraph(data))
	head := c.graph.Objects(shacl.IRI(dataBase+"#Root"), shacl.IRI(dataBase+"#items"))[0]
	require.Equal(t, []shacl.Term{head}, c.graph.Objects(shacl.IRI(dataBase+"#Root"), shacl.IRI(dataBase+"#otherItems")))
	members := c.graph.RDFList(head)
	require.Len(t, members, 3)
	require.Equal(t, shacl.IRI(dataBase+"#One"), members[0])
	require.Equal(t, members[0], members[1]) // Preserve duplicates and order.
	require.Equal(t, []shacl.Term{shacl.IRI(dataBase + "#Two"), shacl.Literal("nested", shacl.XSD+"string", "")}, c.graph.RDFList(members[2]))
	literals := c.graph.Objects(shacl.IRI(dataBase+"#Root"), shacl.IRI(shacl.RDFS+"label"))[0]
	require.Equal(t, []shacl.Term{shacl.Literal("1", shacl.XSD+"integer", ""), shacl.Literal("2", shacl.XSD+"integer", "")}, c.graph.RDFList(literals))
	shapes := readGraph(
		t, shapeBase, `
:Shape a sh:NodeShape .
:Shape sh:targetNode data:Root .
:Shape sh:property _:property .
_:property sh:path ( rdfs:label [ sh:zeroOrMorePath rdf:rest ] rdf:first ) .
_:property sh:datatype xsd:integer .
_:property sh:minCount 2 .
_:property sh:maxCount 2 .
`,
	)
	result, err := ValidateSHACL(context.Background(), data, shapes)
	require.NoError(t, err)
	checkResult(t, result, 0)
	// The same Collection members must be rejected under an incompatible datatype.
	wrongShapes := readGraph(
		t, shapeBase, `
:Shape a sh:NodeShape .
:Shape sh:targetNode data:Root .
:Shape sh:property _:property .
_:property sh:path ( rdfs:label [ sh:zeroOrMorePath rdf:rest ] rdf:first ) .
_:property sh:datatype xsd:string .
`,
	)
	bad, err := ValidateSHACL(context.Background(), data, wrongShapes)
	require.NoError(t, err)
	checkResult(t, bad, 2)
	for _, row := range bad.Engine.Results {
		require.Equal(t, shacl.IRI(shacl.SH+"DatatypeConstraintComponent"), row.SourceConstraintComponent)
	}
	// Nested TermCollections also participate in SHACL paths. The list has three
	// positions but only two distinct path values: One and the nested list head.
	nodeShapes := readGraph(
		t, shapeBase, `
:Shape a sh:NodeShape .
:Shape sh:targetNode data:Root .
:Shape sh:property _:property .
_:property sh:path ( data:items [ sh:zeroOrMorePath rdf:rest ] rdf:first ) .
_:property sh:minCount 2 .
_:property sh:maxCount 2 .
_:property sh:nodeKind sh:IRI .
`,
	)
	nodes, err := ValidateSHACL(context.Background(), data, nodeShapes)
	require.NoError(t, err)
	checkResult(t, nodes, 1)
	row := nodes.Engine.Results[0]
	require.Equal(t, shacl.IRI(shacl.SH+"NodeKindConstraintComponent"), row.SourceConstraintComponent)
	require.Same(t, inner, nodes.Origins[row.Value.TermKey()])
}

func TestEmptyCollection(t *testing.T) {
	data := readGraph(t, dataBase, `:Root :items () .`)
	c := newConverter("data")
	require.NoError(t, c.addGraph(data))
	require.Equal(t, []shacl.Term{shacl.IRI(shacl.RDFNil)}, c.graph.Objects(shacl.IRI(dataBase+"#Root"), shacl.IRI(dataBase+"#items")))
	shapes := readGraph(
		t, shapeBase, `
:Shape a sh:NodeShape .
:Shape sh:targetNode data:Root .
:Shape sh:property _:property .
_:property sh:path ( data:items [ sh:zeroOrMorePath rdf:rest ] rdf:first ) .
_:property sh:minCount 1 .
`,
	)
	result, err := ValidateSHACL(context.Background(), data, shapes)
	require.NoError(t, err)
	checkResult(t, result, 1)
	require.Equal(t, shacl.IRI(shacl.SH+"MinCountConstraintComponent"), result.Engine.Results[0].SourceConstraintComponent)
}

func TestTargetsAndLogicalList(t *testing.T) {
	data := readGraph(
		t, dataBase, `
:Sub rdfs:subClassOf :Base .
:Root a :Sub .
:Root :label "Alice"@en .
`,
	)
	shapes := readGraph(
		t, shapeBase, `
:Shape a sh:NodeShape .
:Shape sh:targetClass data:Base .
:Shape sh:property _:property .
_:property sh:path data:label .
_:property sh:or ( [ sh:datatype xsd:string ] [ sh:datatype rdf:langString ] ) .
`,
	)
	result, err := ValidateSHACL(context.Background(), data, shapes)
	require.NoError(t, err)
	checkResult(t, result, 0)
	badData := readGraph(
		t, dataBase, `
:Sub rdfs:subClassOf :Base .
:Root a :Sub .
:Root :label 42 .
`,
	)
	bad, err := ValidateSHACL(context.Background(), badData, shapes)
	require.NoError(t, err)
	checkResult(t, bad, 1)
	require.Equal(t, shacl.IRI(shacl.SH+"OrConstraintComponent"), bad.Engine.Results[0].SourceConstraintComponent)
}

func TestSHACLMalformedNumericParameters(t *testing.T) {
	data := readGraph(t, dataBase, `:Root a :Thing .`)
	for _, parameter := range []string{"minCount", "maxCount", "minLength", "maxLength", "qualifiedMinCount", "qualifiedMaxCount"} {
		for _, value := range []string{`"not an integer"`, `"1"`, `-1`, `1, 2`} {
			t.Run(parameter+"/"+value, func(t *testing.T) {
				shapes := readGraph(t, shapeBase, `
:Shape a sh:NodeShape .
:Shape sh:targetNode data:Root .
:Shape sh:property _:property .
_:property sh:path data:label .
_:property sh:`+parameter+` `+value+` .`)
				result, err := ValidateSHACL(context.Background(), data, shapes)
				require.ErrorIs(t, err, ErrInvalidSHACLShape)
				require.Nil(t, result)
			})
		}
	}
}

func TestSHACLNumericParameterOverflow(t *testing.T) {
	// SST's Turtle reader already rejects this integer; check the engine boundary directly.
	graph := shacl.NewGraph()
	graph.Add(shacl.BlankNode("property"), shacl.IRI(shacl.SH+"minCount"), shacl.Literal("999999999999999999999999999999", shacl.XSD+"integer", ""))
	require.ErrorIs(t, checkSHACLNumericParameters(graph), ErrInvalidSHACLShape)
}

func TestSHACLCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result, err := ValidateSHACL(ctx, nil, nil)
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, result)
}

func TestSHACLInvalidInput(t *testing.T) {
	shapes := readGraph(t, shapeBase, `:Shape a sh:NodeShape .`)
	result, err := ValidateSHACL(context.Background(), nil, shapes)
	require.ErrorContains(t, err, "invalid input NamedGraph")
	require.Nil(t, result)
}

func TestSelectedReferenceGraph(t *testing.T) {
	data := readGraph(t, dataBase, `:Root :child ref:Child .`)
	reference := readGraph(t, referenceBase, `:Child a :Special .
:Special rdfs:subClassOf :Allowed .`)
	shapes := readGraph(
		t, shapeBase, `
:Shape a sh:NodeShape .
:Shape sh:targetNode data:Root .
:Shape sh:property _:property .
_:property sh:path data:child .
_:property sh:class ref:Allowed .
`,
	)
	without, err := ValidateSHACL(context.Background(), data, shapes)
	require.NoError(t, err)
	checkResult(t, without, 1)
	require.Equal(t, shacl.IRI(shacl.SH+"ClassConstraintComponent"), without.Engine.Results[0].SourceConstraintComponent)
	with, err := ValidateSHACL(context.Background(), data, shapes, reference)
	require.NoError(t, err)
	checkResult(t, with, 0)
	// Input graphs remain valid and unchanged; only the report owns a new Stage.
	require.NotSame(t, data.Stage(), with.Report.Stage())
	require.Equal(t, 1, len(data.Stage().NamedGraphs()))
}

func TestBlankNodeScopes(t *testing.T) {
	data := readGraph(t, dataBase, `:Root :child _:same .
_:same :name "data" .`)
	reference := readGraph(t, referenceBase, `:Other :child _:same .
_:same :name "reference" .`)
	c := newConverter("data")
	require.NoError(t, c.addGraph(data))
	require.NoError(t, c.addGraph(reference))
	expected, err := shacl.LoadTurtle(strings.NewReader(
		`
@prefix data: <`+dataBase+`#> .
@prefix ref: <`+referenceBase+`#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
<`+dataBase+`> a owl:Ontology .
<`+referenceBase+`> a owl:Ontology .
data:Root data:child _:dataChild .
_:dataChild data:name "data" .
ref:Other ref:child _:referenceChild .
_:referenceChild ref:name "reference" .
`,
	), "")
	require.NoError(t, err)
	checkIsomorphic(t, expected, c.graph)
	first := c.graph.Objects(shacl.IRI(dataBase+"#Root"), shacl.IRI(dataBase+"#child"))[0]
	second := c.graph.Objects(shacl.IRI(referenceBase+"#Other"), shacl.IRI(referenceBase+"#child"))[0]
	require.NotEqual(t, first, second)
}

func BenchmarkAdapter(b *testing.B) {
	for _, size := range []int{100, 1000, 10000} {
		b.Run(fmt.Sprintf("nodes-%d", size), func(b *testing.B) {
			stage := sst.OpenStage(sst.DefaultTriplexMode)
			b.Cleanup(stage.Close)
			data := stage.CreateNamedGraph(sst.IRI(dataBase))
			for i := 0; i < size; i++ {
				node := data.CreateIRINode(fmt.Sprintf("Person%d", i), lci.Person)
				node.AddStatement(rdfs.Label, sst.String("Alice"))
			}
			shapes := readGraph(
				b, shapeBase, `
:Shape a sh:NodeShape .
:Shape sh:targetClass <http://ontology.semanticstep.net/lci#Person> .
:Shape sh:property _:property .
_:property sh:path rdfs:label .
_:property sh:minCount 1 .
_:property sh:datatype xsd:string .
`,
			)
			b.Run("convert", func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					require.NoError(b, newConverter("data").addGraph(data))
				}
			})
			b.Run("validate-and-report", func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					result, err := ValidateSHACL(context.Background(), data, shapes)
					require.NoError(b, err)
					require.True(b, result.Engine.Conforms)
					result.Report.Stage().Close()
				}
			})
		})
	}
}
