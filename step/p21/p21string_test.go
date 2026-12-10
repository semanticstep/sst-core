// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package p21

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDecodeP21String(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "apostrophe", input: "O''RING", want: "O'RING"},
		{name: "reverse solidus", input: `A\\B`, want: `A\B`},
		{name: "arbitrary byte", input: `\X\A7`, want: "§"},
		{name: "extended two byte", input: `\X2\23162300\X0\`, want: "⌖⌀"},
		{name: "extended four byte", input: `\X4\0001F600\X0\`, want: "😀"},
		{name: "direct UTF-8", input: "Euro €", want: "Euro €"},
		{name: "unterminated extended run", input: `\X2\23162300`, want: "⌖⌀"},
		{name: "extended run short of a whole rune", input: `\X2\df\X0\`, want: "ß"},
		{name: "extended run short and unterminated", input: `\X4\1F600`, want: "😀"},
		{name: "ISO 8859-1 by default", input: `\S\Drger h\S\ttel`, want: "Ärger hôtel"},
		{name: "tolerance sign", input: `\S\10.1`, want: "±0.1"},
		{name: "ISO 8859 part selected", input: `\PE\\S\*\S\U\S\b`, want: "Њет"},
		{name: "shifted apostrophe", input: `\S\''`, want: "§"},
		{name: "shifted reverse solidus", input: `\S\\\`, want: "Ü"},
		{name: "page with nothing to shift", input: `A\S\`, want: `A\S\`},
		{name: "ISO 8859 part out of range", input: `\PJ\ \S\D`, want: `\PJ\ Ä`},
		{
			name:  "PMI string",
			input: `FCF\\w\X2\2316\X0\\\w\X2\2300\X0\0.05\\wA\\wB`,
			want:  `FCF\w⌖\w⌀0.05\wA\wB`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := decodeP21String(tt.input)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestDecodeP21StringRejectsInvalidUnicode(t *testing.T) {
	_, err := decodeP21String(`\X4\00110000\X0\`)
	require.Error(t, err)
}
