// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/stretchr/testify/require"
	"github.com/tggo/goRDFlib/shacl"
)

const nativeInverseShape = `
:InverseShape a sh:PropertyShape .
:InverseShape sh:targetNode data:Bob .
:InverseShape sh:path [ sh:inversePath data:knows ] .
`

func TestNativeSHACLInverseCounts(t *testing.T) {
	for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
		for _, sample := range []struct{ name, data, component string }{
			{"missing", "", "MinCountConstraintComponent"},
			{"one", ":Alice :knows :Bob .", "MinCountConstraintComponent"},
			{"two", ":Alice :knows :Bob .\n:Carol :knows :Bob .", ""},
			{"three", ":Alice :knows :Bob .\n:Carol :knows :Bob .\n:Dave :knows :Bob .", "MaxCountConstraintComponent"},
			{"self", ":Bob :knows :Bob .\n:Alice :knows :Bob .", ""},
			{"wrong direction", ":Bob :knows :Alice .\n:Carol :other :Bob .", "MinCountConstraintComponent"},
		} {
			t.Run(fmt.Sprintf("mode%d/%s", mode, sample.name), func(t *testing.T) {
				data := readNativeTestGraph(t, mode, dataBase, sample.data)
				shapes := readNativeTestGraph(t, mode, shapeBase, nativeInverseShape+":InverseShape sh:minCount 2 .\n:InverseShape sh:maxCount 2 .")
				result, err := ValidateSHACLNative(context.Background(), data, shapes)
				require.NoError(t, err)
				if sample.component == "" {
					assertNativeReport(t, result)
				} else {
					assertNativeReport(t, result, nativeExpectedRow{focus: "data:Bob", source: "shapes:InverseShape", path: "[ sh:inversePath data:knows ]", component: sample.component})
					require.Len(t, result.Origins, 1)
					original := shapes.GetIRINodeByFragment("InverseShape").GetObjects(sst.IRI(nativeSH + "path"))[0]
					for _, source := range result.Origins {
						require.Same(t, original, source)
					}
				}
			})
		}
	}
}

func TestNativeSHACLInverseValues(t *testing.T) {
	for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
		t.Run(fmt.Sprint(mode), func(t *testing.T) {
			data := readNativeTestGraph(t, mode, dataBase, ":Alice :knows :Bob .\n:Carol :knows :Bob .\n:Carol a :Person .")
			shapes := readNativeTestGraph(t, mode, shapeBase, nativeInverseShape+":InverseShape sh:class data:Person .")
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			assertNativeReport(t, result, nativeExpectedRow{focus: "data:Bob", value: "data:Alice", source: "shapes:InverseShape", path: "[ sh:inversePath data:knows ]", component: "ClassConstraintComponent"})
			// Literal focus values are queried as objects, with exact datatype identity.
			data = readNativeTestGraph(t, mode, dataBase, ":Alice :score 1 .\n:Other :score \"1\" .")
			shapes = readNativeTestGraph(t, mode, shapeBase, `
:InverseShape sh:targetNode 1 .
:InverseShape sh:path [ sh:inversePath data:score ] .
:InverseShape sh:nodeKind sh:Literal .`)
			result, err = ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			assertNativeReport(t, result, nativeExpectedRow{focus: "1", value: "data:Alice", source: "shapes:InverseShape", path: "[ sh:inversePath data:score ]", component: "NodeKindConstraintComponent"})
			data = readNativeTestGraph(t, mode, dataBase, ":Alice :knows _:person .\n_:person :name \"Bob\" .")
			shapes = readNativeTestGraph(t, mode, shapeBase, `
:InverseShape sh:targetObjectsOf data:knows .
:InverseShape sh:path [ sh:inversePath data:knows ] .
:InverseShape sh:datatype xsd:string .`)
			result, err = ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			assertNativeReport(t, result, nativeExpectedRow{focus: "_:focus", value: "data:Alice", source: "shapes:InverseShape", path: "[ sh:inversePath data:knows ]", component: "DatatypeConstraintComponent"})
		})
	}
}

func TestNativeSHACLInverseCollectionHeads(t *testing.T) {
	for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
		for _, literal := range []bool{false, true} {
			t.Run(fmt.Sprintf("mode%d/literal=%t", mode, literal), func(t *testing.T) {
				st := sst.OpenStage(mode)
				t.Cleanup(st.Close)
				data := st.CreateNamedGraph(sst.IRI(dataBase))
				var collection sst.Term = data.CreateCollection(sst.IntegerOf(1), sst.IntegerOf(2))
				if literal {
					collection = sst.NewLiteralCollection(sst.IntegerOf(1), sst.IntegerOf(2))
				}
				for _, name := range []string{"Alice", "Bob"} {
					data.CreateIRINode(name).AddStatement(sst.IRI(dataBase+"#items"), collection)
				}
				shapes := readNativeTestGraph(t, mode, shapeBase, `
:InverseShape sh:targetObjectsOf data:items .
:InverseShape sh:path [ sh:inversePath data:items ] .
:InverseShape sh:minCount 1 .
:InverseShape sh:maxCount 1 .`)
				result, err := ValidateSHACLNative(context.Background(), data, shapes)
				require.NoError(t, err)
				if literal {
					// The reused value handle still represents two different RDF heads.
					assertNativeReport(t, result)
				} else {
					assertNativeReport(t, result, nativeExpectedRow{focus: "_:head", source: "shapes:InverseShape", path: "[ sh:inversePath data:items ]", component: "MaxCountConstraintComponent"})
				}
			})
		}
		data := readNativeTestGraph(t, mode, dataBase, ":Alice :items (1 2) .\n:Alice :otherItems (1 2) .")
		shapes := readNativeTestGraph(t, mode, shapeBase, `
:InverseShape sh:targetObjectsOf data:items .
:InverseShape sh:path [ sh:inversePath data:otherItems ] .
:InverseShape sh:minCount 1 .`)
		result, err := ValidateSHACLNative(context.Background(), data, shapes)
		require.NoError(t, err)
		assertNativeReport(t, result, nativeExpectedRow{focus: "_:head", source: "shapes:InverseShape", path: "[ sh:inversePath data:otherItems ]"})
	}
}

func TestNativeSHACLInverseNestedAndSharedReport(t *testing.T) {
	data := readNativeTestGraph(t, sst.SubjectTriplexMode, dataBase, "")
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, `
:InverseShape sh:targetNode data:Alice .
:InverseShape sh:targetNode data:Bob .
:InverseShape sh:path _:outer .
:InverseShape sh:minCount 1 .
_:outer sh:inversePath _:inner .
_:inner sh:inversePath data:knows .`)
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(
		t, result,
		nativeExpectedRow{focus: "data:Alice", source: "shapes:InverseShape", path: "_:outer", pathTriples: "_:outer sh:inversePath _:inner .\n_:inner sh:inversePath data:knows ."},
		nativeExpectedRow{focus: "data:Bob", source: "shapes:InverseShape", path: "_:outer"},
	)
	require.Len(t, result.Origins, 2)
	// Two inverse steps recover the original forward direction.
	data = readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ":Alice :knows :Bob .")
	result, err = ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result, nativeExpectedRow{focus: "data:Bob", source: "shapes:InverseShape", path: "_:outer", pathTriples: "_:outer sh:inversePath _:inner .\n_:inner sh:inversePath data:knows ."})
}

func TestNativeSHACLInverseExample(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ":Alice :knows :Bob .\n:Carol :knows :Bob .")
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeInverseShape+":InverseShape sh:minCount 1 .\n:InverseShape sh:maxCount 1 .")
	snapshot := func(graph sst.NamedGraph) string {
		var out bytes.Buffer
		require.NoError(t, graph.SstWrite(&out))
		return out.String()
	}
	db, sb := snapshot(data), snapshot(shapes)
	dm, sm := data.IsModified(), shapes.IsModified()
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result, nativeExpectedRow{focus: "data:Bob", source: "shapes:InverseShape", path: "[ sh:inversePath data:knows ]", component: "MaxCountConstraintComponent"})
	require.Equal(t, db, snapshot(data))
	require.Equal(t, sb, snapshot(shapes))
	require.Equal(t, dm, data.IsModified())
	require.Equal(t, sm, shapes.IsModified())
	var output bytes.Buffer
	require.NoError(t, result.Report.RdfWrite(&output, sst.RdfFormatTurtle))
	t.Logf("Actual native report (Turtle):\n%s", output.String())
	data = readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ":Alice :knows :Bob .")
	result, err = ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result)
}

func TestNativeSHACLInverseBlankValuesAndMetadata(t *testing.T) {
	for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
		data := readNativeTestGraph(t, mode, dataBase, "_:owner :knows :Bob .")
		shapes := readNativeTestGraph(t, mode, shapeBase, nativeInverseShape+":InverseShape sh:nodeKind sh:IRI .")
		result, err := ValidateSHACLNative(context.Background(), data, shapes)
		require.NoError(t, err)
		assertNativeReport(t, result, nativeExpectedRow{focus: "data:Bob", value: "_:owner", source: "shapes:InverseShape", path: "[ sh:inversePath data:knows ]", component: "NodeKindConstraintComponent"})
		data = readNativeTestGraph(t, mode, dataBase, ":Bob :name \"Bob\" .")
		other := data.Stage().CreateNamedGraph(sst.IRI("urn:native:other"))
		require.NoError(t, data.AddImport(other))
		shapes = readNativeTestGraph(t, mode, shapeBase, `
:InverseShape sh:targetNode <urn:native:other> .
:InverseShape sh:path [ sh:inversePath owl:imports ] .
:InverseShape sh:minCount 1 .
:InverseShape sh:maxCount 1 .`)
		result, err = ValidateSHACLNative(context.Background(), data, shapes)
		require.NoError(t, err)
		assertNativeReport(t, result)
		// An IRI always denotes a predicate path, regardless of its annotations.
		data.GetIRINodeByFragment("Bob").AddStatement(sst.IRI(shapeBase+"#NamedPath"), sst.String("value"))
		shapes = readNativeTestGraph(t, mode, shapeBase, `
:NamedPath sh:inversePath data:knows .
:InverseShape sh:targetNode data:Bob .
:InverseShape sh:path :NamedPath .
:InverseShape sh:datatype xsd:string .
:InverseShape sh:minCount 1 .`)
		result, err = ValidateSHACLNative(context.Background(), data, shapes)
		require.NoError(t, err)
		assertNativeReport(t, result)
	}
}

func TestNativeSHACLInverseSyntax(t *testing.T) {
	for _, sample := range []struct {
		name, path, definitions string
		unsupported             bool
	}{
		{"empty", "[]", "", false},
		{"literal", `"knows"`, "", false},
		{"literal operand", `[ sh:inversePath "knows" ]`, "", false},
		{"empty operand", `[ sh:inversePath [] ]`, "", false},
		{"two operands", "[ sh:inversePath data:knows, data:other ]", "", false},
		{"extra property", `[ sh:inversePath data:knows ; rdfs:label "path" ]`, "", false},
		{"typed path", "[ sh:inversePath data:knows ; a rdf:Property ]", "", false},
		{"self cycle", "_:p", "_:p sh:inversePath _:p .", false},
		{"two node cycle", "_:p", "_:p sh:inversePath _:q .\n_:q sh:inversePath _:p .", false},
		{"unprojected RDF list path", "[ sh:inversePath [ sh:oneOrMorePath rdf:first ] ]", "", true},
		{"list first", "[ sh:inversePath rdf:first ]", "", true},
		{"list rest", "[ sh:inversePath rdf:rest ]", "", true},
	} {
		t.Run(sample.name, func(t *testing.T) {
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, "")
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, ":Shape sh:targetNode data:Bob .\n:Shape sh:path "+sample.path+" .\n:Shape sh:deactivated true .\n"+sample.definitions)
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			if sample.unsupported {
				require.ErrorIs(t, err, ErrUnsupportedSHACL)
			} else {
				require.ErrorIs(t, err, ErrInvalidSHACLShape)
			}
			require.Nil(t, result)
		})
	}
}

func TestNativeSHACLInverseControlsAndScope(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ":Alice :knows :Bob .\n:Carol :knows :Bob .\n:Dave :knows :Bob .")
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeInverseShape+":InverseShape sh:maxCount 1 .")
	counted := &nativeCountingGraph{NamedGraph: data}
	result, err := ValidateSHACLNative(context.Background(), counted, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result, nativeExpectedRow{focus: "data:Bob", source: "shapes:InverseShape", path: "[ sh:inversePath data:knows ]", component: "MaxCountConstraintComponent"})
	require.Equal(t, 1, counted.queries)
	require.Equal(t, 2, counted.visits)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result, err = ValidateSHACLNative(ctx, &nativeCancelGraph{NamedGraph: data, cancel: cancel}, shapes)
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, result)
	failure := errors.New("inverse lookup failed")
	result, err = ValidateSHACLNative(context.Background(), &nativeTargetErrorGraph{data, failure}, shapes)
	require.ErrorIs(t, err, failure)
	require.Nil(t, result)
	data = readNativeTestGraph(t, sst.SubjectTriplexMode, dataBase, ":Bob :name \"Bob\" .")
	other := data.Stage().CreateNamedGraph(sst.IRI("urn:native:other"))
	other.CreateIRINode("Alice").AddStatement(sst.IRI(dataBase+"#knows"), data.GetIRINodeByFragment("Bob"))
	require.NoError(t, data.AddImport(other))
	shapes = readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeInverseShape+":InverseShape sh:minCount 1 .")
	result, err = ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result, nativeExpectedRow{focus: "data:Bob", source: "shapes:InverseShape", path: "[ sh:inversePath data:knows ]"})
}

// Preserve the original W3C semantics and compare complete path definitions.
func TestNativeSHACLInverseOfficial(t *testing.T) {
	assertNativeOfficialPath(t, "path-inverse-001")
}

func TestNativeSHACLSequenceOfficial(t *testing.T) {
	for _, name := range []string{"path-sequence-001", "path-sequence-002", "path-sequence-duplicate-001"} {
		t.Run(name, func(t *testing.T) { assertNativeOfficialPath(t, name) })
	}
}

func TestNativeSHACLAlternativeOfficial(t *testing.T) {
	assertNativeOfficialPath(t, "path-alternative-001")
}

func assertNativeOfficialPath(t *testing.T, name string) {
	t.Helper()
	fixture := loadW3C(t, "core/path/"+name+".ttl")
	dataInput, shapesInput, expected := w3cAction(t, fixture)
	base := "http://datashapes.org/sh/tests/core/path/" + name + ".test"
	for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
		t.Run(fmt.Sprint(mode), func(t *testing.T) {
			read := func(input w3cGraph) sst.NamedGraph {
				input = w3cWithoutHarness(input)
				stage, err := sst.RdfRead(bufio.NewReader(strings.NewReader("<"+base+"> a <http://www.w3.org/2002/07/owl#Ontology> .\n"+input.ttl)), sst.RdfFormatTurtle, sst.StrictHandler, mode)
				require.NoError(t, err)
				t.Cleanup(stage.Close)
				return stage.NamedGraph(sst.IRI(base))
			}
			result, err := ValidateSHACLNative(context.Background(), read(dataInput), read(shapesInput))
			require.NoError(t, err)
			t.Cleanup(result.Report.Stage().Close)
			var output bytes.Buffer
			require.NoError(t, result.Report.RdfWrite(&output, sst.RdfFormatTurtle))
			actual, err := shacl.LoadTurtle(&output, "")
			require.NoError(t, err)
			parsed := shacl.ParseExpectedReport(actual, shacl.IRI(result.Report.IRI().String()+"#report"))
			match, explanation := shacl.CompareReports(expected, parsed)
			require.True(t, match, explanation)
			checkW3CReportPaths(t, expected, parsed, fixture.graph, actual)
			require.Equal(t, expected.Conforms, result.Conforms)
		})
	}
}

const nativeSequenceShape = `
:EmailShape a sh:PropertyShape .
:EmailShape sh:targetNode data:Alice .
:EmailShape sh:path (data:knows data:email) .
:EmailShape sh:minCount 1 .
`

func TestNativeSHACLSequenceExample(t *testing.T) {
	for _, sample := range []struct{ name, data, component, value string }{
		{"valid", ":Alice :knows :Bob .\n:Bob :email \"bob@example.com\" .", "", ""},
		{"missing email", ":Alice :knows :Bob .\n:Bob :name \"Bob\" .", "MinCountConstraintComponent", ""},
		{"wrong datatype", ":Alice :knows :Bob .\n:Bob :email 42 .", "DatatypeConstraintComponent", "42"},
	} {
		t.Run(sample.name, func(t *testing.T) {
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, sample.data)
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeSequenceShape+":EmailShape sh:datatype xsd:string .")
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			if sample.component == "" {
				assertNativeReport(t, result)
			} else {
				assertNativeReport(t, result, nativeExpectedRow{focus: "data:Alice", source: "shapes:EmailShape", path: "(data:knows data:email)", component: sample.component, value: sample.value})
			}
		})
	}
}

func TestNativeSHACLSequenceValues(t *testing.T) {
	for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
		for _, sample := range []struct{ name, data, path, target, constraint, component, value string }{
			{"no first edge", "", "(data:knows data:email)", "data:Alice", "", "MinCountConstraintComponent", ""},
			{"literal intermediate", ":Alice :knows \"Bob\" .", "(data:knows data:email)", "data:Alice", "", "MinCountConstraintComponent", ""},
			{"deduplicate endpoints", ":Alice :knows :Bob .\n:Alice :knows :Carol .\n:Bob :email \"same\" .\n:Carol :email \"same\" .", "(data:knows data:email)", "data:Alice", "sh:maxCount 1 ; sh:nodeKind sh:IRI", "NodeKindConstraintComponent", `"same"`},
			{"nested sequence", ":Alice :knows :Bob .\n:Bob :friend :Carol .\n:Carol :email \"carol@example.com\" .", "(data:knows (data:friend data:email))", "data:Alice", "sh:datatype xsd:string", "", ""},
			{"data cycle", ":Alice :knows :Bob .\n:Bob :knows :Alice .", "(data:knows data:knows)", "data:Alice", "sh:nodeKind sh:Literal", "NodeKindConstraintComponent", "data:Alice"},
			{"inverse member", ":Alice :knows :Bob .\n:Carol :knows :Bob .\n:Alice a :Person .", "(data:knows [ sh:inversePath data:knows ])", "data:Alice", "sh:class data:Person", "ClassConstraintComponent", "data:Carol"},
			{"inverse sequence", ":Alice :knows :Bob .\n:Bob :email \"bob@example.com\" .", "[ sh:inversePath (data:knows data:email) ]", `"bob@example.com"`, "sh:nodeKind sh:Literal", "NodeKindConstraintComponent", "data:Alice"},
			{"double inverse sequence", ":Alice :knows :Bob .\n:Bob :email \"bob@example.com\" .", "[ sh:inversePath [ sh:inversePath (data:knows data:email) ] ]", "data:Alice", "sh:datatype xsd:string", "", ""},
		} {
			t.Run(fmt.Sprintf("mode%d/%s", mode, sample.name), func(t *testing.T) {
				data := readNativeTestGraph(t, mode, dataBase, sample.data)
				body := ":Shape sh:targetNode " + sample.target + " .\n:Shape sh:path " + sample.path + " .\n:Shape sh:minCount 1 .\n"
				if sample.constraint != "" {
					body += ":Shape " + sample.constraint + " ."
				}
				shapes := readNativeTestGraph(t, mode, shapeBase, body)
				result, err := ValidateSHACLNative(context.Background(), data, shapes)
				require.NoError(t, err)
				if sample.component == "" {
					assertNativeReport(t, result)
				} else {
					assertNativeReport(t, result, nativeExpectedRow{focus: sample.target, source: "shapes:Shape", path: sample.path, component: sample.component, value: sample.value})
				}
			})
		}
	}
}

func TestNativeSHACLSequenceCollectionIdentity(t *testing.T) {
	for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
		for _, literal := range []bool{false, true} {
			data := readNativeTestGraph(t, mode, dataBase, ":Alice :name \"Alice\" .\n:Bob :name \"Bob\" .")
			var list sst.Term = data.CreateCollection(sst.IntegerOf(1))
			if literal {
				list = sst.NewLiteralCollection(sst.IntegerOf(1))
			}
			for _, name := range []string{"Alice", "Bob"} {
				data.GetIRINodeByFragment(name).AddStatement(sst.IRI(dataBase+"#items"), list)
			}
			shapes := readNativeTestGraph(t, mode, shapeBase, `
:Shape sh:targetNode data:Alice .
:Shape sh:path (data:items [ sh:inversePath data:items ] data:name) .
:Shape sh:minCount 1 .
:Shape sh:maxCount 1 .`)
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			if literal {
				assertNativeReport(t, result)
			} else {
				assertNativeReport(t, result, nativeExpectedRow{focus: "data:Alice", source: "shapes:Shape", path: "(data:items [ sh:inversePath data:items ] data:name)", component: "MaxCountConstraintComponent"})
			}
		}
		// Final LiteralCollection values have distinct heads even for a reused handle.
		data := readNativeTestGraph(t, mode, dataBase, ":Alice :knows :Bob .\n:Alice :knows :Carol .")
		list := sst.NewLiteralCollection(sst.IntegerOf(1))
		for _, name := range []string{"Bob", "Carol"} {
			data.GetIRINodeByFragment(name).AddStatement(sst.IRI(dataBase+"#items"), list)
		}
		shapes := readNativeTestGraph(t, mode, shapeBase, ":Shape sh:targetNode data:Alice .\n:Shape sh:path (data:knows data:items) .\n:Shape sh:maxCount 1 .")
		result, err := ValidateSHACLNative(context.Background(), data, shapes)
		require.NoError(t, err)
		assertNativeReport(t, result, nativeExpectedRow{focus: "data:Alice", source: "shapes:Shape", path: "(data:knows data:items)", component: "MaxCountConstraintComponent"})
		shapes.GetIRINodeByFragment("Shape").AddStatement(sst.IRI(nativeSH+"nodeKind"), sst.IRI(nativeSH+"IRI"))
		result, err = ValidateSHACLNative(context.Background(), data, shapes)
		require.NoError(t, err)
		assertNativeReport(
			t, result,
			nativeExpectedRow{focus: "data:Alice", source: "shapes:Shape", path: "_:path", pathTriples: "_:path rdf:first data:knows .\n_:path rdf:rest [ rdf:first data:items ; rdf:rest rdf:nil ] .", component: "NodeKindConstraintComponent", value: "_:firstHead"},
			nativeExpectedRow{focus: "data:Alice", source: "shapes:Shape", path: "_:path", component: "NodeKindConstraintComponent", value: "_:secondHead"},
			nativeExpectedRow{focus: "data:Alice", source: "shapes:Shape", path: "_:path", component: "MaxCountConstraintComponent"},
		)
		occurrences := 0
		for _, original := range result.Origins {
			if _, ok := original.(sst.LiteralCollection); ok {
				require.Same(t, list, original, "Origins must expose the original handle, not a private occurrence view")
				occurrences++
			}
		}
		require.Equal(t, 2, occurrences)
		// A merged intermediate node reaches one owner Triple, hence one list head.
		dave := data.CreateIRINode("Dave")
		data.GetIRINodeByFragment("Bob").AddStatement(sst.IRI(dataBase+"#friend"), dave)
		data.GetIRINodeByFragment("Carol").AddStatement(sst.IRI(dataBase+"#friend"), dave)
		dave.AddStatement(sst.IRI(dataBase+"#items"), list)
		shapes = readNativeTestGraph(t, mode, shapeBase, ":Shape sh:targetNode data:Alice .\n:Shape sh:path (data:knows data:friend data:items) .\n:Shape sh:minCount 1 .\n:Shape sh:maxCount 1 .")
		counted := &nativeCountingGraph{NamedGraph: data}
		result, err = ValidateSHACLNative(context.Background(), counted, shapes)
		require.NoError(t, err)
		assertNativeReport(t, result)
		require.Equal(t, 4, counted.queries, "query Dave only once after the two routes converge")
		require.Equal(t, 5, counted.visits)
	}
}

func TestNativeSHACLSequenceSharedDefinitions(t *testing.T) {
	data := readNativeTestGraph(t, sst.SubjectTriplexMode, dataBase, "")
	shapes := readNativeTestGraph(t, sst.SubjectObjectTriplexMode, shapeBase, `
:First sh:targetNode data:Alice .
:First sh:path _:path .
:First sh:minCount 1 .
:Second sh:targetNode data:Alice .
:Second sh:path _:path .
:Second sh:minCount 1 .
_:path rdf:first data:knows .
_:path rdf:rest [ rdf:first data:email ; rdf:rest rdf:nil ] .`)
	snapshot := func(graph sst.NamedGraph) string {
		var out bytes.Buffer
		require.NoError(t, graph.SstWrite(&out))
		return out.String()
	}
	db, sb := snapshot(data), snapshot(shapes)
	dm, sm := data.IsModified(), shapes.IsModified()
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(
		t, result,
		nativeExpectedRow{focus: "data:Alice", source: "shapes:First", path: "_:path", pathTriples: "_:path rdf:first data:knows .\n_:path rdf:rest [ rdf:first data:email ; rdf:rest rdf:nil ] ."},
		nativeExpectedRow{focus: "data:Alice", source: "shapes:Second", path: "_:path"},
	)
	require.Len(t, result.Origins, 1, "the shared path head maps to its original TermCollection")
	require.Equal(t, db, snapshot(data))
	require.Equal(t, sb, snapshot(shapes))
	require.Equal(t, dm, data.IsModified())
	require.Equal(t, sm, shapes.IsModified())
	data = readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ":Alice :p :B .\n:B :q :C .\n:C :p :D .\n:D :q \"value\" .")
	shapes = readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, `
:Shape sh:targetNode data:Alice .
:Shape sh:path (_:shared _:shared) .
:Shape sh:datatype xsd:integer .
_:shared rdf:first data:p .
_:shared rdf:rest [ rdf:first data:q ; rdf:rest rdf:nil ] .`)
	result, err = ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result, nativeExpectedRow{focus: "data:Alice", source: "shapes:Shape", path: "_:path", pathTriples: "_:path rdf:first _:shared .\n_:path rdf:rest [ rdf:first _:shared ; rdf:rest rdf:nil ] .\n_:shared rdf:first data:p .\n_:shared rdf:rest [ rdf:first data:q ; rdf:rest rdf:nil ] .", component: "DatatypeConstraintComponent", value: `"value"`})
	require.Len(t, result.Origins, 2)
}

type nativePathErrorGraph struct {
	sst.NamedGraph
	predicate string
	err       error
}

func (g *nativePathErrorGraph) ForEachTriple(ctx context.Context, s, p sst.Node, o sst.Term, visit func(sst.Node, sst.Node, sst.Term) (bool, error)) error {
	if p != nil && p.IRI().String() == g.predicate {
		return g.err
	}
	return g.NamedGraph.ForEachTriple(ctx, s, p, o, visit)
}

func TestNativeSHACLSequenceControlsAndScope(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ":Alice :knows :Bob .\n:Alice :knows :Carol .\n:Bob :email 42 .\n:Carol :email 43 .")
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeSequenceShape)
	counted := &nativeCountingGraph{NamedGraph: data}
	result, err := ValidateSHACLNative(context.Background(), counted, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result)
	require.Equal(t, 2, counted.queries, "stop after the first endpoint satisfies minCount")
	require.Equal(t, 3, counted.visits, "two first-hop nodes, then one endpoint")
	shapes = readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeSequenceShape+":EmailShape sh:datatype xsd:string .")
	counted = &nativeCountingGraph{NamedGraph: data}
	result, err = ValidateSHACLNative(context.Background(), counted, shapes)
	require.NoError(t, err)
	assertNativeReport(
		t, result,
		nativeExpectedRow{focus: "data:Alice", source: "shapes:EmailShape", path: "_:path", pathTriples: "_:path rdf:first data:knows .\n_:path rdf:rest [ rdf:first data:email ; rdf:rest rdf:nil ] .", component: "DatatypeConstraintComponent", value: "42"},
		nativeExpectedRow{focus: "data:Alice", source: "shapes:EmailShape", path: "_:path", component: "DatatypeConstraintComponent", value: "43"},
	)
	require.Equal(t, 3, counted.queries)
	require.Equal(t, 4, counted.visits, "value constraints must examine both endpoints")
	failure := errors.New("second path step failed")
	result, err = ValidateSHACLNative(context.Background(), &nativePathErrorGraph{data, dataBase + "#email", failure}, shapes)
	require.ErrorIs(t, err, failure)
	require.Nil(t, result)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result, err = ValidateSHACLNative(ctx, &nativeCancelGraph{NamedGraph: data, cancel: cancel}, shapes)
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, result)
	data = readNativeTestGraph(t, sst.SubjectTriplexMode, dataBase, ":Alice :knows :Bob .")
	other := data.Stage().CreateNamedGraph(sst.IRI("urn:native:other"))
	external := other.CreateIRINode("Other")
	external.AddStatement(sst.IRI(dataBase+"#email"), sst.String("other@example.com"))
	data.GetIRINodeByFragment("Alice").AddStatement(sst.IRI(dataBase+"#knows"), external)
	require.NoError(t, data.AddImport(other))
	result, err = ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result, nativeExpectedRow{focus: "data:Alice", source: "shapes:EmailShape", path: "(data:knows data:email)"})
}

func TestNativeSHACLSequenceSyntax(t *testing.T) {
	for _, path := range []string{"(data:knows)", "(1 2)", "(data:knows 1)", "(data:knows [])", "(data:knows (data:email))"} {
		data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, "")
		shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, ":Shape sh:path "+path+" .\n:Shape sh:deactivated true .")
		result, err := ValidateSHACLNative(context.Background(), data, shapes)
		require.ErrorIs(t, err, ErrInvalidSHACLShape)
		require.Nil(t, result)
	}
	for _, inverse := range []bool{false, true} {
		data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, "")
		shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, ":Shape sh:targetNode data:Alice .")
		path := shapes.CreateCollection(sst.IRI(dataBase+"#knows"), sst.IRI(dataBase+"#email"))
		var recursive sst.Term = path
		if inverse {
			inverseNode := shapes.CreateBlankNode()
			inverseNode.AddStatement(sst.IRI(nativeSH+"inversePath"), path)
			recursive = inverseNode
		}
		path.SetMembers(sst.IRI(dataBase+"#knows"), recursive)
		shapes.GetIRINodeByFragment("Shape").AddStatement(sst.IRI(nativeSH+"path"), path)
		result, err := ValidateSHACLNative(context.Background(), data, shapes)
		require.ErrorIs(t, err, ErrInvalidSHACLShape)
		require.ErrorContains(t, err, "cyclic property path")
		require.Nil(t, result)
	}
}

const nativeAlternativeShape = `
:EmailShape a sh:PropertyShape .
:EmailShape sh:targetNode data:Alice .
:EmailShape sh:path [ sh:alternativePath (data:email data:workEmail) ] .
:EmailShape sh:minCount 1 .
`

func TestNativeSHACLAlternativeExample(t *testing.T) {
	for _, sample := range []struct{ name, data, component, value string }{
		{"work email", `:Alice :workEmail "alice@work.example" .`, "", ""},
		{"same email twice", ":Alice :email \"same@example.com\" .\n:Alice :workEmail \"same@example.com\" .", "", ""},
		{"missing email", `:Alice :name "Alice" .`, "MinCountConstraintComponent", ""},
		{"wrong datatype", `:Alice :workEmail 42 .`, "DatatypeConstraintComponent", "42"},
	} {
		t.Run(sample.name, func(t *testing.T) {
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, sample.data)
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeAlternativeShape+":EmailShape sh:maxCount 1 .\n:EmailShape sh:datatype xsd:string .")
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			if sample.component == "" {
				assertNativeReport(t, result)
			} else {
				assertNativeReport(t, result, nativeExpectedRow{focus: "data:Alice", source: "shapes:EmailShape", path: "[ sh:alternativePath (data:email data:workEmail) ]", component: sample.component, value: sample.value})
			}
		})
	}
}

func TestNativeSHACLAlternativeValues(t *testing.T) {
	for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
		for _, sample := range []struct{ name, data, path, target, constraint, component, value string }{
			{"first branch", `:Alice :email "email" .`, "[ sh:alternativePath (data:email data:workEmail) ]", "data:Alice", "", "", ""},
			{"second branch", `:Alice :workEmail "email" .`, "[ sh:alternativePath (data:email data:workEmail) ]", "data:Alice", "", "", ""},
			{"third branch", `:Alice :otherEmail "email" .`, "[ sh:alternativePath (data:email data:workEmail data:otherEmail) ]", "data:Alice", "", "", ""},
			{"missing", `:Alice :other "email" .`, "[ sh:alternativePath (data:email data:workEmail) ]", "data:Alice", "", "MinCountConstraintComponent", ""},
			{"same literal", ":Alice :email \"same\" .\n:Alice :workEmail \"same\" .", "[ sh:alternativePath (data:email data:workEmail) ]", "data:Alice", "sh:maxCount 1 ; sh:nodeKind sh:IRI", "NodeKindConstraintComponent", `"same"`},
			{"two values", ":Alice :email \"first\" .\n:Alice :workEmail \"second\" .", "[ sh:alternativePath (data:email data:workEmail) ]", "data:Alice", "sh:maxCount 1", "MaxCountConstraintComponent", ""},
			{"different datatypes", ":Alice :email 1 .\n:Alice :workEmail \"1\" .", "[ sh:alternativePath (data:email data:workEmail) ]", "data:Alice", "sh:maxCount 1", "MaxCountConstraintComponent", ""},
			{"different languages", ":Alice :email \"hello\"@en .\n:Alice :workEmail \"hello\"@de .", "[ sh:alternativePath (data:email data:workEmail) ]", "data:Alice", "sh:maxCount 1", "MaxCountConstraintComponent", ""},
			{"shared blank", ":Alice :email _:b .\n:Alice :workEmail _:b .\n_:b :name \"B\" .", "[ sh:alternativePath (data:email data:workEmail) ]", "data:Alice", "sh:maxCount 1", "", ""},
			{"distinct blanks", ":Alice :email _:b .\n:Alice :workEmail _:c .\n_:b :name \"same\" .\n_:c :name \"same\" .", "[ sh:alternativePath (data:email data:workEmail) ]", "data:Alice", "sh:maxCount 1", "MaxCountConstraintComponent", ""},
			{"nested alternative", `:Alice :otherEmail "email" .`, "[ sh:alternativePath (data:email [ sh:alternativePath (data:workEmail data:otherEmail) ]) ]", "data:Alice", "", "", ""},
			{"after sequence", ":Alice :knows :Bob .\n:Bob :workEmail \"email\" .", "(data:knows [ sh:alternativePath (data:email data:workEmail) ])", "data:Alice", "", "", ""},
			{"before sequence", ":Alice :knows :Bob .\n:Alice :colleague :Carol .\n:Carol :email \"email\" .", "([ sh:alternativePath (data:knows data:colleague) ] data:email)", "data:Alice", "", "", ""},
			{"sequence branches", ":Alice :colleague :Bob .\n:Bob :workEmail \"email\" .", "[ sh:alternativePath ((data:knows data:email) (data:colleague data:workEmail)) ]", "data:Alice", "", "", ""},
			{"inverse member", ":Bob :knows :Alice .", "[ sh:alternativePath (data:email [ sh:inversePath data:knows ]) ]", "data:Alice", "sh:nodeKind sh:Literal", "NodeKindConstraintComponent", "data:Bob"},
			{"inverse alternative", ":Alice :colleague :Bob .", "[ sh:inversePath [ sh:alternativePath (data:knows data:colleague) ] ]", "data:Bob", "sh:nodeKind sh:Literal", "NodeKindConstraintComponent", "data:Alice"},
			{"inverse sequence branches", ":Alice :colleague :Bob .\n:Bob :workEmail \"email\" .", "[ sh:inversePath [ sh:alternativePath ((data:knows data:email) (data:colleague data:workEmail)) ] ]", `"email"`, "sh:nodeKind sh:Literal", "NodeKindConstraintComponent", "data:Alice"},
		} {
			t.Run(fmt.Sprintf("mode%d/%s", mode, sample.name), func(t *testing.T) {
				data := readNativeTestGraph(t, mode, dataBase, sample.data)
				body := ":Shape sh:targetNode " + sample.target + " .\n:Shape sh:path " + sample.path + " .\n:Shape sh:minCount 1 .\n"
				if sample.constraint != "" {
					body += ":Shape " + sample.constraint + " ."
				}
				shapes := readNativeTestGraph(t, mode, shapeBase, body)
				result, err := ValidateSHACLNative(context.Background(), data, shapes)
				require.NoError(t, err)
				if sample.component == "" {
					assertNativeReport(t, result)
				} else {
					assertNativeReport(t, result, nativeExpectedRow{focus: sample.target, source: "shapes:Shape", path: sample.path, component: sample.component, value: sample.value})
				}
			})
		}
	}
}

func TestNativeSHACLAlternativeCollections(t *testing.T) {
	for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
		for _, literal := range []bool{false, true} {
			data := readNativeTestGraph(t, mode, dataBase, `:Alice :name "Alice" .`)
			var list sst.Term = data.CreateCollection(sst.IntegerOf(1))
			if literal {
				list = sst.NewLiteralCollection(sst.IntegerOf(1))
			}
			alice := data.GetIRINodeByFragment("Alice")
			alice.AddStatement(sst.IRI(dataBase+"#email"), list)
			alice.AddStatement(sst.IRI(dataBase+"#workEmail"), list)
			shapes := readNativeTestGraph(t, mode, shapeBase, nativeAlternativeShape+":EmailShape sh:maxCount 1 .")
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			if literal {
				assertNativeReport(t, result, nativeExpectedRow{focus: "data:Alice", source: "shapes:EmailShape", path: "[ sh:alternativePath (data:email data:workEmail) ]", component: "MaxCountConstraintComponent"})
			} else {
				assertNativeReport(t, result)
			}
			// Repeating a branch reaches the very same Triple occurrence.
			shapes = readNativeTestGraph(t, mode, shapeBase, strings.ReplaceAll(nativeAlternativeShape, "data:workEmail", "data:email")+":EmailShape sh:maxCount 1 .")
			result, err = ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			assertNativeReport(t, result)
			if !literal {
				continue
			}
			// Both distinct heads are checked; Origins must retain the original handle.
			shapes = readNativeTestGraph(t, mode, shapeBase, nativeAlternativeShape+":EmailShape sh:nodeKind sh:IRI .")
			result, err = ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			assertNativeReport(
				t, result,
				nativeExpectedRow{focus: "data:Alice", source: "shapes:EmailShape", path: "_:p", pathTriples: "_:p sh:alternativePath (data:email data:workEmail) .", component: "NodeKindConstraintComponent", value: "_:firstHead"},
				nativeExpectedRow{focus: "data:Alice", source: "shapes:EmailShape", path: "_:p", component: "NodeKindConstraintComponent", value: "_:secondHead"},
			)
			occurrences := 0
			for _, original := range result.Origins {
				if _, ok := original.(sst.LiteralCollection); ok {
					require.Same(t, list, original)
					occurrences++
				}
			}
			require.Equal(t, 2, occurrences)
		}
	}
}

func TestNativeSHACLAlternativeSyntax(t *testing.T) {
	for _, sample := range []struct {
		path, extra string
		unsupported bool
	}{
		{`[ sh:alternativePath () ]`, "", false},
		{`[ sh:alternativePath (data:email) ]`, "", false},
		{`[ sh:alternativePath data:email ]`, "", false},
		{`[ sh:alternativePath "email" ]`, "", false},
		{`[ sh:alternativePath [] ]`, "", false},
		{`[ sh:alternativePath (1 2) ]`, "", false},
		{`[ sh:alternativePath (data:email 42) ]`, "", false},
		{`[ sh:alternativePath (data:email []) ]`, "", false},
		{`[ sh:alternativePath (data:email data:workEmail), (data:email data:otherEmail) ]`, "", false},
		{`[ sh:alternativePath (data:email data:workEmail) ; sh:inversePath data:email ]`, "", false},
		{`[ sh:alternativePath (data:email data:workEmail) ; rdfs:label "path" ]`, "", false},
		{`[ sh:alternativePath (data:email data:workEmail) ; a rdf:Property ]`, "", false},
		{`[ sh:alternativePath (data:email [ sh:oneOrMorePath rdf:first ]) ]`, "", true},
		{`[ sh:alternativePath (data:email rdf:first) ]`, "", true},
		{`[ sh:alternativePath _:list ]`, "_:list rdf:first data:email .\n_:list rdf:rest _:list .", true},
	} {
		data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, "")
		shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, ":Shape sh:path "+sample.path+" .\n:Shape sh:deactivated true .\n"+sample.extra)
		result, err := ValidateSHACLNative(context.Background(), data, shapes)
		if sample.unsupported {
			require.ErrorIs(t, err, ErrUnsupportedSHACL)
		} else {
			require.ErrorIs(t, err, ErrInvalidSHACLShape)
		}
		require.Nil(t, result)
	}
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, "")
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, ":Shape sh:targetNode data:Alice .")
	path := shapes.CreateBlankNode()
	list := shapes.CreateCollection(sst.IRI(dataBase+"#email"), path)
	path.AddStatement(sst.IRI(nativeSH+"alternativePath"), list)
	shapes.GetIRINodeByFragment("Shape").AddStatement(sst.IRI(nativeSH+"path"), path)
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.ErrorIs(t, err, ErrInvalidSHACLShape)
	require.ErrorContains(t, err, "cyclic property path")
	require.Nil(t, result)
}

func TestNativeSHACLAlternativeSharedDefinitions(t *testing.T) {
	data := readNativeTestGraph(t, sst.SubjectTriplexMode, dataBase, "")
	shapes := readNativeTestGraph(t, sst.SubjectObjectTriplexMode, shapeBase, `
:First sh:targetNode data:Alice .
:First sh:path _:alternative .
:First sh:minCount 1 .
:Second sh:targetNode data:Alice .
:Second sh:path _:list .
:Second sh:minCount 1 .
_:alternative sh:alternativePath _:list .
_:list rdf:first data:email .
_:list rdf:rest [ rdf:first data:workEmail ; rdf:rest rdf:nil ] .`)
	snapshot := func(graph sst.NamedGraph) string {
		var out bytes.Buffer
		require.NoError(t, graph.SstWrite(&out))
		return out.String()
	}
	db, sb := snapshot(data), snapshot(shapes)
	dm, sm := data.IsModified(), shapes.IsModified()
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(
		t, result,
		nativeExpectedRow{focus: "data:Alice", source: "shapes:First", path: "_:alt", pathTriples: "_:alt sh:alternativePath _:list .\n_:list rdf:first data:email .\n_:list rdf:rest [ rdf:first data:workEmail ; rdf:rest rdf:nil ] ."},
		nativeExpectedRow{focus: "data:Alice", source: "shapes:Second", path: "_:list"},
	)
	require.Len(t, result.Origins, 2)
	require.Equal(t, db, snapshot(data))
	require.Equal(t, sb, snapshot(shapes))
	require.Equal(t, dm, data.IsModified())
	require.Equal(t, sm, shapes.IsModified())
	data = readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ":Bob :knows :Alice .")
	shapes = readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, `
:Shape sh:targetNode data:Alice .
:Shape sh:path [ sh:alternativePath (_:inverse _:inverse) ] .
:Shape sh:nodeKind sh:Literal .
_:inverse sh:inversePath data:knows .`)
	result, err = ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result, nativeExpectedRow{focus: "data:Alice", source: "shapes:Shape", path: "[ sh:alternativePath (_:inverse _:inverse) ]", pathTriples: "_:inverse sh:inversePath data:knows .", component: "NodeKindConstraintComponent", value: "data:Bob"})
	require.Len(t, result.Origins, 3)
}

func TestNativeSHACLAlternativeControlsAndScope(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ":Alice :email 42 .\n:Alice :workEmail 43 .")
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeAlternativeShape)
	counted := &nativeCountingGraph{NamedGraph: data}
	result, err := ValidateSHACLNative(context.Background(), counted, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result)
	require.Equal(t, 1, counted.queries, "minCount can stop before querying the second branch")
	require.Equal(t, 1, counted.visits)
	shapes = readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeAlternativeShape+":EmailShape sh:datatype xsd:string .")
	counted = &nativeCountingGraph{NamedGraph: data}
	result, err = ValidateSHACLNative(context.Background(), counted, shapes)
	require.NoError(t, err)
	assertNativeReport(
		t, result,
		nativeExpectedRow{focus: "data:Alice", source: "shapes:EmailShape", path: "_:p", pathTriples: "_:p sh:alternativePath (data:email data:workEmail) .", component: "DatatypeConstraintComponent", value: "42"},
		nativeExpectedRow{focus: "data:Alice", source: "shapes:EmailShape", path: "_:p", component: "DatatypeConstraintComponent", value: "43"},
	)
	require.Equal(t, 2, counted.queries)
	require.Equal(t, 2, counted.visits)
	failure := errors.New("second alternative failed")
	result, err = ValidateSHACLNative(context.Background(), &nativePathErrorGraph{data, dataBase + "#workEmail", failure}, shapes)
	require.ErrorIs(t, err, failure)
	require.Nil(t, result)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result, err = ValidateSHACLNative(ctx, &nativeCancelGraph{NamedGraph: data, cancel: cancel}, shapes)
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, result)
	data = readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ":Alice :knows :Bob .\n:Alice :colleague :Bob .\n:Bob :email \"email\" .")
	shapes = readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, `
:Shape sh:targetNode data:Alice .
:Shape sh:path ([ sh:alternativePath (data:knows data:colleague) ] data:email) .
:Shape sh:minCount 1 .
:Shape sh:maxCount 1 .`)
	counted = &nativeCountingGraph{NamedGraph: data}
	result, err = ValidateSHACLNative(context.Background(), counted, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result)
	require.Equal(t, 3, counted.queries, "converging branches query Bob's email once")
	require.Equal(t, 3, counted.visits)
	data = readNativeTestGraph(t, sst.SubjectTriplexMode, dataBase, `:Alice :name "Alice" .`)
	other := data.Stage().CreateNamedGraph(sst.IRI("urn:native:other"))
	external := other.CreateIRINode("Other")
	external.AddStatement(sst.IRI(dataBase+"#email"), sst.String("external@example.com"))
	data.GetIRINodeByFragment("Alice").AddStatement(sst.IRI(dataBase+"#knows"), external)
	require.NoError(t, data.AddImport(other))
	shapes = readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, `
:Shape sh:targetNode data:Alice .
:Shape sh:path [ sh:alternativePath ((data:knows data:email) data:workEmail) ] .
:Shape sh:minCount 1 .`)
	result, err = ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result, nativeExpectedRow{focus: "data:Alice", source: "shapes:Shape", path: "[ sh:alternativePath ((data:knows data:email) data:workEmail) ]"})
}

func TestNativeSHACLAlternativeRepeatedSubpaths(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, "")
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, ":Shape sh:targetNode data:Alice .\n:Shape sh:minCount 1 .")
	var path sst.Term = sst.IRI(dataBase + "#email")
	for range 8 {
		list := shapes.CreateCollection(path, path)
		node := shapes.CreateBlankNode()
		node.AddStatement(sst.IRI(nativeSH+"alternativePath"), list)
		path = node
	}
	shapes.GetIRINodeByFragment("Shape").AddStatement(sst.IRI(nativeSH+"path"), path)
	counted := &nativeCountingGraph{NamedGraph: data}
	result, err := ValidateSHACLNative(context.Background(), counted, shapes)
	require.NoError(t, err)
	t.Cleanup(result.Report.Stage().Close)
	require.False(t, result.Conforms)
	require.Equal(t, 1, counted.queries, "eight levels of shared alternatives must not expand into 256 identical queries")
	rows := result.Report.GetIRINodeByFragment("report").GetObjects(sst.IRI(nativeSH + "result"))
	require.Len(t, rows, 1)
	component := rows[0].(sst.IBNode).GetObjects(sst.IRI(nativeSH + "sourceConstraintComponent"))
	require.Len(t, component, 1)
	require.Equal(t, nativeSH+"MinCountConstraintComponent", component[0].(sst.Node).IRI().String())
	require.Len(t, result.Origins, 16, "retain each original operator and parameter-list head")
}
