// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst_test

import (
	"bufio"
	"strings"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/sst_test/testutil"
	_ "github.com/semanticstep/sst-core/vocabularies/dict"
	"github.com/stretchr/testify/require"
)

func TestNamedGraphSstRoundTripInvariant(t *testing.T) {
	const turtle = `
@prefix ex: <urn:sst:roundtrip#> .
@prefix p: <urn:sst:roundtrip-schema#> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .
@prefix xsd: <http://www.w3.org/2001/XMLSchema#> .

<urn:sst:roundtrip> a owl:Ontology .

ex:root
    p:shared _:shared ;
    p:sharedAgain _:shared ;
    p:mixed (
        ex:first
        _:shared
        "repeat"
        "repeat"
        ( _:inner "nested" )
    ) ;
    p:homogeneousNumbers ( 1 2 3 ) ;
    p:boolean true ;
    p:decimal "12.50"^^xsd:decimal ;
    p:language "hello"@en .

_:shared
    a p:Part ;
    p:name "shared blank node" ;
    p:child _:inner .

_:inner
    a p:Part ;
    p:flag false .

ex:first a p:Part .
`

	stage, err := sst.RdfRead(
		bufio.NewReader(strings.NewReader(turtle)),
		sst.RdfFormatTurtle,
		sst.StrictHandler,
		sst.DefaultTriplexMode,
	)
	require.NoError(t, err)
	t.Cleanup(stage.Close)
	require.Len(t, stage.NamedGraphs(), 1)

	original := stage.NamedGraphs()[0]
	require.GreaterOrEqual(t, original.Info().NumberOfBlankNodes, 2)
	// The homogeneous numeric list is stored as a LiteralCollection, so only the
	// mixed outer list and its nested list count as TermCollections.
	require.GreaterOrEqual(t, original.Info().NumberOfTermCollections, 2)

	testutil.AssertNamedGraphSstRoundTrip(t, original)
}
