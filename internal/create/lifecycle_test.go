package create

import (
	"context"
	"io"
	"slices"
	"strings"
	"testing"
)

// lifecycle returns a Creator whose fake has a stopped VM "a".
func lifecycle(t *testing.T) (*Creator, *fake) {
	t.Helper()
	f := newFake()
	f.vms["a"], f.stopped["a"] = VM{Name: "a"}, true
	return &Creator{Backend: f, Store: NewStore(t.TempDir()), Out: io.Discard}, f
}

func TestStart(t *testing.T) {
	c, f := lifecycle(t)
	var out strings.Builder
	c.Out = &out
	for _, want := range []string{"VM a is started.", "VM a is already running."} {
		out.Reset()
		if err := c.Start(context.Background(), "a"); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), want) {
			t.Errorf("got %q, want %q", out.String(), want)
		}
	}
	// Booted before anything runs in it, as that would boot it attached.
	if want := []string{"start a", "exec omv-ready", "exec omv-ready"}; !slices.Equal(f.calls, want) {
		t.Errorf("calls %q", f.calls)
	}
}

func TestStartRefused(t *testing.T) {
	c, f := lifecycle(t)
	if err := c.Start(context.Background(), "b"); err == nil || !strings.Contains(err.Error(), "there is no VM b") {
		t.Errorf("unknown VM: %v", err)
	}
	if err := c.Store.Save("c", []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if err := c.Start(context.Background(), "c"); err == nil || !strings.Contains(err.Error(), "--recreate c") {
		t.Errorf("VM that was not finished: %v", err)
	}
	unlock, err := c.Store.Lock()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if err := c.Start(context.Background(), "a"); err == nil || !strings.Contains(err.Error(), "another omv command") {
		t.Errorf("while locked: %v", err)
	}
	if len(f.calls) != 0 {
		t.Errorf("calls %q", f.calls)
	}
}

func TestStop(t *testing.T) {
	c, f := lifecycle(t)
	var out strings.Builder
	c.Out = &out
	stop := func(force bool, want string, calls ...string) {
		t.Helper()
		out.Reset()
		f.calls = nil
		if err := c.Stop(context.Background(), "a", force); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), want) || !slices.Equal(f.calls, calls) {
			t.Errorf("got %q, calls %q", out.String(), f.calls)
		}
	}
	stop(false, "already stopped")
	stop(true, "already stopped")
	f.stopped["a"] = false
	stop(false, "VM a is stopped.", "stop a")
	f.stopped["a"] = false
	stop(true, "VM a is stopped.", "kill a")
}

func TestStopFails(t *testing.T) {
	c, f := lifecycle(t)
	if err := c.Stop(context.Background(), "b", false); err == nil || !strings.Contains(err.Error(), "there is no VM b") {
		t.Errorf("unknown VM: %v", err)
	}
	// A VM that does not shut down is not killed without being asked for.
	f.stopped["a"], f.fail = false, "stop"
	if err := c.Stop(context.Background(), "a", false); err == nil || !strings.Contains(err.Error(), "--force a") {
		t.Errorf("got %v", err)
	}
	if want := []string{"stop a"}; !slices.Equal(f.calls, want) {
		t.Errorf("calls %q", f.calls)
	}
}
