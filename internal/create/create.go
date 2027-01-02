package create

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ndbrew/omv/internal/secrets"
)

// Command runs in the VM.
type Command struct {
	User string
	Env  map[string]string
	Dir  string
	Args []string
}

// Backend is what create needs from msb.
type Backend interface {
	// Setup makes msb usable, downloading it on first use.
	Setup(context.Context) error
	VMs
	VMExists(ctx context.Context, name string) (bool, error)
	// ImageDigest returns the manifest digest of an image msb has, or "" if it does not have it.
	ImageDigest(ctx context.Context, image string) (string, error)
	// VerifySecret fails if the secret store does not hold the value of a reference.
	VerifySecret(reference string) error
	// StartVM boots a VM so that it keeps running after omv exits, unless it runs already, and reports whether
	// it booted it.
	StartVM(ctx context.Context, name string) (bool, error)
	StopVM(ctx context.Context, name string) error
	// KillVM stops a VM without shutting it down.
	KillVM(ctx context.Context, name string) error
	// RemoveVM stops and removes a VM. Its volumes stay.
	RemoveVM(ctx context.Context, name string) error
	VolumeExists(ctx context.Context, name string) (bool, error)
	// CreateVolume makes an ext4 disk of sizeMiB, or a directory volume if sizeMiB is 0. owner is the VM omv
	// makes it for as its own, which VolumeOwner then returns, or "".
	CreateVolume(ctx context.Context, name string, sizeMiB int, owner string) error
	// VolumeOwner returns the VM a volume was made for, or "" if it does not say, and the volume's identity: another
	// volume of the same name has another.
	VolumeOwner(ctx context.Context, name string) (owner, id string, err error)
	// VMID returns the identity of a VM, or "" if there is none. Another VM of the same name has another.
	VMID(ctx context.Context, name string) (string, error)
	// ActiveConfig returns the settings a VM that is not stopped runs with, as Config does, or nil if msb does not
	// say. They differ from Config's after a change that waits for the next start.
	ActiveConfig(ctx context.Context, name string) ([]byte, error)
	// RemoveStoppedVM removes the VM with this identity if it is not running, and fails otherwise.
	RemoveStoppedVM(ctx context.Context, name, id string) error
	// DestroyVolume deletes the volume with this identity, and fails if another now has the name.
	DestroyVolume(ctx context.Context, name, id string) error
	RemoveVolume(ctx context.Context, name string) error
	// VolumeUsage returns the bytes a volume takes up on this machine.
	VolumeUsage(ctx context.Context, name string) (int64, error)
	// Pull fetches an image. With cachedOK, an image msb already has is not fetched again.
	Pull(ctx context.Context, image string, cachedOK bool) error
	// ImageConfig returns what an image msb has gives its VMs.
	ImageConfig(ctx context.Context, image string) (ImageConfig, error)
	CreateVM(context.Context, VM) error
	// Exec runs a command to completion, showing its output.
	Exec(ctx context.Context, name string, c Command) error
	// Output runs a command to completion, returning what it wrote to stdout.
	Output(ctx context.Context, name string, c Command) (string, error)
	// CheckSecretStore fails if the values of secrets cannot be used.
	CheckSecretStore() error
	// Running reports whether a VM is running, and so holds its ports open.
	Running(ctx context.Context, name string) (bool, error)
	// Home is the msb directory of the VMs.
	Home() string
}

// Images says what the VM is made of.
type Images struct {
	VM       string
	CachedOK bool // use a cached VM image, for one that was built locally
	Registry string
	Tag      string
}

// Creator runs `omv create`.
type Creator struct {
	Backend  Backend
	Store    Store
	Secrets  secrets.Store
	Images   Images
	HostCPUs int
	// In and Out are the user's terminal. Without one (Interactive false), nothing is asked.
	In          io.Reader
	Out         io.Writer
	Interactive bool

	// Replaced in tests.
	listen func(Port) error
	holder func(p Port, vm, msbHome string) string
}

var agents = []string{"claude", "codex", "pi"}

const pairingPrefix = "orca://pair?"

// pullMissing pulls an image only if the VM does not have it.
const pullMissing = `podman image exists "$1" || podman --log-level=error pull "$1"`

// findCredentials warns about logins made inside the VM, which hold real values that omv cannot protect.
const findCredentials = `for f in .claude/.credentials.json .codex/auth.json .pi/agent/auth.json .config/gh/hosts.yml .git-credentials .netrc; do
  # A file that only holds placeholders is fine.
  if [ -s "$HOME/$f" ] && ! grep -qF '$MSB_' "$HOME/$f"; then
    echo "Warning: ~/$f in the VM may hold a real credential. Delete it and revoke the credential." >&2
  fi
done
`

// gitHubEnv makes git authenticate to GitHub over HTTPS with GH_TOKEN, without writing a file. Every
// process in the VM inherits it, sandboxes included.
var gitHubEnv = map[string]string{
	"GIT_CONFIG_COUNT":   "1",
	"GIT_CONFIG_KEY_0":   "credential.https://github.com.helper",
	"GIT_CONFIG_VALUE_0": `!f() { if [ "$1" = get ]; then echo username=x-access-token; echo "password=$GH_TOKEN"; fi; }; f`,
}

var errCancelled = errors.New("cancelled; nothing was changed")

// plan is what Run decided before changing anything.
type plan struct {
	vm         VM
	port       int    // of orca serve on this machine
	saved      []byte // the settings to keep until the new VM is ready
	vmExists   bool
	recreating bool     // the VM existed, or an earlier --recreate lost it
	volumes    []string // the VM's own volumes that exist
	deleteOld  bool     // the user chose to start fresh
	// volumeIDs are the identities of the volumes that the user was asked about.
	volumeIDs map[string]string
	running   bool // the VM existed, and was running
	// leaveStopped is set for a VM that was stopped, now or before a run that did not finish.
	leaveStopped bool
}

// defaults fills in what only tests set.
func (c *Creator) defaults() {
	if c.listen == nil {
		c.listen = listen
	}
	if c.holder == nil {
		c.holder = func(p Port, vm, msbHome string) string { return portHolder("/proc", p, vm, msbHome) }
	}
}

// Run creates the VM.
func (c *Creator) Run(ctx context.Context, o Options) error {
	if err := ValidateName(o.Name); err != nil {
		return err
	}
	c.defaults()
	if o.PairingAddress != "" {
		address, err := ParsePairingAddress(o.PairingAddress)
		if err != nil {
			return fmt.Errorf("--pair-address: %w", err)
		}
		o.PairingAddress = address
	}
	unlock, err := c.Store.Lock()
	if err != nil {
		return err
	}
	defer unlock()
	if err := c.Backend.Setup(ctx); err != nil {
		return err
	}

	p, err := c.plan(ctx, o)
	if err != nil {
		return err
	}
	if p.leaveStopped {
		c.sayStopAgain(o.Name, p, "check that it gets ready")
	}
	// Before removing anything, so that a failed pull changes nothing. A recreated VM's image is pinned, and so
	// is not fetched again if msb has it.
	c.say("Pulling %s", p.vm.Image)
	if err := c.Backend.Pull(ctx, p.vm.Image, c.Images.CachedOK || p.recreating); err != nil {
		return fmt.Errorf("pull %s: %w", p.vm.Image, err)
	}
	if p.vmExists {
		if err := c.removeOld(ctx, o.Name, p); err != nil {
			return err
		}
	} else if err := c.checkPorts(o.Name, p.vm.Ports); err != nil {
		return err
	}
	if p.deleteOld {
		// All of them again before the first goes: omsb may have given one to a VM since the question.
		id, err := c.Backend.VMID(ctx, o.Name)
		if err != nil {
			return err
		}
		if id != "" {
			return fmt.Errorf("VM %s was made while omv was waiting\nNothing was changed", o.Name)
		}
		if err := c.checkUnshared(ctx, o.Name, p.volumes); err != nil {
			return err
		}
		for _, v := range p.volumes {
			// Asked about what was there before the question; omsb may have replaced it since.
			if err := c.stillOwns(ctx, o.Name, v, p.volumeIDs[v]); err != nil {
				return err
			}
			c.say("Deleting volume %s", v)
			if err := c.Backend.DestroyVolume(ctx, v, p.volumeIDs[v]); err != nil {
				return fmt.Errorf("delete volume %s: %w", v, err)
			}
		}
		p.volumes = nil
	}

	var created []string // volumes made by this run
	madeVM := false
	err = c.build(ctx, p, &created, &madeVM)
	if err != nil {
		cleanErr := c.cleanUp(o.Name, p, created, madeVM)
		if p.recreating {
			err = fmt.Errorf("%w\nThe settings of VM %s are saved, and its volumes are kept. Fix the problem, then run "+
				"the command again with --recreate", err, o.Name)
		}
		if o.Recreate {
			c.describe(p.vm)
		}
		if p.leaveStopped {
			err = c.keptStopped(err, o.Name)
		}
		return errors.Join(err, cleanErr)
	}
	stopErr, err := c.finish(ctx, o.Name, p.leaveStopped, "recreate")
	if err != nil {
		return errors.Join(err, stopErr)
	}
	// Before how to pair, which stays at the end.
	if o.Recreate {
		c.describe(p.vm)
	}
	switch {
	case stopErr != nil:
		c.say("\nVM %s is ready, but is not stopped.", o.Name)
	case p.leaveStopped:
		c.say("\nVM %s is ready, and stopped as before. omv start %s starts it; orca serve then listens on "+
			"127.0.0.1:%d.", o.Name, o.Name, p.port)
	default:
		c.say("\nVM %s is ready. orca serve listens on 127.0.0.1:%d.", o.Name, p.port)
	}
	c.sayPair(o.Name, p.leaveStopped && stopErr == nil)
	return stopErr
}

// sayPair says how to pair a client. Of omv's commands only pair prints the pairing URL, which grants access to
// the VM, and the pairing address.
func (c *Creator) sayPair(name string, stopped bool) {
	if stopped {
		c.say("To pair an Orca client, run `omv start %s`, then `omv pair %s`.", name, name)
		return
	}
	c.say("To pair an Orca client, run `omv pair %s`.", name)
}

// plan checks the request against what exists, asking about leftover volumes. It changes nothing.
func (c *Creator) plan(ctx context.Context, o Options) (plan, error) {
	var p plan
	var err error
	if p.vmExists, err = c.Backend.VMExists(ctx, o.Name); err != nil {
		return p, err
	}
	if p.vmExists && !o.Recreate {
		return p, fmt.Errorf("VM %s already exists; use --recreate to replace it, keeping its volumes and settings", o.Name)
	}
	// An existing VM's settings always win over saved ones.
	if p.vmExists {
		p.saved, err = c.Backend.Config(ctx, o.Name)
	} else {
		p.saved, err = c.Store.Load(o.Name)
	}
	if err != nil {
		return p, err
	}
	if p.saved != nil && !o.Recreate {
		return p, fmt.Errorf("a --recreate or update of VM %s did not finish; run this with --recreate to make it with its "+
			"saved settings, run omv update to make it on a newer image, or omv rm %s to forget them", o.Name, o.Name)
	}
	p.recreating = p.saved != nil
	if p.vmExists {
		if p.running, err = c.Backend.Running(ctx, o.Name); err != nil {
			return p, err
		}
	}
	// What was recorded counts, not what a failed run left behind.
	stopped, recorded, err := c.Store.Recorded(o.Name)
	if err != nil {
		return p, err
	}
	p.leaveStopped = stopped && (recorded || p.vmExists) || !recorded && p.vmExists && !p.running

	all, err := c.Store.Usages(ctx, c.Backend)
	if err != nil {
		return p, err
	}
	// Only what -v names: a recreated VM keeps the mounts it has.
	if err := checkMounts(o.Mounts, o.Name); err != nil {
		return p, err
	}
	for _, v := range ownVolumes {
		ok, err := c.Backend.VolumeExists(ctx, o.Name+v.suffix)
		if err != nil {
			return p, err
		}
		if ok {
			p.volumes = append(p.volumes, o.Name+v.suffix)
		}
	}
	if o.Recreate && !p.recreating && len(p.volumes) == 0 {
		return p, fmt.Errorf("omv knows no VM %s: it has no VM, saved settings or volumes of that name in %s, so there is "+
			"nothing to recreate.\nIt does not see VMs made by a separately installed msb or by scripts/update-vm.sh. "+
			"Run without --recreate to make a new VM, which Orca has to be paired with", o.Name, c.Store.dir)
	}

	if p.recreating {
		p.vm, err = c.existing(ctx, o, p.saved)
	} else {
		p.vm = c.fresh(o)
	}
	if err != nil {
		return p, err
	}
	if err := c.setSecrets(&p.vm, o); err != nil {
		return p, err
	}
	if err := c.setPorts(ctx, &p, o, all); err != nil {
		return p, err
	}
	if err := setAddress(&p.vm, o.PairingAddress, p.port); err != nil {
		return p, err
	}
	setMounts(&p.vm, o)

	// Before anything is stopped, for all ports but those the old VM holds open itself.
	var unheld []Port
	for _, port := range p.vm.Ports {
		if !p.running || !publishes(all[o.Name].Ports, port) {
			unheld = append(unheld, port)
		}
	}
	if err := c.checkPorts(o.Name, unheld); err != nil {
		return p, err
	}

	if !p.recreating && len(p.volumes) > 0 {
		shared, other, err := c.mounter(ctx, o.Name, p.volumes)
		if err != nil {
			return p, err
		}
		keep := ""
		if shared != "" {
			keep = fmt.Sprintf("Volume %s is also mounted by VM %s, so omv does not offer to delete them.", shared, other)
		}
		if p.deleteOld, p.volumeIDs, err = c.askAboutVolumes(ctx, o.Name, p.volumes, keep); err != nil {
			return p, err
		}
	}
	return p, nil
}

// fresh is a new VM without its secrets, ports and volumes.
func (c *Creator) fresh(o Options) VM {
	vm := VM{
		Name: o.Name, Image: c.Images.VM, CPUs: o.CPUs, MemoryMiB: o.MemoryMiB, NestedVirt: o.NestedVirt,
		Init: "/init",
		Env: map[string]string{
			"OMV_IMAGE_REGISTRY": c.Images.Registry,
			"OMV_IMAGE_TAG":      c.Images.Tag,
		},
	}
	if vm.CPUs == 0 {
		vm.CPUs = min(max(c.HostCPUs/2, 1), 255)
	}
	if vm.MemoryMiB == 0 {
		vm.MemoryMiB = DefaultMemoryMiB
	}
	return vm
}

// existing is the VM that was saved, with the options that replace its settings, but for secrets, ports and volumes.
func (c *Creator) existing(ctx context.Context, o Options, saved []byte) (VM, error) {
	vm, err := ParseConfig(o.Name, saved)
	if err != nil {
		return vm, fmt.Errorf("%w\nNothing was changed. To replace it without them, run omv rm %s, then omv create %s, "+
			"which offers to reuse its volumes", err, o.Name, o.Name)
	}
	if o.CPUs != 0 {
		// A higher limit set by hand stays.
		if vm.MaxCPUs <= vm.CPUs || vm.MaxCPUs < o.CPUs {
			vm.MaxCPUs = 0
		}
		vm.CPUs = o.CPUs
	}
	if o.MemoryMiB != 0 {
		if vm.MaxMemoryMiB <= vm.MemoryMiB || vm.MaxMemoryMiB < o.MemoryMiB {
			vm.MaxMemoryMiB = 0
		}
		vm.MemoryMiB = o.MemoryMiB
	}
	vm.NestedVirt = (vm.NestedVirt || o.NestedVirt) && !o.NoNestedVirt
	vm.Image, err = c.pin(ctx, vm.Image, vm.ImageDigest)
	return vm, err
}

// pin returns a reference to exactly the image with digest, which a VM was made from with ref. The tag in ref
// may have moved on since.
func (c *Creator) pin(ctx context.Context, ref, digest string) (string, error) {
	// The reference stays as it was while it still names the same image.
	if !strings.Contains(ref, "@") {
		got, err := c.Backend.ImageDigest(ctx, ref)
		if err != nil || got == digest {
			return ref, err
		}
	}
	return atDigest(ref, digest), nil
}

// atDigest names the image with digest in the repository of ref.
func atDigest(ref, digest string) string {
	repo, _, _ := strings.Cut(ref, "@")
	// A colon before the last slash is a registry's port.
	if i := strings.LastIndex(repo, ":"); i > strings.LastIndex(repo, "/") {
		repo = repo[:i]
	}
	return repo + "@" + digest
}

// setSecrets adds the secrets asked for to those the VM had, replacing any that set the same variable or are
// the same secret. NoSecrets drops the VM's first. It reads everything they need, so that a missing secret
// leaves the old VM as it was.
func (c *Creator) setSecrets(vm *VM, o Options) error {
	if o.NoSecrets {
		vm.Secrets = nil
	}
	var named []VMSecret
	for _, name := range o.Secrets {
		if slices.ContainsFunc(named, func(s VMSecret) bool { return s.Store == name }) {
			continue
		}
		s, err := c.Secrets.Get(name)
		if err != nil {
			return err
		}
		if other, ok := secretFor(named, s.Env); ok {
			return fmt.Errorf("secrets %s and %s both set %s; give the VM only one", other.Store, name, s.Env)
		}
		named = append(named, VMSecret{Env: s.Env, Store: name, Hosts: s.Hosts, HeaderFields: s.Headers()})
	}
	vm.Secrets = slices.DeleteFunc(vm.Secrets, func(old VMSecret) bool {
		return slices.ContainsFunc(named, func(n VMSecret) bool { return n.Env == old.Env || n.Store == old.Store })
	})
	vm.Secrets = append(vm.Secrets, named...)
	if len(vm.Secrets) == 0 {
		vm.Passthrough = nil
	} else if len(named) > 0 && len(vm.Passthrough) == 0 {
		vm.Passthrough = secrets.PassthroughHosts
	}
	// Git's settings for GitHub follow GH_TOKEN, and are otherwise left as they are.
	if _, ok := secretFor(named, "GH_TOKEN"); ok {
		maps.Copy(vm.Env, gitHubEnv)
	} else if _, ok := secretFor(vm.Secrets, "GH_TOKEN"); !ok {
		for k, v := range gitHubEnv {
			if vm.Env[k] == v {
				delete(vm.Env, k)
			}
		}
	}
	// The VM cannot be made or started without the store, so find out before removing the old one.
	if len(vm.Secrets) > 0 {
		if err := c.Backend.CheckSecretStore(); err != nil {
			return err
		}
	}
	for _, s := range vm.Secrets {
		if s.HostEnv != "" {
			if _, ok := os.LookupEnv(s.HostEnv); !ok {
				return fmt.Errorf("secret %s takes its value from %s, which is not set", s.Env, s.HostEnv)
			}
			continue
		}
		if err := c.Backend.VerifySecret(s.Store); err != nil {
			return fmt.Errorf("the value of secret %s is not available: %w\nAdd it with omv secret set, replace it "+
				"with another --secret for %s using omv create --recreate, or drop it there with --no-secrets, naming those to keep with --secret", s.Store, err, s.Env)
		}
		// A secret kept from the VM may have been changed since with omv secret set.
		if !slices.Contains(o.Secrets, s.Store) {
			if now, err := c.Secrets.Get(s.Store); err == nil && (now.Env != s.Env || !slices.Equal(now.Hosts, s.Hosts)) {
				c.say("The VM keeps secret %s as %s for %s; to use its new settings, run omv create --recreate with --secret %s",
					s.Store, s.Env, strings.Join(s.Hosts, ", "), s.Store)
			}
		}
	}
	return nil
}

// setPorts adds the ports of the options to those the VM had, replacing any that publish the same port of the
// VM, and makes sure orca serve has its own.
func (c *Creator) setPorts(ctx context.Context, p *plan, o Options, all map[string]Usage) error {
	for i, port := range o.Ports {
		for _, other := range o.Ports[:i] {
			if other.Host == port.Host && other.UDP == port.UDP {
				return fmt.Errorf("host port %d is published twice", port.Host)
			}
		}
	}
	orca := 0
	if s, ok := p.vm.Env["OMV_ORCA_PORT"]; ok {
		var err error
		if orca, err = strconv.Atoi(s); err != nil {
			return fmt.Errorf("invalid OMV_ORCA_PORT %q in VM %s", s, o.Name)
		}
	}
	var server Port
	var kept []Port
	for _, port := range p.vm.Ports {
		if orca != 0 && port.Guest == orca && !port.UDP && server.Host == 0 {
			server = port
		} else {
			kept = append(kept, port)
		}
	}
	if orca == 0 {
		var err error
		free := func(p Port) bool { return c.listen(p) == nil }
		if orca, err = pickPort(all, o.Name, append(slices.Clone(kept), o.Ports...), free); err != nil {
			return err
		}
		p.vm.Env["OMV_ORCA_PORT"] = strconv.Itoa(orca)
	}
	if server.Host == 0 {
		server = serverPort(orca)
	}
	for _, port := range o.Ports {
		switch {
		case port.UDP:
		case port.Host == server.Host:
			return fmt.Errorf("host port %d is taken by orca serve", server.Host)
		case port.Guest == server.Guest:
			return fmt.Errorf("VM port %d is taken by orca serve", server.Guest)
		}
	}
	kept = slices.DeleteFunc(kept, func(old Port) bool {
		return slices.ContainsFunc(o.Ports, func(n Port) bool {
			return n.UDP == old.UDP && n.Guest == old.Guest
		})
	})
	// A host port is not taken from a port of the VM that was not named.
	for _, n := range o.Ports {
		for _, k := range kept {
			if n.Host == k.Host && n.UDP == k.UDP {
				return fmt.Errorf("host port %d already publishes port %d of the VM; use another host port", n.Host, k.Guest)
			}
		}
	}
	p.port = server.Host
	p.vm.Ports = append(append([]Port{server}, kept...), o.Ports...)
	// Also the ports the VM already had, which another VM may have been given with msb.
	for _, port := range p.vm.Ports {
		if vm := reservedBy(all, o.Name, port.Host, port.UDP); vm != "" {
			return c.reserved(ctx, port, vm)
		}
	}
	return nil
}

// reserved is the error for a host port that the VM called other has.
func (c *Creator) reserved(ctx context.Context, p Port, other string) error {
	state := "is not there at the moment (omv keeps its ports)"
	exists, err := c.Backend.VMExists(ctx, other)
	if err != nil {
		return err
	}
	if exists {
		running, err := c.Backend.Running(ctx, other)
		if err != nil {
			return err
		}
		state = "is stopped"
		if running {
			state = "is running"
		}
	}
	return fmt.Errorf("host port %d is also reserved by VM %s, which %s", p.Host, other, state)
}

// setMounts adds the mounts of the options to those the VM had, replacing any at the same path, and the VM's
// own volumes where nothing else is mounted.
func setMounts(vm *VM, o Options) {
	mounts := slices.DeleteFunc(vm.Mounts, func(old Mount) bool {
		if o.NoNestedVirt && old.Target == msbDir && old.Source == o.Name+"-msb" {
			return true
		}
		return slices.ContainsFunc(o.Mounts, func(n Mount) bool { return n.Target == old.Target })
	})
	var own []Mount
	for _, v := range ownVolumes {
		if v.nestedOnly && !vm.NestedVirt {
			continue
		}
		if !slices.ContainsFunc(mounts, func(m Mount) bool { return m.Target == v.target }) {
			own = append(own, Mount{Source: o.Name + v.suffix, Target: v.target})
		}
	}
	vm.Mounts = append(append(own, mounts...), o.Mounts...)
}

// secretFor finds the secret that sets a variable.
func secretFor(all []VMSecret, env string) (VMSecret, bool) {
	i := slices.IndexFunc(all, func(s VMSecret) bool { return s.Env == env })
	if i < 0 {
		return VMSecret{}, false
	}
	return all[i], true
}

// stillOwns fails unless the volume is the one with the identity id, and says that omv made it for the VM. It
// is asked right before a volume is deleted; DestroyVolume then fails if omsb replaces it in between.
func (c *Creator) stillOwns(ctx context.Context, name, volume, id string) error {
	owner, now, err := c.Backend.VolumeOwner(ctx, volume)
	switch {
	case err != nil:
		return fmt.Errorf("volume %s is not deleted: tell which VM it was made for: %w", volume, err)
	case owner != name:
		return fmt.Errorf("volume %s is not deleted: it no longer says that omv made it for VM %s", volume, name)
	case now != id:
		return fmt.Errorf("volume %s is not deleted: it was replaced while omv was removing things", volume)
	}
	return nil
}

// askAboutVolumes lets the user choose what happens to volumes left over from an earlier VM. Deleting them is
// only offered if omv made all of them for a VM of this name and keep, which says why not, is empty. It also
// returns the identities of the volumes it asked about.
func (c *Creator) askAboutVolumes(ctx context.Context, name string, volumes []string, keep string) (remove bool, ids map[string]string, err error) {
	list := strings.Join(volumes, ", ")
	if !c.Interactive {
		return false, nil, fmt.Errorf("there is no VM %s, but these volumes exist: %s\nRun this in a terminal to choose what to do with them", name, list)
	}
	ids = map[string]string{}
	var unowned []string
	for _, v := range volumes {
		owner, id, err := c.Backend.VolumeOwner(ctx, v)
		if err != nil || owner != name {
			unowned = append(unowned, v)
		}
		ids[v] = id
	}
	c.say("There is no VM %s, but these volumes exist: %s", name, list)
	question := "[r]euse them, [d]elete them and start fresh, or [c]ancel? [c] "
	if len(unowned) > 0 {
		c.say("omv cannot show that it made %s for a VM %s, so it does not offer to delete them. To start fresh, "+
			"remove what you no longer need with omsb volume rm, and run this again.", strings.Join(unowned, ", "), name)
	}
	if keep != "" {
		c.say("%s", keep)
	}
	offer := len(unowned) == 0 && keep == ""
	if !offer {
		question = "[r]euse them, or [c]ancel? [c] "
	}
	answer, err := c.ask(ctx, question)
	if err != nil {
		return false, nil, err
	}
	switch strings.ToLower(answer) {
	case "r", "reuse":
		return false, ids, nil
	case "d", "delete":
		if !offer {
			break
		}
		answer, err := c.ask(ctx, fmt.Sprintf("Everything in them will be lost. Type %s to delete them: ", name))
		if err != nil || answer == name {
			return err == nil, ids, err
		}
	}
	return false, nil, errCancelled
}

// ask returns the user's answer, or an error if ctx is cancelled first, as on Ctrl-C.
func (c *Creator) ask(ctx context.Context, question string) (string, error) {
	if _, err := fmt.Fprint(c.Out, question); err != nil {
		return "", fmt.Errorf("write prompt: %w", err)
	}
	answer := make(chan string, 1)
	// Left blocked in Read if cancelled; omv then exits.
	go func() { answer <- readLine(c.In) }()
	select {
	case <-ctx.Done():
		fmt.Fprintln(c.Out)
		return "", errCancelled
	case line := <-answer:
		return line, nil
	}
}

func readLine(in io.Reader) string {
	// One byte at a time, so that nothing meant for the next question is consumed.
	var line []byte
	for b := make([]byte, 1); ; {
		n, err := in.Read(b)
		if n == 1 && b[0] != '\n' {
			line = append(line, b[0])
		}
		if (n == 1 && b[0] == '\n') || err != nil {
			return strings.TrimSpace(string(line))
		}
	}
}

func (c *Creator) say(format string, args ...any) {
	fmt.Fprintf(c.Out, format+"\n", args...)
}

// checkPorts fails if the VM called name could not publish one of ports now.
func (c *Creator) checkPorts(name string, ports []Port) error {
	for _, p := range ports {
		err := c.listen(p)
		if err == nil {
			continue
		}
		addr := net.JoinHostPort(p.Bind, strconv.Itoa(p.Host))
		if p.UDP {
			addr += "/udp"
		}
		if !errors.Is(err, syscall.EADDRINUSE) {
			return fmt.Errorf("cannot publish %s: %w", addr, err)
		}
		if holder := c.holder(p, name, c.Backend.Home()); holder != "" {
			return fmt.Errorf("port %s is in use by %s\nFree it and try again", addr, holder)
		}
		return fmt.Errorf("port %s is in use on this machine, by a process omv could not identify; free it and try again", addr)
	}
	return nil
}

// removeOld removes the VM being replaced. Its settings, and whether it was running, are saved before anything
// else, so that a retry knows them. It is then stopped, which frees its ports, so that a port taken by something
// else is found while the VM still exists.
func (c *Creator) removeOld(ctx context.Context, name string, p plan) error {
	if err := c.Store.SetStopped(name, p.leaveStopped); err != nil {
		return fmt.Errorf("save the settings of %s: %w", name, err)
	}
	if err := c.Store.Save(name, p.saved); err != nil {
		return fmt.Errorf("save the settings of %s: %w", name, err)
	}
	if p.running {
		c.say("Stopping VM %s", name)
		if err := c.Backend.StopVM(ctx, name); err != nil {
			return fmt.Errorf("stop %s: %w", name, err)
		}
	}
	if err := c.checkPorts(name, p.vm.Ports); err != nil {
		return fmt.Errorf("%w\nVM %s is stopped but otherwise unchanged", err, name)
	}
	if err := c.Backend.RemoveVM(ctx, name); err != nil {
		return fmt.Errorf("remove %s: %w", name, err)
	}
	return nil
}

// build makes the volumes and the VM, whose init starts orca serve.
func (c *Creator) build(ctx context.Context, p plan, created *[]string, madeVM *bool) error {
	vm := p.vm
	// As msb does, make a named volume that is missing.
	for _, m := range vm.Mounts {
		if m.IsDir || slices.Contains(p.volumes, m.Source) {
			continue
		}
		size, owner := 0, ""
		for _, v := range ownVolumes {
			if m.Source == vm.Name+v.suffix {
				size, owner = v.sizeMiB, vm.Name
			}
		}
		if size == 0 {
			ok, err := c.Backend.VolumeExists(ctx, m.Source)
			if err != nil {
				return err
			}
			if ok {
				continue
			}
			c.say("Creating volume %s", m.Source)
		} else {
			c.say("Creating volume %s (%dG)", m.Source, size/1024)
		}
		if err := c.Backend.CreateVolume(ctx, m.Source, size, owner); err != nil {
			return fmt.Errorf("create volume %s: %w", m.Source, err)
		}
		*created = append(*created, m.Source)
	}

	c.say("Booting VM %s (%d CPUs, %d MiB memory)", vm.Name, vm.CPUs, vm.MemoryMiB)
	// Set before the call: a VM that fails to boot is still recorded by msb.
	*madeVM = true
	if err := c.Backend.CreateVM(ctx, vm); err != nil {
		return fmt.Errorf("create VM: %w", err)
	}

	c.say("Waiting for orca serve")
	if err := c.Backend.Exec(ctx, vm.Name, orcaCommand("omv-ready")); err != nil {
		return fmt.Errorf("wait for orca serve: %w", err)
	}
	// Fetched now for a new VM; the shims pull project environments on first use. A recreated VM keeps the
	// images it has.
	registry, tag := vm.Env["OMV_IMAGE_REGISTRY"], vm.Env["OMV_IMAGE_TAG"]
	pull := []string{"podman", "--log-level=error", "pull"}
	if p.recreating {
		// podman in the VM has no pull --policy.
		pull = []string{"sh", "-c", pullMissing, "sh"}
	}
	repos := []string{"omv-sandbox"}
	for _, a := range agents {
		repos = append(repos, "omv-agent-"+a)
	}
	for _, repo := range repos {
		if registry == "" || tag == "" {
			break
		}
		ref := registry + "/" + repo + ":" + tag
		if p.recreating {
			c.say("Keeping %s in the VM, pulling it if missing", ref)
		} else {
			c.say("Pulling %s in the VM", ref)
		}
		if err := c.Backend.Exec(ctx, vm.Name, orcaCommand(append(slices.Clone(pull), ref)...)); err != nil {
			return fmt.Errorf("pull %s in the VM: %w", ref, err)
		}
	}

	if len(vm.Secrets) > 0 {
		if err := c.Backend.Exec(ctx, vm.Name, orcaCommand("sh", "-c", findCredentials)); err != nil {
			return fmt.Errorf("look for credentials in %s: %w", homeDir, err)
		}
	}

	// So that a VM omv calls ready can be paired. The link is dropped: omv pair makes its own.
	if _, err := pairingURL(ctx, c.Backend, vm.Name); err != nil {
		return err
	}
	// orca serve has just written its keys. If the VM is killed before they reach the disk, they are left
	// empty and the server never starts on this volume again.
	if err := c.Backend.Exec(ctx, vm.Name, Command{User: "root", Args: []string{"/usr/bin/sync"}}); err != nil {
		return fmt.Errorf("sync: %w", err)
	}
	return nil
}

// cleanUp removes what a failed run made, and nothing else.
func (c *Creator) cleanUp(name string, p plan, created []string, madeVM bool) error {
	// The run's context may be what failed, such as on Ctrl-C.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	c.say("Creation failed; removing what this run made")
	var errs []error
	if madeVM {
		exists, err := c.Backend.VMExists(ctx, name)
		if err == nil && exists {
			err = c.Backend.RemoveVM(ctx, name)
		}
		if err != nil {
			// The volumes are still attached to the VM.
			return fmt.Errorf("could not remove VM %s: %w", name, err)
		}
	}
	for _, v := range created {
		if err := c.Backend.RemoveVolume(ctx, v); err != nil {
			errs = append(errs, fmt.Errorf("could not remove volume %s: %w", v, err))
		}
	}
	return errors.Join(errs...)
}
