// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"errors"

	"github.com/google/uuid"
)

// ErrImportsNotCheckedOut is returned by Stage.Commit for a Stage that was checked out
// [WithoutImports]: the DatasetRevision it would write needs the content of every import.
var ErrImportsNotCheckedOut = errors.New("stage was checked out without its imports and cannot be committed")

type checkoutOptions struct {
	withoutImports bool
}

// CheckoutOption is a function that modifies how a Dataset is checked out.
type CheckoutOption func(*checkoutOptions)

func newCheckoutOptions(opts []CheckoutOption) checkoutOptions {
	var o checkoutOptions
	for _, opt := range opts {
		opt(&o)
	}
	return o
}

// WithoutImports checks out a Dataset's own NamedGraph without reading the content of the
// NamedGraphs it imports, directly or indirectly.
//
// Each such import is a referenced NamedGraph, as if only pointed at, but it carries what
// the stored DatasetRevisions record without reading NamedGraph content: Info() reports its
// checked-out Commits, NamedGraphRevision and DatasetRevision, and DirectImports() returns its
// own imports, so the import tree of the checkout is complete.
//
// A Stage checked out this way cannot be committed: Commit returns [ErrImportsNotCheckedOut].
//
// The option is a hint. The local full and remote stores honour it; other local stores and
// [Repository.CheckoutCommit] read the imports as without it. A remote server that predates it
// sends the imports' content anyway, which the checkout then leaves unread.
func WithoutImports() CheckoutOption {
	return func(o *checkoutOptions) {
		o.withoutImports = true
	}
}

// omittedImport is what the stored revisions record of an import a checkout WithoutImports leaves unread.
type omittedImport struct {
	ngRevision, dsRevision Hash
	commits                []Hash
	imports                []uuid.UUID // its direct imports
}

// addOmittedImports adds each of imports as a referenced NamedGraph carrying what is recorded of it,
// linked to root, which imports rootImports directly, and to each other as recorded.
func (st *stage) addOmittedImports(root *namedGraph, rootImports []uuid.UUID, imports map[uuid.UUID]omittedImport) {
	graphs := make(map[uuid.UUID]*namedGraph, len(imports)+1)
	for id, imported := range imports {
		g := st.referencedGraphByURI(id.URN())
		g.flags.omittedImport = true
		g.checkedOutCommits = imported.commits
		g.checkedOutDSRevisions = []Hash{imported.dsRevision}
		g.checkedOutNGRevisions = []Hash{imported.ngRevision}
		graphs[id] = g
	}
	link := func(from *namedGraph, to []uuid.UUID) {
		for _, id := range to {
			if g := graphs[id]; g != nil && g != from {
				from.directImports[id] = g
				g.isImportedBy[from.id] = from
			}
		}
	}
	link(root, rootImports)
	for id, imported := range imports {
		link(graphs[id], imported.imports)
	}
}
