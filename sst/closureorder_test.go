// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bytes"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestImportsFirstOrderMergesTheRootLast(t *testing.T) {
	st := OpenStage(DefaultTriplexMode)
	t.Cleanup(st.Close)
	graph := func(n byte) NamedGraph {
		return st.CreateNamedGraph(IRI(uuid.UUID{0: 0x15, 1: 0x56, 15: n}.URN()))
	}
	root, b, c, d, e := graph(1), graph(2), graph(3), graph(4), graph(5)
	for _, imp := range [][2]NamedGraph{{root, c}, {root, b}, {b, d}, {c, d}, {d, e}, {b, e}} {
		require.NoError(t, imp[0].AddImport(imp[1]))
	}
	graphs := []NamedGraph{root, b, c, d, e}
	var first []uuid.UUID
	for _, inputOrder := range [][]int{{0, 1, 2, 3, 4}, {4, 3, 2, 1, 0}, {2, 0, 4, 1, 3}} {
		reads := make([]closureGraphRead, len(inputOrder))
		for k, i := range inputOrder {
			var content bytes.Buffer
			require.NoError(t, graphs[i].SstWrite(&content))
			reads[k] = closureGraphRead{id: graphs[i].ID(), content: content.Bytes()}
		}
		readClosureGraphs(reads, SstRead, DefaultTriplexMode)
		var merged []uuid.UUID
		position := map[uuid.UUID]int{}
		for k, i := range importsFirstOrder(reads, root.ID()) {
			require.NoError(t, reads[i].err)
			merged = append(merged, reads[i].id)
			position[reads[i].id] = k
		}
		require.Len(t, merged, len(graphs))
		require.Equal(t, root.ID(), merged[len(merged)-1], "the root merges last")
		for _, g := range graphs {
			for _, imported := range g.DirectImports() {
				require.Less(t, position[imported.ID()], position[g.ID()],
					"%s merges after its import %s", g.IRI(), imported.IRI())
			}
		}
		if first == nil {
			first = merged
		}
		require.Equal(t, first, merged, "a closure merges in one order whatever order it is read in")
	}
}
