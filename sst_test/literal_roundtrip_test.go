// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst_test

import (
	"bufio"
	"bytes"
	"fmt"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	_ "github.com/semanticstep/sst-core/vocabularies/dict"
	"github.com/semanticstep/sst-core/vocabularies/rdf"
	"github.com/semanticstep/sst-core/vocabularies/rdfs"
	"github.com/semanticstep/sst-core/vocabularies/xsd"
	"github.com/stretchr/testify/require"
)

// TestSupportedLiteralRoundTrip covers all 21 supported XSD datatypes and
// rdf:langString through the public API, SST, Turtle, and TriG. Integer has
// separate small and large samples to exercise both binary encodings.
func TestSupportedLiteralRoundTrip(t *testing.T) {
	typed := func(lexical string, datatype sst.Node) sst.TypedString {
		value, err := sst.NewTypedString(lexical, datatype)
		require.NoError(t, err)
		return value
	}
	largeInteger, err := sst.NewInteger("123456789012345678901234567890")
	require.NoError(t, err)
	decimal, err := sst.NewDecimal("12345678901234567890.12345678901234567890")
	require.NoError(t, err)

	samples := []struct {
		name     string
		datatype sst.Node
		value    sst.Literal
	}{
		{"string", xsd.String, sst.String("Hello \"SST\"\n\\中文")},
		{"boolean", xsd.Boolean, sst.Boolean(true)},
		{"decimal", xsd.Decimal, decimal},
		{"integer", xsd.Integer, sst.IntegerOf(42)},
		{"integer-large", xsd.Integer, largeInteger},
		{"double", xsd.Double, sst.Double(1.2345678901234567)},
		{"float", xsd.Float, sst.Float(1.25)},
		{"byte", xsd.Byte, sst.Byte(-128)},
		{"short", xsd.Short, sst.Short(-32768)},
		{"int", xsd.Int, sst.Int(-2147483648)},
		{"long", xsd.Long, sst.Long(-9223372036854775808)},
		{"unsignedByte", xsd.UnsignedByte, sst.UnsignedByte(255)},
		{"unsignedShort", xsd.UnsignedShort, sst.UnsignedShort(65535)},
		{"unsignedInt", xsd.UnsignedInt, sst.UnsignedInt(4294967295)},
		{"unsignedLong", xsd.UnsignedLong, sst.UnsignedLong(18446744073709551615)},
		{"date", xsd.Date, typed("2026-02-25+14:00", xsd.Date)},
		{"dateTime", xsd.DateTime, typed("2026-02-25T11:35:51", xsd.DateTime)},
		{"dateTimeStamp", xsd.DateTimeStamp, typed("2026-02-25T11:35:51Z", xsd.DateTimeStamp)},
		{"positiveInteger", xsd.PositiveInteger, typed("123456789012345678901234567890", xsd.PositiveInteger)},
		{"nonNegativeInteger", xsd.NonNegativeInteger, typed("0", xsd.NonNegativeInteger)},
		{"negativeInteger", xsd.NegativeInteger, typed("-123456789012345678901234567890", xsd.NegativeInteger)},
		{"nonPositiveInteger", xsd.NonPositiveInteger, typed("-000", xsd.NonPositiveInteger)},
		{"langString", rdf.LangString, sst.LangStringOf("Hallo Welt", "de")},
	}

	const graphIRI sst.IRI = "urn:sst:literal-roundtrip"
	const valuePredicate sst.IRI = "urn:sst:literal-roundtrip#value"
	const listPredicate sst.IRI = "urn:sst:literal-roundtrip#list"
	const mixedPredicate sst.IRI = "urn:sst:literal-roundtrip#mixed"
	for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
		for _, sample := range samples {
			t.Run(fmt.Sprintf("%s/mode%d", sample.name, mode), func(t *testing.T) {
				stage := sst.OpenStage(mode)
				t.Cleanup(stage.Close)
				graph := stage.CreateNamedGraph(graphIRI)
				root := graph.CreateIRINode("Root")
				member := graph.CreateIRINode("Member")
				member.AddStatement(rdfs.Label, sst.String("member"))
				root.AddStatement(valuePredicate, sample.value)
				root.AddStatement(listPredicate, sst.NewLiteralCollection(sample.value, sample.value))
				root.AddStatement(mixedPredicate, graph.CreateCollection(member, sample.value))

				checkLiteral := func(t *testing.T, actual sst.Term) {
					t.Helper()
					literal, ok := actual.(sst.Literal)
					require.True(t, ok)
					require.Equal(t, sample.datatype.IRI(), literal.DataType().IRI())
					require.Equal(t, sample.value, literal)
				}
				check := func(t *testing.T, graph sst.NamedGraph) {
					t.Helper()
					root := graph.GetIRINodeByFragment("Root")
					require.NotNil(t, root)
					values := root.GetObjects(valuePredicate)
					require.Len(t, values, 1)
					checkLiteral(t, values[0])
					require.True(t, root.CheckTriple(valuePredicate, sample.value))
					lists := root.GetObjects(listPredicate)
					require.Len(t, lists, 1)
					list, ok := lists[0].(sst.LiteralCollection)
					require.True(t, ok)
					require.Equal(t, 2, list.MemberCount())
					checkLiteral(t, list.Member(0))
					checkLiteral(t, list.Member(1))
					mixed := root.GetObjects(mixedPredicate)
					require.Len(t, mixed, 1)
					collection, ok := mixed[0].(sst.TermCollection)
					require.True(t, ok)
					members := collection.Members()
					require.Len(t, members, 2)
					require.Equal(t, member.IRI(), members[0].(sst.IBNode).IRI())
					checkLiteral(t, members[1])
				}

				// Verify values created through the public API.
				check(t, graph)

				// Verify SST serialization, deserialization, and byte-exact rewriting.
				var binary bytes.Buffer
				require.NoError(t, graph.SstWrite(&binary))
				loaded, err := sst.SstRead(bufio.NewReader(bytes.NewReader(binary.Bytes())), mode)
				require.NoError(t, err)
				t.Cleanup(loaded.Stage().Close)
				check(t, loaded)
				var rewritten bytes.Buffer
				require.NoError(t, loaded.SstWrite(&rewritten))
				require.Equal(t, binary.Bytes(), rewritten.Bytes())

				// Verify both supported RDF export/import paths.
				for _, format := range []struct {
					name  string
					value sst.RdfFormat
				}{
					{"Turtle", sst.RdfFormatTurtle},
					{"TriG", sst.RdfFormatTriG},
				} {
					t.Run(format.name, func(t *testing.T) {
						var output bytes.Buffer
						require.NoError(t, loaded.RdfWrite(&output, format.value))
						imported, err := sst.RdfRead(bufio.NewReader(&output), format.value, sst.StrictHandler, mode)
						require.NoError(t, err)
						t.Cleanup(imported.Close)
						check(t, imported.NamedGraph(graphIRI))
					})
				}
			})
		}
	}
}
