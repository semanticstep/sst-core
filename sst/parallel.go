// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

package sst

import (
	"runtime"
	"sync"
	"sync/atomic"
)

// forEachParallel calls work for each index below n, taken in increasing order by up to GOMAXPROCS goroutines.
// A panic in work stops the others from taking more and is raised again here, where callers' recover applies.
func forEachParallel(n int, work func(i int)) {
	workers := min(runtime.GOMAXPROCS(0), n)
	if workers <= 1 {
		for i := range n {
			work(i)
		}
		return
	}
	var next atomic.Int64
	var wg sync.WaitGroup
	var raised atomic.Pointer[any]
	for range workers {
		wg.Go(func() {
			defer func() {
				if p := recover(); p != nil {
					raised.CompareAndSwap(nil, &p)
					next.Store(int64(n))
				}
			}()
			for {
				i := int(next.Add(1) - 1)
				if i >= n {
					return
				}
				work(i)
			}
		})
	}
	wg.Wait()
	if p := raised.Load(); p != nil {
		panic(*p)
	}
}
