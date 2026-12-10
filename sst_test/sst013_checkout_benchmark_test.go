// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst_test

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime/pprof"
	"strconv"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/vocabularies/rdf"
	"github.com/semanticstep/sst-core/vocabularies/rdfs"
	"github.com/stretchr/testify/require"
)

// BenchmarkSST013Checkout measures a synthetic order/BOM workload, not the
// unavailable T5 fixture. Each line has five Subject Triples; a shared BOM root
// links to every line. Only CheckoutBranch is timed, including its allocations.
// CPU labels distinguish Checkout from fixture construction and validation.
func BenchmarkSST013Checkout(b *testing.B) {
	for _, layout := range []string{"single", "import-only", "import-root-reference"} {
		for _, lines := range []int{300, 2000, 10000} {
			b.Run(fmt.Sprintf("%s/%d", layout, lines), func(b *testing.B) {
				b.StopTimer()
				ctx := context.Background()
				dir := filepath.Join(b.TempDir(), "repository")
				orderIRI := sst.IRI("urn:uuid:15550000-0000-0000-0000-000000001301")
				bomIRI := sst.IRI("urn:uuid:15550000-0000-0000-0000-000000001302")
				hasBOM := sst.IRI("urn:sst013:vocabulary#hasBOM")
				hasLine := sst.IRI("urn:sst013:vocabulary#hasLine")
				quantity := sst.IRI("urn:sst013:vocabulary#quantity")
				partNumber := sst.IRI("urn:sst013:vocabulary#partNumber")
				unit := sst.IRI("urn:sst013:vocabulary#unit")
				repo, err := sst.CreateLocalRepository(dir, "benchmark@example.invalid", "SST-013", true)
				require.NoError(b, err)
				st := repo.OpenStage(sst.DefaultTriplexMode)
				orderGraph := st.CreateNamedGraph(orderIRI)
				bomGraph := orderGraph
				if layout != "single" {
					bomGraph = st.CreateNamedGraph(bomIRI)
					require.NoError(b, orderGraph.AddImport(bomGraph))
				}
				root := bomGraph.CreateIRINode("bom", rdf.Type, sst.IRI("urn:sst013:vocabulary#BOM"))
				root.AddStatement(rdfs.Label, sst.String("BOM"))
				order := orderGraph.CreateIRINode("order", rdf.Type, sst.IRI("urn:sst013:vocabulary#Order"))
				order.AddStatement(rdfs.Label, sst.String("Order"))
				if layout != "import-only" {
					order.AddStatement(hasBOM, root)
				}
				for i := range lines {
					line := bomGraph.CreateIRINode(fmt.Sprintf("line-%d", i), rdf.Type, sst.IRI("urn:sst013:vocabulary#Line"))
					line.AddStatement(rdfs.Label, sst.String(fmt.Sprintf("BOM line %d", i)))
					line.AddStatement(quantity, sst.Int(i+1))
					line.AddStatement(partNumber, sst.String(fmt.Sprintf("PART-%06d", i)))
					line.AddStatement(unit, sst.String("each"))
					root.AddStatement(hasLine, line)
				}
				_, _, err = st.Commit(ctx, "SST-013 synthetic fixture", sst.DefaultBranch)
				require.NoError(b, err)
				st.Close()
				require.NoError(b, repo.Close())
				repo, err = sst.OpenLocalRepository(dir, "benchmark@example.invalid", "SST-013")
				require.NoError(b, err)
				b.Cleanup(func() { require.NoError(b, repo.Close()) })
				ds, err := repo.Dataset(ctx, orderIRI)
				require.NoError(b, err)

				// Validate every line and the cross-graph reference outside timing.
				warm, err := ds.CheckoutBranch(ctx, sst.DefaultBranch, sst.DefaultTriplexMode)
				require.NoError(b, err)
				warmBOM := warm.NamedGraph(orderIRI)
				if layout != "single" {
					warmBOM = warm.NamedGraph(bomIRI)
				}
				require.NotNil(b, warmBOM)
				require.Len(b, warmBOM.GetIRINodeByFragment("bom").GetObjects(hasLine), lines)
				for i := range lines {
					line := warmBOM.GetIRINodeByFragment(fmt.Sprintf("line-%d", i))
					require.NotNil(b, line)
					require.True(b, line.CheckTriple(rdf.Type, sst.IRI("urn:sst013:vocabulary#Line")))
					require.True(b, line.CheckTriple(rdfs.Label, sst.String(fmt.Sprintf("BOM line %d", i))))
					require.True(b, line.CheckTriple(quantity, sst.Int(i+1)))
					require.True(b, line.CheckTriple(partNumber, sst.String(fmt.Sprintf("PART-%06d", i))))
					require.True(b, line.CheckTriple(unit, sst.String("each")))
					inverse := 0
					require.NoError(b, line.ForAll(func(_ int, subject, predicate sst.IBNode, object sst.Term) error {
						if predicate.IRI() == hasLine && object == line {
							require.Same(b, warmBOM.GetIRINodeByFragment("bom"), subject)
							inverse++
						}
						return nil
					}))
					require.Equal(b, 1, inverse)
				}
				if layout != "import-only" {
					require.True(b, warm.NamedGraph(orderIRI).GetIRINodeByFragment("order").CheckTriple(hasBOM, warmBOM.GetIRINodeByFragment("bom")))
				}
				warm.Close()
				b.ReportAllocs()
				b.ResetTimer()
				for range b.N {
					var checked sst.Stage
					pprof.Do(ctx, pprof.Labels("phase", "checkout", "layout", layout, "lines", strconv.Itoa(lines)), func(ctx context.Context) {
						b.StartTimer()
						checked, err = ds.CheckoutBranch(ctx, sst.DefaultBranch, sst.DefaultTriplexMode)
						b.StopTimer()
					})
					require.NoError(b, err)
					checked.Close()
				}
			})
		}
	}
}
