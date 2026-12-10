// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tggo/goRDFlib/shacl"
)

const (
	officialExampleDir = "testdata/examples/w3c-section-1.4"
	officialExampleNS  = "http://example.com/ns#"
)

// Run the exact section 1.4 graphs, not the different W3C personexample fixture.
func TestSHACLOfficialSection14(t *testing.T) {
	data, err := shacl.LoadTurtleFile(filepath.Join(officialExampleDir, "data.ttl"))
	require.NoError(t, err)
	shapes, err := shacl.LoadTurtleFile(filepath.Join(officialExampleDir, "shapes.ttl"))
	require.NoError(t, err)
	require.Len(t, data.All(nil, nil, nil), 8)
	require.Len(t, shapes.All(nil, nil, nil), 15)
	var engineErrors []error
	report, err := shacl.ValidateContext(context.Background(), data, shapes, shacl.WithErrorHandler(func(err error) {
		engineErrors = append(engineErrors, err)
	}))
	require.NoError(t, err)
	require.Empty(t, engineErrors)
	require.False(t, report.Conforms)
	require.Len(t, report.Results, 4)
	iri := func(name string) shacl.Term { return shacl.IRI(officialExampleNS + name) }
	propertyShape := func(path string) shacl.Term {
		matches := shapes.Subjects(shacl.IRI(shacl.SH+"path"), iri(path))
		require.Len(t, matches, 1)
		require.True(t, matches[0].IsBlank(), "keep the official anonymous property Shapes")
		return matches[0]
	}
	ssnShape, employerShape := propertyShape("ssn"), propertyShape("worksFor")
	want := []shacl.ValidationResult{
		{FocusNode: iri("Alice"), ResultPath: iri("ssn"), Value: shacl.Literal("987-65-432A", shacl.XSD+"string", ""), SourceShape: ssnShape, SourceConstraintComponent: shacl.IRI(shacl.SH + "PatternConstraintComponent")},
		{FocusNode: iri("Bob"), ResultPath: iri("ssn"), SourceShape: ssnShape, SourceConstraintComponent: shacl.IRI(shacl.SH + "MaxCountConstraintComponent")},
		{FocusNode: iri("Calvin"), ResultPath: iri("worksFor"), Value: iri("UntypedCompany"), SourceShape: employerShape, SourceConstraintComponent: shacl.IRI(shacl.SH + "ClassConstraintComponent")},
		{FocusNode: iri("Calvin"), ResultPath: iri("birthDate"), Value: shacl.Literal("1971-07-07", shacl.XSD+"date", ""), SourceShape: iri("PersonShape"), SourceConstraintComponent: shacl.IRI(shacl.SH + "ClosedConstraintComponent")},
	}
	// Require a one-to-one match, including exact anonymous Shape identity.
	used := map[int]bool{}
	for _, expected := range want {
		matched := false
		for index, actual := range report.Results {
			if used[index] || actual.FocusNode != expected.FocusNode || actual.ResultPath != expected.ResultPath {
				continue
			}
			require.Equal(t, expected.Value, actual.Value)
			require.Equal(t, expected.SourceShape, actual.SourceShape)
			require.Equal(t, expected.SourceConstraintComponent, actual.SourceConstraintComponent)
			require.Equal(t, shacl.SHViolation, actual.ResultSeverity)
			require.True(t, actual.SourceConstraint.IsNone())
			require.Empty(t, actual.Details)
			used[index], matched = true, true
			break
		}
		require.True(t, matched, "missing expected result: %s %s", expected.FocusNode, expected.ResultPath)
	}
	jsonOutput, turtleOutput := officialExampleOutputs(t, report)
	t.Logf("Actual goRDFlib report (Terms formatted without renaming Blank Nodes):\n%s", jsonOutput)
	t.Logf("Turtle serialization of actual report fields (result node labels assigned by this example):\n%s", turtleOutput)
	if outputDir := os.Getenv("SST_SHACL_EXAMPLE_OUTPUT"); outputDir != "" {
		require.NoError(t, os.MkdirAll(outputDir, 0o755))
		for name, content := range map[string]string{
			"actual-report.json": jsonOutput,
			"actual-report.ttl":  turtleOutput,
			"parsed-shapes.ttl":  officialExampleShapeOutput(shapes),
		} {
			require.NoError(t, os.WriteFile(filepath.Join(outputDir, name), []byte(content), 0o644))
		}
		t.Logf("Saved actual output to %s", outputDir)
	}
}

// Format the actual engine fields directly.
// This helper serializes this example only; goRDFlib returns a Go report struct.
func officialExampleOutputs(t *testing.T, report shacl.ValidationReport) (string, string) {
	t.Helper()
	text := func(term shacl.Term) string {
		if term.IsNone() {
			return ""
		}
		return rdfTerm(term)
	}
	var rows []map[string]any
	var ttl strings.Builder
	ttl.WriteString("# Captured from goRDFlib v0.7.0; serialized by TestSHACLOfficialSection14.\n")
	ttl.WriteString("# Blank sourceShape identifiers are unchanged from the parsed Shapes.\n")
	ttl.WriteString("@prefix sh: <http://www.w3.org/ns/shacl#> .\n\n")
	ttl.WriteString("_:report a sh:ValidationReport .\n")
	fmt.Fprintf(&ttl, "_:report sh:conforms %v .\n", report.Conforms)
	for index, row := range report.Results {
		fields := []struct {
			name  string
			value shacl.Term
		}{
			{"focusNode", row.FocusNode},
			{"resultPath", row.ResultPath},
			{"value", row.Value},
			{"sourceShape", row.SourceShape},
			{"sourceConstraintComponent", row.SourceConstraintComponent},
			{"sourceConstraint", row.SourceConstraint},
			{"resultSeverity", row.ResultSeverity},
		}
		require.Empty(t, row.Details, "extend the example serializer before allowing nested results")
		mapped := map[string]any{}
		node := fmt.Sprintf("_:result%d", index+1)
		fmt.Fprintf(&ttl, "\n_:report sh:result %s .\n%s a sh:ValidationResult .\n", node, node)
		for _, field := range fields {
			if field.value.IsNone() {
				continue
			}
			mapped[field.name] = text(field.value)
			fmt.Fprintf(&ttl, "%s sh:%s %s .\n", node, field.name, text(field.value))
		}
		var messages []string
		for _, message := range row.ResultMessages {
			messages = append(messages, text(message))
			fmt.Fprintf(&ttl, "%s sh:resultMessage %s .\n", node, text(message))
		}
		if len(messages) != 0 {
			mapped["resultMessages"] = messages
		}
		rows = append(rows, mapped)
	}
	var jsonOutput strings.Builder
	encoder := json.NewEncoder(&jsonOutput)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	require.NoError(t, encoder.Encode(map[string]any{"conforms": report.Conforms, "results": rows}))
	parsed, err := shacl.LoadTurtleString(ttl.String(), "")
	require.NoError(t, err)
	typePredicate, reportType := shacl.IRI(shacl.RDFType), shacl.IRI(shacl.SH+"ValidationReport")
	roots := parsed.All(nil, &typePredicate, &reportType)
	require.Len(t, roots, 1)
	actual := shacl.ParseExpectedReport(parsed, roots[0].Subject)
	match, detail := shacl.CompareReports(report, actual)
	require.True(t, match, detail)
	return jsonOutput.String(), ttl.String()
}

// Export parsed Shapes to locate the exact anonymous sourceShape from the report.
func officialExampleShapeOutput(shapes *shacl.Graph) string {
	var lines []string
	for _, row := range shapes.All(nil, nil, nil) {
		lines = append(lines, fmt.Sprintf("%s %s %s .", rdfTerm(row.Subject), rdfTerm(row.Predicate), rdfTerm(row.Object)))
	}
	sort.Strings(lines)
	return "# Parsed Shapes from the same run as actual-report.ttl; Blank Node labels are unchanged.\n" + strings.Join(lines, "\n") + "\n"
}
