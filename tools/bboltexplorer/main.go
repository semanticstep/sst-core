// Copyright Semantic STEP Technology GmbH, Germany & DCT Co., Ltd. Tianjin, China

// Command bboltexplorer inspects Repositories and provides explicit migration and upgrade actions.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"time"
)

func main() {
	address := flag.String("addr", "127.0.0.1:8787", "HTTP listen address")
	flag.Usage = func() {
		output := flag.CommandLine.Output()
		fmt.Fprintln(output, "SST Repository Explorer")
		fmt.Fprintln(output)
		fmt.Fprintln(output, "Usage:")
		fmt.Fprintln(output, "  go run ./tools/bboltexplorer [-addr host:port]")
		fmt.Fprintln(output)
		fmt.Fprintln(output, "Start the server, open its URL, and select a Local or Remote Repository in the web page.")
		fmt.Fprintln(output, "Remote profiles are loaded from .env.sst-test and authentication from .env.sst-cli.")
		fmt.Fprintln(output)
		fmt.Fprintln(output, "Options:")
		flag.PrintDefaults()
	}
	flag.Parse()
	if err := serveExplorer(*address); err != nil {
		log.Fatal(err)
	}
}

func serveExplorer(address string) error {
	server := newUnconfiguredExplorerServer()
	defer server.close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	httpServer := &http.Server{Addr: address, Handler: server.routes(), ReadHeaderTimeout: 10 * time.Second}
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			_ = httpServer.Close()
		}
	}()

	log.Println("SST Repository Explorer: http://" + address)
	err := httpServer.ListenAndServe()
	if ctx.Err() != nil {
		<-shutdownDone
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
