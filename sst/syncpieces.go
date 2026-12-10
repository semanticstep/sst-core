// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"bytes"
	"context"
	"errors"
	"io"

	"github.com/semanticstep/sst-core/bboltproto"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// syncPieceSize keeps each sync message well under the 4 MiB client and 10 MiB server receive limits.
const syncPieceSize = 1 << 20

type syncBucketData interface {
	comparable
	proto.Message
	GetBucketName() string
	GetKey() []byte
	GetIsBucket() bool
	GetSubKey() []byte
	GetValue() []byte
	GetSubValue() []byte
	GetContinued() bool
	GetValueSize() uint64
}

func syncValueOf[T syncBucketData](bd T) []byte {
	if bd.GetIsBucket() {
		return bd.GetSubValue()
	}
	return bd.GetValue()
}

// splitSyncValue sends value in pieces: all but the last continued, the first carrying the whole size.
func splitSyncValue(value []byte, send func(piece []byte, continued bool, size uint64) error) error {
	size := uint64(len(value))
	for len(value) > syncPieceSize {
		if err := send(value[:syncPieceSize], true, size); err != nil {
			return err
		}
		value, size = value[syncPieceSize:], 0
	}
	return send(value, false, size)
}

// joinSyncValue joins first and the pieces after it, which must add up to first's declared size within limit.
func joinSyncValue[T syncBucketData](first T, next func() (T, error), limit int64) ([]byte, error) {
	size := first.GetValueSize()
	if size > uint64(limit) {
		return nil, status.Errorf(codes.ResourceExhausted, "a split sync value of %d bytes exceeds %d", size, limit)
	}
	value := make([]byte, 0, size)
	value = append(value, syncValueOf(first)...)
	for piece := first; piece.GetContinued(); {
		var err error
		if piece, err = next(); err != nil {
			if errors.Is(err, io.EOF) {
				return nil, status.Error(codes.InvalidArgument, "sync stream ended inside a split value")
			}
			return nil, err
		}
		var zero T
		if piece == zero || piece.GetBucketName() != first.GetBucketName() || !bytes.Equal(piece.GetKey(), first.GetKey()) ||
			piece.GetIsBucket() != first.GetIsBucket() || !bytes.Equal(piece.GetSubKey(), first.GetSubKey()) {
			return nil, status.Error(codes.InvalidArgument, "a split sync value continues with another entry")
		}
		if uint64(len(value)+len(syncValueOf(piece))) > size {
			return nil, status.Errorf(codes.InvalidArgument, "a split sync value outgrows its declared %d bytes", size)
		}
		value = append(value, syncValueOf(piece)...)
	}
	if uint64(len(value)) != size {
		return nil, status.Errorf(codes.InvalidArgument, "a split sync value of %d bytes declared %d", len(value), size)
	}
	return value, nil
}

// joinSyncFromValue completes bd, the first piece of a split value, from the pieces stream sends next.
func joinSyncFromValue(stream bboltproto.DatasetService_SyncFromServer, bd *bboltproto.SyncFromBucketData, limit int64) error {
	value, err := joinSyncValue(bd, func() (*bboltproto.SyncFromBucketData, error) {
		next, err := stream.Recv()
		return next.GetBucketData(), err
	}, limit)
	if err != nil {
		return err
	}
	if bd.IsBucket {
		bd.SubValue = value
	} else {
		bd.Value = value
	}
	bd.Continued, bd.ValueSize = false, 0
	return nil
}

type syncFromPieceSender struct {
	bboltproto.DatasetService_SyncFromClient
}

func (s syncFromPieceSender) Send(req *bboltproto.SyncFromRequest) error {
	bd := req.GetBucketData()
	if bd == nil || len(syncValueOf(bd)) <= syncPieceSize {
		return s.DatasetService_SyncFromClient.Send(req)
	}
	return splitSyncValue(syncValueOf(bd), func(piece []byte, continued bool, size uint64) error {
		part := &bboltproto.SyncFromBucketData{
			BucketName: bd.BucketName, Key: bd.Key, IsBucket: bd.IsBucket, SubKey: bd.SubKey, Continued: continued, ValueSize: size,
		}
		if bd.IsBucket {
			part.SubValue = piece
		} else {
			part.Value = piece
		}
		return s.DatasetService_SyncFromClient.Send(&bboltproto.SyncFromRequest{
			Data: &bboltproto.SyncFromRequest_BucketData{BucketData: part},
		})
	})
}

type syncToPieceSender struct {
	bboltproto.DatasetService_SyncToServer
}

func (s syncToPieceSender) Send(resp *bboltproto.SyncToResponse) error {
	bd := resp.GetBucketData()
	if bd == nil || len(syncValueOf(bd)) <= syncPieceSize {
		return s.DatasetService_SyncToServer.Send(resp)
	}
	return splitSyncValue(syncValueOf(bd), func(piece []byte, continued bool, size uint64) error {
		part := &bboltproto.SyncToBucketData{
			BucketName: bd.BucketName, Key: bd.Key, IsBucket: bd.IsBucket, SubKey: bd.SubKey, Continued: continued, ValueSize: size,
		}
		if bd.IsBucket {
			part.SubValue = piece
		} else {
			part.Value = piece
		}
		return s.DatasetService_SyncToServer.Send(&bboltproto.SyncToResponse{
			Data: &bboltproto.SyncToResponse_BucketData{BucketData: part},
		})
	})
}

type syncToPieceJoiner struct {
	bboltproto.DatasetService_SyncToClient
}

func (s syncToPieceJoiner) Recv() (*bboltproto.SyncToResponse, error) {
	resp, err := s.DatasetService_SyncToClient.Recv()
	if err != nil || !resp.GetBucketData().GetContinued() {
		return resp, err
	}
	bd := resp.GetBucketData()
	value, err := joinSyncValue(bd, func() (*bboltproto.SyncToBucketData, error) {
		next, err := s.DatasetService_SyncToClient.Recv()
		return next.GetBucketData(), err
	}, defaultMaxCommitBytes)
	if err != nil {
		return nil, err
	}
	if bd.IsBucket {
		bd.SubValue = value
	} else {
		bd.Value = value
	}
	bd.Continued, bd.ValueSize = false, 0
	return resp, nil
}

// syncFromChunkedHeader is the response header SyncFromChunked sends before reading anything.
const syncFromChunkedHeader = "sst-sync-from-chunked"

// openSyncFrom opens SyncFromChunked, falling back to SyncFrom, with every value whole, on a server without it.
func (r *remoteRepository) openSyncFrom(ctx context.Context, opts []grpc.CallOption) (bboltproto.DatasetService_SyncFromClient, error) {
	stream, err := r.dsClient.SyncFromChunked(ctx, opts...)
	if err == nil {
		var header metadata.MD
		if header, err = stream.Header(); err == nil && len(header.Get(syncFromChunkedHeader)) == 0 {
			// Ended without headers: the status, UNIMPLEMENTED from an older server, comes with the response.
			_, err = stream.CloseAndRecv()
			if err == nil {
				err = status.Error(codes.Internal, "SyncFromChunked ended before receiving anything")
			}
		}
	}
	if status.Code(err) == codes.Unimplemented {
		GlobalLogger.Warn("server has no SyncFromChunked; values over its message limit will fail",
			zap.String("url", r.URL()))
		return r.dsClient.SyncFrom(ctx, opts...)
	}
	if err != nil {
		return nil, err
	}
	return syncFromPieceSender{stream}, nil
}

func (s *datasetServiceServer) SyncFromChunked(stream bboltproto.DatasetService_SyncFromChunkedServer) error {
	// openSyncFrom waits for these headers to tell this RPC from a server without it.
	if err := stream.SendHeader(metadata.Pairs(syncFromChunkedHeader, "1")); err != nil {
		return err
	}
	return s.syncFrom(stream, true)
}
