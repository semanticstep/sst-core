// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package filterextraction

import (
	"bufio"
	"io"
	"log"
	"os"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/step/p21"
	"github.com/semanticstep/sst-core/vocabularies/rep"
	"github.com/semanticstep/sst-core/vocabularies/sso"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A shape aspect naming a context as its shape, while the aspect's own shape names the design's
// shape as its context, stays in the source graph and splits without an import cycle, at the
// cost of the context's one reference to the aspect.
func TestExtractImportedGraphs_AspectOfAContext(t *testing.T) {
	file, err := os.Open("testdata/aspect-of-context-214.stp")
	require.NoError(t, err)
	defer file.Close()
	graph, err := p21.Import(bufio.NewReader(file), log.New(io.Discard, "", 0))
	require.NoError(t, err)
	t.Cleanup(graph.Stage().Close)
	usages, err := CollectNodeAsPredicateUsages(graph)
	require.NoError(t, err)
	groups, err := SearchRootNodes(graph)
	require.NoError(t, err)
	require.NoError(t, ExtractImportedGraphs(graph, groups, usages))

	var context, aspect sst.IBNode
	for _, g := range graph.Stage().NamedGraphs() {
		_ = g.ForAllIBNodes(func(node sst.IBNode) error {
			switch vocabularyType(node).(type) {
			case rep.KindGeometricRepresentationContext:
				context = node
			case sso.KindShapeElement:
				aspect = node
			}
			return nil
		})
	}
	require.NotNil(t, context)
	require.NotNil(t, aspect)
	assert.Equal(t, graph.IRI(), aspect.OwningGraph().IRI())
	// The one reference no split can keep: the context's to the aspect the file swapped in.
	assert.Equal(t, []string{context.Fragment() + " -> " + aspect.Fragment()}, unreachableReferences(graph.Stage()))
}
