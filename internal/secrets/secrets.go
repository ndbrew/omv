// Package secrets keeps what omv knows about each secret: the variable it fills and where it may be sent.
// The values are in msb's host secret store, under the secret's name. A VM only gets a placeholder for each,
// which msb replaces with the value in requests to the secret's own hosts.
package secrets

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Secret is a named secret, without its value.
type Secret struct {
	// Name identifies the secret, also in msb's secret store.
	Name string `json:"-"`
	// Env is the environment variable that holds the placeholder in the VM.
	Env   string   `json:"env"`
	Hosts []string `json:"hosts"`
}

// PassthroughHosts receive placeholders unchanged instead of having the request blocked. An agent that has
// printed its environment sends the placeholders back to its provider in every later request.
var PassthroughHosts = []string{"api.anthropic.com", "api.openai.com", "chatgpt.com"}

// presets are the usual hosts of well-known variables, and the headers their values are sent in.
var presets = map[string]struct{ hosts, headers []string }{
	"GH_TOKEN": {
		hosts:   []string{"github.com", "api.github.com", "uploads.github.com", "raw.githubusercontent.com"},
		headers: []string{"authorization"},
	},
	"CLAUDE_CODE_OAUTH_TOKEN": {[]string{"api.anthropic.com"}, []string{"authorization"}},
	"ANTHROPIC_API_KEY":       {[]string{"api.anthropic.com"}, []string{"authorization", "x-api-key"}},
	"OPENAI_API_KEY":          {[]string{"api.openai.com"}, []string{"authorization"}},
}

var (
	nameRE = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]{0,127}$`)
	envRE  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
	hostRE = regexp.MustCompile(`^(\*\.)?[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+$`)
)

// ValidateName checks a secret's name, which also names its file.
func ValidateName(name string) error {
	if !nameRE.MatchString(name) {
		return fmt.Errorf("invalid secret name %q: use letters, digits, - and _, such as GH_TOKEN or github-work", name)
	}
	return nil
}

// New checks a secret. Env defaults to the name, and hosts to the usual ones of a well-known variable.
func New(name, env string, hosts []string) (Secret, error) {
	if env == "" {
		env = name
	}
	s := Secret{Name: name, Env: env, Hosts: hosts}
	if err := ValidateName(name); err != nil {
		return s, err
	}
	if !envRE.MatchString(env) {
		return s, fmt.Errorf("%q is not an environment variable name; give one with --env", env)
	}
	if len(hosts) == 0 {
		s.Hosts = slices.Clone(presets[env].hosts)
		if len(s.Hosts) == 0 {
			return s, fmt.Errorf("%s has no default hosts; give at least one with --host", env)
		}
	}
	for _, h := range s.Hosts {
		if !hostRE.MatchString(h) {
			return s, fmt.Errorf("invalid host %q: use a name such as api.example.com or *.example.com", h)
		}
	}
	return s, nil
}

// Headers are the header fields the value may be put in; empty means any header.
func (s Secret) Headers() []string { return slices.Clone(presets[s.Env].headers) }

// Store holds the secrets' descriptions in dir/secrets.
type Store struct{ dir string }

// NewStore uses omv's directory.
func NewStore(dir string) Store { return Store{filepath.Join(dir, "secrets")} }

func (s Store) path(name string) string { return filepath.Join(s.dir, name+".json") }

// Set stores or replaces a secret's description.
func (s Store) Set(secret Secret) error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(secret)
	if err != nil {
		return err
	}
	// CreateTemp makes the file 0600.
	f, err := os.CreateTemp(s.dir, ".new-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), s.path(secret.Name))
}

// ErrNotFound is returned for a secret that has not been set.
var ErrNotFound = errors.New("there is no such secret")

// Get reads a secret's description.
func (s Store) Get(name string) (Secret, error) {
	var secret Secret
	if err := ValidateName(name); err != nil {
		return secret, err
	}
	data, err := os.ReadFile(s.path(name))
	if errors.Is(err, fs.ErrNotExist) {
		return secret, fmt.Errorf("%w: %s; add it with: omv secret set %s", ErrNotFound, name, name)
	}
	if err != nil {
		return secret, err
	}
	// Without the file's content in the error, in case a value was put there by hand.
	if json.Unmarshal(data, &secret) != nil || secret.Env == "" || len(secret.Hosts) == 0 {
		return secret, fmt.Errorf("%s is damaged; remove it and set the secret again", s.path(name))
	}
	secret.Name = name
	return secret, nil
}

// List returns every secret, sorted by name.
func (s Store) List() ([]Secret, error) {
	files, err := os.ReadDir(s.dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	var all []Secret
	for _, f := range files {
		name, ok := strings.CutSuffix(f.Name(), ".json")
		if !ok || !nameRE.MatchString(name) {
			continue
		}
		secret, err := s.Get(name)
		if err != nil {
			return nil, err
		}
		all = append(all, secret)
	}
	return all, nil
}

// Remove deletes a secret's description, damaged or not.
func (s Store) Remove(name string) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	err := os.Remove(s.path(name))
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	return err
}
