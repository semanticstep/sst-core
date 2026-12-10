// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestUnsupportedRdfFormatReturnsError(t *testing.T) {
	const unsupportedFormat RdfFormat = 99

	if _, err := RdfRead(bufio.NewReader(bytes.NewBufferString("")), unsupportedFormat, StrictHandler, DefaultTriplexMode); !errors.Is(err, ErrUnsupportedRdfFormat) {
		t.Fatalf("RdfRead() error = %v, want ErrUnsupportedRdfFormat", err)
	}

	stage := OpenStage(DefaultTriplexMode)
	graph := stage.CreateNamedGraph(IRI("urn:uuid:11111111-1111-1111-1111-111111111111"))

	if err := graph.RdfWrite(&bytes.Buffer{}, unsupportedFormat); !errors.Is(err, ErrUnsupportedRdfFormat) {
		t.Fatalf("NamedGraph.RdfWrite() error = %v, want ErrUnsupportedRdfFormat", err)
	}
	if err := stage.RdfWrite(&bytes.Buffer{}, unsupportedFormat); !errors.Is(err, ErrUnsupportedRdfFormat) {
		t.Fatalf("Stage.RdfWrite() error = %v, want ErrUnsupportedRdfFormat", err)
	}
}

func Test_Split(t *testing.T) {
	iri1 := IRI("http://example.com#resource")
	prefix1, suffix1 := iri1.Split()
	fmt.Printf("IRI: %s, Prefix: %s, Suffix: %s\n", iri1, prefix1, suffix1)

	iri2 := IRI("http://example.com")
	prefix2, suffix2 := iri2.Split()
	fmt.Printf("IRI: %s, Prefix: %s, Suffix: %s\n", iri2, prefix2, suffix2)

	iri3 := IRI("#resource")
	prefix3, suffix3 := iri3.Split()
	fmt.Printf("IRI: %s, Prefix: %s, Suffix: %s\n", iri3, prefix3, suffix3)

	iri4 := IRI("http://example.com#")
	prefix4, suffix4 := iri4.Split()
	fmt.Printf("IRI: %s, Prefix: %s, Suffix: %s\n", iri4, prefix4, suffix4)
}

func TestLiteral(t *testing.T) {
	inferTypeTests := []struct {
		input     interface{}
		dt        IRI
		errString string
	}{
		{1, xsdInteger, ""},
		{int64(1), xsdInteger, ""},
		{int32(1), xsdInteger, ""},
		{3.14, xsdDouble, ""},
		{float32(3.14), xsdDouble, ""},
		{float64(3.14), xsdDouble, ""},
		{true, xsdBoolean, ""},
		{false, xsdBoolean, ""},
		{"a", xsdString, ""},
		{[]byte("123"), xsdByte, ""},
		{struct{ a, b string }{"1", "2"}, "", `cannot infer XSD datatype from struct { a string; b string }{a:"1", b:"2"}`},
	}

	for _, tt := range inferTypeTests {
		l, err := newLiteral(tt.input)
		if err != nil {
			if tt.errString == "" {
				t.Errorf("NewLiteral(%#v) failed with %v; want no error", tt.input, err)
				continue
			}
			if tt.errString != err.Error() {
				t.Errorf("NewLiteral(%#v) failed with %v; want %v", tt.input, err, tt.errString)
				continue
			}
		}
		if err == nil && tt.errString != "" {
			t.Errorf("NewLiteral(%#v) => <no error>; want error %v", tt.input, tt.errString)
			continue
		}
		if l.DataType != tt.dt {
			t.Errorf("NewLiteral(%#v).DataType => %v; want %v", tt.input, l.DataType, tt.dt)
		}
	}

	langTagTests := []struct {
		tag     string
		errWant string
	}{
		{"en", ""},
		{"en-GB", ""},
		{"zh-Hant-TW", ""},
		{"sl-rozaj-biske-1994", ""},
		{"de-DE-u-co-phonebk", ""},
		{"x-private", ""},
		{"i-klingon", ""},
	}
	for _, tag := range []string{"", "nb-no2", "no-no-a", "1", "fr-ø", "en-", "-en", "de-1901-1901", "en-a-foo-a-bar"} {
		langTagTests = append(langTagTests, struct{ tag, errWant string }{tag, fmt.Sprintf("invalid language tag: %q", tag)})
	}
	for _, tt := range langTagTests {
		_, err := rdfNewLangLiteral("string", tt.tag)
		if err != nil {
			if tt.errWant == "" {
				t.Errorf("NewLangLiteral(\"string\", %#v) failed with %v; want no error", tt.tag, err)
				continue
			}
			if !strings.HasSuffix(err.Error(), tt.errWant) {
				t.Errorf("NewLangLiteral(\"string\", %#v) failed with %v; want %v", tt.tag, err, tt.errWant)
				continue
			}
		}
		if err == nil && tt.errWant != "" {
			t.Errorf("NewLangLiteral(\"string\", %#v) => <no error>; want error %v", tt.tag, tt.errWant)
			continue
		}

	}
}
