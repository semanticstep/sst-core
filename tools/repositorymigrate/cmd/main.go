// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

// Command repositorymigrate migrates Branch Snapshots and upgrades remote Repository history.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"

	"github.com/semanticstep/sst-core/tools/repositorymigrate"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := repositorymigrate.Run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}
