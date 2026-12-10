// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package filterextraction_test

import (
	"bufio"
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/sst_test/testutil"
	"github.com/semanticstep/sst-core/step/ap242xmlimport"
	"github.com/semanticstep/sst-core/step/p21"
	filterextraction "github.com/semanticstep/sst-core/tools/filterextraction"
	_ "github.com/semanticstep/sst-core/vocabularies/dict"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const xmlDataBase = "../../step/testdata/ewhfortest/"

func Test_stepxmlRepository(t *testing.T) {
	log.SetOutput(io.Discard)

	ttlOutBase := t.TempDir()
	expected := createInputSources(t, xmlDataBase, ttlOutBase)

	stepxmlLocalFlatRepository := filepath.Join(t.TempDir(), "stepxmlLocalFlatRepository")

	t.Run("local_flat_repository", func(t *testing.T) {
		t.Parallel()

		r, err := sst.CreateLocalFlatRepository(stepxmlLocalFlatRepository)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, r.Close()) })

		require.NoError(t, filterextraction.Run(r, ttlOutBase))

		// check generated data
		testutil.DetailLogf(t, "==start checkDatasetFragments for %s", t.Name())
		checkDatasetFragments(t, r, expected)
		require.NoError(t, filterextraction.Run(r, ttlOutBase))
		checkDatasetFragments(t, r, expected)
		testutil.DetailLogf(t, "==end checkDatasetFragments for %s", t.Name())
	})
	t.Run("storage_repository", func(t *testing.T) {
		t.Parallel()
		stepxmlLocalFullRepository := filepath.Join(t.TempDir(), "stepxmlLocalFullRepository")

		p, err := sst.CreateLocalRepository(
			stepxmlLocalFullRepository,
			"default@semanticstep.net",
			"default",
			true,
		)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, p.Close()) })

		require.NoError(t, filterextraction.Run(p, ttlOutBase))

		// check generated data
		testutil.DetailLogf(t, "==start checkDatasetFragments for %s", t.Name())
		checkDatasetFragments(t, p, expected)
		require.NoError(t, filterextraction.Run(p, ttlOutBase))
		checkDatasetFragments(t, p, expected)
		testutil.DetailLogf(t, "==end checkDatasetFragments for %s", t.Name())
	})
}

// Two unjoined AP214 parts, plus a presentation context and an unused context no Part references.
func TestRun_FlatMultiProductP21(t *testing.T) {
	file, err := os.Open("testdata/flat-two-parts-214.stp")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, file.Close()) })
	graph, err := p21.Import(bufio.NewReader(file), log.New(io.Discard, "", 0))
	require.NoError(t, err)
	t.Cleanup(graph.Stage().Close)

	ttlOutBase := t.TempDir()
	ttlPath := filepath.Join(ttlOutBase, "flat-two-parts-214.ttl")
	ttl, err := os.Create(ttlPath)
	require.NoError(t, err)
	require.NoError(t, graph.RdfWrite(ttl, sst.RdfFormatTurtle))
	require.NoError(t, ttl.Close())

	// Baseline from the Turtle that Run reads, so conversion differences can't fail it.
	ttl, err = os.Open(ttlPath)
	require.NoError(t, err)
	input, err := sst.RdfRead(bufio.NewReader(ttl), sst.RdfFormatTurtle, sst.StrictHandler, sst.DefaultTriplexMode)
	require.NoError(t, ttl.Close())
	require.NoError(t, err)
	t.Cleanup(input.Close)
	expected := map[sst.IRI]map[string]bool{graph.IRI(): reachableTypedFragments(t, input.NamedGraph(graph.IRI()))}

	r, err := sst.CreateLocalFlatRepository(filepath.Join(t.TempDir(), "repository"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, r.Close()) })
	for range 2 {
		require.NoError(t, filterextraction.Run(r, ttlOutBase))
		stages := checkDatasetFragments(t, r, expected)
		assert.Greater(t, len(stages[graph.IRI()].NamedGraphs()), 1)
	}
}

func createInputSources(t testing.TB, xmlBase, ttlOutBase string) map[sst.IRI]map[string]bool {
	if testutil.DetailLogEnabled() {
		var logOut strings.Builder
		ap242xmlimport.Logger().SetOutput(&logOut)
		defer t.Logf("\n%s", &logOut)
	} else {
		ap242xmlimport.Logger().SetOutput(io.Discard)
	}
	expected := make(map[sst.IRI]map[string]bool)
	for _, testFile := range []string{
		//		"Assembly1_EMCoS",
		//		"BNC_MultiConnection",
		//		"Connectivity1_EMCoS",
		//		"Connectivity2_EMCoS",
		"HarnessExample_DesignSplitting",
		"HarnessExample_Flat",
		"HarnessExample_Hierarchical",
		"HarnessExample_HierarchicalReflect",
		//		"Topology1_EMCoS",
		//		"Topology2_EMCoS",
		//		"Topology3_EMCoS",
	} {
		xmlFile := filepath.Join(xmlBase, testFile+".xml")
		ttlFile := filepath.Join(ttlOutBase, testFile+".ttl")
		graph, err := ap242xmlimport.AP242XmlImport(xmlFile)
		require.NoError(t, err)
		expected[graph.IRI()] = reachableTypedFragments(t, graph)
		require.NotEmpty(t, expected[graph.IRI()])

		f, err := os.Create(ttlFile)
		require.NoError(t, err)
		require.NoError(t, graph.RdfWrite(f, sst.RdfFormatTurtle))
		require.NoError(t, f.Close())
		graph.Stage().Close()
	}
	return expected
}

func BenchmarkCreateRepository(b *testing.B) {
	log.SetOutput(io.Discard)

	ttlOutBase := b.TempDir()
	createInputSources(b, xmlDataBase, ttlOutBase)

	b.Run("local_flat_repository", func(b *testing.B) {
		for b.Loop() {
			r, err := sst.CreateLocalFlatRepository(b.TempDir())
			require.NoError(b, err)
			require.NoError(b, filterextraction.Run(r, ttlOutBase))
			require.NoError(b, filterextraction.Run(r, ttlOutBase))
			require.NoError(b, r.Close())
		}
	})
	b.Run("storage_repository", func(b *testing.B) {
		for b.Loop() {
			r, err := sst.CreateLocalRepository(
				b.TempDir(),
				"default@semanticstep.net",
				"default",
				true,
			)
			require.NoError(b, err)
			require.NoError(b, filterextraction.Run(r, ttlOutBase))
			require.NoError(b, filterextraction.Run(r, ttlOutBase))
			require.NoError(b, r.Close())
		}
	})
}

// Returned Stages stay open until the test ends.
func checkDatasetFragments(
	t *testing.T,
	repository sst.Repository,
	expected map[sst.IRI]map[string]bool,
) map[sst.IRI]sst.Stage {
	stages := make(map[sst.IRI]sst.Stage, len(expected))
	for iri, fragments := range expected {
		dataset, err := repository.Dataset(context.TODO(), iri)
		require.NoError(t, err)
		stage, err := dataset.CheckoutBranch(context.TODO(), sst.DefaultBranch, sst.DefaultTriplexMode)
		require.NoError(t, err)
		t.Cleanup(stage.Close)

		graph := stage.NamedGraph(iri)
		require.NotNil(t, graph)
		assert.Equal(t, fragments, reachableTypedFragments(t, graph), "Dataset %s", iri)
		stages[iri] = stage
	}
	return stages
}

// Fragments survive extraction and copying, while NamedGraph base IRIs change.
func reachableTypedFragments(t testing.TB, root sst.NamedGraph) map[string]bool {
	t.Helper()
	fragments := map[string]bool{}
	visited := map[sst.NamedGraph]bool{}
	pending := []sst.NamedGraph{root}
	for len(pending) != 0 {
		graph := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if visited[graph] || graph.IsReferenced() {
			continue
		}
		visited[graph] = true
		pending = append(pending, graph.DirectImports()...)
		require.NoError(t, graph.ForAllIBNodes(func(node sst.IBNode) error {
			if node.IsIRINode() && node.Fragment() != "" && node.TypeOf() != nil {
				fragments[node.Fragment()] = true
			}
			return nil
		}))
	}
	return fragments
}

func TestMain(m *testing.M) {
	testutil.DetailLogMain(m)
}
