// Command omv creates and manages omv VMs.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/ndbrew/omv/internal/cli"
)

func main() {
	// Cancelling lets create remove what it made.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	context.AfterFunc(ctx, stop) // a second Ctrl-C kills omv
	// Let writes return EPIPE so the CLI can distinguish prompts from progress.
	signal.Ignore(syscall.SIGPIPE)
	os.Exit(cli.Run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
