// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package defaultderive

import (
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/stretchr/testify/require"
)

func TestSortedLiteralValuesFormatLikeFmt(t *testing.T) {
	terms := []sst.Term{
		sst.String(""), sst.String("a"), sst.IntegerOf(-7), sst.IntegerOf(0), sst.Long(3), sst.Float(1.5),
		sst.Double(0), sst.Double(math.Copysign(0, -1)), sst.Double(1e21), sst.Double(1e20), sst.Double(1e6),
		sst.Double(1e-5), sst.Double(0.0001), sst.Double(-2.5e-300), sst.Double(math.MaxFloat64),
		sst.Double(math.Inf(1)), sst.Double(math.Inf(-1)), sst.Double(math.NaN()),
		sst.Boolean(true), sst.LangString{Val: "x", LangTag: "en"},
		sst.NewLiteralCollection(sst.Double(1), sst.Double(-0.5)), sst.NewLiteralCollection(sst.String(""), sst.String("b")),
	}
	r := rand.New(rand.NewPCG(1, 2))
	// Enough terms for several shards, with values repeated across them.
	for range 100000 {
		switch r.IntN(4) {
		case 0:
			terms = append(terms, sst.Double(r.NormFloat64()*math.Pow(10, float64(r.IntN(40)-20))))
		case 1:
			terms = append(terms, sst.IntegerOf(int64(r.IntN(1000))))
		case 2:
			terms = append(terms, sst.String(fmt.Sprintf("s%d", r.IntN(5000))))
		default:
			terms = append(terms, sst.NewLiteralCollection(sst.Double(float64(r.IntN(100))/8), sst.Double(r.Float64())))
		}
	}

	formatted := map[string]struct{}{}
	add := func(l sst.Literal) {
		if v := fmt.Sprintf("%v", l); v != "" {
			formatted[v] = struct{}{}
		}
	}
	for _, term := range terms {
		switch term := term.(type) {
		case sst.LiteralCollection:
			term.ForMembers(func(_ int, l sst.Literal) { add(l) })
		case sst.Literal:
			add(term)
		}
	}
	want := make([]string, 0, len(formatted))
	for v := range formatted {
		want = append(want, v)
	}
	slices.Sort(want)

	require.Equal(t, want, sortedLiteralValues(terms))
	require.Nil(t, sortedLiteralValues(nil))
	require.Nil(t, sortedLiteralValues([]sst.Term{sst.String("")}))
}
