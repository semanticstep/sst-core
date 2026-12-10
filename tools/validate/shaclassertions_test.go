// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/stretchr/testify/require"
	"github.com/tggo/goRDFlib/shacl"
)

func checkConvertedGraph(t *testing.T, source sst.NamedGraph, expectedTTL string) {
	t.Helper()
	expected, err := shacl.LoadTurtle(strings.NewReader(expectedTTL), "")
	require.NoError(t, err)
	converted := newConverter("assertion")
	require.NoError(t, converted.addGraph(source))
	checkIsomorphic(t, expected, converted.graph)
}

func checkIsomorphic(t *testing.T, expected, actual *shacl.Graph) {
	t.Helper()
	require.True(t, graphsIsomorphic(expected, actual), "RDF graphs differ\nexpected: %v\nactual: %v", expected.All(nil, nil, nil), actual.All(nil, nil, nil))
}

// Match Blank Nodes bijectively across the whole graph, including disconnected
// components and cycles. Literal equality includes lexical value, datatype and language.
func graphsIsomorphic(expected, actual *shacl.Graph) bool {
	a, b := expected.All(nil, nil, nil), actual.All(nil, nil, nil)
	if len(a) != len(b) {
		return false
	}
	terms := func(triple shacl.Triple) []shacl.Term {
		return []shacl.Term{triple.Subject, triple.Predicate, triple.Object}
	}
	profiles := func(triples []shacl.Triple, colors map[string]string) map[string]string {
		rows := map[string][]string{}
		for _, triple := range triples {
			ts := terms(triple)
			for position, term := range ts {
				if !term.IsBlank() {
					continue
				}
				parts := []string{fmt.Sprint(position)}
				for _, neighbor := range ts {
					key := neighbor.TermKey()
					if neighbor.IsBlank() {
						key = "blank" + colors[neighbor.TermKey()]
					}
					parts = append(parts, key)
				}
				rows[term.TermKey()] = append(rows[term.TermKey()], fmt.Sprint(parts))
			}
		}
		result := map[string]string{}
		for key, descriptions := range rows {
			sort.Strings(descriptions)
			result[key] = fmt.Sprint(descriptions)
		}
		return result
	}
	ap, bp := profiles(a, nil), profiles(b, nil)
	if len(ap) != len(bp) {
		return false
	}
	// Refine both graphs with a common color table. Neighbor colors distinguish
	// otherwise identical report leaves before expensive permutation matching.
	previousColors := 0
	for round := 0; round <= len(ap); round++ {
		pa, pb := profiles(a, ap), profiles(b, bp)
		unique := map[string]bool{}
		for _, profile := range pa {
			unique[profile] = true
		}
		for _, profile := range pb {
			unique[profile] = true
		}
		var signatures []string
		for signature := range unique {
			signatures = append(signatures, signature)
		}
		sort.Strings(signatures)
		colors := map[string]string{}
		for i, signature := range signatures {
			colors[signature] = fmt.Sprint(i)
		}
		for key, profile := range pa {
			ap[key] = colors[profile]
		}
		for key, profile := range pb {
			bp[key] = colors[profile]
		}
		if len(colors) == previousColors {
			break
		}
		previousColors = len(colors)
	}
	candidates := map[string][]string{}
	var order []string
	for key, profile := range ap {
		order = append(order, key)
		for other, otherProfile := range bp {
			if profile == otherProfile {
				candidates[key] = append(candidates[key], other)
			}
		}
		if len(candidates[key]) == 0 {
			return false
		}
	}
	sort.Slice(order, func(i, j int) bool {
		return len(candidates[order[i]]) < len(candidates[order[j]])
	})
	mapping, used := map[string]string{}, map[string]bool{}
	compatible := func() bool {
		for _, left := range a {
			found := false
			for _, right := range b {
				matches := true
				for i, term := range terms(left) {
					other := terms(right)[i]
					if !term.IsBlank() {
						matches = matches && term == other
					} else if target, known := mapping[term.TermKey()]; known {
						matches = matches && target == other.TermKey()
					} else {
						matches = matches && other.IsBlank() && !used[other.TermKey()]
					}
				}
				if matches {
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
		return true
	}
	var match func(int) bool
	match = func(index int) bool {
		if !compatible() {
			return false
		}
		if index == len(order) {
			return true
		}
		key := order[index]
		for _, target := range candidates[key] {
			if used[target] {
				continue
			}
			mapping[key], used[target] = target, true
			if match(index + 1) {
				return true
			}
			delete(mapping, key)
			delete(used, target)
		}
		return false
	}
	return match(0)
}

// Construct the expected RDF with the graph API, independently of reportGraph's
// Turtle writer. Compare the entire reloaded graph, not only the result count.
func checkReportGraph(t *testing.T, engine shacl.ValidationReport, actual *shacl.Graph, root shacl.Term, origins map[string]sst.Term) {
	t.Helper()
	expected := shacl.NewGraph()
	typePredicate := shacl.IRI(shacl.RDFType)
	expected.Add(shacl.IRI(strings.TrimSuffix(root.Value(), "#report")), typePredicate, shacl.IRI("http://www.w3.org/2002/07/owl#Ontology"))
	expected.Add(root, typePredicate, shacl.IRI(shacl.SH+"ValidationReport"))
	expected.Add(root, shacl.IRI(shacl.SH+"conforms"), shacl.Literal(resultBool(engine.Conforms), shacl.XSD+"boolean", ""))
	var count int
	var add func(shacl.Term, string, shacl.ValidationResult)
	add = func(parent shacl.Term, relation string, row shacl.ValidationResult) {
		count++
		node := shacl.BlankNode(fmt.Sprintf("expected_result_%d", count))
		expected.Add(parent, shacl.IRI(shacl.SH+relation), node)
		expected.Add(node, typePredicate, shacl.IRI(shacl.SH+"ValidationResult"))
		for predicate, value := range map[string]shacl.Term{
			"focusNode": row.FocusNode, "resultPath": row.ResultPath, "value": row.Value,
			"sourceShape": row.SourceShape, "sourceConstraintComponent": row.SourceConstraintComponent,
			"sourceConstraint": row.SourceConstraint, "resultSeverity": row.ResultSeverity,
		} {
			if !value.IsNone() {
				expected.Add(node, shacl.IRI(shacl.SH+predicate), value)
			}
		}
		for _, message := range row.ResultMessages {
			expected.Add(node, shacl.IRI(shacl.SH+"resultMessage"), message)
		}
		// Independently traverse the original Shape's path definition breadth first.
		if row.ResultPath.IsBlank() {
			source, ok := origins[row.ResultPath.TermKey()].(sst.IBNode)
			require.True(t, ok, "missing original Blank Node path")
			c := newConverter("shapes")
			require.NoError(t, c.addGraph(source.OwningGraph()))
			queue := []shacl.Term{row.ResultPath}
			seen := map[string]bool{}
			for len(queue) > 0 {
				next := queue[0]
				queue = queue[1:]
				if !next.IsBlank() || seen[next.TermKey()] {
					continue
				}
				seen[next.TermKey()] = true
				for _, triple := range c.graph.All(&next, nil, nil) {
					expected.Add(triple.Subject, triple.Predicate, triple.Object)
					queue = append(queue, triple.Object)
				}
			}
		}
		for _, detail := range row.Details {
			add(node, "detail", detail)
		}
	}
	for _, row := range engine.Results {
		add(root, "result", row)
	}
	checkIsomorphic(t, expected, actual)
}
