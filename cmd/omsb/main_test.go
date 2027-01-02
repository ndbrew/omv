package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ndbrew/omv/internal/msb"
)

// asOmsb makes the test binary run as omsb.
const asOmsb = "OMSB_TEST_MAIN"

func TestMain(m *testing.M) {
	if os.Getenv(asOmsb) != "" {
		main()
		return
	}
	os.Exit(m.Run())
}

// install puts a stand-in for msb where omv installs it below dir. msb is not downloaded when both files are
// there; the SDK names the library.
func install(t *testing.T, dir, script string) {
	t.Helper()
	for path, content := range map[string]string{"bin/msb": script, "lib/libkrunfw.so.5.6.1": ""} {
		path = filepath.Join(dir, "runtime", msb.Version, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o700); err != nil {
			t.Fatal(err)
		}
	}
}

// omsb returns a command that runs omsb with args.
func omsb(t *testing.T, args ...string) *exec.Cmd {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the stand-in for msb's install is Linux's")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(asOmsb, "1")
	return exec.Command(self, args...)
}

func TestPassthrough(t *testing.T) {
	// Arguments omsb would read itself, if it read any.
	cmd := omsb(t, "version", "a b", "", "--", "--help", "-h")
	dir := t.TempDir()
	install(t, dir, `#!/bin/sh
echo "home=$MSB_HOME key=${MSB_API_KEY-unset}"
printf '[%s]\n' "$@"
cat
echo to-stderr >&2
exit 7
`)
	t.Setenv("OMV_HOME", dir)
	t.Setenv("MSB_HOME", "/theirs")
	t.Setenv("MSB_API_KEY", "x")
	cmd.Env = os.Environ()
	cmd.Stdin = strings.NewReader("from-stdin\n")
	var out, errOut strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errOut

	var exit *exec.ExitError
	if err := cmd.Run(); !errors.As(err, &exit) || exit.ExitCode() != 7 {
		t.Fatalf("%v, want exit status 7; stderr: %s", err, errOut.String())
	}
	want := "home=" + filepath.Join(dir, "msb") + " key=unset\n[version]\n[a b]\n[]\n[--]\n[--help]\n[-h]\nfrom-stdin\n"
	if out.String() != want {
		t.Errorf("stdout %q, want %q", out.String(), want)
	}
	if errOut.String() != "to-stderr\n" {
		t.Errorf("stderr %q", errOut.String())
	}
}

// omsb runs the very msb that omv installs and uses, wherever omv's directory is.
func TestSharesOmvRuntime(t *testing.T) {
	root := t.TempDir()
	for _, c := range []struct {
		name, omvHome, dataHome, dir string
	}{
		{"OMV_HOME", filepath.Join(root, "own"), filepath.Join(root, "unused"), filepath.Join(root, "own")},
		{"XDG_DATA_HOME", "", filepath.Join(root, "data"), filepath.Join(root, "data", "omv")},
		{"HOME", "", "", filepath.Join(root, "home", ".local", "share", "omv")},
	} {
		t.Run(c.name, func(t *testing.T) {
			cmd := omsb(t)
			t.Setenv("HOME", filepath.Join(root, "home"))
			t.Setenv("OMV_HOME", c.omvHome)
			t.Setenv("XDG_DATA_HOME", c.dataHome)
			// Setup, below, changes these; restore them afterwards.
			for _, name := range []string{"MSB_HOME", "MSB_PATH", "MSB_LIBKRUNFW_PATH"} {
				t.Setenv(name, "")
			}
			install(t, c.dir, "#!/bin/sh\necho \"$0 $MSB_HOME\"\n")
			cmd.Env = os.Environ()

			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			path := filepath.Join(c.dir, "runtime", msb.Version, "bin", "msb")
			if want := path + " " + filepath.Join(c.dir, "msb") + "\n"; string(out) != want {
				t.Errorf("omsb: %q, want %q", out, want)
			}

			// What omv does before it uses msb.
			dir, err := msb.Dir()
			if err != nil {
				t.Fatal(err)
			}
			var progress strings.Builder
			if err := msb.New(dir, &progress).Setup(context.Background()); err != nil {
				t.Fatal(err)
			}
			if os.Getenv("MSB_PATH") != path || progress.Len() != 0 {
				t.Errorf("omv uses %q, saying %q; want %q", os.Getenv("MSB_PATH"), progress.String(), path)
			}
		})
	}
}
