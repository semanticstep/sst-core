// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"sort"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func queryTestRows(t *testing.T, graph NamedGraph, s, p Node, o Term) []string {
	t.Helper()
	var rows []string
	err := graph.ForEachTriple(context.Background(), s, p, o, func(s, p Node, o Term) (bool, error) {
		rows = append(rows, queryTestTerm(s)+" "+queryTestTerm(p)+" "+queryTestTerm(o))
		return true, nil
	})
	require.NoError(t, err)
	return rows
}

func queryTestTerm(value Term) string {
	if node, ok := value.(IBNode); ok && node.IsBlankNode() {
		return "_:" + node.ID().String()
	}
	if node, ok := value.(Node); ok {
		return string(node.IRI())
	}
	return fmt.Sprintf("%T:%v", value, value)
}

func TestNamedGraphForEachTripleFilters(t *testing.T) {
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		t.Run(fmt.Sprint(mode), func(t *testing.T) {
			stage := OpenStage(mode)
			defer stage.Close()
			graph := stage.CreateNamedGraph("urn:query:matrix")
			alice, bob, carol := graph.CreateIRINode("Alice"), graph.CreateIRINode("Bob"), graph.CreateIRINode("Carol")
			knows, name := graph.CreateIRINode("knows"), graph.CreateIRINode("name")
			alice.AddStatement(knows, bob)
			carol.AddStatement(knows, bob)
			alice.AddStatement(name, String("Alice"))
			alice.AddStatement(knows, alice)
			other := stage.CreateNamedGraph("urn:query:outside")
			outside := other.CreateIRINode("outside")
			outside.AddStatement(knows, bob)
			outside.AddStatement(knows, alice)
			var before, after bytes.Buffer
			require.NoError(t, graph.SstWrite(&before))
			graph.(*namedGraph).flags.modified = false
			nodes, refs := graph.IRINodeCount(), len(stage.ReferencedGraphs())
			aliceBob := "urn:query:matrix#Alice urn:query:matrix#knows urn:query:matrix#Bob"
			carolBob := "urn:query:matrix#Carol urn:query:matrix#knows urn:query:matrix#Bob"
			aliceAlice := "urn:query:matrix#Alice urn:query:matrix#knows urn:query:matrix#Alice"
			aliceName := "urn:query:matrix#Alice urn:query:matrix#name sst.String:Alice"
			ontology := "urn:query:matrix " + string(rdfType.IRI()) + " " + string(owlOntology.IRI())
			cases := []struct {
				name string
				s, p Node
				o    Term
				want []string
			}{
				{"all", nil, nil, nil, []string{ontology, aliceBob, carolBob, aliceAlice, aliceName}},
				{"s", alice, nil, nil, []string{aliceBob, aliceAlice, aliceName}},
				{"p", nil, knows, nil, []string{aliceBob, carolBob, aliceAlice}},
				{"o", nil, nil, bob, []string{aliceBob, carolBob}},
				{"sp", alice, knows, nil, []string{aliceBob, aliceAlice}},
				{"so", alice, nil, bob, []string{aliceBob}},
				{"po", nil, knows, bob, []string{aliceBob, carolBob}},
				{"spo", alice, knows, bob, []string{aliceBob}},
				{"self object", nil, knows, alice, []string{aliceAlice}},
				{"self predicate", nil, knows, nil, []string{aliceBob, carolBob, aliceAlice}},
				{"foreign subject", outside, nil, nil, nil},
				{"missing subject", IRI("urn:missing#s"), nil, nil, nil},
				{"missing predicate", nil, IRI("urn:missing#p"), nil, nil},
				{"missing object", nil, nil, IRI("urn:missing#o"), nil},
				{"literal scan", nil, name, String("Alice"), []string{aliceName}},
			}
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					require.ElementsMatch(t, tc.want, queryTestRows(t, graph, tc.s, tc.p, tc.o))
				})
			}
			require.False(t, graph.IsModified())
			require.Equal(t, nodes, graph.IRINodeCount())
			require.Equal(t, refs, len(stage.ReferencedGraphs()))
			require.NoError(t, graph.SstWrite(&after))
			require.Equal(t, before.Bytes(), after.Bytes())
			// A node used as subject, predicate and object is still emitted once.
			knows.AddStatement(knows, knows)
			require.Len(t, queryTestRows(t, graph, nil, knows, knows), 1)
			require.Len(t, queryTestRows(t, graph, knows, knows, knows), 1)
		})
	}
}

func TestNamedGraphForEachTripleMetadataAndReadOnly(t *testing.T) {
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		t.Run(fmt.Sprint(mode), func(t *testing.T) {
			stage := OpenStage(mode)
			defer stage.Close()
			graph := stage.CreateNamedGraph("urn:query:metadata")
			imported := stage.CreateNamedGraph("urn:query:imported")
			require.NoError(t, graph.AddImport(imported))
			root := graph.GetIRINodeByFragment("")
			root.AddStatement(rdfType, owlOntology)
			root.AddStatement(owlImports, imported.GetIRINodeByFragment(""))
			imported.CreateIRINode("hidden").AddStatement(rdfsLabel, String("hidden"))
			var before, after bytes.Buffer
			require.NoError(t, graph.SstWrite(&before))
			graph.(*namedGraph).flags.modified = false
			nodes, refs := graph.IRINodeCount(), len(stage.ReferencedGraphs())
			ontology := "urn:query:metadata " + string(rdfType.IRI()) + " " + string(owlOntology.IRI())
			imports := "urn:query:metadata " + string(owlImports.IRI()) + " urn:query:imported"
			require.ElementsMatch(t, []string{ontology, imports}, queryTestRows(t, graph, nil, nil, nil))
			require.Equal(t, []string{ontology}, queryTestRows(t, graph, graph.IRI(), rdfType, owlOntology))
			require.Equal(t, []string{imports}, queryTestRows(t, graph, nil, owlImports, imported.IRI()))
			require.Empty(t, queryTestRows(t, stage.ReferencedGraph(IRI(rdfVocabulary.BaseIRI)), nil, nil, nil))
			require.Empty(t, queryTestRows(t, graph, nil, IRI("urn:missing#p"), nil))
			require.Equal(t, nodes, graph.IRINodeCount())
			require.Equal(t, refs, len(stage.ReferencedGraphs()))
			require.False(t, graph.IsModified())
			require.NoError(t, graph.SstWrite(&after))
			require.Equal(t, before.Bytes(), after.Bytes())
		})
	}

	// A new graph has no vocabulary nodes; querying metadata must not create any.
	stage := OpenStage(DefaultTriplexMode)
	defer stage.Close()
	graph := stage.CreateNamedGraph("urn:query:empty")
	imported := stage.CreateNamedGraph("urn:query:empty-import")
	require.NoError(t, graph.AddImport(imported))
	require.Len(t, queryTestRows(t, graph, nil, rdfType, owlOntology), 1)
	require.Len(t, queryTestRows(t, graph, nil, owlImports, imported.IRI()), 1)
	require.Empty(t, stage.ReferencedGraphs())
	require.Equal(t, 1, graph.IRINodeCount())
	require.Equal(t, 2, len(stage.NamedGraphs()))
}

func TestNamedGraphForEachTripleIdentity(t *testing.T) {
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		t.Run(fmt.Sprint(mode), func(t *testing.T) {
			stage := OpenStage(mode)
			defer stage.Close()
			graph := stage.CreateNamedGraph("urn:query:identity")
			s, p, o := graph.CreateIRINode("s"), graph.CreateIRINode("p"), graph.CreateIRINode("o")
			blank := graph.CreateBlankNode()
			blank.AddStatement(p, String("inner"))
			list := graph.CreateCollection(String("member"), String("member"))
			s.AddStatement(p, o)
			s.AddStatement(p, blank)
			s.AddStatement(p, list)
			s.AddStatement(p, Double(1.001))
			s.AddStatement(p, IntegerOf(1))
			s.AddStatement(p, LangStringOf("name", "en"))
			s.AddStatement(p, NewLiteralCollection(IntegerOf(1), IntegerOf(2)))
			for _, tc := range []struct {
				o    Term
				want int
			}{
				{Double(1.001), 1},
				{Double(1.002), 0},
				{IntegerOf(1), 1},
				{Int(1), 0},
				{LangStringOf("name", "EN"), 1},
				{LangStringOf("name", "de"), 0},
				{NewLiteralCollection(IntegerOf(1), IntegerOf(2)), 1},
				{NewLiteralCollection(IntegerOf(2), IntegerOf(1)), 0},
				{blank, 1},
				{list, 1},
			} {
				require.Len(t, queryTestRows(t, graph, nil, p, tc.o), tc.want, "%T %v", tc.o, tc.o)
			}
			other := OpenStage(mode)
			defer other.Close()
			foreign := other.CreateNamedGraph(graph.IRI())
			fs, fp, fo := foreign.CreateIRINode("s"), foreign.CreateIRINode("p"), foreign.CreateIRINode("o")
			for _, filter := range []struct{ s, p, o Node }{
				{fs, fp, fo},
				{s.IRI(), p.IRI(), o.IRI()},
				{s.IRI().VocabularyElement(), p.IRI().VocabularyElement(), o.IRI().VocabularyElement()},
			} {
				require.Len(t, queryTestRows(t, graph, filter.s, filter.p, filter.o), 1)
			}
			foreignBlank := foreign.CreateBlankNode()
			foreignBlank.(*ibNode).asUuidIBNode().id = blank.ID()
			require.Empty(t, queryTestRows(t, graph, nil, p, foreignBlank))
			require.Empty(t, queryTestRows(t, graph, foreignBlank, p, nil))
			sameMembers := graph.CreateCollection(String("member"), String("member"))
			require.Empty(t, queryTestRows(t, graph, s, p, sameMembers))
			// Compact collection members remain ordered occurrences, not a projected RDF list.
			require.Len(t, queryTestRows(t, graph, list, rdfFirst, String("member")), 2)
		})
	}
}

func TestNamedGraphForEachTripleControl(t *testing.T) {
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		t.Run(fmt.Sprint(mode), func(t *testing.T) {
			stage := OpenStage(mode)
			t.Cleanup(stage.Close)
			graph := stage.CreateNamedGraph("urn:query:control")
			p := graph.CreateIRINode("p")
			s := graph.CreateIRINode("s")
			s.AddStatement(p, String("value"))
			s.AddStatement(p, String("second"))
			count := 0
			require.NoError(t, graph.ForEachTriple(context.Background(), nil, p, nil, func(Node, Node, Term) (bool, error) {
				count++
				return false, nil
			}))
			require.Equal(t, 1, count)
			wantErr := errors.New("callback failed")
			err := graph.ForEachTriple(context.Background(), nil, p, nil, func(Node, Node, Term) (bool, error) {
				return false, wantErr
			})
			require.Same(t, wantErr, err)
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			never := func(Node, Node, Term) (bool, error) {
				t.Fatal("callback must not be called")
				return true, nil
			}
			require.ErrorIs(t, graph.ForEachTriple(ctx, nil, nil, nil, never), context.Canceled)
			ctx, cancel = context.WithCancel(context.Background())
			err = graph.ForEachTriple(ctx, nil, p, nil, func(Node, Node, Term) (bool, error) {
				cancel()
				return true, nil
			})
			require.ErrorIs(t, err, context.Canceled)
			require.Error(t, graph.ForEachTriple(context.Background(), nil, nil, nil, nil))
			require.Error(t, graph.ForEachTriple(nil, nil, nil, nil, never))
			blank := graph.CreateBlankNode()
			require.Error(t, graph.ForEachTriple(context.Background(), nil, blank, nil, never))
			var nilNode *ibNode
			require.ErrorIs(t, graph.ForEachTriple(context.Background(), nilNode, nil, nil, never), ErrNodeDeletedOrInvalid)
			dead := graph.CreateIRINode("dead")
			dead.Delete()
			require.ErrorIs(t, graph.ForEachTriple(context.Background(), nil, nil, dead, never), ErrNodeDeletedOrInvalid)
			stage.Close()
			require.ErrorIs(t, graph.ForEachTriple(context.Background(), nil, nil, nil, never), ErrNamedGraphInvalid)
		})
	}
}

func TestNamedGraphForEachTriplePredefinedAndIndexes(t *testing.T) {
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		t.Run(fmt.Sprint(mode), func(t *testing.T) {
			stage := OpenStage(mode)
			defer stage.Close()
			graph := stage.CreateNamedGraph("urn:query:index")
			s, p, o := graph.CreateIRINode("s"), graph.CreateIRINode("p"), graph.CreateIRINode("o")
			s.AddStatement(p, o)
			s.AddStatement(p, &rdfFirstProperty.ibNode)
			// SST loading rebuilds indexes; query results must survive loading.
			var snapshot bytes.Buffer
			require.NoError(t, graph.SstWrite(&snapshot))
			loaded, err := SstRead(bufio.NewReader(bytes.NewReader(snapshot.Bytes())), mode)
			require.NoError(t, err)
			defer loaded.Stage().Close()
			require.ElementsMatch(t, queryTestRows(t, graph, nil, nil, nil), queryTestRows(t, loaded, nil, nil, nil))
			require.Len(t, queryTestRows(t, loaded, nil, p.IRI(), nil), 2)
			// The same IRI can have both a predefined node and a Stage-local node.
			localFirst, err := stage.IBNodeByVocabulary(rdfFirst)
			require.NoError(t, err)
			graph.CreateIRINode("other").AddStatement(p, localFirst)
			require.Len(t, queryTestRows(t, graph, nil, p, nil), 3)
			require.Len(t, queryTestRows(t, graph, nil, p, rdfFirst), 2)
			require.Len(t, queryTestRows(t, graph, nil, nil, &rdfFirstProperty.ibNode), 2)
			g := graph.(*namedGraph)
			node, kind := g.queryTripleIndex(p, o)
			switch mode {
			case DefaultTriplexMode, SubjectObjectTriplexMode:
				require.Same(t, o, node)
				require.Equal(t, objectTriplexKind, kind)
			case SubjectTriplexMode:
				require.Nil(t, node)
			}
			node, kind = g.queryTripleIndex(p, nil)
			if mode == DefaultTriplexMode {
				require.Same(t, p, node)
				require.Equal(t, predicateTriplexKind, kind)
			} else {
				require.Nil(t, node)
			}
		})
	}
}

func BenchmarkNamedGraphForEachTriple(b *testing.B) {
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		b.Run(fmt.Sprint(mode), func(b *testing.B) {
			stage := OpenStage(mode)
			defer stage.Close()
			graph := stage.CreateNamedGraph(IRI(uuid.New().URN()))
			p, otherP, target := graph.CreateIRINode("p"), graph.CreateIRINode("other"), graph.CreateIRINode("target")
			for i := range 2000 {
				s := graph.CreateIRINode(fmt.Sprint(i))
				if i == 0 {
					s.AddStatement(p, target)
				} else {
					s.AddStatement(otherP, IntegerOf(int64(i)))
				}
			}
			for _, tc := range []struct {
				name string
				p    Node
				o    Term
			}{{"predicate", p, nil}, {"object", p, target}, {"predicateIRI", p.IRI(), nil}} {
				b.Run(tc.name, func(b *testing.B) {
					visit := func(Node, Node, Term) (bool, error) { return true, nil }
					b.ReportAllocs()
					for b.Loop() {
						if err := graph.ForEachTriple(context.Background(), nil, tc.p, tc.o, visit); err != nil {
							b.Fatal(err)
						}
					}
				})
			}
		})
	}
}

func ExampleNamedGraph_ForEachTriple() {
	stage := OpenStage(DefaultTriplexMode)
	defer stage.Close()
	graph := stage.CreateNamedGraph("urn:query:example")
	alice := graph.CreateIRINode("Alice")
	bob := graph.CreateIRINode("Bob")
	carol := graph.CreateIRINode("Carol")
	knows := IRI("urn:query:example#knows")
	alice.AddStatement(knows, bob)
	carol.AddStatement(knows, bob)
	alice.AddStatement(IRI("urn:query:example#name"), String("Alice"))

	var subjects []string
	err := graph.ForEachTriple(context.Background(), nil, knows, bob,
		func(s, _ Node, _ Term) (bool, error) {
			subjects = append(subjects, string(s.IRI()))
			return true, nil
		})
	if err != nil {
		panic(err)
	}
	// Query order is unspecified; sort only to make this example's output stable.
	sort.Strings(subjects)
	for _, subject := range subjects {
		fmt.Println(subject)
	}
	// Output:
	// urn:query:example#Alice
	// urn:query:example#Carol
}
