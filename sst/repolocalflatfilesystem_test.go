// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"testing/fstest"

	"github.com/google/uuid"
	fs "github.com/relab/wrfs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type repositoryProbeFS func(string) (fs.File, error)

func (open repositoryProbeFS) Open(name string) (fs.File, error) { return open(name) }

type repositoryProbeFile struct {
	fs.File
	close func() error
}

func (file repositoryProbeFile) Close() error { return file.close() }

func TestLocalFlatFileSystemDatasetClosesFile(t *testing.T) {
	closeFailure := errors.New("close failed")
	for _, sample := range []struct {
		name     string
		openErr  error
		closeErr error
		wantErr  error
	}{
		{name: "success"},
		{name: "close failure", closeErr: closeFailure, wantErr: closeFailure},
		{name: "missing Dataset", openErr: fs.ErrNotExist, wantErr: ErrDatasetNotFound},
		{name: "open failure", openErr: fs.ErrPermission, wantErr: fs.ErrPermission},
	} {
		t.Run(sample.name, func(t *testing.T) {
			const iri IRI = "urn:sst:dataset-probe"
			rootCloses, datasetCloses := 0, 0
			files := repositoryProbeFS(func(name string) (fs.File, error) {
				if name == "." {
					return repositoryProbeFile{close: func() error {
						rootCloses++
						return nil
					}}, nil
				}
				require.Equal(t, sstFileNameFromIRI(iri), name)
				if sample.openErr != nil {
					return nil, sample.openErr
				}
				return repositoryProbeFile{close: func() error {
					datasetCloses++
					return sample.closeErr
				}}, nil
			})
			repo, err := OpenLocalFlatFileSystemRepository(files)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, repo.Close()) })
			require.Equal(t, 1, rootCloses)
			dataset, err := repo.Dataset(context.Background(), iri)
			if sample.wantErr != nil {
				require.ErrorIs(t, err, sample.wantErr)
				require.Nil(t, dataset)
			} else {
				require.NoError(t, err)
				require.Equal(t, iri, dataset.IRI())
			}
			if sample.openErr == nil {
				require.Equal(t, 1, datasetCloses)
			} else {
				require.Zero(t, datasetCloses)
			}
		})
	}
}

func TestOpenLocalFlatFileSystemRepositoryCloseFailure(t *testing.T) {
	closeFailure := errors.New("root close failed")
	closes := 0
	files := repositoryProbeFS(func(name string) (fs.File, error) {
		require.Equal(t, ".", name)
		return repositoryProbeFile{close: func() error {
			closes++
			return closeFailure
		}}, nil
	})
	repo, err := OpenLocalFlatFileSystemRepository(files)
	require.Equal(t, 1, closes)
	require.ErrorIs(t, err, closeFailure)
	require.Nil(t, repo)
}

func TestGetAllImportsSkipsAlreadyLoadedGraph(t *testing.T) {
	stage := OpenStage(DefaultTriplexMode)
	root := stage.CreateNamedGraph(IRI("urn:uuid:11111111-1111-1111-1111-111111111111")).(*namedGraph)
	imported := stage.CreateNamedGraph(IRI("urn:uuid:22222222-2222-2222-2222-222222222222")).(*namedGraph)
	root.directImports[imported.id] = imported

	alreadyLoaded := map[uuid.UUID]struct{}{root.id: {}, imported.id: {}}
	if err := getAllImportsForLocalFlatFileSystemRepo(fstest.MapFS{}, root, stage, alreadyLoaded); err != nil {
		t.Fatalf("getAllImportsForLocalFlatFileSystemRepo() error = %v, want already-loaded import to be skipped", err)
	}
}

func Test_localFlatSstFileRepo_CommitPanic(t *testing.T) {
	repo, err := OpenLocalFlatFileSystemRepository(fs.DirFS("../vocabularies/dict"))
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()

	ds, err := repo.Dataset(context.TODO(), IRI("http://ontology.semanticstep.net/lci"))
	if err != nil {
		t.Fatal(err)
	}

	st, err := ds.CheckoutBranch(context.TODO(), DefaultBranch, DefaultTriplexMode)
	if err != nil {
		t.Fatal(err)
	}

	ng := st.NamedGraphs()[0]

	ng.CreateIRINode("", lciPerson)

	_, _, err = st.Commit(context.TODO(), "test commit", DefaultBranch)
	assert.Contains(t, err.Error(), "Commit not supported")
}

func Test_localFlatSstFileRepo(t *testing.T) {
	repo, err := OpenLocalFlatFileSystemRepository(fs.DirFS("../vocabularies/dict"))
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()

	datasetIRIs, err := repo.Datasets(context.TODO())
	if err != nil {
		t.Fatal(err)
	}
	assert.Equal(t, len(datasetIRIs), 15)

	for key, val := range datasetIRIs {
		fmt.Println(key, val)
	}

	ds, err := repo.Dataset(context.TODO(), IRI("http://ontology.semanticstep.net/rep"))
	if err != nil {
		t.Fatal(err)
	}

	st, err := ds.CheckoutBranch(context.TODO(), DefaultBranch, DefaultTriplexMode)
	if err != nil {
		t.Fatal(err)
	}

	fmt.Println("local NamedGraphs:")
	for key, val := range st.NamedGraphs() {
		fmt.Println(key, val.IRI())
	}
	assert.Equal(t, 3, len(st.NamedGraphs()))

	fmt.Println("referenced NamedGraphs :")
	for key, val := range st.ReferencedGraphs() {
		fmt.Println(key, val.IRI())
	}
	assert.Equal(t, 6, len(st.ReferencedGraphs()))
}
