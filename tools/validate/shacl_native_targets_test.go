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

func TestNativeSHACLPredicateTargets(t *testing.T) {
	for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
		for _, sample := range []struct {
			name, data, targets string
			focuses             []string
		}{
			{"subjects", ":Alice :knows :Bob .\n:Bob :other :Carol .", "sh:targetSubjectsOf data:knows", []string{"data:Alice"}},
			{"objects", ":Alice :knows :Bob .\n:Bob :other :Carol .", "sh:targetObjectsOf data:knows", []string{"data:Bob"}},
			{"subject repeated across values", ":Alice :knows :Bob .\n:Alice :knows :Carol .", "sh:targetSubjectsOf data:knows", []string{"data:Alice"}},
			{"shared IRI object", ":Alice :knows :Bob .\n:Carol :knows :Bob .", "sh:targetObjectsOf data:knows", []string{"data:Bob"}},
			{"shared blank object", ":Alice :knows _:b .\n:Carol :knows _:b .\n_:b :hint \"shared\" .", "sh:targetObjectsOf data:knows", []string{"_:focus"}},
			{"distinct blank objects", ":Alice :knows _:a .\n:Carol :knows _:b .\n_:a :hint \"same\" .\n_:b :hint \"same\" .", "sh:targetObjectsOf data:knows", []string{"_:first", "_:second"}},
			{"blank subject", "_:a :knows :Bob .", "sh:targetSubjectsOf data:knows", []string{"_:focus"}},
			{"Literal object", ":Alice :knows \"Bob\" .", "sh:targetObjectsOf data:knows", []string{`"Bob"`}},
			{"repeated Literal", ":Alice :knows \"Bob\" .\n:Carol :knows \"Bob\" .", "sh:targetObjectsOf data:knows", []string{`"Bob"`}},
			{"different numeric datatypes", ":Alice :knows 1 .\n:Carol :knows \"1\"^^xsd:int .", "sh:targetObjectsOf data:knows", []string{"1", `"1"^^xsd:int`}},
			{"language case deduplication", ":Alice :knows \"Hill\"@en-NZ .\n:Carol :knows \"Hill\"@EN-nz .", "sh:targetObjectsOf data:knows", []string{`"Hill"@en-NZ`}},
			{"language tags stay distinct", ":Alice :knows \"Hill\"@en .\n:Carol :knows \"Hill\"@en-NZ .", "sh:targetObjectsOf data:knows", []string{`"Hill"@en`, `"Hill"@en-NZ`}},
			{"multiple subject predicates", ":Alice :knows :Bob .\n:Carol :other :Bob .", "sh:targetSubjectsOf data:knows .\n:Shape sh:targetSubjectsOf data:other", []string{"data:Alice", "data:Carol"}},
			{"multiple object predicates", ":Alice :knows :Bob .\n:Alice :other :Carol .", "sh:targetObjectsOf data:knows .\n:Shape sh:targetObjectsOf data:other", []string{"data:Bob", "data:Carol"}},
			{"subject and object union", ":Alice :knows :Alice .\n:Alice :knows :Bob .", "sh:targetSubjectsOf data:knows .\n:Shape sh:targetObjectsOf data:knows", []string{"data:Alice", "data:Bob"}},
			{"no match", ":Alice :other :Bob .", "sh:targetSubjectsOf data:knows", nil},
			{"implicit Ontology subject", "", "sh:targetSubjectsOf rdf:type", []string{"<" + dataBase + ">"}},
			{"implicit Ontology object", "", "sh:targetObjectsOf rdf:type", []string{"owl:Ontology"}},
			{"empty list is rdf nil", ":Alice :knows () .", "sh:targetObjectsOf data:knows", []string{"rdf:nil"}},
		} {
			t.Run(fmt.Sprintf("mode%d/%s", mode, sample.name), func(t *testing.T) {
				data := readNativeTestGraph(t, mode, dataBase, sample.data)
				shapes := readNativeTestGraph(t, mode, shapeBase, ":Shape a sh:NodeShape .\n:Shape "+sample.targets+" .\n:Shape sh:class data:Required .")
				result, err := ValidateSHACLNative(context.Background(), data, shapes)
				require.NoError(t, err)
				var rows []nativeExpectedRow
				for _, focus := range sample.focuses {
					rows = append(rows, nativeExpectedRow{focus: focus, value: focus, source: "shapes:Shape", component: "ClassConstraintComponent", nodeShape: true})
				}
				assertNativeReport(t, result, rows...)
			})
		}
	}
}

func TestNativeSHACLTargetUnion(t *testing.T) {
	data := readNativeTestGraph(t, sst.SubjectTriplexMode, dataBase, ":Alice a :Person .\n:Alice a <"+shapeBase+"#Shape> .\n:Alice :knows :Alice .")
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, `
:Shape a sh:NodeShape .
:Shape a rdfs:Class .
:Shape sh:targetNode data:Alice .
:Shape sh:targetClass data:Person .
:Shape sh:targetSubjectsOf data:knows .
:Shape sh:targetObjectsOf data:knows .
:Shape sh:class data:Required .`)
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result, nativeExpectedRow{focus: "data:Alice", value: "data:Alice", source: "shapes:Shape", component: "ClassConstraintComponent", nodeShape: true})
}

// This example and its complete Turtle inputs are documented in shacl-plan.md.
func TestNativeSHACLPredicateTargetsExample(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, `
:Alice :knows :Bob .
:Bob :knows :Carol .
:Alice :name "Alice" .
:Carol :name "Carol" .`)
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, `
:SubjectsShape a sh:NodeShape .
:SubjectsShape sh:targetSubjectsOf data:knows .
:SubjectsShape sh:property :SubjectNameShape .
:SubjectNameShape sh:path data:name .
:SubjectNameShape sh:minCount 1 .
:ObjectsShape a sh:NodeShape .
:ObjectsShape sh:targetObjectsOf data:knows .
:ObjectsShape sh:property :ObjectNameShape .
:ObjectNameShape sh:path data:name .
:ObjectNameShape sh:minCount 1 .`)
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result,
		nativeExpectedRow{focus: "data:Bob", source: "shapes:SubjectNameShape"},
		nativeExpectedRow{focus: "data:Bob", source: "shapes:ObjectNameShape"})
	t.Log("SubjectsShape targets Alice and Bob; ObjectsShape targets Bob and Carol; Bob lacks a name, so the two PropertyShapes each produce one result")
}

func TestNativeSHACLPredicateTargetsCollections(t *testing.T) {
	for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
		for _, literal := range []bool{false, true} {
			t.Run(fmt.Sprintf("mode%d/LiteralCollection=%t", mode, literal), func(t *testing.T) {
				stage := sst.OpenStage(mode)
				t.Cleanup(stage.Close)
				data := stage.CreateNamedGraph(sst.IRI(dataBase))
				var list sst.Term
				if literal {
					list = sst.NewLiteralCollection(sst.String("first"), sst.String("second"))
				} else {
					list = data.CreateCollection(sst.String("first"), sst.IRI(dataBase+"#Other"))
				}
				for _, name := range []string{"Alice", "Bob"} {
					data.CreateIRINode(name).AddStatement(sst.IRI(dataBase+"#items"), list)
				}
				shapes := readNativeTestGraph(t, mode, shapeBase, `
:FirstShape sh:targetObjectsOf data:items .
:FirstShape sh:nodeKind sh:IRI .
:SecondShape sh:targetObjectsOf data:items .
:SecondShape sh:nodeKind sh:Literal .`)
				result, err := ValidateSHACLNative(context.Background(), data, shapes)
				require.NoError(t, err)
				focuses := []string{"_:head"}
				if literal {
					focuses = []string{"_:firstHead", "_:secondHead"}
				}
				var rows []nativeExpectedRow
				for _, source := range []string{"shapes:FirstShape", "shapes:SecondShape"} {
					for _, focus := range focuses {
						rows = append(rows, nativeExpectedRow{focus: focus, value: focus, source: source, component: "NodeKindConstraintComponent", nodeShape: true})
					}
				}
				assertNativeReport(t, result, rows...)
				require.Len(t, result.Origins, len(focuses), "one report identity per RDF head, shared across Shapes")
				for _, original := range result.Origins {
					if literal {
						collection, ok := original.(sst.LiteralCollection)
						require.True(t, ok)
						require.Equal(t, []interface{}{sst.String("first"), sst.String("second")}, collection.Values())
					} else {
						require.Same(t, list, original)
					}
				}
				data.Stage().Close()
				shapes.Stage().Close()
				require.NoError(t, result.Report.RdfWrite(&strings.Builder{}, sst.RdfFormatTurtle))
			})
		}
	}
}

func TestNativeSHACLPredicateTargetsGraphScope(t *testing.T) {
	for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
		data := readNativeTestGraph(t, mode, dataBase, ":Alice :knows :Bob .")
		other := data.Stage().CreateNamedGraph(sst.IRI("urn:example:target-other"))
		other.CreateIRINode("Other").AddStatement(sst.IRI(dataBase+"#knows"), sst.IRI(dataBase+"#Carol"))
		require.NoError(t, data.AddImport(other))
		for _, sample := range []struct{ selector, predicate, focus string }{
			{"targetSubjectsOf", "data:knows", "data:Alice"},
			{"targetObjectsOf", "data:knows", "data:Bob"},
			{"targetSubjectsOf", "owl:imports", "<" + dataBase + ">"},
			{"targetObjectsOf", "owl:imports", "<urn:example:target-other>"},
		} {
			shapes := readNativeTestGraph(t, mode, shapeBase, ":Shape sh:"+sample.selector+" "+sample.predicate+" .\n:Shape sh:class data:Required .\n:NotData data:knows data:Ghost .")
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			assertNativeReport(t, result, nativeExpectedRow{focus: sample.focus, value: sample.focus, source: "shapes:Shape", component: "ClassConstraintComponent", nodeShape: true})
		}
	}
}

func TestNativeSHACLPredicateTargetsPropertyShape(t *testing.T) {
	data := readNativeTestGraph(t, sst.SubjectTriplexMode, dataBase, ":Alice :knows \"Bob\" .")
	shapes := readNativeTestGraph(t, sst.SubjectObjectTriplexMode, shapeBase, `
:NameShape a sh:PropertyShape .
:NameShape sh:targetObjectsOf data:knows .
:NameShape sh:path data:name .
:NameShape sh:minCount 1 .`)
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result, nativeExpectedRow{focus: `"Bob"`, source: "shapes:NameShape"})
}

func TestNativeSHACLPredicateTargetsListProjection(t *testing.T) {
	for _, parameter := range []string{"targetSubjectsOf", "targetObjectsOf"} {
		for _, predicate := range []string{"rdf:first", "rdf:rest"} {
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ":Alice :items (1 2) .")
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, ":Shape sh:"+parameter+" "+predicate+" .\n:Shape sh:deactivated true .")
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.ErrorIs(t, err, ErrUnsupportedSHACL)
			require.ErrorContains(t, err, "list projection")
			require.Nil(t, result)
		}
	}
	for _, list := range []string{"(1 2)", "(data:Bob data:Carol)"} {
		for _, predicate := range []string{"rdf:first", "rdf:rest"} {
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ":Alice :items "+list+" .")
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, ":Shape sh:targetObjectsOf data:items .\n:Shape sh:path "+predicate+" .\n:Shape sh:minCount 1 .")
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.ErrorIs(t, err, ErrUnsupportedSHACL)
			require.ErrorContains(t, err, "list projection")
			require.Nil(t, result)
		}
	}
}

type nativeTargetErrorGraph struct {
	sst.NamedGraph
	err error
}

func (g *nativeTargetErrorGraph) ForEachTriple(context.Context, sst.Node, sst.Node, sst.Term, func(sst.Node, sst.Node, sst.Term) (bool, error)) error {
	return g.err
}

func TestNativeSHACLPredicateTargetsControls(t *testing.T) {
	for _, parameter := range []string{"targetSubjectsOf", "targetObjectsOf"} {
		data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ":Alice :knows :Bob .")
		body := ":Shape sh:" + parameter + " data:knows .\n:Shape sh:class data:Required ."
		shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, body)
		ctx, cancel := context.WithCancel(context.Background())
		wrapped := &nativeCancelGraph{NamedGraph: data, cancel: cancel}
		result, err := ValidateSHACLNative(ctx, wrapped, shapes)
		require.ErrorIs(t, err, context.Canceled)
		require.Nil(t, result)
		require.Equal(t, 1, wrapped.visits)
		cancel()
		failure := errors.New("target query failed")
		result, err = ValidateSHACLNative(context.Background(), &nativeTargetErrorGraph{data, failure}, shapes)
		require.ErrorIs(t, err, failure)
		require.Nil(t, result)
		inactive := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, body+"\n:Shape sh:deactivated true .")
		counting := &nativeCountingGraph{NamedGraph: data}
		result, err = ValidateSHACLNative(context.Background(), counting, inactive)
		require.NoError(t, err)
		assertNativeReport(t, result)
		require.Zero(t, counting.queries, "an inactive Shape must not select targets")
	}
}

func TestNativeSHACLPredicateTargetsShapeErrors(t *testing.T) {
	for _, parameter := range []string{"targetSubjectsOf", "targetObjectsOf"} {
		for _, value := range []string{`"knows"`, "_:predicate", "(data:knows)"} {
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, "")
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, ":Shape sh:"+parameter+" "+value+" .\n:Shape sh:deactivated true .")
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.ErrorIs(t, err, ErrInvalidSHACLShape)
			require.Nil(t, result)
		}
	}
}

func TestNativeSHACLPredicateTargetsDistinctHeads(t *testing.T) {
	for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
		for _, literal := range []bool{false, true} {
			stage := sst.OpenStage(mode)
			t.Cleanup(stage.Close)
			data := stage.CreateNamedGraph(sst.IRI(dataBase))
			alice := data.CreateIRINode("Alice")
			if literal {
				// Reusing a storage handle under different predicates still denotes
				// two RDF list heads, unlike a shared TermCollection Blank Node.
				list := sst.NewLiteralCollection(sst.IntegerOf(1), sst.IntegerOf(2))
				alice.AddStatement(sst.IRI(dataBase+"#items"), list)
				alice.AddStatement(sst.IRI(dataBase+"#otherItems"), list)
			} else {
				for _, predicate := range []string{"items", "otherItems"} {
					alice.AddStatement(sst.IRI(dataBase+"#"+predicate), data.CreateCollection(sst.IntegerOf(1), sst.IntegerOf(2)))
				}
			}
			shapes := readNativeTestGraph(t, mode, shapeBase, `
:Shape sh:targetObjectsOf data:items .
:Shape sh:targetObjectsOf data:otherItems .
:Shape sh:nodeKind sh:IRI .`)
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			assertNativeReport(t, result,
				nativeExpectedRow{focus: "_:first", value: "_:first", source: "shapes:Shape", component: "NodeKindConstraintComponent", nodeShape: true},
				nativeExpectedRow{focus: "_:second", value: "_:second", source: "shapes:Shape", component: "NodeKindConstraintComponent", nodeShape: true})
			require.Len(t, result.Origins, 2)
		}
	}
}

func TestNativeSHACLTargetAndValueHeadIdentity(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ":Alice :items (1 2) .")
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, `
:HeadShape sh:targetObjectsOf data:items .
:HeadShape sh:nodeKind sh:IRI .
:OwnerShape sh:targetNode data:Alice .
:OwnerShape sh:property :ItemsShape .
:ItemsShape sh:path data:items .
:ItemsShape sh:nodeKind sh:IRI .`)
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result,
		nativeExpectedRow{focus: "_:head", value: "_:head", source: "shapes:HeadShape", component: "NodeKindConstraintComponent", nodeShape: true},
		nativeExpectedRow{focus: "data:Alice", value: "_:head", path: "data:items", source: "shapes:ItemsShape", component: "NodeKindConstraintComponent"})
	require.Len(t, result.Origins, 1, "the same head must be shared between a selected focus and an ordinary property value")
}

func TestNativeSHACLPredicateTargetsOfficial(t *testing.T) {
	for _, name := range []string{"targetSubjectsOf-001", "targetSubjectsOf-002", "targetObjectsOf-001"} {
		t.Run(name, func(t *testing.T) {
			fixture := loadW3C(t, "core/targets/"+name+".ttl")
			dataInput, shapesInput, expected := w3cAction(t, fixture)
			base := "http://datashapes.org/sh/tests/core/targets/" + name + ".test"
			for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
				read := func(input w3cGraph) sst.NamedGraph {
					input = w3cWithoutHarness(input)
					stage, err := sst.RdfRead(bufio.NewReader(strings.NewReader("<"+base+"> a <http://www.w3.org/2002/07/owl#Ontology> .\n"+input.ttl)), sst.RdfFormatTurtle, sst.StrictHandler, mode)
					if stage != nil {
						t.Cleanup(stage.Close)
					}
					require.NoError(t, err)
					return stage.NamedGraph(sst.IRI(base))
				}
				result, err := ValidateSHACLNative(context.Background(), read(dataInput), read(shapesInput))
				require.NoError(t, err)
				t.Cleanup(result.Report.Stage().Close)
				require.Equal(t, expected.Conforms, result.Conforms)
				var output bytes.Buffer
				require.NoError(t, result.Report.RdfWrite(&output, sst.RdfFormatTurtle))
				actual, err := shacl.LoadTurtle(&output, "")
				require.NoError(t, err)
				checkReportGraph(t, expected, actual, shacl.IRI(result.Report.IRI().String()+"#report"), nil)
			}
		})
	}
}
