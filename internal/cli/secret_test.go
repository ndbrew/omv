package cli

import (
	"strings"
	"testing"

	"github.com/ndbrew/omv/internal/create"
	"github.com/ndbrew/omv/internal/secrets"
)

func TestListSecrets(t *testing.T) {
	dir := t.TempDir()
	store, vms := secrets.NewStore(dir), create.NewStore(dir)
	for _, name := range []string{"work", "spare"} {
		if err := store.Set(secrets.Secret{Name: name, Env: "TOKEN", Hosts: []string{"a.example.com"}}); err != nil {
			t.Fatal(err)
		}
	}
	// Lock makes the directory that records are saved in.
	unlock, err := vms.Lock()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	for vm, names := range map[string][]string{"b": {"work"}, "a": {"work", "gone"}, "bare": nil} {
		if err := vms.Save(vm, create.Record{Secrets: names}); err != nil {
			t.Fatal(err)
		}
	}
	// Lines with their columns separated by one space.
	list := func(vm string) string {
		var out strings.Builder
		if err := listSecrets(store, vms, vm, &out); err != nil {
			t.Fatal(err)
		}
		var lines []string
		for line := range strings.Lines(out.String()) {
			lines = append(lines, strings.Join(strings.Fields(line), " "))
		}
		return strings.Join(lines, "\n")
	}
	for vm, want := range map[string]string{
		"":     "NAME ENV HOSTS VM\nspare TOKEN a.example.com -\nwork TOKEN a.example.com a,b",
		"a":    "NAME ENV HOSTS\ngone (removed) -\nwork TOKEN a.example.com",
		"bare": "NAME ENV HOSTS",
	} {
		if got := list(vm); got != want {
			t.Errorf("%q: got\n%s\nwant\n%s", vm, got, want)
		}
	}
	if err := listSecrets(store, vms, "none", &strings.Builder{}); err == nil {
		t.Error("listed a VM that does not exist")
	}
}
