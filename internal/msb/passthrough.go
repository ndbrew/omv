package msb

import (
	"context"
	"fmt"
	"os"
	"syscall"
)

// Passthrough replaces this process with omv's msb, run with args against omv's storage, so that the terminal,
// signals and exit status are msb's own. It downloads msb first if this version is not installed yet, and
// returns only if it fails.
func (b *Backend) Passthrough(ctx context.Context, args []string) error {
	if err := b.Setup(ctx); err != nil {
		return err
	}
	if err := syscall.Exec(b.msbPath, append([]string{b.msbPath}, args...), os.Environ()); err != nil {
		return fmt.Errorf("run %s: %w", b.msbPath, err)
	}
	return nil
}
