// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package p21

import (
	"bufio"
	"strings"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/vocabularies/rep"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func integers(values ...int64) []sst.Term {
	terms := make([]sst.Term, len(values))
	for i, v := range values {
		terms[i] = sst.IntegerOf(v)
	}
	return terms
}

func assertIntegerList(t *testing.T, node sst.IBNode, predicate sst.Node, want ...int64) {
	t.Helper()
	objects := node.GetObjects(predicate)
	require.Len(t, objects, 1, "%s must be one list literal, not one triple per index", predicate.IRI())
	assert.Equal(t, integers(want...), collectionMembers(t, objects[0]))
}

func TestParseKeepsTessellatedEdgeLineStripsAsLists(t *testing.T) {
	records := `
#1=COORDINATES_LIST('',4,((0.,0.,0.),(1.,0.,0.),(1.,1.,0.),(0.,1.,0.)));
#2=TESSELLATED_EDGE('',#1,$,(1,2,3,1));
#3=TRIANGULATED_FACE('',#1,0,(),$,(),((1,2,3)));
#4=TRIANGULATED_FACE('',#1,0,(),$,(),((1,3,4)));
#5=TESSELLATED_CONNECTING_EDGE('',#1,$,(1,3,1),.T.,#3,#4,(1,3,1),(1,2,1));
`
	graph, err := Import(bufio.NewReader(strings.NewReader(strings.Replace(minimalP21, "DATA;", "DATA;"+records, 1))), nil)
	require.NoError(t, err)
	t.Cleanup(graph.Stage().Close)

	edges := nodesOfType(t, graph, rep.TessellatedEdge)
	connecting := nodesOfType(t, graph, rep.TessellatedConnectingEdge)
	require.Len(t, connecting, 1)
	require.Len(t, edges, 1)

	assertIntegerList(t, edges[0], &rep.LineStrip, 1, 2, 3, 1)
	assertIntegerList(t, connecting[0], &rep.LineStrip, 1, 3, 1)
	assertIntegerList(t, connecting[0], &rep.LineStripFace1, 1, 3, 1)
	assertIntegerList(t, connecting[0], &rep.LineStripFace2, 1, 2, 1)
}

func TestParseKeepsTessellatedPointListAsList(t *testing.T) {
	records := `
#1=COORDINATES_LIST('',2,((0.,0.,0.),(1.,0.,0.)));
#2=TESSELLATED_POINT_SET('',#1,(2,1,2));
`
	graph, err := Import(bufio.NewReader(strings.NewReader(strings.Replace(minimalP21, "DATA;", "DATA;"+records, 1))), nil)
	require.NoError(t, err)
	t.Cleanup(graph.Stage().Close)

	sets := nodesOfType(t, graph, rep.TessellatedPointSet)
	require.Len(t, sets, 1)
	assertIntegerList(t, sets[0], &rep.PointList, 2, 1, 2)
}
