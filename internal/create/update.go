package create

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
)

// ImageConfig is what an image gives the VMs made from it.
type ImageConfig struct {
	Env     []string // KEY=VALUE
	User    string
	Workdir string
	Labels  map[string]string
}

// Labels that say what an image was built from.
const (
	versionLabel  = "org.opencontainers.image.version"
	revisionLabel = "org.opencontainers.image.revision"
)

// Update moves a VM to the image of c.Images, keeping its volumes and settings. It is the only thing that
// changes the image of a VM. Without yes it asks first, and without a terminal to ask on it fails. A stopped VM
// is booted to finish the update and see the new image get ready, then stopped again.
func (c *Creator) Update(ctx context.Context, name string, yes bool) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	c.defaults()
	unlock, err := c.Store.Lock()
	if err != nil {
		return err
	}
	defer unlock()
	if err := c.Backend.Setup(ctx); err != nil {
		return err
	}

	exists, err := c.Backend.VMExists(ctx, name)
	if err != nil {
		return err
	}
	// Left by a --recreate or an update that did not finish.
	unfinished, err := c.Store.Load(name)
	if err != nil {
		return err
	}
	if !exists && unfinished == nil {
		return fmt.Errorf("there is no VM %s; omv create makes one", name)
	}

	// Whether to stop the VM again, asked before anything changes.
	stopped := false
	if exists {
		running, err := c.Backend.Running(ctx, name)
		if err != nil {
			return err
		}
		stopped = !running
	}

	// What --recreate would make: the VM as it is, on its own image.
	p, err := c.plan(ctx, Options{Name: name, Recreate: true})
	if err != nil {
		return err
	}
	saved, err := ParseConfig(name, p.saved)
	if err != nil {
		return err
	}
	oldConfig, err := c.keepImage(ctx, p.vm.Image, saved)
	if err != nil {
		return fmt.Errorf("%w\nNothing was changed", err)
	}

	target := c.Images.VM
	c.say("Pulling %s", target)
	if err := c.Backend.Pull(ctx, target, c.Images.CachedOK); err != nil {
		return fmt.Errorf("pull %s: %w\nNothing was changed", target, err)
	}
	digest, err := c.Backend.ImageDigest(ctx, target)
	if err != nil {
		return err
	}
	if digest == "" {
		return fmt.Errorf("msb does not have %s after pulling it\nNothing was changed", target)
	}
	// A VM that was never finished is not up to date, whatever its image.
	if digest == saved.ImageDigest && unfinished == nil {
		c.say("VM %s is already up to date: it runs %s (%s). Nothing was changed.", name, target, digest)
		return nil
	}
	targetConfig, err := c.Backend.ImageConfig(ctx, target)
	if err != nil {
		return fmt.Errorf("read %s: %w\nNothing was changed", target, err)
	}

	c.say("\nUpdate of VM %s:", name)
	c.say("  current  %s", describeImage(saved.Image, saved.ImageDigest, oldConfig))
	c.say("  target   %s", describeImage(target, digest, targetConfig))
	c.say("\nWarning: the update is not backward compatible. The new image may migrate the home directory, " +
		"changes the Orca version and cannot simply be undone. Its volumes, port, pairing, secrets and settings " +
		"are kept; anything else in it is reset.")
	switch {
	case !p.vmExists:
		c.say("There is no VM %s at the moment, as an earlier update or --recreate did not finish. It is made and "+
			"left running.", name)
	case stopped:
		c.say("VM %s is stopped. It is booted to finish the update and check that the new image gets ready, then "+
			"stopped again. You need not start or stop it yourself.", name)
	default:
		c.say("VM %s is running. It is restarted, which ends its running agent sessions, and is running afterwards. "+
			"You need not stop it first.", name)
	}
	if err := c.confirm(ctx, name, yes); err != nil {
		return err
	}

	withoutImageDefaults(&p.vm, oldConfig)
	p.vm.Image, p.vm.ImageDigest = target, digest
	p.stopped = stopped

	if p.vmExists {
		if err := c.removeOld(ctx, name, p); err != nil {
			return fmt.Errorf("%w\nThe update failed. The volumes of VM %s are unchanged", err, name)
		}
	} else if err := c.checkPorts(name, p.vm.Ports); err != nil {
		return fmt.Errorf("%w\nNothing was changed", err)
	}

	var created []string // volumes made by this run
	madeVM := false
	url, err := c.build(ctx, p, &created, &madeVM)
	if err != nil {
		cleanErr := c.cleanUp(name, p, created, madeVM)
		c.describe(p.vm)
		failed := updateFailed(err, name, c.Store.CachePath(name), madeVM, cleanErr)
		if stopped {
			failed = stoppedBefore(failed, name, cleanErr)
		}
		return errors.Join(failed, cleanErr)
	}
	if err := c.Store.Delete(name); err != nil {
		return err
	}
	var stopErr error
	if stopped {
		// As omv stop does, and build has synced the disks. The VM is not killed if it does not stop.
		c.say("Stopping VM %s, which was stopped before the update", name)
		stopErr = c.Backend.StopVM(ctx, name)
	}
	// Before the pairing URL, which stays at the end.
	c.describe(p.vm)
	address := p.vm.Env["OMV_PAIRING_ADDRESS"]
	switch {
	case stopErr != nil:
		c.say("\nVM %s is updated, but is not stopped.", name)
	case stopped:
		c.say("\nVM %s is updated, and stopped as before. omv start %s starts it; orca serve then listens on "+
			"127.0.0.1:%d and tells clients to use %s.", name, name, p.port, address)
	default:
		c.say("\nVM %s is updated. orca serve listens on 127.0.0.1:%d and tells clients to use %s.", name, p.port, address)
	}
	c.say("Clients that were paired with it still are. The pairing URL (keep it secret):\n\n  %s", url)
	if stopErr != nil {
		return fmt.Errorf("stop VM %s: %w\nThe update itself succeeded, but the VM may still be running. Stop it with "+
			"omv stop %s, or kill it with omv stop --force %s, which loses what it had not written to disk yet",
			name, stopErr, name, name)
	}
	return nil
}

// keepImage returns what the image of the saved VM gives it. ref names that image. It also keeps the image
// under its digest, which a newer image cannot take over, so that the VM can be made from it again.
func (c *Creator) keepImage(ctx context.Context, ref string, saved VM) (ImageConfig, error) {
	var config ImageConfig
	if err := c.Backend.Pull(ctx, ref, true); err != nil {
		return config, fmt.Errorf("pull %s, which VM %s runs: %w", ref, saved.Name, err)
	}
	config, err := c.Backend.ImageConfig(ctx, ref)
	if err != nil {
		return config, fmt.Errorf("read the image VM %s runs: %w", saved.Name, err)
	}
	if byDigest := atDigest(saved.Image, saved.ImageDigest); byDigest != ref {
		// An image that was only loaded, and is in no registry, cannot be pulled by its digest.
		if err := c.Backend.Pull(ctx, byDigest, true); err != nil {
			c.say("Warning: could not keep a copy of the image VM %s runs (%v). Going back to it after the "+
				"update may not be possible.", saved.Name, err)
		}
	}
	return config, ctx.Err()
}

// updateFailed says what state a failed update left the VM and its volumes in, and how to get it back.
func updateFailed(err error, name, saved string, booted bool, cleanErr error) error {
	if cleanErr != nil {
		return fmt.Errorf("%w\nThe update failed, and VM %s could not be removed: it may still exist, on the new "+
			"image, without being ready. Its volumes are kept. Fix the problem, then run `omv update %s` again",
			err, name, name)
	}
	volumes := "its volumes are unchanged"
	back := "to go back to the image it had"
	if booted {
		volumes = "its volumes are kept, but the new image may have started and changed the home volume"
		back += ", which may not work with a changed home volume"
	}
	return fmt.Errorf("%w\nThe update failed. VM %s is removed; %s. Its settings are saved in %s.\nFix the problem, "+
		"then run `omv update %s` to try again, or `omv create --recreate %s` %s",
		err, name, volumes, saved, name, name, back)
}

// stoppedBefore adds to a failed update of a stopped VM what becomes of that.
func stoppedBefore(failed error, name string, cleanErr error) error {
	if cleanErr != nil {
		return fmt.Errorf("%w\nIt was stopped before the update, and may be running now: omv stop %s stops it",
			failed, name)
	}
	return fmt.Errorf("%w\nIt was stopped before the update. Either command leaves it running; omv stop %s stops it",
		failed, name)
}

// confirm asks whether to go on with an update, unless yes.
func (c *Creator) confirm(ctx context.Context, name string, yes bool) error {
	if yes {
		return nil
	}
	if !c.Interactive {
		return fmt.Errorf("VM %s was not updated: without a terminal, confirm with --yes\nNothing was changed", name)
	}
	answer, err := c.ask(ctx, fmt.Sprintf("Update VM %s? [y/N] ", name))
	if err != nil {
		return err
	}
	if a := strings.ToLower(answer); a != "y" && a != "yes" {
		return errCancelled
	}
	return nil
}

// describeImage names an image, with the version and commit it says it was built from.
func describeImage(ref, digest string, config ImageConfig) string {
	s := ref
	if !strings.Contains(s, "@") {
		s += " " + digest
	}
	var known []string
	if v := config.Labels[versionLabel]; v != "" {
		known = append(known, "version "+shown(v))
	}
	if v := config.Labels[revisionLabel]; v != "" {
		known = append(known, "commit "+shown(v))
	}
	if len(known) > 0 {
		s += " (" + strings.Join(known, ", ") + ")"
	}
	return s
}

// withoutImageDefaults drops the settings a VM has only because its image set them. msb records them like
// any other, so they would override those of another image. A value that differs was set on the VM.
func withoutImageDefaults(vm *VM, image ImageConfig) {
	for _, kv := range image.Env {
		if k, v, ok := strings.Cut(kv, "="); ok && vm.Env[k] == v {
			delete(vm.Env, k)
		}
	}
	if vm.User == image.User {
		vm.User = ""
	}
	if vm.Workdir == image.Workdir {
		vm.Workdir = ""
	}
	maps.DeleteFunc(vm.Labels, func(k, v string) bool {
		got, ok := image.Labels[k]
		return ok && got == v
	})
}
