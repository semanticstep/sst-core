// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package validate

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/stretchr/testify/require"
)

// Each value count is specified from the input, independently of the validator.
func TestNativeSHACLCardinality(t *testing.T) {
	for _, mode := range []sst.TriplexMode{sst.DefaultTriplexMode, sst.SubjectObjectTriplexMode, sst.SubjectTriplexMode} {
		for _, rule := range []struct {
			parameter string
			bound     int
			component string
		}{
			{"minCount", 1, "MinCountConstraintComponent"},
			{"minCount", 2, "MinCountConstraintComponent"},
			{"maxCount", 1, "MaxCountConstraintComponent"},
		} {
			for _, sample := range []struct {
				name, data string
				values     int
			}{
				{"absent target", ``, 0},
				{"missing", `:Alice a :Person .`, 0},
				{"one value", `:Alice :name "Alice" .`, 1},
				{"two values", `
:Alice :name "Alice" .
:Alice :name "Alicia" .`, 2},
				{"three values produce one result", `
:Alice :name "Alice" .
:Alice :name "Alicia" .
:Alice :name "Ally" .`, 3},
				{"duplicate Triple counts once", `
:Alice :name "Alice" .
:Alice :name "Alice" .`, 1},
				{"literal list counts once", `:Alice :name (1 2 3) .`, 1},
				{"mixed list counts once", `:Alice :name (:Bob "Alice") .`, 1},
				{"empty list counts once", `:Alice :name () .`, 1},
				{"two literal lists", `
:Alice :name (1 2) .
:Alice :name (3 4) .`, 2},
				{"two mixed lists", `
:Alice :name (:Bob "Alice") .
:Alice :name (:Carol "Alice") .`, 2},
				{"different datatypes", `
:Alice :name 1 .
:Alice :name "1" .`, 2},
				{"different languages", `
:Alice :name "name"@en .
:Alice :name "name"@de .`, 2},
				{"distinct Blank Nodes", `
:Alice :name _:a .
:Alice :name _:b .
_:a :hint "same" .
_:b :hint "same" .`, 2},
			} {
				t.Run(fmt.Sprintf("mode%d/%s%d/%s", mode, rule.parameter, rule.bound, sample.name), func(t *testing.T) {
					data := readNativeTestGraph(t, mode, dataBase, sample.data)
					constraint := fmt.Sprintf(":NameShape sh:%s %d .", rule.parameter, rule.bound)
					shapes := readNativeTestGraph(t, mode, shapeBase, nativeCardinalityShapes+constraint)
					result, err := ValidateSHACLNative(context.Background(), data, shapes)
					require.NoError(t, err)
					violates := sample.values < rule.bound
					if rule.parameter == "maxCount" {
						violates = sample.values > rule.bound
					}
					var expected []nativeExpectedRow
					if violates {
						expected = append(expected, nativeExpectedRow{
							focus: "data:Alice", source: "shapes:NameShape", component: rule.component,
						})
					}
					assertNativeReport(t, result, expected...)
					require.Empty(t, result.Origins)
				})
			}
		}
	}
}

func TestNativeSHACLCardinalityBounds(t *testing.T) {
	for _, sample := range []struct {
		name, constraints, data string
		components              []string
	}{
		{"min zero empty", `:NameShape sh:minCount 0 .`, ``, nil},
		{"max zero empty", `:NameShape sh:maxCount 0 .`, ``, nil},
		{"max zero nonempty", `:NameShape sh:maxCount 0 .`, `:Alice :name "Alice" .`, []string{"MaxCountConstraintComponent"}},
		{"max zero empty list still has a value", `:NameShape sh:maxCount 0 .`, `:Alice :name () .`, []string{"MaxCountConstraintComponent"}},
		{"max two boundary", `:NameShape sh:maxCount 2 .`, `
:Alice :name "Alice" .
:Alice :name "Alicia" .`, nil},
		{"exactly one missing", `
:NameShape sh:minCount 1 .
:NameShape sh:maxCount 1 .`, ``, []string{"MinCountConstraintComponent"}},
		{"exactly one valid", `
:NameShape sh:minCount 1 .
:NameShape sh:maxCount 1 .`, `:Alice :name "Alice" .`, nil},
		{"exactly one excess", `
:NameShape sh:minCount 1 .
:NameShape sh:maxCount 1 .`, `
:Alice :name "Alice" .
:Alice :name "Alicia" .`, []string{"MaxCountConstraintComponent"}},
		{"inconsistent bounds below both", `
:NameShape sh:minCount 3 .
:NameShape sh:maxCount 1 .`, `:Alice :name "Alice" .`, []string{"MinCountConstraintComponent"}},
		{"inconsistent bounds both violated", `
:NameShape sh:minCount 3 .
:NameShape sh:maxCount 1 .`, `
:Alice :name "Alice" .
:Alice :name "Alicia" .`, []string{"MinCountConstraintComponent", "MaxCountConstraintComponent"}},
		{"inconsistent bounds min satisfied", `
:NameShape sh:minCount 3 .
:NameShape sh:maxCount 1 .`, `
:Alice :name "Alice" .
:Alice :name "Alicia" .
:Alice :name "Ally" .`, []string{"MaxCountConstraintComponent"}},
		{"negative min is satisfied", `:NameShape sh:minCount -1 .`, ``, nil},
		{"negative max empty", `:NameShape sh:maxCount -1 .`, ``, []string{"MaxCountConstraintComponent"}},
		{"negative max nonempty", `:NameShape sh:maxCount -1 .`, `:Alice :name "Alice" .`, []string{"MaxCountConstraintComponent"}},
		{"negative min does not hide max", `
:NameShape sh:minCount -1 .
:NameShape sh:maxCount 0 .`, `:Alice :name "Alice" .`, []string{"MaxCountConstraintComponent"}},
		{"largest SST integer", `:NameShape sh:maxCount 9223372036854775807 .`, `:Alice :name "Alice" .`, nil},
	} {
		t.Run(sample.name, func(t *testing.T) {
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, sample.data)
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+sample.constraints)
			result, err := ValidateSHACLNative(context.Background(), data, shapes)
			require.NoError(t, err)
			var expected []nativeExpectedRow
			for _, component := range sample.components {
				expected = append(expected, nativeExpectedRow{focus: "data:Alice", source: "shapes:NameShape", component: component})
			}
			assertNativeReport(t, result, expected...)
		})
	}
}

func TestNativeSHACLCardinalityShapeErrors(t *testing.T) {
	for _, parameter := range []string{"minCount", "maxCount"} {
		for _, sample := range []struct{ name, constraint string }{
			{"string", `:NameShape sh:COUNT "1" .`},
			{"wrong numeric datatype", `:NameShape sh:COUNT 1.0 .`},
			{"IRI", `:NameShape sh:COUNT data:Count .`},
			{"multiple values", `
:NameShape sh:COUNT 1 .
:NameShape sh:COUNT 2 .`},
			{"NodeShape", `:PersonShape sh:COUNT 1 .`},
			{"no path", `
:NoPath a sh:PropertyShape .
:NoPath sh:COUNT 1 .`},
			{"inactive but malformed", `
:NameShape sh:deactivated true .
:NameShape sh:COUNT "1" .`},
		} {
			t.Run(parameter+"/"+sample.name, func(t *testing.T) {
				data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, ``)
				constraint := strings.ReplaceAll(sample.constraint, "sh:COUNT", "sh:"+parameter)
				shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+constraint)
				result, err := ValidateSHACLNative(context.Background(), data, shapes)
				require.ErrorIs(t, err, ErrInvalidSHACLShape)
				require.Nil(t, result)
			})
		}
	}
}

type nativeCountingGraph struct {
	sst.NamedGraph
	queries, visits int
}

func (g *nativeCountingGraph) ForEachTriple(ctx context.Context, s, p sst.Node, o sst.Term, visit func(sst.Node, sst.Node, sst.Term) (bool, error)) error {
	g.queries++
	return g.NamedGraph.ForEachTriple(ctx, s, p, o, func(s, p sst.Node, o sst.Term) (bool, error) {
		g.visits++
		return visit(s, p, o)
	})
}

func TestNativeSHACLCardinalityReadsOnce(t *testing.T) {
	for _, sample := range []struct {
		name, constraints string
		visits            int
	}{
		{"min only", `:NameShape sh:minCount 1 .`, 1},
		{"max only", `:NameShape sh:maxCount 1 .`, 2},
		{"min satisfied still check max", ":NameShape sh:minCount 1 .\n:NameShape sh:maxCount 1 .", 2},
		{"max exceeded still check min", ":NameShape sh:minCount 3 .\n:NameShape sh:maxCount 1 .", 3},
		{"max satisfied requires exhaustion", `:NameShape sh:maxCount 5 .`, 5},
		{"zero max", `:NameShape sh:maxCount 0 .`, 1},
		{"negative min", `:NameShape sh:minCount -1 .`, 0},
		{"negative max", `:NameShape sh:maxCount -1 .`, 0},
	} {
		t.Run(sample.name, func(t *testing.T) {
			data := readNativeTestGraph(t, sst.DefaultTriplexMode, dataBase, `
:Alice :name "a" .
:Alice :name "b" .
:Alice :name "c" .
:Alice :name "d" .
:Alice :name "e" .`)
			shapes := readNativeTestGraph(t, sst.DefaultTriplexMode, shapeBase, nativeCardinalityShapes+sample.constraints)
			wrapped := &nativeCountingGraph{NamedGraph: data}
			result, err := ValidateSHACLNative(context.Background(), wrapped, shapes)
			require.NoError(t, err)
			t.Cleanup(result.Report.Stage().Close)
			require.Equal(t, sample.visits, wrapped.visits)
			queries := 1
			if sample.visits == 0 {
				queries = 0
			}
			require.Equal(t, queries, wrapped.queries)
		})
	}
}
