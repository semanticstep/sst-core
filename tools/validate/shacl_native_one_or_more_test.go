// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/stretchr/testify/require"
)

const nativeOneOrMoreShape = `
:Shape a sh:PropertyShape .
:Shape sh:targetNode data:Alice .
:Shape sh:path [ sh:oneOrMorePath data:knows ] .
`

func TestNativeSHACLOneOrMore(t *testing.T) {
	for _, sample := range []struct {
		name, data, path, target, constraints, component, value string
	}{
		{"no automatic identity", ``, `[ sh:oneOrMorePath data:knows ]`, "data:Alice", "sh:minCount 1", "MinCountConstraintComponent", ""},
		{"empty result permits zero", ``, `[ sh:oneOrMorePath data:knows ]`, "data:Alice", "sh:minCount 0 ; sh:maxCount 0", "", ""},
		{"one hop", `:Alice :knows :Bob .`, `[ sh:oneOrMorePath data:knows ]`, "data:Alice", "sh:minCount 1 ; sh:maxCount 1", "", ""},
		{"two hops", `:Alice :knows :Bob . :Bob :knows :Carol .`, `[ sh:oneOrMorePath data:knows ]`, "data:Alice", "sh:minCount 2 ; sh:maxCount 2", "", ""},
		{"self link reaches identity", `:Alice :knows :Alice .`, `[ sh:oneOrMorePath data:knows ]`, "data:Alice", "sh:minCount 1 ; sh:maxCount 1", "", ""},
		{"cycle reaches start", `:Alice :knows :Bob . :Bob :knows :Alice .`, `[ sh:oneOrMorePath data:knows ]`, "data:Alice", "sh:minCount 2 ; sh:maxCount 2", "", ""},
		{"diamond deduplicates endpoints", `:Alice :knows :Bob, :Carol . :Bob :knows :Dave . :Carol :knows :Dave .`, `[ sh:oneOrMorePath data:knows ]`, "data:Alice", "sh:minCount 3 ; sh:maxCount 3", "", ""},
		{"literal RDF identities stay distinct", `:Alice :knows "1", 1, "1.0"^^xsd:decimal .`, `[ sh:oneOrMorePath data:knows ]`, "data:Alice", "sh:minCount 3 ; sh:maxCount 3", "", ""},
		{"literal focus without incoming edge", ``, `[ sh:oneOrMorePath [ sh:inversePath data:name ] ]`, `"Alice"`, "sh:minCount 1", "MinCountConstraintComponent", ""},
		{"literal inverse focus", `:Alice :name "Alice" .`, `[ sh:oneOrMorePath [ sh:inversePath data:name ] ]`, `"Alice"`, "sh:nodeKind sh:IRI ; sh:minCount 1 ; sh:maxCount 1", "", ""},
		{"datatype excludes initial IRI", `:Alice :name "Alice" .`, `[ sh:oneOrMorePath data:name ]`, "data:Alice", "sh:datatype xsd:string ; sh:minCount 1", "", ""},
		{"value after multiple hops", `:Alice :knows :Bob . :Bob :knows 42 .`, `[ sh:oneOrMorePath data:knows ]`, "data:Alice", "sh:nodeKind sh:IRI", "NodeKindConstraintComponent", "42"},
		{"inverse closure", `:Alice :knows :Bob . :Bob :knows :Carol .`, `[ sh:inversePath [ sh:oneOrMorePath data:knows ] ]`, "data:Carol", "sh:minCount 2 ; sh:maxCount 2", "", ""},
		{"forward and reverse closures", `:Alice :knows :Bob . :Bob :knows :Carol .`, `[ sh:alternativePath ([ sh:oneOrMorePath data:knows ] [ sh:inversePath [ sh:oneOrMorePath data:knows ] ]) ]`, "data:Bob", "sh:minCount 2 ; sh:maxCount 2", "", ""},
		{"before sequence excludes local value", `:Alice :knows :Bob . :Bob :knows :Carol . :Alice :email "local" . :Bob :email "remote" . :Carol :email "remote" .`, `([ sh:oneOrMorePath data:knows ] data:email)`, "data:Alice", "sh:minCount 1 ; sh:maxCount 1", "", ""},
		{"overlapping seeds still count reached seed", `:Alice :knows :Bob, :Carol . :Bob :knows :Carol . :Carol :knows :Dave .`, `(data:knows [ sh:oneOrMorePath data:knows ])`, "data:Alice", "sh:minCount 2 ; sh:maxCount 2", "", ""},
		{"whole operand endpoints", `:Alice :knows :Bob . :Bob :mentor :Carol . :Carol :knows :Dave . :Dave :mentor :Eve .`, `[ sh:oneOrMorePath (data:knows data:mentor) ]`, "data:Alice", "sh:minCount 2 ; sh:maxCount 2", "", ""},
		{"inverse whole operand", `:Alice :knows :Bob . :Bob :mentor :Carol . :Carol :knows :Dave . :Dave :mentor :Eve .`, `[ sh:inversePath [ sh:oneOrMorePath (data:knows data:mentor) ] ]`, "data:Eve", "sh:minCount 2 ; sh:maxCount 2", "", ""},
		{"alternative operand", `:Alice :knows :Bob . :Bob :colleague :Carol .`, `[ sh:oneOrMorePath [ sh:alternativePath (data:knows data:colleague) ] ]`, "data:Alice", "sh:minCount 2 ; sh:maxCount 2", "", ""},
		{"alternative branches", `:Alice :knows :Bob . :Bob :knows :Carol .`, `[ sh:alternativePath ([ sh:oneOrMorePath data:knows ] data:knows) ]`, "data:Alice", "sh:minCount 2 ; sh:maxCount 2", "", ""},
		{"nullable optional operand", ``, `[ sh:oneOrMorePath [ sh:zeroOrOnePath data:knows ] ]`, "data:Alice", "sh:minCount 1 ; sh:maxCount 1", "", ""},
		{"nullable star operand", ``, `[ sh:oneOrMorePath [ sh:zeroOrMorePath data:knows ] ]`, "data:Alice", "sh:minCount 1 ; sh:maxCount 1", "", ""},
		{"nested positive closure", `:Alice :knows :Bob . :Bob :knows :Carol .`, `[ sh:oneOrMorePath [ sh:oneOrMorePath data:knows ] ]`, "data:Alice", "sh:minCount 2 ; sh:maxCount 2", "", ""},
		{"positive under star", `:Alice :knows :Bob . :Bob :knows :Carol .`, `[ sh:zeroOrMorePath [ sh:oneOrMorePath data:knows ] ]`, "data:Alice", "sh:minCount 3 ; sh:maxCount 3", "", ""},
		{"positive under optional", `:Alice :knows :Bob . :Bob :knows :Carol .`, `[ sh:zeroOrOnePath [ sh:oneOrMorePath data:knows ] ]`, "data:Alice", "sh:minCount 3 ; sh:maxCount 3", "", ""},
		{"class excludes initial untyped node", `:Alice :knows :Bob . :Bob a :Person .`, `[ sh:oneOrMorePath data:knows ]`, "data:Alice", "sh:class data:Person ; sh:minCount 1", "", ""},
		{"cycle checks reached start", `:Alice :knows :Bob . :Bob a :Person . :Bob :knows :Alice .`, `[ sh:oneOrMorePath data:knows ]`, "data:Alice", "sh:class data:Person", "ClassConstraintComponent", "data:Alice"},
	} {
		for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
			t.Run(fmt.Sprintf("%s/mode%d", sample.name, mode), func(t *testing.T) {
				data := readNativeTestGraph(t, mode, dataBase, sample.data)
				shapes := readNativeTestGraph(t, mode, shapeBase,
					":Shape sh:targetNode "+sample.target+" .\n:Shape sh:path "+sample.path+" .\n:Shape "+sample.constraints+" .")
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

func TestNativeSHACLOneOrMoreOfficial(t *testing.T) {
	assertNativeOfficialPath(t, "path-oneOrMore-001")
}

func TestNativeSHACLOneOrMoreSyntax(t *testing.T) {
	for _, sample := range []struct {
		path, extra string
		unsupported bool
	}{
		{`[ sh:oneOrMorePath "knows" ]`, "", false},
		{`[ sh:oneOrMorePath [] ]`, "", false},
		{`[ sh:oneOrMorePath (data:knows) ]`, "", false},
		{`[ sh:oneOrMorePath data:knows, data:email ]`, "", false},
		{`[ sh:oneOrMorePath data:knows ; sh:zeroOrMorePath data:knows ]`, "", false},
		{`[ sh:oneOrMorePath data:knows ; sh:inversePath data:knows ]`, "", false},
		{`[ sh:oneOrMorePath data:knows ; rdfs:label "path" ]`, "", false},
		{`_:path`, "_:path sh:oneOrMorePath _:path .", false},
		{`_:path`, "_:path sh:oneOrMorePath _:inverse .\n_:inverse sh:inversePath _:path .", false},
		{`[ sh:oneOrMorePath rdf:first ]`, "", true},
		{`[ sh:oneOrMorePath [ sh:inversePath rdf:rest ] ]`, "", true},
	} {
		t.Run(sample.path+sample.extra, func(t *testing.T) {
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ``)
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase,
				":Shape sh:deactivated true .\n:Shape sh:path "+sample.path+" .\n"+sample.extra)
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

func TestNativeSHACLOneOrMoreCollections(t *testing.T) {
	for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
		for _, literal := range []bool{false, true} {
			t.Run(fmt.Sprintf("mode%d/literal=%t", mode, literal), func(t *testing.T) {
				data := readNativeTestGraph(t, mode, dataBase, `:Alice :name "Alice" . :Bob :name "Bob" .`)
				var list sst.Term = data.CreateCollection(sst.IntegerOf(1))
				if literal {
					list = sst.NewLiteralCollection(sst.IntegerOf(1))
				}
				data.GetIRINodeByFragment("Alice").AddStatement(sst.IRI(dataBase+"#items"), list)
				data.GetIRINodeByFragment("Bob").AddStatement(sst.IRI(dataBase+"#items"), list)
				count := 2
				if literal {
					count = 1
				}
				shapes := readNativeTestGraph(t, mode, shapeBase, fmt.Sprintf(`
:Shape sh:targetObjectsOf data:items .
:Shape sh:path [ sh:oneOrMorePath [ sh:inversePath data:items ] ] .
:Shape sh:nodeKind sh:IRI ; sh:minCount %d ; sh:maxCount %d .`, count, count))
				result, err := ValidateSHACLNative(context.Background(), data, shapes)
				require.NoError(t, err)
				assertNativeReport(t, result) // The initial head is not itself a value.
				shapes = readNativeTestGraph(t, mode, shapeBase, `
:Shape sh:targetNode data:Alice .
:Shape sh:path [ sh:oneOrMorePath [ sh:alternativePath (data:items [ sh:inversePath data:items ]) ] ] .
:Shape sh:nodeKind sh:IRI .`)
				result, err = ValidateSHACLNative(context.Background(), data, shapes)
				require.NoError(t, err)
				assertNativeReport(t, result, nativeExpectedRow{
					focus: "data:Alice", source: "shapes:Shape",
					path:      "[ sh:oneOrMorePath [ sh:alternativePath (data:items [ sh:inversePath data:items ]) ] ]",
					component: "NodeKindConstraintComponent", value: "_:head",
				})
				origins := 0
				for _, source := range result.Origins {
					if source == list {
						origins++
					}
				}
				require.Equal(t, 1, origins)
			})
		}
	}
}

func TestNativeSHACLOneOrMoreTraversal(t *testing.T) {
	for _, sample := range []struct {
		name, data, path, constraints string
		queries, visits               int
		component                     string
	}{
		{"no edge", ``, `[ sh:oneOrMorePath data:knows ]`, "sh:minCount 1", 1, 0, "MinCountConstraintComponent"},
		{"first edge satisfies min", `:Alice :knows :Bob, :Carol .`, `[ sh:oneOrMorePath data:knows ]`, "sh:minCount 1", 1, 1, ""},
		{"first edge exceeds zero max", `:Alice :knows :Bob, :Carol .`, `[ sh:oneOrMorePath data:knows ]`, "sh:maxCount 0", 1, 1, "MaxCountConstraintComponent"},
		{"self link expands once", `:Alice :knows :Alice .`, `[ sh:oneOrMorePath data:knows ]`, "sh:minCount 1 ; sh:maxCount 1", 1, 1, ""},
		{"cycle expands each node once", `:Alice :knows :Bob . :Bob :knows :Alice .`, `[ sh:oneOrMorePath data:knows ]`, "sh:minCount 2 ; sh:maxCount 2", 2, 2, ""},
		{"nullable operand can satisfy min without a query", ``, `[ sh:oneOrMorePath [ sh:zeroOrOnePath data:knows ] ]`, "sh:minCount 1", 0, 0, ""},
		{"nested positive early stop", `:Alice :knows :Bob, :Carol .`, `[ sh:oneOrMorePath [ sh:oneOrMorePath data:knows ] ]`, "sh:maxCount 0", 1, 1, "MaxCountConstraintComponent"},
	} {
		t.Run(sample.name, func(t *testing.T) {
			data := readNativeTestGraph(t, sst.SubjectTriplexMode, dataBase, sample.data)
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase,
				":Shape sh:targetNode data:Alice .\n:Shape sh:path "+sample.path+" .\n:Shape "+sample.constraints+" .")
			counted := &nativeCountingGraph{NamedGraph: data}
			result, err := ValidateSHACLNative(context.Background(), counted, shapes)
			require.NoError(t, err)
			if sample.component == "" {
				assertNativeReport(t, result)
			} else {
				assertNativeReport(t, result, nativeExpectedRow{focus: "data:Alice", source: "shapes:Shape", path: sample.path, component: sample.component})
			}
			require.Equal(t, sample.queries, counted.queries)
			require.Equal(t, sample.visits, counted.visits)
		})
	}
	data := readNativeTestGraph(t, sst.SubjectTriplexMode, dataBase, `:Alice :knows :Bob . :Bob :knows :Carol . :Carol :knows :Alice .`)
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeOneOrMoreShape+":Shape sh:maxCount 100 .")
	failure := errors.New("later positive-closure query failed")
	wrapped := &nativeRepetitionStopGraph{NamedGraph: data, stopAt: 3, failure: failure}
	result, err := ValidateSHACLNative(context.Background(), wrapped, shapes)
	require.ErrorIs(t, err, failure)
	require.Nil(t, result)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wrapped = &nativeRepetitionStopGraph{NamedGraph: data, stopAt: 3, cancel: cancel}
	result, err = ValidateSHACLNative(ctx, wrapped, shapes)
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, result)
	inactive := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeOneOrMoreShape+":Shape sh:deactivated true .")
	counted := &nativeCountingGraph{NamedGraph: data}
	result, err = ValidateSHACLNative(context.Background(), counted, inactive)
	require.NoError(t, err)
	assertNativeReport(t, result)
	require.Zero(t, counted.queries)
}

func TestNativeSHACLOneOrMoreLongChain(t *testing.T) {
	data := readNativeTestGraph(t, sst.SubjectTriplexMode, dataBase, ``)
	const count = 2048
	previous := data.CreateIRINode("Alice")
	for i := 1; i < count; i++ {
		next := data.CreateIRINode(fmt.Sprintf("N%d", i))
		previous.AddStatement(sst.IRI(dataBase+"#knows"), next)
		previous = next
	}
	shapes := readNativeTestGraph(t, sst.SubjectTriplexMode, shapeBase,
		nativeOneOrMoreShape+fmt.Sprintf(":Shape sh:minCount %d ; sh:maxCount %d .", count-1, count-1))
	counted := &nativeCountingGraph{NamedGraph: data}
	result, err := ValidateSHACLNative(context.Background(), counted, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result)
	require.Equal(t, count, counted.queries)
	require.Equal(t, count-1, counted.visits)
}

func TestNativeSHACLOneOrMoreReadOnlyAndScope(t *testing.T) {
	data := readNativeTestGraph(t, sst.SubjectTriplexMode, dataBase, `:Alice :knows :Bob . :Bob :knows 42 .`)
	other := data.Stage().CreateNamedGraph(sst.IRI("urn:native:positive-closure-import"))
	external := other.CreateIRINode("Other")
	external.AddStatement(sst.IRI(dataBase+"#knows"), sst.String("outside"))
	data.GetIRINodeByFragment("Bob").AddStatement(sst.IRI(dataBase+"#knows"), external)
	require.NoError(t, data.AddImport(other))
	shapes := readNativeTestGraph(t, sst.SubjectObjectTriplexMode, shapeBase, `
:First sh:targetNode data:Alice . :First sh:path _:closure . :First sh:nodeKind sh:IRI .
:First sh:severity sh:Warning . :First sh:message "IRI required"@en .
:Second sh:targetNode data:Alice . :Second sh:path _:closure . :Second sh:minCount 4 .
_:closure sh:oneOrMorePath data:knows .`)
	snapshot := func(graph sst.NamedGraph) string {
		var out bytes.Buffer
		require.NoError(t, graph.SstWrite(&out))
		return out.String()
	}
	db, sb := snapshot(data), snapshot(shapes)
	dm, sm := data.IsModified(), shapes.IsModified()
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result,
		nativeExpectedRow{
			focus: "data:Alice", source: "shapes:First", path: "_:path", pathTriples: "_:path sh:oneOrMorePath data:knows .",
			component: "NodeKindConstraintComponent", value: "42", severity: "sh:Warning", messages: []string{`"IRI required"@en`},
		},
		nativeExpectedRow{focus: "data:Alice", source: "shapes:Second", path: "_:path"})
	require.Len(t, result.Origins, 1)
	require.Equal(t, db, snapshot(data))
	require.Equal(t, sb, snapshot(shapes))
	require.Equal(t, dm, data.IsModified())
	require.Equal(t, sm, shapes.IsModified())
	data.Stage().Close()
	shapes.Stage().Close()
	var output bytes.Buffer
	require.NoError(t, result.Report.RdfWrite(&output, sst.RdfFormatTurtle))
}

func TestNativeSHACLOneOrMoreExample(t *testing.T) {
	for _, sample := range []struct {
		name, data string
		conforms   bool
	}{
		{"no link", ``, false},
		{"one hop", `:Alice :knows :Bob .`, false},
		{"two hops", `:Alice :knows :Bob . :Bob :knows :Carol .`, true},
		{"cycle", `:Alice :knows :Bob . :Bob :knows :Alice .`, true},
		{"self link", `:Alice :knows :Alice .`, false},
	} {
		t.Run(sample.name, func(t *testing.T) {
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, sample.data)
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeOneOrMoreShape+":Shape sh:minCount 2 .")
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			if sample.conforms {
				assertNativeReport(t, result)
			} else {
				assertNativeReport(t, result, nativeExpectedRow{focus: "data:Alice", source: "shapes:Shape", path: "[ sh:oneOrMorePath data:knows ]"})
			}
		})
	}
}

func TestNativeSHACLOneOrMoreBlankNodes(t *testing.T) {
	for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
		t.Run(fmt.Sprint(mode), func(t *testing.T) {
			data := readNativeTestGraph(t, mode, dataBase, `_:a :knows _:b . _:b :knows :Carol .`)
			shapes := readNativeTestGraph(t, mode, shapeBase, `
:Shape sh:targetSubjectsOf data:knows .
:Shape sh:path [ sh:oneOrMorePath data:knows ] .
:Shape sh:nodeKind sh:IRI .`)
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			assertNativeReport(t, result, nativeExpectedRow{
				focus: "_:a", source: "shapes:Shape",
				path: "[ sh:oneOrMorePath data:knows ]", component: "NodeKindConstraintComponent", value: "_:b",
			})
			require.Len(t, result.Origins, 3, "retain both Blank Nodes separately from the path")
		})
	}
}

func TestNativeSHACLOneOrMoreClosed(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, `:Alice :knows :Alice .`)
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, `
:PersonShape sh:targetNode data:Alice . :PersonShape sh:closed true .
:PersonShape sh:property :Shape . :Shape sh:path [ sh:oneOrMorePath data:knows ] .`)
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result, nativeExpectedRow{focus: "data:Alice", source: "shapes:PersonShape", path: "data:knows", component: "ClosedConstraintComponent", value: "data:Alice"})
}
