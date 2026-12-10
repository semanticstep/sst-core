// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

const sstDiffMagic = "SST-DIFF-1.0\x00"

var (
	ErrDiffBaseMismatch = errors.New("SST Diff base fingerprint mismatch")
	ErrInvalidDiff      = errors.New("invalid SST Diff file")
)

// SstDiffWrite writes a versioned, reversible difference from sstFile1 to sstFile2.
// The file contains fingerprints and both directional SST deltas. This preserves
// the legacy delta codec without treating positional anonymous node indexes as
// persistent identities. Inputs and deltas are buffered in memory.
// Inputs must use the current Collection Literal slot encoding.
// SstWriteDiff remains available for callers requiring the legacy wire format.
func SstDiffWrite(sstFile1, sstFile2 *bufio.Reader, sstDiffFile io.Writer, returnDiffTriples bool) (rows []DiffTriple, err error) {
	defer diffRecover(&err)
	if sstFile1 == nil || sstFile2 == nil || sstDiffFile == nil {
		return nil, wrapError(fmt.Errorf("%w: missing reader or writer", ErrInvalidDiff))
	}
	// Buffer both snapshots because each one is read when producing both directions.
	from, err := io.ReadAll(sstFile1)
	if err != nil {
		return nil, err
	}
	to, err := io.ReadAll(sstFile2)
	if err != nil {
		return nil, err
	}
	// Build semantic Blank Node anchors before either directional payload is encoded.
	fromView, err := readDiffView(from)
	if err != nil {
		return nil, err
	}
	defer fromView.graph.Stage().Close()
	toView, err := readDiffView(to)
	if err != nil {
		return nil, err
	}
	defer toView.graph.Stage().Close()
	hasBlankNodes := len(fromView.labels)+len(toView.labels) > 0
	var forwardAlignment *diffBlankAlignment
	if hasBlankNodes {
		forwardAlignment = blankNodeAlignment(fromView, toView)
	}
	// Produce independent deltas so the envelope can be applied in either direction.
	var forward, reverse bytes.Buffer
	// Blank Node rows come from the views already loaded above. Do not also
	// allocate positional display indexes that would immediately be discarded.
	rows, err = writeSstDiffPayload(bufio.NewReader(bytes.NewReader(from)), bufio.NewReader(bytes.NewReader(to)), &forward, returnDiffTriples && !hasBlankNodes, nil, forwardAlignment)
	if err != nil {
		return nil, err
	}
	_, err = writeSstDiffPayload(bufio.NewReader(bytes.NewReader(to)), bufio.NewReader(bytes.NewReader(from)), &reverse, false, nil, forwardAlignment.reverse())
	if err != nil {
		return nil, err
	}
	// Replace positional rows when Blank Nodes require snapshot-aware rendering.
	if returnDiffTriples && hasBlankNodes {
		rows = renderDiffViews(fromView, toView)
	}
	// Fingerprints describe the exact input bytes.
	var file bytes.Buffer
	file.WriteString(sstDiffMagic)
	for _, data := range [][]byte{from, to} {
		sum := sha256.Sum256(data)
		file.Write(sum[:])
	}
	var size [binary.MaxVarintLen64]byte
	for _, data := range [][]byte{forward.Bytes(), reverse.Bytes()} {
		n := binary.PutUvarint(size[:], uint64(len(data)))
		file.Write(size[:n])
		file.Write(data)
	}
	// Protect the complete envelope against truncation and accidental corruption.
	checksum := sha256.Sum256(file.Bytes())
	file.Write(checksum[:])
	n, err := sstDiffFile.Write(file.Bytes())
	if err == nil && n != file.Len() {
		err = io.ErrShortWrite
	}
	return rows, err
}

// SstDiffRead applies a reversible SST Diff in a new Stage. With polarity true,
// sstFile must be the original file; with polarity false, it must be the target.
// SST inputs must use current Collection Literal slots and exact base fingerprints.
// Returned DiffTriples describe the actual application direction. The caller owns
// the returned NamedGraph's Stage. On error no NamedGraph is returned.
// Unversioned Diff files are rejected; SstReadDiff is the explicit deprecated reader.
func SstDiffRead(mode TriplexMode, sstFile, sstDiffFile *bufio.Reader, polarity, returnDiffTriples bool) (graph NamedGraph, rows []DiffTriple, err error) {
	// A failed read must not leak the partially constructed Stage.
	defer func() {
		if p := recover(); p != nil {
			err = diffPanicError(p)
		}
		if err != nil {
			if graph != nil {
				graph.Stage().Close()
			}
			graph, rows = nil, nil
		}
	}()
	if !isSupportedTriplexMode(mode) {
		return nil, nil, wrapError(fmt.Errorf("%w: %d", ErrUnsupportedTriplexMode, mode))
	}
	if sstFile == nil {
		return nil, nil, wrapError(ErrMissingBaseFile)
	}
	if sstDiffFile == nil {
		return nil, nil, wrapError(ErrInvalidDiff)
	}
	// Buffer the base and Diff because validation precedes delta application.
	base, err := io.ReadAll(sstFile)
	if err != nil {
		return nil, nil, err
	}
	file, err := io.ReadAll(sstDiffFile)
	if err != nil {
		return nil, nil, err
	}
	patch := file
	var expectedResultHash []byte
	// New files carry two directional payloads, fingerprints, and an envelope checksum.
	if bytes.HasPrefix(file, []byte(sstDiffMagic)) {
		minimum := len(sstDiffMagic) + 3*sha256.Size + 2
		if len(file) < minimum {
			return nil, nil, wrapError(ErrInvalidDiff)
		}
		checksum := sha256.Sum256(file[:len(file)-sha256.Size])
		if !bytes.Equal(checksum[:], file[len(file)-sha256.Size:]) {
			return nil, nil, wrapError(ErrInvalidDiff)
		}
		payload := file[len(sstDiffMagic) : len(file)-sha256.Size]
		fromHash, toHash := payload[:sha256.Size], payload[sha256.Size:2*sha256.Size]
		payload = payload[2*sha256.Size:]
		var directional [2][]byte
		for i := range directional {
			size, n := binary.Uvarint(payload)
			if n <= 0 || size > uint64(len(payload)-n) {
				return nil, nil, wrapError(ErrInvalidDiff)
			}
			payload = payload[n:]
			directional[i], payload = payload[:int(size)], payload[int(size):]
		}
		if len(payload) != 0 {
			return nil, nil, wrapError(ErrInvalidDiff)
		}
		// Select the payload and required base fingerprint for the requested direction.
		expected := fromHash
		expectedResultHash = toHash
		patch = directional[0]
		if !polarity {
			expected, patch = toHash, directional[1]
			expectedResultHash = fromHash
		}
		actual := sha256.Sum256(base)
		if !bytes.Equal(actual[:], expected) {
			return nil, nil, wrapError(ErrDiffBaseMismatch)
		}
	} else {
		return nil, nil, wrapError(ErrInvalidDiff)
	}
	// Use complete indexes for display generation, verify the reconstructed
	// snapshot, then project into the caller's requested mode.
	graph, err = applySstDelta(DefaultTriplexMode, bufio.NewReader(bytes.NewReader(base)), bufio.NewReader(bytes.NewReader(patch)))
	if err != nil {
		return graph, nil, err
	}
	var result bytes.Buffer
	if err = graph.SstWrite(&result); err != nil {
		return graph, nil, err
	}
	if expectedResultHash != nil {
		actual := sha256.Sum256(result.Bytes())
		if !bytes.Equal(actual[:], expectedResultHash) {
			return graph, nil, wrapError(ErrInvalidDiff)
		}
	}
	// Build display rows from complete snapshots only when requested.
	if returnDiffTriples {
		rows, err = diffTriplesForSnapshots(base, result.Bytes())
	}
	// Project the verified complete result into the caller's requested TriplexMode.
	if err == nil && mode != DefaultTriplexMode {
		var projected NamedGraph
		projected, err = SstRead(bufio.NewReader(bytes.NewReader(result.Bytes())), mode)
		if err == nil {
			graph.Stage().Close()
			graph = projected
		}
	}
	return graph, rows, err
}

// diffPanicError wraps a recovered panic as an invalid Diff error.
func diffPanicError(p any) error {
	if err, ok := p.(error); ok {
		return wrapError(fmt.Errorf("%w: %w", ErrInvalidDiff, err))
	}
	return wrapError(fmt.Errorf("%w: %v", ErrInvalidDiff, p))
}

// diffRecover converts a panic into the caller's returned error when deferred.
func diffRecover(err *error) {
	if p := recover(); p != nil {
		*err = diffPanicError(p)
	}
}
