// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestRepositoryUpgradeHistoryUnsupportedClassification(t *testing.T) {
	known := wrapError(ErrRepositoryUpgradeHistoryUnsupported)
	require.ErrorIs(t, known, ErrNotSupported)
	require.True(t, IsRepositoryUpgradeHistoryUnsupported(known))
	wire := upgradeRPCError(known)
	require.Equal(t, codes.FailedPrecondition, status.Code(wire))
	require.True(t, IsRepositoryUpgradeHistoryUnsupported(wire))
	for _, err := range []error{
		nil, ErrNotSupported, ErrInvalidRepositoryUpgrade, ErrRepositoryUpgradeLimit,
		context.Canceled, context.DeadlineExceeded,
		fmt.Errorf("%w: write access is required", ErrNotSupported),
		status.Error(codes.Unimplemented, "maintenance service is absent"),
		status.Error(codes.PermissionDenied, "denied"),
		// Text alone must not authorize a lossy fallback.
		status.Error(codes.FailedPrecondition, ErrRepositoryUpgradeHistoryUnsupported.Error()),
	} {
		require.False(t, IsRepositoryUpgradeHistoryUnsupported(err), "%v", err)
	}
}
