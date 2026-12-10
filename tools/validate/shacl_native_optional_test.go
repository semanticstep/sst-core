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

const nativeOptionalShape = `
:Shape a sh:PropertyShape .
:Shape sh:targetNode data:Alice .
:Shape sh:path [ sh:zeroOrOnePath data:knows ] .
`

// Expected counts distinguish the identity route, exactly one child evaluation,
// and RDF set semantics. Reports are compared as complete RDF graphs.
func TestNativeSHACLZeroOrOne(t *testing.T) {
	for _, sample := range []struct {
		name, data, path, target, constraints, component, value string
	}{
		{"identity without data", ``, `[ sh:zeroOrOnePath data:knows ]`, "data:Alice", "sh:minCount 1 ; sh:maxCount 1", "", ""},
		{"identity is only one value", ``, `[ sh:zeroOrOnePath data:knows ]`, "data:Alice", "sh:minCount 2", "MinCountConstraintComponent", ""},
		{"one step only", `:Alice :knows :Bob . :Bob :knows :Carol .`, `[ sh:zeroOrOnePath data:knows ]`, "data:Alice", "sh:minCount 2 ; sh:maxCount 2", "", ""},
		{"one step may reach several values", `:Alice :knows :Bob, :Carol .`, `[ sh:zeroOrOnePath data:knows ]`, "data:Alice", "sh:minCount 3 ; sh:maxCount 3", "", ""},
		{"second step does not count", `:Alice :knows :Bob . :Bob :knows :Carol .`, `[ sh:zeroOrOnePath data:knows ]`, "data:Alice", "sh:minCount 3", "MinCountConstraintComponent", ""},
		{"self link deduplicates", `:Alice :knows :Alice .`, `[ sh:zeroOrOnePath data:knows ]`, "data:Alice", "sh:minCount 1 ; sh:maxCount 1", "", ""},
		{"self link and another value", `:Alice :knows :Alice, :Bob . :Bob :knows :Alice .`, `[ sh:zeroOrOnePath data:knows ]`, "data:Alice", "sh:minCount 2 ; sh:maxCount 2", "", ""},
		{"literal identity", ``, `[ sh:zeroOrOnePath data:knows ]`, `"Alice"`, "sh:minCount 1 ; sh:datatype xsd:string", "", ""},
		{"rdf nil is a valid predicate IRI", ``, `[ sh:zeroOrOnePath rdf:nil ]`, "data:Alice", "sh:minCount 1 ; sh:maxCount 1", "", ""},
		{"IRI identity is also checked", `:Alice :name "Alice" .`, `[ sh:zeroOrOnePath data:name ]`, "data:Alice", "sh:datatype xsd:string", "DatatypeConstraintComponent", "data:Alice"},
		{"literal inverse focus", `:Alice :name "Alice" .`, `[ sh:zeroOrOnePath [ sh:inversePath data:name ] ]`, `"Alice"`, "sh:nodeKind sh:IRI", "NodeKindConstraintComponent", `"Alice"`},
		{"inverse optional", `:Alice :knows :Bob .`, `[ sh:inversePath [ sh:zeroOrOnePath data:knows ] ]`, "data:Bob", "sh:minCount 2 ; sh:maxCount 2", "", ""},
		{"optional inverse", `:Alice :knows :Bob .`, `[ sh:zeroOrOnePath [ sh:inversePath data:knows ] ]`, "data:Bob", "sh:minCount 2 ; sh:maxCount 2", "", ""},
		{"before sequence", `:Alice :knows :Bob . :Alice :email "local" . :Bob :email "remote" .`, `([ sh:zeroOrOnePath data:knows ] data:email)`, "data:Alice", "sh:minCount 2 ; sh:maxCount 2", "", ""},
		{"after sequence", `:Alice :knows :Bob . :Bob :email "email" .`, `(data:knows [ sh:zeroOrOnePath data:email ])`, "data:Alice", "sh:nodeKind sh:IRI", "NodeKindConstraintComponent", `"email"`},
		{"optional whole sequence", `:Alice :knows :Bob . :Bob :email "email" .`, `[ sh:zeroOrOnePath (data:knows data:email) ]`, "data:Alice", "sh:minCount 2 ; sh:maxCount 2", "", ""},
		{"inverse optional sequence", `:Alice :knows :Bob . :Bob :email "email" .`, `[ sh:inversePath [ sh:zeroOrOnePath (data:knows data:email) ] ]`, `"email"`, "sh:minCount 2 ; sh:maxCount 2", "", ""},
		{"nested optional", `:Alice :knows :Bob . :Bob :knows :Carol .`, `[ sh:zeroOrOnePath [ sh:zeroOrOnePath data:knows ] ]`, "data:Alice", "sh:minCount 2 ; sh:maxCount 2", "", ""},
		{"alternative branch", `:Alice :knows :Bob .`, `[ sh:alternativePath ([ sh:zeroOrOnePath data:knows ] data:knows) ]`, "data:Alice", "sh:minCount 2 ; sh:maxCount 2", "", ""},
		{"optional alternative", `:Alice :knows :Bob . :Alice :colleague :Bob .`, `[ sh:zeroOrOnePath [ sh:alternativePath (data:knows data:colleague) ] ]`, "data:Alice", "sh:minCount 2 ; sh:maxCount 2", "", ""},
		{"class checks both routes", `:Alice a :Person . :Alice :knows :Bob .`, `[ sh:zeroOrOnePath data:knows ]`, "data:Alice", "sh:class data:Person", "ClassConstraintComponent", "data:Bob"},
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

func TestNativeSHACLZeroOrOneOfficial(t *testing.T) {
	assertNativeOfficialPath(t, "path-zeroOrOne-001")
}

func TestNativeSHACLZeroOrOneSyntax(t *testing.T) {
	for _, sample := range []struct {
		path, extra string
		unsupported bool
	}{
		{`[ sh:zeroOrOnePath "knows" ]`, "", false},
		{`[ sh:zeroOrOnePath 1 ]`, "", false},
		{`[ sh:zeroOrOnePath [] ]`, "", false},
		{`[ sh:zeroOrOnePath (data:knows) ]`, "", false},
		{`[ sh:zeroOrOnePath data:knows, data:email ]`, "", false},
		{`[ sh:zeroOrOnePath data:knows ; sh:inversePath data:email ]`, "", false},
		{`[ sh:zeroOrOnePath data:knows ; sh:alternativePath (data:knows data:email) ]`, "", false},
		{`[ sh:zeroOrOnePath data:knows ; rdfs:label "path" ]`, "", false},
		{`[ sh:zeroOrOnePath data:knows ; a rdf:Property ]`, "", false},
		{`_:path`, "_:path sh:zeroOrOnePath _:path .", false},
		{`_:path`, "_:path sh:zeroOrOnePath _:inverse .\n_:inverse sh:inversePath _:path .", false},
		{`[ sh:zeroOrOnePath rdf:first ]`, "", true},
		{`[ sh:zeroOrOnePath [ sh:inversePath rdf:rest ] ]`, "", true},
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

func TestNativeSHACLZeroOrOneCollections(t *testing.T) {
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
:Shape sh:targetObjectsOf data:items .
:Shape sh:path [ sh:zeroOrOnePath [ sh:inversePath data:items ] ] .
`
				count := 3 // Shared TermCollection head plus both owners.
				if literal {
					count = 2 // Each LiteralCollection occurrence plus its own owner.
				}
				shapes := readNativeTestGraph(t, mode, shapeBase, body+fmt.Sprintf(":Shape sh:minCount %d ; sh:maxCount %d .", count, count))
				result, err := ValidateSHACLNative(context.Background(), data, shapes)
				require.NoError(t, err)
				assertNativeReport(t, result)
				shapes = readNativeTestGraph(t, mode, shapeBase, body+":Shape sh:nodeKind sh:IRI .")
				result, err = ValidateSHACLNative(context.Background(), data, shapes)
				require.NoError(t, err)
				rows := []nativeExpectedRow{{
					focus: "_:head", source: "shapes:Shape", path: "_:path",
					pathTriples: "_:path sh:zeroOrOnePath [ sh:inversePath data:items ] .", component: "NodeKindConstraintComponent", value: "_:head",
				}}
				if literal {
					rows = append(rows, nativeExpectedRow{focus: "_:other", source: "shapes:Shape", path: "_:path", component: "NodeKindConstraintComponent", value: "_:other"})
				}
				assertNativeReport(t, result, rows...)
				origins := 0
				for _, source := range result.Origins {
					if source == list {
						origins++
					}
				}
				if literal {
					require.Equal(t, 2, origins)
				} else {
					require.Equal(t, 1, origins)
				}
				shapes = readNativeTestGraph(t, mode, shapeBase, `
:Shape sh:targetNode data:Alice .
:Shape sh:path [ sh:zeroOrOnePath data:items ] .
:Shape sh:nodeKind sh:IRI .`)
				result, err = ValidateSHACLNative(context.Background(), data, shapes)
				require.NoError(t, err)
				assertNativeReport(t, result, nativeExpectedRow{
					focus: "data:Alice", source: "shapes:Shape",
					path: "[ sh:zeroOrOnePath data:items ]", component: "NodeKindConstraintComponent", value: "_:head",
				})
				require.Len(t, result.Origins, 2, "preserve the optional path and reached Collection head")
			})
		}
	}
}

func TestNativeSHACLZeroOrOneControlsAndScope(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, `:Alice :knows :Bob .`)
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeOptionalShape+":Shape sh:minCount 1 .")
	counted := &nativeCountingGraph{NamedGraph: data}
	result, err := ValidateSHACLNative(context.Background(), counted, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result)
	require.Zero(t, counted.queries, "the identity route alone satisfies minCount 1")
	shapes = readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeOptionalShape+":Shape sh:maxCount 1 .")
	failure := errors.New("optional path query failed")
	result, err = ValidateSHACLNative(context.Background(), &nativePathErrorGraph{data, dataBase + "#knows", failure}, shapes)
	require.ErrorIs(t, err, failure)
	require.Nil(t, result)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result, err = ValidateSHACLNative(ctx, &nativeCancelGraph{NamedGraph: data, cancel: cancel}, shapes)
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, result)
	inactive := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeOptionalShape+":Shape sh:deactivated true .")
	counted = &nativeCountingGraph{NamedGraph: data}
	result, err = ValidateSHACLNative(context.Background(), counted, inactive)
	require.NoError(t, err)
	assertNativeReport(t, result)
	require.Zero(t, counted.queries)

	// Identity and a self-link reach Alice once before the downstream query.
	data = readNativeTestGraph(t, sst.SubjectTriplexMode, dataBase, `
:Alice :knows :Alice, :Bob . :Alice :email "local" . :Bob :email "remote" .`)
	shapes = readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, `
:Shape sh:targetNode data:Alice .
:Shape sh:path ([ sh:zeroOrOnePath data:knows ] data:email) .
:Shape sh:minCount 2 ; sh:maxCount 2 .`)
	counted = &nativeCountingGraph{NamedGraph: data}
	result, err = ValidateSHACLNative(context.Background(), counted, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result)
	require.Equal(t, 3, counted.queries)

	other := data.Stage().CreateNamedGraph(sst.IRI("urn:native:optional-import"))
	external := other.CreateIRINode("Other")
	external.AddStatement(sst.IRI(dataBase+"#email"), sst.String("external"))
	data.GetIRINodeByFragment("Bob").AddStatement(sst.IRI(dataBase+"#knows"), external)
	require.NoError(t, data.AddImport(other))
	shapes = readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, `
:Shape sh:targetNode data:Bob .
:Shape sh:path ([ sh:zeroOrOnePath data:knows ] data:email) .
:Shape sh:minCount 1 ; sh:maxCount 1 .`)
	result, err = ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result) // Bob's own email; imported email stays out of scope.
}

func TestNativeSHACLZeroOrOneReadOnlyAndSharedReport(t *testing.T) {
	data := readNativeTestGraph(t, sst.SubjectTriplexMode, dataBase, ``)
	shapes := readNativeTestGraph(t, sst.SubjectObjectTriplexMode, shapeBase, `
:First sh:targetNode data:Alice . :First sh:path _:optional . :First sh:minCount 2 .
:Second sh:targetNode data:Alice . :Second sh:path _:optional . :Second sh:minCount 2 .
_:optional sh:zeroOrOnePath data:knows .`)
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
		nativeExpectedRow{focus: "data:Alice", source: "shapes:First", path: "_:path", pathTriples: "_:path sh:zeroOrOnePath data:knows ."},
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

func TestNativeSHACLZeroOrOneClosed(t *testing.T) {
	data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, `:Alice :knows :Alice .`)
	shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, `
:PersonShape sh:targetNode data:Alice . :PersonShape sh:closed true .
:PersonShape sh:property :Shape . :Shape sh:path [ sh:zeroOrOnePath data:knows ] .`)
	result, err := ValidateSHACLNative(context.Background(), data, shapes)
	require.NoError(t, err)
	assertNativeReport(t, result, nativeExpectedRow{focus: "data:Alice", source: "shapes:PersonShape", path: "data:knows", component: "ClosedConstraintComponent", value: "data:Alice"})
}

func TestNativeSHACLZeroOrOneExample(t *testing.T) {
	for _, sample := range []struct {
		name, data string
		conforms   bool
	}{
		{"no child", ``, false},
		{"one child", `:Alice :knows :Bob .`, true},
		{"self link", `:Alice :knows :Alice .`, false},
		{"two children", `:Alice :knows :Bob, :Carol .`, true},
	} {
		t.Run(sample.name, func(t *testing.T) {
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, sample.data)
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeOptionalShape+":Shape sh:minCount 2 .")
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			if sample.conforms {
				assertNativeReport(t, result)
			} else {
				assertNativeReport(t, result, nativeExpectedRow{focus: "data:Alice", source: "shapes:Shape", path: "[ sh:zeroOrOnePath data:knows ]"})
			}
		})
	}
}
