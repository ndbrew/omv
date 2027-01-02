package create

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// Store holds omv's lock, and in dir/recreate the settings of VMs that are being replaced. msb holds the
// settings of every VM; a copy is kept only from before the old VM is removed until the new one is ready.
// They include environment variables, so only their owner can read them.
type Store struct{ dir string }

// NewStore uses omv's directory.
func NewStore(dir string) Store { return Store{dir} }

func (s Store) cacheDir() string { return filepath.Join(s.dir, "recreate") }

// CachePath is where a VM's saved settings are.
func (s Store) CachePath(name string) string { return filepath.Join(s.cacheDir(), name+".json") }

// Lock stops two omv processes from picking the same port or creating the same VM.
func (s Store) Lock() (unlock func(), err error) {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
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

// Save writes a VM's settings, atomically and to the disk: they may soon be the only copy.
func (s Store) Save(name string, config []byte) error {
	if err := os.MkdirAll(s.cacheDir(), 0o700); err != nil {
		return err
	}
	if err := os.Chmod(s.cacheDir(), 0o700); err != nil {
		return err
	}
	// CreateTemp makes the file 0600.
	f, err := os.CreateTemp(s.cacheDir(), ".new-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(config)
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), s.CachePath(name)); err != nil {
		return err
	}
	dir, err := os.Open(s.cacheDir())
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

// Load returns a VM's saved settings, or nil if there are none.
func (s Store) Load(name string) ([]byte, error) {
	data, err := os.ReadFile(s.CachePath(name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

// Delete removes a VM's saved settings.
func (s Store) Delete(name string) error {
	// The settings last, as they are what must not be lost.
	if err := remove(s.stoppedPath(name)); err != nil {
		return err
	}
	return remove(s.CachePath(name))
}

// DeleteSettings removes the saved settings, but not the record that the VM is to be left stopped.
func (s Store) DeleteSettings(name string) error { return remove(s.CachePath(name)) }

// remove removes a file that may not be there.
func remove(path string) error {
	err := os.Remove(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// VMs is what is asked of msb about the VMs that exist.
type VMs interface {
	// List names every VM.
	Names(context.Context) ([]string, error)
	// Config returns the "config" of `msb inspect`.
	Config(ctx context.Context, name string) ([]byte, error)
}

// Usage is the host ports a VM has reserved, the stored secrets it uses and the named volumes it mounts.
type Usage struct {
	Ports   []Port
	Secrets []string
	Volumes []string
}

// Usages returns the Usage of every VM, also of one that is only saved, which keeps its ports.
func (s Store) Usages(ctx context.Context, vms VMs) (map[string]Usage, error) {
	names, err := vms.Names(ctx)
	if err != nil {
		return nil, err
	}
	all := map[string]Usage{}
	add := func(name string, config []byte) error {
		u, err := usage(config)
		if err != nil {
			return fmt.Errorf("read the settings of VM %s: %w", name, err)
		}
		all[name] = u
		return nil
	}
	for _, name := range names {
		config, err := vms.Config(ctx, name)
		if err != nil {
			return nil, err
		}
		if err := add(name, config); err != nil {
			return nil, err
		}
	}
	files, err := os.ReadDir(s.cacheDir())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for _, f := range files {
		name, ok := strings.CutSuffix(f.Name(), ".json")
		if _, exists := all[name]; !ok || exists {
			continue
		}
		config, err := s.Load(name)
		if err != nil {
			return nil, err
		}
		if err := add(name, config); err != nil {
			return nil, err
		}
	}
	return all, nil
}

// firstPort is where the search for an orca serve port starts: Orca's default.
const firstPort = 6768

func serverPort(n int) Port { return Port{Bind: "127.0.0.1", Host: n, Guest: n} }

// reservedBy returns the VM that has reserved a host port, ignoring the VM called except.
func reservedBy(all map[string]Usage, except string, port int, udp bool) string {
	for name, u := range all {
		if name == except {
			continue
		}
		for _, p := range u.Ports {
			if p.Host == port && p.UDP == udp {
				return name
			}
		}
	}
	return ""
}

// pickPort returns a port that no VM has reserved and nothing listens on.
func pickPort(all map[string]Usage, name string, extra []Port, free func(Port) bool) (int, error) {
next:
	for n := firstPort; n <= 65535; n++ {
		if reservedBy(all, name, n, false) != "" {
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
