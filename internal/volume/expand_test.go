package volume

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/ndbrew/omv/internal/create"
)

type fake struct {
	volumes map[string]Info
	configs map[string]string // of the VMs
	running map[string]bool
}

func (f *fake) Volume(_ context.Context, name string) (Info, error) {
	v, ok := f.volumes[name]
	if !ok {
		return v, ErrNotFound
	}
	return v, nil
}

func (f *fake) Names(context.Context) ([]string, error) {
	var names []string
	for name := range f.configs {
		names = append(names, name)
	}
	return names, nil
}

func (f *fake) Config(_ context.Context, name string) ([]byte, error) {
	return []byte(f.configs[name]), nil
}
func (f *fake) Running(_ context.Context, vm string) (bool, error) { return f.running[vm], nil }

// image makes a file of fileSize bytes that says it holds an ext4 filesystem of fsSize.
func image(t *testing.T, fsSize, fileSize int64) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "disk.raw")
	sb := make([]byte, 1024)
	le := binary.LittleEndian
	le.PutUint32(sb[0x04:], uint32(fsSize/4096))
	le.PutUint32(sb[0x18:], 2) // 4096-byte blocks
	le.PutUint16(sb[0x38:], 0xef53)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteAt(sb, 1024); err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(fileSize); err != nil {
		t.Fatal(err)
	}
	return path
}

func disk(path string) Info { return Info{Disk: true, Format: "raw", Fstype: "ext4", Image: path} }

// tools stands in for e2fsprogs with scripts that log their arguments and exit with the given status.
func tools(t *testing.T, fsck, resize int) (func(string) (string, error), func() string) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	for name, status := range map[string]int{"e2fsck": fsck, "resize2fs": resize} {
		script := "#!/bin/sh\necho " + name + " \"$@\" >>" + log + "\nexit " + string(rune('0'+status)) + "\n"
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return func(name string) (string, error) { return filepath.Join(dir, name), nil },
		func() string { data, _ := os.ReadFile(log); return string(data) }
}

func expand(t *testing.T, b *fake, look func(string) (string, error), name string, size int64) (string, error) {
	t.Helper()
	var out strings.Builder
	e := Expander{Backend: b, Store: create.NewStore(t.TempDir()), Out: &out, lookPath: look}
	err := e.Expand(context.Background(), name, size)
	return out.String(), err
}

func sizeOf(t *testing.T, path string) int64 {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Size()
}

const g = int64(1) << 30

func TestExpand(t *testing.T) {
	// e2fsck exits with 1 when it has repaired something, such as by replaying the journal.
	for _, fsck := range []int{0, 1} {
		path := image(t, g, g)
		look, log := tools(t, fsck, 0)
		out, err := expand(t, &fake{volumes: map[string]Info{"v": disk(path)}}, look, "v", 2*g)
		if err != nil {
			t.Fatal(err)
		}
		if want := "e2fsck -f -p " + path + "\nresize2fs " + path + "\n"; log() != want {
			t.Errorf("ran %q, want %q", log(), want)
		}
		if got := sizeOf(t, path); got != 2*g {
			t.Errorf("size %d", got)
		}
		if !strings.Contains(out, "Volume v is now 2G.") {
			t.Errorf("output %q", out)
		}
	}
}

// An expand that stopped between growing the file and the filesystem can be run again.
func TestExpandUnfinished(t *testing.T) {
	path := image(t, g, 3*g)
	b := &fake{volumes: map[string]Info{"v": disk(path)}}
	look, log := tools(t, 0, 0)
	if _, err := expand(t, b, look, "v", 2*g); err == nil || !strings.Contains(err.Error(), "at least") {
		t.Errorf("to less than the file: %v", err)
	}
	if log() != "" || sizeOf(t, path) != 3*g {
		t.Error("changed")
	}
	if _, err := expand(t, b, look, "v", 3*g); err != nil {
		t.Fatal(err)
	}
}

func TestExpandRefused(t *testing.T) {
	path := image(t, g, g)
	empty := filepath.Join(t.TempDir(), "empty")
	if err := os.WriteFile(empty, make([]byte, 4096), 0o600); err != nil {
		t.Fatal(err)
	}
	b := &fake{volumes: map[string]Info{
		"v":     disk(path),
		"dir":   {},
		"qcow":  {Disk: true, Format: "qcow2", Fstype: "ext4", Image: path},
		"blank": disk(empty),
	}}
	for _, c := range []struct {
		name string
		size int64
		want string
	}{
		{"v", g, "already 1G; it can only be made larger"},
		{"v", g / 2, "already 1G; it can only be made larger"},
		{"dir", 2 * g, "directory volume"},
		{"qcow", 2 * g, "only raw ext4"},
		{"blank", 2 * g, "no ext4 filesystem"},
		{"nosuch", 2 * g, "omv has no volume nosuch"},
	} {
		look, log := tools(t, 0, 0)
		_, err := expand(t, b, look, c.name, c.size)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s to %d: got %v, want %q", c.name, c.size, err, c.want)
		}
		if log() != "" || sizeOf(t, path) != g {
			t.Errorf("%s to %d: changed", c.name, c.size)
		}
	}
}

func TestExpandInUse(t *testing.T) {
	path := image(t, g, g)
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	// As msb does for a running VM.
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	mounts := `{"mounts":[{"type":"Named","name":"v","guest":"/data"}]}`
	b := &fake{
		volumes: map[string]Info{"v": disk(path)},
		configs: map[string]string{"up": mounts, "down": mounts, "other": `{"mounts":[]}`},
		running: map[string]bool{"up": true, "other": true},
	}
	look, log := tools(t, 0, 0)
	_, err = expand(t, b, look, "v", 2*g)
	if err == nil || !strings.Contains(err.Error(), "in use by running VM up;") || !strings.Contains(err.Error(), "omv stop up") ||
		!strings.Contains(err.Error(), "omv start up") {
		t.Errorf("got %v", err)
	}
	b.configs = nil
	if _, err := expand(t, b, look, "v", 2*g); err == nil || !strings.Contains(err.Error(), "another process") {
		t.Errorf("got %v", err)
	}
	if log() != "" || sizeOf(t, path) != g {
		t.Error("changed")
	}
}

func TestExpandFailures(t *testing.T) {
	missing := func(name string) (string, error) { return "", &exec.Error{Name: name, Err: exec.ErrNotFound} }
	fsckFails, _ := tools(t, 4, 0)
	resizeFails, _ := tools(t, 0, 1)
	for _, c := range []struct {
		look func(string) (string, error)
		size int64
		want string
	}{
		{missing, g, "install e2fsprogs"},
		{fsckFails, g, "was not expanded"},
		{resizeFails, 2 * g, "run the same command again"},
	} {
		path := image(t, g, g)
		_, err := expand(t, &fake{volumes: map[string]Info{"v": disk(path)}}, c.look, "v", 2*g)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("got %v, want %q", err, c.want)
		}
		if got := sizeOf(t, path); got != c.size {
			t.Errorf("%s: size %d", c.want, got)
		}
	}
}

func TestShellQuote(t *testing.T) {
	for in, want := range map[string]string{
		"/h/.local/share/omv/disk.raw": "/h/.local/share/omv/disk.raw",
		"/my vms/disk.raw":             "'/my vms/disk.raw'",
		"/it's/$HOME":                  `'/it'\''s/$HOME'`,
	} {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %s, want %s", in, got, want)
		}
	}
}

// With the real e2fsprogs, where there is one.
func TestExpandExt4(t *testing.T) {
	mke2fs, err := lookTool("mke2fs")
	if errors.Is(err, exec.ErrNotFound) {
		t.Skip("no e2fsprogs")
	}
	if err != nil {
		t.Fatal(err)
	}
	const m = int64(1) << 20
	path := filepath.Join(t.TempDir(), "disk.raw")
	content := filepath.Join(t.TempDir(), "root")
	if err := os.Mkdir(content, 0o700); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(mke2fs, "-q", "-t", "ext4", "-d", content, path, "64M").CombinedOutput(); err != nil {
		t.Fatalf("mke2fs: %v: %s", err, out)
	}
	e := Expander{Backend: &fake{volumes: map[string]Info{"v": disk(path)}}, Store: create.NewStore(t.TempDir()), Out: io.Discard}
	if err := e.Expand(context.Background(), "v", 256*m); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if got, err := ext4Size(f); err != nil || got != 256*m {
		t.Errorf("filesystem of %d bytes, %v", got, err)
	}
}

func TestParseSize(t *testing.T) {
	for s, want := range map[string]int64{"512M": 512 << 20, "20g": 20 << 30, "16384G": maxSize} {
		if got, err := ParseSize(s); err != nil || got != want {
			t.Errorf("%s: %d, %v", s, got, err)
		}
	}
	for _, s := range []string{"", "20", "+5G", "-1G", "0G", "1.5G", "2T", "16385G", "99999999999999999999G"} {
		if _, err := ParseSize(s); err == nil {
			t.Errorf("%q accepted", s)
		}
	}
}
