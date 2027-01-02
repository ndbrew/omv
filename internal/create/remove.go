package create

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// RemoveOptions are the options of `omv rm`.
type RemoveOptions struct {
	Volumes bool // delete the VM's own volumes too
	Yes     bool // do not ask
}

// removal is what Remove found before changing anything.
type removal struct {
	name         string
	vmID         string   // of the VM msb has, or ""
	exists       bool     // msb has the VM
	saved        bool     // omv has saved settings of it, or a record that it is to be left stopped
	volumes      bool     // --volumes
	delete, keep []string // volumes
	unowned      []string // named like the VM's own, but not shown to be made for it
	// volumeIDs are the identities of the volumes, as the user was shown them.
	volumeIDs map[string]string
}

// Remove removes a VM and what omv saved about it, which frees its ports. Its volumes are kept unless
// o.Volumes, which deletes those omv made for it, never others it mounts. A volume omv made says so in a label;
// if one named like the VM's own does not, o.Volumes is refused. It asks before deleting a volume. Until the
// answer, nothing changes. Like docker and msb, it refuses a VM that is not stopped, also one that something else
// started meanwhile: it never stops one.
//
// A VM that only a --recreate or update that did not finish knows is removed too, and with o.Volumes so are the
// volumes left of a VM that was removed before.
func (c *Creator) Remove(ctx context.Context, name string, o RemoveOptions) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	unlock, err := c.Store.Lock()
	if err != nil {
		return err
	}
	defer unlock()
	if err := c.Backend.Setup(ctx); err != nil {
		return err
	}
	r, err := c.planRemoval(ctx, name, o)
	if err != nil {
		return err
	}
	if err := c.confirmRemoval(ctx, r, o.Yes); err != nil {
		return err
	}
	// Without a question, or with only saved settings to remove, nothing else would see a Ctrl-C.
	if ctx.Err() != nil {
		return errCancelled
	}
	// The question may have waited long, and omsb takes no lock: check again before anything changes.
	if err := c.recheck(ctx, r); err != nil {
		return err
	}

	if r.exists {
		c.say("Removing VM %s", name)
		// Not RemoveVM: it may run again, as omv pair takes no lock and boots one that stops under it.
		if err := c.Backend.RemoveStoppedVM(ctx, name, r.vmID); err != nil {
			if running, e := c.Backend.Running(ctx, name); e == nil && running {
				return errNotStopped(name)
			}
			return fmt.Errorf("remove VM %s: %w\nIts volumes are unchanged", name, err)
		}
	}
	if err := c.Store.Delete(name); err != nil {
		return fmt.Errorf("remove the saved settings of VM %s: %w\nIts volumes are unchanged. Run this again", name, err)
	}
	var failed []error
	for _, v := range r.delete {
		// Again, right before its delete: removing the VM and the volumes before this one takes a while.
		if err := c.stillOwns(ctx, name, v, r.volumeIDs[v]); err != nil {
			failed = append(failed, err)
			continue
		}
		c.say("Deleting volume %s", v)
		if err := c.Backend.DestroyVolume(ctx, v, r.volumeIDs[v]); err != nil {
			failed = append(failed, fmt.Errorf("delete volume %s: %w", v, err))
		}
	}

	switch {
	case r.exists:
		c.say("VM %s is removed.", name)
	case r.saved:
		c.say("The saved settings of VM %s are removed.", name)
	}
	c.sayKept(ctx, r)
	if len(failed) > 0 {
		return fmt.Errorf("%w\nomv rm --volumes %s tries again", errors.Join(failed...), name)
	}
	return nil
}

// planRemoval finds what there is of a VM. It changes nothing.
func (c *Creator) planRemoval(ctx context.Context, name string, o RemoveOptions) (removal, error) {
	r := removal{name: name, volumes: o.Volumes, volumeIDs: map[string]string{}}
	var err error
	if r.vmID, err = c.Backend.VMID(ctx, name); err != nil {
		return r, err
	}
	if r.exists = r.vmID != ""; r.exists {
		if err := c.checkStopped(ctx, name); err != nil {
			return r, err
		}
	}
	config, err := c.Store.Load(name)
	if err != nil {
		return r, err
	}
	// The record that it is to be left stopped can be all that is left, as after a removal that failed.
	stopped, _, err := c.Store.Recorded(name)
	if err != nil {
		return r, err
	}
	r.saved = config != nil || stopped

	// The volumes named like the VM's own, and of those the ones omv did not make for it. A name proves nothing:
	// -v makes a volume of any name.
	var named, unowned []string
	for _, v := range ownVolumes {
		volume := name + v.suffix
		ok, err := c.Backend.VolumeExists(ctx, volume)
		if err != nil {
			return r, err
		}
		if !ok {
			continue
		}
		named = append(named, volume)
		owner, id, err := c.Backend.VolumeOwner(ctx, volume)
		r.volumeIDs[volume] = id
		if err != nil {
			c.say("Warning: cannot tell which VM volume %s was made for: %v", volume, err)
		}
		if err != nil || owner != name {
			unowned = append(unowned, volume)
		}
	}
	if !r.exists && !r.saved {
		switch {
		case len(named) == 0:
			return r, fmt.Errorf("there is no VM %s", name)
		case len(unowned) > 0:
			return r, fmt.Errorf("there is no VM %s. These volumes are named like its own: %s\nomv cannot show that it made "+
				"%s for it, so it does not delete them. omsb volume rm VOLUME deletes one you no longer need",
				name, strings.Join(named, ", "), strings.Join(unowned, ", "))
		case !o.Volumes:
			return r, fmt.Errorf("there is no VM %s, but these volumes of it are kept: %s\nomv rm --volumes %s deletes them",
				name, strings.Join(named, ", "), name)
		}
	}
	if o.Volumes && len(unowned) > 0 {
		return r, fmt.Errorf("omv cannot show that it made these volumes for VM %s, so it does not delete them: %s\n"+
			"Nothing was changed. omv rm %s without --volumes keeps all volumes; omsb volume rm VOLUME deletes one you no "+
			"longer need", name, strings.Join(unowned, ", "), name)
	}

	// The other volumes it mounts are only named, so failing to read them must not keep the VM from being removed.
	if r.exists {
		if config, err = c.Backend.Config(ctx, name); err != nil {
			config = nil
			c.say("Warning: cannot read the settings of VM %s, so volumes added with -v are not listed: %v", name, err)
		}
	}
	var others []string
	if config != nil {
		u, err := usage(config)
		if err != nil {
			c.say("Warning: cannot read the settings of VM %s, so volumes added with -v are not listed: %v", name, err)
		}
		for _, v := range u.Volumes {
			if !isOwnVolume(name, v) {
				others = append(others, v)
			}
		}
	}

	r.unowned = unowned
	if !o.Volumes {
		r.keep = append(named, others...)
	} else {
		r.delete, r.keep = named, others
		if err := c.checkUnshared(ctx, name, named); err != nil {
			return r, err
		}
	}
	return r, nil
}

// checkStopped fails unless a VM msb has is stopped. A crashed one counts as stopped.
func (c *Creator) checkStopped(ctx context.Context, name string) error {
	running, err := c.Backend.Running(ctx, name)
	if err != nil {
		return err
	}
	if running {
		return errNotStopped(name)
	}
	return nil
}

func errNotStopped(name string) error {
	return fmt.Errorf("VM %s is not stopped; stop it with omv stop %s, then run this again\nNothing was removed", name, name)
}

// recheck fails unless there is the VM there was, or still none, it is still stopped, every volume to be deleted
// is the one shown and still omv's, and no other VM mounts it.
func (c *Creator) recheck(ctx context.Context, r removal) error {
	id, err := c.Backend.VMID(ctx, r.name)
	if err != nil {
		return err
	}
	if id != r.vmID {
		return fmt.Errorf("VM %s was made, replaced or removed while omv was waiting\nNothing was changed. Run this again", r.name)
	}
	if r.exists {
		if err := c.checkStopped(ctx, r.name); err != nil {
			return err
		}
	}
	for _, v := range r.delete {
		if err := c.stillOwns(ctx, r.name, v, r.volumeIDs[v]); err != nil {
			return fmt.Errorf("%w\nNothing was changed", err)
		}
	}
	return c.checkUnshared(ctx, r.name, r.delete)
}

// isOwnVolume reports whether omv makes a volume of this name for the VM.
func isOwnVolume(name, volume string) bool {
	return slices.ContainsFunc(ownVolumes, func(v ownVolume) bool { return name+v.suffix == volume })
}

// checkUnshared fails if another VM mounts one of the volumes.
func (c *Creator) checkUnshared(ctx context.Context, name string, volumes []string) error {
	volume, other, err := c.mounter(ctx, name, volumes)
	if err != nil {
		return err
	}
	if volume != "" {
		return fmt.Errorf("volume %s is also mounted by VM %s, so it is not deleted\nNothing was changed. "+
			"omv rm %s without --volumes keeps it", volume, other, name)
	}
	return nil
}

// mounter returns one of the volumes that a VM other than name mounts, and that VM, or "" if none does. create
// does not allow that, but an older omv did before there was such a VM, and msb does. A VM that only saved
// settings know counts, and one that is not stopped also with what it has mounted now, which a change that waits
// for its next start no longer shows.
func (c *Creator) mounter(ctx context.Context, name string, volumes []string) (volume, vm string, err error) {
	if len(volumes) == 0 {
		return "", "", nil
	}
	fail := func(err error) (string, string, error) {
		return "", "", fmt.Errorf("check that no other VM uses the volumes of VM %s: %w\nNothing was changed", name, err)
	}
	all, err := c.Store.Usages(ctx, c.Backend)
	if err != nil {
		return fail(err)
	}
	names, err := c.Backend.Names(ctx)
	if err != nil {
		return fail(err)
	}
	for _, other := range names {
		if other == name {
			continue
		}
		running, err := c.Backend.Running(ctx, other)
		if err != nil {
			return fail(err)
		}
		if !running {
			continue
		}
		config, err := c.Backend.ActiveConfig(ctx, other)
		if err != nil {
			return fail(err)
		}
		if config == nil {
			continue
		}
		active, err := usage(config)
		if err != nil {
			return fail(fmt.Errorf("read the settings of VM %s: %w", other, err))
		}
		u := all[other]
		u.Volumes = append(u.Volumes, active.Volumes...)
		all[other] = u
	}
	for _, other := range slices.Sorted(maps.Keys(all)) {
		if other == name {
			continue
		}
		for _, v := range all[other].Volumes {
			if slices.Contains(volumes, v) {
				return v, other, nil
			}
		}
	}
	return "", "", nil
}

var errNeedsYes = errors.New("nothing was removed: without a terminal, confirm with --yes\nNothing was changed")

// confirmRemoval asks before a volume is deleted.
func (c *Creator) confirmRemoval(ctx context.Context, r removal, yes bool) error {
	if len(r.delete) == 0 {
		// --volumes needs --yes without a terminal, whether or not there turns out to be a volume.
		if r.volumes && !yes && !c.Interactive {
			return errNeedsYes
		}
		return nil
	}
	c.say("These volumes are deleted. Everything in them is lost, and cannot be brought back:")
	c.sayVolumes(ctx, r.delete)
	if yes {
		return nil
	}
	if !c.Interactive {
		return errNeedsYes
	}
	answer, err := c.ask(ctx, fmt.Sprintf("Type %s to delete them: ", r.name))
	if err != nil {
		return err
	}
	if answer != r.name {
		return errCancelled
	}
	return nil
}

// sayVolumes lists volumes with the space each takes up on this machine.
func (c *Creator) sayVolumes(ctx context.Context, volumes []string) {
	width := 0
	for _, v := range volumes {
		width = max(width, len(v))
	}
	for _, v := range volumes {
		size := "size unknown"
		if n, err := c.Backend.VolumeUsage(ctx, v); err == nil {
			size = formatUsage(n)
		}
		c.say("  %-*s  %s", width, v, size)
	}
}

// sayKept says which volumes are left, and what can be done with them.
func (c *Creator) sayKept(ctx context.Context, r removal) {
	var own, others []string
	for _, v := range r.keep {
		// A volume added with -v that is gone is not kept.
		if ok, err := c.Backend.VolumeExists(ctx, v); err == nil && !ok {
			continue
		}
		if isOwnVolume(r.name, v) {
			own = append(own, v)
		} else {
			others = append(others, v)
		}
	}
	if len(own)+len(others) == 0 {
		return
	}
	c.say("\nKept volumes, with the space they use:")
	c.sayVolumes(ctx, append(slices.Clone(own), others...))
	switch {
	case len(own) == 0:
	case len(r.unowned) == 0:
		c.say("omv create %s offers to reuse the volumes named like its own; omv rm --volumes %s deletes them.", r.name, r.name)
	default:
		c.say("omv create %s offers to reuse the volumes named like its own. omv cannot show that it made %s for it, so "+
			"omv rm --volumes %s deletes none of them until omsb volume rm has removed that.",
			r.name, strings.Join(r.unowned, ", "), r.name)
	}
	if len(others) > 0 {
		c.say("omv does not delete volumes added with -v (%s): omsb volume rm does, if no other VM needs them.",
			strings.Join(others, ", "))
	}
}

func formatUsage(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.0f MiB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%d KiB", (n+1023)/1024)
}
