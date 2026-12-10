// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst_test

import (
	"bytes"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/vocabularies/rdfs"
	"github.com/semanticstep/sst-core/vocabularies/xsd"
	"github.com/stretchr/testify/require"
)

func TestExtendedLiteralDiffCompatibility(t *testing.T) {
	integer, err := sst.NewInteger("1234567890123456789012345678901234567890")
	require.NoError(t, err)
	for _, value := range []sst.Literal{
		sst.Decimal("12345678901234567890.123456789012345678901234567890"),
		sst.TypedStringOf("2026-02-25+14:00", xsd.Date),
		integer,
		sst.TypedStringOf("123456789012345678901234567890", xsd.PositiveInteger),
		sst.TypedStringOf("-000", xsd.NonNegativeInteger),
		sst.TypedStringOf("-123456789012345678901234567890", xsd.NegativeInteger),
		sst.TypedStringOf("0", xsd.NonPositiveInteger),
	} {
		for _, layout := range []string{"scalar", "LiteralCollection", "TermCollection"} {
			t.Run(value.DataType().Fragment()+"/"+layout, func(t *testing.T) {
				makeFile := func(value sst.Literal) []byte {
					return reversibleDiffFile(t, "urn:uuid:2e6dc022-ce82-47b3-9542-e0881effaf9e", func(graph sst.NamedGraph) {
						var object sst.Term = value
						switch layout {
						case "LiteralCollection":
							object = sst.NewLiteralCollection(value, value)
						case "TermCollection":
							object = graph.CreateCollection(sst.String("member"), value)
						}
						graph.CreateIRINode("Value").AddStatement(rdfs.Comment, object)
					})
				}
				from, to := makeFile(sst.String("existing")), makeFile(value)
				require.True(t, bytes.HasPrefix(from, []byte("SST-1.0\x00")))
				require.True(t, bytes.HasPrefix(to, []byte("SST-1.0\x00")))
				var delta bytes.Buffer
				_, err := sst.SstDiffWrite(diffTestReader(from), diffTestReader(to), &delta, true)
				require.NoError(t, err)
				require.True(t, bytes.HasPrefix(delta.Bytes(), []byte("SST-DIFF-1.0\x00")))
				checkReversibleDiff(t, from, to)
				for _, pair := range [][2][]byte{{from, to}, {to, from}} {
					var legacy bytes.Buffer
					_, err := sst.SstWriteDiff(diffTestReader(pair[0]), diffTestReader(pair[1]), &legacy, true)
					require.NoError(t, err)
					loaded, err := sst.SstReadDiff(sst.DefaultTriplexMode, diffTestReader(pair[0]), diffTestReader(legacy.Bytes()))
					require.NoError(t, err)
					var rebuilt bytes.Buffer
					require.NoError(t, loaded.SstWrite(&rebuilt))
					loaded.Stage().Close()
					require.Equal(t, pair[1], rebuilt.Bytes())
				}
			})
		}
	}
}

func TestIntegerDiffAcrossStorageBoundary(t *testing.T) {
	for _, pair := range [][2]string{
		{"0", "1234567890123456789012345678901234567890"},
		{"9223372036854775807", "9223372036854775808"},
		{"-9223372036854775808", "-9223372036854775809"},
	} {
		t.Run(pair[0], func(t *testing.T) {
			makeFile := func(lexical string) []byte {
				value, err := sst.NewInteger(lexical)
				require.NoError(t, err)
				return reversibleDiffFile(t, "urn:uuid:41b24c90-63dd-4ddb-a750-b8fc23c10cd3", func(graph sst.NamedGraph) {
					root := graph.CreateIRINode("Root")
					root.AddStatement(rdfs.Comment, value)
					root.AddStatement(rdfs.Label, sst.NewLiteralCollection(sst.IntegerOf(0), value))
					root.AddStatement(rdfs.SeeAlso, graph.CreateCollection(sst.String("integer"), value))
				})
			}
			from, to := makeFile(pair[0]), makeFile(pair[1])
			checkReversibleDiff(t, from, to)
			for _, direction := range [][2][]byte{{from, to}, {to, from}} {
				var delta bytes.Buffer
				_, err := sst.SstWriteDiff(diffTestReader(direction[0]), diffTestReader(direction[1]), &delta, true)
				require.NoError(t, err)
				loaded, err := sst.SstReadDiff(sst.DefaultTriplexMode, diffTestReader(direction[0]), diffTestReader(delta.Bytes()))
				require.NoError(t, err)
				defer loaded.Stage().Close()
				var rebuilt bytes.Buffer
				require.NoError(t, loaded.SstWrite(&rebuilt))
				require.Equal(t, direction[1], rebuilt.Bytes())
			}
		})
	}
}
