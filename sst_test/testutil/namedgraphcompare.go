// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package testutil

import (
	"fmt"
	"sort"
	"strings"

	"github.com/semanticstep/sst-core/sst"
	"github.com/google/uuid"
)

type graphTriple struct {
	subject   sst.IBNode
	predicate sst.IBNode
	object    sst.Term
}

type graphShape struct {
	nodes   []sst.IBNode
	blanks  []sst.IBNode
	triples []graphTriple
}

func collectGraphShape(graph sst.NamedGraph) (graphShape, error) {
	var shape graphShape
	err := graph.ForAllIBNodes(func(node sst.IBNode) error {
		shape.nodes = append(shape.nodes, node)
		if node.IsBlankNode() {
			shape.blanks = append(shape.blanks, node)
		}
		return node.ForAll(func(_ int, subject, predicate sst.IBNode, object sst.Term) error {
			// ForAll also returns inverse and predicate-index triples. Keep each
			// statement only at its subject so it is compared exactly once.
			if subject == node {
				shape.triples = append(shape.triples, graphTriple{subject, predicate, object})
			}
			return nil
		})
	})
	return shape, err
}

func graphNodeKey(node sst.IBNode, labels map[uuid.UUID]int) (string, error) {
	if node.IsIRINode() {
		return fmt.Sprintf("IRI:%q", node.IRI()), nil
	}
	id := node.ID()
	label, found := labels[id]
	if !found {
		return "", fmt.Errorf("Blank Node %s is absent from its NamedGraph", id)
	}
	if node.IsTermCollection() {
		return fmt.Sprintf("Collection:%d", label), nil
	}
	return fmt.Sprintf("Blank:%d", label), nil
}

func graphLiteralKey(literal sst.Literal) string {
	value := fmt.Sprintf("%T:%#v", literal, literal)
	if typed, ok := literal.(sst.TypedString); ok {
		value = fmt.Sprintf("TypedString:%q", typed.Val)
	}
	return fmt.Sprintf("Literal(%q,%s)", literal.DataType().IRI(), value)
}

func graphTermKey(term sst.Term, labels map[uuid.UUID]int) (string, error) {
	switch term.TermKind() {
	case sst.TermKindIBNode, sst.TermKindTermCollection:
		node, ok := term.(sst.IBNode)
		if !ok {
			return "", fmt.Errorf("node term %T does not expose an IBNode", term)
		}
		return graphNodeKey(node, labels)
	case sst.TermKindLiteral:
		literal, ok := term.(sst.Literal)
		if !ok {
			return "", fmt.Errorf("literal term has type %T", term)
		}
		return graphLiteralKey(literal), nil
	case sst.TermKindLiteralCollection:
		collection, ok := term.(sst.LiteralCollection)
		if !ok {
			return "", fmt.Errorf("LiteralCollection term has type %T", term)
		}
		members := make([]string, collection.MemberCount())
		for i := range members {
			members[i] = graphLiteralKey(collection.Member(i))
		}
		return fmt.Sprintf("LiteralCollection(%q,%s)", collection.DataType().IRI(), strings.Join(members, ",")), nil
	default:
		return "", fmt.Errorf("unsupported TermKind %v", term.TermKind())
	}
}

func graphShapeLines(shape graphShape, labels map[uuid.UUID]int) ([]string, error) {
	lines := make([]string, 0, len(shape.nodes)+len(shape.triples))
	for _, node := range shape.nodes {
		key, err := graphNodeKey(node, labels)
		if err != nil {
			return nil, err
		}
		lines = append(lines, "Node "+key)
		if collection, ok := node.AsCollection(); ok {
			members := make([]string, collection.MemberCount())
			for i := range members {
				members[i], err = graphTermKey(collection.Member(i), labels)
				if err != nil {
					return nil, err
				}
			}
			lines = append(lines, fmt.Sprintf("Members %s: %q", key, members))
		}
	}
	for _, triple := range shape.triples {
		subject, err := graphNodeKey(triple.subject, labels)
		if err != nil {
			return nil, err
		}
		predicate, err := graphNodeKey(triple.predicate, labels)
		if err != nil {
			return nil, err
		}
		object, err := graphTermKey(triple.object, labels)
		if err != nil {
			return nil, err
		}
		lines = append(lines, fmt.Sprintf("Triple %q %q %q", subject, predicate, object))
	}
	sort.Strings(lines)
	return lines, nil
}

func sameGraphLines(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

// CompareNamedGraphs compares every subject Triple and Collection member while
// finding a bijection between ordinary Blank Nodes and TermCollections. UUIDs
// assigned to Blank Nodes by SST are not treated as semantic identifiers.
func CompareNamedGraphs(original, loaded sst.NamedGraph) error {
	if original.IRI() != loaded.IRI() {
		return fmt.Errorf("NamedGraph IRI differs: %s != %s", original.IRI(), loaded.IRI())
	}
	imports := func(graph sst.NamedGraph) []string {
		values := make([]string, 0, len(graph.DirectImports()))
		for _, imported := range graph.DirectImports() {
			values = append(values, imported.IRI().String())
		}
		sort.Strings(values)
		return values
	}
	if !sameGraphLines(imports(original), imports(loaded)) {
		return fmt.Errorf("NamedGraph direct imports differ")
	}
	want, err := collectGraphShape(original)
	if err != nil {
		return err
	}
	got, err := collectGraphShape(loaded)
	if err != nil {
		return err
	}
	if len(want.nodes) != len(got.nodes) || len(want.blanks) != len(got.blanks) || len(want.triples) != len(got.triples) {
		return fmt.Errorf("NamedGraph node or Triple counts differ: nodes %d/%d, Blank Nodes %d/%d, Triples %d/%d",
			len(want.nodes), len(got.nodes), len(want.blanks), len(got.blanks), len(want.triples), len(got.triples))
	}
	sort.Slice(want.blanks, func(i, j int) bool { return want.blanks[i].ID().String() < want.blanks[j].ID().String() })
	labels := make(map[uuid.UUID]int, len(want.blanks))
	for i, node := range want.blanks {
		labels[node.ID()] = i
	}
	wantLines, err := graphShapeLines(want, labels)
	if err != nil {
		return err
	}
	used := make([]bool, len(got.blanks))
	gotLabels := make(map[uuid.UUID]int, len(got.blanks))
	var search func(int) (bool, error)
	search = func(position int) (bool, error) {
		if position == len(want.blanks) {
			gotLines, err := graphShapeLines(got, gotLabels)
			return sameGraphLines(wantLines, gotLines), err
		}
		for i, candidate := range got.blanks {
			if used[i] || candidate.IsTermCollection() != want.blanks[position].IsTermCollection() {
				continue
			}
			used[i] = true
			gotLabels[candidate.ID()] = position
			match, err := search(position + 1)
			if match || err != nil {
				return match, err
			}
			delete(gotLabels, candidate.ID())
			used[i] = false
		}
		return false, nil
	}
	match, err := search(0)
	if err != nil {
		return err
	}
	if !match {
		return fmt.Errorf("NamedGraph Triples, Literal values, Blank Node sharing, or Collection members differ")
	}
	return nil
}
