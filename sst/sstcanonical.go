// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"hash"
	"io"
	"runtime"
	"runtime/debug"
	"slices"
	"sort"
	"sync"

	"go.uber.org/zap"
)

var errNotCanonicalSst = errors.New("SST content differs from what SstWrite writes")

// canonicalSstChecker is an io.Writer that fails as soon as what is written departs from want.
type canonicalSstChecker struct {
	want []byte
	err  error
}

func (c *canonicalSstChecker) Write(p []byte) (int, error) {
	if c.err == nil && !bytes.HasPrefix(c.want, p) {
		c.err = errNotCanonicalSst
	}
	if c.err != nil {
		return 0, c.err
	}
	c.want = c.want[len(p):]
	return len(p), nil
}

// sstContentIsCanonical reports whether SstWrite writes g back as content, which sstRead read g from as gc.
func sstContentIsCanonical(g *namedGraph, gc *graphReadingContext, content []byte) (canonical bool) {
	defer func() {
		if p := recover(); p != nil {
			logCanonicalCheckPanic(p)
			canonical = false
		}
	}()
	return checkCanonicalSst(g, gc, content) == nil
}

// logCanonicalCheckPanic logs a panic other than the check's own refusal, which would otherwise only cost speed.
func logCanonicalCheckPanic(p any) {
	if p != errNotCanonicalSst {
		GlobalLogger.Error("checking received SST content panicked", zap.Any("panic", p), zap.ByteString("stack", debug.Stack()))
	}
}

// checkCanonicalSst writes g as SstWrite does, but in the order gc read it, and fails where content differs
// or where that order is not the one SstWrite sorts into.
func checkCanonicalSst(g *namedGraph, gc *graphReadingContext, content []byte) error {
	allocated := func(n *ibNode) int { return int(n.readTriplexLimit - n.triplexStart) }
	if len(gc.sortedImportedGraphs) != len(g.directImports) || len(gc.sortedNodes) != len(g.stringNodes)+len(g.uuidNodes) {
		return errNotCanonicalSst
	}
	d := sstDictionary{iri: g.IRI().String(), nodes: gc.sortedNodes, allocated: func(n IBNode) int { return allocated(asIBNode(n)) }}
	for i, imported := range gc.sortedImportedGraphs {
		ig := imported.graph.(*namedGraph)
		if ig == g || i > 0 && gc.sortedImportedGraphs[i-1].graph.ID().String() >= ig.ID().String() {
			return errNotCanonicalSst
		}
		d.imports = append(d.imports, ig.baseIRI)
		d.graphs = append(d.graphs, imported.sortedNodes)
	}
	for i, referenced := range gc.sortedReferencedGraphs {
		rg := referenced.graph.(*namedGraph)
		if rg == g || len(referenced.sortedNodes) == 0 || g.directImports[rg.id] != nil ||
			i > 0 && gc.sortedReferencedGraphs[i-1].graph.IRI().String() >= rg.IRI().String() {
			return errNotCanonicalSst
		}
		d.referenced = append(d.referenced, rg.IRI().String())
		d.graphs = append(d.graphs, referenced.sortedNodes)
	}
	for d.iriNodes < len(gc.sortedNodes) && gc.sortedNodes[d.iriNodes].IsIRINode() {
		d.iriNodes++
	}
	localIndex := nodeIndexByStart{
		starts:    make([]triplexOffset, 0, len(gc.sortedNodes)),
		positions: make([]int32, 0, len(gc.sortedNodes)),
	}
	for i, s := range gc.sortedNodes {
		if i > 0 && i < d.iriNodes && !lessIBNodeThan(nil, gc.sortedNodes[i-1], s) {
			return errNotCanonicalSst
		}
		node := asIBNode(s)
		// SstWrite leaves out a node no Triple names, except the graph's own.
		if allocated(node) == 0 && (i >= d.iriNodes || s.Fragment() != "") {
			return errNotCanonicalSst
		}
		if allocated(node) > 0 {
			localIndex.starts = append(localIndex.starts, node.triplexStart)
			localIndex.positions = append(localIndex.positions, int32(i))
		}
	}
	refIndex := make(map[*ibNode]int)
	var refNodes []*ibNode
	for _, nodes := range d.graphs {
		for i, s := range nodes {
			if i > 0 && nodes[i-1].Fragment() >= s.Fragment() {
				return errNotCanonicalSst
			}
			refIndex[asIBNode(s)] = len(gc.sortedNodes) + len(refNodes)
			refNodes = append(refNodes, asIBNode(s))
		}
	}
	w := &canonicalSstChecker{want: content}
	var buf varintBufT
	if err := writeSstDictionary(&d, &buf, w); err != nil {
		return err
	}

	// Nodes write independently, so shards hash what they write; the content each covers is known once all are done.
	type shard struct {
		written countingHash
		refUses []int // Each Triple naming a referenced node, which SstWrite allocates a Triplex for.
		err     error
	}
	shards := make([]shard, min(min(8, runtime.GOMAXPROCS(0)), 1+len(gc.sortedNodes)/4096))
	var wg sync.WaitGroup
	for k := range shards {
		wg.Go(func() {
			sh := &shards[k]
			defer func() {
				if p := recover(); p != nil {
					logCanonicalCheckPanic(p)
					sh.err = errNotCanonicalSst
				}
			}()
			sh.refUses = make([]int, len(refNodes))
			sh.written.Hash = sha256.New()
			from, to := k*len(gc.sortedNodes)/len(shards), (k+1)*len(gc.sortedNodes)/len(shards)
			sh.err = checkCanonicalNodeTriples(g, gc.sortedNodes, from, to, &localIndex, refIndex, gc.nodeCount, sh.refUses, &sh.written)
		})
	}
	wg.Wait()
	refUses := make([]int, len(refNodes))
	rest := w.want
	for k := range shards {
		if shards[k].err != nil {
			return shards[k].err
		}
		if shards[k].written.n > len(rest) {
			return errNotCanonicalSst
		}
		rest = rest[shards[k].written.n:]
		for i, n := range shards[k].refUses {
			refUses[i] += n
		}
	}
	if len(rest) != 0 {
		return errNotCanonicalSst
	}
	matches := make([]bool, len(shards))
	rest = w.want
	for k := range shards {
		part := rest[:shards[k].written.n]
		rest = rest[len(part):]
		wg.Go(func() { matches[k] = sha256.Sum256(part) == [sha256.Size]byte(shards[k].written.Sum(nil)) })
	}
	wg.Wait()
	if slices.Contains(matches, false) {
		return errNotCanonicalSst
	}
	for i, n := range refNodes {
		if refUses[i] == 0 || refUses[i] != allocated(n) {
			return errNotCanonicalSst
		}
	}
	return nil
}

// checkCanonicalNodeTriples writes the content of nodes[from:to] as SstWrite does to w, counting refUses.
func checkCanonicalNodeTriples(
	g *namedGraph, nodes []IBNode, from, to int, localIndex *nodeIndexByStart, refIndex map[*ibNode]int, nodeCount uint, refUses []int, w io.Writer,
) error {
	firstRef := len(nodes)
	var lastRef *ibNode
	var lastRefIndex int
	index := func(n *ibNode) int {
		if n.ng == g {
			i := localIndex.position(n.triplexStart)
			if i < 0 || asIBNode(nodes[i]) != n {
				panic(errNotCanonicalSst)
			}
			return i
		}
		if n != lastRef {
			i, ok := refIndex[n]
			if !ok {
				panic(errNotCanonicalSst)
			}
			lastRef, lastRefIndex = n, i
		}
		return lastRefIndex
	}
	var buf varintBufT
	var subjects []triplex
	for _, s := range nodes[from:to] {
		node := asIBNode(s)
		// A local node holds one Triplex for each Triple naming it, as SstWrite allocates.
		if node.triplexEnd != node.readTriplexLimit {
			return errNotCanonicalSst
		}
		subjects = subjects[:0]
		var sc ibNodeWriteCounts
		for at := node.triplexStart; at < node.triplexEnd; at++ {
			tx := g.triplexStorage[at]
			if tx.p == nil || triplexKindAtAbs(g, at) != subjectTriplexKind {
				continue
			}
			subjects = append(subjects, tx)
			countSubjectTriplex(&sc, tx)
			if tx.p.ng != g {
				refUses[index(tx.p)-firstRef]++
			}
			if isResourceTypeIBNode(tx.t) && tx.t.asIBNode().ng != g {
				refUses[index(tx.t.asIBNode())-firstRef]++
			}
		}
		less := triplexComparator(subjects)
		sort.SliceStable(subjects, less)
		// The reader keeps a Triple listed twice, and SstWrite writes it twice; members compare equal by design.
		for j := sc.termCollectionMemberCount + 1; j < len(subjects); j++ {
			if !less(j-1, j) && !less(j, j-1) {
				return errNotCanonicalSst
			}
		}
		if err := writeNodeTriples(node, subjects, sc, index, nodeCount, &buf, w); err != nil {
			return err
		}
	}
	return nil
}

// nodeIndexByStart finds the dictionary position of a node holding a Triplex, as any node a Triple names does, by its triplexStart.
type nodeIndexByStart struct {
	starts    []triplexOffset
	positions []int32
}

func (x *nodeIndexByStart) position(start triplexOffset) int {
	i, found := slices.BinarySearch(x.starts, start)
	if !found {
		return -1
	}
	return int(x.positions[i])
}

// countingHash is a hash.Hash that also counts what it is written.
type countingHash struct {
	hash.Hash
	n int
}

func (c *countingHash) Write(p []byte) (int, error) {
	c.n += len(p)
	return c.Hash.Write(p)
}
