// Package cli is omv's command line. Only what omv has added is accepted; no argument reaches msb unchecked.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"runtime"

	"github.com/spf13/pflag"
	"golang.org/x/term"

	"github.com/ndbrew/omv/internal/create"
	"github.com/ndbrew/omv/internal/msb"
	"github.com/ndbrew/omv/internal/secrets"
)

// Version is set at build time: -ldflags "-X github.com/ndbrew/omv/internal/cli.Version=v1.2.3".
var Version = "dev"

const usage = `omv creates and manages omv VMs.

Usage: omv <command> [options]

Commands:
  create    Create a VM running Orca
  ls, list  List VMs and their status
  start     Start a VM
  stop      Stop a VM
  rm        Remove a stopped VM, keeping its volumes
  update    Move a VM to a newer image
  pair      Print the pairing URL of a VM
  secret    Manage the secrets VMs can use without holding them
  volume    Make a disk volume larger
  version   Show the version
  help      Show help, also for a command
`

const createUsage = `Create a VM running Orca, with its own volumes and port. Pair an Orca client with it using
omv pair NAME.

Usage: omv create [options] NAME

Options:
  -c, --cpus N              CPUs (default: half of this machine's)
  -m, --memory SIZE         Memory, such as 8G (default: 4G)
      --nested-virt         Nested virtualization, with a volume for msb in the VM
  -p, --port SPEC           Publish [BIND:]HOST:GUEST[/udp] (repeatable)
  -v, --volume SPEC         Mount SOURCE:DEST[:ro] (repeatable). SOURCE is a host
                            directory if it starts with / or ., else a volume.
                            Not one named like a VM's own: *-home-orca,
                            *-omv-images or *-msb
      --secret NAME         Let the VM use a secret from omv secret set (repeatable)
      --pair-address HOST[:PORT]
                            Where the Orca client reaches the VM; without PORT, the VM's
                            host port (default: 127.0.0.1, with --recreate the VM's)
      --recreate           Replace the VM, keeping its settings, volumes and image. A
                            stopped VM is booted to check it, then stopped again.
                            Other options change only what they name: -p, -v and
                            --secret add to the VM's or replace the one with the same
                            VM port, path or variable; --nested-virt=false turns
                            nested virtualization off
      --no-secrets          With --recreate, drop the VM's secrets first
  -h, --help                Show this help

Environment:
  OMV_HOME              omv's directory (default: ~/.local/share/omv)
  OMV_IMAGE_REGISTRY    registry of the images (default: ghcr.io/ndbrew)
  OMV_IMAGE_TAG         tag of the images (default: this release, or latest)
  OMV_VM_IMAGE          another image for the VM itself, such as a local build
`

const updateUsage = `Move a VM to the newer image of the configured registry and tag. This is the only command
that changes the image of an existing VM.

You need not stop the VM first. A running VM is restarted and is running afterwards. A stopped
VM is booted to finish the update and check the new image, then stopped again.

The update is not backward compatible: it may migrate the home directory, changes the Orca
version and cannot simply be undone. Restarting a running VM ends its agent sessions. The VM
keeps its volumes, port, pairing, secrets and settings. omv shows both images and asks first.

Usage: omv update [options] NAME

Options:
  -y, --yes     Update without asking; needed without a terminal
  -h, --help    Show this help

Environment:
  OMV_HOME              omv's directory (default: ~/.local/share/omv)
  OMV_IMAGE_REGISTRY    registry of the VM image (default: ghcr.io/ndbrew)
  OMV_IMAGE_TAG         tag of the VM image (default: this release, or latest)
  OMV_VM_IMAGE          another image for the VM itself, such as a local build
`

const pairUsage = `Print the URL that pairs an Orca client with a running VM. The URL grants access to the VM.
A stopped VM is not started: start it with omv start first.

Usage: omv pair NAME

Options:
  -h, --help    Show this help

Environment:
  OMV_HOME    omv's directory (default: ~/.local/share/omv)
`

const secretUsage = `Manage secrets that stay on this machine. A VM given one with "omv create --secret NAME"
only holds a placeholder; the value is put into HTTPS request headers to the secret's hosts.

Usage: omv secret set NAME [--env VAR] [--host HOST]...
       omv secret ls [VM]
       omv secret list [VM]
       omv secret rm NAME

ls shows each secret with the VMs that use it, or only the secrets of VM.

set reads the value from standard input, or asks for it without showing it.

--env is the variable the secret sets in the VM (default: NAME), so that VMs can
have different values for it:

  omv secret set github-work --env GH_TOKEN

GH_TOKEN, CLAUDE_CODE_OAUTH_TOKEN, ANTHROPIC_API_KEY and OPENAI_API_KEY have
default hosts; other variables need --host, such as --host api.example.com or
--host '*.example.com'. Setting a secret again keeps its variable and hosts.

A VM gets a new value when it restarts, and other changes with
"omv create --recreate --secret NAME". A VM whose secret was removed does not start again.
`

const listUsage = `List omv's VMs and their status.

Usage: omv ls [options]
       omv list [options]

Options:
      --running        Show only running VMs
      --stopped        Show only stopped VMs, not crashed ones
  -q, --quiet          Show only VM names
      --format json    Output JSON
  -h, --help           Show this help

Environment:
  OMV_HOME    omv's directory (default: ~/.local/share/omv)
`

// usageError is a mistake in the command line.
type usageError struct{ error }

// Run runs omv and returns its exit status.
func Run(ctx context.Context, args []string, in *os.File, out, errOut io.Writer) int {
	err := run(ctx, args, in, out, errOut)
	if err == nil {
		return 0
	}
	fmt.Fprintf(errOut, "omv: %v\n", err)
	var u usageError
	if errors.As(err, &u) {
		return 2
	}
	return 1
}

func run(ctx context.Context, args []string, in *os.File, out, errOut io.Writer) error {
	if len(args) == 0 {
		fmt.Fprint(out, usage)
		return nil
	}
	command, rest := args[0], args[1:]
	switch command {
	case "create":
		return runCreate(ctx, rest, in, out)
	case "stop":
		return runStop(ctx, rest, in, out)
	case "start":
		return runStart(ctx, rest, in, out)
	case "rm":
		return runRm(ctx, rest, in, out)
	case "update":
		return runUpdate(ctx, rest, in, out)
	case "pair":
		return runPair(ctx, rest, in, out, errOut)
	case "volume":
		return runVolume(ctx, rest, output(out))
	case "secret":
		return runSecret(ctx, rest, in, out, errOut)
	case "ls", "list":
		return runList(ctx, rest, out, errOut)
	case "help", "-h", "--help":
		switch {
		case len(rest) == 0:
			fmt.Fprint(out, usage)
		case len(rest) == 1 && rest[0] == "pair":
			fmt.Fprint(out, pairUsage)
		case len(rest) == 1 && rest[0] == "create":
			fmt.Fprint(out, createUsage)
		case len(rest) == 1 && rest[0] == "stop":
			fmt.Fprint(out, stopUsage)
		case len(rest) == 1 && rest[0] == "start":
			fmt.Fprint(out, startUsage)
		case len(rest) == 1 && rest[0] == "rm":
			fmt.Fprint(out, rmUsage)
		case len(rest) == 1 && rest[0] == "update":
			fmt.Fprint(out, updateUsage)
		case len(rest) == 1 && rest[0] == "volume":
			fmt.Fprint(out, volumeUsage)
		case len(rest) == 1 && rest[0] == "secret":
			fmt.Fprint(out, secretUsage)
		case len(rest) == 1 && (rest[0] == "ls" || rest[0] == "list"):
			fmt.Fprint(out, listUsage)
		default:
			return usageError{fmt.Errorf("no help for %q", rest)}
		}
		return nil
	case "version", "-V", "--version":
		if len(rest) > 0 {
			return usageError{fmt.Errorf("version takes no arguments")}
		}
		fmt.Fprintf(out, "omv %s (msb %s)\n", Version, msb.Version)
		return nil
	}
	return usageError{fmt.Errorf("unknown command %q; see omv help", command)}
}

// parseCreate returns pflag.ErrHelp if help was asked for.
func parseCreate(args []string) (create.Options, error) {
	var o create.Options
	f := pflag.NewFlagSet("create", pflag.ContinueOnError)
	f.SetOutput(io.Discard)
	f.Usage = func() {}
	cpus := f.IntP("cpus", "c", 0, "")
	memory := f.StringP("memory", "m", "", "")
	f.BoolVar(&o.NestedVirt, "nested-virt", false, "")
	// Arrays, not slices: a comma is part of a value.
	ports := f.StringArrayP("port", "p", nil, "")
	volumes := f.StringArrayP("volume", "v", nil, "")
	f.BoolVar(&o.Recreate, "recreate", false, "")
	f.StringArrayVar(&o.Secrets, "secret", nil, "")
	f.BoolVar(&o.NoSecrets, "no-secrets", false, "")
	address := f.String("pair-address", "", "")
	if err := f.Parse(args); err != nil {
		return o, err
	}
	if f.NArg() != 1 {
		return o, errors.New("create takes one VM name; see omv help create")
	}
	o.Name = f.Arg(0)
	o.NoNestedVirt = f.Changed("nested-virt") && !o.NestedVirt
	if o.NoSecrets && !o.Recreate {
		return o, errors.New("--no-secrets goes with --recreate")
	}
	for _, name := range o.Secrets {
		if err := secrets.ValidateName(name); err != nil {
			return o, err
		}
	}
	if err := create.ValidateName(o.Name); err != nil {
		return o, err
	}
	if f.Changed("cpus") {
		if *cpus < 1 || *cpus > 255 {
			return o, fmt.Errorf("invalid CPU count %d", *cpus)
		}
		o.CPUs = *cpus
	}
	if f.Changed("memory") {
		n, err := create.ParseMemory(*memory)
		if err != nil {
			return o, err
		}
		o.MemoryMiB = n
	}
	// Changed, as an empty value is a mistake and not the default.
	if f.Changed("pair-address") {
		a, err := create.ParsePairingAddress(*address)
		if err != nil {
			return o, fmt.Errorf("--pair-address: %w", err)
		}
		o.PairingAddress = a
	}
	for _, s := range *ports {
		p, err := create.ParsePort(s)
		if err != nil {
			return o, err
		}
		o.Ports = append(o.Ports, p)
	}
	for _, s := range *volumes {
		m, err := create.ParseVolume(s)
		if err != nil {
			return o, err
		}
		o.Mounts = append(o.Mounts, m)
	}
	return o, nil
}

var releaseRE = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)

func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

// images returns the images of this release, unless the environment names others.
func images() create.Images {
	// CI publishes a version tag's images under the tag's name.
	tag := "latest"
	if releaseRE.MatchString(Version) {
		tag = Version
	}
	i := create.Images{Registry: env("OMV_IMAGE_REGISTRY", "ghcr.io/ndbrew"), Tag: env("OMV_IMAGE_TAG", tag)}
	i.VM = os.Getenv("OMV_VM_IMAGE")
	i.CachedOK = i.VM != ""
	if i.VM == "" {
		i.VM = i.Registry + "/omv:" + i.Tag
	}
	return i
}

func runCreate(ctx context.Context, args []string, in *os.File, out io.Writer) error {
	o, err := parseCreate(args)
	if errors.Is(err, pflag.ErrHelp) {
		fmt.Fprint(out, createUsage)
		return nil
	}
	if err != nil {
		return usageError{err}
	}
	c, err := creator(in, out)
	if err != nil {
		return err
	}
	return c.Run(ctx, o)
}

// parseUpdate returns pflag.ErrHelp if help was asked for.
func parseUpdate(args []string) (name string, yes bool, err error) {
	f := pflag.NewFlagSet("update", pflag.ContinueOnError)
	f.SetOutput(io.Discard)
	f.Usage = func() {}
	f.BoolVarP(&yes, "yes", "y", false, "")
	if err := f.Parse(args); err != nil {
		return "", false, err
	}
	if f.NArg() != 1 {
		return "", false, errors.New("update takes one VM name; see omv help update")
	}
	return f.Arg(0), yes, create.ValidateName(f.Arg(0))
}

func runUpdate(ctx context.Context, args []string, in *os.File, out io.Writer) error {
	name, yes, err := parseUpdate(args)
	if errors.Is(err, pflag.ErrHelp) {
		fmt.Fprint(out, updateUsage)
		return nil
	}
	if err != nil {
		return usageError{err}
	}
	c, err := creator(in, out)
	if err != nil {
		return err
	}
	return c.Update(ctx, name, yes)
}

// creator acts on the VMs of omv's directory.
func creator(in *os.File, out io.Writer) (*create.Creator, error) {
	dir, err := msb.Dir()
	if err != nil {
		return nil, err
	}
	return &create.Creator{
		Backend:     msb.New(dir, output(out)),
		Store:       create.NewStore(dir),
		Secrets:     secrets.NewStore(dir),
		Images:      images(),
		HostCPUs:    runtime.NumCPU(),
		In:          in,
		Out:         out,
		Interactive: term.IsTerminal(int(in.Fd())),
	}, nil
}

// parseList returns pflag.ErrHelp if help was asked for.
func parseList(args []string) (msb.ListOptions, error) {
	var o msb.ListOptions
	f := pflag.NewFlagSet("ls", pflag.ContinueOnError)
	f.SetOutput(io.Discard)
	f.Usage = func() {}
	f.BoolVar(&o.Running, "running", false, "")
	f.BoolVar(&o.Stopped, "stopped", false, "")
	f.BoolVarP(&o.Quiet, "quiet", "q", false, "")
	format := f.String("format", "", "")
	if err := f.Parse(args); err != nil {
		return o, err
	}
	if f.NArg() != 0 {
		return o, errors.New("ls takes no arguments; see omv help ls")
	}
	if f.Changed("format") {
		if *format != "json" {
			return o, fmt.Errorf("invalid format %q; the only one is json", *format)
		}
		o.JSON = true
	}
	return o, nil
}

func runList(ctx context.Context, args []string, out, errOut io.Writer) error {
	o, err := parseList(args)
	if errors.Is(err, pflag.ErrHelp) {
		fmt.Fprint(out, listUsage)
		return nil
	}
	if err != nil {
		return usageError{err}
	}
	dir, err := msb.Dir()
	if err != nil {
		return err
	}
	// Messages, such as of a download after an upgrade, go to errOut to keep out parseable.
	out, errOut = listOutputs(out, errOut)
	return msb.New(dir, errOut).List(ctx, o, out)
}

// parsePair returns the VM's name, or pflag.ErrHelp if help was asked for.
func parsePair(args []string) (string, error) {
	f := pflag.NewFlagSet("pair", pflag.ContinueOnError)
	f.SetOutput(io.Discard)
	f.Usage = func() {}
	if err := f.Parse(args); err != nil {
		return "", err
	}
	if f.NArg() != 1 {
		return "", errors.New("pair takes one VM name; see omv help pair")
	}
	return f.Arg(0), create.ValidateName(f.Arg(0))
}

func runPair(ctx context.Context, args []string, in *os.File, out, errOut io.Writer) error {
	name, err := parsePair(args)
	if errors.Is(err, pflag.ErrHelp) {
		fmt.Fprint(out, pairUsage)
		return nil
	}
	if err != nil {
		return usageError{err}
	}
	// Only the URL goes to out.
	c, err := creator(in, errOut)
	if err != nil {
		return err
	}
	url, err := c.Pair(ctx, name)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, url)
	return nil
}
