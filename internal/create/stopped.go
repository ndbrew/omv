package create

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// A VM that was stopped stays so over an update, also one that fails and is tried again later. While its
// settings are saved, and the VM may be gone, an empty file next to them records that. omv start, pair and stop
// change it, as they say what the user wants now.

func (s Store) stoppedPath(name string) string { return filepath.Join(s.cacheDir(), name+".stopped") }

// Recorded reports whether a VM has saved settings, and if so whether it is to be left stopped.
func (s Store) Recorded(name string) (stopped, saved bool, err error) {
	if _, err := os.Stat(s.CachePath(name)); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
		return false, false, err
	}
	_, err = os.Stat(s.stoppedPath(name))
	if errors.Is(err, fs.ErrNotExist) {
		return false, true, nil
	}
	return err == nil, true, err
}

// SetStopped records whether a VM is to be left stopped. Save makes it durable along with the settings.
func (s Store) SetStopped(name string, stopped bool) error {
	if !stopped {
		return remove(s.stoppedPath(name))
	}
	if err := os.MkdirAll(s.cacheDir(), 0o700); err != nil {
		return err
	}
	return os.WriteFile(s.stoppedPath(name), nil, 0o600)
}

// keptStopped sees that a VM that was stopped does not run after a failed run, and adds what became of it.
func (c *Creator) keptStopped(failed error, name string) error {
	// The run's context may be what failed.
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	exists, err := c.Backend.VMExists(ctx, name)
	if err == nil && exists {
		// It could not be removed. Stopping may work by now.
		err = c.Backend.StopVM(ctx, name)
	}
	if err != nil {
		return fmt.Errorf("%w\nIt was stopped before, and may be running now: omv stop %s stops it", failed, name)
	}
	return fmt.Errorf("%w\nIt was stopped before, and is not running now. omv remembers that: omv update %s leaves "+
		"it stopped once it succeeds", failed, name)
}
