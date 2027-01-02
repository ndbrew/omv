package msb

import (
	"context"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ndbrew/omv/internal/create"
	"github.com/ndbrew/omv/internal/secrets"
)

// configOnly boots VMs with the real SDK and fakes everything else create does before that.
type configOnly struct {
	create.Backend
	msb *Backend
	err error // of CreateVM
}

func (*configOnly) Setup(context.Context) error                        { return nil }
func (*configOnly) CheckSecretStore() error                            { return nil }
func (*configOnly) Names(context.Context) ([]string, error)            { return nil, nil }
func (*configOnly) VerifySecret(string) error                          { return nil }
func (*configOnly) Running(context.Context, string) (bool, error)      { return false, nil }
func (*configOnly) Home() string                                       { return "" }
func (*configOnly) VMExists(context.Context, string) (bool, error)     { return false, nil }
func (*configOnly) VolumeExists(context.Context, string) (bool, error) { return false, nil }
func (*configOnly) CreateVolume(context.Context, string, int, string) error {
	return nil
}
func (*configOnly) RemoveVolume(context.Context, string) error { return nil }
func (*configOnly) Pull(context.Context, string, bool) error   { return nil }
func (c *configOnly) CreateVM(ctx context.Context, vm create.VM) error {
	c.err = c.msb.CreateVM(ctx, vm)
	return c.err
}

// msb refuses some configurations, such as reserved environment variables, which a fake backend accepts. It
// checks them before it pulls the image, so an image that cannot be pulled needs no KVM or network.
func TestMSBAcceptsVMConfig(t *testing.T) {
	// msb's socket paths are limited, so not t.TempDir, whose path holds the test's name.
	home, err := os.MkdirTemp("", "omv")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	t.Setenv("MSB_HOME", home)

	store := secrets.NewStore(t.TempDir())
	if err := store.Set(secrets.Secret{Name: "gh", Env: "GH_TOKEN", Hosts: []string{"github.com"}}); err != nil {
		t.Fatal(err)
	}
	backend := &configOnly{msb: New(home, io.Discard)}
	creator := &create.Creator{
		Backend: backend,
		Store:   create.NewStore(t.TempDir()),
		Secrets: store,
		Images:  create.Images{VM: "invalid.invalid/none:1", Registry: "reg", Tag: "1"},
		Out:     io.Discard,
	}
	err = creator.Run(context.Background(), create.Options{Name: "a", NestedVirt: true, Secrets: []string{"gh"}})
	if err == nil || backend.err == nil || !strings.HasPrefix(backend.err.Error(), "image error") {
		t.Fatalf("msb did not get as far as the image: %v (%v)", backend.err, err)
	}
}

// The same for every setting a recreated VM can carry over.
func TestMSBAcceptsRecreatedVMConfig(t *testing.T) {
	home, err := os.MkdirTemp("", "omv")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	t.Setenv("MSB_HOME", home)
	raw, err := os.ReadFile("../create/testdata/inspect.json")
	if err != nil {
		t.Fatal(err)
	}
	vm, err := create.ParseConfig("a", raw)
	if err != nil {
		t.Fatal(err)
	}
	vm.Image = "invalid.invalid/none:1"
	// The host directory of the fixture does not exist.
	vm.Mounts = slices.DeleteFunc(vm.Mounts, func(m create.Mount) bool { return m.IsDir })
	vm.MaxCPUs, vm.MaxMemoryMiB, vm.Hostname = vm.CPUs+1, vm.MemoryMiB*2, "name"
	vm.IdleTimeout, vm.Labels = time.Hour, map[string]string{"k": "v"}
	if err := New(home, io.Discard).CreateVM(context.Background(), vm); err == nil || !strings.HasPrefix(err.Error(), "image error") {
		t.Fatalf("msb did not get as far as the image: %v", err)
	}
}

// omv rm deletes only volumes that msb says were made for the VM.
func TestVolumeOwner(t *testing.T) {
	home, err := os.MkdirTemp("", "omv")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	t.Setenv("MSB_HOME", home)

	b, ctx := New(home, io.Discard), context.Background()
	for _, tt := range []struct {
		name, owner string
		sizeMiB     int
	}{{"a-home-orca", "a", 1024}, {"a-plain", "a", 0}, {"b-home-orca", "", 1024}, {"data", "", 0}} {
		if err := b.CreateVolume(ctx, tt.name, tt.sizeMiB, tt.owner); err != nil {
			t.Fatal(err)
		}
		if owner, id, err := b.VolumeOwner(ctx, tt.name); owner != tt.owner || id == "" || err != nil {
			t.Errorf("%s: owner %q, identity %q, %v; want %q", tt.name, owner, id, err, tt.owner)
		}
	}
}

// omv rm deletes the volume it checked, not one that took its name since, as omsb can make one.
func TestDestroyVolumeLeavesAReplacement(t *testing.T) {
	home, err := os.MkdirTemp("", "omv")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	t.Setenv("MSB_HOME", home)

	b, ctx := New(home, io.Discard), context.Background()
	if err := b.CreateVolume(ctx, "a-home-orca", 1024, "a"); err != nil {
		t.Fatal(err)
	}
	_, old, err := b.VolumeOwner(ctx, "a-home-orca")
	if err != nil {
		t.Fatal(err)
	}
	if err := b.RemoveVolume(ctx, "a-home-orca"); err != nil {
		t.Fatal(err)
	}
	if err := b.CreateVolume(ctx, "a-home-orca", 0, ""); err != nil {
		t.Fatal(err)
	}
	if err := b.DestroyVolume(ctx, "a-home-orca", old); err == nil {
		t.Error("destroyed the volume that took the name")
	}
	_, id, err := b.VolumeOwner(ctx, "a-home-orca")
	if err != nil || id == old {
		t.Fatalf("identity %q after %q: %v", id, old, err)
	}
	if err := b.DestroyVolume(ctx, "a-home-orca", id); err != nil {
		t.Fatal(err)
	}
	if ok, err := b.VolumeExists(ctx, "a-home-orca"); ok || err != nil {
		t.Errorf("still there: %v", err)
	}
}
