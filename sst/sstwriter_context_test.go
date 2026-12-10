// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSstWriteIgnoresForeignReferenceOnlyNodes(t *testing.T) {
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		for _, imported := range []bool{false, true} {
			for _, sharedFirst := range []bool{false, true} {
				t.Run(fmt.Sprintf("mode=%d/imported=%t/sharedFirst=%t", mode, imported, sharedFirst), func(t *testing.T) {
					stage := OpenStage(mode)
					defer stage.Close()
					shared := stage.CreateNamedGraph(IRI("urn:uuid:20000000-0000-4000-8000-000000001628"))
					predicate := shared.CreateIRINode("p")
					shared.CreateIRINode("subject").AddStatement(predicate, shared.CreateIRINode("local-object"))
					shared.CreateIRINode("owned-empty")
					deleted := shared.CreateIRINode("deleted-triples")
					deleted.AddStatement(predicate, String("removed"))
					deleted.DeleteTriples()
					var before bytes.Buffer
					require.NoError(t, shared.SstWrite(&before))

					importer := stage.CreateNamedGraph(IRI("urn:uuid:10000000-0000-4000-8000-000000001628"))
					if imported {
						importer.AddImport(shared)
					}
					importer.CreateIRINode("subject").AddStatement(importer.CreateIRINode("p"), shared.CreateIRINode("foreign-only"))
					importer.GetIRINodeByFragment("subject").AddStatement(importer.GetIRINodeByFragment("p"), shared.GetIRINodeByFragment("owned-empty"))
					var importerBody bytes.Buffer
					require.NoError(t, importer.SstWrite(&importerBody))
					readShared, err := SstRead(bufio.NewReader(bytes.NewReader(before.Bytes())), mode)
					require.NoError(t, err)
					defer readShared.Stage().Close()
					readImporter, err := SstRead(bufio.NewReader(bytes.NewReader(importerBody.Bytes())), mode)
					require.NoError(t, err)
					defer readImporter.Stage().Close()
					destination, incoming := readImporter.Stage(), readShared.Stage()
					if sharedFirst {
						destination, incoming = incoming, destination
					}
					_, err = destination.MoveAndMerge(context.Background(), incoming)
					require.NoError(t, err)
					merged := destination.NamedGraph(shared.IRI())
					var after bytes.Buffer
					require.NoError(t, merged.SstWrite(&after))
					require.Equal(t, before.Bytes(), after.Bytes(), "another NamedGraph's reference must not change this NamedGraphRevision")

					read, err := SstRead(bufio.NewReader(bytes.NewReader(after.Bytes())), mode)
					require.NoError(t, err)
					defer read.Stage().Close()
					require.Nil(t, read.GetIRINodeByFragment("foreign-only"))
					require.NotNil(t, read.GetIRINodeByFragment(""), "retain the NamedGraph's own node")
					require.NotNil(t, read.GetIRINodeByFragment("p"), "retain a node used locally as predicate")
					require.Nil(t, read.GetIRINodeByFragment("owned-empty"), "construction alone does not add local RDF content")
					require.Nil(t, read.GetIRINodeByFragment("deleted-triples"), "removing every local use leaves no isolated node")
					require.True(t, read.GetIRINodeByFragment("subject").CheckTriple(read.GetIRINodeByFragment("p"), read.GetIRINodeByFragment("local-object")))
					// Once all local Triples are deleted, the foreign reference alone
					// must not leave a persisted definition in the owning NamedGraph.
					placeholder := merged.GetIRINodeByFragment("foreign-only")
					placeholder.AddStatement(merged.GetIRINodeByFragment("p"), String("temporary"))
					placeholder.DeleteTriples()
					var edited bytes.Buffer
					require.NoError(t, merged.SstWrite(&edited))
					updated, err := SstRead(bufio.NewReader(bytes.NewReader(edited.Bytes())), mode)
					require.NoError(t, err)
					defer updated.Stage().Close()
					require.Nil(t, updated.GetIRINodeByFragment("foreign-only"), "the node no longer participates in any local Triple")
				})
			}
		}
	}
}

func TestSstWriteOmitsIsolatedBlankNodes(t *testing.T) {
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		t.Run(fmt.Sprint(mode), func(t *testing.T) {
			stage := OpenStage(mode)
			defer stage.Close()
			graph := stage.CreateNamedGraph(IRI("urn:uuid:20000000-0000-4000-8000-000000001629"))
			predicate := graph.CreateIRINode("p")
			subject := graph.CreateIRINode("subject")
			subject.AddStatement(predicate, graph.CreateBlankNode())
			subject.AddStatement(predicate, graph.CreateBlankNode())
			var before bytes.Buffer
			require.NoError(t, graph.SstWrite(&before))
			// Only an in-memory node is added; the two object-only Blank Nodes
			// remain part of the graph even though they have no Subject Triples.
			graph.CreateBlankNode()
			var after bytes.Buffer
			require.NoError(t, graph.SstWrite(&after))
			require.Equal(t, before.Bytes(), after.Bytes())
			read, err := SstRead(bufio.NewReader(bytes.NewReader(after.Bytes())), mode)
			require.NoError(t, err)
			defer read.Stage().Close()
			count := 0
			require.NoError(t, read.ForBlankNodes(func(IBNode) error { count++; return nil }))
			require.Equal(t, 2, count)
			require.Len(t, read.GetIRINodeByFragment("subject").GetObjects(read.GetIRINodeByFragment("p")), 2)
			var roundTrip bytes.Buffer
			require.NoError(t, read.SstWrite(&roundTrip))
			require.Equal(t, after.Bytes(), roundTrip.Bytes())
		})
	}
}
