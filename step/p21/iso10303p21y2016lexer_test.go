// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package p21

import (
	"os"
	"testing"
	"unicode"

	"github.com/semanticstep/sst-core/sst"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_lexer_Lex(t *testing.T) {
	type args struct {
		src  []byte
		lval *yySymType
	}
	tests := []struct {
		name string
		args args
		want []int
	}{
		{
			name: "string_only",
			args: args{
				src:  []byte(`'a'`),
				lval: &yySymType{},
			},
			want: []int{STRING},
		},
		{
			name: "lhs_eq_resource",
			args: args{
				src:  []byte(`#10=<http://example.com/definition>;`),
				lval: &yySymType{},
			},
			want: []int{ENTITY_INSTANCE_NAME, '=', RESOURCE, ';'},
		},
		{
			name: "string_with_apostrophe",
			args: args{
				src:  []byte(`' '''`),
				lval: &yySymType{},
			},
			want: []int{STRING},
		},
		{
			name: "string_with_utf8",
			args: args{
				src:  []byte(`'.€.'`),
				lval: &yySymType{},
			},
			want: []int{STRING},
		},
		{
			name: "string_with_nl_and_tab",
			args: args{
				src: []byte(`'a
				'`),
				lval: &yySymType{},
			},
			want: []int{STRING},
		},
		{
			name: "string_and_illegal_char",
			args: args{
				src:  []byte("'a'\x00"),
				lval: &yySymType{},
			},
			want: []int{STRING, unicode.ReplacementChar},
		},
		{
			name: "strings",
			args: args{
				src: []byte(`
				'a'
				'b'`),
				lval: &yySymType{},
			},
			want: []int{STRING, STRING},
		},
		{
			name: "string_with_comment",
			args: args{
				src: []byte(`/* '
				'b' */
				'c'
				/*'d'*/
				`),
				lval: &yySymType{},
			},
			want: []int{STRING},
		},
		{
			name: "string_eq_string",
			args: args{
				src:  []byte(`'a'='b'`),
				lval: &yySymType{},
			},
			want: []int{STRING, int('='), STRING},
		},
		{
			name: "unterminated_comment",
			args: args{
				src: []byte(`/* '
				`),
				lval: &yySymType{},
			},
			want: []int{unicode.ReplacementChar},
		},
		{
			name: "keyword_only",
			args: args{
				src:  []byte(`DATA`),
				lval: &yySymType{},
			},
			want: []int{STANDARD_KEYWORD},
		},
		{
			name: "data_keyword",
			args: args{
				src: []byte(`
				ENDSEC;
				DATA;
				PART`),
				lval: &yySymType{},
			},
			want: []int{ENDSEC, DATA, ';', STANDARD_KEYWORD},
		},
		{
			name: "tag_name",
			args: args{
				src: []byte(`
				ANCHOR;
				<tool_tip_face>=#10 {TAG:#11};
				ENDSEC;
				`),
				lval: &yySymType{},
			},
			want: []int{
				ANCHOR, ANCHOR_NAME, '=', ENTITY_INSTANCE_NAME,
				'{', TAG_NAME, ':', ENTITY_INSTANCE_NAME, '}', ';', ENDSEC,
			},
		},
		{
			name: "signature_section",
			args: args{
				src: []byte(`
				END-ISO-10303-21;
 /*			*/	SIGNATURE
dvgLYb3tnkuyGfQJoM7N6IIb
				ENDSEC;
				`),
				lval: &yySymType{},
			},
			want: []int{ENDISO1030321, SIGNATURE, SIGNATURE_CONTENT, ENDSEC},
		},
		{
			name: "end_iso_no_nl",
			args: args{
				src: []byte(`
				END-ISO-10303-21;`),
				lval: &yySymType{},
			},
			want: []int{ENDISO1030321},
		},
		{
			name: "endesc_end_iso",
			args: args{
				src: []byte(`
				ENDSEC;
				END-ISO-10303-21;`),
				lval: &yySymType{},
			},
			want: []int{ENDSEC, ENDISO1030321},
		},
		{
			name: "end_iso_nl",
			args: args{
				src: []byte(`
				END-ISO-10303-21;` + "\n"),
				lval: &yySymType{},
			},
			want: []int{ENDISO1030321},
		},
		{
			name: "leading_zero_integer",
			args: args{
				src:  []byte(`019, 00042`),
				lval: &yySymType{},
			},
			want: []int{INTEGER, ',', INTEGER},
		},
		{
			name: "digits_joined_across_line_wrap",
			args: args{
				src:  []byte("12\r\n34, 5.6\r\n78"),
				lval: &yySymType{},
			},
			want: []int{INTEGER, ',', REAL},
		},
		{
			name: "AP214miniPart",
			args: func() args {
				src, err := os.ReadFile("testdata/AP214miniPart.stp.header")
				require.NoError(t, err)
				return args{
					src:  src,
					lval: &yySymType{},
				}
			}(),
			want: []int{
				ISO1030321, HEADER, STANDARD_KEYWORD, '(', '(', STRING, ')', ',', STRING, ')', ';',
				STANDARD_KEYWORD, '(', STRING, ',', STRING, ',', '(', STRING, ')', ',', '(', STRING, ')', ',',
				STRING, ',', STRING, ',', STRING, ')', ';', STANDARD_KEYWORD, '(', '(', STRING, ')', ')', ';',
				ENDSEC, DATA, ';',
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l := newLexer(tt.args.src, newTestRecordParser(t))
			var got []int
			for {
				token := l.Lex(tt.args.lval)
				if token == 0 {
					break
				}
				got = append(got, token)
			}
			assert.Equal(t, tt.want, got)
		})
	}
}

func Test_lexer_Lex_LeadingZeroIntegerParsesAsDecimal(t *testing.T) {
	l := newLexer([]byte(`017`), newTestRecordParser(t))
	lval := &yySymType{}

	token := l.Lex(lval)

	require.Equal(t, INTEGER, token)
	assert.Equal(t, int64(17), l.rp.integerValue, "017 is decimal 17, not octal 17 (decimal 15)")
}

func TestLexerDecodesP21String(t *testing.T) {
	input := `'FCF\\w\X2\2316\X0\\\w\X2\2300\X0\0.05\\wA\\wB'`
	lexer := newLexer([]byte(input), newTestRecordParser(t))
	lval := &yySymType{}

	require.Equal(t, STRING, lexer.Lex(lval))
	assert.Equal(t, `FCF\w⌖\w⌀0.05\wA\wB`, lexer.rp.stringValue)
}

func newTestRecordParser(t testing.TB) *recordParser {
	stage := sst.OpenStage(sst.DefaultTriplexMode)
	id, _ := uuid.NewRandom()
	graph := stage.CreateNamedGraph(sst.IRI(id.URN()))
	return newRecordParser(newRawRecords(graph, 1<<20, 0))
}
