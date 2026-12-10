// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
)

// ErrInvalidSST reports malformed SST content, including unfilled Literal slots.
var ErrInvalidSST = errors.New("invalid SST binary file")

type sstNodeEncoding struct {
	nodeCount     uint
	rdfFirstIndex int
}

func (e sstNodeEncoding) validate(pred, obj uint) error {
	if pred >= e.nodeCount {
		return wrapError(fmt.Errorf("%w: predicate index %d outside dictionary of %d nodes", ErrInvalidSST, pred, e.nodeCount))
	}
	if obj < e.nodeCount {
		return nil
	}
	if obj == e.nodeCount && int(pred) == e.rdfFirstIndex {
		return nil
	}
	return wrapError(fmt.Errorf("%w: object index %d outside dictionary of %d nodes", ErrInvalidSST, obj, e.nodeCount))
}

// The last mapping is a format sentinel, not an extra dictionary node. Mapping
// N_from/N_to to N_combined lets equal Literal slots compare equal even when
// the two snapshots have different dictionary sizes.
func appendSstPlaceholderTranslation(t []originToTranslated, from, to uint) []originToTranslated {
	entry := originToTranslated{original: from, translated: to}
	if len(t) != 0 && t[len(t)-1].original == from {
		t[len(t)-1] = entry
		return t
	}
	return append(t, entry)
}

// Snapshots with Collection Literals or actual rdf:first members need the
// corrected Literal codec. Other inputs keep the deprecated Writer's behavior.
func sstSnapshotNeedsCollectionCodec(data []byte) (bool, error) {
	graph, err := SstRead(bufio.NewReader(bytes.NewReader(data)), SubjectTriplexMode)
	if err != nil {
		return false, err
	}
	defer graph.Stage().Close()
	found := false
	err = graph.ForTermCollection(func(c TermCollection) error {
		c.ForMembers(func(_ int, member Term) {
			if node, ok := member.(IBNode); !ok || node.Is(rdfFirst) {
				found = true
			}
		})
		return nil
	})
	return found, err
}

// Keep one ordered member buffer. A forward-only cursor fills Literal slots as
// values arrive, without a second Literal buffer or any Triplex repair.
// Only the explicit N sentinel denotes a Literal slot.
type sstCollectionReadState struct {
	first       IBNode
	members     []Term
	nextLiteral int
	migration   *legacyCollectionReadState
	err         error
}

func (c *sstCollectionReadState) node(s IBNode, p, o IBNode) {
	if p.Is(rdfFirst) {
		c.first = p
		c.members = append(c.members, o)
		if c.migration != nil && o == nil {
			c.migration.explicitSlots = true
		}
		return
	}
	s.appendUniqueNodeTriple(p, o)
}

func (c *sstCollectionReadState) literal(s IBNode, p IBNode, value Term) {
	if !p.Is(rdfFirst) {
		appendSstLiteral(s, p, value)
		return
	}
	if c.err != nil {
		return
	}
	if c.migration != nil {
		c.migration.literal(c, value)
		return
	}
	// All Node records precede Literal records. Visit each position at most once.
	for c.nextLiteral < len(c.members) {
		i := c.nextLiteral
		c.nextLiteral++
		if c.members[i] == nil {
			c.members[i] = value
			return
		}
	}
	c.err = wrapError(fmt.Errorf("%w: Collection Literal without an explicit position slot; migrate old SST data before reading", ErrInvalidSST))
}

func appendSstLiteral(s IBNode, p IBNode, value Term) {
	switch value := value.(type) {
	case Literal:
		s.appendUniqueLiteralTriple(p, value)
	case LiteralCollection:
		s.appendUniqueLiteralCollectionTriple(p, value)
	}
}

func (c *sstCollectionReadState) finish(s IBNode) error {
	if c.err != nil {
		return c.err
	}
	if s == nil {
		return nil
	}
	if c.migration != nil {
		if err := c.migration.validate(c.members); err != nil {
			return err
		}
	}
	core := asIBNode(s)
	if c.first != nil {
		core.typeOf = &termCollectionResourceType.ibNode
	}
	// Construct final Triplexes in member order only after all Literal values
	// are available. There is no temporary rdf:first Node or nil Triplex to fix.
	for _, member := range c.members {
		switch member := member.(type) {
		case nil:
			return wrapError(fmt.Errorf("%w: unfilled Collection Literal slot", ErrInvalidSST))
		case IBNode:
			s.appendUniqueNodeTriple(c.first, member)
		default:
			appendSstLiteral(s, c.first, member)
		}
	}
	s.extractCollectionMembers()
	return nil
}
