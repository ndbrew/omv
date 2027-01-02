package msb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	m "github.com/superradcompany/microsandbox/sdk/go"

	"github.com/ndbrew/omv/internal/create"
)

// output runs msb and returns what it wrote to stdout.
func (b *Backend) output(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, b.msbPath, args...)
	cmd.Stderr = b.out
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("msb %s: %w", args[0], err)
	}
	return out, nil
}

// Names names omv's VMs. Before omv has ever run msb there are none, and nothing is downloaded.
func (b *Backend) Names(ctx context.Context) ([]string, error) {
	if _, err := os.Stat(filepath.Join(b.dir, "msb")); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if b.msbPath == "" {
		if err := b.Setup(ctx); err != nil {
			return nil, err
		}
	}
	out, err := b.output(ctx, "list", "--quiet")
	return strings.Fields(string(out)), err
}

// Config returns a VM's settings as `msb inspect` reports them. The SDK's view leaves some out. Setup must
// have run.
func (b *Backend) Config(ctx context.Context, name string) ([]byte, error) {
	config, _, err := b.inspect(ctx, name)
	return config, err
}

// ActiveConfig returns the settings a VM that is not stopped runs with, or nil if msb does not say.
func (b *Backend) ActiveConfig(ctx context.Context, name string) ([]byte, error) {
	_, active, err := b.inspect(ctx, name)
	return active, err
}

// inspect returns the "config" and "active_config" of `msb inspect`, the latter nil if it is null.
func (b *Backend) inspect(ctx context.Context, name string) (config, active []byte, err error) {
	out, err := b.output(ctx, "inspect", name, "--format", "json")
	if err != nil {
		return nil, nil, err
	}
	return parseInspect(name, out)
}

func parseInspect(name string, out []byte) (config, active []byte, err error) {
	var inspected struct {
		Config json.RawMessage `json:"config"`
		Active json.RawMessage `json:"active_config"`
	}
	if err := json.Unmarshal(out, &inspected); err != nil || len(inspected.Config) == 0 {
		// Without the output in the error, as it holds the VM's environment.
		return nil, nil, fmt.Errorf("msb inspect %s: no config in its output", name)
	}
	if string(inspected.Active) == "null" {
		inspected.Active = nil
	}
	return inspected.Config, inspected.Active, nil
}

// ImageConfig returns what an image msb has gives the VMs made from it.
func (b *Backend) ImageConfig(ctx context.Context, image string) (create.ImageConfig, error) {
	d, err := m.Image.Inspect(ctx, image)
	if err != nil || d.Config == nil {
		return create.ImageConfig{}, err
	}
	return create.ImageConfig{Env: d.Config.Env, User: d.Config.User, Workdir: d.Config.WorkingDir, Labels: d.Config.Labels}, nil
}

// ImageDigest returns the manifest digest of an image msb has, or "" if it does not have it.
func (b *Backend) ImageDigest(ctx context.Context, image string) (string, error) {
	h, err := m.Image.Get(ctx, image)
	if m.IsKind(err, m.ErrImageNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return h.ManifestDigest(), nil
}
