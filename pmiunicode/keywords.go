// Package pmiunicode defines the PMI strings documented by the CAx-IF
// PMI Unicode String Specifications, version 1.0 (25 April 2023).
package pmiunicode

// Keyword identifies the kind of PMI represented by a string.
type Keyword string

const (
	Dimension                 Keyword = "DIM"
	FeatureControlFrame       Keyword = "FCF"
	DatumFeatureSymbol        Keyword = "DTM"
	DatumTargetSymbol         Keyword = "TGT"
	Text                      Keyword = "TXT"
	AllAroundSymbol           Keyword = "AAS"
	AllOverSymbol             Keyword = "AOS"
	Weld                      Keyword = "WLD"
	WeldReversed              Keyword = "WLDR"
	FlagNote                  Keyword = "FLG"
	SurfaceFinish             Keyword = "SRF"
	SurfaceAnyProcessAllowed  Keyword = "SRFAPA"
	SurfaceMaterialRemoval    Keyword = "SRFMRR"
	SurfaceMaterialRemovalMMR Keyword = "SRFMMR"
	SurfaceNoMaterialRemoved  Keyword = "SRFNMR"
	SurfaceRemovalAllAround   Keyword = "SRFMRRA"
	SurfaceRemovalNotAround   Keyword = "SRFMRRN"
	GeneralNote               Keyword = "NOTE"
	Balloon                   Keyword = "BAL"
	CoordinateNote            Keyword = "COR"
	EnterpriseIdentification  Keyword = "ENT"
	MaterialSpecification     Keyword = "MAT"
	PartID                    Keyword = "PID"
	Process                   Keyword = "PRO"
	LocatorDesignator         Keyword = "LOC"
)

// KeywordDefinition supplies the documented meaning of a keyword.
type KeywordDefinition struct {
	Keyword Keyword
	Name    string
}

// Keywords contains the keywords defined throughout the specification.
var Keywords = []KeywordDefinition{
	{Dimension, "Dimension"},
	{FeatureControlFrame, "Feature Control Frame (ASME) or Tolerance Frame (ISO)"},
	{DatumFeatureSymbol, "Datum Feature Symbol"},
	{DatumTargetSymbol, "Datum Target Symbol"},
	{Text, "Text"},
	{AllAroundSymbol, "All Around Symbol"},
	{AllOverSymbol, "All Over Symbol"},
	{Weld, "Weld (standard)"},
	{WeldReversed, "Weld (reversed)"},
	{FlagNote, "Flag Note"},
	{SurfaceFinish, "Standard Surface Finish"},
	{SurfaceAnyProcessAllowed, "Surface Finish - Any Process Allowed"},
	{SurfaceMaterialRemoval, "Surface Finish - Material Removal Required"},
	// The section 3.2 table uses SRFMMR; section 7.4 and its examples use SRFMRR.
	{SurfaceMaterialRemovalMMR, "Surface Finish - Material Removal Required (table spelling)"},
	{SurfaceNoMaterialRemoved, "Surface Finish - No Material Removed"},
	{SurfaceRemovalAllAround, "Surface Finish - Material Removal Required - All Around"},
	{SurfaceRemovalNotAround, "Surface Finish - Material Removal Required - Not All Around"},
	{GeneralNote, "General Note"},
	{Balloon, "Balloon"},
	{CoordinateNote, "Coordinate Note"},
	{EnterpriseIdentification, "Enterprise Identification"},
	{MaterialSpecification, "Material Specification"},
	{PartID, "Part ID"},
	{Process, "Process"},
	{LocatorDesignator, "Locator Designator"},
}

// LookupKeyword returns the definition for value.
func LookupKeyword(value string) (KeywordDefinition, bool) {
	for _, definition := range Keywords {
		if string(definition.Keyword) == value {
			return definition, true
		}
	}
	return KeywordDefinition{}, false
}
