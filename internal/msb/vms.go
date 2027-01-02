package msb

import (
	"context"
	"path/filepath"

	m "github.com/superradcompany/microsandbox/sdk/go"
)

// Home is omv's msb directory.
func (b *Backend) Home() string { return filepath.Join(b.dir, "msb") }

// Running reports whether a VM is running.
func (b *Backend) Running(ctx context.Context, name string) (bool, error) {
	sb, err := m.GetSandbox(ctx, name)
	if err != nil {
		return false, err
	}
	status, err := sb.Status(ctx)
	if err != nil {
		return false, err
	}
	return !stopped(status), nil
}

func stopped(s m.SandboxStatus) bool {
	return s == m.SandboxStatusStopped || s == m.SandboxStatusCrashed
}
