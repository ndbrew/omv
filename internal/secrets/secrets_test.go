package secrets

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestNew(t *testing.T) {
	s, err := New("GH_TOKEN", "", nil)
	if err != nil || s.Env != "GH_TOKEN" || !slices.Contains(s.Hosts, "api.github.com") ||
		!slices.Equal(s.Headers(), []string{"authorization"}) {
		t.Fatalf("preset: %+v, %v", s, err)
	}
	s, err = New("github-work", "GH_TOKEN", []string{"ghe.example.com"})
	if err != nil || !slices.Equal(s.Hosts, []string{"ghe.example.com"}) || len(s.Headers()) != 1 {
		t.Fatalf("own name and hosts: %+v, %v", s, err)
	}
	for _, bad := range []struct {
		name, env string
		hosts     []string
	}{
		{"OTHER", "", nil},
		{"github-work", "", []string{"a.example.com"}},
		{"-x", "X", []string{"a.example.com"}},
		{"../x", "X", []string{"a.example.com"}},
		{"X", "A-B", []string{"a.example.com"}},
		{"X", "", []string{"*"}},
		{"X", "", []string{"https://a.example.com"}},
	} {
		if _, err := New(bad.name, bad.env, bad.hosts); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func TestStore(t *testing.T) {
	s := NewStore(t.TempDir())
	if all, err := s.List(); err != nil || len(all) != 0 {
		t.Fatal(all, err)
	}
	if err := s.Set(Secret{Name: "a", Env: "A", Hosts: []string{"a.example.com"}}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get("a")
	if err != nil || got.Env != "A" || got.Name != "a" {
		t.Fatal(got, err)
	}
	data, err := os.ReadFile(s.path("a"))
	if err != nil || string(data) != `{"env":"A","hosts":["a.example.com"]}` {
		t.Fatal(string(data), err)
	}
	if err := os.WriteFile(s.path("b"), []byte(`{"env": "sekrit`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get("b"); err == nil || strings.Contains(err.Error(), "sekrit") {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "b"} {
		if err := s.Remove(name); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Get("a"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}
