package create

import (
	"slices"
	"strings"
	"testing"
)

func TestParsePairingAddress(t *testing.T) {
	for in, want := range map[string]string{
		"192.0.2.5": "192.0.2.5", "::1": "::1", "[2001:DB8::1]": "2001:db8::1",
		"omv": "omv", "vm.example.com.": "vm.example.com.", "my_host-1": "my_host-1",
		"192.0.2.5:7000": "192.0.2.5:7000", "vm.example.com:443": "vm.example.com:443", "[::1]:7000": "[::1]:7000",
	} {
		if got, err := ParsePairingAddress(in); err != nil || got != want {
			t.Errorf("%q: %q, %v", in, got, err)
		}
	}
	for in, want := range map[string]string{
		"": "not a pairing address", "wss://vm.example.com": "not a pairing address", "vm.example.com/orca": "not a pairing address",
		"host:": "not a pairing address", "host:0": "not a pairing address", "host:65536": "not a pairing address",
		":7000": "not a pairing address", "a b": "not a pairing address", "-host": "not a pairing address",
		"999.0.0.1": "not a pairing address", "fe80::1%eth0": "not a pairing address", "[::1": "not a pairing address",
		"0.0.0.0": "client can connect", "[::]:443": "client can connect",
	} {
		if got, err := ParsePairingAddress(in); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %q, %v", in, got, err)
		}
	}
}

// A given port is only of the pairing address: the forward stays as it was.
func TestAddressWithPort(t *testing.T) {
	h := newHarness(t)
	h.PairingAddress = "vm.example.com:443"
	h.must(t, Options{Name: "a"})
	check := func() {
		t.Helper()
		vm := h.f.vms["a"]
		if h.endpoint("a") != "vm.example.com:443" || vm.Env["OMV_ORCA_PORT"] != "6768" || vm.Env[addedPortEnv] != "" ||
			!slices.Equal(vm.Ports, []Port{serverPort(6768)}) {
			t.Errorf("env %v, ports %v", vm.Env, vm.Ports)
		}
	}
	check()
	if !strings.Contains(h.out.String(), "use vm.example.com:443.") {
		t.Error(h.out)
	}
	h.PairingAddress = ""
	h.must(t, Options{Name: "a", Recreate: true})
	check()
	// From the saved settings.
	h.failRecreate(t, "a")
	h.must(t, Options{Name: "a", Recreate: true})
	check()
}

// failRecreate leaves a VM removed, with its settings saved.
func (h *harness) failRecreate(t *testing.T, name string) {
	t.Helper()
	h.f.fail = "create"
	if err := h.run(Options{Name: name, Recreate: true}); err == nil {
		t.Fatal("no error")
	}
	h.f.fail = ""
	if _, ok := h.f.vms[name]; ok {
		t.Fatal("VM still there")
	}
}

func TestForwardToAnotherVMPort(t *testing.T) {
	h := newHarness(t)
	h.must(t, Options{Name: "a"})
	// As after msb modify.
	h.f.vms["a"].Ports[0].Host = 7000
	h.PairingAddress = ""
	want := []Port{{Bind: "127.0.0.1", Host: 7000, Guest: 6768}}
	check := func() {
		t.Helper()
		vm := h.f.vms["a"]
		if !slices.Equal(vm.Ports, want) || vm.Env["OMV_ORCA_PORT"] != "6768" || h.endpoint("a") != "192.0.2.5:7000" {
			t.Errorf("env %v, ports %v", vm.Env, vm.Ports)
		}
	}
	h.must(t, Options{Name: "a", Recreate: true})
	check()
	h.must(t, Options{Name: "a", Recreate: true})
	check()
	h.failRecreate(t, "a")
	h.must(t, Options{Name: "a", Recreate: true})
	check()

	err := h.run(Options{Name: "a", Recreate: true, Ports: []Port{{Bind: "127.0.0.1", Host: 8000, Guest: 6768}}})
	if err == nil || !strings.Contains(err.Error(), "VM port 6768 is taken") {
		t.Error(err)
	}
}

func (h *harness) endpoint(name string) string { return h.f.vms[name].Env["OMV_PAIRING_ADDRESS"] }

func TestBadAddressChangesNothing(t *testing.T) {
	h := newHarness(t)
	h.must(t, Options{Name: "a"})
	h.PairingAddress = "wss://vm.example.com"
	err := h.run(Options{Name: "a", Recreate: true})
	if err == nil || !strings.Contains(err.Error(), "OMV_PAIRING_ADDRESS") || len(h.f.calls) != 0 {
		t.Fatal(err, h.f.calls)
	}
}

func TestIPv6Endpoint(t *testing.T) {
	h := newHarness(t)
	h.PairingAddress = "2001:db8::1"
	h.must(t, Options{Name: "a"})
	if got := h.endpoint("a"); got != "[2001:db8::1]:6768" || !strings.Contains(h.out.String(), "use "+got+".") {
		t.Errorf("%s\n%s", got, h.out)
	}
}

func TestRecreateKeepsAddressAndPort(t *testing.T) {
	tests := []struct {
		name   string
		change func(h *harness)
		want   string
		port   int
	}{
		{name: "as made", want: "192.0.2.5:6768", port: 6768},
		{name: "after a failed recreate", change: func(h *harness) {
			h.f.fail = "create"
			_ = h.run(Options{Name: "a", Recreate: true})
			h.f.fail = ""
		}, want: "192.0.2.5:6768", port: 6768},
		{name: "address changed by hand", change: func(h *harness) {
			h.f.vms["a"].Env["OMV_PAIRING_ADDRESS"] = "198.51.100.1:443"
		}, want: "198.51.100.1:443", port: 6768},
		// As made by an earlier omv, which used the address as typed.
		{name: "earlier omv", change: func(h *harness) {
			h.f.vms["a"].Env["OMV_PAIRING_ADDRESS"] = "omv.example:7000"
			delete(h.f.vms["a"].Env, addedPortEnv)
		}, want: "omv.example:7000", port: 6768},
		{name: "earlier omv, no port", change: func(h *harness) {
			h.f.vms["a"].Env["OMV_PAIRING_ADDRESS"] = "omv.example"
			delete(h.f.vms["a"].Env, addedPortEnv)
		}, want: "omv.example:6768", port: 6768},
		{name: "new address", change: func(h *harness) { h.PairingAddress = "198.51.100.1" }, want: "198.51.100.1:6768", port: 6768},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			h.must(t, Options{Name: "a"})
			h.PairingAddress = "" // not set for --recreate
			if tt.change != nil {
				tt.change(h)
			}
			h.must(t, Options{Name: "a", Recreate: true})
			if got := h.endpoint("a"); got != tt.want {
				t.Errorf("endpoint %s", got)
			}
			if got := h.f.vms["a"].Ports; !slices.Equal(got, []Port{serverPort(tt.port)}) || h.port(t, "a") != tt.port {
				t.Errorf("ports %v, recorded %d", got, h.port(t, "a"))
			}
		})
	}
}

// An earlier omv took anything.
func TestRecreateWithUnusableAddress(t *testing.T) {
	h := newHarness(t)
	h.must(t, Options{Name: "a"})
	h.PairingAddress = ""
	h.f.vms["a"].Env["OMV_PAIRING_ADDRESS"] = "wss://omv.example"
	if err := h.run(Options{Name: "a", Recreate: true}); err == nil || !strings.Contains(err.Error(), "Set OMV_PAIRING_ADDRESS") {
		t.Fatal(err)
	}
	if len(h.f.calls) != 0 {
		t.Errorf("calls: %v", h.f.calls)
	}
	h.PairingAddress = "192.0.2.5"
	h.must(t, Options{Name: "a", Recreate: true})
}

func TestRecreateUnknownVM(t *testing.T) {
	h := newHarness(t)
	err := h.run(Options{Name: "a", Recreate: true})
	if err == nil || !strings.Contains(err.Error(), "knows no VM a") || len(h.f.calls) != 0 || len(h.f.vms) != 0 {
		t.Fatal(err, h.f.calls)
	}
}

func TestPortReservedByStoppedVM(t *testing.T) {
	h := newHarness(t)
	h.must(t, Options{Name: "a"})
	h.must(t, Options{Name: "b", Ports: []Port{{Bind: "127.0.0.1", Host: 8000, Guest: 80}}})
	h.f.stopped["b"] = true

	for _, o := range []Options{
		{Name: "a", Recreate: true, Ports: []Port{{Bind: "127.0.0.1", Host: 8000, Guest: 80}}},
		{Name: "c", Ports: []Port{{Bind: "127.0.0.1", Host: 6769, Guest: 80}}},
	} {
		err := h.run(o)
		if err == nil || !strings.Contains(err.Error(), "reserved by VM b, which is stopped") || len(h.f.calls) != 0 {
			t.Errorf("%v %v", err, h.f.calls)
		}
	}

	// a's own port, which b was given by hand.
	h.f.vms["b"].Ports[0].Host = 6768
	err := h.run(Options{Name: "a", Recreate: true})
	if err == nil || !strings.Contains(err.Error(), "also reserved by VM b") || len(h.f.calls) != 0 {
		t.Errorf("%v %v", err, h.f.calls)
	}
	delete(h.f.vms, "b")
	h.must(t, Options{Name: "c"})
	if h.port(t, "c") != 6769 {
		t.Errorf("port %d", h.port(t, "c"))
	}
}

func TestBusyPortIsNamed(t *testing.T) {
	// Neither a stopped VM nor one without the port yet is stopped, let alone removed.
	for _, stopped := range []bool{true, false} {
		h := newHarness(t)
		h.must(t, Options{Name: "a"})
		o := Options{Name: "a", Recreate: true}
		if stopped {
			h.f.stopped["a"] = true
			h.busy[6768] = true
		} else {
			o.Ports = []Port{{Bind: "127.0.0.1", Host: 8000, Guest: 80}}
			h.busy[8000] = true
		}
		err := h.run(o)
		if err == nil || !strings.Contains(err.Error(), "is in use by nginx (pid 7)") || len(h.f.calls) != 0 {
			t.Errorf("%v %v", err, h.f.calls)
		}
	}
}
