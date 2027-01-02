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

// A VM that was stopped stays so over update and create --recreate, also a run that fails and is tried again
// later. While its settings are saved, and the VM may be gone, an empty file next to them records that. omv
// start, pair and stop change it, as they say what the user wants now.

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
	return fmt.Errorf("%w\nIt was stopped before, and is not running now. omv remembers that: omv update %s and omv create "+
		"--recreate %s leave it stopped once they succeed", failed, name, name)
}

// sayStopAgain says before a run that the VM is to be left stopped. todo is what the boot is for.
func (c *Creator) sayStopAgain(name string, p plan, todo string) {
	state := "is stopped"
	if !p.vmExists || p.running {
		state = "was stopped before an update or --recreate that did not finish"
	}
	c.say("VM %s %s. It is booted to %s, then stopped again. You need not start or stop it yourself.", name, state, todo)
}

// stopAgain stops a VM that is to be left stopped, once it got ready, as omv stop does. The VM is not killed if
// that fails; run names what has succeeded by then.
func (c *Creator) stopAgain(ctx context.Context, name, run string) error {
	// build has synced the disks.
	c.say("Stopping VM %s, which was stopped before", name)
	if err := c.Backend.StopVM(ctx, name); err != nil {
		return fmt.Errorf("stop VM %s: %w\nThe %s itself succeeded, but the VM may still be running. Stop it with "+
			"omv stop %s, or kill it with omv stop --force %s, which loses what it had not written to disk yet",
			name, err, run, name, name)
	}
	return nil
}
