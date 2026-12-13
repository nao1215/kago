// Command kago runs GUI regression scenarios.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/nao1215/kago/internal/cli"
)

func main() {
	// Ctrl-C, kill or timeout (SIGTERM) and a closed terminal (SIGHUP) all
	// cancel the run, so kago stops the applications, writes the report and
	// removes its directories before it exits.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	os.Exit(cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}
