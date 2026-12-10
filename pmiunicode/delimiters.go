package pmiunicode

// Delimiter separates or groups fields in a PMI Unicode string.
type Delimiter string

const (
	Compartment   Delimiter = `\w`
	Grouping      Delimiter = `\u`
	NewLine       Delimiter = `\n`
	Concatenation Delimiter = `\x`
	Fraction      Delimiter = `\v`
)
