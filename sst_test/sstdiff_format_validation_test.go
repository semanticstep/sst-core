// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"testing"

	"github.com/semanticstep/sst-core/sst"
	"github.com/semanticstep/sst-core/vocabularies/lci"
	"github.com/stretchr/testify/require"
)

// TestSstDiffReadRejectsInvalidDirectionalPayload verifies payload validation after a valid envelope checksum.
func TestSstDiffReadRejectsInvalidDirectionalPayload(t *testing.T) {
	from := reversibleDiffFile(t, "urn:uuid:8ef917db-e196-4744-8649-3fb873ebdd95", func(sst.NamedGraph) {})
	to := reversibleDiffFile(t, "urn:uuid:8ef917db-e196-4744-8649-3fb873ebdd95", func(g sst.NamedGraph) {
		g.CreateIRINode("Added", lci.Person)
	})
	var output bytes.Buffer
	_, err := sst.SstDiffWrite(diffTestReader(from), diffTestReader(to), &output, false)
	require.NoError(t, err)

	data := append([]byte(nil), output.Bytes()...)
	const magic = "SST-DIFF-1.0\x00"
	offset := len(magic) + 2*sha256.Size
	forwardSize, width := binary.Uvarint(data[offset:])
	require.Positive(t, width)
	offset += width
	require.Positive(t, forwardSize)
	for i := range int(forwardSize) {
		data[offset+i] = 0x80
	}
	checksum := sha256.Sum256(data[:len(data)-sha256.Size])
	copy(data[len(data)-sha256.Size:], checksum[:])

	graph, rows, err := sst.SstDiffRead(sst.DefaultTriplexMode, diffTestReader(from), diffTestReader(data), true, true)
	require.Error(t, err)
	require.Nil(t, graph)
	require.Nil(t, rows)
}

// TestSstDiffReadChecksResultFingerprint rejects a valid payload when its
// claimed target fingerprint disagrees with the reconstructed SST bytes.
func TestSstDiffReadChecksResultFingerprint(t *testing.T) {
	from := reversibleDiffFile(t, "urn:uuid:8ef917db-e196-4744-8649-3fb873ebdd95", func(sst.NamedGraph) {})
	to := reversibleDiffFile(t, "urn:uuid:8ef917db-e196-4744-8649-3fb873ebdd95", func(g sst.NamedGraph) {
		g.CreateIRINode("Added", lci.Person)
	})
	var output bytes.Buffer
	_, err := sst.SstDiffWrite(diffTestReader(from), diffTestReader(to), &output, false)
	require.NoError(t, err)

	data := append([]byte(nil), output.Bytes()...)
	const magic = "SST-DIFF-1.0\x00"
	data[len(magic)+sha256.Size] ^= 1 // Change only the claimed target hash.
	checksum := sha256.Sum256(data[:len(data)-sha256.Size])
	copy(data[len(data)-sha256.Size:], checksum[:])

	graph, rows, err := sst.SstDiffRead(sst.DefaultTriplexMode, diffTestReader(from), diffTestReader(data), true, true)
	require.ErrorIs(t, err, sst.ErrInvalidDiff)
	require.Nil(t, graph)
	require.Nil(t, rows)
}
