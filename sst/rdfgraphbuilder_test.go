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

func TestRdfCollectionModes(t *testing.T) {
	fixtures := map[string]string{
		"literal":                     `:n :p (1 2 3 2) .`,
		"mixed":                       `:n :p (1 "two" :a :a) . :a :label "a" .`,
		"nested":                      `:n :p ((1 2) (3 4) :a ()) . :a :label "a" .`,
		"property list":               `:n :p ([ :label "inside" ; :q (1 2) ] :a) . :a :label "a" .`,
		"explicit shared head":        `:n :p _:head ; :q _:head . _:head rdf:first 1 ; rdf:rest _:tail . _:tail rdf:first 2 ; rdf:rest rdf:nil .`,
		"explicit with nested syntax": `:n :p _:head . _:head rdf:first (1 2) ; rdf:rest rdf:nil .`,
		"explicit with metadata":      `:n :p [ rdf:first :a ; rdf:rest (:a :a) ; :label "metadata" ] . :a :label "a" .`,
		"explicit alongside syntax":   `:n :p (:a :a) ; :q _:head . :a :label "a" . _:head rdf:first 1 ; rdf:rest rdf:nil .`,
	}
	for name, fixture := range fixtures {
		t.Run(name, func(t *testing.T) {
			input := `@prefix : <urn:uuid:0f12da9a-89d9-46b6-b744-f55fd81a9274#> .
@prefix rdf: <http://www.w3.org/1999/02/22-rdf-syntax-ns#> .
<urn:uuid:0f12da9a-89d9-46b6-b744-f55fd81a9274> a <http://www.w3.org/2002/07/owl#Ontology> .
` + fixture
			// Compare every Mode with the same normalized collection model.
			baseline, err := RdfRead(bufio.NewReader(strings.NewReader(input)), RdfFormatTurtle, StrictHandler, DefaultTriplexMode)
			require.NoError(t, err)
			defer baseline.Close()
			for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
				actual, err := RdfRead(bufio.NewReader(strings.NewReader(input)), RdfFormatTurtle, StrictHandler, mode)
				require.NoError(t, err)
				require.Equal(t, mode, actual.(*stage).mode)
				require.NoError(t, actual.(*stage).validateTriplexIndexes())
				for _, fragment := range []string{"n", "a"} {
					old := baseline.NamedGraphs()[0].GetIRINodeByFragment(fragment)
					new := actual.NamedGraphs()[0].GetIRINodeByFragment(fragment)
					if old == nil {
						require.Nil(t, new)
						continue
					}
					require.Equal(t, collectionNodeSnapshot(old), collectionNodeSnapshot(new), "mode %v", mode)
				}
				actual.Close()
			}
		})
	}
}

func TestRdfCollectionModeUnchangedAfterReadError(t *testing.T) {
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		st := OpenStage(mode).(*stage)
		defer st.Close()
		graph := st.CreateNamedGraph(IRI("urn:uuid:0f12da9a-89d9-46b6-b744-f55fd81a9274"))
		predicate := graph.CreateIRINode("p")
		object := graph.CreateIRINode("o")
		graph.CreateIRINode("s").AddStatement(predicate, object)
		builder := &rdfGraphBuilder{
			triples: []rdfTriple{{Subj: IRI("urn:uuid:other#subject"), Pred: predicate.IRI(), Obj: object.IRI()}},
		}
		err := buildRdfGraphs([]*rdfGraphBuilder{builder}, st, readToStageContext{blankNodes: map[string]IBNode{}}, StrictHandler)
		require.ErrorIs(t, err, ErrIllegalTripleSubject)
		require.Equal(t, mode, st.mode)
		require.NoError(t, st.validateTriplexIndexes())
	}
}

func TestTriGDirectCollectionsAcrossGraphs(t *testing.T) {
	const graphA = "urn:uuid:0f12da9a-89d9-46b6-b744-f55fd81a9274"
	const graphB = "urn:uuid:d816e851-cf30-40fb-bd6d-9d4ed4c4fdbb"
	prefixes := fmt.Sprintf("@prefix a: <%s#> .\n@prefix b: <%s#> .\n@prefix rdf: <http://www.w3.org/1999/02/22-rdf-syntax-ns#> .\n", graphA, graphB)
	bodyA := `a:n a:p ((1 2) (a:x a:x) [ a:label "first" ]) . a:x a:label "x" .`
	for name, bodyB := range map[string]string{
		"syntactic": `b:n b:p ((3 4) [ b:label "second" ; b:q (5 6) ] b:x b:x) . b:x b:label "y" .`,
		"explicit":  `b:n b:p _:head ; b:q _:head . _:head rdf:first (3 4) ; rdf:rest (b:x b:x) ; b:label "metadata" . b:x b:label "y" .`,
	} {
		t.Run(name, func(t *testing.T) {
			// Repeated blocks of one NamedGraph must share the collection cache
			// while collections in another NamedGraph keep their own owner.
			input := prefixes + fmt.Sprintf("<%s> { %s }\n<%s> { %s }\n<%s> { a:n a:q (\"more\" \"more\") . }", graphA, bodyA, graphB, bodyB, graphA)
			for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
				actual, err := RdfRead(bufio.NewReader(strings.NewReader(input)), RdfFormatTriG, StrictHandler, mode)
				require.NoError(t, err)
				defer actual.Close()
				require.Len(t, actual.NamedGraphs(), 2)
				require.Equal(t, mode, actual.(*stage).mode)
				require.NoError(t, actual.(*stage).validateTriplexIndexes())
				for iri, body := range map[string]string{graphA: bodyA + ` a:n a:q ("more" "more") .`, graphB: bodyB} {
					baseline, err := RdfRead(bufio.NewReader(strings.NewReader(prefixes+body)), RdfFormatTurtle, StrictHandler, DefaultTriplexMode)
					require.NoError(t, err)
					graph := actual.NamedGraph(IRI(iri))
					require.NotNil(t, graph)
					require.Equal(t, collectionNodeSnapshot(baseline.NamedGraph(IRI(iri)).GetIRINodeByFragment("n")), collectionNodeSnapshot(graph.GetIRINodeByFragment("n")))
					require.NoError(t, graph.ForAllIBNodes(func(node IBNode) error {
						return node.ForAll(func(_ int, subject, _ IBNode, object Term) error {
							if subject == node {
								assertCollectionOwner(t, object, graph)
							}
							return nil
						})
					}))
					baseline.Close()
				}
				var encoded bytes.Buffer
				beforeWrite := collectionNodeSnapshot(actual.NamedGraph(IRI(graphA)).GetIRINodeByFragment("n"))
				require.NoError(t, actual.RdfWrite(&encoded, RdfFormatTriG))
				require.Equal(t, beforeWrite, collectionNodeSnapshot(actual.NamedGraph(IRI(graphA)).GetIRINodeByFragment("n")))
				serialized := encoded.String()
				roundTrip, err := RdfRead(bufio.NewReader(&encoded), RdfFormatTriG, StrictHandler, mode)
				require.NoError(t, err)
				require.NoError(t, roundTrip.(*stage).validateTriplexIndexes())
				for _, iri := range []string{graphA, graphB} {
					require.Equal(t, collectionNodeSnapshot(actual.NamedGraph(IRI(iri)).GetIRINodeByFragment("n")), collectionNodeSnapshot(roundTrip.NamedGraph(IRI(iri)).GetIRINodeByFragment("n")), "%s", serialized)
				}
				roundTrip.Close()
			}
		})
	}
}

func assertCollectionOwner(t *testing.T, term Term, graph NamedGraph) {
	t.Helper()
	if term.TermKind() == TermKindTermCollection {
		collection := term.(TermCollection)
		require.Equal(t, graph, collection.(IBNode).OwningGraph())
		for _, member := range collection.Members() {
			assertCollectionOwner(t, member, graph)
		}
	} else if term.TermKind() == TermKindIBNode && term.(IBNode).IsBlankNode() {
		require.Equal(t, graph, term.(IBNode).OwningGraph())
	}
}

func TestTriGDefaultGraphCollectionsKeepTheirOwner(t *testing.T) {
	const namedIRI = IRI("urn:uuid:d816e851-cf30-40fb-bd6d-9d4ed4c4fdbb")
	const input = `@base <urn:uuid:0f12da9a-89d9-46b6-b744-f55fd81a9274> .
@prefix d: <urn:uuid:0f12da9a-89d9-46b6-b744-f55fd81a9274#> .
@prefix b: <urn:uuid:d816e851-cf30-40fb-bd6d-9d4ed4c4fdbb#> .
d:n d:p ((1 2) [ d:label "default" ]) .
<urn:uuid:d816e851-cf30-40fb-bd6d-9d4ed4c4fdbb> { b:n b:p ((3 4) [ b:label "named" ]) . }
d:n d:q ((5 6) [ d:label "default again" ]) .
<urn:uuid:0f12da9a-89d9-46b6-b744-f55fd81a9274#n> d:r (7 8) .
<#n> d:s (9 10) .
d: d:root (11 12) .
`
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		st, err := RdfRead(bufio.NewReader(strings.NewReader(input)), RdfFormatTriG, StrictHandler, mode)
		require.NoError(t, err)
		defer st.Close()
		require.Len(t, st.NamedGraphs(), 2)
		require.NoError(t, st.(*stage).validateTriplexIndexes())
		for _, graph := range st.NamedGraphs() {
			node := graph.GetIRINodeByFragment("n")
			require.NotNil(t, node)
			snapshot := collectionNodeSnapshot(node)
			if graph.IRI() == namedIRI {
				require.Len(t, snapshot, 1)
			} else {
				require.Len(t, snapshot, 4)
				require.Contains(t, collectionNodeSnapshot(graph.GetIRINodeByFragment("")), "urn:uuid:0f12da9a-89d9-46b6-b744-f55fd81a9274#root")
			}
			require.NoError(t, node.ForAll(func(_ int, subject, _ IBNode, object Term) error {
				if subject == node {
					assertCollectionOwner(t, object, graph)
				}
				return nil
			}))
		}
	}
}

func TestTriGCollectionsRejectCrossGraphBlankNodes(t *testing.T) {
	const prefixes = `@prefix a: <urn:uuid:0f12da9a-89d9-46b6-b744-f55fd81a9274#> .
@prefix b: <urn:uuid:d816e851-cf30-40fb-bd6d-9d4ed4c4fdbb#> .
`
	for name, input := range map[string]string{
		"named member": `<urn:uuid:0f12da9a-89d9-46b6-b744-f55fd81a9274> { a:n a:p (_:shared) . _:shared a:label "member" . }
<urn:uuid:d816e851-cf30-40fb-bd6d-9d4ed4c4fdbb> { b:n b:p (_:shared) . }`,
		"named b1": `<urn:uuid:0f12da9a-89d9-46b6-b744-f55fd81a9274> { a:n a:p (_:b1) . _:b1 a:label "member" . }
<urn:uuid:d816e851-cf30-40fb-bd6d-9d4ed4c4fdbb> { b:n b:p (_:b1) . }`,
		"explicit list head": `<urn:uuid:0f12da9a-89d9-46b6-b744-f55fd81a9274> { a:n a:p _:h . _:h <http://www.w3.org/1999/02/22-rdf-syntax-ns#first> 1 ; <http://www.w3.org/1999/02/22-rdf-syntax-ns#rest> <http://www.w3.org/1999/02/22-rdf-syntax-ns#nil> . }
<urn:uuid:d816e851-cf30-40fb-bd6d-9d4ed4c4fdbb> { b:n b:p _:h . }`,
	} {
		t.Run(name, func(t *testing.T) {
			for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
				st, err := RdfRead(bufio.NewReader(strings.NewReader(prefixes+input)), RdfFormatTriG, StrictHandler, mode)
				if st != nil {
					st.Close()
				}
				require.ErrorContains(t, err, ErrBlankNodeInMultipleGraphs.Error())
			}
		})
	}
}

func TestRdfNestedExplicitCollectionsPreserveMemberOrder(t *testing.T) {
	const graphIRI = IRI("urn:uuid:0f12da9a-89d9-46b6-b744-f55fd81a9274")
	const input = `@prefix : <urn:uuid:0f12da9a-89d9-46b6-b744-f55fd81a9274#> .
@prefix rdf: <http://www.w3.org/1999/02/22-rdf-syntax-ns#> .
:n :p _:outer .
_:outer rdf:first _:inner ; rdf:rest ([ :label "middle" ] _:inner) .
_:inner rdf:first :x ; rdf:rest (:x) .
:x :label "x" .
`
	inner := []any{"terms", graphIRI.String() + "#x", graphIRI.String() + "#x"}
	want := map[string][]any{
		graphIRI.String() + "#p": {
			[]any{"terms", inner, map[string][]any{graphIRI.String() + "#label": {`"middle"`}}, inner},
		},
	}
	for _, format := range []RdfFormat{RdfFormatTurtle, RdfFormatTriG} {
		data := input
		if format == RdfFormatTriG {
			data = "<" + graphIRI.String() + "> {\n" + input + "\n}"
		}
		for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
			st, err := RdfRead(bufio.NewReader(strings.NewReader(data)), format, StrictHandler, mode)
			require.NoError(t, err)
			require.NoError(t, st.(*stage).validateTriplexIndexes())
			require.Equal(t, want, collectionNodeSnapshot(st.NamedGraph(graphIRI).GetIRINodeByFragment("n")), "format %v, mode %v", format, mode)
			st.Close()
		}
	}
}

const rdfCollectionTestIRI = IRI("urn:uuid:0f12da9a-89d9-46b6-b744-f55fd81a9274")

func readRdfCollectionFixture(t *testing.T, body string, format RdfFormat, mode TriplexMode) Stage {
	t.Helper()
	data := `@prefix : <urn:uuid:0f12da9a-89d9-46b6-b744-f55fd81a9274#> .
@prefix rdf: <http://www.w3.org/1999/02/22-rdf-syntax-ns#> .
` + body
	if format == RdfFormatTriG {
		data = "<" + rdfCollectionTestIRI.String() + "> {\n" + data + "\n}"
	}
	st, err := RdfRead(bufio.NewReader(strings.NewReader(data)), format, StrictHandler, mode)
	require.NoError(t, err)
	t.Cleanup(st.Close)
	require.Equal(t, mode, st.(*stage).mode)
	require.NoError(t, st.(*stage).validateTriplexIndexes())
	return st
}

func roundTripRdfCollectionFixture(t *testing.T, st Stage, format RdfFormat, mode TriplexMode) Stage {
	t.Helper()
	var encoded bytes.Buffer
	require.NoError(t, st.RdfWrite(&encoded, format))
	actual, err := RdfRead(bufio.NewReader(&encoded), format, StrictHandler, mode)
	require.NoError(t, err)
	t.Cleanup(actual.Close)
	require.Equal(t, mode, actual.(*stage).mode)
	require.NoError(t, actual.(*stage).validateTriplexIndexes())
	return actual
}

func TestRdfUnifiedListForms(t *testing.T) {
	for name, pair := range map[string][2]string{
		"reordered":            {`:n :p (1 3 1) .`, `_:t rdf:rest rdf:nil ; rdf:first 1 . _:m rdf:rest _:t ; rdf:first 3 . _:h rdf:rest _:m ; rdf:first 1 . :n :p _:h .`},
		"nested":               {`:n :p ((1 2) (:a :a) [ :label "member" ]) . :a :label "a" .`, `_:h rdf:first (1 2) ; rdf:rest _:t . _:t rdf:first (:a :a) ; rdf:rest _:u . _:u rdf:first [ :label "member" ] ; rdf:rest rdf:nil . :n :p _:h . :a :label "a" .`},
		"typed literals":       {`:n :p (1 "two" "hello"@en "world"@zh ()) .`, `:n :p _:h . _:h rdf:first 1 ; rdf:rest [ rdf:first "two" ; rdf:rest [ rdf:first "hello"@en ; rdf:rest [ rdf:first "world"@zh ; rdf:rest [ rdf:first rdf:nil ; rdf:rest rdf:nil ] ] ] ] .`},
		"label collision":      {`:n :p ([ :label "anonymous" ] _:b1) . _:b1 :label "labelled" .`, `:n :p _:h . _:h rdf:first [ :label "anonymous" ] ; rdf:rest [ rdf:first _:b1 ; rdf:rest rdf:nil ] . _:b1 :label "labelled" .`},
		"duplicate statements": {`:n :p (1 2) .`, `:n :p _:h . _:h rdf:first 1, 1 ; rdf:rest _:t, _:t . _:t rdf:first 2, 2 ; rdf:rest rdf:nil, rdf:nil .`},
		"duplicate uses":       {`:n :p (1 2) .`, `:n :p _:h, _:h . _:h rdf:first 1 ; rdf:rest (2) .`},
		"language literals":    {`:n :p ("hello"@en "world"@zh) .`, `:n :p _:h . _:h rdf:first "hello"@en ; rdf:rest [ rdf:first "world"@zh ; rdf:rest rdf:nil ] .`},
	} {
		t.Run(name, func(t *testing.T) {
			for _, format := range []RdfFormat{RdfFormatTurtle, RdfFormatTriG} {
				for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
					syntax := readRdfCollectionFixture(t, pair[0], format, mode)
					explicit := readRdfCollectionFixture(t, pair[1], format, mode)
					want := collectionNodeSnapshot(syntax.NamedGraph(rdfCollectionTestIRI).GetIRINodeByFragment("n"))
					require.Equal(t, want, collectionNodeSnapshot(explicit.NamedGraph(rdfCollectionTestIRI).GetIRINodeByFragment("n")))
					for _, st := range []Stage{syntax, explicit} {
						roundTrip := roundTripRdfCollectionFixture(t, st, format, mode)
						require.Equal(t, want, collectionNodeSnapshot(roundTrip.NamedGraph(rdfCollectionTestIRI).GetIRINodeByFragment("n")))
					}
				}
			}
		})
	}
}

func TestRdfUnifiedListMetadataAndSharedHeads(t *testing.T) {
	for _, format := range []RdfFormat{RdfFormatTurtle, RdfFormatTriG} {
		for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
			st := readRdfCollectionFixture(t, `:n :p _:h ; :q _:h . _:h rdf:first 1 ; rdf:rest (2 1) ; :label "metadata" .`, format, mode)
			for _, actual := range []Stage{st, roundTripRdfCollectionFixture(t, st, format, mode)} {
				graph := actual.NamedGraph(rdfCollectionTestIRI)
				node := graph.GetIRINodeByFragment("n")
				p := node.GetObjects(graph.GetIRINodeByFragment("p"))[0]
				q := node.GetObjects(graph.GetIRINodeByFragment("q"))[0]
				require.Same(t, p, q)
				collection := p.(TermCollection)
				require.Equal(t, []Term{IntegerOf(1), IntegerOf(2), IntegerOf(1)}, collection.Members())
				require.Equal(t, []Term{String("metadata")}, collection.(IBNode).GetObjects(graph.GetIRINodeByFragment("label")))
			}
		}
	}
}

func TestRdfUnifiedListsPreserveTailSharingAndIRIs(t *testing.T) {
	const body = `:n :p _:left ; :q _:right ; :r _:tail ; :named :list .
_:left rdf:first :a ; rdf:rest _:tail .
_:right rdf:first :b ; rdf:rest _:tail .
_:tail rdf:first :c ; rdf:rest rdf:nil ; :label "tail" .
:list rdf:first :a ; rdf:rest (:b) .
:user :list :c . :a :label "a" . :b :label "b" . :c :label "c" .`
	for _, format := range []RdfFormat{RdfFormatTurtle, RdfFormatTriG} {
		for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
			st := readRdfCollectionFixture(t, body, format, mode)
			for _, actual := range []Stage{st, roundTripRdfCollectionFixture(t, st, format, mode)} {
				graph := actual.NamedGraph(rdfCollectionTestIRI)
				node := graph.GetIRINodeByFragment("n")
				left := node.GetObjects(graph.GetIRINodeByFragment("p"))[0].(IBNode)
				right := node.GetObjects(graph.GetIRINodeByFragment("q"))[0].(IBNode)
				tail := node.GetObjects(graph.GetIRINodeByFragment("r"))[0].(IBNode)
				require.False(t, left.IsTermCollection())
				require.False(t, right.IsTermCollection())
				require.Equal(t, []Term{tail}, left.GetObjects(rdfRest))
				require.Equal(t, []Term{tail}, right.GetObjects(rdfRest))
				require.Equal(t, []Term{String("tail")}, tail.GetObjects(graph.GetIRINodeByFragment("label")))
				list := graph.GetIRINodeByFragment("list")
				require.NotNil(t, list)
				require.False(t, list.IsTermCollection())
				require.Equal(t, []Term{list}, node.GetObjects(graph.GetIRINodeByFragment("named")))
				require.Equal(t, []Term{graph.GetIRINodeByFragment("c")}, graph.GetIRINodeByFragment("user").GetObjects(list))
			}
		}
	}
}

func TestRdfUnifiedListsPreserveIrregularStructures(t *testing.T) {
	for name, fixture := range map[string]struct {
		body                string
		first, rest         int
		selfFirst, selfRest bool
	}{
		"multiple first": {body: `:n :p _:h . _:h rdf:first 1, 2 ; rdf:rest rdf:nil .`, first: 2, rest: 1},
		"multiple rest":  {body: `:n :p _:h . _:h rdf:first 1 ; rdf:rest rdf:nil, _:t . _:t rdf:first 2 ; rdf:rest rdf:nil .`, first: 1, rest: 2},
		"incomplete":     {body: `:n :p _:h . _:h rdf:first 1 .`, first: 1},
		"non-list rest":  {body: `:n :p _:h . _:h rdf:first 1 ; rdf:rest 2 .`, first: 1, rest: 1},
		"rest cycle":     {body: `:n :p _:h . _:h rdf:first 1 ; rdf:rest _:h .`, first: 1, rest: 1, selfRest: true},
		"nested cycle":   {body: `:n :p _:h . _:h rdf:first _:h ; rdf:rest rdf:nil .`, first: 1, rest: 1, selfFirst: true},
		"typed list":     {body: `:n :p _:h . _:h a rdf:List ; rdf:first 1 ; rdf:rest rdf:nil .`, first: 1, rest: 1},
	} {
		t.Run(name, func(t *testing.T) {
			for _, format := range []RdfFormat{RdfFormatTurtle, RdfFormatTriG} {
				for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
					st := readRdfCollectionFixture(t, fixture.body, format, mode)
					for _, actual := range []Stage{st, roundTripRdfCollectionFixture(t, st, format, mode)} {
						graph := actual.NamedGraph(rdfCollectionTestIRI)
						head := graph.GetIRINodeByFragment("n").GetObjects(graph.GetIRINodeByFragment("p"))[0].(IBNode)
						require.False(t, head.IsTermCollection())
						require.Len(t, head.GetObjects(rdfFirst), fixture.first)
						require.Len(t, head.GetObjects(rdfRest), fixture.rest)
						if fixture.selfFirst {
							require.Equal(t, []Term{head}, head.GetObjects(rdfFirst))
						}
						if fixture.selfRest {
							require.Equal(t, []Term{head}, head.GetObjects(rdfRest))
						}
					}
				}
			}
		})
	}
}

func TestRdfUnifiedListsPreserveOrphans(t *testing.T) {
	for name, fixture := range map[string]struct {
		body  string
		lists int
	}{
		"unused list":                 {`_:h rdf:first 1 ; rdf:rest rdf:nil .`, 1},
		"orphan cycle":                {`_:h rdf:first 1 ; rdf:rest _:t . _:t rdf:first 2 ; rdf:rest _:h .`, 2},
		"cycle through property list": {`_:h rdf:first _:wrapper ; rdf:rest rdf:nil . _:wrapper :link _:h .`, 1},
	} {
		t.Run(name, func(t *testing.T) {
			for _, format := range []RdfFormat{RdfFormatTurtle, RdfFormatTriG} {
				for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
					st := readRdfCollectionFixture(t, fixture.body, format, mode)
					for _, actual := range []Stage{st, roundTripRdfCollectionFixture(t, st, format, mode)} {
						graph := actual.NamedGraphs()[0]
						lists := 0
						_ = graph.ForAllIBNodes(func(node IBNode) error {
							members := node.GetObjects(rdfFirst)
							if node.IsBlankNode() && len(members) > 0 {
								lists++
								// No orphan list or cycle may disappear into an
								// unreferenced LiteralCollection or inline term.
								require.False(t, node.IsTermCollection())
								if name == "cycle through property list" {
									wrapper := members[0].(IBNode)
									link := iriToNodeInStage(IRI(rdfCollectionTestIRI.String()+"#link"), actual)
									objects := wrapper.GetObjects(link)
									require.Len(t, objects, 1)
									require.True(t, objects[0] == node)
								}
							}
							return nil
						})
						require.Equal(t, fixture.lists, lists)
					}
				}
			}
		})
	}
}

func TestRdfUnifiedListSubjects(t *testing.T) {
	for _, body := range []string{`(1 2) :label "head" .`, `_:h rdf:first 1 ; rdf:rest (2) ; :label "head" .`} {
		for _, format := range []RdfFormat{RdfFormatTurtle, RdfFormatTriG} {
			for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
				st := readRdfCollectionFixture(t, "<"+rdfCollectionTestIRI.String()+"> a <http://www.w3.org/2002/07/owl#Ontology> . "+body, format, mode)
				for _, actual := range []Stage{st, roundTripRdfCollectionFixture(t, st, format, mode)} {
					builder := 0
					graph := actual.NamedGraph(rdfCollectionTestIRI)
					_ = graph.ForAllIBNodes(func(node IBNode) error {
						if node.IsTermCollection() {
							builder++
							require.Equal(t, []Term{IntegerOf(1), IntegerOf(2)}, node.(TermCollection).Members())
							require.Equal(t, []Term{String("head")}, node.GetObjects(graph.GetIRINodeByFragment("label")))
						}
						return nil
					})
					require.Equal(t, 1, builder)
				}
			}
		}
	}
}

func TestRdfUnifiedListRecoverHandler(t *testing.T) {
	const input = `@prefix : <urn:uuid:0f12da9a-89d9-46b6-b744-f55fd81a9274#> .
@prefix rdf: <http://www.w3.org/1999/02/22-rdf-syntax-ns#> .
:n :ok (1 2) ; :bad _:h . _:h rdf:first "value"^^:Unsupported ; rdf:rest rdf:nil .`
	for _, format := range []RdfFormat{RdfFormatTurtle, RdfFormatTriG} {
		data := input
		if format == RdfFormatTriG {
			data = "<" + rdfCollectionTestIRI.String() + "> {\n" + data + "\n}"
		}
		for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
			strict, err := RdfRead(bufio.NewReader(strings.NewReader(data)), format, StrictHandler, mode)
			require.ErrorContains(t, err, ErrUnsupportedLiteral.Error())
			require.Equal(t, mode, strict.(*stage).mode)
			require.NoError(t, strict.(*stage).validateTriplexIndexes())
			strict.Close()
			errorsHandled := 0
			st, err := RdfRead(bufio.NewReader(strings.NewReader(data)), format, func(err error) error {
				errorsHandled++
				require.ErrorContains(t, err, ErrUnsupportedLiteral.Error())
				return nil
			}, mode)
			require.NoError(t, err)
			require.Equal(t, 1, errorsHandled)
			t.Cleanup(st.Close)
			require.Equal(t, mode, st.(*stage).mode)
			require.NoError(t, st.(*stage).validateTriplexIndexes())
			graph := st.NamedGraph(rdfCollectionTestIRI)
			node := graph.GetIRINodeByFragment("n")
			require.Equal(t, []any{"literals", "1", "2"}, collectionTermSnapshot(node.GetObjects(graph.GetIRINodeByFragment("ok"))[0]))
			head := node.GetObjects(graph.GetIRINodeByFragment("bad"))[0].(IBNode)
			require.False(t, head.IsTermCollection())
			require.Empty(t, head.GetObjects(rdfFirst))
			require.Len(t, head.GetObjects(rdfRest), 1)
		}
	}
}

func TestRdfUnifiedListsRejectGraphMismatch(t *testing.T) {
	const body = `@prefix rdf: <http://www.w3.org/1999/02/22-rdf-syntax-ns#> .
<urn:uuid:0f12da9a-89d9-46b6-b744-f55fd81a9274> {
<urn:uuid:d816e851-cf30-40fb-bd6d-9d4ed4c4fdbb#n> <urn:uuid:0f12da9a-89d9-46b6-b744-f55fd81a9274#p> _:h .
_:h rdf:first 1 ; rdf:rest rdf:nil .
}`
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		strict, err := RdfRead(bufio.NewReader(strings.NewReader(body)), RdfFormatTriG, StrictHandler, mode)
		require.ErrorContains(t, err, ErrIllegalTripleSubject.Error())
		require.NoError(t, strict.(*stage).validateTriplexIndexes())
		strict.Close()
		st, err := RdfRead(bufio.NewReader(strings.NewReader(body)), RdfFormatTriG, RecoverHandler, mode)
		require.NoError(t, err)
		require.NoError(t, st.(*stage).validateTriplexIndexes())
		// Discarding the invalid use leaves a valid orphan RDF list. Its
		// structural Triples must survive instead of being optimized away.
		blanks := 0
		_ = st.NamedGraph(rdfCollectionTestIRI).ForAllIBNodes(func(node IBNode) error {
			if node.IsBlankNode() {
				blanks++
				require.False(t, node.IsTermCollection())
				require.Equal(t, []Term{IntegerOf(1)}, node.GetObjects(rdfFirst))
				require.Len(t, node.GetObjects(rdfRest), 1)
			}
			return nil
		})
		require.Equal(t, 1, blanks)
		st.Close()
		invalidGraph := `<urn:uuid:0f12da9a-89d9-46b6-b744-f55fd81a9274#graph> { _:h <http://www.w3.org/1999/02/22-rdf-syntax-ns#first> 1 . }`
		st, err = RdfRead(bufio.NewReader(strings.NewReader(invalidGraph)), RdfFormatTriG, StrictHandler, mode)
		require.ErrorContains(t, err, "must not contain a fragment")
		st.Close()
	}
}

func TestTriGUnifiedListsWithImports(t *testing.T) {
	const graphBIRI = IRI("urn:uuid:d816e851-cf30-40fb-bd6d-9d4ed4c4fdbb")
	const input = `@prefix a: <urn:uuid:0f12da9a-89d9-46b6-b744-f55fd81a9274#> .
@prefix b: <urn:uuid:d816e851-cf30-40fb-bd6d-9d4ed4c4fdbb#> .
<urn:uuid:0f12da9a-89d9-46b6-b744-f55fd81a9274> {
<urn:uuid:0f12da9a-89d9-46b6-b744-f55fd81a9274> <http://www.w3.org/2002/07/owl#imports> <urn:uuid:d816e851-cf30-40fb-bd6d-9d4ed4c4fdbb> .
a:n a:p (b:x b:x) . }
<urn:uuid:d816e851-cf30-40fb-bd6d-9d4ed4c4fdbb> { b:x b:p (1 2) . }`
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		st, err := RdfRead(bufio.NewReader(strings.NewReader(input)), RdfFormatTriG, StrictHandler, mode)
		require.NoError(t, err)
		t.Cleanup(st.Close)
		require.NoError(t, st.(*stage).validateTriplexIndexes())
		for _, actual := range []Stage{st, roundTripRdfCollectionFixture(t, st, RdfFormatTriG, mode)} {
			graphA, graphB := actual.NamedGraph(rdfCollectionTestIRI), actual.NamedGraph(graphBIRI)
			require.Len(t, graphA.DirectImports(), 1)
			require.Equal(t, graphBIRI, graphA.DirectImports()[0].IRI())
			require.True(t, graphA.DirectImports()[0] == graphB)
			collection := graphA.GetIRINodeByFragment("n").GetObjects(graphA.GetIRINodeByFragment("p"))[0].(TermCollection)
			members := collection.Members()
			require.Len(t, members, 2)
			require.True(t, members[0] == graphB.GetIRINodeByFragment("x"))
			require.True(t, members[0] == members[1])
			require.NoError(t, actual.(*stage).validateTriplexIndexes())
		}
	}
}

func TestRdfUnifiedListIndexMultiplicity(t *testing.T) {
	for _, format := range []RdfFormat{RdfFormatTurtle, RdfFormatTriG} {
		for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
			st := readRdfCollectionFixture(t, `:n :p (:x :x) . :x :label "x" .`, format, mode)
			graph := st.NamedGraph(rdfCollectionTestIRI)
			node, predicate, member := graph.GetIRINodeByFragment("n"), graph.GetIRINodeByFragment("p"), graph.GetIRINodeByFragment("x")
			predicateEntries := 0
			_ = predicate.ForAll(func(_ int, subject, p IBNode, _ Term) error {
				if subject == node && p == predicate {
					predicateEntries++
				}
				return nil
			})
			wantPredicate := 0
			if mode == DefaultTriplexMode {
				wantPredicate = 1
			}
			require.Equal(t, wantPredicate, predicateEntries, "each maintained Predicate edge is indexed once")
			objectEntries := 0
			_ = member.ForAll(func(_ int, subject, p IBNode, object Term) error {
				if subject.IsTermCollection() && p.Is(rdfFirst) && object == member {
					objectEntries++
				}
				return nil
			})
			wantObjects := 2
			if mode == SubjectTriplexMode {
				wantObjects = 0
			}
			require.Equal(t, wantObjects, objectEntries, "duplicate members retain exactly two Object edges")
		}
	}
}

func BenchmarkRdfSyntacticCollections(b *testing.B) {
	var input strings.Builder
	input.WriteString(
		`@prefix : <urn:uuid:0f12da9a-89d9-46b6-b744-f55fd81a9274#> .
<urn:uuid:0f12da9a-89d9-46b6-b744-f55fd81a9274> a <http://www.w3.org/2002/07/owl#Ontology> .
`)
	for i := 0; i < 500; i++ {
		fmt.Fprintf(&input, ":n%d :p ((1 2 3 2) (:a :a) ()) .\n", i)
	}
	for _, tc := range []struct {
		name string
		mode TriplexMode
	}{
		{"Default", DefaultTriplexMode},
		{"SubjectObject", SubjectObjectTriplexMode},
		{"Subject", SubjectTriplexMode},
	} {
		for _, format := range []RdfFormat{RdfFormatTurtle, RdfFormatTriG} {
			data := input.String()
			name := "Turtle"
			if format == RdfFormatTriG {
				name = "TriG"
				data = "<urn:uuid:0f12da9a-89d9-46b6-b744-f55fd81a9274> {\n" + data + "\n}"
			}
			b.Run(name+"/"+tc.name, func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					st, err := RdfRead(bufio.NewReader(strings.NewReader(data)), format, StrictHandler, tc.mode)
					if err != nil {
						b.Fatal(err)
					}
					st.Close()
				}
			})
		}
	}
}

func BenchmarkRdfExplicitCollections(b *testing.B) {
	for _, size := range []int{500, 2000} {
		var input strings.Builder
		input.WriteString(
			`@prefix : <urn:uuid:0f12da9a-89d9-46b6-b744-f55fd81a9274#> .
@prefix rdf: <http://www.w3.org/1999/02/22-rdf-syntax-ns#> .
`)
		for i := 0; i < size; i++ {
			fmt.Fprintf(&input, ":n%d :p _:h%d . _:h%d rdf:first 1 ; rdf:rest _:t%d . _:t%d rdf:first 2 ; rdf:rest rdf:nil .\n", i, i, i, i, i)
		}
		for _, format := range []RdfFormat{RdfFormatTurtle, RdfFormatTriG} {
			data := input.String()
			name := "Turtle"
			if format == RdfFormatTriG {
				name = "TriG"
				data = "<urn:uuid:0f12da9a-89d9-46b6-b744-f55fd81a9274> {\n" + data + "\n}"
			}
			b.Run(fmt.Sprintf("%s/%d", name, size), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					st, err := RdfRead(bufio.NewReader(strings.NewReader(data)), format, StrictHandler, DefaultTriplexMode)
					if err != nil {
						b.Fatal(err)
					}
					st.Close()
				}
			})
		}
	}
}

func collectionTermSnapshot(term Term) any {
	if term.TermKind() == TermKindIBNode {
		node := term.(IBNode)
		if node.IsBlankNode() {
			return collectionNodeSnapshot(node)
		}
		return node.IRI().String()
	}
	switch value := term.(type) {
	case Literal:
		return termToString(value)
	case LiteralCollection:
		members := []any{"literals"}
		value.ForMembers(func(_ int, member Literal) { members = append(members, collectionTermSnapshot(member)) })
		return members
	case TermCollection:
		members := []any{"terms"}
		for _, member := range value.Members() {
			members = append(members, collectionTermSnapshot(member))
		}
		return members
	default:
		return termToString(term)
	}
}

func collectionNodeSnapshot(node IBNode) map[string][]any {
	result := map[string][]any{}
	_ = node.ForAll(func(_ int, subject, predicate IBNode, object Term) error {
		if subject == node {
			key := predicate.IRI().String()
			result[key] = append(result[key], collectionTermSnapshot(object))
		}
		return nil
	})
	return result
}
