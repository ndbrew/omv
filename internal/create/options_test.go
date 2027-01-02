package create

import (
	"os"
	"strings"
	"testing"
)

func TestValidateName(t *testing.T) {
	for _, name := range []string{"a", "my-dev-vm", "A.b_1"} {
		if err := ValidateName(name); err != nil {
			t.Error(err)
		}
	}
	for _, name := range []string{"", "-a", ".a", "a/b", "../a", "a b", "a:b"} {
		if ValidateName(name) == nil {
			t.Errorf("accepted %q", name)
		}
	}
}

func TestParseMemory(t *testing.T) {
	for s, want := range map[string]int{"512M": 512, "4G": 4096, "2g": 2048} {
		if got, err := ParseMemory(s); err != nil || got != want {
			t.Errorf("%s: %d, %v", s, got, err)
		}
	}
	for _, s := range []string{"", "4", "0G", "-1G", "1.5G", "4GB", "99999999999999999999G"} {
		if _, err := ParseMemory(s); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
}

func TestParsePort(t *testing.T) {
	for s, want := range map[string]Port{
		"8080:80":           {Bind: "127.0.0.1", Host: 8080, Guest: 80},
		"0.0.0.0:53:53/udp": {Bind: "0.0.0.0", Host: 53, Guest: 53, UDP: true},
		"[::1]:80:80/tcp":   {Bind: "::1", Host: 80, Guest: 80},
	} {
		if got, err := ParsePort(s); err != nil || got != want {
			t.Errorf("%s: %+v, %v", s, got, err)
		}
	}
	for _, s := range []string{"80", "0:80", "80:65536", "x:80:80", "80:80/sctp", "8000-8001:8000-8001"} {
		if _, err := ParsePort(s); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
}

func TestParseVolume(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if m, err := ParseVolume(".:/src/:ro,noexec"); err != nil ||
		m != (Mount{Source: dir, Target: "/src", IsDir: true, ReadOnly: true, NoExec: true}) {
		t.Errorf("%+v, %v", m, err)
	}
	if m, err := ParseVolume("data:/data"); err != nil || m != (Mount{Source: "data", Target: "/data"}) {
		t.Errorf("%+v, %v", m, err)
	}
	if err := os.WriteFile("file", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"data", "data:rel", ":/x", "./missing:/x", "./file:/x", "a/b:/x", "data:/x:exec"} {
		if _, err := ParseVolume(s); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
}

func TestOwnVolumesCannotBeReplaced(t *testing.T) {
	for _, target := range []string{"/", "/home", "/home/orca", "/var", "/var/lib/omv-images", "/msb"} {
		if checkMounts([]Mount{{Source: "x", Target: target}}, "a") == nil {
			t.Errorf("accepted %s", target)
		}
	}
	for _, target := range []string{"/home/orca/project", "/home/orca2", "/data"} {
		if err := checkMounts([]Mount{{Source: "x", Target: target}}, "a"); err != nil {
			t.Error(err)
		}
	}
	if checkMounts([]Mount{{Source: "x", Target: "/a"}, {Source: "y", Target: "/a"}}, "a") == nil {
		t.Error("accepted two mounts at one path")
	}
}

// A volume name says which VM it belongs to, and never two.
func TestVolumeNamesNameOneVM(t *testing.T) {
	for _, v := range ownVolumes {
		for _, w := range ownVolumes {
			if v != w && strings.HasSuffix(v.suffix, w.suffix) {
				t.Errorf("%s ends in %s", v.suffix, w.suffix)
			}
		}
	}
	for volume, want := range map[string]string{
		"a-home-orca": "a", "a-omv-images": "a", "a-msb": "a",
		// VMs whose names look like parts of volume names.
		"a-msb-home-orca": "a-msb", "a-home-orca-msb": "a-home-orca", "a-msb-msb": "a-msb",
		"msb": "", "home-orca": "", "a-home": "", "a-msb-cache": "", "a-MSB": "",
	} {
		if vm, ok := volumeVM(volume); vm != want || ok != (want != "") {
			t.Errorf("%s: %q, %v", volume, vm, ok)
		}
	}
}
