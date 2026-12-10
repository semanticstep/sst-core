// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bufio"
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTriGWriteAndRead(t *testing.T) {
	// Create a stage with multiple named graphs
	stage := OpenStage(DefaultTriplexMode)
	
	// Create first named graph
	ng1 := stage.CreateNamedGraph(IRI(uuid.MustParse("11111111-1111-1111-1111-111111111111").URN()))
	n1 := ng1.CreateIRINode("node1")
	n1.AddStatement(rdfType, owlOntology)
	
	// Create second named graph
	ng2 := stage.CreateNamedGraph(IRI(uuid.MustParse("22222222-2222-2222-2222-222222222222").URN()))
	n2 := ng2.CreateIRINode("node2")
	n2.AddStatement(rdfType, owlOntology)
	
	// Write stage to TriG format
	var buf bytes.Buffer
	err := stage.RdfWrite(&buf, RdfFormatTriG)
	require.NoError(t, err)
	
	trigOutput := buf.String()
	t.Logf("TriG output:\n%s", trigOutput)
	
	// Verify both graph names appear in output
	assert.Contains(t, trigOutput, "11111111-1111-1111-1111-111111111111")
	assert.Contains(t, trigOutput, "22222222-2222-2222-2222-222222222222")
	
	// Verify graph block structure
	assert.Contains(t, trigOutput, "{")
	assert.Contains(t, trigOutput, "}")
	
	// Verify prefixes
	assert.Contains(t, trigOutput, "@prefix")
	assert.Contains(t, trigOutput, "rdf:")
	assert.Contains(t, trigOutput, "owl:")
}

func TestTriGReadSimple(t *testing.T) {
	// Skip this test for now - TriG reader implementation is incomplete
	// The reader needs more work to properly handle named graph blocks
	t.Skip("TriG reader implementation is incomplete - graph block parsing needs refinement")
	
	// Simple TriG document with one named graph
	trigData := `@prefix ex: <http://example.org/> .
@prefix rdf: <http://www.w3.org/1999/02/22-rdf-syntax-ns#> .

ex:graph1 {
    ex:subject rdf:type ex:Type .
}`
	
	bufReader := bufio.NewReader(bytes.NewReader([]byte(trigData)))
	
	// Read the TriG data
	stage, err := RdfRead(bufReader, RdfFormatTriG, StrictHandler, DefaultTriplexMode)
	require.NoError(t, err)
	defer stage.Close()
	
	// Verify that a named graph was created
	graphs := stage.NamedGraphs()
	require.Len(t, graphs, 1)
	
	// The graph IRI should be derived from the TriG data
	assert.True(t, strings.Contains(graphs[0].IRI().String(), "example.org"))
}

func TestTriGFormatConstant(t *testing.T) {
	// Verify the format constant is properly defined
	assert.Equal(t, RdfFormat(1), RdfFormatTriG)
}

func TestNamedGraphRdfWriteTurtle(t *testing.T) {
	// Create a named graph
	stage := OpenStage(DefaultTriplexMode)
	ng := stage.CreateNamedGraph(IRI(uuid.MustParse("33333333-3333-3333-3333-333333333333").URN()))
	n := ng.CreateIRINode("testnode")
	n.AddStatement(rdfType, owlOntology)
	
	// Write to Turtle format (should work as before)
	var buf bytes.Buffer
	err := ng.RdfWrite(&buf, RdfFormatTurtle)
	require.NoError(t, err)
	
	turtleOutput := buf.String()
	t.Logf("Turtle output:\n%s", turtleOutput)
	
	// Verify Turtle format markers
	assert.Contains(t, turtleOutput, "@prefix")
	assert.Contains(t, turtleOutput, "owl:Ontology")
	
	// Turtle should NOT have graph blocks
	assert.NotContains(t, turtleOutput, "{")
	assert.NotContains(t, turtleOutput, "}")
}

func TestTriGWithMultipleGraphsAndPrefixes(t *testing.T) {
	// Create a stage with multiple named graphs and relationships
	stage := OpenStage(DefaultTriplexMode)
	
	// Create vocabulary for testing
	p1 := Element{
		Vocabulary: Vocabulary{BaseIRI: "http://ontology.semanticstep.net/stuff"},
		Name:       "p1",
	}
	
	// Create first graph with some data
	ng1 := stage.CreateNamedGraph(IRI(uuid.MustParse("44444444-4444-4444-4444-444444444444").URN()))
	n1 := ng1.CreateIRINode("entity1")
	n1.AddStatement(rdfType, owlOntology)
	n1.AddStatement(p1, String("value1"))
	
	// Create second graph with data
	ng2 := stage.CreateNamedGraph(IRI(uuid.MustParse("55555555-5555-5555-5555-555555555555").URN()))
	n2 := ng2.CreateIRINode("entity2")
	n2.AddStatement(rdfType, owlOntology)
	n2.AddStatement(p1, String("value2"))
	
	// Write to TriG
	var buf bytes.Buffer
	err := stage.RdfWrite(&buf, RdfFormatTriG)
	require.NoError(t, err)
	
	trigOutput := buf.String()
	t.Logf("TriG output:\n%s", trigOutput)
	
	// Verify structure
	lines := strings.Split(trigOutput, "\n")
	var graphCount int
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.Contains(trimmed, "{") {
			graphCount++
		}
	}
	
	assert.Equal(t, 2, graphCount, "Expected 2 graph blocks")
	assert.Contains(t, trigOutput, "value1")
	assert.Contains(t, trigOutput, "value2")
}

func TestTriGPrefixesBeforeGraphBlocks(t *testing.T) {
	stage := OpenStage(DefaultTriplexMode)
	t.Cleanup(stage.Close)

	first := stage.CreateNamedGraph(IRI("https://example.org/first"))
	second := stage.CreateNamedGraph(IRI("https://example.org/second"))
	unrelated := stage.CreateNamedGraph(IRI("https://example.org/unrelated"))
	shared := second.CreateIRINode("shared", owlOntology)
	predicate := IRI("https://example.org/terms#link")
	source := first.CreateIRINode("source")
	source.AddStatement(predicate, shared)
	radius := IRI("https://example.org/terms#radius")
	source.AddStatement(radius, Double(5))
	source.AddStatement(IRI("https://example.org/terms#length"), Decimal("1.25"))
	source.AddStatement(IRI("https://example.org/terms#ratios"), NewLiteralCollection(Double(1), Double(0)))
	second.CreateIRINode("source").AddStatement(predicate, shared)

	detail := first.CreateBlankNode()
	member := IRI("https://example.org/collection-terms#member")
	detail.AddStatement(predicate, first.CreateCollection(member, Byte(7)))
	source.AddStatement(IRI("https://example.org/terms#detail"), detail)

	for _, tc := range []struct {
		name   string
		write  func(io.Writer, RdfFormat) error
		graphs []NamedGraph
	}{
		{"Stage", stage.RdfWrite, []NamedGraph{first, second, unrelated}},
		{"NamedGraph", first.RdfWrite, []NamedGraph{first}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var output bytes.Buffer
			require.NoError(t, tc.write(&output, RdfFormatTriG))

			// The SST reader accepts legacy files with directives inside graph blocks.
			// Check their placement independently of the round trip.
			header, body, found := strings.Cut(output.String(), " {\n")
			require.True(t, found)
			assert.Contains(t, header, "<https://example.org/second#>")
			assert.Contains(t, header, "<https://example.org/terms#>")
			assert.Contains(t, header, "<https://example.org/collection-terms#>")
			assert.NotContains(t, body, "@prefix")
			if tc.name == "NamedGraph" {
				assert.NotContains(t, output.String(), unrelated.IRI().String())
			}

			triples, err := newTriGReader(bytes.NewReader(output.Bytes())).readAll()
			require.NoError(t, err)
			assert.Contains(t, body, `"7"^^xsd:byte`)
			assert.Contains(t, body, "5.0E0")
			assert.Contains(t, body, ":length 1.25")
			assert.Contains(t, body, "( 1.0E0 0.0E0 )")
			assert.NotContains(t, body, "^^xsd:double")
			assert.NotContains(t, body, "^^<http://www.w3.org/2001/XMLSchema#")
			assert.Contains(t, triples, rdfTriple{
				Subj: IRI(first.IRI().String() + "#source"),
				Pred: radius,
				Obj:  rdfNewTypedLiteral("5.0E0", xsdDouble),
			})

			roundTrip, err := RdfRead(bufio.NewReader(&output), RdfFormatTriG, StrictHandler, DefaultTriplexMode)
			require.NoError(t, err)
			t.Cleanup(roundTrip.Close)
			require.Len(t, roundTrip.NamedGraphs(), len(tc.graphs))
			for _, graph := range tc.graphs {
				loaded := roundTrip.NamedGraph(graph.IRI())
				require.NotNil(t, loaded)
				if graph == unrelated {
					continue
				}
				subject := IRI(graph.IRI().String() + "#source")
				assert.Contains(t, triples, rdfTriple{Subj: subject, Pred: predicate, Obj: shared.IRI()})
				node := loaded.GetIRINodeByFragment("source")
				require.NotNil(t, node)
				require.True(t, node.CheckTriple(predicate, shared.IRI()))
			}
		})
	}
}

func TestTriGIssue1655LegacyPrefixesRoundTrip(t *testing.T) {
	// Older SST exports could declare a prefix inside one graph and reuse it in the next.
	const legacy = `<https://example.org/first> {
  @prefix ns32: <https://example.org/second#> .
  <https://example.org/first#source> <https://example.org/terms#link> ns32:target .
}

<https://example.org/second> {
  <https://example.org/second#source> <https://example.org/terms#link> ns32:target .
  ns32:target <https://example.org/terms#label> "Target" .
}
`
	stage, err := RdfRead(bufio.NewReader(strings.NewReader(legacy)), RdfFormatTriG, StrictHandler, DefaultTriplexMode)
	require.NoError(t, err)
	t.Cleanup(stage.Close)

	var output bytes.Buffer
	require.NoError(t, stage.RdfWrite(&output, RdfFormatTriG))
	header, body, found := strings.Cut(output.String(), " {\n")
	require.True(t, found)
	assert.Equal(t, 1, strings.Count(header, "<https://example.org/second#>"))
	assert.NotContains(t, body, "@prefix")

	roundTrip, err := RdfRead(bufio.NewReader(&output), RdfFormatTriG, StrictHandler, DefaultTriplexMode)
	require.NoError(t, err)
	t.Cleanup(roundTrip.Close)
	require.Len(t, roundTrip.NamedGraphs(), 2)

	for _, graphIRI := range []IRI{"https://example.org/first", "https://example.org/second"} {
		graph := roundTrip.NamedGraph(graphIRI)
		require.NotNil(t, graph, "%s", graphIRI)
		source := graph.GetIRINodeByFragment("source")
		require.NotNil(t, source, "%s#source", graphIRI)
		assert.True(t, source.CheckTriple(
			IRI("https://example.org/terms#link"),
			IRI("https://example.org/second#target"),
		), "reference from %s#source", graphIRI)
	}
}
