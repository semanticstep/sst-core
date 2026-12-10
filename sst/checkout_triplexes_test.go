// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"
)

var (
	importingGraphA = IRI("urn:uuid:15550000-0000-0000-0000-000000000031")
	importingGraphB = IRI("urn:uuid:15550000-0000-0000-0000-000000000032")
	importingGraphC = IRI("urn:uuid:15550000-0000-0000-0000-000000000033")
)

// addImportingGraphs adds NamedGraphs a, b and c, where a imports b and c, b imports c, and their
// Triples reference each other's IBNodes.
func addImportingGraphs(t *testing.T, st Stage) {
	a, b, c := st.CreateNamedGraph(importingGraphA), st.CreateNamedGraph(importingGraphB), st.CreateNamedGraph(importingGraphC)
	require.NoError(t, a.AddImport(b))
	require.NoError(t, a.AddImport(c))
	require.NoError(t, b.AddImport(c))
	aNode, bNode, cNode := a.CreateIRINode("a"), b.CreateIRINode("b"), c.CreateIRINode("c")
	bPredicate, cPredicate := b.CreateIRINode("p"), c.CreateIRINode("q")
	aNode.AddStatement(bPredicate, bNode)
	bNode.AddStatement(cPredicate, cNode)
	cNode.AddStatement(cPredicate, aNode)
}

// requireRebuiltAcrossGraphs checks that st's derived Triplexes span the NamedGraphs it merged.
func requireRebuiltAcrossGraphs(t *testing.T, st Stage) {
	require.NoError(t, st.(*stage).validateTriplexIndexes())
	node := func(graph IRI, fragment string) *ibNode {
		return asIBNode(st.NamedGraph(graph).GetIRINodeByFragment(fragment))
	}
	require.True(t, hasTriplex(node(importingGraphB, "b"), triplex{p: node(importingGraphB, "p"), t: &node(importingGraphA, "a").typedResource}, objectTriplexKind))
	require.True(t, hasTriplex(node(importingGraphA, "a"), triplex{p: node(importingGraphC, "q"), t: &node(importingGraphC, "c").typedResource}, objectTriplexKind))
	require.True(t, hasTriplex(node(importingGraphC, "q"), triplex{p: node(importingGraphB, "b"), t: &node(importingGraphC, "c").typedResource}, predicateTriplexKind))
}

// Every path that loads NamedGraphs by merging them one at a time ends with the derived Triplexes
// rebuilt across all of them.
func TestLoadingImportsRebuildsDerivedTriplexes(t *testing.T) {
	ctx := context.Background()
	for name, open := range map[string]func(t *testing.T) (written, read Repository){
		"local full": func(t *testing.T) (Repository, Repository) {
			repo, err := CreateLocalRepository(filepath.Join(t.TempDir(), "repo"), "default@semanticstep.net", "default", true)
			require.NoError(t, err)
			t.Cleanup(func() { _ = repo.Close() })
			return repo, repo
		},
		"local basic": func(t *testing.T) (Repository, Repository) {
			repo, err := CreateLocalRepository(filepath.Join(t.TempDir(), "repo"), "default@semanticstep.net", "default", false)
			require.NoError(t, err)
			t.Cleanup(func() { _ = repo.Close() })
			return repo, repo
		},
		"local flat": func(t *testing.T) (Repository, Repository) {
			dir := filepath.Join(t.TempDir(), "repo")
			repo, err := CreateLocalFlatRepository(dir)
			require.NoError(t, err)
			t.Cleanup(func() { _ = repo.Close() })
			return repo, repo
		},
		"local flat file system": func(t *testing.T) (Repository, Repository) {
			dir := filepath.Join(t.TempDir(), "repo")
			repo, err := CreateLocalFlatRepository(dir)
			require.NoError(t, err)
			t.Cleanup(func() { _ = repo.Close() })
			read, err := OpenLocalFlatFileSystemRepository(os.DirFS(dir))
			require.NoError(t, err)
			return repo, read
		},
		"remote": func(t *testing.T) (Repository, Repository) {
			r, _ := dialLargeCommitRepository(t, serveLargeGraphRepository(t, largeGraphServerConfig(t)))
			return r, r
		},
	} {
		t.Run(name, func(t *testing.T) {
			written, read := open(t)
			st := written.OpenStage(DefaultTriplexMode)
			addImportingGraphs(t, st)
			_, _, err := st.Commit(ctx, "imports", DefaultBranch)
			require.NoError(t, err)

			dataset, err := read.Dataset(ctx, importingGraphA)
			require.NoError(t, err)
			checkedOut, err := dataset.CheckoutBranch(ctx, DefaultBranch, DefaultTriplexMode)
			require.NoError(t, err)
			requireRebuiltAcrossGraphs(t, checkedOut)
		})
	}

	t.Run("Repository CheckoutCommit", func(t *testing.T) {
		repo, err := CreateLocalRepository(filepath.Join(t.TempDir(), "repo"), "default@semanticstep.net", "default", true)
		require.NoError(t, err)
		t.Cleanup(func() { _ = repo.Close() })
		st := repo.OpenStage(DefaultTriplexMode)
		addImportingGraphs(t, st)
		commit, _, err := st.Commit(ctx, "imports", DefaultBranch)
		require.NoError(t, err)

		checkedOut, err := repo.CheckoutCommit(ctx, commit, DefaultTriplexMode)
		require.NoError(t, err)
		requireRebuiltAcrossGraphs(t, checkedOut)
	})

	t.Run("ReadStageFromSstFiles", func(t *testing.T) {
		st := OpenStage(DefaultTriplexMode)
		addImportingGraphs(t, st)
		files := fstest.MapFS{}
		for _, graph := range st.NamedGraphs() {
			var content bytes.Buffer
			require.NoError(t, graph.SstWrite(&content))
			files[graph.ID().String()] = &fstest.MapFile{Data: content.Bytes()}
		}

		read, err := ReadStageFromSstFiles(files, DefaultTriplexMode)
		require.NoError(t, err)
		requireRebuiltAcrossGraphs(t, read)
	})
}
