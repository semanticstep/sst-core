// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst_test

import (
	"bufio"
	"bytes"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/vocabularies/rdfs"
	"github.com/semanticstep/sst-core/vocabularies/xsd"
	"github.com/stretchr/testify/require"
)

func TestTypedStringDatatypeInputs(t *testing.T) {
	for _, datatype := range []sst.ElementInformer{xsd.Date, xsd.DateTime, xsd.DateTimeStamp} {
		t.Run(datatype.VocabularyElement().Name, func(t *testing.T) {
			stage := sst.OpenStage(sst.DefaultTriplexMode)
			defer stage.Close()
			node, err := stage.IBNodeByVocabulary(datatype)
			require.NoError(t, err)
			lexical := "2026-02-25T11:35:51Z"
			if datatype.VocabularyElement().Name == "date" {
				lexical = "2026-02-25"
			}
			var expected []byte
			for _, input := range []sst.Node{datatype, datatype.VocabularyElement(), datatype.VocabularyElement().IRI(), node} {
				value := sst.TypedStringOf(lexical, input)
				data := reversibleDiffFile(t, "urn:uuid:82a79760-b431-4a12-851b-b832a45ed62c", func(graph sst.NamedGraph) {
					root := graph.CreateIRINode("Value")
					root.AddStatement(rdfs.Comment, &value)
					root.AddStatement(rdfs.Label, sst.NewLiteralCollection(value, sst.TypedStringOf(value.Val, datatype)))
				})
				if expected == nil {
					expected = data
				}
				require.Equal(t, expected, data, "datatype input form must not affect stored bytes")
			}
		})
	}
}

func TestTypedStringRdfEscaping(t *testing.T) {
	for _, datatype := range []sst.Node{xsd.DateTime, xsd.DateTimeStamp} {
		for _, lexical := range []string{" \t2026-02-25T11:35:51Z\r\n", "quoted \"value\" \\ 中文\nnext line"} {
			for _, format := range []sst.RdfFormat{sst.RdfFormatTurtle, sst.RdfFormatTriG} {
				stage := sst.OpenStage(sst.DefaultTriplexMode)
				graph := stage.CreateNamedGraph(sst.IRI("urn:sst:literal-escaping"))
				graph.CreateIRINode("Value").AddStatement(rdfs.Comment, sst.TypedStringOf(lexical, datatype))
				var output bytes.Buffer
				require.NoError(t, graph.RdfWrite(&output, format))
				stage.Close()
				loaded, err := sst.RdfRead(bufio.NewReader(&output), format, sst.StrictHandler, sst.DefaultTriplexMode)
				require.NoError(t, err)
				value := loaded.NamedGraph(sst.IRI("urn:sst:literal-escaping")).GetIRINodeByFragment("Value").GetObjects(rdfs.Comment)[0].(sst.TypedString)
				require.Equal(t, lexical, value.Val)
				require.Equal(t, datatype.(sst.Elementer).VocabularyElement().IRI(), value.DataType().IRI())
				loaded.Close()
			}
		}
	}
}

func TestLangStringPointerStorage(t *testing.T) {
	value := sst.LangStringOf("a quoted \"label\"\n中文", "en-NZ")
	makeFile := func(literal sst.Literal) []byte {
		return reversibleDiffFile(t, "urn:uuid:bf9c67a3-817b-4b15-80fa-04014b4fe550", func(graph sst.NamedGraph) {
			graph.CreateIRINode("Value").AddStatement(rdfs.Comment, literal)
		})
	}
	require.Equal(t, makeFile(value), makeFile(&value))
}

func TestLiteralDumpPrecisionAndEscaping(t *testing.T) {
	for _, sample := range []struct {
		value sst.Literal
		want  string
	}{
		{sst.Double(1.001), "1.001"},
		{sst.Double(1.002), "1.002"},
		{sst.Double(0.000001), "0.000001"},
		{sst.TypedStringOf("2026-02-25T11:35:51Z", xsd.DateTime), `"2026-02-25T11:35:51Z"^^xsd:dateTime`},
		{sst.String("a\"b\nc\\d"), `"a\"b\nc\\d"`},
		{sst.LangStringOf("a\"b\nc\\d", "en"), `"a\"b\nc\\d"@en`},
	} {
		stage := sst.OpenStage(sst.DefaultTriplexMode)
		graph := stage.CreateNamedGraph(sst.IRI("urn:sst:literal-display"))
		root := graph.CreateIRINode("Value")
		root.AddStatement(rdfs.Comment, sample.value)
		rows := root.DumpTriples()
		require.Len(t, rows, 1)
		require.Equal(t, sample.want, rows[0][2])
		stage.Close()
	}
}

func TestNewTypedStringValidation(t *testing.T) {
	for _, sample := range []struct {
		lexical  string
		datatype sst.Node
		valid    bool
	}{
		{"2026-02-25", xsd.Date, true},
		{"2026-02-30", xsd.Date, false},
		{"0000-02-29Z", xsd.Date, true},
		{"2026-02-25+14:00", xsd.Date, true},
		{"2026-02-25+14:01", xsd.Date, false},
		{"2026-02-25T11:35:51Z", xsd.DateTime, true},
		{"2026-02-25T11:35:51", xsd.DateTime, true},
		{"2026-02-25T11:35:51", xsd.DateTimeStamp, false},
		{"2026-02-30T11:35:51Z", xsd.DateTime, false},
		{"2026-02-25T11:35:51+14:01", xsd.DateTime, false},
		{" \t2024-02-29T24:00:00.000Z\r\n", xsd.DateTimeStamp, true},
		{"10000000000000000000000-02-29T11:35:51.1234567890123456789Z", xsd.DateTimeStamp, true},
		{"not-a-date", xsd.DateTime, false},
	} {
		value, err := sst.NewTypedString(sample.lexical, sample.datatype)
		if sample.valid {
			require.NoError(t, err)
			require.Equal(t, sample.lexical, value.Val)
			require.Equal(t, sample.datatype.IRI(), value.DataType().IRI())
		} else {
			require.ErrorIs(t, err, sst.ErrInvalidLiteral)
		}
	}
	stage := sst.OpenStage(sst.DefaultTriplexMode)
	defer stage.Close()
	graph := stage.CreateNamedGraph(sst.IRI("urn:sst:invalid-datatype"))
	for _, datatype := range []sst.Node{nil, xsd.Decimal, xsd.String, graph.CreateCollection(sst.String("member")), graph.CreateBlankNode()} {
		_, err := sst.NewTypedString("2026-02-25T11:35:51Z", datatype)
		require.ErrorIs(t, err, sst.ErrUnsupportedLiteral)
	}
}
