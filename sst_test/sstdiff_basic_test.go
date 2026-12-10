// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst_test

import (
	"bufio"
	"bytes"
	"io"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/vocabularies/lci"
	"github.com/semanticstep/sst-core/vocabularies/rdfs"
	"github.com/stretchr/testify/require"
)

// TestSstDiffBasicSnapshotMatrix covers no-op, creation, deletion, and modification without Blank Nodes.
func TestSstDiffBasicSnapshotMatrix(t *testing.T) {
	empty := reversibleDiffFile(t, "urn:uuid:104c6f38-942f-46d0-aa14-a9a34ff2c814", func(sst.NamedGraph) {})
	one := reversibleDiffFile(t, "urn:uuid:104c6f38-942f-46d0-aa14-a9a34ff2c814", func(g sst.NamedGraph) {
		g.CreateIRINode("A", lci.Person).AddStatement(rdfs.Label, sst.String("one"))
	})
	two := reversibleDiffFile(t, "urn:uuid:104c6f38-942f-46d0-aa14-a9a34ff2c814", func(g sst.NamedGraph) {
		a := g.CreateIRINode("A", lci.Person)
		a.AddStatement(rdfs.Label, sst.String("two"))
		a.AddStatement(lci.Contains, g.CreateIRINode("B", lci.Person))
	})
	for _, tc := range []struct {
		name     string
		from, to []byte
	}{
		{"empty to empty", empty, empty},
		{"empty to populated", empty, one},
		{"populated to empty", one, empty},
		{"add node and modify triples", one, two},
	} {
		t.Run(tc.name, func(t *testing.T) { checkReversibleDiff(t, tc.from, tc.to) })
	}
}

// TestSstDiffWriteValidatesArgumentsAndGraphIRI checks failures before an envelope is emitted.
func TestSstDiffWriteValidatesArgumentsAndGraphIRI(t *testing.T) {
	valid := reversibleDiffFile(t, "urn:uuid:944d971c-398c-44bc-bd8f-1f8a3392fba4", func(sst.NamedGraph) {})
	other := reversibleDiffFile(t, "urn:uuid:f1ade189-0cca-443a-a930-d0ce2dad44fd", func(sst.NamedGraph) {})
	for name, call := range map[string]func() error{
		"missing from": func() error {
			_, err := sst.SstDiffWrite(nil, diffTestReader(valid), io.Discard, false)
			return err
		},
		"missing to": func() error {
			_, err := sst.SstDiffWrite(diffTestReader(valid), nil, io.Discard, false)
			return err
		},
		"missing writer": func() error {
			_, err := sst.SstDiffWrite(diffTestReader(valid), diffTestReader(valid), nil, false)
			return err
		},
		"different graph IRI": func() error {
			_, err := sst.SstDiffWrite(diffTestReader(valid), diffTestReader(other), io.Discard, false)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) { require.Error(t, call()) })
	}
	graph, rows, err := sst.SstDiffRead(sst.DefaultTriplexMode, nil, bufio.NewReader(bytes.NewReader(nil)), true, true)
	require.Error(t, err)
	require.Nil(t, graph)
	require.Nil(t, rows)
}
