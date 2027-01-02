package cli

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/ndbrew/omv/internal/create"
)

func TestCommandLine(t *testing.T) {
	// Nothing here may touch msb or omv's directory.
	t.Setenv("OMV_HOME", t.TempDir())
	for _, tt := range []struct {
		args   string
		status int
		output string
	}{
		{"", 0, "Usage: omv"},
		{"help", 0, "Usage: omv"},
		{"help create", 0, "--recreate"},
		{"create --help", 0, "--recreate"},
		{"help ls", 0, "Usage: omv ls"},
		{"help list", 0, "Usage: omv ls"},
		{"ls --help", 0, "--stopped"},
		{"list -h", 0, "--stopped"},
		{"ls", 0, "No sandboxes found."},
		{"list", 0, "No sandboxes found."},
		{"ls --running --stopped", 0, "No sandboxes found."},
		{"ls --format json", 0, "[]"},
		{"list --format=json -q", 0, "[]"},
		{"ls -q", 0, ""},
		{"ls a", 2, "no arguments"},
		{"ls --format yaml", 2, "invalid format"},
		{"ls --format=", 2, "invalid format"},
		{"ls --format", 2, "needs an argument"},
		{"ls --remote", 2, "unknown flag"},
		{"ls --local", 2, "unknown flag"},
		{"ls --label a=b", 2, "unknown flag"},
		{"ls --tree", 2, "unknown flag"},
		{"ls --debug", 2, "unknown flag"},
		{"ls -a", 2, "unknown shorthand"},
		{"version", 0, "omv dev (msb 0.8.7)"},
		{"--version", 0, "omv dev"},
		{"exec a", 2, "unknown command"},
		{"help start", 0, "Usage: omv start"},
		{"start --help", 0, "Usage: omv start"},
		{"start", 2, "start takes one VM name"},
		{"start ../a", 2, "invalid VM name"},
		{"start a b", 2, "start takes one VM name"},
		{"help stop", 0, "Usage: omv stop"},
		{"stop -h", 0, "--force"},
		{"stop", 2, "stop takes one VM name"},
		{"stop ../a", 2, "invalid VM name"},
		{"stop a --timeout 1", 2, "unknown flag"},
		{"help rm", 0, "Usage: omv rm"},
		{"rm --help", 0, "--volumes"},
		{"rm", 2, "rm takes one VM name"},
		{"rm a b", 2, "rm takes one VM name"},
		{"rm ../a", 2, "invalid VM name"},
		{"rm a --force", 2, "unknown flag"},
		{"rm a -v", 2, "unknown shorthand"},
		{"pair", 2, "takes one VM name"},
		{"pair ../a", 2, "invalid VM name"},
		{"--debug create a", 2, "unknown command"},
		{"create", 2, "one VM name"},
		{"create a b", 2, "one VM name"},
		{"create a --replace", 2, "unknown flag"},
		{"create a -e A=1", 2, "unknown shorthand"},
		{"create a -c 0", 2, "invalid CPU count"},
		{"create a -m 4", 2, "invalid memory size"},
		{"create a/b", 2, "invalid VM name"},
		{"help create", 0, "--pair-address HOST[:PORT]"},
		{"create a --pair-address", 2, "needs an argument"},
		{"create a --pair-address=", 2, `--pair-address: "" is not a pairing address`},
		{"create a --pair-address wss://vm.example.com", 2, "--pair-address: "},
		{"create a --pair-address 0.0.0.0", 2, "--pair-address: "},
		{"volume", 0, "Usage: omv volume expand"},
		{"help volume", 0, "Usage: omv volume expand"},
		{"volume expand --help", 0, "Usage: omv volume expand"},
		{"volume ls", 2, "use: omv volume expand"},
		{"volume expand v", 2, "use: omv volume expand"},
		{"volume expand ../v 2G", 2, "invalid volume name"},
		{"volume expand v +2G", 2, "invalid size"},
		{"volume expand v 2G", 1, "omv has no volume v"},
		// Longer than a VM's name may be, as a VM's own volumes can be.
		{"volume expand " + strings.Repeat("a", 70) + " 2G", 1, "omv has no volume aaa"},
	} {
		var out, errOut strings.Builder
		status := Run(context.Background(), strings.Fields(tt.args), os.Stdin, &out, &errOut)
		if all := out.String() + errOut.String(); status != tt.status || !strings.Contains(all, tt.output) {
			t.Errorf("omv %s: status %d, %s", tt.args, status, all)
		}
	}
}

func TestParseCreate(t *testing.T) {
	o, err := parseCreate(strings.Fields("-c2 --memory=8G vm --nested-virt -p 80:80 --port 81:81 -v data:/d --recreate " +
		"--pair-address [2001:DB8::1]"))
	if err != nil {
		t.Fatal(err)
	}
	if o.PairingAddress != "2001:db8::1" {
		t.Errorf("pairing address %q", o.PairingAddress)
	}
	if o.Name != "vm" || o.CPUs != 2 || o.MemoryMiB != 8192 || !o.NestedVirt || !o.Recreate || len(o.Ports) != 2 ||
		len(o.Mounts) != 1 || o.Mounts[0] != (create.Mount{Source: "data", Target: "/d"}) {
		t.Errorf("%+v", o)
	}
}

func TestImages(t *testing.T) {
	for _, name := range []string{"OMV_IMAGE_REGISTRY", "OMV_IMAGE_TAG", "OMV_VM_IMAGE"} {
		t.Setenv(name, "")
	}
	defer func(v string) { Version = v }(Version)
	for version, want := range map[string]string{"dev": "ghcr.io/ndbrew/omv:latest", "v1.2.3": "ghcr.io/ndbrew/omv:v1.2.3"} {
		Version = version
		if i := images(); i.VM != want || i.CachedOK {
			t.Errorf("%s: %+v", version, i)
		}
	}
	t.Setenv("OMV_VM_IMAGE", "localhost/omv:latest")
	if i := images(); i.VM != "localhost/omv:latest" || !i.CachedOK || i.Registry != "ghcr.io/ndbrew" {
		t.Errorf("%+v", i)
	}
}

func TestParseRm(t *testing.T) {
	for args, want := range map[string]create.RemoveOptions{
		"a":                 {},
		"--volumes a":       {Volumes: true},
		"--volumes --yes a": {Volumes: true, Yes: true},
		"-y a --volumes":    {Volumes: true, Yes: true},
		"a --yes":           {Yes: true},
	} {
		if name, o, err := parseRm(strings.Fields(args)); err != nil || name != "a" || o != want {
			t.Error(args, name, o, err)
		}
	}
	for _, args := range [][]string{{}, {"a", "b"}, {"--force", "a"}, {"bad/name"}} {
		if _, _, err := parseRm(args); err == nil {
			t.Error(args)
		}
	}
}

func TestParseUpdate(t *testing.T) {
	for _, args := range [][]string{{"-y", "a"}, {"a", "--yes"}} {
		if name, yes, err := parseUpdate(args); err != nil || name != "a" || !yes {
			t.Error(args, name, yes, err)
		}
	}
	if _, yes, err := parseUpdate([]string{"a"}); err != nil || yes {
		t.Error(yes, err)
	}
	for _, args := range [][]string{{}, {"a", "b"}, {"--image-version", "1", "a"}, {"bad/name"}} {
		if _, _, err := parseUpdate(args); err == nil {
			t.Error(args)
		}
	}
}
