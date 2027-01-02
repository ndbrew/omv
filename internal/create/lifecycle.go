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
	return started, nil
}
