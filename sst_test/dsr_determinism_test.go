// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst_test

import (
	"crypto/sha256"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/vocabularies/rdf"
	"github.com/semanticstep/sst-core/vocabularies/rep"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Regression tests for Redmine #1491: the DatasetRevision hash must be
// deterministic for datasets with two or more imports. The canonical recipe
// is sha256(default NG revision || imported NG revisions sorted by NG UUID).

var (
	dsrNgAIRI = sst.IRI("urn:uuid:c1efcf54-3e8e-4cc7-a7d1-82a9f613a501")
	dsrNgBIRI = sst.IRI("urn:uuid:c1efcf54-3e8e-4cc7-a7d1-82a9f613a502")
	dsrNgDIRI = sst.IRI("urn:uuid:c1efcf54-3e8e-4cc7-a7d1-82a9f613a503")
	dsrNgEIRI = sst.IRI("urn:uuid:c1efcf54-3e8e-4cc7-a7d1-82a9f613a504")
)

// commitImportDataset builds a fresh repository with datasets A and B, a
// dataset D importing them in the given order, and a dataset E importing only
// A. It commits and returns the DatasetRevisions and the default
// NamedGraphRevisions of D and E plus the NamedGraphRevisions of A and B.
func commitImportDataset(t *testing.T, importOrder []sst.IRI) (dsRevD, dsRevE, ngRevD, ngRevE, ngRevA, ngRevB sst.Hash) {
	t.Helper()
	repo, ctx := openLocalRepo(t)

	st := repo.OpenStage(sst.DefaultTriplexMode)
	ngA := st.CreateNamedGraph(dsrNgAIRI)
	ngA.CreateIRINode("a").AddStatement(rdf.Type, rep.SchematicPort)
	ngB := st.CreateNamedGraph(dsrNgBIRI)
	ngB.CreateIRINode("b").AddStatement(rdf.Type, rep.SchematicPort)
	ngD := st.CreateNamedGraph(dsrNgDIRI)
	ngD.CreateIRINode("d").AddStatement(rdf.Type, rep.SchematicPort)
	ngE := st.CreateNamedGraph(dsrNgEIRI)
	ngE.CreateIRINode("e").AddStatement(rdf.Type, rep.SchematicPort)

	for _, iri := range importOrder {
		require.NoError(t, ngD.AddImport(st.NamedGraph(iri)))
	}
	require.NoError(t, ngE.AddImport(ngA))

	commit, _, err := st.Commit(ctx, "multi-import commit", sst.DefaultBranch)
	require.NoError(t, err)

	details, err := repo.CommitDetails(ctx, []sst.Hash{commit})
	require.NoError(t, err)
	require.Len(t, details, 1)

	return details[0].DatasetRevisions[dsrNgDIRI],
		details[0].DatasetRevisions[dsrNgEIRI],
		details[0].NamedGraphRevisions[dsrNgDIRI],
		details[0].NamedGraphRevisions[dsrNgEIRI],
		details[0].NamedGraphRevisions[dsrNgAIRI],
		details[0].NamedGraphRevisions[dsrNgBIRI]
}

func Test_localRepository_DatasetRevisionDeterministicAcrossRepositories(t *testing.T) {
	dsRevD1, dsRevE1, ngRevD1, ngRevE1, ngRevA1, ngRevB1 := commitImportDataset(t, []sst.IRI{dsrNgAIRI, dsrNgBIRI})
	dsRevD2, dsRevE2, ngRevD2, ngRevE2, ngRevA2, ngRevB2 := commitImportDataset(t, []sst.IRI{dsrNgAIRI, dsrNgBIRI})

	assert.Equal(t, ngRevA1, ngRevA2, "identical content must yield identical NG revision (A)")
	assert.Equal(t, ngRevB1, ngRevB2, "identical content must yield identical NG revision (B)")
	assert.Equal(t, ngRevD1, ngRevD2, "identical content must yield identical NG revision (D)")
	assert.Equal(t, ngRevE1, ngRevE2, "identical content must yield identical NG revision (E)")
	assert.Equal(t, dsRevD1, dsRevD2, "identical multi-import dataset must yield identical DatasetRevision (#1491)")
	assert.Equal(t, dsRevE1, dsRevE2, "identical single-import dataset must yield identical DatasetRevision")
}

func Test_localRepository_DatasetRevisionImportOrderInvariant(t *testing.T) {
	dsRevD1, _, _, _, _, _ := commitImportDataset(t, []sst.IRI{dsrNgAIRI, dsrNgBIRI})
	dsRevD2, _, _, _, _, _ := commitImportDataset(t, []sst.IRI{dsrNgBIRI, dsrNgAIRI})

	assert.Equal(t, dsRevD1, dsRevD2,
		"import insertion order must not change the DatasetRevision (#1491)")
}

func Test_localRepository_DatasetRevisionRecipe(t *testing.T) {
	dsRevD, dsRevE, ngRevD, ngRevE, ngRevA, ngRevB := commitImportDataset(t, []sst.IRI{dsrNgAIRI, dsrNgBIRI})

	// dsrNgAIRI sorts before dsrNgBIRI by UUID bytes.
	h := sha256.New()
	h.Write(ngRevD[:])
	h.Write(ngRevA[:])
	h.Write(ngRevB[:])
	assert.Equal(t, sst.BytesToHash(h.Sum(nil)), dsRevD,
		"DatasetRevision must be sha256(default NG revision || imported NG revisions sorted by NG UUID)")

	h1 := sha256.New()
	h1.Write(ngRevE[:])
	h1.Write(ngRevA[:])
	assert.Equal(t, sst.BytesToHash(h1.Sum(nil)), dsRevE,
		"single-import DatasetRevision must follow the same recipe")
}
