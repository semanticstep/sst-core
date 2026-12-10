// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst_test

import (
	"bytes"
	"math"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/vocabularies/rdfs"
	"github.com/stretchr/testify/require"
)

// TestDiffFloatRepresentations checks exact snapshot reconstruction for IEEE special values.
func TestDiffFloatRepresentations(t *testing.T) {
	for _, sample := range []struct {
		name     string
		from, to sst.Literal
		changed  bool
	}{
		{"Double signed zero", sst.Double(0), sst.Double(math.Copysign(0, -1)), true},
		{"Float signed zero", sst.Float(0), sst.Float(math.Copysign(0, -1)), true},
		{"Double unchanged NaN", sst.Double(math.NaN()), sst.Double(math.NaN()), false},
		{"Float unchanged NaN", sst.Float(math.Float32frombits(0x7fc00001)), sst.Float(math.Float32frombits(0x7fc00001)), false},
		{"Double NaN payload", sst.Double(math.Float64frombits(0x7ff8000000000001)), sst.Double(math.Float64frombits(0x7ff8000000000002)), true},
		{"Float NaN payload", sst.Float(math.Float32frombits(0x7fc00001)), sst.Float(math.Float32frombits(0x7fc00002)), true},
		{"Double unchanged infinity", sst.Double(math.Inf(-1)), sst.Double(math.Inf(-1)), false},
		{"Float infinity sign", sst.Float(math.Inf(-1)), sst.Float(math.Inf(1)), true},
	} {
		for _, layout := range []string{"scalar", "LiteralCollection", "mixed TermCollection", "nested TermCollection"} {
			t.Run(sample.name+"/"+layout, func(t *testing.T) {
				makeFile := func(value sst.Literal, label string) []byte {
					return reversibleDiffFile(t, "urn:uuid:f6fc6500-ae69-4b77-86c8-73692e5af61c", func(graph sst.NamedGraph) {
						var object sst.Term = value
						switch layout {
						case "LiteralCollection":
							object = sst.NewLiteralCollection(value, value)
						case "mixed TermCollection":
							object = graph.CreateCollection(sst.String("member"), value)
						case "nested TermCollection":
							object = graph.CreateCollection(sst.String("outer"), graph.CreateCollection(sst.String("inner"), value))
						}
						node := graph.CreateIRINode("Value")
						node.AddStatement(rdfs.Comment, object)
						node.AddStatement(rdfs.Label, sst.String(label))
					})
				}
				from, to := makeFile(sample.from, "before"), makeFile(sample.to, "after")
				checkReversibleDiff(t, from, to)
				for _, direction := range []bool{true, false} {
					base, target := from, to
					if !direction {
						base, target = to, from
					}
					var delta bytes.Buffer
					rows, err := sst.SstWriteDiff(diffTestReader(base), diffTestReader(target), &delta, true)
					require.NoError(t, err)
					if !sample.changed {
						for _, row := range expandedDiffRows(rows) {
							if row.Flag != sst.TripleEqual {
								require.Equal(t, "rdfs:label", row.Pred, "unchanged floating-point representations must not appear in the Diff")
							}
						}
					}
					graph, err := sst.SstReadDiff(sst.DefaultTriplexMode, diffTestReader(base), diffTestReader(delta.Bytes()))
					require.NoError(t, err)
					defer graph.Stage().Close()
					var rebuilt bytes.Buffer
					require.NoError(t, graph.SstWrite(&rebuilt))
					require.Equal(t, target, rebuilt.Bytes())
				}
			})
		}
	}
}
