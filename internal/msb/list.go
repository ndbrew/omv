package msb

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
)

// ListOptions are the options of `msb list` that omv offers.
type ListOptions struct {
	Running bool
	Stopped bool // ignored by msb if Running is set
	Quiet   bool // names only
	JSON    bool // overrides Quiet
}

func (o ListOptions) args() []string {
	args := []string{"list"}
	if o.Running {
		args = append(args, "--running")
	}
	if o.Stopped {
		args = append(args, "--stopped")
	}
	if o.Quiet {
		args = append(args, "--quiet")
	}
	if o.JSON {
		args = append(args, "--format", "json")
	}
	return args
}

// List writes what `msb list` says about omv's VMs to out, and its messages where the Backend shows
// progress. Before omv has ever run msb, it says so itself, without downloading or creating anything.
func (b *Backend) List(ctx context.Context, o ListOptions, out io.Writer) error {
	_, err := os.Stat(filepath.Join(b.dir, "msb"))
	if errors.Is(err, fs.ErrNotExist) {
		// As msb does for an empty home.
		switch {
		case o.JSON:
			_, err = fmt.Fprintln(out, "[]")
		case !o.Quiet:
			_, err = fmt.Fprintln(b.out, "No sandboxes found.")
		default:
			err = nil
		}
		return err
	}
	if err != nil {
		return err
	}
	if err := b.Setup(ctx); err != nil {
		return err
	}
	return b.list(ctx, o, out)
}

func (b *Backend) list(ctx context.Context, o ListOptions, out io.Writer) error {
	// A terminal is passed through as it is, so msb colors its table there.
	cmd := exec.CommandContext(ctx, b.msbPath, o.args()...)
	cmd.Stdout, cmd.Stderr = out, b.out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("msb list: %w", err)
	}
	return nil
}
