// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst_test

import (
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/vocabularies/lci"
	"github.com/semanticstep/sst-core/vocabularies/rdfs"
	"github.com/stretchr/testify/require"
)

// TestSstDiffCompositeNamedGraph combines IRI Nodes, Blank Nodes, Collections, Literals, and imports.
func TestSstDiffCompositeNamedGraph(t *testing.T) {
	makeFile := func(changed bool) []byte {
		return reversibleDiffFile(t, "urn:uuid:799823b9-ebff-4bcc-b8a5-46b3f15a9a49", func(g sst.NamedGraph) {
			owner := g.CreateIRINode("Owner", lci.Organization)
			first := g.CreateIRINode("First", lci.Person)
			second := g.CreateIRINode("Second", lci.Person)
			blank := g.CreateBlankNode(lci.Person)
			nested := g.CreateBlankNode(lci.Person)
			blank.AddStatement(lci.Contains, nested)
			label := "before"
			members := []sst.Term{first, blank, second}
			literalValue := sst.IntegerOf(1)
			if changed {
				label = "after"
				members = []sst.Term{second, blank, first}
				literalValue = sst.IntegerOf(2)
				schema := g.Stage().CreateNamedGraph(sst.IRI("urn:uuid:c1df7517-da98-4d3e-b604-bc405b6ddebf"))
				g.AddImport(schema)
			}
			nested.AddStatement(rdfs.Label, sst.String(label))
			owner.AddStatement(lci.Contains, g.CreateCollection(members...))
			owner.AddStatement(rdfs.Comment, sst.NewLiteralCollection(sst.IntegerOf(1), literalValue, sst.IntegerOf(3)))
		})
	}
	checkBidirectionalBlankSemantics(t, makeFile(false), makeFile(true), true, func(t *testing.T, graph sst.NamedGraph, forward bool) {
		wantLabel, wantMiddle := "after", sst.IntegerOf(2)
		wantMembers, wantImports := []string{"Second", "_blank", "First"}, 1
		if !forward {
			wantLabel, wantMiddle = "before", sst.IntegerOf(1)
			wantMembers, wantImports = []string{"First", "_blank", "Second"}, 0
		}
		require.Len(t, graph.DirectImports(), wantImports)
		owner := graph.GetIRINodeByFragment("Owner")
		collection := owner.GetObjects(lci.Contains)[0].(sst.TermCollection)
		var members []string
		collection.ForMembers(func(_ int, member sst.Term) {
			node := member.(sst.IBNode)
			if node.IsBlankNode() {
				members = append(members, "_blank")
			} else {
				members = append(members, node.Fragment())
			}
		})
		require.Equal(t, wantMembers, members)
		literalCollection := owner.GetObjects(rdfs.Comment)[0].(sst.LiteralCollection)
		var literalMembers []sst.Literal
		literalCollection.ForMembers(func(_ int, literal sst.Literal) { literalMembers = append(literalMembers, literal) })
		require.Len(t, literalMembers, 3)
		require.Equal(t, wantMiddle, literalMembers[1])
		var labels []string
		require.NoError(t, graph.ForAllIBNodes(func(node sst.IBNode) error {
			if node.IsBlankNode() {
				for _, label := range node.GetObjects(rdfs.Label) {
					labels = append(labels, string(label.(sst.String)))
				}
			}
			return nil
		}))
		require.Equal(t, []string{wantLabel}, labels)
	})
}

// TestReversibleDiffImportAndReferenceChanges checks reversible changes to imports and external references.
func TestReversibleDiffImportAndReferenceChanges(t *testing.T) {
	makeFile := func(imported bool) []byte {
		return reversibleDiffFile(t, "urn:uuid:c1efcf54-3e8e-4cc7-a7d1-82a9f613a361", func(g sst.NamedGraph) {
			n := g.CreateIRINode("Owner", lci.Organization)
			if imported {
				schema := g.Stage().CreateNamedGraph(sst.IRI("urn:uuid:e38c8811-1028-4442-af79-2cce833feb4e"))
				g.AddImport(schema)
				n.AddStatement(rdfs.Comment, sst.String("additional reference"))
			}
		})
	}
	checkReversibleDiff(t, makeFile(false), makeFile(true))
}
