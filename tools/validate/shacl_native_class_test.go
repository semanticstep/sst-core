// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/stretchr/testify/require"
	"github.com/tggo/goRDFlib/shacl"
)

func TestNativeSHACLClass(t *testing.T) {
	for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
		for _, sample := range []struct {
			name, data, value string
			conforms          bool
		}{
			{"direct type", ":Alice :name :Bob .\n:Bob a :Person .", "data:Bob", true},
			{"multiple types", ":Alice :name :Bob .\n:Bob a :Other .\n:Bob a :Person .", "data:Bob", true},
			{"multi-level subclass", ":Alice :name :Bob .\n:Bob a :Engineer .\n:Engineer rdfs:subClassOf :Employee .\n:Employee rdfs:subClassOf :Person .", "data:Bob", true},
			{"blank class in chain", ":Alice :name :Bob .\n:Bob a _:type .\n_:type rdfs:subClassOf :Person .", "data:Bob", true},
			{"cycle with match", ":Alice :name :Bob .\n:Bob a :Employee .\n:Employee rdfs:subClassOf :Person .\n:Person rdfs:subClassOf :Employee .", "data:Bob", true},
			{"cycle without match", ":Alice :name :Bob .\n:Bob a :Employee .\n:Employee rdfs:subClassOf :Other .\n:Other rdfs:subClassOf :Employee .", "data:Bob", false},
			{"reverse direction does not match", ":Alice :name :Bob .\n:Bob a :Parent .\n:Person rdfs:subClassOf :Parent .", "data:Bob", false},
			{"untyped", ":Alice :name :Bob .", "data:Bob", false},
			{"subclass is not instance", ":Alice :name :Bob .\n:Bob rdfs:subClassOf :Person .", "data:Bob", false},
			{"typed blank", ":Alice :name _:b .\n_:b a :Person .", "_:value", true},
			{"untyped blank", ":Alice :name _:b .\n_:b :hint \"value\" .", "_:value", false},
			{"string", ":Alice :name \"Bob\" .", `"Bob"`, false},
			{"language string", ":Alice :name \"Bob\"@en .", `"Bob"@en`, false},
			{"integer", ":Alice :name 1 .", "1", false},
			{"TermCollection head", ":Alice :name (:Bob :Other) .\n:Bob a :Person .\n:Other a :Person .", "_:list", false},
			{"LiteralCollection head", ":Alice :name (1 2) .", "_:list", false},
			{"rdf nil", ":Alice :name () .", "rdf:nil", false},
			{"absent value", "", "", true},
		} {
			t.Run(fmt.Sprintf("mode%d/%s", mode, sample.name), func(t *testing.T) {
				data := readNativeTestGraph(t, mode, dataBase, sample.data)
				shapes := readNativeTestGraph(t, mode, shapeBase, nativeCardinalityShapes+":NameShape sh:class data:Person .")
				result, err := ValidateSHACLNative(context.Background(), data, shapes)
				require.NoError(t, err)
				var rows []nativeExpectedRow
				if !sample.conforms {
					rows = append(rows, nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", value: sample.value, component: "ClassConstraintComponent"})
				}
				assertNativeReport(t, result, rows...)
			})
		}
	}
}

// A complete runnable example of native SHACL class validation.
func TestNativeSHACLClassExample(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, `
:Employee rdfs:subClassOf :Person .
:Alice a :Person .
:Alice :knows :Bob .
:Bob a :Employee .
:Bob :knows :Carol .
:Carol a :Place .`)
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, `
:PersonShape a sh:NodeShape .
:PersonShape sh:targetClass data:Person .
:PersonShape sh:property :KnowsShape .
:KnowsShape a sh:PropertyShape .
:KnowsShape sh:path data:knows .
:KnowsShape sh:class data:Person .`)
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result, nativeExpectedRow{focus: "data:Bob", source: "shapes:KnowsShape", path: "data:knows", value: "data:Carol", component: "ClassConstraintComponent"})
	t.Log("Conforms=false; results=1; Alice and Bob are targets; only Bob's value Carol violates sh:class")
}

func TestNativeSHACLClassConjunction(t *testing.T) {
	for _, sample := range []struct {
		body       string
		violations int
	}{
		{"", 2},
		{":Bob a :Person .", 1},
		{":Bob a :Person .\n:Bob a :Employee .", 0},
	} {
		data := readNativeTestGraph(t, sst.SubjectTriplexMode, dataBase, ":Alice :name :Bob .\n"+sample.body)
		shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+`
:NameShape sh:class data:Person .
:NameShape sh:class data:Employee .`)
		result, err := ValidateSHACLNative(context.Background(), data, shapes)
		require.NoError(t, err)
		var rows []nativeExpectedRow
		for range sample.violations {
			rows = append(rows, nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", value: "data:Bob", component: "ClassConstraintComponent"})
		}
		assertNativeReport(t, result, rows...)
	}
}

func TestNativeSHACLClassTargets(t *testing.T) {
	const targets = `
:PersonShape a sh:NodeShape .
:PersonShape sh:targetClass data:Person .
:PersonShape sh:property :NameShape .
:NameShape sh:path data:name .
:NameShape sh:minCount 1 .`
	for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
		for _, sample := range []struct {
			name, data, shapes string
			focuses            []string
		}{
			{"direct", ":Alice a :Person .\n:Bob a :Other .", targets, []string{"data:Alice"}},
			{"no type", ":Alice :hint \"not a target\" .", targets, nil},
			{"no data", "", targets, nil},
			{"subclass is not instance", ":Alice rdfs:subClassOf :Person .", targets, nil},
			{"multi-level", ":Alice a :Engineer .\n:Engineer rdfs:subClassOf :Employee .\n:Employee rdfs:subClassOf :Person .", targets, []string{"data:Alice"}},
			{"blank focus", "_:b a :Person .", targets, []string{"_:focus"}},
			{"blank class in chain", ":Alice a _:type .\n_:type rdfs:subClassOf :Person .", targets, []string{"data:Alice"}},
			{"diamond and overlapping targets", ":Alice a :Engineer .\n:Alice a :Person .\n:Engineer rdfs:subClassOf :Left .\n:Engineer rdfs:subClassOf :Right .\n:Left rdfs:subClassOf :Person .\n:Right rdfs:subClassOf :Person .", targets + "\n:PersonShape sh:targetClass data:Engineer .\n:PersonShape sh:targetNode data:Alice .", []string{"data:Alice"}},
			{"cycle", ":Alice a :Employee .\n:Employee rdfs:subClassOf :Person .\n:Person rdfs:subClassOf :Employee .", targets, []string{"data:Alice"}},
			{"multiple target classes form union", ":Alice a :Person .\n:Bob a :Other .", targets + "\n:PersonShape sh:targetClass data:Other .", []string{"data:Alice", "data:Bob"}},
			{"Shapes hierarchy is not data hierarchy", ":Alice a <" + shapeBase + "#Employee> .", targets + "\n:Employee rdfs:subClassOf data:Person .", nil},
			{"implicit target", ":Alice a <" + shapeBase + "#PersonShape> .", strings.ReplaceAll(targets, ":PersonShape sh:targetClass data:Person .", ":PersonShape a rdfs:Class ."), []string{"data:Alice"}},
			{"inherited Shape and class types", ":Alice a <" + shapeBase + "#PersonShape> .", strings.ReplaceAll(targets, ":PersonShape a sh:NodeShape .\n:PersonShape sh:targetClass data:Person .", ":PersonShape a :CustomShape .\n:PersonShape a :CustomClass .\n:CustomShape rdfs:subClassOf sh:NodeShape .\n:CustomClass rdfs:subClassOf rdfs:Class ."), []string{"data:Alice"}},
			{"class without Shape type has no implicit target", ":Alice a <" + shapeBase + "#PersonShape> .", strings.ReplaceAll(targets, ":PersonShape a sh:NodeShape .\n:PersonShape sh:targetClass data:Person .", ":PersonShape a rdfs:Class ."), nil},
			{"standalone implicit PropertyShape", ":Alice a <" + shapeBase + "#PersonShape> .", ":PersonShape a sh:PropertyShape .\n:PersonShape a rdfs:Class .\n:PersonShape sh:path data:name .\n:PersonShape sh:minCount 1 .", []string{"data:Alice"}},
		} {
			t.Run(fmt.Sprintf("mode%d/%s", mode, sample.name), func(t *testing.T) {
				data := readNativeTestGraph(t, mode, dataBase, sample.data)
				shapes := readNativeTestGraph(t, mode, shapeBase, sample.shapes)
				result, err := ValidateSHACLNative(context.Background(), data, shapes)
				require.NoError(t, err)
				var rows []nativeExpectedRow
				source := "shapes:NameShape"
				if sample.name == "standalone implicit PropertyShape" {
					source = "shapes:PersonShape"
				}
				for _, focus := range sample.focuses {
					rows = append(rows, nativeExpectedRow{focus: focus, source: source})
				}
				assertNativeReport(t, result, rows...)
			})
		}
	}
}

func TestNativeSHACLClassShapeErrors(t *testing.T) {
	for _, parameter := range []string{"class", "targetClass"} {
		for _, value := range []string{`"Person"`, "_:class", "(data:Person)"} {
			t.Run(parameter+"/"+value, func(t *testing.T) {
				data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, "")
				shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+"\n:NameShape sh:deactivated true .\n:NameShape sh:"+parameter+" "+value+" .")
				result, err := ValidateSHACLNative(context.Background(), data, shapes)
				require.ErrorIs(t, err, ErrInvalidSHACLShape)
				require.Nil(t, result)
			})
		}
	}
	for _, body := range []string{
		"_:shape a sh:NodeShape .\n_:shape a rdfs:Class .",
		":Shape a :CustomNodeShape .\n:CustomNodeShape rdfs:subClassOf sh:NodeShape .\n:Shape sh:path data:name .",
		":Shape a :CustomPropertyShape .\n:CustomPropertyShape rdfs:subClassOf sh:PropertyShape .",
	} {
		data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, "")
		shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, body)
		result, err := ValidateSHACLNative(context.Background(), data, shapes)
		require.ErrorIs(t, err, ErrInvalidSHACLShape)
		require.Nil(t, result)
	}
}

func TestNativeSHACLClassGraphScope(t *testing.T) {
	for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
		t.Run(fmt.Sprintf("mode%d", mode), func(t *testing.T) {
			data := readNativeTestGraph(t, mode, dataBase, ":Alice :name :Bob .\n:Bob a <urn:example:other#Employee> .")
			// Even loaded, explicitly imported NamedGraphs must stay outside the data scope.
			other := data.Stage().CreateNamedGraph(sst.IRI("urn:example:other"))
			other.CreateIRINode("Employee").AddStatement(sst.IRI(nativeSubclassOf), sst.IRI(dataBase+"#Person"))
			other.CreateIRINode("OtherPerson", sst.IRI(dataBase+"#Person"))
			require.NoError(t, data.AddImport(other))
			shapes := readNativeTestGraph(t, mode, shapeBase, nativeCardinalityShapes+`
:NameShape sh:class data:Person .
:PersonShape sh:targetClass data:Person .`)
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			assertNativeReport(t, result, nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", value: "data:Bob", component: "ClassConstraintComponent"})
		})
	}
}

func TestNativeSHACLClassNodeShapeAndControls(t *testing.T) {
	data := readNativeTestGraph(t, sst.SubjectTriplexMode, dataBase, ":Bob a :Person .")
	shapes := readNativeTestGraph(t, sst.SubjectObjectTriplexMode, shapeBase, `
:Shape a sh:NodeShape .
:Shape sh:targetNode data:Bob .
:Shape sh:targetNode "Bob" .
:Shape sh:class data:Person .
:Shape sh:severity sh:Warning .
:Shape sh:message "Expected a Person" .`)
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result, nativeExpectedRow{focus: `"Bob"`, value: `"Bob"`, source: "shapes:Shape", component: "ClassConstraintComponent", nodeShape: true, severity: "sh:Warning", messages: []string{`"Expected a Person"`}})
}

func TestNativeSHACLClassReportIdentity(t *testing.T) {
	data := readNativeTestGraph(t, sst.SubjectTriplexMode, dataBase, `
:Alice :name _:shared .
:Bob :name _:shared .
_:shared :hint "not a Person" .`)
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, strings.ReplaceAll(nativeCardinalityShapes, ":NameShape", "_:property")+`
:PersonShape sh:targetNode data:Bob .
_:property sh:class data:Person .`)
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result,
		nativeExpectedRow{focus: "data:Alice", source: "_:source", value: "_:shared", component: "ClassConstraintComponent"},
		nativeExpectedRow{focus: "data:Bob", source: "_:source", value: "_:shared", component: "ClassConstraintComponent"})
	require.Len(t, result.Origins, 2, "the shared data Blank Node and anonymous Shape each have one report identity")
}

type nativeClassCountingGraph struct {
	sst.NamedGraph
	propertyQueries, propertyVisits int
}

func (g *nativeClassCountingGraph) ForEachTriple(ctx context.Context, s, p sst.Node, o sst.Term, visit func(sst.Node, sst.Node, sst.Term) (bool, error)) error {
	property := s != nil && p != nil && s.IRI().String() == dataBase+"#Alice" && p.IRI().String() == dataBase+"#name"
	if property {
		g.propertyQueries++
	}
	return g.NamedGraph.ForEachTriple(ctx, s, p, o, func(s, p sst.Node, o sst.Term) (bool, error) {
		if property {
			g.propertyVisits++
		}
		return visit(s, p, o)
	})
}

func TestNativeSHACLClassAndCounts(t *testing.T) {
	for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
		t.Run(fmt.Sprintf("mode%d", mode), func(t *testing.T) {
			data := readNativeTestGraph(t, mode, dataBase, ":Alice :name :Bob .\n:Alice :name :Carol .\n:Alice :name \"bad\" .\n:Bob a :Person .")
			shapes := readNativeTestGraph(t, mode, shapeBase, nativeCardinalityShapes+`
:NameShape sh:class data:Person .
:NameShape sh:nodeKind sh:IRI .
:NameShape sh:minCount 4 .
:NameShape sh:maxCount 1 .`)
			wrapped := &nativeClassCountingGraph{NamedGraph: data}
			result, err := ValidateSHACLNative(context.Background(), wrapped, shapes)
			require.NoError(t, err)
			assertNativeReport(t, result,
				nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", component: "ClassConstraintComponent", value: "data:Carol"},
				nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", component: "ClassConstraintComponent", value: `"bad"`},
				nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", component: "NodeKindConstraintComponent", value: `"bad"`},
				nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", component: "MinCountConstraintComponent"},
				nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", component: "MaxCountConstraintComponent"})
			require.Equal(t, 1, wrapped.propertyQueries)
			require.Equal(t, 3, wrapped.propertyVisits, "class checking must inspect all values after counts are decided")
		})
	}
}

func TestNativeSHACLClassCancellation(t *testing.T) {
	for _, body := range []string{
		nativeCardinalityShapes + ":NameShape sh:class data:Person .",
		":Shape sh:targetClass data:Person .\n:Shape sh:class data:Person .",
	} {
		data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ":Alice :name :Bob .\n:Bob a :Person .")
		shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, body)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		result, err := ValidateSHACLNative(ctx, &nativeCancelGraph{NamedGraph: data, cancel: cancel}, shapes)
		require.ErrorIs(t, err, context.Canceled)
		require.Nil(t, result)
	}
}

// These fixtures keep the original semantic IRIs and golden reports. Only the
// test harness is removed and the SST-required Ontology declarations are added.
func TestNativeSHACLClassOfficial(t *testing.T) {
	for _, name := range []string{"node/class-001", "node/class-002", "node/class-003", "property/class-001", "targets/targetClass-001"} {
		t.Run(name, func(t *testing.T) {
			fixture := loadW3C(t, "core/"+name+".ttl")
			dataInput, shapesInput, expected := w3cAction(t, fixture)
			semanticName := name
			if name == "node/class-003" {
				semanticName = "node/class-001" // The official fixture deliberately reuses these IRIs.
			}
			base := "http://datashapes.org/sh/tests/core/" + semanticName + ".test"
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
