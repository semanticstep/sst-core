// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStage_NamedGraphIDs(t *testing.T) {
	type fields struct {
		testStage stage
	}
	u := uuid.MustParse
	tests := []struct {
		name   string
		fields fields
		want   []uuid.UUID
	}{
		{
			name: "no imports",
			fields: fields{
				testStage: stage{
					localGraphs: map[uuid.UUID]*namedGraph{
						uuid.MustParse("e00b52a1-9831-4b0f-be50-fd121187708d"): {
							id: uuid.MustParse("e00b52a1-9831-4b0f-be50-fd121187708d"),
						},
					},
					referencedGraphs: map[string]*namedGraph{},
				},
			},
			want: []uuid.UUID{u("e00b52a1-9831-4b0f-be50-fd121187708d")},
		},
		{
			name: "single import",
			fields: fields{
				testStage: stage{
					localGraphs: map[uuid.UUID]*namedGraph{
						uuid.MustParse("c8a6c627-a886-439a-8f0c-dd78e1c1bbd8"): {
							id: uuid.MustParse("c8a6c627-a886-439a-8f0c-dd78e1c1bbd8"),
						},
						uuid.MustParse("fa5741c3-fef3-4d5d-a7e1-ed853a535dea"): {
							id: uuid.MustParse("fa5741c3-fef3-4d5d-a7e1-ed853a535dea"),
						},
					},
					referencedGraphs: map[string]*namedGraph{},
				},
			},
			want: []uuid.UUID{u("c8a6c627-a886-439a-8f0c-dd78e1c1bbd8"), u("fa5741c3-fef3-4d5d-a7e1-ed853a535dea")},
		},
		{
			name: "2 nesting levels",
			fields: fields{
				testStage: stage{
					localGraphs: map[uuid.UUID]*namedGraph{
						uuid.MustParse("6a353684-175e-4f83-bec9-259f7b39ab24"): {
							id: uuid.MustParse("6a353684-175e-4f83-bec9-259f7b39ab24"),
						},
						uuid.MustParse("193d7489-b725-4a18-9094-be296e15872d"): {
							id: uuid.MustParse("193d7489-b725-4a18-9094-be296e15872d"),
						},
						uuid.MustParse("e0fd0b19-3cd7-414a-945a-f9cd899d732f"): {
							id: uuid.MustParse("e0fd0b19-3cd7-414a-945a-f9cd899d732f"),
						},
					},
					referencedGraphs: map[string]*namedGraph{},
				},
			},
			want: []uuid.UUID{u("6a353684-175e-4f83-bec9-259f7b39ab24"), u("193d7489-b725-4a18-9094-be296e15872d"), u("e0fd0b19-3cd7-414a-945a-f9cd899d732f")},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := tt.fields.testStage
			var ids []uuid.UUID
			for _, v := range s.NamedGraphs() {
				ids = append(ids, v.ID())
			}
			assert.True(t, compareUUIDSlicesUnordered(tt.want, ids))
		})
	}
}

func TestStageCloseInvalidatesCompleteStage(t *testing.T) {
	st := OpenStage(DefaultTriplexMode).(*stage)
	local := st.CreateNamedGraph(IRI("urn:uuid:4fd2aa3f-7eac-4de0-b78e-47cb1cd06a1f")).(*namedGraph)
	localNode := local.CreateIRINode("local")
	referenced := st.referencedGraphByURI("urn:uuid:7987db42-bfa2-49db-b10d-a0bdaf81420d")
	referencedNode := referenced.GetIRINodeByFragment("")

	local.flags.modified = false

	require.NotPanics(t, st.Close)
	assert.False(t, st.IsValid())
	assert.False(t, local.IsValid())
	assert.False(t, referenced.IsValid())
	assert.False(t, localNode.IsValid())
	assert.False(t, referencedNode.IsValid())
	assert.False(t, local.flags.modified)
	assert.Nil(t, st.localGraphs)
	assert.Nil(t, st.referencedGraphs)
	assert.Nil(t, local.stringNodes)
	assert.Nil(t, referenced.stringNodes)

	require.NotPanics(t, st.Close)
}

func TestStageRetainsAndAppliesTriplexMode(t *testing.T) {
	st := OpenStage(DefaultTriplexMode).(*stage)
	require.Equal(t, DefaultTriplexMode, st.mode)

	local := st.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000001")).(*namedGraph)
	referenced := st.referencedGraphByURI("urn:uuid:15550000-0000-0000-0000-000000000002")

	predicate, err := referenced.createIRIStringNode("predicate")
	require.NoError(t, err)
	subject := local.CreateIRINode("subject").(*ibNode)
	object := local.CreateIRINode("object").(*ibNode)
	subject.AddStatement(predicate, object)

	require.True(t, hasTriplex(predicate, triplex{p: subject, t: &object.typedResource}, predicateTriplexKind))
	require.NoError(t, st.validateTriplexIndexes())
}

func TestSubjectObjectTriplexModeDoesNotTrackPredicates(t *testing.T) {
	st := OpenStage(SubjectObjectTriplexMode).(*stage)
	local := st.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000011")).(*namedGraph)
	referenced := st.referencedGraphByURI("urn:uuid:15550000-0000-0000-0000-000000000012")
	predicate, err := referenced.createIRIStringNode("predicate")
	require.NoError(t, err)
	subject := local.CreateIRINode("subject").(*ibNode)
	object := local.CreateIRINode("object").(*ibNode)

	subject.AddStatement(predicate, object)

	require.True(t, hasTriplex(subject, triplex{p: predicate, t: &object.typedResource}, subjectTriplexKind))
	require.True(t, hasTriplex(object, triplex{p: predicate, t: &subject.typedResource}, objectTriplexKind))
	require.False(t, hasTriplex(predicate, triplex{p: subject, t: &object.typedResource}, predicateTriplexKind))
	require.NoError(t, st.validateTriplexIndexes())
}

func TestSubjectTriplexModeDoesNotTrackDerivedTriplexes(t *testing.T) {
	st := OpenStage(SubjectTriplexMode).(*stage)
	graph := st.CreateNamedGraph(IRI("urn:test:subject-only")).(*namedGraph)
	subject := graph.CreateIRINode("subject").(*ibNode)
	predicate := graph.CreateIRINode("predicate").(*ibNode)
	object := graph.CreateIRINode("object").(*ibNode)

	require.NoError(t, subject.addTriple(predicate, object, false, 0))
	require.True(t, hasTriplex(subject, triplex{p: predicate, t: &object.typedResource}, subjectTriplexKind))
	require.False(t, hasTriplex(object, triplex{p: predicate, t: &subject.typedResource}, objectTriplexKind))
	require.False(t, hasTriplex(predicate, triplex{p: subject, t: &object.typedResource}, predicateTriplexKind))
	require.NoError(t, st.validateTriplexIndexes())

	subject.DeleteTriples()
	require.NoError(t, st.validateTriplexIndexes())
}

func assertTriplexModeIndexes(
	t *testing.T,
	graph NamedGraph,
	wantObjectTriplex, wantPredicateTriplex bool,
) {
	t.Helper()

	subject := graph.GetIRINodeByFragment("subject").(*ibNode)
	predicate := graph.GetIRINodeByFragment("predicate").(*ibNode)
	object := graph.GetIRINodeByFragment("object").(*ibNode)
	require.True(t, subject.CheckTriple(predicate, object))
	require.Equal(t, wantObjectTriplex, hasTriplex(object,
		triplex{p: predicate, t: &subject.typedResource}, objectTriplexKind))
	require.Equal(t, wantPredicateTriplex, hasTriplex(predicate,
		triplex{p: subject, t: &object.typedResource}, predicateTriplexKind))
	require.NoError(t, graph.Stage().(*stage).validateTriplexIndexes())
}

func TestSstReadAppliesTriplexMode(t *testing.T) {
	const graphIRI = IRI("urn:uuid:15550000-0000-0000-0000-000000000041")
	sourceStage := OpenStage(DefaultTriplexMode)
	source := sourceStage.CreateNamedGraph(graphIRI)
	predicate := source.CreateIRINode("predicate")
	subject := source.CreateIRINode("subject")
	object := source.CreateIRINode("object")
	subject.AddStatement(predicate, object)

	var encoded bytes.Buffer
	require.NoError(t, source.SstWrite(&encoded))

	tests := []struct {
		name                 string
		mode                 TriplexMode
		wantObjectTriplex    bool
		wantPredicateTriplex bool
	}{
		{"Default", DefaultTriplexMode, true, true},
		{"SubjectObject", SubjectObjectTriplexMode, true, false},
		{"Subject", SubjectTriplexMode, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			graph, err := SstRead(bufio.NewReader(bytes.NewReader(encoded.Bytes())), tt.mode)
			require.NoError(t, err)
			assertTriplexModeIndexes(t, graph, tt.wantObjectTriplex, tt.wantPredicateTriplex)
		})
	}
}

func TestRdfReadAppliesTriplexMode(t *testing.T) {
	const graphIRI = IRI("urn:uuid:15550000-0000-0000-0000-000000000042")
	turtle := `<urn:uuid:15550000-0000-0000-0000-000000000042> a <http://www.w3.org/2002/07/owl#Ontology> .
<urn:uuid:15550000-0000-0000-0000-000000000042#subject>
    <urn:uuid:15550000-0000-0000-0000-000000000042#predicate>
    <urn:uuid:15550000-0000-0000-0000-000000000042#object> .`

	tests := []struct {
		name                 string
		mode                 TriplexMode
		wantObjectTriplex    bool
		wantPredicateTriplex bool
	}{
		{"Default", DefaultTriplexMode, true, true},
		{"SubjectObject", SubjectObjectTriplexMode, true, false},
		{"Subject", SubjectTriplexMode, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st, err := RdfRead(bufio.NewReader(strings.NewReader(turtle)), RdfFormatTurtle, StrictHandler, tt.mode)
			require.NoError(t, err)
			graph := st.NamedGraph(graphIRI)
			require.NotNil(t, graph)
			assertTriplexModeIndexes(t, graph, tt.wantObjectTriplex, tt.wantPredicateTriplex)
		})
	}
}

func TestDeleteNodeRemovesOnlyReferencingStatementsInEveryTriplexMode(t *testing.T) {
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		t.Run(fmt.Sprintf("mode-%d", mode), func(t *testing.T) {
			st := OpenStage(mode).(*stage)
			graph := st.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000043"))
			predicate := graph.CreateIRINode("predicate")
			target := graph.CreateIRINode("target")
			unrelatedPredicate := graph.CreateIRINode("unrelated-predicate")
			unrelatedObject := graph.CreateIRINode("unrelated-object")
			subjectWithTargetObject := graph.CreateIRINode("subject-object")
			subjectWithTargetPredicate := graph.CreateIRINode("subject-predicate")
			subjectWithTargetObject.AddStatement(predicate, target)
			subjectWithTargetObject.AddStatement(unrelatedPredicate, unrelatedObject)
			subjectWithTargetPredicate.AddStatement(target, String("value"))
			subjectWithTargetPredicate.AddStatement(unrelatedPredicate, String("unrelated"))

			target.Delete()

			require.False(t, target.IsValid())
			require.Equal(t, 1, subjectWithTargetObject.TripleCount())
			require.Equal(t, 1, subjectWithTargetPredicate.TripleCount())
			require.True(t, subjectWithTargetObject.CheckTriple(unrelatedPredicate, unrelatedObject))
			require.True(t, subjectWithTargetPredicate.CheckTriple(unrelatedPredicate, String("unrelated")))
			require.NoError(t, st.validateTriplexIndexes())
		})
	}
}

func TestDeleteNodeRemovesCrossNamedGraphReferencesInEveryTriplexMode(t *testing.T) {
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		t.Run(fmt.Sprintf("mode-%d", mode), func(t *testing.T) {
			st := OpenStage(mode).(*stage)
			sourceGraph := st.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000044"))
			targetGraph := st.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000045"))
			require.NoError(t, sourceGraph.AddImport(targetGraph))

			predicate := targetGraph.CreateIRINode("predicate")
			target := targetGraph.CreateIRINode("target")
			survivor := targetGraph.CreateIRINode("survivor")
			subject := sourceGraph.CreateIRINode("subject")
			subject.AddStatement(predicate, target)
			subject.AddStatement(predicate, survivor)

			target.Delete()

			require.False(t, target.IsValid())
			require.Equal(t, 1, subject.TripleCount())
			require.True(t, subject.CheckTriple(predicate, survivor))
			require.NoError(t, st.validateTriplexIndexes())
		})
	}
}

func TestDeleteSelfReferencingNodeInEveryTriplexMode(t *testing.T) {
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		t.Run(fmt.Sprintf("mode-%d", mode), func(t *testing.T) {
			st := OpenStage(mode).(*stage)
			graph := st.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000046"))
			predicate := graph.CreateIRINode("predicate")
			target := graph.CreateIRINode("target")
			other := graph.CreateIRINode("other")
			target.AddStatement(predicate, target)
			target.AddStatement(predicate, other)
			other.AddStatement(predicate, target)

			target.Delete()

			require.False(t, target.IsValid())
			require.Zero(t, other.TripleCount())
			require.NoError(t, st.validateTriplexIndexes())
		})
	}
}

func TestDeleteCollectionMemberInEveryTriplexMode(t *testing.T) {
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		t.Run(fmt.Sprintf("mode-%d", mode), func(t *testing.T) {
			st := OpenStage(mode).(*stage)
			graph := st.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000047"))
			target := graph.CreateIRINode("target")
			survivor := graph.CreateIRINode("survivor")
			collection := graph.CreateCollection(target, survivor)

			target.Delete()

			require.False(t, target.IsValid())
			require.Equal(t, []Term{survivor}, collection.Members())
			require.NoError(t, st.validateTriplexIndexes())
		})
	}
}

func TestDeleteNodeUsedInMultipleTriplePositions(t *testing.T) {
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		t.Run(fmt.Sprintf("mode-%d", mode), func(t *testing.T) {
			st := OpenStage(mode).(*stage)
			graph := st.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000048"))
			target := graph.CreateIRINode("target")
			otherSubject := graph.CreateIRINode("other-subject")
			survivingSubject := graph.CreateIRINode("surviving-subject")
			survivingPredicate := graph.CreateIRINode("surviving-predicate")
			survivingObject := graph.CreateIRINode("surviving-object")

			target.AddStatement(target, target)
			otherSubject.AddStatement(target, target)
			target.AddStatement(survivingPredicate, survivingObject)
			survivingSubject.AddStatement(survivingPredicate, survivingObject)

			target.Delete()

			require.False(t, target.IsValid())
			require.Zero(t, otherSubject.TripleCount())
			require.Equal(t, 1, survivingSubject.TripleCount())
			require.True(t, survivingSubject.CheckTriple(survivingPredicate, survivingObject))
			require.NoError(t, st.validateTriplexIndexes())
		})
	}
}

func TestDeleteNodeFromCyclePreservesUnrelatedEdges(t *testing.T) {
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		t.Run(fmt.Sprintf("mode-%d", mode), func(t *testing.T) {
			st := OpenStage(mode).(*stage)
			graph := st.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000049"))
			p := graph.CreateIRINode("p")
			q := graph.CreateIRINode("q")
			a := graph.CreateIRINode("a")
			b := graph.CreateIRINode("b")
			c := graph.CreateIRINode("c")
			d := graph.CreateIRINode("d")
			a.AddStatement(p, b)
			b.AddStatement(p, c)
			c.AddStatement(p, a)
			c.AddStatement(q, d)

			b.Delete()

			require.False(t, b.IsValid())
			require.Empty(t, a.GetObjects(p))
			require.Equal(t, 2, c.TripleCount())
			require.True(t, c.CheckTriple(p, a))
			require.True(t, c.CheckTriple(q, d))
			require.NoError(t, st.validateTriplexIndexes())
		})
	}
}

func TestDeleteRepeatedAndNestedCollectionMember(t *testing.T) {
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		t.Run(fmt.Sprintf("mode-%d", mode), func(t *testing.T) {
			st := OpenStage(mode).(*stage)
			graph := st.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000050"))
			target := graph.CreateIRINode("target")
			firstSurvivor := graph.CreateIRINode("first-survivor")
			secondSurvivor := graph.CreateIRINode("second-survivor")
			inner := graph.CreateCollection(target, firstSurvivor, target, secondSurvivor)
			outerMember := graph.CreateIRINode("outer-member")
			outer := graph.CreateCollection(outerMember, inner)

			target.Delete()

			require.False(t, target.IsValid())
			require.Equal(t, []Term{firstSurvivor, secondSurvivor}, inner.Members())
			require.Equal(t, []Term{outerMember, inner}, outer.Members())
			require.NoError(t, st.validateTriplexIndexes())
		})
	}
}

func TestDeleteResultRoundTripsThroughSstInEveryTriplexMode(t *testing.T) {
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		t.Run(fmt.Sprintf("mode-%d", mode), func(t *testing.T) {
			const graphIRI = IRI("urn:uuid:15550000-0000-0000-0000-000000000051")
			st := OpenStage(mode).(*stage)
			graph := st.CreateNamedGraph(graphIRI)
			predicate := graph.CreateIRINode("predicate")
			target := graph.CreateIRINode("target")
			subject := graph.CreateIRINode("subject")
			survivor := graph.CreateIRINode("survivor")
			subject.AddStatement(predicate, target)
			subject.AddStatement(predicate, survivor)
			target.Delete()

			var encoded bytes.Buffer
			require.NoError(t, graph.SstWrite(&encoded))
			readGraph, err := SstRead(bufio.NewReader(bytes.NewReader(encoded.Bytes())), mode)
			require.NoError(t, err)
			require.Nil(t, readGraph.GetIRINodeByFragment("target"))
			readSubject := readGraph.GetIRINodeByFragment("subject")
			readPredicate := readGraph.GetIRINodeByFragment("predicate")
			readSurvivor := readGraph.GetIRINodeByFragment("survivor")
			require.True(t, readSubject.CheckTriple(readPredicate, readSurvivor))
			require.NoError(t, readGraph.Stage().(*stage).validateTriplexIndexes())
		})
	}
}

func TestDeleteProducesSameRdfInEveryTriplexMode(t *testing.T) {
	writeResult := func(t *testing.T, mode TriplexMode) string {
		t.Helper()
		st := OpenStage(mode).(*stage)
		graph := st.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000052"))
		p := graph.CreateIRINode("p")
		q := graph.CreateIRINode("q")
		a := graph.CreateIRINode("a")
		b := graph.CreateIRINode("b")
		c := graph.CreateIRINode("c")
		d := graph.CreateIRINode("d")
		a.AddStatement(p, b)
		b.AddStatement(p, c)
		c.AddStatement(p, a)
		c.AddStatement(q, d)
		b.Delete()

		var output bytes.Buffer
		require.NoError(t, graph.RdfWrite(&output, RdfFormatTurtle))
		return output.String()
	}

	want := writeResult(t, DefaultTriplexMode)
	require.Equal(t, want, writeResult(t, SubjectObjectTriplexMode))
	require.Equal(t, want, writeResult(t, SubjectTriplexMode))
}

func TestForDeletePreservesUnselectedStatementsInEveryTriplexMode(t *testing.T) {
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		t.Run(fmt.Sprintf("mode-%d", mode), func(t *testing.T) {
			st := OpenStage(mode).(*stage)
			graph := st.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000053"))
			deletePredicate := graph.CreateIRINode("delete-predicate")
			keepPredicate := graph.CreateIRINode("keep-predicate")
			deleteObject := graph.CreateIRINode("delete-object")
			keepObject := graph.CreateIRINode("keep-object")
			subject := graph.CreateIRINode("subject")
			subject.AddStatement(deletePredicate, deleteObject)
			subject.AddStatement(deletePredicate, String("delete-literal"))
			subject.AddStatement(keepPredicate, keepObject)

			subject.ForDelete(func(_ int, _ IBNode, predicate IBNode, _ Term) bool {
				return predicate == deletePredicate
			})

			require.True(t, subject.IsValid())
			require.Empty(t, subject.GetObjects(deletePredicate))
			require.Equal(t, []Term{keepObject}, subject.GetObjects(keepPredicate))
			require.NoError(t, st.validateTriplexIndexes())
		})
	}
}

func TestDeleteTriplesKeepsNodeAndIncomingReferencesInEveryTriplexMode(t *testing.T) {
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		t.Run(fmt.Sprintf("mode-%d", mode), func(t *testing.T) {
			st := OpenStage(mode).(*stage)
			graph := st.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000054"))
			predicate := graph.CreateIRINode("predicate")
			subject := graph.CreateIRINode("subject")
			object := graph.CreateIRINode("object")
			incomingSubject := graph.CreateIRINode("incoming-subject")
			subject.AddStatement(predicate, object)
			subject.AddStatement(predicate, String("literal"))
			incomingSubject.AddStatement(predicate, subject)

			subject.DeleteTriples()

			require.True(t, subject.IsValid())
			require.Empty(t, subject.GetObjects(predicate))
			require.True(t, incomingSubject.CheckTriple(predicate, subject))
			require.NoError(t, st.validateTriplexIndexes())
		})
	}
}

func TestSetCollectionMembersMaintainsIndexesInEveryTriplexMode(t *testing.T) {
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		t.Run(fmt.Sprintf("mode-%d", mode), func(t *testing.T) {
			st := OpenStage(mode).(*stage)
			graph := st.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000055"))
			removed := graph.CreateIRINode("removed")
			first := graph.CreateIRINode("first")
			second := graph.CreateIRINode("second")
			nested := graph.CreateCollection(removed, first)
			collection := graph.CreateCollection(removed, first, removed, nested)

			collection.SetMembers(second, nested, second)

			require.Equal(t, []Term{second, nested, second}, collection.Members())
			require.Equal(t, []Term{removed, first}, nested.Members())
			require.NoError(t, st.validateTriplexIndexes())

			var encoded bytes.Buffer
			require.NoError(t, graph.SstWrite(&encoded))
			_, err := SstRead(bufio.NewReader(bytes.NewReader(encoded.Bytes())), mode)
			require.NoError(t, err)
		})
	}
}

func TestMoveAndMergeNormalizesPredicateTriplexesToDestinationMode(t *testing.T) {
	tests := []struct {
		name                 string
		fromMode             TriplexMode
		toMode               TriplexMode
		wantObjectTriplex    bool
		wantPredicateTriplex bool
	}{
		{
			name:                 "build predicate Triplexes for the destination",
			fromMode:             SubjectObjectTriplexMode,
			toMode:               DefaultTriplexMode,
			wantObjectTriplex:    true,
			wantPredicateTriplex: true,
		},
		{
			name:                 "remove predicate Triplexes not used by the destination",
			fromMode:             DefaultTriplexMode,
			toMode:               SubjectObjectTriplexMode,
			wantObjectTriplex:    true,
			wantPredicateTriplex: false,
		},
		{
			name:                 "build derived Triplexes from subject-only source",
			fromMode:             SubjectTriplexMode,
			toMode:               DefaultTriplexMode,
			wantObjectTriplex:    true,
			wantPredicateTriplex: true,
		},
		{
			name:                 "remove derived Triplexes for subject-only destination",
			fromMode:             DefaultTriplexMode,
			toMode:               SubjectTriplexMode,
			wantObjectTriplex:    false,
			wantPredicateTriplex: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			graphIRI := IRI("urn:uuid:15550000-0000-0000-0000-000000000021")
			from := OpenStage(tt.fromMode).(*stage)
			fromGraph := from.CreateNamedGraph(graphIRI)
			predicate := fromGraph.CreateIRINode("predicate")
			subject := fromGraph.CreateIRINode("subject")
			object := fromGraph.CreateIRINode("object")
			subject.AddStatement(predicate, object)

			to := OpenStage(tt.toMode).(*stage)
			_, err := to.MoveAndMerge(context.Background(), from)
			require.NoError(t, err)

			merged := to.NamedGraph(graphIRI)
			require.NotNil(t, merged)
			mergedPredicate := merged.GetIRINodeByFragment("predicate").(*ibNode)
			mergedSubject := merged.GetIRINodeByFragment("subject").(*ibNode)
			mergedObject := merged.GetIRINodeByFragment("object").(*ibNode)
			require.Equal(t, tt.wantPredicateTriplex, hasTriplex(mergedPredicate,
				triplex{p: mergedSubject, t: &mergedObject.typedResource}, predicateTriplexKind))
			require.Equal(t, tt.wantObjectTriplex, hasTriplex(mergedObject,
				triplex{p: mergedPredicate, t: &mergedSubject.typedResource}, objectTriplexKind))
			require.NoError(t, to.validateTriplexIndexes())
		})
	}
}

func TestMoveAndMergeDifferentModesMergesExistingNamedGraph(t *testing.T) {
	tests := []struct {
		name                 string
		fromMode             TriplexMode
		toMode               TriplexMode
		wantObjectTriplex    bool
		wantPredicateTriplex bool
	}{
		{
			name:                 "SubjectObject into Default",
			fromMode:             SubjectObjectTriplexMode,
			toMode:               DefaultTriplexMode,
			wantObjectTriplex:    true,
			wantPredicateTriplex: true,
		},
		{
			name:                 "Default into SubjectObject",
			fromMode:             DefaultTriplexMode,
			toMode:               SubjectObjectTriplexMode,
			wantObjectTriplex:    true,
			wantPredicateTriplex: false,
		},
		{
			name:                 "SubjectOnly into Default",
			fromMode:             SubjectTriplexMode,
			toMode:               DefaultTriplexMode,
			wantObjectTriplex:    true,
			wantPredicateTriplex: true,
		},
		{
			name:                 "Default into SubjectOnly",
			fromMode:             DefaultTriplexMode,
			toMode:               SubjectTriplexMode,
			wantObjectTriplex:    false,
			wantPredicateTriplex: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			graphIRI := IRI("urn:uuid:15550000-0000-0000-0000-000000000031")
			to := OpenStage(tt.toMode).(*stage)
			toGraph := to.CreateNamedGraph(graphIRI)
			toPredicate := toGraph.CreateIRINode("predicate")
			toSubject := toGraph.CreateIRINode("subject")
			toObject := toGraph.CreateIRINode("to-object")
			toSubject.AddStatement(toPredicate, toObject)

			from := OpenStage(tt.fromMode).(*stage)
			fromGraph := from.CreateNamedGraph(graphIRI)
			fromPredicate := fromGraph.CreateIRINode("predicate")
			fromSubject := fromGraph.CreateIRINode("subject")
			fromObject := fromGraph.CreateIRINode("from-object")
			fromSubject.AddStatement(fromPredicate, fromObject)

			_, err := to.MoveAndMerge(context.Background(), from)
			require.NoError(t, err)

			merged := to.NamedGraph(graphIRI)
			mergedPredicate := merged.GetIRINodeByFragment("predicate").(*ibNode)
			mergedSubject := merged.GetIRINodeByFragment("subject").(*ibNode)
			mergedToObject := merged.GetIRINodeByFragment("to-object").(*ibNode)
			mergedFromObject := merged.GetIRINodeByFragment("from-object").(*ibNode)
			require.True(t, mergedSubject.CheckTriple(mergedPredicate, mergedToObject))
			require.True(t, mergedSubject.CheckTriple(mergedPredicate, mergedFromObject))
			require.Equal(t, tt.wantPredicateTriplex, hasTriplex(mergedPredicate,
				triplex{p: mergedSubject, t: &mergedToObject.typedResource}, predicateTriplexKind))
			require.Equal(t, tt.wantPredicateTriplex, hasTriplex(mergedPredicate,
				triplex{p: mergedSubject, t: &mergedFromObject.typedResource}, predicateTriplexKind))
			require.Equal(t, tt.wantObjectTriplex, hasTriplex(mergedToObject,
				triplex{p: mergedPredicate, t: &mergedSubject.typedResource}, objectTriplexKind))
			require.Equal(t, tt.wantObjectTriplex, hasTriplex(mergedFromObject,
				triplex{p: mergedPredicate, t: &mergedSubject.typedResource}, objectTriplexKind))
			require.NoError(t, to.validateTriplexIndexes())
		})
	}
}

func TestUnsupportedTriplexModeIsRejected(t *testing.T) {
	unsupported := TriplexMode(999)
	require.Nil(t, OpenStage(unsupported))

	_, err := SstRead(bufio.NewReader(bytes.NewReader(nil)), unsupported)
	require.ErrorIs(t, err, ErrUnsupportedTriplexMode)

	_, err = RdfRead(bufio.NewReader(bytes.NewReader(nil)), RdfFormatTurtle, StrictHandler, unsupported)
	require.ErrorIs(t, err, ErrUnsupportedTriplexMode)

	_, err = SstReadDiff(unsupported, nil, nil)
	require.ErrorIs(t, err, ErrUnsupportedTriplexMode)
}

func TestStageMoveAndMergeRebuildsReciprocalTriplexes(t *testing.T) {
	const (
		sharedIRI = IRI("urn:uuid:40000000-0000-0000-0000-000000000001")
		graphAIRI = IRI("urn:uuid:40000000-0000-0000-0000-000000000002")
		graphBIRI = IRI("urn:uuid:40000000-0000-0000-0000-000000000003")
	)

	createSharedGraph := func(st Stage) (NamedGraph, IBNode, IBNode) {
		shared := st.CreateNamedGraph(sharedIRI)
		predicate := shared.CreateIRINode("predicate")
		object := shared.CreateIRINode("object")
		object.AddStatement(predicate, String("shared"))
		return shared, predicate, object
	}

	to := OpenStage(DefaultTriplexMode).(*stage)
	sharedTo, predicateTo, objectTo := createSharedGraph(to)
	graphA := to.CreateNamedGraph(graphAIRI)
	graphA.CreateIRINode("subjectA").AddStatement(predicateTo, objectTo)
	require.NoError(t, graphA.AddImport(sharedTo))

	from := OpenStage(DefaultTriplexMode).(*stage)
	sharedFrom, predicateFrom, objectFrom := createSharedGraph(from)
	graphB := from.CreateNamedGraph(graphBIRI)
	graphB.CreateIRINode("subjectB").AddStatement(predicateFrom, objectFrom)
	require.NoError(t, graphB.AddImport(sharedFrom))

	require.NoError(t, to.validateTriplexIndexes())
	require.NoError(t, from.validateTriplexIndexes())

	_, err := to.MoveAndMerge(context.Background(), from)
	require.NoError(t, err)
	assert.False(t, from.IsValid())
	require.NoError(t, to.validateTriplexIndexes())

	mergedB := to.NamedGraph(graphBIRI)
	require.NotNil(t, mergedB)
	mergedSubjectB := mergedB.GetIRINodeByFragment("subjectB")
	mergedShared := to.NamedGraph(sharedIRI)
	require.NotNil(t, mergedShared)
	mergedPredicate := mergedShared.GetIRINodeByFragment("predicate")
	mergedObject := mergedShared.GetIRINodeByFragment("object")
	assert.True(t, mergedSubjectB.CheckTriple(mergedPredicate, mergedObject))
}

func TestStageMoveAndMergeIgnoresSourceDerivedTriplexes(t *testing.T) {
	to := OpenStage(DefaultTriplexMode).(*stage)
	to.CreateNamedGraph(IRI("urn:uuid:40000000-0000-0000-0000-000000000008"))

	from := OpenStage(DefaultTriplexMode).(*stage)
	graph := from.CreateNamedGraph(IRI("urn:uuid:40000000-0000-0000-0000-000000000009"))
	subject := graph.CreateIRINode("subject").(*ibNode)
	predicate := graph.CreateIRINode("predicate").(*ibNode)
	object := graph.CreateIRINode("object").(*ibNode)
	subject.AddStatement(predicate, object)

	// This derived entry has no backing Subject Triple. MoveAndMerge must not
	// treat it as RDF data or carry it into the destination Stage.
	addTriplexAtOrAfter(object, 0, triplex{p: predicate, t: &predicate.typedResource}, objectTriplexKind)
	require.Error(t, from.validateTriplexIndexes())

	_, err := to.MoveAndMerge(context.Background(), from)
	require.NoError(t, err)
	require.NoError(t, to.validateTriplexIndexes())

	merged := to.NamedGraph(graph.IRI())
	mergedObject := merged.GetIRINodeByFragment("object").(*ibNode)
	assert.False(t, hasTriplex(mergedObject,
		triplex{p: predicate, t: &predicate.typedResource}, objectTriplexKind))
}

func TestStageMoveAndMergeCanonicalizesTypeOf(t *testing.T) {
	const graphIRI = IRI("urn:uuid:40000000-0000-0000-0000-000000000010")

	to := OpenStage(DefaultTriplexMode).(*stage)
	toGraph := to.CreateNamedGraph(graphIRI)
	toGraph.CreateIRINode("subject")
	canonicalType := toGraph.CreateIRINode("class").(*ibNode)

	from := OpenStage(DefaultTriplexMode).(*stage)
	fromGraph := from.CreateNamedGraph(graphIRI)
	fromSubject := fromGraph.CreateIRINode("subject").(*ibNode)
	fromType := fromGraph.CreateIRINode("class").(*ibNode)
	fromSubject.AddStatement(rdfType, fromType)
	fromSubject.typeOf = fromType

	_, err := to.MoveAndMerge(context.Background(), from)
	require.NoError(t, err)

	mergedSubject := to.NamedGraph(graphIRI).GetIRINodeByFragment("subject").(*ibNode)
	assert.Same(t, canonicalType, mergedSubject.typeOf)
	require.NoError(t, to.validateTriplexIndexes())
}

func TestStageMoveAndMergeDeduplicatesCanonicalSubjectTriplexes(t *testing.T) {
	const graphIRI = IRI("urn:uuid:40000000-0000-0000-0000-000000000011")

	createGraph := func(st *stage) {
		graph := st.CreateNamedGraph(graphIRI)
		subject := graph.CreateIRINode("subject")
		predicate := graph.CreateIRINode("predicate")
		object := graph.CreateIRINode("object")
		subject.AddStatement(predicate, object)
	}

	to := OpenStage(DefaultTriplexMode).(*stage)
	createGraph(to)
	from := OpenStage(DefaultTriplexMode).(*stage)
	createGraph(from)

	_, err := to.MoveAndMerge(context.Background(), from)
	require.NoError(t, err)

	mergedSubject := to.NamedGraph(graphIRI).GetIRINodeByFragment("subject").(*ibNode)
	subjectTriplexCount := 0
	require.NoError(t, mergedSubject.forAllTriplexes(func(_ int, tx triplex, kind triplexKind) (triplex, error) {
		if kind == subjectTriplexKind {
			subjectTriplexCount++
		}
		return tx, nil
	}))
	assert.Equal(t, 1, subjectTriplexCount)
	require.NoError(t, to.validateTriplexIndexes())
}

func TestStageRebuildDerivedTriplexesRepairsMissingObjectIndex(t *testing.T) {
	st := OpenStage(DefaultTriplexMode).(*stage)
	graph := st.CreateNamedGraph(IRI("urn:uuid:40000000-0000-0000-0000-000000000004"))
	subject := graph.CreateIRINode("subject").(*ibNode)
	predicate := graph.CreateIRINode("predicate").(*ibNode)
	object := graph.CreateIRINode("object").(*ibNode)
	subject.AddStatement(predicate, object)

	object.deleteTriplex(triplex{p: predicate, t: &subject.typedResource}, objectTriplexKind)
	require.Error(t, st.validateTriplexIndexes())

	require.NoError(t, st.rebuildDerivedTriplexes())
	require.NoError(t, st.validateTriplexIndexes())
	assert.True(t, subject.CheckTriple(predicate, object))
}

func TestStageMoveAndMergeDoesNotModifyPredefinedPredicateIndexes(t *testing.T) {
	originalStorage := staticRdfGraph.triplexStorage
	originalKinds := staticRdfGraph.triplexKinds
	originalFlags := staticRdfGraph.flags
	t.Cleanup(func() {
		staticRdfGraph.triplexStorage = originalStorage
		staticRdfGraph.triplexKinds = originalKinds
		staticRdfGraph.flags = originalFlags
	})

	predicate := &ibNodeString{
		fragment: "predefinedPredicate",
		ibNode: ibNode{
			flags: iriNodeType | stringNode,
			ng:    &staticRdfGraph,
		},
	}

	to := OpenStage(DefaultTriplexMode).(*stage)
	toGraph := to.CreateNamedGraph(IRI("urn:uuid:40000000-0000-0000-0000-000000000005"))
	subject := toGraph.CreateIRINode("subject").(*ibNode)
	require.NoError(t, subject.addTriple(&predicate.ibNode, String("value"), false, 0))
	predicateTriplexCount := predicate.triplexEnd - predicate.triplexStart

	from := OpenStage(DefaultTriplexMode)
	from.CreateNamedGraph(IRI("urn:uuid:40000000-0000-0000-0000-000000000006"))
	_, err := to.MoveAndMerge(context.Background(), from)
	require.NoError(t, err)

	assert.Equal(t, predicateTriplexCount, predicate.triplexEnd-predicate.triplexStart)
	require.NoError(t, to.validateTriplexIndexes())
}

func TestStageMoveAndMergePromotesReferencedGraphWithPredicateTracking(t *testing.T) {
	const (
		rdfIRI   = IRI("http://www.w3.org/1999/02/22-rdf-syntax-ns")
		otherIRI = IRI("urn:uuid:40000000-0000-0000-0000-000000000007")
	)

	to := OpenStage(DefaultTriplexMode).(*stage)
	referencedRDF := to.referencedGraphByURI(string(rdfIRI))
	typeNode := referencedRDF.GetIRINodeByFragment("type")
	if typeNode == nil {
		typeNode, _ = referencedRDF.createIRIStringNode("type")
	}
	propertyNode, _ := referencedRDF.createIRIStringNode("Property")
	to.CreateNamedGraph(otherIRI).CreateIRINode("subject").AddStatement(typeNode, propertyNode)

	from := OpenStage(DefaultTriplexMode).(*stage)
	localRDF := from.CreateNamedGraph(rdfIRI)
	first := localRDF.CreateIRINode("first")
	localType := localRDF.CreateIRINode("type")
	localProperty := localRDF.CreateIRINode("Property")
	first.AddStatement(localType, localProperty)

	_, err := to.MoveAndMerge(context.Background(), from)
	require.NoError(t, err)
	mergedRDF := to.NamedGraph(rdfIRI).(*namedGraph)
	require.NoError(t, to.validateTriplexIndexes())

	var encoded bytes.Buffer
	require.NoError(t, mergedRDF.SstWrite(&encoded))
	_, err = SstRead(bufio.NewReader(&encoded), DefaultTriplexMode)
	require.NoError(t, err)
}

func compareUUIDSlicesUnordered(slice1, slice2 []uuid.UUID) bool {
	if len(slice1) != len(slice2) {
		return false
	}

	// Use maps to count occurrences of each UUID
	countMap1 := make(map[uuid.UUID]int)
	countMap2 := make(map[uuid.UUID]int)

	for _, u := range slice1 {
		countMap1[u]++
	}
	for _, u := range slice2 {
		countMap2[u]++
	}

	// Compare the two maps
	for key, count1 := range countMap1 {
		if count2, found := countMap2[key]; !found || count1 != count2 {
			return false
		}
	}

	return true
}

func TestStage_AlignHistory(t *testing.T) {
	repoDir := filepath.Join(t.TempDir(), "repo")
	repo, err := CreateLocalRepository(repoDir, "test@example.com", "test", true)
	assert.NoError(t, err)
	defer repo.Close()

	from := OpenStage(DefaultTriplexMode).(*stage)
	from.repo = repo

	// Create local graph in from stage
	fromNg := from.CreateNamedGraph(IRI("http://example.com/test")).(*namedGraph)
	fromNg.checkedOutCommits = []Hash{{1, 2, 3}}
	fromNg.checkedOutNGRevisions = []Hash{{4, 5, 6}}
	fromNg.checkedOutDSRevisions = []Hash{{7, 8, 9}}

	// Create referenced graph in from stage
	fromRefNg := from.referencedGraphByURI("http://example.com/ref")
	fromRefNg.checkedOutCommits = []Hash{{10, 11, 12}}
	fromRefNg.checkedOutNGRevisions = []Hash{{13, 14, 15}}
	fromRefNg.checkedOutDSRevisions = []Hash{{16, 17, 18}}

	// Create local graph in from stage that will match a referenced graph in to stage
	fromLocalForRef := from.CreateNamedGraph(IRI("http://example.com/ref2")).(*namedGraph)
	fromLocalForRef.checkedOutCommits = []Hash{{19, 20, 21}}
	fromLocalForRef.checkedOutNGRevisions = []Hash{{22, 23, 24}}
	fromLocalForRef.checkedOutDSRevisions = []Hash{{25, 26, 27}}

	to := OpenStage(DefaultTriplexMode).(*stage)

	// Create matching local graph in to stage
	toNg := to.CreateNamedGraph(IRI("http://example.com/test")).(*namedGraph)

	// Create referenced graph in to stage that matches a local graph in from stage
	toRefForLocal := to.referencedGraphByURI("http://example.com/ref2")

	// Create a non-matching local graph in to stage
	toOtherNg := to.CreateNamedGraph(IRI("http://example.com/other")).(*namedGraph)

	to.AlignHistory(from)

	// Verify repo was copied
	assert.Equal(t, from.repo, to.repo)

	// Verify matching local graph got checkout values
	assert.Equal(t, fromNg.checkedOutCommits, toNg.checkedOutCommits)
	assert.Equal(t, fromNg.checkedOutNGRevisions, toNg.checkedOutNGRevisions)
	assert.Equal(t, fromNg.checkedOutDSRevisions, toNg.checkedOutDSRevisions)

	// Verify referenced graph in to stage that matched a local graph in from stage
	// was converted to local, marked as deleted, and received checkout values
	toRefConverted, ok := to.localGraphs[toRefForLocal.id]
	assert.True(t, ok, "Referenced graph should be converted to local")
	assert.True(t, toRefConverted.flags.deleted, "Converted graph should be marked as deleted")
	assert.False(t, toRefConverted.flags.isReferenced, "Converted graph should remain local (not referenced)")
	assert.Equal(t, fromLocalForRef.checkedOutCommits, toRefConverted.checkedOutCommits)
	assert.Equal(t, fromLocalForRef.checkedOutNGRevisions, toRefConverted.checkedOutNGRevisions)
	assert.Equal(t, fromLocalForRef.checkedOutDSRevisions, toRefConverted.checkedOutDSRevisions)
	_, stillReferenced := to.referencedGraphs["http://example.com/ref2"]
	assert.False(t, stillReferenced, "Converted graph should be removed from referencedGraphs")

	// Verify non-matching graph was not modified
	assert.Empty(t, toOtherNg.checkedOutCommits)
	assert.Equal(t, []Hash{}, toOtherNg.checkedOutNGRevisions)
	assert.Equal(t, []Hash{}, toOtherNg.checkedOutDSRevisions)

	// Verify that modifying to's commits doesn't affect from's commits
	toNg.checkedOutCommits[0] = Hash{99, 99, 99}
	assert.NotEqual(t, fromNg.checkedOutCommits[0], toNg.checkedOutCommits[0])

	// Verify missing local graph in from stage is created and deleted in to stage
	fromMissingNg := from.CreateNamedGraph(IRI("http://example.com/missing")).(*namedGraph)
	fromMissingNg.checkedOutCommits = []Hash{{28, 29, 30}}
	fromMissingNg.checkedOutNGRevisions = []Hash{{31, 32, 33}}
	fromMissingNg.checkedOutDSRevisions = []Hash{{34, 35, 36}}

	to.AlignHistory(from)

	toMissingNg := to.localGraphs[fromMissingNg.id]
	assert.NotNil(t, toMissingNg, "Missing graph should be created in to stage")
	assert.True(t, toMissingNg.flags.deleted, "Missing graph should be marked as deleted")
	assert.Equal(t, fromMissingNg.checkedOutCommits, toMissingNg.checkedOutCommits)
	assert.Equal(t, fromMissingNg.checkedOutNGRevisions, toMissingNg.checkedOutNGRevisions)
	assert.Equal(t, fromMissingNg.checkedOutDSRevisions, toMissingNg.checkedOutDSRevisions)
}

func TestStage_LinkToRepository(t *testing.T) {
	t.Run("links stage to repository", func(t *testing.T) {
		repoDir := filepath.Join(t.TempDir(), "repo")
		repo, err := CreateLocalRepository(repoDir, "test@example.com", "test", true)
		require.NoError(t, err)
		defer repo.Close()

		st := OpenStage(DefaultTriplexMode).(*stage)
		st.CreateNamedGraph(IRI("http://example.com/one"))
		st.CreateNamedGraph(IRI("http://example.com/two"))

		err = st.LinkToRepository(context.TODO(), repo, DefaultBranch)
		require.NoError(t, err)

		assert.Equal(t, repo, st.repo)
	})

	t.Run("nil repository returns error", func(t *testing.T) {
		st := OpenStage(DefaultTriplexMode).(*stage)
		st.CreateNamedGraph(IRI("http://example.com/ng"))
		err := st.LinkToRepository(context.TODO(), nil, DefaultBranch)
		assert.ErrorIs(t, err, ErrRepositoryNotFound)
	})

	t.Run("empty branch returns error", func(t *testing.T) {
		repoDir := filepath.Join(t.TempDir(), "repo")
		repo, err := CreateLocalRepository(repoDir, "test@example.com", "test", true)
		require.NoError(t, err)
		defer repo.Close()

		st := OpenStage(DefaultTriplexMode).(*stage)
		st.CreateNamedGraph(IRI("http://example.com/ng"))
		err = st.LinkToRepository(context.TODO(), repo, "")
		assert.ErrorIs(t, err, ErrEmptyBranchName)
	})

	t.Run("stage linked to different repo returns error", func(t *testing.T) {
		repoDir1 := filepath.Join(t.TempDir(), "repo1")
		repo1, err := CreateLocalRepository(repoDir1, "test@example.com", "test", true)
		require.NoError(t, err)
		defer repo1.Close()

		repoDir2 := filepath.Join(t.TempDir(), "repo2")
		repo2, err := CreateLocalRepository(repoDir2, "test@example.com", "test", true)
		require.NoError(t, err)
		defer repo2.Close()

		st := OpenStage(DefaultTriplexMode).(*stage)
		st.repo = repo1
		st.CreateNamedGraph(IRI("http://example.com/ng"))
		err = st.LinkToRepository(context.TODO(), repo2, DefaultBranch)
		assert.ErrorIs(t, err, ErrStagesRepositoryMismatch)
	})
}

type noError struct{ assert.TestingT }

// Compare rebuilding against the previous pairwise equality rule, including
// repeated collection members and LiteralCollections with embedded separators.
func TestStageRebuildIndexedDedupMatchesTriplexEquality(t *testing.T) {
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		t.Run(fmt.Sprintf("mode-%d", mode), func(t *testing.T) {
			st := OpenStage(mode).(*stage)
			t.Cleanup(st.Close)
			graph := st.CreateNamedGraph("urn:sst013:dedup")
			subject := graph.CreateIRINode("subject").(*ibNode)
			predicate := graph.CreateIRINode("predicate").(*ibNode)
			object := graph.CreateIRINode("object")
			blank := graph.CreateBlankNode()
			collection := graph.CreateCollection(object, object, String("repeat"), String("repeat"))
			members := collection.Members()
			for _, value := range []Term{
				object, blank, collection, String("text"), IntegerOf(1), Int(1),
				LangStringOf("text", "en"), LangStringOf("text", "de"),
				TypedStringOf("2026-10-20T12:00:00Z", &literalTypeDateTime.ibNode),
				TypedStringOf("2026-10-20T12:00:00Z", &literalTypeDateTimeStamp.ibNode),
				NewLiteralCollection(String("a\x00b"), String("c")),
				NewLiteralCollection(String("a"), String("b\x00c")),
			} {
				subject.AddStatement(predicate, value)
			}
			var originals []triplex
			require.NoError(t, subject.forAllTriplexes(func(_ int, tx triplex, kind triplexKind) (triplex, error) {
				if kind == subjectTriplexKind {
					originals = append(originals, tx)
				}
				return tx, nil
			}))
			for _, tx := range originals {
				addTriplexAtOrAfter(subject, 0, tx, subjectTriplexKind)
			}
			// Equal Literal values can have different backing resources.
			text := objectToLiteral(String("text"))
			addTriplexAtOrAfter(subject, 0, triplex{p: predicate, t: &text.typedResource}, subjectTriplexKind)
			var expected []triplex
			require.NoError(t, subject.forAllTriplexes(func(_ int, tx triplex, kind triplexKind) (triplex, error) {
				if kind == subjectTriplexKind {
					for _, existing := range expected {
						if triplexesEqual(existing, tx, false) {
							return tx, nil
						}
					}
					expected = append(expected, tx)
				}
				return tx, nil
			}))
			dropped, err := st.rebuildDerivedTriplexesDropping()
			require.NoError(t, err)
			require.Contains(t, dropped, graph)
			var actual []triplex
			require.NoError(t, subject.forAllTriplexes(func(_ int, tx triplex, kind triplexKind) (triplex, error) {
				if kind == subjectTriplexKind {
					actual = append(actual, tx)
				}
				return tx, nil
			}))
			require.Equal(t, expected, actual)
			require.Equal(t, members, collection.Members())
			require.NoError(t, st.validateTriplexIndexes())
		})
	}
}

func TestStageMergeIRIIndexPreservesCrossStageEquality(t *testing.T) {
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		t.Run(fmt.Sprintf("mode-%d", mode), func(t *testing.T) {
			makeStage := func(first, last int) *stage {
				st := OpenStage(mode).(*stage)
				t.Cleanup(st.Close)
				graph := st.CreateNamedGraph("urn:sst013:merge")
				subject := graph.CreateIRINode("subject")
				predicate := graph.CreateIRINode("predicate")
				for i := first; i < last; i++ {
					object := graph.CreateIRINode(fmt.Sprintf("object-%d", i))
					object.AddStatement(predicate, String("value"))
					subject.AddStatement(predicate, object)
				}
				if first == 0 {
					subject.AddStatement(graph.CreateIRINode("other-predicate"), graph.GetIRINodeByFragment("object-0"))
				}
				subject.AddStatement(predicate, String("literal"))
				return st
			}
			to, from := makeStage(0, 96), makeStage(0, 128)
			canonical := to.NamedGraph("urn:sst013:merge").GetIRINodeByFragment("object-0")
			_, err := to.MoveAndMerge(context.Background(), from)
			require.NoError(t, err)
			graph := to.NamedGraph("urn:sst013:merge")
			subject := graph.GetIRINodeByFragment("subject")
			predicate := graph.GetIRINodeByFragment("predicate")
			require.Len(t, subject.GetObjects(predicate), 129)
			require.Len(t, subject.GetObjects(graph.GetIRINodeByFragment("other-predicate")), 1)
			require.Same(t, canonical, graph.GetIRINodeByFragment("object-0"))
			for i := range 128 {
				require.True(t, subject.CheckTriple(predicate, graph.GetIRINodeByFragment(fmt.Sprintf("object-%d", i))))
			}
			require.NoError(t, to.validateTriplexIndexes())
		})
	}
}

// Merging Stages without rebuilding and rebuilding once at the end gives the Triplexes that
// rebuilding after every merge gives.
func TestMoveAndMergeDeferredRebuildMatchesEager(t *testing.T) {
	source := OpenStage(DefaultTriplexMode)
	a := source.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000021"))
	b := source.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000022"))
	c := source.CreateNamedGraph(IRI("urn:uuid:15550000-0000-0000-0000-000000000023"))
	require.NoError(t, a.AddImport(b))
	require.NoError(t, a.AddImport(c))
	require.NoError(t, b.AddImport(c))
	aNode, bNode, cNode := a.CreateIRINode("a"), b.CreateIRINode("b"), c.CreateIRINode("c")
	bPredicate, cPredicate := b.CreateIRINode("p"), c.CreateIRINode("q")
	aNode.AddStatement(bPredicate, bNode)
	bNode.AddStatement(cPredicate, cNode)
	cNode.AddStatement(cPredicate, aNode)
	aNode.AddStatement(cPredicate, String("literal"))
	var contents [][]byte
	for _, graph := range []NamedGraph{c, a, b} {
		var content bytes.Buffer
		require.NoError(t, graph.SstWrite(&content))
		contents = append(contents, content.Bytes())
	}

	merge := func(rebuildEach bool) *stage {
		to := OpenStage(DefaultTriplexMode).(*stage)
		for _, content := range contents {
			graph, err := SstRead(bufio.NewReader(bytes.NewReader(content)), DefaultTriplexMode)
			require.NoError(t, err)
			_, err = to.moveAndMerge(context.Background(), graph.Stage(), rebuildEach)
			require.NoError(t, err)
		}
		if !rebuildEach {
			require.NoError(t, to.rebuildDerivedTriplexes())
		}
		require.NoError(t, to.validateTriplexIndexes())
		return to
	}
	triplexes := func(st *stage) []string {
		var lines []string
		for _, graph := range st.allNamedGraphs() {
			require.NoError(t, graph.forAllIBNodes(func(node *ibNode) error {
				return node.forAllTriplexes(func(_ int, tx triplex, kind triplexKind) (triplex, error) {
					lines = append(lines, fmt.Sprintf("%s %d %s %s", node.iriOrID(), kind, tx.p.iriOrID(), termToString(triplexToObject(tx))))
					return tx, nil
				})
			}))
		}
		slices.Sort(lines)
		return lines
	}

	eager := triplexes(merge(true))
	require.NotEmpty(t, eager)
	require.Equal(t, eager, triplexes(merge(false)))
}
