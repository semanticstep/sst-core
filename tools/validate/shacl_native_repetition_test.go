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

const nativeZeroOrMoreShape = `
:Shape a sh:PropertyShape .
:Shape sh:targetNode data:Alice .
:Shape sh:path [ sh:zeroOrMorePath data:knows ] .
`

func TestNativeSHACLZeroOrMore(t *testing.T) {
	for _, sample := range []struct {
		name, data, path, target, constraints, component, value string
	}{
		{"absent target still has identity", ``, `[ sh:zeroOrMorePath data:knows ]`, "data:Alice", "sh:minCount 1 ; sh:maxCount 1", "", ""},
		{"identity is only one value", ``, `[ sh:zeroOrMorePath data:knows ]`, "data:Alice", "sh:minCount 2", "MinCountConstraintComponent", ""},
		{"two hops", `:Alice :knows :Bob . :Bob :knows :Carol .`, `[ sh:zeroOrMorePath data:knows ]`, "data:Alice", "sh:minCount 3 ; sh:maxCount 3", "", ""},
		{"self link", `:Alice :knows :Alice .`, `[ sh:zeroOrMorePath data:knows ]`, "data:Alice", "sh:minCount 1 ; sh:maxCount 1", "", ""},
		{"cycle and branch", `:Alice :knows :Bob . :Bob :knows :Alice, :Carol . :Carol :knows :Bob .`, `[ sh:zeroOrMorePath data:knows ]`, "data:Alice", "sh:minCount 3 ; sh:maxCount 3", "", ""},
		{"diamond", `:Alice :knows :Bob, :Carol . :Bob :knows :Dave . :Carol :knows :Dave .`, `[ sh:zeroOrMorePath data:knows ]`, "data:Alice", "sh:minCount 4 ; sh:maxCount 4", "", ""},
		{"distinct literal identities", `:Alice :knows "1", 1, "1.0"^^xsd:decimal .`, `[ sh:zeroOrMorePath data:knows ]`, "data:Alice", "sh:minCount 4 ; sh:maxCount 4", "", ""},
		{"literal identity", ``, `[ sh:zeroOrMorePath data:knows ]`, `"Alice"`, "sh:minCount 1 ; sh:datatype xsd:string", "", ""},
		{"literal reached through multiple hops", `:Alice :knows :Bob . :Bob :knows 42 .`, `[ sh:zeroOrMorePath data:knows ]`, "data:Alice", "sh:nodeKind sh:IRI", "NodeKindConstraintComponent", "42"},
		{"literal inverse focus", `:Alice :name "Alice" .`, `[ sh:zeroOrMorePath [ sh:inversePath data:name ] ]`, `"Alice"`, "sh:minCount 2 ; sh:maxCount 2", "", ""},
		{"inverse closure", `:Alice :knows :Bob . :Bob :knows :Carol .`, `[ sh:inversePath [ sh:zeroOrMorePath data:knows ] ]`, "data:Carol", "sh:minCount 3 ; sh:maxCount 3", "", ""},
		{"closure of inverse", `:Alice :knows :Bob . :Bob :knows :Carol .`, `[ sh:zeroOrMorePath [ sh:inversePath data:knows ] ]`, "data:Carol", "sh:minCount 3 ; sh:maxCount 3", "", ""},
		{"forward and reverse closures stay independent", `:Alice :knows :Bob . :Bob :knows :Carol .`, `[ sh:alternativePath ([ sh:zeroOrMorePath data:knows ] [ sh:inversePath [ sh:zeroOrMorePath data:knows ] ]) ]`, "data:Bob", "sh:minCount 3 ; sh:maxCount 3", "", ""},
		{"before sequence", `:Alice :knows :Bob . :Bob :knows :Carol . :Alice :email "local" . :Bob :email "remote" . :Carol :email "remote" .`, `([ sh:zeroOrMorePath data:knows ] data:email)`, "data:Alice", "sh:minCount 2 ; sh:maxCount 2", "", ""},
		{"after sequence", `:Alice :knows :Bob, :Carol . :Bob :knows :Carol . :Carol :knows :Dave .`, `(data:knows [ sh:zeroOrMorePath data:knows ])`, "data:Alice", "sh:minCount 3 ; sh:maxCount 3", "", ""},
		{"whole sequence endpoints", `:Alice :knows :Bob . :Bob :mentor :Carol . :Carol :knows :Dave . :Dave :mentor :Eve .`, `[ sh:zeroOrMorePath (data:knows data:mentor) ]`, "data:Alice", "sh:minCount 3 ; sh:maxCount 3", "", ""},
		{"inverse whole sequence", `:Alice :knows :Bob . :Bob :mentor :Carol . :Carol :knows :Dave . :Dave :mentor :Eve .`, `[ sh:inversePath [ sh:zeroOrMorePath (data:knows data:mentor) ] ]`, "data:Eve", "sh:minCount 3 ; sh:maxCount 3", "", ""},
		{"alternative operand", `:Alice :knows :Bob . :Bob :colleague :Carol . :Carol :knows :Alice .`, `[ sh:zeroOrMorePath [ sh:alternativePath (data:knows data:colleague) ] ]`, "data:Alice", "sh:minCount 3 ; sh:maxCount 3", "", ""},
		{"alternative branch", `:Alice :knows :Bob . :Bob :knows :Carol .`, `[ sh:alternativePath ([ sh:zeroOrMorePath data:knows ] data:knows) ]`, "data:Alice", "sh:minCount 3 ; sh:maxCount 3", "", ""},
		{"optional operand", `:Alice :knows :Bob . :Bob :knows :Carol .`, `[ sh:zeroOrMorePath [ sh:zeroOrOnePath data:knows ] ]`, "data:Alice", "sh:minCount 3 ; sh:maxCount 3", "", ""},
		{"optional around closure", `:Alice :knows :Bob . :Bob :knows :Carol .`, `[ sh:zeroOrOnePath [ sh:zeroOrMorePath data:knows ] ]`, "data:Alice", "sh:minCount 3 ; sh:maxCount 3", "", ""},
		{"nested closure", `:Alice :knows :Bob . :Bob :knows :Carol . :Carol :knows :Alice .`, `[ sh:zeroOrMorePath [ sh:zeroOrMorePath data:knows ] ]`, "data:Alice", "sh:minCount 3 ; sh:maxCount 3", "", ""},
		{"class checked on remote values", `:Alice a :Person . :Bob a :Person . :Alice :knows :Bob . :Bob :knows :Carol .`, `[ sh:zeroOrMorePath data:knows ]`, "data:Alice", "sh:class data:Person", "ClassConstraintComponent", "data:Carol"},
	} {
		for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
			t.Run(fmt.Sprintf("%s/mode%d", sample.name, mode), func(t *testing.T) {
				data := readNativeTestGraph(t, mode, dataBase, sample.data)
				shapes := readNativeTestGraph(t, mode, shapeBase, ":Shape sh:targetNode "+sample.target+" .\n:Shape sh:path "+sample.path+" .\n:Shape "+sample.constraints+" .")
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

func TestNativeSHACLZeroOrMoreOfficial(t *testing.T) {
	assertNativeOfficialPath(t, "path-zeroOrMore-001")
}

func TestNativeSHACLZeroOrMoreSyntax(t *testing.T) {
	for _, sample := range []struct {
		path, extra string
		unsupported bool
	}{
		{`[ sh:zeroOrMorePath "knows" ]`, "", false},
		{`[ sh:zeroOrMorePath [] ]`, "", false},
		{`[ sh:zeroOrMorePath (data:knows) ]`, "", false},
		{`[ sh:zeroOrMorePath data:knows, data:email ]`, "", false},
		{`[ sh:zeroOrMorePath data:knows ; sh:zeroOrOnePath data:email ]`, "", false},
		{`[ sh:zeroOrMorePath data:knows ; sh:inversePath data:email ]`, "", false},
		{`[ sh:zeroOrMorePath data:knows ; rdfs:label "path" ]`, "", false},
		{`_:path`, "_:path sh:zeroOrMorePath _:path .", false},
		{`_:path`, "_:path sh:zeroOrMorePath _:inverse .\n_:inverse sh:inversePath _:path .", false},
		{`[ sh:zeroOrMorePath rdf:first ]`, "", true},
		{`[ sh:zeroOrMorePath [ sh:inversePath rdf:rest ] ]`, "", true},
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

func TestNativeSHACLZeroOrMoreCollections(t *testing.T) {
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
				body := `
:Shape sh:targetNode data:Alice .
:Shape sh:path [ sh:zeroOrMorePath [ sh:alternativePath (data:items [ sh:inversePath data:items ]) ] ] .
`
				count := 3 // Shared head connects Alice and Bob.
				if literal {
					count = 2 // Alice's head is distinct from Bob's occurrence.
				}
				shapes := readNativeTestGraph(t, mode, shapeBase, body+fmt.Sprintf(":Shape sh:minCount %d ; sh:maxCount %d .", count, count))
				result, err := ValidateSHACLNative(context.Background(), data, shapes)
				require.NoError(t, err)
				assertNativeReport(t, result)
				shapes = readNativeTestGraph(t, mode, shapeBase, body+":Shape sh:nodeKind sh:IRI .")
				result, err = ValidateSHACLNative(context.Background(), data, shapes)
				require.NoError(t, err)
				assertNativeReport(t, result, nativeExpectedRow{
					focus: "data:Alice", source: "shapes:Shape",
					path:      "[ sh:zeroOrMorePath [ sh:alternativePath (data:items [ sh:inversePath data:items ]) ] ]",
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

// Stop after several graph reads, once a partial traversal has already run.
type nativeRepetitionStopGraph struct {
	sst.NamedGraph
	queries int
	stopAt  int
	failure error
	cancel  context.CancelFunc
}

func (g *nativeRepetitionStopGraph) ForEachTriple(ctx context.Context, s, p sst.Node, o sst.Term, visit func(sst.Node, sst.Node, sst.Term) (bool, error)) error {
	g.queries++
	if g.queries == g.stopAt {
		if g.cancel != nil {
			g.cancel()
		} else {
			return g.failure
		}
	}
	return g.NamedGraph.ForEachTriple(ctx, s, p, o, visit)
}

func TestNativeSHACLZeroOrMoreTraversal(t *testing.T) {
	data := readNativeTestGraph(t, sst.SubjectTriplexMode, dataBase, `
:Alice :knows :Bob, :Carol, :Dave . :Bob :knows :Alice, :Dave . :Carol :knows :Dave . :Dave :knows :Alice .`)
	for _, sample := range []struct {
		constraints     string
		queries, visits int
		component       string
	}{
		{"sh:minCount 1", 0, 0, ""},
		{"sh:minCount 2", 1, 1, ""},
		{"sh:maxCount 1", 1, 1, "MaxCountConstraintComponent"},
		{"sh:minCount 4 ; sh:maxCount 4", 4, 7, ""},
	} {
		t.Run(sample.constraints, func(t *testing.T) {
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeZeroOrMoreShape+":Shape "+sample.constraints+" .")
			counted := &nativeCountingGraph{NamedGraph: data}
			result, err := ValidateSHACLNative(context.Background(), counted, shapes)
			require.NoError(t, err)
			if sample.component == "" {
				assertNativeReport(t, result)
			} else {
				assertNativeReport(t, result, nativeExpectedRow{focus: "data:Alice", source: "shapes:Shape", path: "[ sh:zeroOrMorePath data:knows ]", component: sample.component})
			}
			require.Equal(t, sample.queries, counted.queries, "expand each reached IRI once, and stop early when counts are decided")
			require.Equal(t, sample.visits, counted.visits)
		})
	}
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeZeroOrMoreShape+":Shape sh:maxCount 100 .")
	failure := errors.New("later closure query failed")
	wrapped := &nativeRepetitionStopGraph{NamedGraph: data, stopAt: 3, failure: failure}
	result, err := ValidateSHACLNative(context.Background(), wrapped, shapes)
	require.ErrorIs(t, err, failure)
	require.Nil(t, result)
	require.Equal(t, 3, wrapped.queries)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wrapped = &nativeRepetitionStopGraph{NamedGraph: data, stopAt: 3, cancel: cancel}
	result, err = ValidateSHACLNative(ctx, wrapped, shapes)
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, result)
	require.Equal(t, 3, wrapped.queries)
	inactive := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeZeroOrMoreShape+":Shape sh:deactivated true .")
	counted := &nativeCountingGraph{NamedGraph: data}
	result, err = ValidateSHACLNative(context.Background(), counted, inactive)
	require.NoError(t, err)
	assertNativeReport(t, result)
	require.Zero(t, counted.queries)
}

func TestNativeSHACLZeroOrMoreLongChain(t *testing.T) {
	data := readNativeTestGraph(t, sst.SubjectTriplexMode, dataBase, ``)
	const count = 2048
	previous := data.CreateIRINode("Alice")
	for i := 1; i < count; i++ {
		next := data.CreateIRINode(fmt.Sprintf("N%d", i))
		previous.AddStatement(sst.IRI(dataBase+"#knows"), next)
		previous = next
	}
	shapes := readNativeTestGraph(t, sst.SubjectTriplexMode, shapeBase,
		nativeZeroOrMoreShape+fmt.Sprintf(":Shape sh:minCount %d ; sh:maxCount %d .", count, count))
	counted := &nativeCountingGraph{NamedGraph: data}
	result, err := ValidateSHACLNative(context.Background(), counted, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result)
	require.Equal(t, count, counted.queries)
	require.Equal(t, count-1, counted.visits)
}

func TestNativeSHACLZeroOrMoreComposedEarlyStop(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, `:Alice :knows :Bob, :Carol . :Bob :knows :Dave .`)
	for _, path := range []string{
		`[ sh:zeroOrMorePath [ sh:zeroOrOnePath data:knows ] ]`,
		`[ sh:zeroOrOnePath [ sh:zeroOrMorePath data:knows ] ]`,
		`[ sh:zeroOrMorePath [ sh:alternativePath (data:knows data:colleague) ] ]`,
		`[ sh:alternativePath ([ sh:zeroOrMorePath data:knows ] data:colleague) ]`,
		`[ sh:zeroOrMorePath [ sh:zeroOrMorePath data:knows ] ]`,
	} {
		t.Run(path, func(t *testing.T) {
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase,
				":Shape sh:targetNode data:Alice .\n:Shape sh:path "+path+" .\n:Shape sh:maxCount 1 .")
			counted := &nativeCountingGraph{NamedGraph: data}
			result, err := ValidateSHACLNative(context.Background(), counted, shapes)
			require.NoError(t, err)
			assertNativeReport(t, result, nativeExpectedRow{focus: "data:Alice", source: "shapes:Shape", path: path, component: "MaxCountConstraintComponent"})
			require.Equal(t, 1, counted.queries)
			require.Equal(t, 1, counted.visits, "stop through every nested result sink at the first extra value")
		})
	}
}

func TestNativeSHACLZeroOrMoreBlankNodes(t *testing.T) {
	for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
		t.Run(fmt.Sprint(mode), func(t *testing.T) {
			data := readNativeTestGraph(t, mode, dataBase, `_:a :knows _:b . _:b :knows _:a, :Carol .`)
			shapes := readNativeTestGraph(t, mode, shapeBase, `
:Shape sh:targetSubjectsOf data:knows .
:Shape sh:path [ sh:zeroOrMorePath data:knows ] .
:Shape sh:nodeKind sh:IRI .`)
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			row := func(focus, value string) nativeExpectedRow {
				return nativeExpectedRow{focus: focus, source: "shapes:Shape", path: "_:path", component: "NodeKindConstraintComponent", value: value}
			}
			first := row("_:a", "_:a")
			first.pathTriples = "_:path sh:zeroOrMorePath data:knows ."
			assertNativeReport(t, result, first, row("_:a", "_:b"), row("_:b", "_:a"), row("_:b", "_:b"))
			require.Len(t, result.Origins, 3, "retain two distinct Blank Nodes and the shared path")
		})
	}
}

func TestNativeSHACLZeroOrMoreReadOnlyAndScope(t *testing.T) {
	data := readNativeTestGraph(t, sst.SubjectTriplexMode, dataBase, `:Alice :knows :Bob . :Bob :knows 42 .`)
	other := data.Stage().CreateNamedGraph(sst.IRI("urn:native:closure-import"))
	external := other.CreateIRINode("Other")
	external.AddStatement(sst.IRI(dataBase+"#knows"), sst.String("outside"))
	data.GetIRINodeByFragment("Bob").AddStatement(sst.IRI(dataBase+"#knows"), external)
	require.NoError(t, data.AddImport(other))
	shapes := readNativeTestGraph(t, sst.SubjectObjectTriplexMode, shapeBase, `
:First sh:targetNode data:Alice . :First sh:path _:closure . :First sh:nodeKind sh:IRI .
:First sh:severity sh:Warning . :First sh:message "IRI required"@en .
:Second sh:targetNode data:Alice . :Second sh:path _:closure . :Second sh:minCount 5 .
_:closure sh:zeroOrMorePath data:knows .`)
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
			focus: "data:Alice", source: "shapes:First", path: "_:path", pathTriples: "_:path sh:zeroOrMorePath data:knows .",
			component: "NodeKindConstraintComponent", value: "42", severity: "sh:Warning", messages: []string{`"IRI required"@en`},
		},
		nativeExpectedRow{focus: "data:Alice", source: "shapes:Second", path: "_:path"})
	require.Len(t, result.Origins, 1, "both Shapes share the same reported path")
	require.Equal(t, db, snapshot(data))
	require.Equal(t, sb, snapshot(shapes))
	require.Equal(t, dm, data.IsModified())
	require.Equal(t, sm, shapes.IsModified())
	data.Stage().Close()
	shapes.Stage().Close()
	var output bytes.Buffer
	require.NoError(t, result.Report.RdfWrite(&output, sst.RdfFormatTurtle))
}

func TestNativeSHACLZeroOrMoreClosed(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, `:Alice :knows :Alice .`)
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, `
:PersonShape sh:targetNode data:Alice . :PersonShape sh:closed true .
:PersonShape sh:property :Shape . :Shape sh:path [ sh:zeroOrMorePath data:knows ] .`)
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result, nativeExpectedRow{focus: "data:Alice", source: "shapes:PersonShape", path: "data:knows", component: "ClosedConstraintComponent", value: "data:Alice"})
}

func TestNativeSHACLZeroOrMoreExample(t *testing.T) {
	for _, sample := range []struct {
		name, data string
		conforms   bool
	}{
		{"no link", ``, false},
		{"one hop", `:Alice :knows :Bob .`, false},
		{"two hops", `:Alice :knows :Bob . :Bob :knows :Carol .`, true},
		{"cycle", `:Alice :knows :Bob . :Bob :knows :Alice .`, false},
		{"branch", `:Alice :knows :Bob, :Carol .`, true},
	} {
		t.Run(sample.name, func(t *testing.T) {
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, sample.data)
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeZeroOrMoreShape+":Shape sh:minCount 3 .")
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			if sample.conforms {
				assertNativeReport(t, result)
			} else {
				assertNativeReport(t, result, nativeExpectedRow{focus: "data:Alice", source: "shapes:Shape", path: "[ sh:zeroOrMorePath data:knows ]"})
			}
		})
	}
}
