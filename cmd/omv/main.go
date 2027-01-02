// Command omv creates and manages omv VMs.
package main

import (
	"context"
	"errors"
	"io"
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
	os.Exit(cli.Run(ctx, os.Args[1:], os.Stdin, output(os.Stdout), output(os.Stderr)))
}

// Pass terminals and files through unchanged. For a pipe, give os/exec a
// writer so it copies the output instead of handing msb the reader's pipe.
// msb can panic if that reader exits early (for example, grep -q).
func output(f *os.File) io.Writer {
	info, err := f.Stat()
	if err != nil || info.Mode()&(os.ModeNamedPipe|os.ModeSocket) == 0 {
		return f
	}
	signal.Ignore(syscall.SIGPIPE) // let writes to stdout and stderr return EPIPE
	return pipeWriter{f}
}

type pipeWriter struct{ file *os.File }

func (w pipeWriter) Write(p []byte) (int, error) {
	n, err := w.file.Write(p)
	if errors.Is(err, syscall.EPIPE) {
		// Keep draining the child so it can finish and report its exit status.
		return len(p), nil
	}
	return n, err
}
