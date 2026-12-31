package msb

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"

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
func (*configOnly) VMExists(context.Context, string) (bool, error)     { return false, nil }
func (*configOnly) VolumeExists(context.Context, string) (bool, error) { return false, nil }
func (*configOnly) CreateVolume(context.Context, string, int) error    { return nil }
func (*configOnly) RemoveVolume(context.Context, string) error         { return nil }
func (*configOnly) Pull(context.Context, string, bool) error           { return nil }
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
