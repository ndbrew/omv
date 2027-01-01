package create

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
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
	StopVM(ctx context.Context, name string) error
	// RemoveVM stops and removes a VM. Its volumes stay.
	RemoveVM(ctx context.Context, name string) error
	VolumeExists(ctx context.Context, name string) (bool, error)
	// CreateVolume makes an ext4 disk of sizeMiB, or a directory volume if sizeMiB is 0.
	CreateVolume(ctx context.Context, name string, sizeMiB int) error
	RemoveVolume(ctx context.Context, name string) error
	// Pull fetches an image. With cachedOK, an image msb already has is not fetched again.
	Pull(ctx context.Context, image string, cachedOK bool) error
	CreateVM(context.Context, VM) error
	// Exec runs a command to completion, showing its output.
	Exec(ctx context.Context, name string, c Command) error
	// Output runs a command to completion, returning what it wrote to stdout.
	Output(ctx context.Context, name string, c Command) (string, error)
	// CheckSecretStore fails if the values of secrets cannot be used.
	CheckSecretStore() error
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
	Backend        Backend
	Store          Store
	Secrets        secrets.Store
	Images         Images
	HostCPUs       int
	PairingAddress string
	// PairingAddressSet: the user chose PairingAddress, which then replaces the one a recreated VM had.
	PairingAddressSet bool
	// In and Out are the user's terminal. Without one (Interactive false), nothing is asked.
	In          io.Reader
	Out         io.Writer
	Interactive bool

	// Replaced in tests.
	portFree func(Port) bool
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
}

// Run creates the VM.
func (c *Creator) Run(ctx context.Context, o Options) error {
	if err := ValidateName(o.Name); err != nil {
		return err
	}
	if c.portFree == nil {
		c.portFree = portFree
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
	} else if err := c.checkPorts(p.vm.Ports); err != nil {
		return err
	}
	if p.deleteOld {
		for _, v := range p.volumes {
			c.say("Deleting volume %s", v)
			if err := c.Backend.RemoveVolume(ctx, v); err != nil {
				return fmt.Errorf("delete volume %s: %w", v, err)
			}
		}
		p.volumes = nil
	}

	var created []string // volumes made by this run
	madeVM := false
	url, err := c.build(ctx, p, &created, &madeVM)
	if err != nil {
		cleanErr := c.cleanUp(o.Name, p, created, madeVM)
		if p.recreating {
			err = fmt.Errorf("%w\nThe settings of VM %s are saved, and its volumes are kept. Fix the problem, then run "+
				"the command again with --recreate", err, o.Name)
		}
		if o.Recreate {
			c.describe(p.vm)
		}
		return errors.Join(err, cleanErr)
	}
	if err := c.Store.Delete(o.Name); err != nil {
		return err
	}
	// Before the pairing URL, which stays at the end.
	if o.Recreate {
		c.describe(p.vm)
	}
	c.say("\nVM %s is ready. orca serve listens on 127.0.0.1:%d and tells clients to use %s:%d.",
		o.Name, p.port, p.vm.Env["OMV_PAIRING_ADDRESS"], p.port)
	c.say("To connect, add a server in the Orca desktop app with this pairing URL (keep it secret):\n\n  %s", url)
	c.say("\n`omv pair %s` prints it again.", o.Name)
	return nil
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
		return p, fmt.Errorf("a --recreate of VM %s did not finish; run this with --recreate to make it with its "+
			"saved settings, or delete %s to forget them", o.Name, c.Store.CachePath(o.Name))
	}
	p.recreating = p.saved != nil

	all, err := c.Store.Usages(ctx, c.Backend)
	if err != nil {
		return p, err
	}
	names := []string{o.Name}
	for name := range all {
		if name != o.Name {
			names = append(names, name)
		}
	}
	if err := checkMounts(o.Mounts, names); err != nil {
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
	if err := c.setPorts(&p, o, all); err != nil {
		return p, err
	}
	setMounts(&p.vm, o)

	if !p.recreating && len(p.volumes) > 0 {
		if p.deleteOld, err = c.askAboutVolumes(ctx, o.Name, p.volumes); err != nil {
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
			"OMV_PAIRING_ADDRESS": c.PairingAddress,
			"OMV_IMAGE_REGISTRY":  c.Images.Registry,
			"OMV_IMAGE_TAG":       c.Images.Tag,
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
		return vm, fmt.Errorf("%w\nNothing was changed. To replace it without them, remove it with msb and run omv create", err)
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
	if c.PairingAddressSet {
		vm.Env["OMV_PAIRING_ADDRESS"] = c.PairingAddress
	}
	vm.Image, err = c.pin(ctx, vm.Image, vm.ImageDigest)
	return vm, err
}

// pin returns a reference to exactly the image with digest, which a VM was made from with ref. The tag in ref
// may have moved on since.
func (c *Creator) pin(ctx context.Context, ref, digest string) (string, error) {
	repo, _, pinned := strings.Cut(ref, "@")
	// A colon before the last slash is a registry's port.
	if i := strings.LastIndex(repo, ":"); i > strings.LastIndex(repo, "/") {
		repo = repo[:i]
	}
	byDigest := repo + "@" + digest
	// The reference stays as it was while it still names the same image.
	if !pinned {
		got, err := c.Backend.ImageDigest(ctx, ref)
		if err != nil || got == digest {
			return ref, err
		}
	}
	return byDigest, nil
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
				"with another --secret for %s, or drop it with --no-secrets, naming those to keep with --secret", s.Store, err, s.Env)
		}
		// A secret kept from the VM may have been changed since with omv secret set.
		if !slices.Contains(o.Secrets, s.Store) {
			if now, err := c.Secrets.Get(s.Store); err == nil && (now.Env != s.Env || !slices.Equal(now.Hosts, s.Hosts)) {
				c.say("The VM keeps secret %s as %s for %s; to use its new settings, add --secret %s",
					s.Store, s.Env, strings.Join(s.Hosts, ", "), s.Store)
			}
		}
	}
	return nil
}

// setPorts adds the ports of the options to those the VM had, replacing any that publish the same port of the
// VM, and makes sure orca serve has its own.
func (c *Creator) setPorts(p *plan, o Options, all map[string]Usage) error {
	for i, port := range o.Ports {
		if vm := reservedBy(all, o.Name, port.Host, port.UDP); vm != "" {
			return fmt.Errorf("host port %d is reserved by VM %s", port.Host, vm)
		}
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
		if orca, err = pickPort(all, o.Name, append(slices.Clone(kept), o.Ports...), c.portFree); err != nil {
			return err
		}
		p.vm.Env["OMV_ORCA_PORT"] = strconv.Itoa(orca)
	}
	if server.Host == 0 {
		server = serverPort(orca)
	}
	for _, port := range o.Ports {
		if !port.UDP && (port.Host == server.Host || port.Guest == server.Guest) {
			return fmt.Errorf("port %d is taken by orca serve", server.Host)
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
	return nil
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

// askAboutVolumes lets the user choose what happens to volumes left over from an earlier VM.
func (c *Creator) askAboutVolumes(ctx context.Context, name string, volumes []string) (remove bool, err error) {
	list := strings.Join(volumes, ", ")
	if !c.Interactive {
		return false, fmt.Errorf("there is no VM %s, but these volumes exist: %s\nRun this in a terminal to choose whether to reuse or delete them", name, list)
	}
	c.say("There is no VM %s, but these volumes exist: %s", name, list)
	answer, err := c.ask(ctx, "[r]euse them, [d]elete them and start fresh, or [c]ancel? [c] ")
	if err != nil {
		return false, err
	}
	switch strings.ToLower(answer) {
	case "r", "reuse":
		return false, nil
	case "d", "delete":
		answer, err := c.ask(ctx, fmt.Sprintf("Everything in them will be lost. Type %s to delete them: ", name))
		if err != nil || answer == name {
			return err == nil, err
		}
	}
	return false, errCancelled
}

// ask returns the user's answer, or an error if ctx is cancelled first, as on Ctrl-C.
func (c *Creator) ask(ctx context.Context, question string) (string, error) {
	fmt.Fprint(c.Out, question)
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

func (c *Creator) checkPorts(ports []Port) error {
	for _, p := range ports {
		if !c.portFree(p) {
			return fmt.Errorf("port %s:%d is in use on this machine; free it and try again", p.Bind, p.Host)
		}
	}
	return nil
}

// removeOld removes the VM being replaced, once its settings are saved. It is stopped first, which frees its
// ports, so that a port taken by something else is found while the VM still exists.
func (c *Creator) removeOld(ctx context.Context, name string, p plan) error {
	c.say("Stopping VM %s", name)
	if err := c.Backend.StopVM(ctx, name); err != nil {
		return fmt.Errorf("stop %s: %w", name, err)
	}
	if err := c.checkPorts(p.vm.Ports); err != nil {
		return fmt.Errorf("%w\nVM %s is stopped but otherwise unchanged", err, name)
	}
	if err := c.Store.Save(name, p.saved); err != nil {
		return fmt.Errorf("save the settings of %s: %w", name, err)
	}
	if err := c.Backend.RemoveVM(ctx, name); err != nil {
		return fmt.Errorf("remove %s: %w", name, err)
	}
	return nil
}

// build makes the volumes and the VM, whose init starts orca serve. It returns the pairing URL.
func (c *Creator) build(ctx context.Context, p plan, created *[]string, madeVM *bool) (string, error) {
	vm := p.vm
	// As msb does, make a named volume that is missing.
	for _, m := range vm.Mounts {
		if m.IsDir || slices.Contains(p.volumes, m.Source) {
			continue
		}
		size := 0
		for _, v := range ownVolumes {
			if m.Source == vm.Name+v.suffix {
				size = v.sizeMiB
			}
		}
		if size == 0 {
			ok, err := c.Backend.VolumeExists(ctx, m.Source)
			if err != nil {
				return "", err
			}
			if ok {
				continue
			}
			c.say("Creating volume %s", m.Source)
		} else {
			c.say("Creating volume %s (%dG)", m.Source, size/1024)
		}
		if err := c.Backend.CreateVolume(ctx, m.Source, size); err != nil {
			return "", fmt.Errorf("create volume %s: %w", m.Source, err)
		}
		*created = append(*created, m.Source)
	}

	c.say("Booting VM %s (%d CPUs, %d MiB memory)", vm.Name, vm.CPUs, vm.MemoryMiB)
	// Set before the call: a VM that fails to boot is still recorded by msb.
	*madeVM = true
	if err := c.Backend.CreateVM(ctx, vm); err != nil {
		return "", fmt.Errorf("create VM: %w", err)
	}

	c.say("Waiting for orca serve")
	if err := c.Backend.Exec(ctx, vm.Name, orcaCommand("omv-ready")); err != nil {
		return "", fmt.Errorf("wait for orca serve: %w", err)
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
			return "", fmt.Errorf("pull %s in the VM: %w", ref, err)
		}
	}

	if len(vm.Secrets) > 0 {
		if err := c.Backend.Exec(ctx, vm.Name, orcaCommand("sh", "-c", findCredentials)); err != nil {
			return "", fmt.Errorf("look for credentials in %s: %w", homeDir, err)
		}
	}

	url, err := pairingURL(ctx, c.Backend, vm.Name)
	if err != nil {
		return "", err
	}
	// orca serve has just written its keys. If the VM is killed before they reach the disk, they are left
	// empty and the server never starts on this volume again.
	if err := c.Backend.Exec(ctx, vm.Name, Command{User: "root", Args: []string{"sync"}}); err != nil {
		return "", fmt.Errorf("sync: %w", err)
	}
	return url, nil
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
