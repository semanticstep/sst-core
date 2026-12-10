// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
)

// A view is built from a complete side, before filtering changes or formatting rows.
// Collection members are sequences, including repeated Terms, never sets of Triples.
type diffView struct {
	graph        NamedGraph
	nodes        []IBNode
	labels       map[Node]string
	collections  map[Node][]Term
	uses         map[Node]int
	inline       map[Node]bool
	paths        map[Node][]string
	pathOverflow map[Node]bool
}

type diffBlankMatch struct {
	from int
	to   int
}

type diffBlankAlignment struct {
	matches []diffBlankMatch
}

type diffBlankGroup struct {
	anchored bool
	nodes    [2][]Node
}

// reverse swaps both sides of a Blank Node alignment.
func (a *diffBlankAlignment) reverse() *diffBlankAlignment {
	if a == nil {
		return nil
	}
	reversed := &diffBlankAlignment{matches: make([]diffBlankMatch, len(a.matches))}
	for i, match := range a.matches {
		reversed.matches[i] = diffBlankMatch{from: match.to, to: match.from}
	}
	sort.Slice(reversed.matches, func(i, j int) bool { return reversed.matches[i].from < reversed.matches[j].from })
	return reversed
}

// groupDiffBlankNodesByUsagePath provides one deterministic identity grouping for payload and display logic.
func groupDiffBlankNodesByUsagePath(from, to *diffView) []diffBlankGroup {
	groups := make(map[string]*diffBlankGroup)
	for side, view := range []*diffView{from, to} {
		for _, node := range view.nodes {
			if !node.IsBlankNode() {
				continue
			}
			paths := append([]string(nil), view.paths[node]...)
			sort.Strings(paths)
			key := strings.Join(paths, "\x00")
			anchored := key != "" && !view.pathOverflow[node]
			if !anchored {
				key = fmt.Sprintf("unanchored/%d/%s", side, view.labels[node])
			}
			group := groups[key]
			if group == nil {
				group = &diffBlankGroup{anchored: anchored}
				groups[key] = group
			}
			group.nodes[side] = append(group.nodes[side], node)
		}
	}
	keys := make([]string, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	result := make([]diffBlankGroup, 0, len(keys))
	for _, key := range keys {
		result = append(result, *groups[key])
	}
	return result
}

// blankNodeAlignment pairs uniquely anchored Blank Nodes while preserving Dictionary order.
func blankNodeAlignment(from, to *diffView) *diffBlankAlignment {
	blankIndexes := func(view *diffView) map[Node]int {
		indexes := make(map[Node]int)
		index := 0
		for _, node := range view.nodes {
			if node.IsBlankNode() {
				indexes[node] = index
				index++
			}
		}
		return indexes
	}
	indexes := [2]map[Node]int{blankIndexes(from), blankIndexes(to)}
	var candidates []diffBlankMatch
	for _, group := range groupDiffBlankNodesByUsagePath(from, to) {
		if group.anchored && len(group.nodes[0]) == 1 && len(group.nodes[1]) == 1 {
			candidates = append(candidates, diffBlankMatch{from: indexes[0][group.nodes[0][0]], to: indexes[1][group.nodes[1][0]]})
		}
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].from < candidates[j].from })
	if len(candidates) < 2 {
		return &diffBlankAlignment{matches: candidates}
	}
	// Select a maximum set of non-crossing pairs so both SST streams remain sequential.
	tails := make([]int, 0, len(candidates))
	previous := make([]int, len(candidates))
	for i := range previous {
		previous[i] = -1
	}
	for i, candidate := range candidates {
		position := sort.Search(len(tails), func(j int) bool { return candidates[tails[j]].to >= candidate.to })
		if position > 0 {
			previous[i] = tails[position-1]
		}
		if position == len(tails) {
			tails = append(tails, i)
		} else {
			tails[position] = i
		}
	}
	matches := make([]diffBlankMatch, len(tails))
	for i, candidateIndex := len(matches)-1, tails[len(tails)-1]; i >= 0; i-- {
		matches[i] = candidates[candidateIndex]
		candidateIndex = previous[candidateIndex]
	}
	return &diffBlankAlignment{matches: matches}
}

// readDiffView loads a snapshot and tracks Collection references; the caller closes its Stage.
func readDiffView(data []byte) (_ *diffView, err error) {
	r := bufio.NewReader(bytes.NewReader(data))
	iri, err := sstReadGraphURI(r)
	if err != nil {
		return nil, err
	}
	st := OpenStage(DefaultTriplexMode)
	defer func() {
		if p := recover(); p != nil {
			err = diffPanicError(p)
		}
		if err != nil {
			st.Close()
		}
	}()
	g := st.CreateNamedGraph(IRI(iri))
	var gc graphReadingContext
	if err = readHeader(r, st, g, &gc); err != nil {
		return nil, err
	}
	if err = readDictionary(r, g, &gc); err != nil {
		return nil, err
	}
	if err = readContent(r, &gc); err != nil {
		return nil, err
	}
	if _, err = r.ReadByte(); !errors.Is(err, io.EOF) {
		if err == nil {
			err = wrapError(ErrEOFExpected)
		}
		return nil, err
	}
	err = nil
	v := &diffView{
		graph: g, nodes: gc.sortedNodes, labels: map[Node]string{}, collections: map[Node][]Term{},
		uses: map[Node]int{}, inline: map[Node]bool{}, paths: map[Node][]string{}, pathOverflow: map[Node]bool{},
	}
	blank := 0
	for _, n := range v.nodes {
		if n.IsIRINode() {
			continue
		}
		v.labels[n] = fmt.Sprintf("_:b%d", blank)
		blank++
		if n.IsTermCollection() {
			v.collections[n] = n.(TermCollection).Members()
		}
	}
	// Count every occurrence, including repeated positions in nested Collections.
	for _, n := range v.nodes {
		if members, ok := v.collections[n]; ok {
			for _, term := range members {
				if child, ok := term.(Node); ok {
					v.uses[child]++
				}
			}
			continue
		}
		if err = n.ForAll(func(_ int, s, p IBNode, o Term) error {
			if s != n {
				return nil
			}
			if child, ok := o.(Node); ok {
				v.uses[child]++
			}
			return nil
		}); err != nil {
			return nil, err
		}
	}
	// A singly used Collection is inline only when a row-producing Node or
	// explicit Collection reaches it. Closed Collection cycles remain explicit.
	for _, n := range v.nodes {
		if _, collection := v.collections[n]; collection {
			if v.uses[n] != 1 {
				v.markInlineCollections(v.collections[n], map[Node]bool{})
			}
			continue
		}
		_ = n.ForAll(func(_ int, s, _ IBNode, o Term) error {
			if s == n {
				v.markInlineCollections([]Term{o}, map[Node]bool{})
			}
			return nil
		})
	}
	// Stable IRI subjects are roots for all reachable local Blank Node paths.
	for _, n := range v.nodes {
		if !n.IsIRINode() {
			continue
		}
		if err = n.ForAll(func(_ int, s, p IBNode, o Term) error {
			child, ok := o.(Node)
			if s == n && ok && v.isLocalBlankNode(child) {
				path := strconv.Quote(s.IRI().String()) + "/" + strconv.Quote(p.IRI().String())
				v.addPaths(child, path, map[Node]bool{}, 0)
			}
			return nil
		}); err != nil {
			return nil, err
		}
	}
	return v, nil
}

// markInlineCollections records singly used Collections rendered by an owner row.
func (v *diffView) markInlineCollections(terms []Term, active map[Node]bool) {
	for _, term := range terms {
		node, ok := term.(Node)
		if !ok || v.uses[node] != 1 || active[node] {
			continue
		}
		members, collection := v.collections[node]
		if !collection {
			continue
		}
		v.inline[node] = true
		active[node] = true
		v.markInlineCollections(members, active)
		delete(active, node)
	}
}

const (
	maxDiffBlankPathDepth = 64
	maxDiffBlankPaths     = 256
)

// isLocalBlankNode reports whether a Node participates in the current NamedGraph's Blank Node Dictionary.
func (v *diffView) isLocalBlankNode(n Node) bool {
	if n.IsTermCollection() {
		return true
	}
	ib, ok := n.(IBNode)
	return ok && ib.IsBlankNode() && ib.OwningGraph() == v.graph
}

// addPaths records ordinary and Collection Blank Node usage paths without following cycles.
func (v *diffView) addPaths(n Node, path string, active map[Node]bool, depth int) {
	if !v.isLocalBlankNode(n) || active[n] {
		return
	}
	for _, existing := range v.paths[n] {
		if existing == path {
			return
		}
	}
	if depth > maxDiffBlankPathDepth || len(v.paths[n]) >= maxDiffBlankPaths {
		v.pathOverflow[n] = true
		return
	}
	v.paths[n] = append(v.paths[n], path)
	active[n] = true
	if members, collection := v.collections[n]; collection {
		for i, term := range members {
			if child, ok := term.(Node); ok {
				v.addPaths(child, path+"/"+strconv.Itoa(i), active, depth+1)
			}
		}
	} else if ib, ok := n.(IBNode); ok {
		_ = ib.ForAll(func(_ int, s, p IBNode, o Term) error {
			child, childOK := o.(Node)
			if s == ib && childOK && v.isLocalBlankNode(child) {
				v.addPaths(child, path+"/"+strconv.Quote(p.IRI().String()), active, depth+1)
			}
			return nil
		})
	}
	delete(active, n)
}

// nodeText formats a Node as a local name, prefixed IRI, full IRI, or anonymous label.
func (v *diffView) nodeText(n Node) string {
	if label, ok := v.labels[n]; ok {
		return label
	}
	ib := n.(IBNode)
	if ib.OwningGraph() == v.graph {
		return ":" + ib.Fragment()
	}
	if prefix, ok := NamespaceToPrefix(ib.OwningGraph().IRI().String()); ok {
		return prefix + ":" + ib.Fragment()
	}
	return "<" + ib.IRI().String() + ">"
}

// termText formats a Term, inlining singly referenced Collections unless doing so creates a cycle.
func (v *diffView) termText(term Term, active map[Node]bool) string {
	switch term := term.(type) {
	case Literal:
		return diffLiteralText(term)
	case LiteralCollection:
		var items []string
		term.ForMembers(func(_ int, item Literal) { items = append(items, diffLiteralText(item)) })
		return "( " + strings.Join(items, " ") + " )"
	case Node:
		if v.inline[term] && !active[term] {
			return v.collectionText(term, active)
		}
		return v.nodeText(term)
	default:
		panic("unsupported diff Term")
	}
}

// collectionText formats Collection members in order, preserving repeated Terms.
func (v *diffView) collectionText(n Node, active map[Node]bool) string {
	active[n] = true
	var items []string
	for _, term := range v.collections[n] {
		items = append(items, v.termText(term, active))
	}
	delete(active, n)
	return "( " + strings.Join(items, " ") + " )"
}

// labelDiffBlankNodes pairs Blank Node labels only when usage paths identify them uniquely.
// Ambiguous anonymous identities get separate labels instead of a positional match.
func labelDiffBlankNodes(a, b *diffView) {
	next := 0
	for _, group := range groupDiffBlankNodesByUsagePath(a, b) {
		if len(group.nodes[0]) <= 1 && len(group.nodes[1]) <= 1 {
			for side, v := range []*diffView{a, b} {
				for _, n := range group.nodes[side] {
					v.labels[n] = fmt.Sprintf("_:c%d", next)
				}
			}
			next++
		} else {
			for side, v := range []*diffView{a, b} {
				for _, n := range group.nodes[side] {
					v.labels[n] = fmt.Sprintf("_:c%d", next)
					next++
				}
			}
		}
	}
}

// rows builds display Triples and counts repeated rows produced by distinct Collections.
func (v *diffView) rows() map[DiffTriple]int {
	rows := map[DiffTriple]int{}
	for _, n := range v.nodes {
		if _, ok := v.collections[n]; ok {
			if !v.inline[n] {
				rows[DiffTriple{Sub: v.nodeText(n), Pred: "<TermCollection>", Obj: v.collectionText(n, map[Node]bool{})}]++
			}
			continue
		}
		_ = n.ForAll(func(_ int, s, p IBNode, o Term) error {
			if s == n {
				rows[DiffTriple{Sub: v.nodeText(s), Pred: v.nodeText(p), Obj: v.termText(o, map[Node]bool{})}]++
			}
			return nil
		})
	}
	return rows
}

// renderDiffViews compares display rows and adds context for changed anonymous Nodes.
func renderDiffViews(a, b *diffView) []DiffTriple {
	labelDiffBlankNodes(a, b)
	oldRows, newRows := a.rows(), b.rows()
	var rows []DiffTriple
	changed := map[string]bool{}
	for row, count := range oldRows {
		if removed := count - newRows[row]; removed > 0 {
			row.Flag = TripleRemoved
			for range removed {
				rows = append(rows, row)
			}
			changed[row.Sub] = true
		}
	}
	for row, count := range newRows {
		if added := count - oldRows[row]; added > 0 {
			row.Flag = TripleAdded
			for range added {
				rows = append(rows, row)
			}
			changed[row.Sub] = true
		}
	}
	// Include unchanged references as context for changed explicit anonymous nodes.
	for row := range oldRows {
		if newRows[row] > 0 && changed[row.Obj] && strings.HasPrefix(row.Obj, "_:") {
			rows = append(rows, row)
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		x, y := rows[i], rows[j]
		if x.Sub != y.Sub {
			return x.Sub < y.Sub
		}
		if x.Pred != y.Pred {
			return x.Pred < y.Pred
		}
		if x.Flag != y.Flag {
			return x.Flag < y.Flag
		}
		return x.Obj < y.Obj
	})
	rows = reorderCollectionsAfterFirstObjectReference(rows)
	var sub, pred string
	for i := range rows {
		s, p := rows[i].Sub, rows[i].Pred
		if i > 0 && s == sub {
			rows[i].Sub = ""
			if p == pred {
				rows[i].Pred = ""
			}
		}
		sub, pred = s, p
	}
	return rows
}
