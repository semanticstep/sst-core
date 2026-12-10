// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bufio"
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// A graph IRI without a fragment is a valid RDF Term, including when callers
// supply it as an IRI rather than an already resolved IBNode.
func TestIBNodeGraphIRIRoundTrip(t *testing.T) {
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		t.Run(fmt.Sprint(mode), func(t *testing.T) {
			stage := OpenStage(mode)
			t.Cleanup(stage.Close)
			graph := stage.CreateNamedGraph(IRI("urn:query:graph-iri"))
			subject := graph.CreateIRINode("Root")
			predicate := IRI("urn:query:graph-iri#value")
			external := IRI("urn:query:external")
			subject.AddStatement(predicate, graph.IRI())
			subject.AddStatement(predicate, external)
			subject.AddStatement(graph.IRI(), external)
			resolved, err := stage.IBNodeByVocabulary(external)
			require.NoError(t, err)
			require.Equal(t, external, resolved.IRI())
			require.Same(t, stage.ReferencedGraph(external).GetIRINodeByFragment(""), resolved)
			local, err := stage.IBNodeByVocabulary(graph.IRI())
			require.NoError(t, err)
			require.Same(t, graph.GetIRINodeByFragment(""), local)
			check := func(graph NamedGraph) {
				root := graph.GetIRINodeByFragment("Root")
				values := root.GetObjects(predicate)
				require.Len(t, values, 2)
				var iris []IRI
				for _, value := range values {
					iris = append(iris, value.(Node).IRI())
				}
				require.ElementsMatch(t, []IRI{graph.IRI(), external}, iris)
				require.True(t, root.CheckTriple(predicate, external))
				require.True(t, root.CheckTriple(predicate, graph.IRI()))
				graphPredicate := root.GetObjects(graph.IRI())
				require.Len(t, graphPredicate, 1)
				require.Equal(t, external, graphPredicate[0].(Node).IRI())
			}
			check(graph)
			var binary bytes.Buffer
			require.NoError(t, graph.SstWrite(&binary))
			loaded, err := SstRead(bufio.NewReader(&binary), mode)
			require.NoError(t, err)
			t.Cleanup(loaded.Stage().Close)
			check(loaded)
			var turtle bytes.Buffer
			require.NoError(t, loaded.RdfWrite(&turtle, RdfFormatTurtle))
			imported, err := RdfRead(bufio.NewReader(&turtle), RdfFormatTurtle, StrictHandler, mode)
			require.NoError(t, err)
			t.Cleanup(imported.Close)
			check(imported.NamedGraph(graph.IRI()))
		})
	}
}

func TestGraphIRIDoesNotChangeVocabularyElementRules(t *testing.T) {
	stage := OpenStage(DefaultTriplexMode)
	t.Cleanup(stage.Close)
	// An Element's IRI is base#name; an empty name must not silently lose '#'.
	require.Panics(t, func() {
		_, _ = stage.IBNodeByVocabulary(Element{Vocabulary: Vocabulary{BaseIRI: "urn:query:external"}})
	})
	require.Panics(t, func() { _, _ = stage.IBNodeByVocabulary(IRI("urn:query:external#")) })
	require.Panics(t, func() { _, _ = stage.IBNodeByVocabulary(IRI("")) })
}

func TestIBNodeQueryLiteralIdentity(t *testing.T) {
	cases := []struct {
		name   string
		stored Term
		query  Term
		want   bool
	}{
		{"same double", Double(1.001), Double(1.001), true},
		{"double precision", Double(1.001), Double(1.002), false},
		{"integer datatype", IntegerOf(1), Int(1), false},
		{"unsigned datatype", IntegerOf(1), UnsignedInt(1), false},
		{"float datatype", Float(1), Double(1), false},
		{"string versus integer", String("1"), IntegerOf(1), false},
		{"same boolean", Boolean(false), Boolean(false), true},
		{"different boolean", Boolean(false), Boolean(true), false},
		{"signed integer precision", Long(9007199254740993), Long(9007199254740992), false},
		{"unsigned integer precision", UnsignedLong(18446744073709551615), UnsignedLong(18446744073709551614), false},
		{"language case", LangStringOf("name", "en"), LangStringOf("name", "EN"), true},
		{"different language", LangStringOf("name", "en"), LangStringOf("name", "de"), false},
		{"different text", LangStringOf("Name", "en"), LangStringOf("name", "en"), false},
		{"same dateTime", TypedStringOf("2026-10-20T12:00:00Z", &literalTypeDateTime.ibNode), TypedStringOf("2026-10-20T12:00:00Z", &literalTypeDateTime.ibNode), true},
		{"different dateTime text", TypedStringOf("2026-10-20T12:00:00Z", &literalTypeDateTime.ibNode), TypedStringOf("2026-10-21T12:00:00Z", &literalTypeDateTime.ibNode), false},
		{"dateTime datatype", TypedStringOf("2026-10-20T12:00:00Z", &literalTypeDateTime.ibNode), TypedStringOf("2026-10-20T12:00:00Z", &literalTypeDateTimeStamp.ibNode), false},
		{"unknown query datatype", String("name"), TypedStringOf("name", IRI("urn:query:datatype")), false},
		{"same literal collection", NewLiteralCollection(Double(1.001)), NewLiteralCollection(Double(1.001)), true},
		{"collection precision", NewLiteralCollection(Double(1.001)), NewLiteralCollection(Double(1.002)), false},
		{"collection datatype", NewLiteralCollection(IntegerOf(1)), NewLiteralCollection(Int(1)), false},
		{"collection order", NewLiteralCollection(IntegerOf(1), IntegerOf(2)), NewLiteralCollection(IntegerOf(2), IntegerOf(1)), false},
		{"collection length", NewLiteralCollection(IntegerOf(1)), NewLiteralCollection(IntegerOf(1), IntegerOf(2)), false},
		{"collection language case", NewLiteralCollection(LangStringOf("name", "en")), NewLiteralCollection(LangStringOf("name", "EN")), true},
	}
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		t.Run(fmt.Sprint(mode), func(t *testing.T) {
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					stage := OpenStage(mode)
					defer stage.Close()
					graph := stage.CreateNamedGraph(IRI("urn:query:literal"))
					subject := graph.CreateIRINode("subject")
					predicate := graph.CreateIRINode("predicate")
					subject.AddStatement(predicate, tc.stored)
					require.Equal(t, tc.want, subject.CheckTriple(predicate, tc.query))
				})
			}
		})
	}
}

func TestIBNodeQueryReadOnlyAndCrossStageIRI(t *testing.T) {
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		t.Run(fmt.Sprint(mode), func(t *testing.T) {
			stage := OpenStage(mode)
			defer stage.Close()
			graph := stage.CreateNamedGraph(IRI("urn:query:graph"))
			subject := graph.CreateIRINode("subject")
			predicate := graph.CreateIRINode("predicate")
			object := graph.CreateIRINode("object")
			subject.AddStatement(predicate, object)

			otherStage := OpenStage(mode)
			defer otherStage.Close()
			otherGraph := otherStage.CreateNamedGraph(graph.IRI())
			otherPredicate := otherGraph.CreateIRINode("predicate")
			otherObject := otherGraph.CreateIRINode("object")
			graph.(*namedGraph).flags.modified = false
			var before, after bytes.Buffer
			require.NoError(t, graph.SstWrite(&before))
			nodeCount := graph.IRINodeCount()
			referenceCount := len(stage.ReferencedGraphs())

			for _, p := range []Node{predicate, predicate.IRI(), predicate.IRI().VocabularyElement(), otherPredicate} {
				require.Equal(t, []Term{object}, subject.GetObjects(p))
				for _, o := range []Term{object, object.IRI(), object.IRI().VocabularyElement(), otherObject} {
					require.True(t, subject.CheckTriple(p, o))
				}
			}
			for _, missing := range []IRI{"urn:query:graph#missing", "urn:query:absent#predicate", "urn:query:without-fragment"} {
				require.Empty(t, subject.GetObjects(missing))
				require.False(t, subject.CheckTriple(missing, object))
				require.False(t, subject.CheckTriple(predicate, missing))
			}
			require.Nil(t, subject.GetObjects(nil))
			require.Empty(t, object.GetObjects((*ibNode)(nil)), "a node without Subject Triples never inspects the predicate")
			require.False(t, subject.CheckTriple(nil, object))
			require.False(t, subject.CheckTriple(predicate, nil))
			require.Equal(t, nodeCount, graph.IRINodeCount())
			require.Equal(t, referenceCount, len(stage.ReferencedGraphs()))
			require.False(t, graph.IsModified())
			require.NoError(t, graph.SstWrite(&after))
			require.Equal(t, before.Bytes(), after.Bytes())
		})
	}
}

func TestIBNodeQueryBlankAndCollectionIdentity(t *testing.T) {
	stage := OpenStage(DefaultTriplexMode)
	defer stage.Close()
	graph := stage.CreateNamedGraph(IRI("urn:query:blank"))
	root := graph.CreateIRINode("root")
	predicate := graph.CreateIRINode("predicate")
	blank := graph.CreateBlankNode()
	blank.AddStatement(predicate, String("blank"))
	root.AddStatement(predicate, blank)
	collection := graph.CreateCollection(String("member"))
	root.AddStatement(predicate, collection)

	var snapshot bytes.Buffer
	require.NoError(t, graph.SstWrite(&snapshot))
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		t.Run(fmt.Sprint(mode), func(t *testing.T) {
			load := func() NamedGraph {
				g, err := SstRead(bufio.NewReader(bytes.NewReader(snapshot.Bytes())), mode)
				require.NoError(t, err)
				t.Cleanup(g.Stage().Close)
				return g
			}
			a, b := load(), load()
			ar, ap := a.GetIRINodeByFragment("root"), a.GetIRINodeByFragment("predicate")
			br, bp := b.GetIRINodeByFragment("root"), b.GetIRINodeByFragment("predicate")
			local, foreign := ar.GetObjects(ap), br.GetObjects(bp)
			require.Len(t, local, 2)
			require.Len(t, foreign, 2)
			for _, value := range local {
				require.True(t, ar.CheckTriple(ap, value))
			}
			for _, value := range foreign {
				node := value.(IBNode)
				require.NotNil(t, a.GetBlankNodeByID(node.ID()), "same snapshot reconstructs the same UUID in both Stages")
				require.False(t, ar.CheckTriple(ap, value), "another Stage's blank identity must not match")
			}
			otherList := a.CreateCollection(String("member"))
			require.False(t, ar.CheckTriple(ap, otherList), "equal members do not identify the same Collection head")
		})
	}
}

func TestIBNodeHasIRIMatchesIRI(t *testing.T) {
	stage := OpenStage(DefaultTriplexMode)
	t.Cleanup(stage.Close)
	graph := stage.CreateNamedGraph(IRI("urn:query:has-iri"))
	nodes := []*ibNode{
		graph.GetIRINodeByFragment("").(*ibNode),
		graph.CreateIRINode("Root").(*ibNode),
		graph.CreateIRINode("").(*ibNode),
		graph.CreateIRINode("Ro").(*ibNode),
	}
	iris := []IRI{
		"", "urn:query:has-iri", "urn:query:has-iri#", "urn:query:has-iri#Root", "urn:query:has-iri#Roo",
		"urn:query:has-iriRoot", "urn:query:has-ir", "urn:query:has-iri#Ro",
	}
	for _, node := range nodes {
		iris = append(iris, node.IRI(), IRI(strings.ToUpper(string(node.IRI()))), node.IRI()+"x")
	}
	for _, node := range nodes {
		for _, iri := range iris {
			require.Equal(t, node.IRI() == iri, node.hasIRI(iri), "%s against %q", node.IRI(), iri)
		}
	}
}
