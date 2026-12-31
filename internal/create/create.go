package create

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ndbrew/omv/internal/secrets"
)

// VM is what to boot.
type VM struct {
	Name       string
	Image      string
	CPUs       int
	MemoryMiB  int
	NestedVirt bool
	Ports      []Port
	Mounts     []Mount
	Init       string            // runs as PID 1, and so starts what the VM serves
	Env        map[string]string // of every process in the VM, over restarts too
	Secrets    []secrets.Secret
}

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
	VMExists(ctx context.Context, name string) (bool, error)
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
	// In and Out are the user's terminal. Without one (Interactive false), nothing is asked.
	In          io.Reader
	Out         io.Writer
	Interactive bool

	// Replaced in tests.
	portFree func(Port) bool
}

var agents = []string{"claude", "codex", "pi"}

const pairingPrefix = "orca://pair?"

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
	old        Record // the record found, if hadRecord
	hadRecord  bool
	vmExists   bool
	volumes    []string // the VM's own volumes that exist
	deleteOld  bool     // the user chose to start fresh
	record     Record   // what to save
	image      string
	secrets    []secrets.Secret
	recreating bool // the VM existed, or an earlier --recreate lost it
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
	// Before removing anything, so that a failed pull changes nothing.
	c.say("Pulling %s", p.image)
	if err := c.Backend.Pull(ctx, p.image, c.Images.CachedOK); err != nil {
		return fmt.Errorf("pull %s: %w", p.image, err)
	}
	if p.vmExists {
		if err := c.removeOld(ctx, o.Name, &p); err != nil {
			return err
		}
	} else if err := c.checkPorts(p.record); err != nil {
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
	url, err := c.build(ctx, o, p, &created, &madeVM)
	if err != nil {
		return errors.Join(err, c.cleanUp(o.Name, p, created, madeVM))
	}
	p.record.Recreating = false
	if err := c.Store.Save(o.Name, p.record); err != nil {
		return err
	}
	c.say("\nVM %s is ready. orca serve listens on 127.0.0.1:%d and tells clients to use %s:%d.",
		o.Name, p.record.Port, c.PairingAddress, p.record.Port)
	c.say("To connect, add a server in the Orca desktop app with this pairing URL (keep it secret):\n\n  %s", url)
	c.say("\n`omv pair %s` prints it again.", o.Name)
	return nil
}

// plan checks the request against what exists, asking about leftover volumes. It changes nothing.
func (c *Creator) plan(ctx context.Context, o Options) (plan, error) {
	p := plan{image: c.Images.VM}
	records, err := c.Store.All()
	if err != nil {
		return p, err
	}
	p.old, p.hadRecord = records[o.Name]
	if p.vmExists, err = c.Backend.VMExists(ctx, o.Name); err != nil {
		return p, err
	}
	if p.vmExists && !o.Recreate {
		return p, fmt.Errorf("VM %s already exists; use --recreate to replace it, keeping its volumes and port", o.Name)
	}
	p.recreating = p.vmExists || (o.Recreate && p.old.Recreating)

	names := []string{o.Name}
	for name := range records {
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

	p.record = Record{Port: p.old.Port, Ports: o.Ports, Recreating: p.recreating}
	// Unlike the other options, secrets are remembered, so that an update cannot silently drop them.
	wanted := o.Secrets
	if o.Recreate && len(wanted) == 0 && !o.NoSecrets {
		wanted = p.old.Secrets
	}
	// Read before anything is changed, so that a missing secret leaves the VM as it was.
	for _, name := range wanted {
		if slices.Contains(p.record.Secrets, name) {
			continue
		}
		s, err := c.Secrets.Get(name)
		if err != nil {
			return p, err
		}
		if other, ok := secretFor(p.secrets, s.Env); ok {
			return p, fmt.Errorf("secrets %s and %s both set %s; give the VM only one", other.Name, name, s.Env)
		}
		p.secrets = append(p.secrets, s)
		p.record.Secrets = append(p.record.Secrets, name)
	}
	// The VM cannot be made or started without the store, so find out before removing the old one.
	if len(p.secrets) > 0 {
		if err := c.Backend.CheckSecretStore(); err != nil {
			return p, err
		}
	}
	for i, port := range o.Ports {
		if vm := reservedBy(records, o.Name, port.Host, port.UDP); vm != "" {
			return p, fmt.Errorf("host port %d is reserved by VM %s", port.Host, vm)
		}
		for _, other := range o.Ports[:i] {
			if other.Host == port.Host && other.UDP == port.UDP {
				return p, fmt.Errorf("host port %d is published twice", port.Host)
			}
		}
	}
	if p.record.Port == 0 {
		if p.record.Port, err = pickPort(records, o.Name, o.Ports, c.portFree); err != nil {
			return p, err
		}
	} else {
		for _, port := range o.Ports {
			if !port.UDP && (port.Host == p.record.Port || port.Guest == p.record.Port) {
				return p, fmt.Errorf("port %d is taken by orca serve", p.record.Port)
			}
		}
	}

	if !p.recreating && len(p.volumes) > 0 {
		if p.deleteOld, err = c.askAboutVolumes(ctx, o.Name, p.volumes); err != nil {
			return p, err
		}
	}
	return p, nil
}

// secretFor finds the secret that sets a variable.
func secretFor(all []secrets.Secret, env string) (secrets.Secret, bool) {
	i := slices.IndexFunc(all, func(s secrets.Secret) bool { return s.Env == env })
	if i < 0 {
		return secrets.Secret{}, false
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

func (c *Creator) checkPorts(r Record) error {
	for _, p := range append([]Port{serverPort(r.Port)}, r.Ports...) {
		if !c.portFree(p) {
			return fmt.Errorf("port %s:%d is in use on this machine; free it and try again", p.Bind, p.Host)
		}
	}
	return nil
}

// removeOld removes the VM being replaced. It is stopped first, which frees its ports, so that a
// port taken by something else is found while the VM still exists.
func (c *Creator) removeOld(ctx context.Context, name string, p *plan) error {
	c.say("Stopping VM %s", name)
	if err := c.Backend.StopVM(ctx, name); err != nil {
		return fmt.Errorf("stop %s: %w", name, err)
	}
	if err := c.checkPorts(p.record); err != nil {
		return fmt.Errorf("%w\nVM %s is stopped but otherwise unchanged", err, name)
	}
	if err := c.Store.Save(name, p.record); err != nil {
		return err
	}
	if err := c.Backend.RemoveVM(ctx, name); err != nil {
		return fmt.Errorf("remove %s: %w", name, err)
	}
	return nil
}

// build makes the volumes and the VM, whose init starts orca serve. It returns the pairing URL.
func (c *Creator) build(ctx context.Context, o Options, p plan, created *[]string, madeVM *bool) (string, error) {
	// Reserves the ports, and on --recreate remembers that the volumes are to be kept.
	if err := c.Store.Save(o.Name, p.record); err != nil {
		return "", err
	}
	vm := VM{
		Name: o.Name, Image: p.image, CPUs: o.CPUs, MemoryMiB: o.MemoryMiB, NestedVirt: o.NestedVirt,
		Ports: append([]Port{serverPort(p.record.Port)}, o.Ports...),
		Init:  "/init",
		Env: map[string]string{
			"OMV_ORCA_PORT":       strconv.Itoa(p.record.Port),
			"OMV_PAIRING_ADDRESS": c.PairingAddress,
			"OMV_IMAGE_REGISTRY":  c.Images.Registry,
			"OMV_IMAGE_TAG":       c.Images.Tag,
		},
		Secrets: p.secrets,
	}
	if vm.CPUs == 0 {
		vm.CPUs = min(max(c.HostCPUs/2, 1), 255)
	}
	if vm.MemoryMiB == 0 {
		vm.MemoryMiB = DefaultMemoryMiB
	}
	if o.NestedVirt {
		// For agents that are given msb with OMV_ENABLE_MSB=1.
		vm.Env["MSB_HOME"] = msbDir
	}
	if _, ok := secretFor(p.secrets, "GH_TOKEN"); ok {
		maps.Copy(vm.Env, gitHubEnv)
	}
	for _, v := range ownVolumes {
		if v.nestedOnly && !o.NestedVirt {
			continue
		}
		name := o.Name + v.suffix
		if !slices.Contains(p.volumes, name) {
			c.say("Creating volume %s (%dG)", name, v.sizeMiB/1024)
			if err := c.Backend.CreateVolume(ctx, name, v.sizeMiB); err != nil {
				return "", fmt.Errorf("create volume %s: %w", name, err)
			}
			*created = append(*created, name)
		}
		vm.Mounts = append(vm.Mounts, Mount{Source: name, Target: v.target})
	}
	// As msb does, make a named volume that is missing.
	for _, m := range o.Mounts {
		if !m.IsDir {
			ok, err := c.Backend.VolumeExists(ctx, m.Source)
			if err != nil {
				return "", err
			}
			if !ok {
				c.say("Creating volume %s", m.Source)
				if err := c.Backend.CreateVolume(ctx, m.Source, 0); err != nil {
					return "", fmt.Errorf("create volume %s: %w", m.Source, err)
				}
				*created = append(*created, m.Source)
			}
		}
		vm.Mounts = append(vm.Mounts, m)
	}

	c.say("Booting VM %s (%d CPUs, %d MiB memory)", o.Name, vm.CPUs, vm.MemoryMiB)
	// Set before the call: a VM that fails to boot is still recorded by msb.
	*madeVM = true
	if err := c.Backend.CreateVM(ctx, vm); err != nil {
		return "", fmt.Errorf("create VM: %w", err)
	}

	c.say("Waiting for orca serve")
	if err := c.Backend.Exec(ctx, o.Name, orcaCommand("omv-ready")); err != nil {
		return "", fmt.Errorf("wait for orca serve: %w", err)
	}
	// Fetched now so that --recreate updates them. The shims pull project environments on first use.
	repos := []string{"omv-sandbox"}
	for _, a := range agents {
		repos = append(repos, "omv-agent-"+a)
	}
	for _, repo := range repos {
		ref := c.Images.Registry + "/" + repo + ":" + c.Images.Tag
		c.say("Pulling %s in the VM", ref)
		if err := c.Backend.Exec(ctx, o.Name, orcaCommand("podman", "--log-level=error", "pull", ref)); err != nil {
			return "", fmt.Errorf("pull %s in the VM: %w", ref, err)
		}
	}

	if len(p.secrets) > 0 {
		if err := c.Backend.Exec(ctx, o.Name, orcaCommand("sh", "-c", findCredentials)); err != nil {
			return "", fmt.Errorf("look for credentials in %s: %w", homeDir, err)
		}
	}

	url, err := pairingURL(ctx, c.Backend, o.Name)
	if err != nil {
		return "", err
	}
	// orca serve has just written its keys. If the VM is killed before they reach the disk, they are left
	// empty and the server never starts on this volume again.
	if err := c.Backend.Exec(ctx, o.Name, Command{User: "root", Args: []string{"sync"}}); err != nil {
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
	switch {
	case p.recreating:
		// The record keeps the port and Recreating, so --recreate picks up the volumes.
		c.say("The volumes and port of VM %s are kept; run the command again with --recreate", name)
	case p.hadRecord && !p.deleteOld:
		errs = append(errs, c.Store.Save(name, p.old))
	default:
		errs = append(errs, c.Store.Delete(name))
	}
	return errors.Join(errs...)
}
