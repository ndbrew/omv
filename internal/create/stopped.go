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
// later. An empty file records that: next to the saved settings, while the VM may be gone, and on its own if the
// VM got ready but could not be stopped again. omv start and stop change it, as they say what the user wants now.

func (s Store) stoppedPath(name string) string { return filepath.Join(s.cacheDir(), name+".stopped") }

// Recorded reports whether it is recorded that a VM is to be left stopped, and whether it has saved settings.
func (s Store) Recorded(name string) (stopped, saved bool, err error) {
	if stopped, err = exists(s.stoppedPath(name)); err != nil {
		return false, false, err
	}
	saved, err = exists(s.CachePath(name))
	return stopped, saved, err
}

func exists(path string) (bool, error) {
	_, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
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
	const unfinished = "was stopped before an update or --recreate that did not finish"
	if p.running {
		c.say("VM %s is running, but %s. It is restarted, which ends its running agent sessions, to %s, and is "+
			"stopped afterwards. To keep it running instead, run omv start %s first.", name, unfinished, todo, name)
		return
	}
	state := "is stopped"
	if !p.vmExists {
		state = unfinished
	}
	c.say("VM %s %s. It is booted to %s, then stopped again. You need not start or stop it yourself.", name, state, todo)
}

// stopAgain stops a VM that is to be left stopped, as omv stop does; it is not killed. Ctrl-C does not prevent
// it, and nothing is written first, as that ends omv if nothing reads it. run names what has succeeded.
func (c *Creator) stopAgain(ctx context.Context, name, run string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	if err := c.Backend.StopVM(ctx, name); err != nil {
		return fmt.Errorf("stop VM %s: %w\nThe %s itself succeeded, but the VM may still be running. Stop it with "+
			"omv stop %s, or kill it with omv stop --force %s, which loses what it had not written to disk yet",
			name, err, run, name, name)
	}
	return nil
}

// finish ends a run whose VM got ready: it stops one that is to be left stopped, and only then forgets what was
// saved for the run. A stop that fails stays recorded, for omv update to try again.
func (c *Creator) finish(ctx context.Context, name string, leaveStopped bool, run string) (stopErr, err error) {
	if !leaveStopped {
		return nil, c.Store.Delete(name)
	}
	if stopErr = c.stopAgain(ctx, name, run); stopErr != nil {
		return stopErr, c.Store.DeleteSettings(name)
	}
	if err := c.Store.Delete(name); err != nil {
		return nil, err
	}
	c.say("Stopped VM %s again, as it was before", name)
	return nil, nil
}

// stopPending stops a VM that an earlier run could not stop again, once the user agrees.
func (c *Creator) stopPending(ctx context.Context, name string, yes bool) error {
	c.say("It is running, but is to be stopped: an earlier update or --recreate could not stop it again. Stopping "+
		"it ends its running agent sessions. To keep it running instead, run omv start %s.", name)
	if err := c.confirm(ctx, yes, "Stop VM "+name+"?", "VM "+name+" was not stopped"); err != nil {
		return err
	}
	if err := c.stopAgain(ctx, name, "update"); err != nil {
		return err
	}
	if err := c.Store.SetStopped(name, false); err != nil {
		return err
	}
	c.say("VM %s is stopped.", name)
	return nil
}
