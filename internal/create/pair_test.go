package create

import (
	"context"
	"strings"
	"testing"
)

// Of create, create --recreate and update, none prints the pairing URL or the pairing address, and all say how
// to get them from omv pair, which works afterwards.
func TestOnlyPairPrintsTheURLAndAddress(t *testing.T) {
	const (
		running = "To pair an Orca client, run `omv pair a`."
		stopped = "To pair an Orca client, run `omv start a`, then `omv pair a`."
	)
	create := func(h *harness) error { return h.run(Options{Name: "a"}) }
	recreate := func(h *harness) error { return h.run(Options{Name: "a", Recreate: true}) }
	update := func(h *harness) error { return h.update(true) }
	for _, tc := range []struct {
		name          string
		run           func(*harness) error
		stopped       bool
		fail          string
		want          string // how to pair, if the VM got ready
		configuration bool
	}{
		{"create", create, false, "", running, false},
		{"recreate", recreate, false, "", running, true},
		{"recreate of a stopped VM", recreate, true, "", stopped, true},
		{"recreate that cannot stop the VM again", recreate, true, "stop", running, true},
		{"failed recreate", recreate, false, "create", "", true},
		{"update", update, false, "", running, true},
		{"update of a stopped VM", update, true, "", stopped, true},
		{"update that cannot stop the VM again", update, true, "stop", running, true},
		{"failed update", update, false, "create", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := updatable(t)
			if tc.name == "create" {
				h = newHarness(t)
			} else {
				h.f.stopped["a"] = tc.stopped
			}
			h.out.Reset()
			h.f.fail = tc.fail
			err := tc.run(h)
			if (err != nil) != (tc.fail != "") {
				t.Fatal(err)
			}
			out := h.out.String()
			if err != nil {
				out += err.Error()
			}
			for _, secret := range []string{"orca://", "192.0.2.5", "OMV_PAIRING_ADDRESS"} {
				if strings.Contains(out, secret) {
					t.Errorf("%q in\n%s", secret, out)
				}
			}
			if tc.configuration != strings.Contains(out, "OMV_ORCA_PORT=") {
				t.Errorf("configuration shown: want %v\n%s", tc.configuration, out)
			}
			if tc.want == "" {
				return
			}
			if !strings.HasSuffix(h.out.String(), tc.want+"\n") {
				t.Errorf("does not end with %q:\n%s", tc.want, out)
			}
			h.f.fail, h.f.stopped["a"] = "", false
			if url, err := h.Pair(context.Background(), "a"); err != nil || url != "orca://pair?code=x" {
				t.Errorf("omv pair: %q, %v", url, err)
			}
		})
	}
}
