// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bufio"
	"bytes"
	"context"
	encodinghex "encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRdfXSDDecimalDateRoundTrip(t *testing.T) {
	for _, sample := range []struct{ datatype, lexical string }{
		{"decimal", "0"},
		{"decimal", "12."},
		{"decimal", "-.125"},
		{"decimal", "12.50"},
		{"decimal", "+00012.500"},
		{"decimal", "-0.0"},
		{"decimal", ".125"},
		{"decimal", "12345678901234567890.123456789012345678901234567890"},
		{"decimal", " \t12.50\r\n"},
		{"integer", "9223372036854775808"},
		{"integer", "-9223372036854775809"},
		{"integer", "18446744073709551616"},
		{"integer", "12345678901234567890123456789012345678901234567890"},
		{"positiveInteger", "12345678901234567890123456789012345678901234567890"},
		{"nonNegativeInteger", "-000"},
		{"negativeInteger", "-12345678901234567890123456789012345678901234567890"},
		{"nonPositiveInteger", "+000"},
		{"date", "2026-02-25"},
		{"date", "2024-02-29Z"},
		{"date", "0000-02-29+14:00"},
		{"date", "10000000000000000000000-02-29-14:00"},
	} {
		for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
			t.Run(fmt.Sprintf("%s/%q/mode%d", sample.datatype, sample.lexical, mode), func(t *testing.T) {
				check := func(graph NamedGraph) {
					root := graph.GetIRINodeByFragment("Root")
					value := root.GetObjects(IRI(xsdTestBase + "#value"))[0].(Literal)
					require.Equal(t, IRI("http://www.w3.org/2001/XMLSchema#"+sample.datatype), value.DataType().IRI())
					lexical, err := termFromLiteral(value)
					require.NoError(t, err)
					require.Equal(t, sample.lexical, lexical.String())
					require.True(t, root.CheckTriple(IRI(xsdTestBase+"#value"), value))
					list := root.GetObjects(IRI(xsdTestBase + "#list"))[0].(LiteralCollection)
					require.Equal(t, 2, list.MemberCount())
					for i := range list.MemberCount() {
						member, err := termFromLiteral(list.Member(i))
						require.NoError(t, err)
						require.Equal(t, value.DataType().IRI(), list.Member(i).DataType().IRI())
						require.Equal(t, sample.lexical, member.String())
					}
				}
				body := fmt.Sprintf(":Root :value %q^^xsd:%s ; :list ( %q^^xsd:%s %q^^xsd:%s ) .", sample.lexical, sample.datatype, sample.lexical, sample.datatype, sample.lexical, sample.datatype)
				graph := readXSDTestGraph(t, body, mode)
				check(graph)
				var binary bytes.Buffer
				require.NoError(t, graph.SstWrite(&binary))
				require.True(t, bytes.HasPrefix(binary.Bytes(), sstFileHeader[:]))
				// Canonical verification uses the full indexes used by Repository servers.
				loaded, gc, err := sstRead(bufio.NewReader(bytes.NewReader(binary.Bytes())), DefaultTriplexMode)
				require.NoError(t, err)
				t.Cleanup(loaded.Stage().Close)
				require.True(t, sstContentIsCanonical(loaded.(*namedGraph), gc, binary.Bytes()))
				check(loaded)
				for _, format := range []RdfFormat{RdfFormatTurtle, RdfFormatTriG} {
					var rdf bytes.Buffer
					require.NoError(t, loaded.RdfWrite(&rdf, format))
					switch sample.lexical {
					case "12.50", "-.125", "+00012.500", "12345678901234567890.12345678901234567890":
						require.Contains(t, rdf.String(), ":value "+sample.lexical)
					case "0", "12.":
						require.Contains(t, rdf.String(), fmt.Sprintf("%q^^xsd:decimal", sample.lexical))
					}
					stage, err := RdfRead(bufio.NewReader(&rdf), format, StrictHandler, mode)
					require.NoError(t, err)
					t.Cleanup(stage.Close)
					check(stage.NamedGraph(IRI(xsdTestBase)))
				}
			})
		}
	}
}

func TestNewDecimalValidation(t *testing.T) {
	for _, value := range []string{"", "NaN", "INF", "1e2", "1/2", "1_000", "1 2", "１２"} {
		_, err := NewDecimal(value)
		require.ErrorIs(t, err, ErrInvalidLiteral)
		stage := OpenStage(DefaultTriplexMode)
		graph := stage.CreateNamedGraph(IRI("urn:sst:invalid-decimal"))
		root := graph.CreateIRINode("Root")
		require.Panics(t, func() { root.AddStatement(IRI("urn:sst:invalid-decimal#value"), Decimal(value)) })
		stage.Close()
	}
	value := "1" + strings.Repeat("0", 500) + "." + strings.Repeat("1", 500)
	decimal, err := NewDecimal(value)
	require.NoError(t, err)
	require.Equal(t, value, string(decimal))
}

func TestRepositoryDecimalDateRoundTrip(t *testing.T) {
	for name, open := range map[string]func(*testing.T) Repository{
		"Full": func(t *testing.T) Repository {
			repo, err := CreateLocalRepository(filepath.Join(t.TempDir(), "repo"), "test@example.com", "Literal test", true)
			require.NoError(t, err)
			return repo
		},
		"Basic": func(t *testing.T) Repository {
			repo, err := CreateLocalRepository(filepath.Join(t.TempDir(), "repo"), "test@example.com", "Literal test", false)
			require.NoError(t, err)
			return repo
		},
		"Flat": func(t *testing.T) Repository {
			repo, err := CreateLocalFlatRepository(filepath.Join(t.TempDir(), "repo"))
			require.NoError(t, err)
			return repo
		},
		"Remote": func(t *testing.T) Repository {
			repo, _ := dialLargeCommitRepository(t, serveLargeGraphRepository(t, largeGraphServerConfig(t)))
			return repo
		},
	} {
		t.Run(name, func(t *testing.T) {
			repo := open(t)
			defer repo.Close()
			ctx := context.Background()
			stage := repo.OpenStage(DefaultTriplexMode)
			const graphIRI = IRI("urn:uuid:48b0e5f4-76ce-4a74-9185-c5f36e9593e6")
			graph := stage.CreateNamedGraph(graphIRI)
			root := graph.CreateIRINode("Root")
			decimal := Decimal("12345678901234567890.123456789012345678901234567890")
			date, err := NewTypedString("2026-02-25+14:00", xsdDate)
			require.NoError(t, err)
			root.AddStatement(IRI(string(graphIRI)+"#decimal"), decimal)
			root.AddStatement(IRI(string(graphIRI)+"#date"), date)
			integer, err := NewInteger("1234567890123456789012345678901234567890")
			require.NoError(t, err)
			root.AddStatement(IRI(string(graphIRI)+"#integer"), integer)
			_, _, err = stage.Commit(ctx, "exact Literal round trip", DefaultBranch)
			require.NoError(t, err)
			stage.Close()
			dataset, err := repo.Dataset(ctx, graphIRI)
			require.NoError(t, err)
			for _, mode := range []TriplexMode{DefaultTriplexMode, SubjectObjectTriplexMode, SubjectTriplexMode} {
				loaded, err := dataset.CheckoutBranch(ctx, DefaultBranch, mode)
				require.NoError(t, err)
				root := loaded.NamedGraph(graphIRI).GetIRINodeByFragment("Root")
				require.Equal(t, decimal, root.GetObjects(IRI(string(graphIRI) + "#decimal"))[0])
				require.Equal(t, integer, root.GetObjects(IRI(string(graphIRI) + "#integer"))[0])
				storedDate := root.GetObjects(IRI(string(graphIRI) + "#date"))[0].(TypedString)
				require.Equal(t, date.Val, storedDate.Val)
				require.Equal(t, xsdDate, storedDate.DataType().IRI())
				loaded.Close()
			}
		})
	}
}

func TestNewIntegerCanonicalRepresentation(t *testing.T) {
	for _, sample := range []struct {
		lexical string
		want    Integer
	}{
		{"0", IntegerOf(0)},
		{"-000", IntegerOf(0)},
		{" \t+00042\r\n", IntegerOf(42)},
		{"9223372036854775807", IntegerOf(9223372036854775807)},
		{"-9223372036854775808", IntegerOf(-9223372036854775808)},
		{"+0009223372036854775808", Integer{digits: "9223372036854775808"}},
		{"-0009223372036854775809", Integer{digits: "-9223372036854775809"}},
		{"1" + strings.Repeat("0", 500), Integer{digits: "1" + strings.Repeat("0", 500)}},
	} {
		value, err := NewInteger(sample.lexical)
		require.NoError(t, err)
		require.Equal(t, sample.want, value)
		require.Equal(t, literalTypeInteger.IRI(), value.DataType().IRI())
	}
	for _, lexical := range []string{"", "+", "--1", "1.0", "1e2", "0x10", "1_000", "1 2", "１２", "\u00a01"} {
		_, err := NewInteger(lexical)
		require.ErrorIs(t, err, ErrInvalidLiteral)
	}
	var zero Integer
	require.Equal(t, "0", zero.String())
	require.Equal(t, objectToLiteral(IntegerOf(0)), objectToLiteral(zero))
}

func TestIntegerMixedLiteralCollection(t *testing.T) {
	large, err := NewInteger("9223372036854775808")
	require.NoError(t, err)
	graph := readXSDTestGraph(t, ":Root :list ( 1 9223372036854775808 -9223372036854775809 ) .", DefaultTriplexMode)
	check := func(graph NamedGraph) {
		root := graph.GetIRINodeByFragment("Root")
		list := root.GetObjects(IRI(xsdTestBase + "#list"))[0].(LiteralCollection)
		require.Equal(t, 3, list.MemberCount())
		require.Equal(t, IntegerOf(1), list.Member(0))
		require.Equal(t, large, list.Member(1))
		require.Equal(t, "-9223372036854775809", fmt.Sprint(list.Member(2)))
		require.True(t, root.CheckTriple(IRI(xsdTestBase+"#list"), NewLiteralCollection(IntegerOf(1), large, list.Member(2))))
	}
	check(graph)
	var binary bytes.Buffer
	require.NoError(t, graph.SstWrite(&binary))
	loaded, err := SstRead(bufio.NewReader(&binary), DefaultTriplexMode)
	require.NoError(t, err)
	defer loaded.Stage().Close()
	check(loaded)
}

func TestIntegerConversions(t *testing.T) {
	for _, lexical := range []string{"0", "-42", "9223372036854775807", "-9223372036854775808", "9223372036854775808", "-9223372036854775809", "1" + strings.Repeat("0", 500)} {
		value, err := NewInteger(lexical)
		require.NoError(t, err)
		integer, ok := new(big.Int).SetString(lexical, 10)
		require.True(t, ok)
		require.Equal(t, integer, value.BigInt())
		small, fits := value.Int64()
		require.Equal(t, integer.IsInt64(), fits)
		if fits {
			require.Equal(t, integer.Int64(), small)
		} else {
			require.Zero(t, small)
		}
		copy := value.BigInt()
		copy.Add(copy, big.NewInt(1))
		require.Equal(t, lexical, value.String(), "modifying the extracted value must not change the Literal")
	}
}

func TestIntegerEncodingCompatibility(t *testing.T) {
	for _, sample := range []struct {
		lexical string
		hex     string
	}{
		{"0", "0400"},
		{"42", "0454"},
		{"-42", "0453"},
		{"9223372036854775807", "04feffffffffffffffff01"},
		{"-9223372036854775808", "04ffffffffffffffffff01"},
	} {
		original, err := encodinghex.DecodeString(sample.hex)
		require.NoError(t, err)
		want, err := NewInteger(sample.lexical)
		require.NoError(t, err)
		for _, read := range []func(*bufio.Reader, bool, func(Literal), func(LiteralCollection)) error{readLiteral, readLiteralOld} {
			var loaded Literal
			require.NoError(t, read(bufio.NewReader(bytes.NewReader(original)), false, func(value Literal) { loaded = value }, nil))
			require.Equal(t, want, loaded)
			var rewritten bytes.Buffer
			require.NoError(t, writeLiteral(loaded, new(varintBufT), &rewritten))
			require.Equal(t, original, rewritten.Bytes())
		}
	}
}

func TestIntegerJSONAndText(t *testing.T) {
	for _, lexical := range []string{"0", "42", "-42", "9223372036854775808", "-9223372036854775809", "1" + strings.Repeat("0", 500)} {
		value, err := NewInteger(lexical)
		require.NoError(t, err)
		encoded, err := json.Marshal(value)
		require.NoError(t, err)
		require.Equal(t, lexical, string(encoded))
		var decoded Integer
		require.NoError(t, json.Unmarshal(encoded, &decoded))
		require.Equal(t, value, decoded)
		require.NoError(t, json.Unmarshal([]byte(strconv.Quote(lexical)), &decoded))
		require.Equal(t, value, decoded)
		text, err := value.MarshalText()
		require.NoError(t, err)
		require.Equal(t, lexical, string(text))
		require.NoError(t, decoded.UnmarshalText(text))
		require.Equal(t, value, decoded)
		encoded, err = json.Marshal(map[Integer]string{value: "integer"})
		require.NoError(t, err)
		var decodedMap map[Integer]string
		require.NoError(t, json.Unmarshal(encoded, &decodedMap))
		require.Equal(t, map[Integer]string{value: "integer"}, decodedMap)
	}
	value := IntegerOf(42)
	for _, invalid := range []string{"1.5", "1e2", "\"1.5\"", "true"} {
		require.Error(t, json.Unmarshal([]byte(invalid), &value))
		require.Equal(t, IntegerOf(42), value)
	}
	require.NoError(t, json.Unmarshal([]byte("null"), &value))
	require.Equal(t, IntegerOf(42), value)
}

func TestRestrictedIntegerSigns(t *testing.T) {
	for _, sample := range []struct {
		datatype string
		lexical  string
		valid    bool
	}{
		{"positiveInteger", "0", false},
		{"positiveInteger", "-1", false},
		{"positiveInteger", "+0001", true},
		{"nonNegativeInteger", "-000", true},
		{"nonNegativeInteger", "-1", false},
		{"negativeInteger", "-000", false},
		{"negativeInteger", "-9223372036854775809", true},
		{"negativeInteger", "1", false},
		{"nonPositiveInteger", "+000", true},
		{"nonPositiveInteger", "-9223372036854775809", true},
		{"nonPositiveInteger", "1", false},
	} {
		datatype := IRI("http://www.w3.org/2001/XMLSchema#" + sample.datatype)
		value, err := NewTypedString(sample.lexical, datatype)
		if sample.valid {
			require.NoError(t, err)
			require.Equal(t, sample.lexical, value.Val)
		} else {
			require.ErrorIs(t, err, ErrInvalidLiteral)
			stage := OpenStage(DefaultTriplexMode)
			root := stage.CreateNamedGraph(IRI("urn:sst:invalid-integer-sign")).CreateIRINode("Root")
			require.Panics(t, func() {
				root.AddStatement(IRI("urn:sst:invalid-integer-sign#value"), TypedStringOf(sample.lexical, datatype))
			})
			stage.Close()
		}
	}
}
