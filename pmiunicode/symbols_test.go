// go test -v -count=1 -run TestCatalogCoverage ./pmiunicode
package pmiunicode

import (
	"fmt"
	"strings"
	"testing"
)

func TestLookupKeyword(t *testing.T) {
	definition, ok := LookupKeyword("FCF")
	if !ok || definition.Name != "Feature Control Frame (ASME) or Tolerance Frame (ISO)" {
		t.Fatalf("LookupKeyword(FCF) = %#v, %v", definition, ok)
	}

	for _, spelling := range []string{"SRFMMR", "SRFMRR"} {
		if _, ok := LookupKeyword(spelling); !ok {
			t.Errorf("documented material-removal keyword %q is missing", spelling)
		}
	}
}

func TestDelimiters(t *testing.T) {
	want := map[Delimiter]string{
		Compartment:   `\w`,
		Grouping:      `\u`,
		NewLine:       `\n`,
		Concatenation: `\x`,
		Fraction:      `\v`,
	}
	for delimiter, value := range want {
		if string(delimiter) != value {
			t.Errorf("delimiter = %q, want %q", delimiter, value)
		}
	}
}

func TestLookupSymbol(t *testing.T) {
	tests := []struct {
		name     string
		value    string
		category Category
		unicode  bool
	}{
		{"Perpendicularity", "⏊", CategoryGDT, true},
		{"Orientation", "><", CategoryGDT, true},
		{"Continuous Feature", "<CF>", CategoryGDT, false},
		{"Double Bevel Butt with Broad Root Face and Fillet Welds", "◺↾", CategoryWeld, true},
		{"Flare", "|", CategoryWeld, true},
		{"Fusion Spot (U+235C)", "⍜", CategoryWeld, true},
		{"Surface Joint", "=", CategoryWeld, false},
		{"Parallel", "PRL", CategorySurfaceLay, false},
	}

	for _, test := range tests {
		definition, ok := LookupSymbol(test.category, test.name)
		if !ok {
			t.Errorf("LookupSymbol(%q, %q) did not find a symbol", test.category, test.name)
			continue
		}
		if definition.Value != test.value || definition.Unicode != test.unicode {
			t.Errorf("LookupSymbol(%q, %q) = %#v", test.category, test.name, definition)
		}
	}
}

func TestCatalogCoverage(t *testing.T) {
	counts := map[Category]int{}
	var currentCategory Category
	for _, symbol := range Symbols {
		counts[symbol.Category]++
		if symbol.Category != currentCategory {
			currentCategory = symbol.Category
			fmt.Printf("\n[%s]\n  %-58s %-10s %-10s %s\n", currentCategory, "Name", "Value", "Format", "Code points")
		}

		format := "plain text"
		if symbol.Unicode {
			format = "Unicode"
		}
		codePoints := make([]string, 0, len([]rune(symbol.Value)))
		for _, character := range symbol.Value {
			codePoints = append(codePoints, fmt.Sprintf("U+%04X", character))
		}
		fmt.Printf("  %-58s %-10q %-10s %s\n", symbol.Name, symbol.Value, format, strings.Join(codePoints, " "))

		if symbol.Name == "" || symbol.Value == "" {
			t.Errorf("incomplete symbol: %#v", symbol)
		}
	}

	if counts[CategoryGDT] < 50 {
		t.Errorf("GD&T catalog has %d entries, want at least 50", counts[CategoryGDT])
	}
	if counts[CategoryWeld] < 30 {
		t.Errorf("weld catalog has %d entries, want at least 30", counts[CategoryWeld])
	}
	if counts[CategorySurfaceLay] != 7 {
		t.Errorf("surface-lay catalog has %d entries, want 7", counts[CategorySurfaceLay])
	}
}

func TestReplacementCharacter(t *testing.T) {
	if ReplacementCharacter != "�" {
		t.Fatalf("ReplacementCharacter = %q", ReplacementCharacter)
	}
}
