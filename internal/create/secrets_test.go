package create

import (
	"errors"
	"slices"
	"testing"

	"github.com/ndbrew/omv/internal/secrets"
)

func addSecret(t *testing.T, h *harness, name string) {
	t.Helper()
	s, err := secrets.New(name, "", []string{"api.example.com"})
	if err == nil {
		err = h.Secrets.Set(s)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func secretNames(vm VM) (names []string) {
	for _, s := range vm.Secrets {
		names = append(names, s.Store)
	}
	return names
}

func TestSecrets(t *testing.T) {
	h := newHarness(t)
	h.Secrets = secrets.NewStore(t.TempDir())
	addSecret(t, h, "GH_TOKEN")
	addSecret(t, h, "OTHER")

	h.must(t, Options{Name: "a", Secrets: []string{"GH_TOKEN", "OTHER", "GH_TOKEN"}})
	if got := secretNames(h.f.vms["a"]); !slices.Equal(got, []string{"GH_TOKEN", "OTHER"}) {
		t.Errorf("secrets: %v", got)
	}
	if env := h.f.vms["a"].Env; env["GIT_CONFIG_COUNT"] != "1" {
		t.Errorf("git not set up: %v", env)
	}
	h.must(t, Options{Name: "a", Recreate: true})
	if got := secretNames(h.f.vms["a"]); len(got) != 2 {
		t.Errorf("not kept: %v", got)
	}
	// Naming one keeps the rest.
	h.must(t, Options{Name: "a", Recreate: true, Secrets: []string{"OTHER"}})
	if got := secretNames(h.f.vms["a"]); !slices.Equal(got, []string{"GH_TOKEN", "OTHER"}) {
		t.Errorf("not kept: %v", got)
	}
	h.must(t, Options{Name: "a", Recreate: true, NoSecrets: true, Secrets: []string{"OTHER"}})
	if got := secretNames(h.f.vms["a"]); !slices.Equal(got, []string{"OTHER"}) {
		t.Errorf("not replaced: %v", got)
	}
	if h.f.vms["a"].Env["GIT_CONFIG_COUNT"] != "" {
		t.Error("git set up without GH_TOKEN")
	}

	// A secret that has been removed leaves the VM alone.
	h.f.noValue["OTHER"] = true
	if err := h.run(Options{Name: "a", Recreate: true}); err == nil || len(h.f.calls) != 0 {
		t.Errorf("%v, %v", err, h.f.calls)
	}

	// So does a secret store that cannot be used, but only for a VM with secrets.
	h.f.storeErr = errors.New("locked")
	if err := h.run(Options{Name: "a", Recreate: true, Secrets: []string{"GH_TOKEN"}}); err == nil || len(h.f.calls) != 0 {
		t.Errorf("%v, %v", err, h.f.calls)
	}

	h.must(t, Options{Name: "a", Recreate: true, NoSecrets: true})
	if got := secretNames(h.f.vms["a"]); len(got) != 0 {
		t.Errorf("not dropped: %v", got)
	}
}

func TestNamedSecrets(t *testing.T) {
	h := newHarness(t)
	h.Secrets = secrets.NewStore(t.TempDir())
	for _, name := range []string{"github-work", "github-personal"} {
		s, err := secrets.New(name, "GH_TOKEN", nil)
		if err == nil {
			err = h.Secrets.Set(s)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	for vm, name := range map[string]string{"work": "github-work", "personal": "github-personal"} {
		h.must(t, Options{Name: vm, Secrets: []string{name}})
		got := h.f.vms[vm]
		if len(got.Secrets) != 1 || got.Secrets[0].Store != name || got.Secrets[0].Env != "GH_TOKEN" {
			t.Errorf("%s: %+v", vm, got.Secrets)
		}
		if got.Env["GIT_CONFIG_COUNT"] != "1" {
			t.Errorf("%s: git not set up", vm)
		}
	}
	// A secret for the same variable takes the place of the VM's.
	h.must(t, Options{Name: "work", Recreate: true, Secrets: []string{"github-personal"}})
	if got := secretNames(h.f.vms["work"]); !slices.Equal(got, []string{"github-personal"}) {
		t.Errorf("same variable: %v", got)
	}
	err := h.run(Options{Name: "both", Secrets: []string{"github-work", "github-personal"}})
	if err == nil || len(h.f.calls) != 0 {
		t.Errorf("two values for one variable: %v, %v", err, h.f.calls)
	}
}
