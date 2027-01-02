package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/spf13/pflag"

	"github.com/ndbrew/omv/internal/create"
)

const startUsage = `Start a stopped VM and wait for orca serve. The VM keeps running after omv exits.

Usage: omv start NAME

Options:
  -h, --help    Show this help

Environment:
  OMV_HOME    omv's directory (default: ~/.local/share/omv)
`

const stopUsage = `Stop a VM cleanly, so that what it wrote reaches its disks. This ends its agent sessions;
omv does not ask first.

Usage: omv stop [options] NAME

Options:
  -f, --force   Kill the VM instead, as when it does not shut down. What it had not written
                to disk yet is lost
  -h, --help    Show this help

Environment:
  OMV_HOME    omv's directory (default: ~/.local/share/omv)
`

const rmUsage = `Remove a stopped VM and free its ports. Its volumes, and so its home directory, are kept unless
you give --volumes. Anything else in the VM is lost, as are its settings. Stop a running VM with
omv stop first: rm does not stop one.

Usage: omv rm [options] NAME

Options:
      --volumes  Also delete the volumes omv made for the VM; asks for the VM's name. Volumes
                 added with -v and host directories are never deleted
  -y, --yes      With --volumes, delete them without asking; needed without a terminal
  -h, --help     Show this help

Environment:
  OMV_HOME    omv's directory (default: ~/.local/share/omv)
`

// parseName parses the arguments of a command that takes one VM name. It returns pflag.ErrHelp if help was
// asked for.
func parseName(f *pflag.FlagSet, args []string) (string, error) {
	f.SetOutput(io.Discard)
	f.Usage = func() {}
	if err := f.Parse(args); err != nil {
		return "", err
	}
	if f.NArg() != 1 {
		return "", fmt.Errorf("%s takes one VM name; see omv help %s", f.Name(), f.Name())
	}
	return f.Arg(0), create.ValidateName(f.Arg(0))
}

func runStart(ctx context.Context, args []string, in *os.File, out io.Writer) error {
	name, err := parseName(pflag.NewFlagSet("start", pflag.ContinueOnError), args)
	if errors.Is(err, pflag.ErrHelp) {
		fmt.Fprint(out, startUsage)
		return nil
	}
	if err != nil {
		return usageError{err}
	}
	c, err := creator(in, out)
	if err != nil {
		return err
	}
	return c.Start(ctx, name)
}

func runStop(ctx context.Context, args []string, in *os.File, out io.Writer) error {
	f := pflag.NewFlagSet("stop", pflag.ContinueOnError)
	force := f.BoolP("force", "f", false, "")
	name, err := parseName(f, args)
	if errors.Is(err, pflag.ErrHelp) {
		fmt.Fprint(out, stopUsage)
		return nil
	}
	if err != nil {
		return usageError{err}
	}
	c, err := creator(in, out)
	if err != nil {
		return err
	}
	return c.Stop(ctx, name, *force)
}

// parseRm returns pflag.ErrHelp if help was asked for.
func parseRm(args []string) (string, create.RemoveOptions, error) {
	var o create.RemoveOptions
	f := pflag.NewFlagSet("rm", pflag.ContinueOnError)
	f.BoolVar(&o.Volumes, "volumes", false, "")
	f.BoolVarP(&o.Yes, "yes", "y", false, "")
	name, err := parseName(f, args)
	return name, o, err
}

func runRm(ctx context.Context, args []string, in *os.File, out io.Writer) error {
	name, o, err := parseRm(args)
	if errors.Is(err, pflag.ErrHelp) {
		fmt.Fprint(out, rmUsage)
		return nil
	}
	if err != nil {
		return usageError{err}
	}
	c, err := creator(in, out)
	if err != nil {
		return err
	}
	return c.Remove(ctx, name, o)
}
