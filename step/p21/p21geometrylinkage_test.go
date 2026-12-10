// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package p21

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/vocabularies/lci"
	"github.com/semanticstep/sst-core/vocabularies/sso"
)

// parseFixture fails the test on any importer diagnostic, such as an unmapped entity.
func parseFixture(t testing.TB, name string) sst.NamedGraph {
	t.Helper()
	in, err := os.Open(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("open %s: %v", name, err)
	}
	defer in.Close()
	graph, err := Import(bufio.NewReader(in), errorReporterFunc(func(v ...interface{}) {
		t.Errorf("Import %s: %s", name, fmt.Sprint(v...))
	}))
	if err != nil {
		t.Fatalf("Import %s: %v", name, err)
	}
	t.Cleanup(graph.Stage().Close)
	return graph
}

// outgoing counts the statements node is the subject of. A node reached by a
// reference but never populated has none.
func outgoing(node sst.IBNode) int {
	n := 0
	_ = node.ForAll(func(_ int, s, _ sst.IBNode, _ sst.Term) error {
		if s == node {
			n++
		}
		return nil
	})
	return n
}

func hasPredicate(node sst.IBNode, elem sst.Elementer) bool {
	found := false
	_ = node.ForAll(func(_ int, s, p sst.IBNode, _ sst.Term) error {
		if s == node && p.Is(elem) {
			found = true
		}
		return nil
	})
	return found
}

func follow(node sst.IBNode, elem sst.Elementer) sst.IBNode {
	var out sst.IBNode
	_ = node.ForAll(func(_ int, s, p sst.IBNode, o sst.Term) error {
		if s != node || !p.Is(elem) {
			return nil
		}
		if ib, ok := o.(sst.IBNode); ok {
			out = ib
		}
		return nil
	})
	return out
}

// geometryCarrierTypes returns the sorted rdf:type of each node carrying sso:definingGeometry.
func geometryCarrierTypes(graph sst.NamedGraph) []string {
	var types []string
	_ = graph.ForIRINodes(func(node sst.IBNode) error {
		if !hasPredicate(node, sso.DefiningGeometry) {
			return nil
		}
		typ := "untyped"
		if typeNode := node.TypeOf(); typeNode != nil {
			typ = typeNode.IRI().String()
		}
		types = append(types, typ)
		return nil
	})
	slices.Sort(types)
	return types
}

func typeIRIs(elems ...sst.Elementer) []string {
	iris := make([]string, 0, len(elems))
	for _, elem := range elems {
		iris = append(iris, elem.VocabularyElement().IRI().String())
	}
	slices.Sort(iris)
	return iris
}

// TestAP203DesignCarriesGeometry guards the AP203 CONFIG_CONTROL_DESIGN path,
// where a product_definition subtype carries the sole design. The part must
// import to a design node that defines geometry, not to a bare sso:Part and
// sso:PartVersion pair.
func TestAP203DesignCarriesGeometry(t *testing.T) {
	graph := parseFixture(t, "part-with-associated-documents-203.stp")
	if got, want := geometryCarrierTypes(graph), typeIRIs(sso.Part_PartDesign); !slices.Equal(got, want) {
		t.Errorf("types carrying sso:definingGeometry = %v, want %v", got, want)
	}
}

// TestAP214AssemblyComponentCarriesGeometry guards the AP214 assembly path: the
// assembly places one component twice, and that component's design is a
// product_definition subtype. Both designs must carry geometry, and no
// occurrence may resolve lci:isDefinedBy to a node that was never populated.
func TestAP214AssemblyComponentCarriesGeometry(t *testing.T) {
	graph := parseFixture(t, "assembly-placed-component-214.stp")

	if got, want := geometryCarrierTypes(graph), typeIRIs(sso.Part_AssemblyDesign, sso.Part_PartDesign); !slices.Equal(got, want) {
		t.Errorf("types carrying sso:definingGeometry = %v, want %v", got, want)
	}

	occurrences, dangling := 0, 0
	_ = graph.ForIRINodes(func(node sst.IBNode) error {
		typeNode := node.TypeOf()
		if typeNode == nil {
			return nil
		}
		if _, ok := typeNode.InVocabulary().(sso.KindSingleOccurrence); !ok {
			return nil
		}
		occurrences++
		target := follow(node, lci.IsDefinedBy)
		if target == nil {
			t.Errorf("occurrence %d: no lci:isDefinedBy", occurrences)
			return nil
		}
		if outgoing(target) == 0 {
			dangling++
		}
		return nil
	})
	if occurrences != 2 {
		t.Errorf("sso:SingleOccurrence nodes = %d, want 2", occurrences)
	}
	if dangling != 0 {
		t.Errorf("%d of %d occurrences resolve lci:isDefinedBy to a node with no statements, want 0", dangling, occurrences)
	}
}
