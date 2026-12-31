package create

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// Record is what omv remembers about a VM besides what msb stores, so that the VM keeps its ports
// reserved while it is stopped or being replaced.
type Record struct {
	Port  int    `json:"port"` // orca serve, the same on the host and in the VM
	Ports []Port `json:"ports,omitempty"`
	// Secrets are names only; the values stay in the secret store.
	Secrets []string `json:"secrets,omitempty"`
	// Recreating is set while --recreate has no VM to show for the volumes it keeps.
	Recreating bool `json:"recreating,omitempty"`
}

// Store holds the records in dir/vms.
type Store struct{ dir string }

// NewStore uses omv's directory.
func NewStore(dir string) Store { return Store{dir} }

func (s Store) path(name string) string { return filepath.Join(s.dir, "vms", name+".json") }

// Lock stops two omv processes from picking the same port or creating the same VM.
func (s Store) Lock() (unlock func(), err error) {
	if err := os.MkdirAll(filepath.Join(s.dir, "vms"), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(s.dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("another omv command is running; try again when it has finished")
	}
	return func() { f.Close() }, nil
}

// All returns every record by VM name.
func (s Store) All() (map[string]Record, error) {
	files, err := os.ReadDir(filepath.Join(s.dir, "vms"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	records := map[string]Record{}
	for _, f := range files {
		name, ok := strings.CutSuffix(f.Name(), ".json")
		if !ok {
			continue
		}
		data, err := os.ReadFile(s.path(name))
		if err != nil {
			return nil, err
		}
		var r Record
		if err := json.Unmarshal(data, &r); err != nil {
			return nil, fmt.Errorf("%s: %w", s.path(name), err)
		}
		records[name] = r
	}
	return records, nil
}

// Save writes a record atomically.
func (s Store) Save(name string, r Record) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path(name) + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path(name))
}

// Delete removes a record.
func (s Store) Delete(name string) error {
	err := os.Remove(s.path(name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// firstPort is where the search for an orca serve port starts: Orca's default.
const firstPort = 6768

// portFree reports whether nothing on the host listens where p would.
func portFree(p Port) bool {
	addr := net.JoinHostPort(p.Bind, strconv.Itoa(p.Host))
	if p.UDP {
		c, err := net.ListenPacket("udp", addr)
		if err != nil {
			return false
		}
		c.Close()
		return true
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return false
	}
	l.Close()
	return true
}

func serverPort(n int) Port { return Port{Bind: "127.0.0.1", Host: n, Guest: n} }

// reservedBy returns the VM that has reserved a host port, ignoring the VM called except.
func reservedBy(records map[string]Record, except string, port int, udp bool) string {
	for name, r := range records {
		if name == except {
			continue
		}
		if r.Port == port && !udp {
			return name
		}
		for _, p := range r.Ports {
			if p.Host == port && p.UDP == udp {
				return name
			}
		}
	}
	return ""
}

// pickPort returns a port that no VM has reserved and nothing listens on.
func pickPort(records map[string]Record, name string, extra []Port, free func(Port) bool) (int, error) {
next:
	for n := firstPort; n <= 65535; n++ {
		if reservedBy(records, name, n, false) != "" {
			continue
		}
		for _, p := range extra {
			if !p.UDP && (p.Host == n || p.Guest == n) {
				continue next
			}
		}
		if free(serverPort(n)) {
			return n, nil
		}
	}
	return 0, errors.New("no free port for orca serve")
}
