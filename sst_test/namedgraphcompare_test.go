// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst_test

import (
	"bufio"
	"strings"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/sst_test/testutil"
	"github.com/stretchr/testify/require"
)

func comparisonGraph(t *testing.T, triples string) sst.NamedGraph {
	t.Helper()
	const prefix = `
@prefix ex: <urn:sst:compare#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
<urn:sst:compare> a owl:Ontology .
`
	stage, err := sst.RdfRead(bufio.NewReader(strings.NewReader(prefix+triples)),
		sst.RdfFormatTurtle, sst.StrictHandler, sst.DefaultTriplexMode)
	require.NoError(t, err)
	t.Cleanup(stage.Close)
	require.Len(t, stage.NamedGraphs(), 1)
	return stage.NamedGraphs()[0]
}

func TestCompareNamedGraphsDetectsSemanticDifferences(t *testing.T) {
	t.Run("renamed Blank Node is equivalent", func(t *testing.T) {
		left := comparisonGraph(t, `ex:root ex:p _:first . _:first ex:label "same" .`)
		right := comparisonGraph(t, `ex:root ex:p _:second . _:second ex:label "same" .`)
		require.NoError(t, testutil.CompareNamedGraphs(left, right))
	})
	t.Run("Literal value", func(t *testing.T) {
		left := comparisonGraph(t, `ex:root ex:p "one" .`)
		right := comparisonGraph(t, `ex:root ex:p "two" .`)
		require.Error(t, testutil.CompareNamedGraphs(left, right))
	})
	t.Run("Blank Node sharing", func(t *testing.T) {
		left := comparisonGraph(t, `
ex:root ex:p _:first ; ex:q _:first ; ex:r _:second .
_:first ex:label "same" .
_:second ex:label "same" .`)
		right := comparisonGraph(t, `
ex:root ex:p _:first ; ex:q _:second ; ex:r _:second .
_:first ex:label "same" .
_:second ex:label "same" .`)
		require.Error(t, testutil.CompareNamedGraphs(left, right))
	})
	t.Run("Collection order", func(t *testing.T) {
		left := comparisonGraph(t, `ex:root ex:p ( ex:a ex:b ) . ex:a a ex:Thing . ex:b a ex:Thing .`)
		right := comparisonGraph(t, `ex:root ex:p ( ex:b ex:a ) . ex:a a ex:Thing . ex:b a ex:Thing .`)
		require.Error(t, testutil.CompareNamedGraphs(left, right))
	})
	t.Run("nested Collection order", func(t *testing.T) {
		left := comparisonGraph(t, `ex:root ex:p ( ( ex:a ex:b ) ex:a ) . ex:a a ex:Thing . ex:b a ex:Thing .`)
		right := comparisonGraph(t, `ex:root ex:p ( ( ex:b ex:a ) ex:a ) . ex:a a ex:Thing . ex:b a ex:Thing .`)
		require.Error(t, testutil.CompareNamedGraphs(left, right))
	})
	t.Run("repeated Collection member", func(t *testing.T) {
		left := comparisonGraph(t, `ex:root ex:p ( ex:a ex:a ex:b ) . ex:a a ex:Thing . ex:b a ex:Thing .`)
		right := comparisonGraph(t, `ex:root ex:p ( ex:a ex:b ex:b ) . ex:a a ex:Thing . ex:b a ex:Thing .`)
		require.Error(t, testutil.CompareNamedGraphs(left, right))
	})
	t.Run("LiteralCollection datatype", func(t *testing.T) {
		left := comparisonGraph(t, `ex:root ex:p ( 1 2 ) .`)
		right := comparisonGraph(t, `ex:root ex:p ( "1" "2" ) .`)
		require.Error(t, testutil.CompareNamedGraphs(left, right))
	})
}
