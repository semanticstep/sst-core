// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bufio"
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIssue936NestedBlankNodeIndentation(t *testing.T) {
	input := `
@prefix foaf: <http://xmlns.com/foaf/0.1/> .
@prefix owl: <http://www.w3.org/2002/07/owl#> .

<urn:uuid:9c30485b-fc21-41fa-a654-abc9c6ed6089> a owl:Ontology .
[ foaf:name "Alice" ] foaf:knows [
    foaf:name "Bob" ;
    foaf:knows [
        foaf:name "Eve" ] ;
    foaf:mbox <mailto:bob@example.com> ] .
`
	stage, err := RdfRead(
		bufio.NewReader(strings.NewReader(input)),
		RdfFormatTurtle,
		StrictHandler,
		DefaultTriplexMode,
	)
	require.NoError(t, err)

	var output bytes.Buffer
	require.NoError(t, stage.NamedGraphs()[0].RdfWrite(&output, RdfFormatTurtle))

	require.Contains(t, output.String(), `<http://xmlns.com/foaf/0.1/knows> [
  <http://xmlns.com/foaf/0.1/knows> [
    <http://xmlns.com/foaf/0.1/name> "Eve"
  ] ;
  <http://xmlns.com/foaf/0.1/mbox> <mailto:bob@example.com> ;
  <http://xmlns.com/foaf/0.1/name> "Bob"
] ;
  <http://xmlns.com/foaf/0.1/name> "Alice" .`)
}
