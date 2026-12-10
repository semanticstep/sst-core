// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst_test

import (
	"bytes"
	"io"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/vocabularies/lci"
	"github.com/semanticstep/sst-core/vocabularies/rdfs"
	"github.com/semanticstep/sst-core/vocabularies/xsd"
	"github.com/stretchr/testify/require"
)

// TestReversibleDiffLiteralTypes checks reversible changes across supported Literal datatypes.
func TestReversibleDiffLiteralTypes(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		from, to               sst.Term
		fromDisplay, toDisplay string
	}{
		{"byte", sst.Byte(-1), sst.Byte(2), "-1", "2"},
		{"short", sst.Short(-123), sst.Short(234), "-123", "234"},
		{"int", sst.Int(-12345), sst.Int(23456), "-12345", "23456"},
		{"long", sst.Long(-12345678901), sst.Long(23456789012), "-12345678901", "23456789012"},
		{"unsignedByte", sst.UnsignedByte(1), sst.UnsignedByte(250), "1", "250"},
		{"unsignedShort", sst.UnsignedShort(1), sst.UnsignedShort(60000), "1", "60000"},
		{"unsignedInt", sst.UnsignedInt(1), sst.UnsignedInt(4000000000), "1", "4000000000"},
		{"unsignedLong", sst.UnsignedLong(1), sst.UnsignedLong(10000000000), "1", "10000000000"},
		{"float", sst.Float(1.25), sst.Float(2.5), "1.25", "2.5"},
		{"double", sst.Double(1.25), sst.Double(2.5), "1.25", "2.50"},
		{"boolean", sst.Boolean(false), sst.Boolean(true), "false", "true"},
		{"language", sst.LangString{Val: "same", LangTag: "en"}, sst.LangString{Val: "same", LangTag: "de"}, `"same"@en`, `"same"@de`},
		{"language region", sst.LangStringOf("Hill", "en-NZ"), sst.LangStringOf("山", "zh-Hant-TW"), `"Hill"@en-NZ`, `"山"@zh-Hant-TW`},
		{"language boundary", sst.LangStringOf("aen-", "NZ"), sst.LangStringOf("a", "en-NZ"), `"aen-"@NZ`, `"a"@en-NZ`},
		{"language collection", sst.NewLiteralCollection(sst.LangStringOf("one", "en-NZ")), sst.NewLiteralCollection(sst.LangStringOf("two", "zh-Hant-TW")), `( "one"@en-NZ )`, `( "two"@zh-Hant-TW )`},
		{"dateTime", sst.TypedString{Val: "2026-01-01T00:00:00", Type: xsd.DateTime}, sst.TypedString{Val: "2026-02-01T00:00:00", Type: xsd.DateTime}, `"2026-01-01T00:00:00"^^xsd:dateTime`, `"2026-02-01T00:00:00"^^xsd:dateTime`},
		{"dateTimeStamp", sst.TypedString{Val: "2026-01-01T00:00:00Z", Type: xsd.DateTimeStamp}, sst.TypedString{Val: "2026-02-01T00:00:00Z", Type: xsd.DateTimeStamp}, `"2026-01-01T00:00:00Z"^^xsd:dateTimeStamp`, `"2026-02-01T00:00:00Z"^^xsd:dateTimeStamp`},
		{"collectionType", sst.NewLiteralCollection(sst.Byte(1)), sst.NewLiteralCollection(sst.IntegerOf(1)), "( 1 )", "( 1 )"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			makeFile := func(value sst.Term) []byte {
				return reversibleDiffFile(t, "urn:uuid:c1efcf54-3e8e-4cc7-a7d1-82a9f613a361", func(g sst.NamedGraph) { g.CreateIRINode("Value", lci.Person).AddStatement(rdfs.Comment, value) })
			}
			from, to := makeFile(tc.from), makeFile(tc.to)
			rows, err := sst.SstDiffWrite(diffTestReader(from), diffTestReader(to), io.Discard, true)
			require.NoError(t, err)
			require.Equal(t, []sst.DiffTriple{
				{Flag: sst.TripleRemoved, Sub: ":Value", Pred: "rdfs:comment", Obj: tc.fromDisplay},
				{Flag: sst.TripleAdded, Sub: ":Value", Pred: "rdfs:comment", Obj: tc.toDisplay},
			}, expandedDiffRows(rows))
			checkReversibleDiff(t, from, to)
		})
	}
}

// TestReversibleDiffLiteralChangeBesideLiteralCollection verifies that a
// lexically earlier replacement does not corrupt the unchanged collection.
func TestReversibleDiffLiteralChangeBesideLiteralCollection(t *testing.T) {
	makeFile := func(label string) []byte {
		return reversibleDiffFile(t, "urn:uuid:910a9f88-e5c6-5e82-b394-5d366cafe88f", func(g sst.NamedGraph) {
			node := g.CreateIRINode("Node", lci.Person)
			node.AddStatement(rdfs.Label, sst.String(label))
			node.AddStatement(
				rdfs.Comment,
				sst.NewLiteralCollection(sst.IntegerOf(1), sst.IntegerOf(2), sst.IntegerOf(2)),
			)
		})
	}

	from, to := makeFile("before"), makeFile("after")
	var diff bytes.Buffer
	rows, err := sst.SstDiffWrite(diffTestReader(from), diffTestReader(to), &diff, true)
	require.NoError(t, err)
	require.Equal(t, []sst.DiffTriple{
		{Flag: sst.TripleRemoved, Sub: ":Node", Pred: "rdfs:label", Obj: `"before"`},
		{Flag: sst.TripleAdded, Sub: ":Node", Pred: "rdfs:label", Obj: `"after"`},
	}, expandedDiffRows(rows))
	checkReversibleDiff(t, from, to)
}
