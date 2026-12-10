// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/stretchr/testify/require"
	"github.com/tggo/goRDFlib/shacl"
)

const w3cBase = "https://example.org/w3c/"

type w3cGraph struct {
	graph *shacl.Graph
	ttl   string
	base  string
}

func loadW3C(t *testing.T, name string) w3cGraph {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("testdata", "w3c", filepath.FromSlash(name)))
	require.NoError(t, err)
	base := w3cBase + name
	graph, err := shacl.LoadTurtle(strings.NewReader(string(content)), base)
	require.NoError(t, err)
	return w3cGraph{graph, "@base <" + base + "> .\n" + string(content), base}
}

func w3cCases(t *testing.T) []string {
	t.Helper()
	var cases []string
	for _, category := range []string{"complex", "misc", "node", "path", "property", "targets", "validation-reports"} {
		manifest := loadW3C(t, "core/"+category+"/manifest.ttl")
		predicate := shacl.IRI(shacl.MF + "include")
		for _, triple := range manifest.graph.All(nil, &predicate, nil) {
			require.True(t, strings.HasPrefix(triple.Object.Value(), w3cBase))
			cases = append(cases, strings.TrimPrefix(triple.Object.Value(), w3cBase))
		}
	}
	sort.Strings(cases)
	require.Len(t, cases, 98, "the pinned W3C snapshot must run every Core case")
	return cases
}

func w3cAction(t *testing.T, fixture w3cGraph) (w3cGraph, w3cGraph, shacl.ValidationReport) {
	t.Helper()
	typePredicate, validate := shacl.IRI(shacl.RDFType), shacl.IRI(shacl.SHT+"Validate")
	entries := fixture.graph.All(nil, &typePredicate, &validate)
	require.Len(t, entries, 1)
	actions := fixture.graph.Objects(entries[0].Subject, shacl.IRI(shacl.MF+"action"))
	require.Len(t, actions, 1)
	load := func(predicate string) w3cGraph {
		uris := fixture.graph.Objects(actions[0], shacl.IRI(shacl.SHT+predicate))
		require.Len(t, uris, 1)
		if uris[0].Value() == fixture.base {
			return fixture
		}
		require.True(t, strings.HasPrefix(uris[0].Value(), w3cBase), "external fixture URI: %s", uris[0])
		return loadW3C(t, strings.TrimPrefix(uris[0].Value(), w3cBase))
	}
	results := fixture.graph.Objects(entries[0].Subject, shacl.IRI(shacl.MF+"result"))
	require.Len(t, results, 1)
	require.True(t, results[0].IsBlank(), "Core fixture must supply an expected report")
	return load("dataGraph"), load("shapesGraph"), shacl.ParseExpectedReport(fixture.graph, results[0])
}

func assertNativeOfficialReports(t *testing.T, names ...string) {
	t.Helper()
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			fixture := loadW3C(t, "core/"+name+".ttl")
			dataInput, shapesInput, expected := w3cAction(t, fixture)
			base := "http://datashapes.org/sh/tests/core/" + name + ".test"
			if name == "node/not-001" {
				// This fixture uses a namespace without the .test suffix.
				base = strings.TrimSuffix(base, ".test")
			}
			for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
				t.Run(fmt.Sprint(mode), func(t *testing.T) {
					read := func(input w3cGraph) sst.NamedGraph {
						input = w3cWithoutHarness(input)
						stage, err := sst.RdfRead(bufio.NewReader(strings.NewReader("<"+base+"> a <http://www.w3.org/2002/07/owl#Ontology> .\n"+input.ttl)), sst.RdfFormatTurtle, sst.StrictHandler, mode)
						if stage != nil {
							t.Cleanup(stage.Close)
						}
						require.NoError(t, err)
						return stage.NamedGraph(sst.IRI(base))
					}
					result, err := ValidateSHACLNative(context.Background(), read(dataInput), read(shapesInput))
					require.NoError(t, err)
					t.Cleanup(result.Report.Stage().Close)
					require.Equal(t, expected.Conforms, result.Conforms)
					var output bytes.Buffer
					require.NoError(t, result.Report.RdfWrite(&output, sst.RdfFormatTurtle))
					actual, err := shacl.LoadTurtle(&output, "")
					require.NoError(t, err)
					checkReportGraph(t, expected, actual, shacl.IRI(result.Report.IRI().String()+"#report"), nil)
				})
			}
		})
	}
}

func TestSHACLW3CCoreEngine(t *testing.T) {
	cases := w3cCases(t)
	for _, name := range cases {
		t.Run(name, func(t *testing.T) {
			fixture := loadW3C(t, name)
			data, shapes, expected := w3cAction(t, fixture)
			actual, err := shacl.ValidateContext(context.Background(), data.graph, shapes.graph)
			require.NoError(t, err)
			match, explanation := shacl.CompareReports(expected, actual)
			require.True(t, match, explanation)
			checkW3CReportPaths(t, expected, actual, fixture.graph, shapes.graph)
		})
	}
	t.Logf("W3C Core engine cases: %d", len(cases))
}

// Report every adapter limitation explicitly, independently of engine results.
// Unsupported cases remain skipped, never counted as passed.
func TestSHACLW3CCoreAdapter(t *testing.T) {
	var limitations map[string]struct {
		Category string `json:"category"`
		Detail   string `json:"detail"`
	}
	baselineFile, err := os.ReadFile("testdata/w3c/adapter-limitations.json")
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(baselineFile, &limitations))
	var passed, unsupported int
	for _, name := range w3cCases(t) {
		t.Run(name, func(t *testing.T) {
			skip := func(category, format string, args ...any) {
				known, exists := limitations[name]
				require.True(t, exists, "NEW limitation must fail CI: %s", fmt.Sprintf(format, args...))
				require.Equal(t, known.Category, category, "limitation changed; review the new evidence before updating the baseline")
				unsupported++
				t.Skipf(format, args...)
			}
			fixture := loadW3C(t, name)
			data, shapes, expected := w3cAction(t, fixture)
			data, shapes = w3cWithoutHarness(data), w3cWithoutHarness(shapes)
			baseline := shacl.Validate(data.graph, shapes.graph)
			match, explanation := shacl.CompareReports(expected, baseline)
			require.True(t, match, "removing test-harness metadata changed validation: %s", explanation)
			read := func(input w3cGraph) sst.Stage {
				// NamedGraph Ontology types are implicit in SST. Add only those
				// declarations required to import the existing subject namespaces.
				var declarations strings.Builder
				bases := map[string]bool{}
				for _, triple := range input.graph.All(nil, nil, nil) {
					if triple.Subject.IsIRI() {
						base, fragment := sst.IRI(triple.Subject.Value()).Split()
						if fragment == "" {
							skip("IRI ownership", "SST IRI ownership: subject %s has no fragment", triple.Subject)
						}
						if !bases[base] {
							fmt.Fprintf(&declarations, "<%s> a <%sOntology> .\n", base, shacl.OWL)
							bases[base] = true
						}
					}
				}
				if len(bases) == 0 {
					fmt.Fprintf(&declarations, "<%s> a <%sOntology> .\n", input.base, shacl.OWL)
				}
				stage, err := sst.RdfRead(bufio.NewReader(strings.NewReader(declarations.String()+input.ttl)), sst.RdfFormatTurtle, sst.StrictHandler, sst.DefaultTriplexMode)
				if stage != nil {
					t.Cleanup(stage.Close)
				}
				if err != nil {
					skip("import", "SST import limitation: %v", err)
				}
				return stage
			}
			ds, ss := read(data), read(shapes)
			for _, input := range []struct {
				name   string
				source w3cGraph
				stage  sst.Stage
			}{{"data", data, ds}, {"Shapes", shapes, ss}} {
				converted := newConverter("w3c")
				want := shacl.NewGraph()
				for _, triple := range input.source.graph.All(nil, nil, nil) {
					want.Add(triple.Subject, triple.Predicate, triple.Object)
				}
				for _, graph := range input.stage.NamedGraphs() {
					if !graph.IsReferenced() {
						if err := converted.addGraph(graph); err != nil {
							skip("conversion", "SST conversion limitation (%s): %v", input.name, err)
						}
						want.Add(shacl.IRI(graph.IRI().String()), shacl.IRI(shacl.RDFType), shacl.IRI(shacl.OWL+"Ontology"))
					}
				}
				if !graphsIsomorphic(want, converted.graph) {
					skip("RDF fidelity", "SST import changes RDF Terms/structure (%s); original W3C input cannot be replayed faithfully", input.name)
				}
			}
			var dataGraphs, shapeGraphs []sst.NamedGraph
			for _, graph := range ds.NamedGraphs() {
				if !graph.IsReferenced() {
					dataGraphs = append(dataGraphs, graph)
				}
			}
			for _, graph := range ss.NamedGraphs() {
				if graph.IsReferenced() {
					continue
				}
				containsShape := false
				err := graph.ForAllIBNodes(func(node sst.IBNode) error {
					return node.ForAll(func(_ int, s, p sst.IBNode, o sst.Term) error {
						if s == node && strings.HasPrefix(p.IRI().String(), shacl.SH) {
							containsShape = true
						}
						return nil
					})
				})
				require.NoError(t, err)
				if containsShape {
					shapeGraphs = append(shapeGraphs, graph)
				}
			}
			if len(shapeGraphs) != 1 || len(dataGraphs) == 0 {
				skip("graph scope", "SST graph scope: %d data NamedGraphs, %d Shapes NamedGraphs; API requires one Shapes NamedGraph", len(dataGraphs), len(shapeGraphs))
			}
			result, err := ValidateSHACL(context.Background(), dataGraphs[0], shapeGraphs[0], dataGraphs[1:]...)
			if err != nil {
				skip("adapter", "SST adapter limitation: %v", err)
			}
			t.Cleanup(result.Report.Stage().Close)
			match, explanation = shacl.CompareReports(expected, result.Engine)
			if !match {
				t.Errorf("adapter report mismatch: %s", explanation)
				return
			}
			shapeView := newConverter("shapes")
			require.NoError(t, shapeView.addGraph(shapeGraphs[0]))
			checkW3CReportPaths(t, expected, result.Engine, fixture.graph, shapeView.graph)
			_, wasUnsupported := limitations[name]
			require.False(t, wasUnsupported, "previously unsupported case now passes; review and remove it from the limitation baseline")
			// Exercise all native report fields even when the W3C fixture omits messages.
			checkResult(t, result, len(result.Engine.Results))
			passed++
		})
	}
	t.Log(fmt.Sprintf("W3C Core adapter: passed=%d unsupported=%d", passed, unsupported))
}

// W3C golden reports may repeat equivalent path definitions in separate Blank
// Nodes. Compare each path structurally; shared path identity is not required.
func checkW3CReportPaths(t *testing.T, expected, actual shacl.ValidationReport, expectedGraph, actualGraph *shacl.Graph) {
	t.Helper()
	used := map[int]bool{}
	for _, row := range expected.Results {
		matched := false
		for i, candidate := range actual.Results {
			if !used[i] && shacl.ResultKey(row) == shacl.ResultKey(candidate) && w3cPathExpression(t, row.ResultPath, expectedGraph, map[string]bool{}) == w3cPathExpression(t, candidate.ResultPath, actualGraph, map[string]bool{}) {
				used[i], matched = true, true
				break
			}
		}
		require.True(t, matched, "no result with equivalent complete path: %s", shacl.ResultKey(row))
	}
}

// Compare path expressions, not Blank Node sharing: W3C's complex-002 golden
// duplicates a subpath that the input reuses. Sequence paths take precedence
// over extra operator annotations in the official path-strange fixtures.
func w3cPathExpression(t *testing.T, node shacl.Term, graph *shacl.Graph, active map[string]bool) string {
	t.Helper()
	if !node.IsBlank() {
		return node.TermKey()
	}
	require.False(t, active[node.TermKey()], "cyclic SHACL path")
	active[node.TermKey()] = true
	defer delete(active, node.TermKey())
	list := func(head shacl.Term) []string {
		var expressions []string
		seen := map[string]bool{}
		for head != shacl.IRI(shacl.RDFNil) {
			require.False(t, seen[head.TermKey()], "cyclic path list")
			seen[head.TermKey()] = true
			first := graph.Objects(head, shacl.IRI(shacl.RDFFirst))
			rest := graph.Objects(head, shacl.IRI(shacl.RDFRest))
			require.Len(t, first, 1)
			require.Len(t, rest, 1)
			expressions = append(expressions, w3cPathExpression(t, first[0], graph, active))
			head = rest[0]
		}
		return expressions
	}
	if len(graph.Objects(node, shacl.IRI(shacl.RDFFirst))) != 0 {
		return fmt.Sprintf("sequence%q", list(node))
	}
	for _, operator := range []string{"inversePath", "alternativePath", "zeroOrMorePath", "oneOrMorePath", "zeroOrOnePath"} {
		values := graph.Objects(node, shacl.IRI(shacl.SH+operator))
		if len(values) != 0 {
			require.Len(t, values, 1)
			if operator == "alternativePath" {
				return fmt.Sprintf("alternative%q", list(values[0]))
			}
			return operator + "(" + w3cPathExpression(t, values[0], graph, active) + ")"
		}
	}
	t.Fatal("undefined Blank Node path", node)
	return ""
}

// Remove only the manifest/action/expected-report envelope. Keep every semantic
// Triple and all IRIs unchanged; a baseline engine run verifies this extraction.
func w3cWithoutHarness(input w3cGraph) w3cGraph {
	removed := map[string]bool{}
	var queue []shacl.Term
	for _, triple := range input.graph.All(nil, nil, nil) {
		if triple.Predicate == shacl.IRI(shacl.RDFType) && (triple.Object == shacl.IRI(shacl.MF+"Manifest") || triple.Object == shacl.IRI(shacl.SHT+"Validate")) {
			queue = append(queue, triple.Subject)
		}
	}
	for len(queue) > 0 {
		node := queue[0]
		queue = queue[1:]
		if removed[node.TermKey()] {
			continue
		}
		removed[node.TermKey()] = true
		for _, triple := range input.graph.All(&node, nil, nil) {
			if triple.Object.IsBlank() && (triple.Predicate == shacl.IRI(shacl.MF+"action") || triple.Predicate == shacl.IRI(shacl.MF+"result") || triple.Predicate == shacl.IRI(shacl.MF+"entries") || triple.Predicate == shacl.IRI(shacl.SH+"result") || triple.Predicate == shacl.IRI(shacl.SH+"detail") || triple.Predicate == shacl.IRI(shacl.RDFFirst) || triple.Predicate == shacl.IRI(shacl.RDFRest)) {
				queue = append(queue, triple.Object)
			}
		}
	}
	graph := shacl.NewGraph()
	var ttl strings.Builder
	for _, triple := range input.graph.All(nil, nil, nil) {
		if removed[triple.Subject.TermKey()] {
			continue
		}
		graph.Add(triple.Subject, triple.Predicate, triple.Object)
		fmt.Fprintf(&ttl, "%s %s %s .\n", rdfTerm(triple.Subject), rdfTerm(triple.Predicate), rdfTerm(triple.Object))
	}
	return w3cGraph{graph, ttl.String(), input.base}
}
