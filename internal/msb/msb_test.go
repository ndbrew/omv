package msb

import (
	"os"
	"testing"

	m "github.com/superradcompany/microsandbox/sdk/go"
)

// A new SDK is a new msb release, which needs new checksums.
func TestVersionMatchesSDK(t *testing.T) {
	if m.SDKVersion() != Version {
		t.Fatalf("SDK is %s, Version is %s: update Version and archiveSHA256", m.SDKVersion(), Version)
	}
}

func TestDir(t *testing.T) {
	t.Setenv("HOME", "/h")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("OMV_HOME", "")
	check := func(want string) {
		t.Helper()
		if got, err := Dir(); err != nil || got != want {
			t.Errorf("%s, %v; want %s", got, err, want)
		}
	}
	check("/h/.local/share/omv")
	t.Setenv("XDG_DATA_HOME", "/data")
	check("/data/omv")
	t.Setenv("OMV_HOME", "/omv")
	check("/omv")
}

func TestIsolate(t *testing.T) {
	t.Setenv("MSB_HOME", "/theirs")
	t.Setenv("MSB_PATH", "/theirs/msb")
	t.Setenv("MSB_API_KEY", "x")
	if err := isolate("/ours"); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("MSB_HOME") != "/ours" || os.Getenv("MSB_PATH") != "" || os.Getenv("MSB_API_KEY") != "" {
		t.Error("the user's msb settings were kept")
	}
}
