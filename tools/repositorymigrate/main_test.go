// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package repositorymigrate

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	_ "github.com/semanticstep/sst-core/vocabularies/dict"
	"github.com/semanticstep/sst-core/vocabularies/rdfs"
	"github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/mapping"
	"github.com/blevesearch/bleve/v2/search/query"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.etcd.io/bbolt"
)

func TestSnapshotMigration(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	source := filepath.Join(root, "legacy")
	destination := filepath.Join(root, "current")

	repo, err := sst.CreateLocalRepository(source, "source@example.com", "Source", true)
	require.NoError(t, err)
	stage := repo.OpenStage(sst.DefaultTriplexMode)
	stage.CreateNamedGraph(sst.IRI("urn:uuid:02b86c2c-cb39-48c1-a389-27bbba5999d5"))
	_, datasets, err := stage.Commit(context.Background(), "source Snapshot", sst.DefaultBranch)
	require.NoError(t, err)
	require.Len(t, datasets, 1)
	stage.Close()
	require.NoError(t, repo.Close())

	sourceDB := filepath.Join(source, bboltFileName)
	before, err := os.ReadFile(sourceDB)
	require.NoError(t, err)

	var output bytes.Buffer
	err = Run(context.Background(), []string{
		"snapshot",
		"--source", source,
		"--destination", destination,
	}, &output, &output)
	require.NoError(t, err)
	require.Contains(t, output.String(), "Snapshot migration completed successfully")
	require.Contains(t, output.String(), "Storage valid: passed")
	require.Contains(t, output.String(), "API readable:  passed (1 Datasets, 1 Branches, 1 history entries)")
	require.Contains(t, output.String(), "API writable:  passed (temporary-copy Commit")

	after, err := os.ReadFile(sourceDB)
	require.NoError(t, err)
	require.Equal(t, before, after, "migration modified the source database")

	report, err := sst.CheckLocalRepository(context.Background(), destination, sst.RepositoryIntegrityOptions{
		Level: sst.RepositoryIntegrityCore,
	})
	require.NoError(t, err)
	require.True(t, report.Valid)
	require.Equal(t, 1, report.Datasets)
	require.Equal(t, 1, report.NamedGraphRevisions)
}

func TestSnapshotMigrationRejectsExistingDestination(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	sourceDB := filepath.Join(root, "source.db")
	require.NoError(t, os.WriteFile(sourceDB, nil, 0o600))
	destination := filepath.Join(root, "destination")
	require.NoError(t, os.Mkdir(destination, 0o755))

	_, _, err := validatePaths(sourceDB, destination)
	require.ErrorContains(t, err, "destination already exists")
}

func TestSnapshotMigrationDeletedDataset(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root := t.TempDir()
	source, destination := filepath.Join(root, "source"), filepath.Join(root, "destination")
	repo, err := sst.CreateLocalRepository(source, "test@example.com", "test", true)
	require.NoError(t, err)
	stage := repo.OpenStage(sst.DefaultTriplexMode)
	const liveIRI = sst.IRI("urn:uuid:10000000-0000-4000-8000-000000001625")
	const deletedIRI = sst.IRI("urn:uuid:20000000-0000-4000-8000-000000001625")
	stage.CreateNamedGraph(liveIRI)
	deleted := stage.CreateNamedGraph(deletedIRI)
	_, _, err = stage.Commit(ctx, "create", sst.DefaultBranch)
	require.NoError(t, err)
	require.NoError(t, deleted.Delete())
	deletedCommit, _, err := stage.Commit(ctx, "delete", sst.DefaultBranch)
	require.NoError(t, err)
	stage.Close()
	require.NoError(t, repo.Close())
	db, err := bbolt.Open(filepath.Join(source, bboltFileName), 0o600, nil)
	require.NoError(t, err)
	// Historical writers kept the Branch pointing at the deletion Commit.
	require.NoError(t, db.Update(func(tx *bbolt.Tx) error {
		id := uuid.MustParse("20000000-0000-4000-8000-000000001625")
		return tx.Bucket(keyDatasets).Bucket(id[:]).Put(append([]byte{0}, []byte(sst.DefaultBranch)...), deletedCommit[:])
	}))
	require.NoError(t, db.Close())
	before, err := os.ReadFile(filepath.Join(source, bboltFileName))
	require.NoError(t, err)
	var output bytes.Buffer
	require.NoError(t, Run(ctx, []string{"snapshot", "--source", source, "--destination", destination}, &output, &output))
	after, err := os.ReadFile(filepath.Join(source, bboltFileName))
	require.NoError(t, err)
	require.Equal(t, before, after)
	migrated, err := sst.OpenLocalRepository(destination, "test@example.com", "test")
	require.NoError(t, err)
	defer migrated.Close()
	iris, err := migrated.Datasets(ctx)
	require.NoError(t, err)
	require.Equal(t, []sst.IRI{liveIRI}, iris)
	report, err := migrated.CheckIntegrity(ctx, sst.RepositoryIntegrityOptions{})
	require.NoError(t, err)
	require.True(t, report.Valid, "%v", report.Issues)
}

func TestSnapshotMigrationMergesGroupsWithSharedImports(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	source, destination := filepath.Join(root, "legacy"), filepath.Join(root, "current")
	repo, err := sst.CreateLocalRepository(source, "source@example.com", "Source", true)
	require.NoError(t, err)
	stage := repo.OpenStage(sst.DefaultTriplexMode)
	const sharedIRI = sst.IRI("urn:uuid:cfe2ce77-0d56-4ed1-9d5e-fb236503b31f")
	shared := stage.CreateNamedGraph(sharedIRI)
	sharedNode := shared.CreateIRINode("shared")
	sharedNode.AddStatement(rdfs.Label, sst.String("shared label"))
	var iris []sst.IRI
	for i := range 64 {
		iri := sst.IRI(fmt.Sprintf("urn:uuid:1dc854a1-0db4-4a09-925a-%012d", i))
		graph := stage.CreateNamedGraph(iri)
		graph.AddImport(shared)
		graph.CreateIRINode("value").AddStatement(rdfs.SeeAlso, sharedNode)
		iris = append(iris, iri)
	}
	_, _, err = stage.Commit(context.Background(), "grouped Snapshot", sst.DefaultBranch)
	require.NoError(t, err)
	stage.Close()
	require.NoError(t, repo.Close())
	var output bytes.Buffer
	require.NoError(t, Run(context.Background(), []string{"snapshot", "--source", source, "--destination", destination}, &output, &output))
	read, err := sst.OpenLocalRepository(destination, "verification@example.com", "Verification")
	require.NoError(t, err)
	defer read.Close()
	info, err := read.Info(context.Background(), sst.DefaultBranch)
	require.NoError(t, err)
	require.EqualValues(t, 65, info.NumberOfDatasetsInBranch)
	for _, iri := range iris {
		dataset, err := read.Dataset(context.Background(), iri)
		require.NoError(t, err)
		checkout, err := dataset.CheckoutBranch(context.Background(), sst.DefaultBranch, sst.DefaultTriplexMode)
		require.NoError(t, err)
		graph := checkout.NamedGraph(iri)
		imported := checkout.NamedGraph(sharedIRI)
		require.NotNil(t, imported)
		require.True(t, graph.GetIRINodeByFragment("value").CheckTriple(rdfs.SeeAlso, imported.GetIRINodeByFragment("shared")))
		checkout.Close()
	}
	require.NoError(t, read.RegisterIndexHandler(&sst.SSTDeriveInfo{
		DerivePackageName: "migration-test", DerivePackageVersion: "1",
		DefaultIndexMapping: func() *mapping.IndexMappingImpl { return bleve.NewIndexMapping() },
		DeriveDocuments: func(_ sst.Repository, graph sst.NamedGraph) (string, map[string]interface{}, []query.Query, error) {
			return graph.ID().String(), map[string]interface{}{"graphIRI": graph.IRI().String()}, nil, nil
		},
	}))
	request := bleve.NewSearchRequestOptions(bleve.NewMatchAllQuery(), 65, 0, false)
	request.Fields = []string{"commitHash"}
	indexed, err := read.Bleve().Search(request)
	require.NoError(t, err)
	require.EqualValues(t, 65, indexed.Total)
	for _, hit := range indexed.Hits {
		require.NotEmpty(t, hit.Fields["commitHash"])
	}
}

func TestSnapshotMigrationPreservesDifferentImportedVersions(t *testing.T) {
	for _, importerFirst := range []bool{true, false} {
		t.Run(fmt.Sprint(importerFirst), func(t *testing.T) {
			ctx := context.Background()
			root := t.TempDir()
			source, destination := filepath.Join(root, "source"), filepath.Join(root, "destination")
			repo, err := sst.CreateLocalRepository(source, "source@example.com", "Source", true)
			require.NoError(t, err)
			iris := []sst.IRI{"urn:uuid:10000000-0000-4000-8000-000000001627", "urn:uuid:20000000-0000-4000-8000-000000001627"}
			if !importerFirst {
				iris[0], iris[1] = iris[1], iris[0]
			}
			stage := repo.OpenStage(sst.DefaultTriplexMode)
			importer, shared := stage.CreateNamedGraph(iris[0]), stage.CreateNamedGraph(iris[1])
			shared.CreateIRINode("value").AddStatement(rdfs.Label, sst.String("older"))
			updateIRI := iris[1]
			const middleIRI = sst.IRI("urn:uuid:30000000-0000-4000-8000-000000001627")
			if importerFirst {
				importer.AddImport(shared)
			} else {
				// The middle graph's own SST stays unchanged while its Dataset
				// revision moves to a newer transitive import. The outer Dataset
				// must retain the older context for that same middle graph.
				middle := stage.CreateNamedGraph(middleIRI)
				importer.AddImport(middle)
				middle.AddImport(shared)
				updateIRI = middleIRI
			}
			_, _, err = stage.Commit(ctx, "original shared state", sst.DefaultBranch)
			require.NoError(t, err)
			stage.Close()
			dataset, err := repo.Dataset(ctx, updateIRI)
			require.NoError(t, err)
			updated, err := dataset.CheckoutBranch(ctx, sst.DefaultBranch, sst.DefaultTriplexMode)
			require.NoError(t, err)
			updated.NamedGraph(iris[1]).GetIRINodeByFragment("value").AddStatement(rdfs.Label, sst.String("newer"))
			_, _, err = updated.Commit(ctx, "shared Branch moves independently", sst.DefaultBranch)
			require.NoError(t, err)
			updated.Close()
			require.NoError(t, repo.Close())
			db, err := bbolt.Open(filepath.Join(source, bboltFileName), 0o600, nil)
			require.NoError(t, err)
			require.NoError(t, db.Update(func(tx *bbolt.Tx) error {
				bucket, err := tx.CreateBucketIfNotExists([]byte("dl"))
				if err != nil {
					return err
				}
				return bucket.Put([]byte("legacy"), []byte("old history"))
			}))
			require.NoError(t, db.Close())
			before, err := os.ReadFile(filepath.Join(source, bboltFileName))
			require.NoError(t, err)
			plan, err := PlanSnapshotUpgrade(ctx, source, sst.DefaultBranch)
			require.NoError(t, err)
			require.Empty(t, plan.Conflicts, "different Dataset contexts need no global revision choice")
			args := []string{"snapshot", "--source", source, "--destination", destination}
			if !importerFirst {
				args = []string{"upgrade", "start", "--local", source, "--allow-snapshot", "--destination", destination}
			}
			var output bytes.Buffer
			require.NoError(t, Run(ctx, args, &output, &output))
			after, err := os.ReadFile(filepath.Join(source, bboltFileName))
			require.NoError(t, err)
			require.Equal(t, before, after)
			migrated, err := sst.OpenLocalRepository(destination, "verification@example.com", "Verification")
			require.NoError(t, err)
			defer migrated.Close()
			checkIRIs := append([]sst.IRI(nil), iris...)
			if !importerFirst {
				checkIRIs = append(checkIRIs, middleIRI)
			}
			for _, iri := range checkIRIs {
				dataset, err := migrated.Dataset(ctx, iri)
				require.NoError(t, err)
				checkout, err := dataset.CheckoutBranch(ctx, sst.DefaultBranch, sst.DefaultTriplexMode)
				require.NoError(t, err)
				node := checkout.NamedGraph(iris[1]).GetIRINodeByFragment("value")
				require.True(t, node.CheckTriple(rdfs.Label, sst.String("older")))
				require.Equal(t, iri != iris[0], node.CheckTriple(rdfs.Label, sst.String("newer")))
				checkout.Close()
			}
			report, err := migrated.CheckIntegrity(ctx, sst.RepositoryIntegrityOptions{})
			require.NoError(t, err)
			require.True(t, report.Valid, "%v", report.Issues)
			expectedRevisions := 3
			if !importerFirst {
				expectedRevisions = 4
			}
			require.Equal(t, expectedRevisions, report.NamedGraphRevisions)
		})
	}
}

func TestNamedGraphRevisionConflictErrorExplainsDatasetsAndConstraint(t *testing.T) {
	t.Parallel()

	firstDataset := uuid.MustParse("03431413-2c10-4be9-b144-30d4d91343c1")
	secondDataset := uuid.MustParse("5aab126b-70ad-4b9f-accf-5121bd60779f")
	firstHash := sst.BytesToHash(bytes.Repeat([]byte{1}, 32))
	secondHash := sst.BytesToHash(bytes.Repeat([]byte{2}, 32))
	err := namedGraphRevisionConflictError(
		sst.IRI("urn:uuid:aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"),
		legacyNamedGraph{hash: firstHash, sources: []namedGraphSource{{
			DatasetID: firstDataset, DatasetIRI: sst.IRI(firstDataset.URN()), Relation: "default NamedGraph",
		}}},
		legacyNamedGraph{hash: secondHash, sources: []namedGraphSource{{
			DatasetID: secondDataset, DatasetIRI: sst.IRI(secondDataset.URN()), Relation: "imported/referenced NamedGraph",
		}}},
	)

	require.ErrorContains(t, err, "conflicting revisions")
	require.ErrorContains(t, err, firstHash.String())
	require.ErrorContains(t, err, secondHash.String())
	require.ErrorContains(t, err, firstDataset.String())
	require.ErrorContains(t, err, secondDataset.String())
	require.ErrorContains(t, err, "A Stage can contain only one revision")
}

func TestRevisionSelectionsParseNamedGraphIRIAndHash(t *testing.T) {
	t.Parallel()

	iri := sst.IRI("urn:uuid:aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa")
	hash := sst.BytesToHash(bytes.Repeat([]byte{7}, 32))
	selections := revisionSelections{}
	require.NoError(t, selections.Set(iri.String()+"="+hash.String()))
	require.Equal(t, hash, selections[iri])
	require.Error(t, selections.Set("missing-separator"))
}

func TestReadLegacyNamedGraphFallsBackToCurrentFormat(t *testing.T) {
	t.Parallel()

	iri := sst.IRI("urn:uuid:26c53654-86ce-4fe6-a7b8-f537ca6806d4")
	stage := sst.OpenStage(sst.DefaultTriplexMode)
	graph := stage.CreateNamedGraph(iri)
	graph.CreateIRINode("value").AddStatement(rdfs.Label, sst.Double(3.14))
	var encoded bytes.Buffer
	require.NoError(t, graph.SstWrite(&encoded))
	stage.Close()

	_, legacyErr := readNamedGraph(encoded.Bytes(), sst.SstReadOld)
	require.Error(t, legacyErr)
	read, err := readLegacyNamedGraph(legacyNamedGraph{data: encoded.Bytes()})
	require.NoError(t, err)
	require.Equal(t, iri, read.IRI())
	read.Stage().Close()
}

func TestReadLegacyNamedGraphRebuildsUndercountedReciprocalTriplexes(t *testing.T) {
	t.Parallel()

	iri := sst.IRI("urn:uuid:18365f87-d75b-47bd-9be9-ddce0e88100b")
	stage := sst.OpenStage(sst.DefaultTriplexMode)
	graph := stage.CreateNamedGraph(iri)
	graph.CreateIRINode("first").AddStatement(rdfs.Label, sst.String("first label"))
	graph.CreateIRINode("second").AddStatement(rdfs.Label, sst.String("second label"))
	var encoded bytes.Buffer
	require.NoError(t, graph.SstWrite(&encoded))
	stage.Close()
	data := encoded.Bytes()
	r := bytes.NewReader(data[8:])
	readUint := func() uint64 {
		v, err := binary.ReadUvarint(r)
		require.NoError(t, err)
		return v
	}
	readString := func() string {
		b := make([]byte, readUint())
		_, err := r.Read(b)
		require.NoError(t, err)
		return string(b)
	}
	readString() // Main NamedGraph IRI.
	var external []string
	for range readUint() {
		external = append(external, readString())
	}
	for range readUint() {
		external = append(external, readString())
	}
	nodes, blanks := readUint(), readUint()
	for range nodes {
		readString()
		readUint()
	}
	for range blanks {
		readUint()
	}
	changed := false
	for _, graphIRI := range external {
		for range readUint() {
			fragment := readString()
			offset := len(data) - r.Len()
			allocation := readUint()
			if graphIRI == "http://www.w3.org/2000/01/rdf-schema" && fragment == "label" {
				require.Equal(t, uint64(2), allocation)
				data[offset] = 0
				changed = true
			}
		}
	}
	require.True(t, changed)
	_, err := readNamedGraphInMode(data, sst.SstRead, sst.DefaultTriplexMode)
	require.ErrorContains(t, err, "node allocation overflow")
	read, err := readLegacyNamedGraph(legacyNamedGraph{data: data})
	require.NoError(t, err)
	defer read.Stage().Close()
	require.True(t, read.GetIRINodeByFragment("first").CheckTriple(rdfs.Label, sst.String("first label")))
	require.True(t, read.GetIRINodeByFragment("second").CheckTriple(rdfs.Label, sst.String("second label")))
	referenced := read.Stage().ReferencedGraph(sst.IRI("http://www.w3.org/2000/01/rdf-schema"))
	require.NotNil(t, referenced)
	require.Equal(t, 2, referenced.GetIRINodeByFragment("label").TripleCount())
	var repaired bytes.Buffer
	require.NoError(t, read.SstWrite(&repaired))
	verified, err := sst.SstRead(bufio.NewReader(bytes.NewReader(repaired.Bytes())), sst.DefaultTriplexMode)
	require.NoError(t, err)
	verified.Stage().Close()
}

func TestCompareNamedGraphRevisionsReportsTripleDifferences(t *testing.T) {
	t.Parallel()

	iri := sst.IRI("urn:uuid:42d32f3d-91bd-40c2-8590-3aacd52814b4")
	firstStage := sst.OpenStage(sst.DefaultTriplexMode)
	firstGraph := firstStage.CreateNamedGraph(iri)
	firstGraph.CreateIRINode("value").AddStatement(rdfs.Label, sst.String("before"))
	secondStage := sst.OpenStage(sst.DefaultTriplexMode)
	secondGraph := secondStage.CreateNamedGraph(iri)
	secondGraph.CreateIRINode("value").AddStatement(rdfs.Label, sst.String("after"))
	t.Cleanup(func() {
		firstStage.Close()
		secondStage.Close()
	})

	firstHash := sst.BytesToHash(bytes.Repeat([]byte{3}, 32))
	secondHash := sst.BytesToHash(bytes.Repeat([]byte{4}, 32))
	comparison, err := compareNamedGraphRevisions(
		analyzedNamedGraphRevision{entry: legacyNamedGraph{hash: firstHash}, graph: firstGraph},
		analyzedNamedGraphRevision{entry: legacyNamedGraph{hash: secondHash}, graph: secondGraph},
	)
	require.NoError(t, err)
	require.Equal(t, firstHash.String(), comparison.ComparedTo)
	require.Positive(t, comparison.Added)
	require.Positive(t, comparison.Removed)
	require.NotEmpty(t, comparison.Samples)
}
