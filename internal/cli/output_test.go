package cli

import (
	"context"
	"io"
	"os"
	"syscall"
	"testing"
)

// With an empty home, ls writes to stderr by default and stdout for JSON.
// Both writes report errors, so we can exercise closed pipes without msb.
func TestListClosedOutput(t *testing.T) {
	t.Setenv("OMV_HOME", t.TempDir())
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	r.Close()
	defer w.Close()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	syscall.Close(fds[0])
	socket := os.NewFile(uintptr(fds[1]), "socket")
	defer socket.Close()

	for _, closed := range []*os.File{w, socket} {
		if err := runList(context.Background(), nil, io.Discard, closed); err != nil {
			t.Errorf("stderr %s: %v", closed.Name(), err)
		}
		if err := runList(context.Background(), []string{"--format", "json"}, closed, io.Discard); err != nil {
			t.Errorf("stdout %s: %v", closed.Name(), err)
		}
	}
}

func TestListRedirectedStderr(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	fd, err := syscall.Dup(int(w.Fd())) // as in 2>&1
	if err != nil {
		t.Fatal(err)
	}
	dup := os.NewFile(uintptr(fd), "stderr")
	defer dup.Close()
	if out, errOut := listOutputs(w, dup); out != errOut {
		t.Error("os/exec would copy a merged stream through two pipes")
	}
	otherR, otherW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer otherR.Close()
	defer otherW.Close()
	if out, errOut := listOutputs(w, otherW); out == errOut {
		t.Error("independent stdout and stderr were merged")
	}
}
