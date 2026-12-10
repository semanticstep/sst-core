package pmiunicode

// Specification identifies the source represented by this catalog.
const (
	SpecificationVersion = "1.0"
	SpecificationDate    = "2023-04-25"
	SpecificationURL     = "https://www.mbx-if.org/home/wp-content/uploads/2024/05/rec_prac_unicode_strings_v1_20230425.pdf"
	ReplacementCharacter = "\uFFFD"
)

// Category groups symbols by the specification table that defines them.
type Category string

const (
	CategoryGDT        Category = "gdt"
	CategoryWeld       Category = "weld"
	CategorySurfaceLay Category = "surface-lay"
)

// SymbolDefinition describes a symbol and whether the specification assigns Unicode code points.
type SymbolDefinition struct {
	Category Category
	Name     string
	Value    string
	Unicode  bool
}

// Symbols contains the GD&T, weld, and surface-lay representations in the specification.
var Symbols = []SymbolDefinition{
	// GD&T Characteristic Symbols: section 3.3, pages 8-9.
	{CategoryGDT, "Angularity", "\u2220", true},
	{CategoryGDT, "Arc Length", "\u2322", true},
	{CategoryGDT, "Associated Least Square Feature", "\u24BC", true},
	{CategoryGDT, "Associated Minimum Inscribed Feature", "\u24C3", true},
	{CategoryGDT, "Associated Maximum Inscribed Feature", "\u24CD", true},
	{CategoryGDT, "Associated Min/Max Feature", "\u24B8", true},
	{CategoryGDT, "Between", "\u2194", true},
	{CategoryGDT, "Circular Runout", "\u2197", true},
	{CategoryGDT, "Circularity", "\u25CB", true},
	{CategoryGDT, "Concentricity", "\u25CE", true},
	{CategoryGDT, "Conical Taper", "\u2332", true},
	{CategoryGDT, "Continuous Feature", "<CF>", false},
	{CategoryGDT, "Controlled Radius", "CR", false},
	{CategoryGDT, "Counterbore", "\u2334", true},
	{CategoryGDT, "Countersink", "\u2335", true},
	{CategoryGDT, "Cylindricity", "\u232D", true},
	{CategoryGDT, "Degree", "\u00B0", true},
	{CategoryGDT, "Depth", "\u21A7", true},
	{CategoryGDT, "Derived Feature", "\u24B6", true},
	{CategoryGDT, "Diameter", "\u2300", true},
	{CategoryGDT, "Dimension Origin", "\u2331", true},
	{CategoryGDT, "Dynamic Profile", "\u25B3", true},
	{CategoryGDT, "Envelope Requirement", "\u24BA", true},
	{CategoryGDT, "Flatness", "\u23E5", true},
	{CategoryGDT, "Free State", "\u24BB", true},
	{CategoryGDT, "From To", "\u2192", true},
	{CategoryGDT, "Independency", "\u24BE", true},
	{CategoryGDT, "Least Material Condition", "\u24C1", true},
	{CategoryGDT, "Maximum Material Condition", "\u24C2", true},
	{CategoryGDT, "Orientation", "><", true},
	{CategoryGDT, "Parallelism", "\u2AFD", true},
	{CategoryGDT, "Perpendicularity", "\u23CA", true},
	{CategoryGDT, "Plus/Minus", "\u00B1", true},
	{CategoryGDT, "Position", "\u2316", true},
	{CategoryGDT, "Profile of a Line", "\u2312", true},
	{CategoryGDT, "Profile of a Surface", "\u2313", true},
	{CategoryGDT, "Projected Tolerance Zone", "\u24C5", true},
	{CategoryGDT, "Radius", "R", false},
	{CategoryGDT, "Reciprocity", "\u24C7", true},
	{CategoryGDT, "Regardless of Feature Size", "\u24C8", true},
	{CategoryGDT, "Roundness", "\u25CB", true},
	{CategoryGDT, "Slope", "\u2333", true},
	{CategoryGDT, "Small Omega", "\u2375", true},
	{CategoryGDT, "Spherical Radius", "SR", false},
	{CategoryGDT, "Spotface", "SF", false},
	{CategoryGDT, "Square", "\u25A1", true},
	{CategoryGDT, "Statistical Tolerance", "<ST>", false},
	{CategoryGDT, "Straightness", "\u23E4", true},
	{CategoryGDT, "Symmetry", "\u232F", true},
	{CategoryGDT, "Tangent Plane or Associated Tangent Feature", "\u24C9", true},
	{CategoryGDT, "Taper", "\u2332", true},
	{CategoryGDT, "Total Runout", "\u2330", true},
	{CategoryGDT, "Translation Modifier", "\u25B7", true},
	{CategoryGDT, "Unilaterally / Unequally Disposed", "\u24CA", true},

	// Weld Unicode Symbols: section 8.8, pages 29-31.
	{CategoryWeld, "Backing", "\u25E0", true},
	{CategoryWeld, "Backing (unspecified)", "\u25AD", true},
	{CategoryWeld, "Between Two Points", "\u2194", true},
	{CategoryWeld, "Bevel Butt", "\u2A57", true},
	{CategoryWeld, "Bevel Butt with Broad Root Face", "\u21BE", true},
	{CategoryWeld, "Concave", "\u2323", true},
	{CategoryWeld, "Consumable Insert", "\u25A1", true},
	{CategoryWeld, "Convex", "\u2322", true},
	{CategoryWeld, "Double Bevel Butt with Broad Root Face and Fillet Welds", "\u25FA\u21BE", true},
	{CategoryWeld, "Edge", "\u2980", true},
	{CategoryWeld, "Flat / Flush", "\u2212", true},
	{CategoryWeld, "Fillet", "\u25FA", true},
	{CategoryWeld, "Flanged Butt / Flanged Corner / Butt with Raised Edges", "\u25DE\u25DF", true},
	{CategoryWeld, "Flare", "|", true},
	{CategoryWeld, "Flare Bevel", "|\u25DC", true},
	{CategoryWeld, "Flare V / Butt Weld with Raised Edges", "\u25DD\u25DC", true},
	{CategoryWeld, "Fold Joint", "\u20AA", true},
	{CategoryWeld, "Fusion Seam", "\u29C3", true},
	{CategoryWeld, "Resistance Seam", "\u29C3", true},
	{CategoryWeld, "Fusion Spot", "\u25EF", true},
	// The source table labels both U+25EF and U+235C as Fusion Spot.
	{CategoryWeld, "Fusion Spot (U+235C)", "\u235C", true},
	{CategoryWeld, "Inclined Joint", "\u2AFD", true},
	{CategoryWeld, "J-Butt", "\u2441", true},
	{CategoryWeld, "K-Groove", "\u25F8", true},
	{CategoryWeld, "Overlay", "\u25E0\u25E0", true},
	{CategoryWeld, "Permanent Backing", "[M]", false},
	{CategoryWeld, "Plug", "\u25AD", true},
	{CategoryWeld, "Removable / Temporary Backing", "[MR]", false},
	{CategoryWeld, "Specified Root Reinforcement", "\u25D2", true},
	{CategoryWeld, "Square Butt", "\u2016", true},
	{CategoryWeld, "Stake", "\u25BD", true},
	{CategoryWeld, "Steep Flanked Bevel Butt", "|/", false},
	{CategoryWeld, "Steep-flanked V Butt", `\/`, false},
	{CategoryWeld, "Stud", "\u24CD", true},
	{CategoryWeld, "Soldered Joint", "\u232F", true},
	{CategoryWeld, "Surface Joint", "=", false},
	{CategoryWeld, "Toes Blended Smoothly", "\u22CF", true},
	{CategoryWeld, "U-Butt", "\u2442", true},
	{CategoryWeld, "V-Butt", "\u2304", true},
	{CategoryWeld, "V-Butt with Broad Root Face", "Y", false},

	// Surface Finish Lay Symbols: section 7.6, page 24.
	{CategorySurfaceLay, "Angular", "X", false},
	{CategorySurfaceLay, "Circular", "C", false},
	{CategorySurfaceLay, "Multi-directional", "M", false},
	{CategorySurfaceLay, "Parallel", "PRL", false},
	{CategorySurfaceLay, "Particulate", "P", false},
	{CategorySurfaceLay, "Perpendicular", "PERP", false},
	{CategorySurfaceLay, "Radial", "R", false},
}

// LookupSymbol returns a symbol by category and documented name.
func LookupSymbol(category Category, name string) (SymbolDefinition, bool) {
	for _, symbol := range Symbols {
		if symbol.Category == category && symbol.Name == name {
			return symbol, true
		}
	}
	return SymbolDefinition{}, false
}

// LookupSymbolsByValue returns every meaning assigned to value.
func LookupSymbolsByValue(value string) []SymbolDefinition {
	var matches []SymbolDefinition
	for _, symbol := range Symbols {
		if symbol.Value == value {
			matches = append(matches, symbol)
		}
	}
	return matches
}
