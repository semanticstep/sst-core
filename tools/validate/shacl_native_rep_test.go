// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/step/p21"
	"github.com/semanticstep/sst-core/vocabularies/rdf"
	"github.com/semanticstep/sst-core/vocabularies/rep"
	"github.com/semanticstep/sst-core/vocabularies/sh"
	"github.com/stretchr/testify/require"
)

// Validate the real Dictionary PropertyShape, not a manually restated min/max rule.
// This deliberately retains the count-only regression with explicit targets.
// The complete constraints are exercised by TestNativeSHACLRepCartesianPointClosed.
func TestNativeSHACLRepCartesianPointCounts(t *testing.T) {
	ctx := context.Background()
	dictionary := sst.StaticDictionary() // Owned by SST; never close or modify it.
	pointClass, err := dictionary.Element(rep.CartesianPoint.VocabularyElement())
	require.NoError(t, err)
	require.NotNil(t, pointClass)
	properties := pointClass.GetObjects(sh.Property)
	require.Len(t, properties, 1, "review newly added CartesianPoint constraints")
	original, ok := properties[0].(sst.IBNode)
	require.True(t, ok)
	require.True(t, original.IsBlankNode(), "rep.ttl declares an anonymous PropertyShape")
	require.Equal(t, []sst.Term{sst.IntegerOf(1)}, original.GetObjects(sh.MinCount))
	require.Equal(t, []sst.Term{sst.IntegerOf(1)}, original.GetObjects(sh.MaxCount))
	require.Equal(t, []sst.Term{sst.String("CartesianPoint.coordinates")}, original.GetObjects(sh.Name))
	paths := original.GetObjects(sh.Path)
	require.Len(t, paths, 1)
	require.Equal(t, rep.Coordinates.IRI(), paths[0].(sst.Node).IRI())
	t.Logf("Real Dictionary rule: %s -> sh:property _:%s", pointClass.IRI(), original.ID())

	const pointBase = "urn:example:rep-count-data"
	dictionaryGraph := original.OwningGraph()
	beforeModified, beforeNodes := dictionaryGraph.IsModified(), dictionaryGraph.IRINodeCount()

	shapes, copied, selection := selectNativeREPCountRule(t, original)
	selection.AddStatement(sh.TargetNode, sst.IRI(pointBase+"#Point"))
	t.Log("Scope: coordinates cardinality only; no closed-Shape or implicit class-target validation.")

	for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
		for _, sample := range []struct {
			name, triples, component string
			objects, members         int
		}{
			{"missing coordinates", ``, "MinCountConstraintComponent", 0, 0},
			{"one coordinates list", `:Point rep:coordinates (1.0 2.0 3.0) .`, "", 1, 3},
			{"two coordinates lists", `
:Point rep:coordinates (1.0 2.0 3.0) .
:Point rep:coordinates (4.0 5.0 6.0) .`, "MaxCountConstraintComponent", 2, 3},
			{"four members still count as one value", `:Point rep:coordinates (1.0 2.0 3.0 4.0) .`, "", 1, 4},
		} {
			t.Run(fmt.Sprintf("mode%d/%s", mode, sample.name), func(t *testing.T) {
				body := "@prefix rep: <http://ontology.semanticstep.net/rep#> .\n:Point a rep:CartesianPoint .\n" + sample.triples
				data := readNativeTestGraph(t, mode, pointBase, body)
				objects := data.GetIRINodeByFragment("Point").GetObjects(rep.Coordinates)
				require.Len(t, objects, sample.objects, "verify imported data before validation")
				for _, value := range objects {
					list, ok := value.(sst.LiteralCollection)
					require.True(t, ok, "SST retains each coordinates list as a LiteralCollection")
					require.Equal(t, sample.members, list.MemberCount())
				}
				result, err := ValidateSHACLNative(ctx, data, shapes)
				require.NoError(t, err)
				var expected []nativeExpectedRow
				if sample.component != "" {
					expected = append(expected, nativeExpectedRow{
						focus: "<" + pointBase + "#Point>", source: "_:source",
						path: "<http://ontology.semanticstep.net/rep#coordinates>", component: sample.component,
					})
				}
				assertNativeReport(t, result, expected...)
				require.Len(t, result.Origins, len(expected))
				for reportNode, source := range result.Origins {
					require.Equal(t, copied, source, "native Origins refers to the actual temporary input Shape")
					require.Equal(t, result.Report, reportNode.OwningGraph())
					// copied was populated exclusively from original above: this is
					// the additional link back to the unchanged Dictionary rule.
					t.Logf("Source mapping: report _:%s -> selected PropertyShape -> Dictionary _:%s", reportNode.ID(), original.ID())
				}
				t.Logf("Count-only result: Conforms=%v, results=%d", result.Conforms, len(expected))
			})
		}
	}
	require.Equal(t, beforeModified, dictionaryGraph.IsModified())
	require.Equal(t, beforeNodes, dictionaryGraph.IRINodeCount())
	require.Equal(t, []sst.Term{sst.IntegerOf(1)}, original.GetObjects(sh.MinCount))
	require.Equal(t, []sst.Term{sst.IntegerOf(1)}, original.GetObjects(sh.MaxCount))
}

// Copy every SHACL parameter of the real CartesianPoint Shape, retaining the
// existing PropertyShape. Explicit targets keep this test independent of schema
// imports; this does not claim automatic validation of the entire Dictionary.
func TestNativeSHACLRepCartesianPointClosed(t *testing.T) {
	pointClass, err := sst.StaticDictionary().Element(rep.CartesianPoint.VocabularyElement())
	require.NoError(t, err)
	properties := pointClass.GetObjects(sh.Property)
	require.Len(t, properties, 1)
	original := properties[0].(sst.IBNode)
	shapes, _, selection := selectNativeREPCountRule(t, original)
	selection.AddStatement(sh.TargetNode, sst.IRI(dataBase+"#Alice"))
	parameters := 0
	err = pointClass.OwningGraph().ForEachTriple(context.Background(), pointClass, nil, nil,
		func(_, predicate sst.Node, value sst.Term) (bool, error) {
			if !strings.HasPrefix(predicate.IRI().String(), nativeSH) || predicate.IRI() == sh.Property.IRI() {
				return true, nil
			}
			if list, ok := value.(sst.TermCollection); ok {
				members := make([]sst.Term, list.MemberCount())
				for i := range members {
					member, ok := nativeIsIRI(list.Member(i))
					require.True(t, ok, "review new non-IRI Shape list parameters")
					members[i] = member.IRI()
				}
				value = shapes.CreateCollection(members...)
			} else if node, ok := nativeIsIRI(value); ok {
				value = node.IRI()
			} else {
				require.Equal(t, sst.TermKindLiteral, value.TermKind(), "review new nested Shape parameters")
			}
			selection.AddStatement(predicate.IRI(), value)
			parameters++
			return true, nil
		})
	require.NoError(t, err)
	require.Equal(t, 2, parameters, "review changes to the real CartesianPoint Shape")
	require.Equal(t, []sst.Term{sst.Boolean(true)}, selection.GetObjects(sh.Closed))
	for _, sample := range []struct{ name, data, component string }{
		{"valid list", `:Alice rep:coordinates (1.0 2.0 3.0) .`, ""},
		{"missing coordinates", ``, "MinCountConstraintComponent"},
		{"two lists", `:Alice rep:coordinates (1.0 2.0 3.0), (4.0 5.0 6.0) .`, "MaxCountConstraintComponent"},
		{"extra predicate", `:Alice rep:coordinates (1.0 2.0 3.0) . :Alice :extra 20 .`, "ClosedConstraintComponent"},
	} {
		for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
			t.Run(fmt.Sprintf("%s/mode%d", sample.name, mode), func(t *testing.T) {
				data := readNativeTestGraph(t, mode, dataBase, `
@prefix rep: <http://ontology.semanticstep.net/rep#> .
:Alice a rep:CartesianPoint .
`+sample.data)
				result, err := ValidateSHACLNative(context.Background(), data, shapes)
				require.NoError(t, err)
				var rows []nativeExpectedRow
				if sample.component != "" {
					row := nativeExpectedRow{
						focus: "data:Alice", source: "_:source", component: sample.component,
						path: "<" + rep.Coordinates.IRI().String() + ">",
					}
					if sample.component == "ClosedConstraintComponent" {
						row.source, row.path, row.value = "<"+selection.IRI().String()+">", "data:extra", "20"
					}
					rows = append(rows, row)
				}
				assertNativeReport(t, result, rows...)
			})
		}
	}
}

// Read an existing project file unchanged; only the count-rule selection is built
// in memory. This is not validation of the complete REP ontology.
func TestNativeSHACLRepFile(t *testing.T) {
	ctx := context.Background()
	path, err := filepath.Abs(filepath.Join("..", "..", "sst_test", "testdata", "wash.ttl"))
	require.NoError(t, err)
	file, err := os.Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, file.Close()) })
	stage, err := sst.RdfRead(bufio.NewReader(file), sst.RdfFormatTurtle, sst.StrictHandler, sst.DefaultTriplexMode)
	if stage != nil {
		t.Cleanup(stage.Close)
	}
	require.NoError(t, err)
	data := stage.NamedGraph(sst.IRI("urn:uuid:c584470e-4ab6-4a1b-8f85-c8c21ad31976"))
	require.NotNil(t, data)

	pointClass, err := sst.StaticDictionary().Element(rep.CartesianPoint.VocabularyElement())
	require.NoError(t, err)
	require.NotNil(t, pointClass)
	properties := pointClass.GetObjects(sh.Property)
	require.Len(t, properties, 1)
	original, ok := properties[0].(sst.IBNode)
	require.True(t, ok)
	require.Equal(t, []sst.Term{sst.IntegerOf(1)}, original.GetObjects(sh.MinCount))
	require.Equal(t, []sst.Term{sst.IntegerOf(1)}, original.GetObjects(sh.MaxCount))
	shapes, _, selection := selectNativeREPCountRule(t, original)

	// Retain explicit rdf:type selection in this count-only file regression.
	// Each selected point must be named because sh:targetNode cannot be a Blank Node.
	points := 0
	err = data.ForEachTriple(ctx, nil, rdf.Type, rep.CartesianPoint, func(subject, _ sst.Node, _ sst.Term) (bool, error) {
		point, ok := subject.(sst.IBNode)
		require.True(t, ok)
		require.True(t, point.IsIRINode(), "this file example requires named points")
		selection.AddStatement(sh.TargetNode, subject.IRI())
		objects := point.GetObjects(rep.Coordinates)
		require.Len(t, objects, 1, "independently check file input: %s", subject.IRI())
		require.Contains(t, []sst.TermKind{sst.TermKindLiteralCollection, sst.TermKindTermCollection}, objects[0].TermKind(),
			"coordinates must remain one RDF Collection while preserving each member's datatype")
		points++
		return true, nil
	})
	require.NoError(t, err)
	require.Equal(t, 863, points, "review changes to the existing wash.ttl fixture")
	require.Len(t, selection.GetObjects(sh.TargetNode), points, "no selected point may be skipped")

	result, err := ValidateSHACLNative(ctx, data, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result) // Exact conforming RDF report, with no result rows.
	t.Logf("Data file: %s", path)
	t.Logf("Data NamedGraph: %s", data.IRI())
	t.Logf("Selected CartesianPoints: %d; coordinates values per point: 1", points)
	t.Log("Count-only result: Conforms=true, results=0; no data was added or removed.")
}

// Exercise the complete STEP -> SST file -> SST reader -> native SHACL pipeline.
// The existing NIST file is never modified; generated files live in t.TempDir().
func TestNativeSHACLRepSTEPFile(t *testing.T) {
	ctx := context.Background()
	input, err := filepath.Abs(filepath.Join("..", "..", "step", "p21", "testdata", "nist_stc_06_asme1_ap242-e3.stp"))
	require.NoError(t, err)
	file, err := os.Open(input)
	require.NoError(t, err)
	var diagnostics bytes.Buffer
	imported, importErr := p21.Import(bufio.NewReader(file), log.New(&diagnostics, "", 0))
	closeErr := file.Close()
	if imported != nil {
		t.Cleanup(imported.Stage().Close)
	}
	require.NoError(t, importErr)
	require.NoError(t, closeErr)
	require.NotNil(t, imported)
	if diagnostics.Len() > 0 {
		t.Logf("Non-fatal STEP import diagnostics:\n%s", diagnostics.String())
	}

	// Retain expected coordinates independently of the binary writer/reader.
	readPoints := func(graph sst.NamedGraph) map[string][]sst.Literal {
		t.Helper()
		points := make(map[string][]sst.Literal)
		err := graph.ForEachTriple(ctx, nil, rdf.Type, rep.CartesianPoint, func(subject, _ sst.Node, _ sst.Term) (bool, error) {
			point, ok := subject.(sst.IBNode)
			require.True(t, ok)
			require.True(t, point.IsIRINode(), "this example requires named targets; do not silently skip Blank Nodes")
			objects := point.GetObjects(rep.Coordinates)
			require.Len(t, objects, 1, "one coordinates value per imported point")
			coordinates, ok := objects[0].(sst.LiteralCollection)
			require.True(t, ok)
			members := make([]sst.Literal, 0, coordinates.MemberCount())
			coordinates.ForMembers(func(_ int, value sst.Literal) { members = append(members, value) })
			points[point.IRI().String()] = members
			return true, nil
		})
		require.NoError(t, err)
		return points
	}
	expected := readPoints(imported)
	require.Len(t, expected, 1048, "review conversion or fixture changes; do not accept missing STEP points")
	graphIRI := imported.IRI()

	output := filepath.Join(t.TempDir(), "nist.sst")
	file, err = os.Create(output)
	require.NoError(t, err)
	writeErr := imported.SstWrite(file)
	closeErr = file.Close()
	require.NoError(t, writeErr)
	require.NoError(t, closeErr)
	info, err := os.Stat(output)
	require.NoError(t, err)
	require.Positive(t, info.Size())
	imported.Stage().Close() // Validation must use the file, not the imported graph.

	file, err = os.Open(output)
	require.NoError(t, err)
	data, readErr := sst.SstRead(bufio.NewReader(file), sst.DefaultTriplexMode)
	closeErr = file.Close()
	if data != nil {
		t.Cleanup(data.Stage().Close)
	}
	require.NoError(t, readErr)
	require.NoError(t, closeErr)
	require.Equal(t, graphIRI, data.IRI())
	require.Equal(t, expected, readPoints(data), "point IRIs, coordinate values, datatypes and member order must survive SST storage")

	pointClass, err := sst.StaticDictionary().Element(rep.CartesianPoint.VocabularyElement())
	require.NoError(t, err)
	require.NotNil(t, pointClass)
	properties := pointClass.GetObjects(sh.Property)
	require.Len(t, properties, 1)
	original, ok := properties[0].(sst.IBNode)
	require.True(t, ok)
	require.Equal(t, []sst.Term{sst.IntegerOf(1)}, original.GetObjects(sh.MinCount))
	require.Equal(t, []sst.Term{sst.IntegerOf(1)}, original.GetObjects(sh.MaxCount))
	shapes, _, selection := selectNativeREPCountRule(t, original)
	for iri := range expected {
		selection.AddStatement(sh.TargetNode, sst.IRI(iri))
	}
	require.Len(t, selection.GetObjects(sh.TargetNode), len(expected))
	result, err := ValidateSHACLNative(ctx, data, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result)
	t.Logf("STEP file: %s", input)
	t.Logf("SST file: %s (%d bytes; automatically removed after the test)", output, info.Size())
	t.Logf("Read-back NamedGraph: %s", data.IRI())
	t.Logf("Selected CartesianPoints: %d; coordinate values preserved exactly", len(expected))
	t.Log("Count-only result: Conforms=true, results=0")
}

// Copy the real PropertyShape unchanged. The wrapper contains explicit targets
// added by the caller; it does not inherit the full CartesianPoint Shape.
func selectNativeREPCountRule(t *testing.T, original sst.IBNode) (sst.NamedGraph, sst.IBNode, sst.IBNode) {
	t.Helper()
	stage := sst.OpenStage(sst.DefaultTriplexMode)
	t.Cleanup(stage.Close)
	shapes := stage.CreateNamedGraph(sst.IRI("urn:example:rep-count-selection"))
	copied := shapes.CreateBlankNode()
	fields := 0
	err := original.OwningGraph().ForEachTriple(context.Background(), original, nil, nil,
		func(_, predicate sst.Node, value sst.Term) (bool, error) {
			if node, ok := nativeIsIRI(value); ok {
				value = node.IRI() // Resolve IRI handles into the temporary Stage.
			} else if value.TermKind() != sst.TermKindLiteral {
				return false, fmt.Errorf("review nested Term in Dictionary PropertyShape: %v", value)
			}
			copied.AddStatement(predicate.IRI(), value)
			fields++
			return true, nil
		})
	require.NoError(t, err)
	require.Equal(t, 4, fields, "review changes to the real PropertyShape")
	selection := shapes.CreateIRINode("CartesianPointCountSelection", sst.IRI(nativeSH+"NodeShape"))
	selection.AddStatement(sh.Property, copied)
	return shapes, copied, selection
}
