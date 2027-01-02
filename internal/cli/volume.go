package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"

	"github.com/spf13/pflag"

	"github.com/ndbrew/omv/internal/create"
	"github.com/ndbrew/omv/internal/msb"
	"github.com/ndbrew/omv/internal/volume"
)

const volumeUsage = `Make a disk volume larger, keeping its data. Volumes cannot be made smaller.

Usage: omv volume expand VOLUME SIZE

VOLUME is a volume's name, such as NAME-home-orca, the /home/orca of VM NAME. SIZE is the new
total size, such as 20G or 512M. No running VM may use the volume; a VM sees the new size when it
starts. Needs e2fsck and resize2fs (e2fsprogs) on this machine. Back up data you cannot lose.

Options:
  -h, --help    Show this help

Environment:
  OMV_HOME    omv's directory (default: ~/.local/share/omv)
`

// Not create.ValidateName: a VM's own volumes have longer names than a VM may.
var volumeNameRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

// parseVolumeExpand returns the volume and the size in bytes, or pflag.ErrHelp if help was asked for.
func parseVolumeExpand(args []string) (string, int64, error) {
	f := pflag.NewFlagSet("volume", pflag.ContinueOnError)
	f.SetOutput(io.Discard)
	f.Usage = func() {}
	if err := f.Parse(args); err != nil {
		return "", 0, err
	}
	if f.NArg() != 3 || f.Arg(0) != "expand" {
		return "", 0, errors.New("use: omv volume expand VOLUME SIZE; see omv help volume")
	}
	name := f.Arg(1)
	if !volumeNameRE.MatchString(name) {
		return "", 0, fmt.Errorf("invalid volume name %q", name)
	}
	size, err := volume.ParseSize(f.Arg(2))
	return name, size, err
}

func runVolume(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		fmt.Fprint(out, volumeUsage)
		return nil
	}
	name, size, err := parseVolumeExpand(args)
	if errors.Is(err, pflag.ErrHelp) {
		fmt.Fprint(out, volumeUsage)
		return nil
	}
	if err != nil {
		return usageError{err}
	}
	dir, err := msb.Dir()
	if err != nil {
		return err
	}
	e := volume.Expander{Backend: msb.New(dir, out), Store: create.NewStore(dir), Out: out}
	return e.Expand(ctx, name, size)
}
