// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

// The SST Core “Command Line Interface” tool CLI is a low level tool
// for debugging and testing the SST-Core and -Repositories.
package main

import (
	"fmt"
	"os"

	cli "github.com/semanticstep/sst-core/cli/cmd"
)

// main function to execute the CLI commands
// go build -o ./cli/sst ./cli
func main() {
	if err := cli.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
