package create

import (
	"context"
	"fmt"
)

// Start boots a stopped VM, which keeps running after omv exits, and waits for orca serve.
func (c *Creator) Start(ctx context.Context, name string) error {
	if err := c.find(ctx, name); err != nil {
		return err
	}
	started, err := c.boot(ctx, name)
	if err != nil {
		return err
	}
	c.say("Waiting for orca serve")
	if err := c.Backend.Exec(ctx, name, orcaCommand("omv-ready")); err != nil {
		return fmt.Errorf("wait for orca serve: %w\nVM %s is running", err, name)
	}
	if started {
		c.say("VM %s is started.", name)
	} else {
		c.say("VM %s is already running.", name)
	}
	return nil
}

// find fails unless msb has the VM.
func (c *Creator) find(ctx context.Context, name string) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	if err := c.Backend.Setup(ctx); err != nil {
		return err
	}
	exists, err := c.Backend.VMExists(ctx, name)
	if err != nil || exists {
		return err
	}
	saved, err := c.Store.Load(name)
	if err != nil {
		return err
	}
	if saved != nil {
		return fmt.Errorf("there is no VM %s: a --recreate or update of it did not finish; omv create --recreate %s makes it", name, name)
	}
	return fmt.Errorf("there is no VM %s", name)
}

// boot is how omv starts a VM that exists. It reports whether the VM was not running. The lock is not held
// while orca serve comes up.
func (c *Creator) boot(ctx context.Context, name string) (bool, error) {
	unlock, err := c.Store.Lock()
	if err != nil {
		return false, err
	}
	defer unlock()
	started, err := c.Backend.StartVM(ctx, name)
	if err != nil {
		return false, fmt.Errorf("start VM %s: %w", name, err)
	}
	// It is wanted running now, whatever was recorded.
	if err := c.Store.SetStopped(name, false); err != nil {
		c.say("Warning: could not record that VM %s is to run: %v", name, err)
	}
	return started, nil
}

// Stop shuts a VM down cleanly, so that what it wrote reaches its disks. force kills it instead, as for one
// that does not shut down.
func (c *Creator) Stop(ctx context.Context, name string, force bool) error {
	if err := c.find(ctx, name); err != nil {
		return err
	}
	unlock, err := c.Store.Lock()
	if err != nil {
		return err
	}
	defer unlock()
	running, err := c.Backend.Running(ctx, name)
	if err != nil {
		return err
	}
	if !running {
		c.say("VM %s is already stopped.", name)
		return c.recordStopped(name)
	}
	if force {
		c.say("Killing VM %s", name)
		if err := c.Backend.KillVM(ctx, name); err != nil {
			return fmt.Errorf("kill VM %s: %w", name, err)
		}
	} else {
		c.say("Stopping VM %s", name)
		if err := c.Backend.StopVM(ctx, name); err != nil {
			return fmt.Errorf("stop VM %s: %w\nIt may still be running. Try again, or kill it with omv stop --force %s, "+
				"which loses what it had not written to disk yet", name, err, name)
		}
	}
	c.say("VM %s is stopped.", name)
	return c.recordStopped(name)
}

// recordStopped records that the user wants a VM stopped, once it is: also if a run that did not finish left it
// behind. Without saved settings the VM says so itself.
func (c *Creator) recordStopped(name string) error {
	_, saved, err := c.Store.Recorded(name)
	if err == nil {
		err = c.Store.SetStopped(name, saved)
	}
	if err != nil {
		return fmt.Errorf("VM %s is stopped, but omv could not record that: %w", name, err)
	}
	return nil
}
