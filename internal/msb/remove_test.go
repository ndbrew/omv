package msb

import (
	"context"
	"io"
	"os"
	"testing"
)

// omv rm relies on msb refusing to remove a running VM, should something start it after rm looked. This needs a
// VM that runs, so scripts/ci/omv.sh calls it.
func TestRemoveStoppedVMRefusesRunning(t *testing.T) {
	name := os.Getenv("OMV_TEST_RUNNING_VM")
	if name == "" {
		t.Skip("OMV_TEST_RUNNING_VM names no running VM")
	}
	dir, err := Dir()
	if err != nil {
		t.Fatal(err)
	}
	b, ctx := New(dir, io.Discard), context.Background()
	if err := b.Setup(ctx); err != nil {
		t.Fatal(err)
	}
	id, err := b.VMID(ctx, name)
	if id == "" || err != nil {
		t.Fatalf("no identity of VM %s: %v", name, err)
	}
	if err := b.RemoveStoppedVM(ctx, name, id); err == nil {
		t.Fatalf("removed running VM %s", name)
	} else {
		t.Log(err)
	}
	if running, err := b.Running(ctx, name); !running || err != nil {
		t.Fatalf("VM %s is not running any more: %v", name, err)
	}
}
