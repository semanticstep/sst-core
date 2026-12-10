// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

//go:build !windows

package main

import (
	"os"
	"os/exec"
)

func configureTTLWorker(_ *exec.Cmd) {}

// Other platforms use the worker's Go memory target plus input, output, time,
// and concurrency bounds. The Go target is soft, unlike the Windows Job cap.
func limitTTLWorker(_ *os.Process) (func(), error) { return func() {}, nil }
