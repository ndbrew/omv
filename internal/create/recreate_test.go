package create

import (
	"context"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
)

func inspected(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/inspect.json")
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestParseConfig(t *testing.T) {
	vm, err := ParseConfig("a", []byte(inspected(t)))
	if err != nil {
		t.Fatal(err)
	}
	if vm.Image != "ghcr.io/ndbrew/omv:latest" || !strings.HasPrefix(vm.ImageDigest, "sha256:") {
		t.Errorf("image %s %s", vm.Image, vm.ImageDigest)
	}
	if vm.CPUs != 2 || vm.MemoryMiB != 2048 || !vm.NestedVirt || vm.Init != "/init" || vm.RootDiskMiB != 4096 ||
		vm.User != "orca" || vm.Workdir != "/home/orca" {
		t.Errorf("VM: %+v", vm)
	}
	if len(vm.Ports) != 2 || len(vm.Mounts) != 5 || vm.Env["OMV_ORCA_PORT"] != "6768" {
		t.Errorf("ports %v, mounts %v, env %v", vm.Ports, vm.Mounts, vm.Env)
	}
	if len(vm.Secrets) != 2 || vm.Secrets[0].Store != "gh" || vm.Secrets[1].Hosts[0] != "*.example.com" ||
		!slices.Equal(vm.Secrets[0].HeaderFields, []string{"authorization"}) || len(vm.Passthrough) != 3 {
		t.Errorf("secrets %+v, passthrough %v", vm.Secrets, vm.Passthrough)
	}
}

func TestSettingsThatWouldBeLost(t *testing.T) {
	for name, change := range map[string][2]string{
		"network.policy.default_egress": {`"default_egress": "deny"`, `"default_egress": "allow"`},
		"security_profile":              {`"security_profile": "default"`, `"security_profile": "restricted"`},
		"runtime.log_level":             {`"log_level": null`, `"log_level": "debug"`},
		"patches":                       {`"patches": []`, `"patches": [{"kind": "mkdir"}]`},
		"something_new":                 {`"patches": []`, `"patches": [], "something_new": true`},
		"mount options at /home/orca":   {`"host_permissions": "private"`, `"host_permissions": "mirror"`},
		"command":                       {`"configured": [`, `"configured": ["x",`},
		"stored in the VM":              {`"kind": "store"`, `"kind": "literal"`},
	} {
		t.Run(name, func(t *testing.T) {
			raw := inspected(t)
			if !strings.Contains(raw, change[0]) {
				t.Fatalf("no %s in the fixture", change[0])
			}
			_, err := ParseConfig("a", []byte(strings.Replace(raw, change[0], change[1], 1)))
			want := name
			if strings.HasPrefix(name, "mount options") {
				want = "mount options at"
			}
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Error(err)
			}
		})
	}
}

func TestRecreateKeepsSettings(t *testing.T) {
	h := newHarness(t)
	h.must(t, Options{Name: "a", CPUs: 2, MemoryMiB: 1024, NestedVirt: true,
		Ports:  []Port{{Bind: "127.0.0.1", Host: 8000, Guest: 80}},
		Mounts: []Mount{{Source: "data", Target: "/data", ReadOnly: true}}})
	// As msb modify would.
	vm := h.f.vms["a"]
	vm.Env["ADDED"] = "by hand"
	h.f.vms["a"] = vm
	before := h.f.vms["a"]

	// Another release, with other images.
	h.Images = Images{VM: "reg/omv:2", Registry: "other", Tag: "2"}
	h.PairingAddress = "127.0.0.1"
	h.must(t, Options{Name: "a", Recreate: true})
	got := h.f.vms["a"]
	if got.Image != before.Image || got.CPUs != 2 || got.MemoryMiB != 1024 || !got.NestedVirt ||
		!maps.Equal(got.Env, before.Env) || !slices.Equal(got.Ports, before.Ports) ||
		!slices.Equal(got.Mounts, before.Mounts) {
		t.Errorf("got %+v\nwant %+v", got, before)
	}
	if !slices.Contains(h.f.calls, "exec sh -c "+pullMissing+" sh reg/omv-sandbox:1") {
		t.Errorf("images in the VM updated: %v", h.f.calls)
	}

	h.must(t, Options{Name: "a", Recreate: true, CPUs: 6})
	got = h.f.vms["a"]
	if got.CPUs != 6 || got.MemoryMiB != 1024 || !slices.Equal(got.Ports, before.Ports) {
		t.Errorf("--cpus: %+v", got)
	}
	h.PairingAddressSet, h.PairingAddress = true, "elsewhere"
	h.must(t, Options{Name: "a", Recreate: true, NoNestedVirt: true,
		Ports:  []Port{{Bind: "127.0.0.1", Host: 8001, Guest: 80}, {Bind: "127.0.0.1", Host: 9000, Guest: 90}},
		Mounts: []Mount{{Source: "other", Target: "/data"}}})
	got = h.f.vms["a"]
	wantPorts := []Port{serverPort(6768), {Bind: "127.0.0.1", Host: 8001, Guest: 80}, {Bind: "127.0.0.1", Host: 9000, Guest: 90}}
	if !slices.Equal(got.Ports, wantPorts) || got.NestedVirt || got.Env["OMV_PAIRING_ADDRESS"] != "elsewhere" {
		t.Errorf("overrides: %+v", got)
	}
	var targets []string
	for _, m := range got.Mounts {
		targets = append(targets, m.Source+":"+m.Target)
	}
	want := []string{"a-home-orca:/home/orca", "a-omv-images:/var/lib/omv-images", "other:/data"}
	if !slices.Equal(targets, want) {
		t.Errorf("mounts: %v", targets)
	}
}

func TestRecreatePortsAreKeyedOnTheVMPort(t *testing.T) {
	h := newHarness(t)
	h.must(t, Options{Name: "a", Ports: []Port{{Bind: "127.0.0.1", Host: 8000, Guest: 80}}})
	err := h.run(Options{Name: "a", Recreate: true, Ports: []Port{{Bind: "127.0.0.1", Host: 8000, Guest: 81}}})
	if err == nil || !strings.Contains(err.Error(), "already publishes port 80") || len(h.f.calls) != 0 {
		t.Fatal(err, h.f.calls)
	}
	udp := Port{Bind: "127.0.0.1", Host: 8000, Guest: 80, UDP: true}
	h.must(t, Options{Name: "a", Recreate: true, Ports: []Port{udp}})
	want := []Port{serverPort(6768), {Bind: "127.0.0.1", Host: 8000, Guest: 80}, udp}
	if got := h.f.vms["a"].Ports; !slices.Equal(got, want) {
		t.Errorf("ports: %v", got)
	}
}

func TestRecreateShowsConfiguration(t *testing.T) {
	h := newHarness(t)
	h.must(t, Options{Name: "a", Ports: []Port{{Bind: "127.0.0.1", Host: 8000, Guest: 80}},
		Mounts: []Mount{{Source: "data", Target: "/data", ReadOnly: true}}})
	if strings.Contains(h.out.String(), "Configuration of VM") {
		t.Error("shown for a new VM")
	}
	vm := h.f.vms["a"]
	vm.Env["ESCAPE"] = "\x1b[2J"
	want := []string{"Configuration of VM a:", "reg/omv:1", "127.0.0.1:8000 -> 80/tcp", "data -> /data (volume, ro)",
		"OMV_PAIRING_ADDRESS=host", `ESCAPE="\x1b[2J"`, "secrets:               none", "nested virtualization: off"}
	for _, fail := range []string{"", "create"} {
		h.out.Reset()
		h.f.fail = fail
		if err := h.run(Options{Name: "a", Recreate: true}); (err != nil) != (fail != "") {
			t.Fatal(err)
		}
		for _, s := range want {
			if !strings.Contains(h.out.String(), s) {
				t.Errorf("fail %q: no %q in\n%s", fail, s, h.out)
			}
		}
	}
}

func TestImageStaysWhenItsTagMoves(t *testing.T) {
	h := newHarness(t)
	h.must(t, Options{Name: "a"})
	h.f.images["reg/omv:1"] = "sha256:second"
	for range 2 {
		h.must(t, Options{Name: "a", Recreate: true})
		if got := h.f.vms["a"].Image; got != "reg/omv@sha256:first" {
			t.Fatalf("image %s", got)
		}
	}
	for ref, want := range map[string]string{
		"localhost:5000/omv":         "localhost:5000/omv@sha256:x",
		"localhost:5000/omv:latest":  "localhost:5000/omv@sha256:x",
		"localhost:5000/omv@sha256:": "localhost:5000/omv@sha256:x",
	} {
		if got, err := h.pin(context.Background(), ref, "sha256:x"); err != nil || got != want {
			t.Errorf("%s: %s, %v", ref, got, err)
		}
	}
}

func TestSavedSettings(t *testing.T) {
	h := newHarness(t)
	h.must(t, Options{Name: "a", CPUs: 3})
	h.f.fail = "create"
	err := h.run(Options{Name: "a", Recreate: true})
	if err == nil || !strings.Contains(err.Error(), "settings of VM a are saved") {
		t.Fatal(err)
	}
	path := h.Store.CachePath("a")
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("saved settings: %v, %v", info, err)
	}
	if info, err := os.Stat(h.Store.cacheDir()); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("their directory: %v, %v", info, err)
	}
	h.f.fail = ""
	// A plain create neither uses nor forgets them, and other VMs do not get the port.
	if err := h.run(Options{Name: "a"}); err == nil || !strings.Contains(err.Error(), "--recreate") || len(h.f.calls) != 0 {
		t.Fatal(err, h.f.calls)
	}
	h.must(t, Options{Name: "b"})
	if h.port(t, "b") != 6769 {
		t.Errorf("port %d", h.port(t, "b"))
	}
	h.must(t, Options{Name: "a", Recreate: true})
	if h.f.vms["a"].CPUs != 3 {
		t.Errorf("not restored: %+v", h.f.vms["a"])
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("still saved: %v", err)
	}

	// An existing VM wins over saved settings.
	if err := h.Store.Save("a", []byte("stale")); err != nil {
		t.Fatal(err)
	}
	h.must(t, Options{Name: "a", Recreate: true})
	if h.f.vms["a"].CPUs != 3 {
		t.Errorf("used stale settings: %+v", h.f.vms["a"])
	}
}

func TestRecreateRefusesToLoseSettings(t *testing.T) {
	h := newHarness(t)
	h.must(t, Options{Name: "a"})
	vm := h.f.vms["a"]
	vm.Image = ""
	h.f.vms["a"] = vm
	h.f.digests["a"] = ""
	err := h.run(Options{Name: "a", Recreate: true})
	if err == nil || !strings.Contains(err.Error(), "Nothing was changed") || len(h.f.calls) != 0 {
		t.Fatal(err, h.f.calls)
	}
}
