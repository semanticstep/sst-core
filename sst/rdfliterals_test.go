// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"math"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFromReaderToStage_UUIDNamedGraphLiterals(t *testing.T) {
	type args struct {
		tripleInput string
		graphID     uuid.UUID
		readHandler readErrorHandler
	}
	tests := []struct {
		name           string
		args           args
		errorAssertion assert.ErrorAssertionFunc
		graphAssertion assert.ValueAssertionFunc
	}{
		{
			name: "simple_string",
			args: args{
				tripleInput: "<urn:uuid:bbfd21e7-b3e8-46ca-9b28-8d582cefb514#thing> <http://www.w3.org/2000/01/rdf-schema#comment> \"This is a\\nlong string\\nwith\\n\\ttabs\\nand spaces.\" .",
				graphID:     uuid.MustParse("bbfd21e7-b3e8-46ca-9b28-8d582cefb514"),
				readHandler: StrictHandler,
			},
			errorAssertion: assert.NoError,
			graphAssertion: func(t assert.TestingT, g interface{}, _ ...interface{}) bool {
				graph := g.(NamedGraph)
				assert.Equal(t, 2, graph.IRINodeCount())
				d := graph.GetIRINodeByFragment("thing")
				assert.NotNil(t, d)
				return assert.NoError(t, d.ForAll(func(_ int, s, p IBNode, o Term) error {
					if d == s {
						assert.Equal(t, "This is a\nlong string\nwith\n\ttabs\nand spaces.", string(o.(String)))
					}
					return nil
				}))
			},
		},
		{
			name: "en_string",
			args: args{
				tripleInput: "<urn:uuid:d8250979-a218-405f-af73-94edf4272fc6#thing> <http://www.w3.org/2000/01/rdf-schema#comment> \"english string\"@en .",
				graphID:     uuid.MustParse("d8250979-a218-405f-af73-94edf4272fc6"),
				readHandler: StrictHandler,
			},
			errorAssertion: assert.NoError,
			graphAssertion: func(t assert.TestingT, g interface{}, _ ...interface{}) bool {
				graph := g.(NamedGraph)
				assert.Equal(t, 2, graph.IRINodeCount())
				d := graph.GetIRINodeByFragment("thing")
				assert.NotNil(t, d)
				return assert.NoError(t, d.ForAll(func(_ int, s, p IBNode, o Term) error {
					if d == s {
						l := o.(LangString)
						assert.Equal(t, "english string", l.Val)
						assert.Equal(t, "en", l.LangTag)
					}
					return nil
				}))
			},
		},
		{
			name: "boolean_true",
			args: args{
				tripleInput: "<urn:uuid:bbfd21e7-b3e8-46ca-9b28-8d582cefb514#thing> <http://www.w3.org/2000/01/rdf-schema#comment> true .",
				graphID:     uuid.MustParse("bbfd21e7-b3e8-46ca-9b28-8d582cefb514"),
				readHandler: StrictHandler,
			},
			errorAssertion: assert.NoError,
			graphAssertion: func(t assert.TestingT, g interface{}, _ ...interface{}) bool {
				graph := g.(NamedGraph)
				assert.Equal(t, 2, graph.IRINodeCount())
				d := graph.GetIRINodeByFragment("thing")
				assert.NotNil(t, d)
				return assert.NoError(t, d.ForAll(func(_ int, s, p IBNode, o Term) error {
					if d == s {
						assert.Equal(t, true, bool(o.(Boolean)))
					}
					return nil
				}))
			},
		},
		{
			name: "boolean_false",
			args: args{
				tripleInput: "<urn:uuid:bbfd21e7-b3e8-46ca-9b28-8d582cefb514#thing> <http://www.w3.org/2000/01/rdf-schema#comment> \"false\"^^<http://www.w3.org/2001/XMLSchema#boolean> .",
				graphID:     uuid.MustParse("bbfd21e7-b3e8-46ca-9b28-8d582cefb514"),
				readHandler: StrictHandler,
			},
			errorAssertion: assert.NoError,
			graphAssertion: func(t assert.TestingT, g interface{}, _ ...interface{}) bool {
				graph := g.(NamedGraph)
				assert.Equal(t, 2, graph.IRINodeCount())
				d := graph.GetIRINodeByFragment("thing")
				assert.NotNil(t, d)
				return assert.NoError(t, d.ForAll(func(_ int, s, p IBNode, o Term) error {
					if d == s {
						assert.Equal(t, false, bool(o.(Boolean)))
					}
					return nil
				}))
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reader := newTripleReader(strings.NewReader(tt.args.tripleInput), RdfFormatTurtle)
			st, err := fromReaderToStage(reader, DefaultTriplexMode, tt.args.readHandler)
			tt.errorAssertion(t, err)
			tt.graphAssertion(t, st.NamedGraphs()[0])
		})
	}
}

func TestFromReaderToStage_IRINamedGraphLiterals(t *testing.T) {
	type args struct {
		tripleInput string
		readHandler readErrorHandler
	}
	tests := []struct {
		name           string
		args           args
		errorAssertion assert.ErrorAssertionFunc
		stageAssertion assert.ValueAssertionFunc
	}{
		{
			name: "simple_string",
			args: args{
				tripleInput: "<http://example.com/graph#thing> <http://www.w3.org/2000/01/rdf-schema#comment> \"This is a\\nlong string\\nwith\\n\\ttabs\\nand spaces.\" .",
				readHandler: StrictHandler,
			},
			errorAssertion: assert.NoError,
			stageAssertion: func(t assert.TestingT, g interface{}, _ ...interface{}) bool {
				st := g.(Stage)
				graph := st.NamedGraphs()[0]
				assert.Equal(t, 2, graph.IRINodeCount())
				d := graph.GetIRINodeByFragment("thing")
				assert.NotNil(t, d)
				return assert.NoError(t, d.ForAll(func(_ int, s, p IBNode, o Term) error {
					if d == s {
						assert.Equal(t, "This is a\nlong string\nwith\n\ttabs\nand spaces.", string(o.(String)))
					}
					return nil
				}))
			},
		},
		{
			name: "en_string",
			args: args{
				tripleInput: "<http://example.com/graph#thing> <http://www.w3.org/2000/01/rdf-schema#comment> \"english string\"@en .",
				readHandler: StrictHandler,
			},
			errorAssertion: assert.NoError,
			stageAssertion: func(t assert.TestingT, g interface{}, _ ...interface{}) bool {
				st := g.(Stage)
				graph := st.NamedGraphs()[0]
				assert.Equal(t, 2, graph.IRINodeCount())
				d := graph.GetIRINodeByFragment("thing")
				assert.NotNil(t, d)
				return assert.NoError(t, d.ForAll(func(_ int, s, p IBNode, o Term) error {
					if d == s {
						l := o.(LangString)
						assert.Equal(t, "english string", l.Val)
						assert.Equal(t, "en", l.LangTag)
					}
					return nil
				}))
			},
		},
		{
			name: "boolean_true",
			args: args{
				tripleInput: "<http://example.com/graph#thing> <http://www.w3.org/2000/01/rdf-schema#comment> true .",
				readHandler: StrictHandler,
			},
			errorAssertion: assert.NoError,
			stageAssertion: func(t assert.TestingT, g interface{}, _ ...interface{}) bool {
				st := g.(Stage)
				graph := st.NamedGraphs()[0]
				assert.Equal(t, 2, graph.IRINodeCount())
				d := graph.GetIRINodeByFragment("thing")
				assert.NotNil(t, d)
				return assert.NoError(t, d.ForAll(func(_ int, s, p IBNode, o Term) error {
					if d == s {
						assert.Equal(t, true, bool(o.(Boolean)))
					}
					return nil
				}))
			},
		},
		{
			name: "boolean_false",
			args: args{
				tripleInput: "<http://example.com/graph#thing> <http://www.w3.org/2000/01/rdf-schema#comment> false .",
				readHandler: StrictHandler,
			},
			errorAssertion: assert.NoError,
			stageAssertion: func(t assert.TestingT, g interface{}, _ ...interface{}) bool {
				st := g.(Stage)
				graph := st.NamedGraphs()[0]
				assert.Equal(t, 2, graph.IRINodeCount())
				d := graph.GetIRINodeByFragment("thing")
				assert.NotNil(t, d)
				return assert.NoError(t, d.ForAll(func(_ int, s, p IBNode, o Term) error {
					if d == s {
						assert.Equal(t, false, bool(o.(Boolean)))
					}
					return nil
				}))
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reader := newTripleReader(strings.NewReader(tt.args.tripleInput), RdfFormatTurtle)
			st, err := fromReaderToStage(reader, DefaultTriplexMode, tt.args.readHandler)
			tt.errorAssertion(t, err)
			tt.stageAssertion(t, st)
		})
	}
}

func Test_Big_Literals(t *testing.T) {
}

// Expected values and boundary constants follow XSD 1.1 Part 2, sections 3.3
// and 3.4.13-3.4.25: https://www.w3.org/TR/xmlschema11-2/.
func TestRdfXSDNumericRoundTrip(t *testing.T) {
	cases := []struct {
		datatype, lexical string
		want              Literal
	}{
		{"byte", "-128", Byte(-128)},
		{"byte", "127", Byte(127)},
		{"byte", "-7", Byte(-7)},
		{"short", "-32768", Short(-32768)},
		{"short", "32767", Short(32767)},
		{"int", "-2147483648", Int(-2147483648)},
		{"int", "2147483647", Int(2147483647)},
		{"long", "-9223372036854775808", Long(-9223372036854775808)},
		{"long", "9223372036854775807", Long(9223372036854775807)},
		{"integer", "-9223372036854775808", IntegerOf(-9223372036854775808)},
		{"integer", "9223372036854775807", IntegerOf(9223372036854775807)},
		{"integer", " \t+00023\r\n", IntegerOf(23)},
		{"unsignedByte", "255", UnsignedByte(255)},
		{"unsignedByte", "0", UnsignedByte(0)},
		{"unsignedShort", "65535", UnsignedShort(65535)},
		{"unsignedInt", "4294967295", UnsignedInt(4294967295)},
		{"unsignedLong", "18446744073709551615", UnsignedLong(18446744073709551615)},
		{"unsignedLong", " +00023 ", UnsignedLong(23)},
		{"unsignedByte", "-0", UnsignedByte(0)},
		{"unsignedLong", "-000", UnsignedLong(0)},
		{"boolean", "true", Boolean(true)},
		{"boolean", "false", Boolean(false)},
		{"boolean", " \t1\r\n", Boolean(true)},
		{"boolean", "0", Boolean(false)},
		{"float", "+1.25e2", Float(125)},
		{"double", ".125", Double(0.125)},
		{"float", "3.4028234663852886e38", Float(math.MaxFloat32)},
		{"double", "1.7976931348623157e308", Double(math.MaxFloat64)},
		{"float", "1.401298464324817e-45", Float(math.SmallestNonzeroFloat32)},
		{"double", "4.9406564584124654e-324", Double(math.SmallestNonzeroFloat64)},
		{"float", "16777217", Float(16777216)}, // Round to the nearest representable binary32 value.
		{"float", " \tINF\r\n", Float(math.Inf(1))},
		{"double", "+INF", Double(math.Inf(1))},
		{"float", "-INF", Float(math.Inf(-1))},
		{"double", "-INF", Double(math.Inf(-1))},
		{"float", "NaN", Float(math.NaN())},
		{"double", "NaN", Double(math.NaN())},
		{"float", "-0", Float(math.Copysign(0, -1))},
		{"double", "-0", Double(math.Copysign(0, -1))},
		{"float", "1e39", Float(math.Inf(1))},
		{"double", "-1e999", Double(math.Inf(-1))},
		{"float", "-1e-999", Float(math.Copysign(0, -1))},
		{"double", "1e-999", Double(0)},
	}
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectTriplexMode, SubjectObjectTriplexMode} {
		for _, tc := range cases {
			t.Run(fmt.Sprintf("mode%d/%s/%q", mode, tc.datatype, tc.lexical), func(t *testing.T) {
				input := fmt.Sprintf(`:Root :value %q^^xsd:%s .
:Root :list ( %q^^xsd:%s %q^^xsd:%s ) .`, tc.lexical, tc.datatype, tc.lexical, tc.datatype, tc.lexical, tc.datatype)
				graph := readXSDTestGraph(t, input, mode)
				check := func(graph NamedGraph) {
					root := graph.GetIRINodeByFragment("Root")
					values := root.GetObjects(IRI(xsdTestBase + "#value"))
					require.Len(t, values, 1)
					assertXSDTestLiteral(t, tc.want, values[0])
					lists := root.GetObjects(IRI(xsdTestBase + "#list"))
					require.Len(t, lists, 1)
					list, ok := lists[0].(LiteralCollection)
					require.True(t, ok, "homogeneous lists must retain LiteralCollection storage")
					require.Equal(t, 2, list.MemberCount())
					assertXSDTestLiteral(t, tc.want, list.Member(0))
					assertXSDTestLiteral(t, tc.want, list.Member(1))
				}
				check(graph)
				var binary bytes.Buffer
				require.NoError(t, graph.SstWrite(&binary))
				loaded, err := SstRead(bufio.NewReader(&binary), mode)
				require.NoError(t, err)
				t.Cleanup(loaded.Stage().Close)
				check(loaded)
				var turtle bytes.Buffer
				require.NoError(t, loaded.RdfWrite(&turtle, RdfFormatTurtle))
				if value, ok := tc.want.(Double); ok {
					if math.IsNaN(float64(value)) || math.IsInf(float64(value), 0) {
						require.Contains(t, turtle.String(), "^^xsd:double")
					} else {
						require.NotContains(t, turtle.String(), "^^xsd:double")
					}
				}
				// Inspect RDF syntax before Stage conversion: otherwise decimal-to-Double
				// compatibility could hide a wrongly exported xsd:double as a bare decimal.
				triples, err := newTripleReader(strings.NewReader(turtle.String()), RdfFormatTurtle).readAll()
				require.NoError(t, err)
				found := false
				for _, triple := range triples {
					if triple.Pred == IRI(xsdTestBase+"#value") {
						literal, ok := triple.Obj.(rdfTypeLiteral)
						require.True(t, ok)
						require.Equal(t, tc.want.DataType().IRI(), literal.DataType)
						found = true
					}
				}
				require.True(t, found)
				stage, err := RdfRead(bufio.NewReader(&turtle), RdfFormatTurtle, StrictHandler, mode)
				require.NoError(t, err, "exported Turtle must be valid")
				t.Cleanup(stage.Close)
				check(stage.NamedGraph(IRI(xsdTestBase)))
			})
		}
	}
}

func TestRdfIssue1663NumericDatatypes(t *testing.T) {
	file, err := os.Open("testdata/issue1663-double-datatypes.ttl")
	require.NoError(t, err)
	defer file.Close()

	stage, err := RdfRead(bufio.NewReader(file), RdfFormatTurtle, StrictHandler, DefaultTriplexMode)
	require.NoError(t, err)
	t.Cleanup(stage.Close)
	graph := stage.NamedGraph(IRI("https://example.org/issue1663"))
	require.NotNil(t, graph)
	doubles := []Literal{Double(0), Double(0), Double(1)}
	for _, tc := range []struct {
		fragment string
		want     []Literal
	}{
		{"fullIRI", doubles},
		{"customPrefix", doubles},
		{"xsdPrefix", doubles},
		{"bareDecimal", []Literal{Decimal("0.0"), Decimal("0.0"), Decimal("1.0")}},
		{"bareDouble", doubles},
	} {
		t.Run(tc.fragment, func(t *testing.T) {
			direction := graph.GetIRINodeByFragment(tc.fragment)
			require.NotNil(t, direction)
			objects := direction.GetObjects(IRI("http://ontology.semanticstep.net/rep#directionRatios"))
			require.Len(t, objects, 1)
			ratios, ok := objects[0].(LiteralCollection)
			require.True(t, ok)
			require.Equal(t, 3, ratios.MemberCount())
			for i, want := range tc.want {
				assertXSDTestLiteral(t, want, ratios.Member(i))
			}
		})
	}

	for _, format := range []RdfFormat{RdfFormatTurtle, RdfFormatTriG} {
		var output bytes.Buffer
		require.NoError(t, graph.RdfWrite(&output, format))
		require.Equal(t, 4, strings.Count(output.String(), "( 0.0E0 0.0E0 1.0E0 )"))
		require.Contains(t, output.String(), "( 0.0 0.0 1.0 )")
	}
}

func TestRdfXSDNumericInvalid(t *testing.T) {
	cases := []struct {
		datatype string
		values   []string
	}{
		{"byte", []string{"-129", "128"}},
		{"short", []string{"-32769", "32768"}},
		{"int", []string{"-2147483649", "2147483648"}},
		{"long", []string{"-9223372036854775809", "9223372036854775808"}},
		{"unsignedByte", []string{"-1", "256"}},
		{"unsignedShort", []string{"-1", "65536"}},
		{"unsignedInt", []string{"-1", "4294967296"}},
		{"unsignedLong", []string{"-1", "18446744073709551616"}},
		{"boolean", []string{"TRUE", "False", "t", "f", "2", "", "tr ue"}},
		{"float", []string{"Inf", "Infinity", "nan", "+NaN", "0x1p2", "1_000", "1 2", ""}},
		{"double", []string{"inf", "-Infinity", "NAN", "-NaN", "0x1p2", "1_000", "1e", ""}},
		{"decimal", []string{"NaN", "INF", "1e2", "0x1p2", "1_000"}},
	}
	for _, datatype := range []string{"byte", "short", "int", "long", "integer", "unsignedByte", "unsignedShort", "unsignedInt", "unsignedLong"} {
		cases = append(cases, struct {
			datatype string
			values   []string
		}{datatype, []string{"", "+", "--1", "1.0", "1e2", "0x10", "1_000", "1 2", "\u00a01", "１２"}})
	}
	for _, tc := range cases {
		for _, lexical := range tc.values {
			for _, collection := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%q/list=%t", tc.datatype, lexical, collection), func(t *testing.T) {
					value := fmt.Sprintf("%q^^xsd:%s", lexical, tc.datatype)
					if collection {
						value = "( " + value + " )"
					}
					stage, err := RdfRead(bufio.NewReader(strings.NewReader(xsdTestPrefixes+":Root :value "+value+" .")), RdfFormatTurtle, StrictHandler, DefaultTriplexMode)
					if stage != nil {
						t.Cleanup(stage.Close)
					}
					require.Error(t, err, "invalid or unrepresentable values must not be stored as zero or wrapped integers")
					require.Contains(t, err.Error(), "http://www.w3.org/2001/XMLSchema#"+tc.datatype)
				})
			}
		}
	}
}

func TestRdfXSDIntegerDatatypesStayDistinct(t *testing.T) {
	graph := readXSDTestGraph(t, `:Root :value "23"^^xsd:int .
:Root :value "23"^^xsd:integer .
:Root :value "23"^^xsd:long .
:Root :value "23"^^xsd:unsignedInt .
:Root :list ( "23"^^xsd:int "23"^^xsd:integer ) .`, DefaultTriplexMode)
	check := func(graph NamedGraph) {
		root := graph.GetIRINodeByFragment("Root")
		values := root.GetObjects(IRI(xsdTestBase + "#value"))
		require.ElementsMatch(t, []Term{Int(23), IntegerOf(23), Long(23), UnsignedInt(23)}, values)
		list := root.GetObjects(IRI(xsdTestBase + "#list"))[0].(TermCollection)
		require.Equal(t, 2, list.MemberCount())
		assertXSDTestLiteral(t, Int(23), list.Member(0))
		assertXSDTestLiteral(t, IntegerOf(23), list.Member(1))
	}
	check(graph)
	var binary bytes.Buffer
	require.NoError(t, graph.SstWrite(&binary))
	loaded, err := SstRead(bufio.NewReader(&binary), DefaultTriplexMode)
	require.NoError(t, err)
	t.Cleanup(loaded.Stage().Close)
	check(loaded)
}

const (
	xsdTestBase     = "urn:uuid:7541dc87-aa92-4017-a765-599907c21c24"
	xsdTestPrefixes = `@prefix : <` + xsdTestBase + `#> .
@prefix xsd: <http://www.w3.org/2001/XMLSchema#> .
<` + xsdTestBase + `> a <http://www.w3.org/2002/07/owl#Ontology> .
`
)

func readXSDTestGraph(t *testing.T, body string, mode TriplexMode) NamedGraph {
	t.Helper()
	stage, err := RdfRead(bufio.NewReader(strings.NewReader(xsdTestPrefixes+body)), RdfFormatTurtle, StrictHandler, mode)
	require.NoError(t, err)
	t.Cleanup(stage.Close)
	return stage.NamedGraph(IRI(xsdTestBase))
}

func assertXSDTestLiteral(t *testing.T, want Literal, actual Term) {
	t.Helper()
	got, ok := actual.(Literal)
	require.True(t, ok)
	require.Equal(t, want.DataType().IRI(), got.DataType().IRI())
	require.IsType(t, want, got)
	var expected, value float64
	switch want := want.(type) {
	case Float:
		expected, value = float64(want), float64(got.(Float))
	case Double:
		expected, value = float64(want), float64(got.(Double))
	default:
		require.Equal(t, want, got)
		return
	}
	if math.IsNaN(expected) {
		require.True(t, math.IsNaN(value))
	} else {
		require.Equal(t, math.Float64bits(expected), math.Float64bits(value), "preserve rounding, infinity and signed zero")
	}
}

func TestRdfLanguageLiteralRoundTrip(t *testing.T) {
	for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
		for _, sample := range []LangString{
			{Val: "Hill", LangTag: "en-NZ"},
			{Val: "山", LangTag: "zh-Hant-TW"},
			{Val: "", LangTag: "en"},
			{Val: "A\x00B", LangTag: "x-private"},
			{Val: "slovo", LangTag: "sl-rozaj-biske-1994"},
			{Val: "word", LangTag: "de-DE-u-co-phonebk"},
			{Val: "word", LangTag: "i-klingon"},
		} {
			t.Run(fmt.Sprintf("mode%d/%s", mode, sample.LangTag), func(t *testing.T) {
				require.True(t, IsValidLangTag(sample.LangTag))
				stage := OpenStage(mode)
				t.Cleanup(stage.Close)
				graph := stage.CreateNamedGraph(IRI(xsdTestBase))
				subject := graph.CreateIRINode("Root")
				predicate := IRI(xsdTestBase + "#value")
				subject.AddStatement(predicate, sample)
				list := NewLiteralCollection(sample, sample)
				subject.AddStatement(IRI(xsdTestBase+"#list"), list)
				check := func(graph NamedGraph) {
					root := graph.GetIRINodeByFragment("Root")
					require.Equal(t, []Term{sample}, root.GetObjects(predicate))
					require.True(t, root.CheckTriple(predicate, sample))
					require.False(t, root.CheckTriple(predicate, LangStringOf(sample.Val, "fr")))
					count := 0
					require.NoError(t, graph.ForEachTriple(context.Background(), root, predicate, sample, func(_, _ Node, object Term) (bool, error) {
						require.Equal(t, sample, object)
						count++
						return true, nil
					}))
					require.Equal(t, 1, count)
					collection := root.GetObjects(IRI(xsdTestBase + "#list"))[0].(LiteralCollection)
					require.Equal(t, 2, collection.MemberCount())
					require.Equal(t, sample, collection.Member(0))
					require.Equal(t, []interface{}{sample, sample}, collection.Values())
					var members []Literal
					collection.ForMembers(func(_ int, member Literal) { members = append(members, member) })
					require.Equal(t, []Literal{sample, sample}, members)
				}
				check(graph)
				var file bytes.Buffer
				require.NoError(t, graph.SstWrite(&file))
				loaded, err := SstRead(bufio.NewReader(&file), mode)
				require.NoError(t, err)
				t.Cleanup(loaded.Stage().Close)
				check(loaded)
				var turtle bytes.Buffer
				require.NoError(t, loaded.RdfWrite(&turtle, RdfFormatTurtle))
				imported, err := RdfRead(bufio.NewReader(&turtle), RdfFormatTurtle, StrictHandler, mode)
				require.NoError(t, err)
				t.Cleanup(imported.Close)
				// Turtle export/import preserves the complete text and language tag.
				values := imported.NamedGraph(IRI(xsdTestBase)).GetIRINodeByFragment("Root").GetObjects(predicate)
				require.Len(t, values, 1)
				actual := values[0].(LangString)
				require.Equal(t, sample.Val, actual.Val)
				require.Equal(t, sample.LangTag, actual.LangTag)
			})
		}
	}
}

func TestLanguageLiteralWireCompatibility(t *testing.T) {
	// Existing literal kind 1 stores text and language in separate length-prefixed strings.
	// This fixed byte sequence predates the new in-memory delimiter representation.
	wire := []byte{1, 4, 'H', 'i', 'l', 'l', 5, 'e', 'n', '-', 'N', 'Z'}
	want := LangStringOf("Hill", "en-NZ")
	var actual Literal
	require.NoError(t, readLiteral(bufio.NewReader(bytes.NewReader(wire)), false, func(value Literal) { actual = value }, nil))
	require.Equal(t, want, actual)
	var encoded bytes.Buffer
	var buffer varintBufT
	require.NoError(t, writeLiteral(objectToLiteral(actual), &buffer, &encoded))
	require.Equal(t, wire, encoded.Bytes(), "language Literal file encoding must remain unchanged")
	// Previous in-memory ordering compared text+tag. Preserve that ordering for
	// values that were distinguishable, even when their text prefixes overlap.
	left, right := LangStringOf("ae", "de"), LangStringOf("a", "en")
	require.Less(t, compareLiterals(left, right), 0)
	require.Less(t, compareLiteralCollections(NewLiteralCollection(left).(*literalCollection), NewLiteralCollection(right).(*literalCollection)), 0)
	// These collided under the old concatenation and must now stay distinct.
	require.NotZero(t, compareLiterals(LangStringOf("aen-", "NZ"), LangStringOf("a", "en-NZ")))
}

func TestRdfLanguageLiteralInvalid(t *testing.T) {
	for _, tag := range []string{"", "en--NZ", "nb-no2", "en-a-foo-a-bar", "de-1901-1901", "en\x00NZ", "Ka"} {
		t.Run(tag, func(t *testing.T) {
			require.False(t, IsValidLangTag(tag))
			_, err := convertLiteral(rdfTypeLiteral{str: "text", lang: tag, DataType: rdfLangString})
			require.ErrorContains(t, err, "invalid language tag")
			require.Panics(t, func() { objectToLiteral(LangStringOf("text", tag)) })
		})
	}
	for _, wire := range [][]byte{
		{1, 4, 'H', 'i', 'l', 'l', 0},
		{1, 4, 'H', 'i', 'l', 'l', 3, 'e', 0, 'n'},
	} {
		require.ErrorContains(t, readLiteral(bufio.NewReader(bytes.NewReader(wire)), false, nil, nil), "invalid language tag")
		_, err := readDiffLiteral(bufio.NewReader(bytes.NewReader(wire)), 0)
		require.ErrorContains(t, err, "invalid language tag")
	}
}
