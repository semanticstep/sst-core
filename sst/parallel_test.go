// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestForEachParallelCallsEachIndexOnce(t *testing.T) {
	calls := make([]atomic.Int32, 1000)
	forEachParallel(len(calls), func(i int) { calls[i].Add(1) })
	for i := range calls {
		assert.Equal(t, int32(1), calls[i].Load(), "index %d", i)
	}
}

func TestForEachParallelRaisesWorkPanicInCaller(t *testing.T) {
	assert.PanicsWithValue(t, "index 7", func() {
		forEachParallel(100, func(i int) {
			if i == 7 {
				panic("index 7")
			}
		})
	})
}
