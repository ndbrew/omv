package create

import (
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func TestHolderOfRealPort(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("needs /proc")
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	p := serverPort(l.Addr().(*net.TCPAddr).Port)
	got := portHolder("/proc", p, "a", "/omv/msb")
	if !strings.Contains(got, "(pid "+strconv.Itoa(os.Getpid())+")") {
		t.Errorf("%q", got)
	}
}

// fakeProc has process 42 listening on 127.0.0.1:6768, as /proc shows it on a little-endian machine.
func fakeProc(t *testing.T, cmdline, environ []string) string {
	dir := t.TempDir()
	write := func(path, data string) {
		path = filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("net/tcp", "  sl  local_address rem_address st\n"+
		"   0: 0100007F:1A70 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 99 1\n")
	write("42/cmdline", strings.Join(cmdline, "\x00")+"\x00")
	write("42/environ", strings.Join(environ, "\x00")+"\x00")
	write("42/comm", "libkrun VM\n")
	if err := os.MkdirAll(filepath.Join(dir, "42/fd"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("socket:[99]", filepath.Join(dir, "42/fd/3")); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestHolderOfVMPort(t *testing.T) {
	msb := []string{"/x/msb", "machine", "--name", "a", "--vcpus", "1"}
	tests := []struct {
		name         string
		cmdline, env []string
		vm, want     string
	}{
		{"this VM", msb, []string{"MSB_HOME=/omv/msb"}, "a", "VM a itself"},
		{"another VM", msb, []string{"MSB_HOME=/omv/msb"}, "b", "VM a (pid 42)"},
		{"same name, other omv", msb, []string{"MSB_HOME=/other/msb"}, "a", "also called a (pid 42), but is not this one: its msb directory is /other/msb, and omv's is /omv/msb"},
		{"same name, own msb", msb, []string{"HOME=/home/u"}, "a", "/home/u/.microsandbox"},
		{"other VM, other msb", msb, []string{"MSB_HOME=/other/msb"}, "b", "VM a of another msb, in /other/msb"},
		{"not a VM", []string{"nginx"}, nil, "a", "libkrun VM (pid 42)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := portHolder(fakeProc(t, tt.cmdline, tt.env), serverPort(6768), tt.vm, "/omv/msb")
			if !strings.Contains(got, tt.want) {
				t.Errorf("%q", got)
			}
		})
	}
}

func TestHolderUnseen(t *testing.T) {
	dir := fakeProc(t, nil, nil)
	if err := os.Remove(filepath.Join(dir, "42/fd/3")); err != nil {
		t.Fatal(err)
	}
	if got := portHolder(dir, serverPort(6768), "a", "/omv/msb"); !strings.Contains(got, "user ID 1000") {
		t.Errorf("%q", got)
	}
	if got := portHolder(dir, serverPort(6769), "a", "/omv/msb"); got != "" {
		t.Errorf("%q", got)
	}
}
