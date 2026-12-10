package pmiunicode

import "testing"

func TestFormatForDisplay(t *testing.T) {
	input := `FCF\w⌖\w⌀0.05\wA\wB`
	want := "FCF | ⌖ | ⌀0.05 | A | B"

	if got := FormatForDisplay(input); got != want {
		t.Fatalf("FormatForDisplay(%q) = %q, want %q", input, got, want)
	}
}

func TestFormatForDisplayConcatenatedLines(t *testing.T) {
	input := `FCF\w⌓\w0.1CZ\wA\x\nTXT\w3x`
	want := "FCF | ⌓ | 0.1CZ | A\nTXT | 3x"

	if got := FormatForDisplay(input); got != want {
		t.Fatalf("FormatForDisplay(%q) = %q, want %q", input, got, want)
	}
}

func TestFormatForDisplayPreservesNonPMIText(t *testing.T) {
	const input = "Maximum Tolerance applied to model"
	if got := FormatForDisplay(input); got != input {
		t.Fatalf("FormatForDisplay(%q) = %q", input, got)
	}
}
