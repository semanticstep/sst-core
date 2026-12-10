// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tggo/goRDFlib/shacl"
)

func TestRdfTypeAbbreviationOnlyInPredicatePosition(t *testing.T) {
	for _, format := range []RdfFormat{RdfFormatTurtle, RdfFormatTriG} {
		t.Run(fmt.Sprint(format), func(t *testing.T) {
			var output bytes.Buffer
			writer := newTripleWriter(&output, format)
			writer.Namespaces["urn:test"] = "ex"
			writer.Namespaces["http://www.w3.org/1999/02/22-rdf-syntax-ns"] = "rdf"
			typeIRI := IRI(shacl.RDFType)
			for _, triple := range []rdfTriple{
				{Subj: typeIRI, Pred: IRI("urn:test#p"), Obj: IRI("urn:test#Object")},
				{Subj: IRI("urn:test#Subject"), Pred: IRI("urn:test#p"), Obj: typeIRI},
				{Subj: IRI("urn:test#Subject"), Pred: typeIRI, Obj: IRI("urn:test#Class")},
			} {
				require.NoError(t, writer.write(nil, triple))
			}
			require.NoError(t, writer.close())
			graph, err := shacl.LoadTurtle(strings.NewReader(`@prefix ex: <urn:test#> .
@prefix rdf: <http://www.w3.org/1999/02/22-rdf-syntax-ns#> .
`+output.String()), "")
			require.NoError(t, err, output.String())
			require.Len(t, graph.All(nil, nil, nil), 3)
			require.Equal(t, []shacl.Term{shacl.IRI(shacl.RDFType)}, graph.Objects(shacl.IRI("urn:test#Subject"), shacl.IRI("urn:test#p")))
			require.Equal(t, []shacl.Term{shacl.IRI("urn:test#Object")}, graph.Objects(shacl.IRI(shacl.RDFType), shacl.IRI("urn:test#p")))
			require.Equal(t, []shacl.Term{shacl.IRI("urn:test#Class")}, graph.Objects(shacl.IRI("urn:test#Subject"), shacl.IRI(shacl.RDFType)))
		})
	}
}
