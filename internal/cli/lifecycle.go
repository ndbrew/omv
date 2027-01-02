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
