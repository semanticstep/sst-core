// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"testing"

	"github.com/semanticstep/sst-core/bboltproto"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// An incomplete revision closure streamed by the server must fail the
// traversal with the precise missing revision instead of a misleading
// "named graph not found" at FS resolution (#1498).
func Test_collectNamedGraphsFromRevision_MissingRevisionErrors(t *testing.T) {
	rootID := uuid.Must(uuid.NewRandom())
	importID := uuid.Must(uuid.NewRandom())
	rootNGHash := Hash{0x01}
	importDSHash := Hash{0x02}
	rootDSHash := Hash{0x03}

	state := &remoteCheckoutState{
		datasetRevisions: map[Hash]*bboltproto.DatasetRevision{
			rootDSHash: {
				Hash:                  rootDSHash[:],
				DefaultNamedGraphHash: rootNGHash[:],
				ImportedDatasets: []*bboltproto.DatasetRevision_Import{
					{DatasetUuid: importID[:], DatasetHash: importDSHash[:]},
				},
			},
		},
		datasetToDefaultGraph: map[uuid.UUID]Hash{},
		datasetToRevision:     map[uuid.UUID]Hash{},
	}

	err := state.collectNamedGraphsFromRevision(rootID, rootDSHash)
	require.Error(t, err)
	require.Contains(t, err.Error(), importDSHash.String())
	require.Contains(t, err.Error(), importID.String())
}

// A complete revision closure registers the root and every (transitively)
// imported dataset with its default graph hash and revision hash (#1498).
func Test_collectNamedGraphsFromRevision_RegistersClosure(t *testing.T) {
	rootID := uuid.Must(uuid.NewRandom())
	importID := uuid.Must(uuid.NewRandom())
	transitiveID := uuid.Must(uuid.NewRandom())
	rootNGHash := Hash{0x01}
	importNGHash := Hash{0x02}
	transitiveNGHash := Hash{0x03}
	rootDSHash := Hash{0x11}
	importDSHash := Hash{0x12}
	transitiveDSHash := Hash{0x13}

	state := &remoteCheckoutState{
		datasetRevisions: map[Hash]*bboltproto.DatasetRevision{
			rootDSHash: {
				Hash:                  rootDSHash[:],
				DefaultNamedGraphHash: rootNGHash[:],
				ImportedDatasets: []*bboltproto.DatasetRevision_Import{
					{DatasetUuid: importID[:], DatasetHash: importDSHash[:]},
				},
			},
			importDSHash: {
				Hash:                  importDSHash[:],
				DefaultNamedGraphHash: importNGHash[:],
				ImportedDatasets: []*bboltproto.DatasetRevision_Import{
					{DatasetUuid: transitiveID[:], DatasetHash: transitiveDSHash[:]},
				},
			},
			transitiveDSHash: {
				Hash:                  transitiveDSHash[:],
				DefaultNamedGraphHash: transitiveNGHash[:],
			},
		},
		datasetToDefaultGraph: map[uuid.UUID]Hash{},
		datasetToRevision:     map[uuid.UUID]Hash{},
	}

	err := state.collectNamedGraphsFromRevision(rootID, rootDSHash)
	require.NoError(t, err)

	require.Equal(t, rootNGHash, state.datasetToDefaultGraph[rootID])
	require.Equal(t, importNGHash, state.datasetToDefaultGraph[importID])
	require.Equal(t, transitiveNGHash, state.datasetToDefaultGraph[transitiveID])
	require.Equal(t, rootDSHash, state.datasetToRevision[rootID])
	require.Equal(t, importDSHash, state.datasetToRevision[importID])
	require.Equal(t, transitiveDSHash, state.datasetToRevision[transitiveID])
}
