package pmiunicode

import "strings"

// FormatForDisplay renders PMI compartment delimiters for human-readable output.
func FormatForDisplay(value string) string {
	return strings.NewReplacer(
		string(Concatenation)+string(NewLine), "\n",
		string(Concatenation), "",
		string(NewLine), "\n",
		string(Compartment), " | ",
	).Replace(value)
}
