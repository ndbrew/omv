// Package msb runs omv's own pinned copy of microsandbox. Nothing is read from or written to
// ~/.microsandbox, so a separately installed msb does not see omv's VMs.
package msb

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	m "github.com/superradcompany/microsandbox/sdk/go"

	"github.com/ndbrew/omv/internal/create"
)

// Version is the msb release omv uses, the one its SDK is built from.
const Version = "0.8.7"

// archiveSHA256 pins the release archive of Version for each platform.
var archiveSHA256 = map[string]string{
	"linux/amd64":  "7a7b6914f58bc0806585b128ce99b26088b2572a42be87531ef4424281b42572",
	"linux/arm64":  "32df073f60645ba4be28b10beac30b47b6ea2d1511d42064efc9a49cdf7ead6d",
	"darwin/arm64": "1956b5435c507b37953a03042d4ef9b82a9874a7016432a893552cd927f8a37f",
}

// Dir is omv's directory: $OMV_HOME, else $XDG_DATA_HOME/omv, else ~/.local/share/omv.
func Dir() (string, error) {
	if dir := os.Getenv("OMV_HOME"); dir != "" {
		return filepath.Abs(dir)
	}
	if data := os.Getenv("XDG_DATA_HOME"); filepath.IsAbs(data) {
		return filepath.Join(data, "omv"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "share", "omv"), nil
}

// Backend implements create.Backend. VMs, images and volumes are in dir/msb, and msb itself in a
// directory per version, as the SDK reuses whatever it finds installed.
type Backend struct {
	dir     string
	out     io.Writer
	msbPath string
}

// New returns a Backend that shows progress on out.
func New(dir string, out io.Writer) *Backend { return &Backend{dir: dir, out: out} }

var _ create.Backend = (*Backend)(nil)

// isolate drops the user's msb settings and points the SDK at omv's state.
func isolate(home string) error {
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "MSB_") {
			if err := os.Unsetenv(name); err != nil {
				return err
			}
		}
	}
	return os.Setenv("MSB_HOME", home)
}

// Setup installs msb if this version is not installed yet.
func (b *Backend) Setup(ctx context.Context) error {
	platform := runtime.GOOS + "/" + runtime.GOARCH
	sum, ok := archiveSHA256[platform]
	if !ok {
		return fmt.Errorf("omv does not support %s yet", platform)
	}
	home := filepath.Join(b.dir, "msb")
	// msb refuses a home that others can write to.
	if err := os.MkdirAll(home, 0o700); err != nil {
		return err
	}
	if err := isolate(home); err != nil {
		return err
	}
	install := m.RuntimeConfig{Home: filepath.Join(b.dir, "runtime", Version)}
	if !m.IsRuntimeInstalled(install) {
		fmt.Fprintf(b.out, "Downloading msb %s to %s\n", Version, install.Home)
	}
	resolved, err := m.EnsureRuntime(ctx, install, m.InstallOptions{ExpectedArchiveSHA256: sum})
	if err != nil {
		return fmt.Errorf("install msb %s: %w", Version, err)
	}
	b.msbPath = resolved.MSBPath
	if err := os.Setenv("MSB_PATH", resolved.MSBPath); err != nil {
		return err
	}
	return os.Setenv("MSB_LIBKRUNFW_PATH", resolved.LibkrunfwPath)
}

// VMExists reports whether msb knows a VM, running or not.
func (b *Backend) VMExists(ctx context.Context, name string) (bool, error) {
	_, err := m.GetSandbox(ctx, name)
	if m.IsKind(err, m.ErrSandboxNotFound) {
		return false, nil
	}
	return err == nil, err
}

// StartVM boots a VM detached, unless it runs already. Exec would boot it too, but msb then stops it when omv
// exits.
func (b *Backend) StartVM(ctx context.Context, name string) (bool, error) {
	sb, err := m.GetSandbox(ctx, name)
	if err != nil {
		return false, err
	}
	status, err := sb.Status(ctx)
	if err != nil {
		return false, err
	}
	if status == m.SandboxStatusRunning || status == m.SandboxStatusStarting {
		return false, nil
	}
	started, err := m.StartSandboxDetached(ctx, name)
	if err != nil {
		if strings.Contains(err.Error(), "OS credential") {
			return false, b.storeError(err)
		}
		return false, err
	}
	// Releasing the handle of a detached VM leaves it running.
	return true, started.Close()
}

// StopVM stops a VM, letting it flush its disks.
func (b *Backend) StopVM(ctx context.Context, name string) error {
	sb, err := m.GetSandbox(ctx, name)
	if err != nil {
		return err
	}
	status, err := sb.Status(ctx)
	if err != nil {
		return err
	}
	if stopped(status) {
		return nil
	}
	return askToStop(ctx, func(ctx context.Context, wait time.Duration) error {
		return sb.Stop(ctx, m.WithStopTimeout(wait))
	})
}

// KillVM stops a VM without shutting it down.
func (b *Backend) KillVM(ctx context.Context, name string) error {
	sb, err := m.GetSandbox(ctx, name)
	if err != nil {
		return err
	}
	return sb.Kill(ctx, m.WithKillTimeout(30*time.Second))
}

// VMID returns the identity of a VM, or "" if there is none.
func (b *Backend) VMID(ctx context.Context, name string) (string, error) {
	sb, err := m.GetSandbox(ctx, name)
	if m.IsKind(err, m.ErrSandboxNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return sb.ID(), nil
}

// RemoveStoppedVM removes the VM with this identity if it is not running: msb refuses one that is. The SDK's
// Destroy removes by identity, but stops a running VM, so a VM of the same name made right after the check can
// still be removed.
func (b *Backend) RemoveStoppedVM(ctx context.Context, name, id string) error {
	now, err := b.VMID(ctx, name)
	if err != nil {
		return err
	}
	if now != id {
		return fmt.Errorf("VM %s was replaced", name)
	}
	return m.RemoveSandbox(ctx, name)
}

// RemoveVM stops and removes a VM.
func (b *Backend) RemoveVM(ctx context.Context, name string) error {
	if err := b.StopVM(ctx, name); err != nil {
		return err
	}
	return m.RemoveSandbox(ctx, name)
}

// VolumeExists reports whether a named volume exists.
func (b *Backend) VolumeExists(ctx context.Context, name string) (bool, error) {
	_, err := m.GetVolume(ctx, name)
	if m.IsKind(err, m.ErrVolumeNotFound) {
		return false, nil
	}
	return err == nil, err
}

// ownerLabel names the VM omv made a volume for. A label goes with its volume, so another volume of the same
// name does not have it.
const ownerLabel = "omv.vm"

// CreateVolume makes an ext4 disk volume, or a directory volume if sizeMiB is 0.
func (b *Backend) CreateVolume(ctx context.Context, name string, sizeMiB int, owner string) error {
	opts := []m.VolumeOption{m.WithVolumeKind(m.VolumeKindDir)}
	if sizeMiB > 0 {
		opts = []m.VolumeOption{m.WithVolumeKind(m.VolumeKindDisk), m.WithVolumeSize(uint32(sizeMiB))}
	}
	if owner != "" {
		opts = append(opts, m.WithVolumeLabels(map[string]string{ownerLabel: owner}))
	}
	_, err := m.CreateVolume(ctx, name, opts...)
	return err
}

// VolumeOwner returns the VM omv made a volume for, or "" if it does not say, and the volume's identity.
func (b *Backend) VolumeOwner(ctx context.Context, name string) (string, string, error) {
	v, err := m.GetVolume(ctx, name)
	if err != nil {
		return "", "", err
	}
	info, err := v.Info(ctx)
	if err != nil {
		return "", "", err
	}
	// The labels and the identity must be of one volume.
	if info.ID != v.ID() {
		return "", "", fmt.Errorf("volume %s was replaced while it was read", name)
	}
	return info.Labels[ownerLabel], info.ID, nil
}

// DestroyVolume deletes the volume with this identity. msb compares it under its lock on the name, so a volume
// that took the name meanwhile is left alone.
func (b *Backend) DestroyVolume(ctx context.Context, name, id string) error {
	v, err := m.GetVolume(ctx, name)
	if err != nil {
		return err
	}
	if v.ID() != id {
		return fmt.Errorf("volume %s was replaced", name)
	}
	return v.Destroy(ctx)
}

// RemoveVolume deletes a volume and its contents.
func (b *Backend) RemoveVolume(ctx context.Context, name string) error {
	return m.RemoveVolume(ctx, name)
}

// Pull fetches an image with the msb binary, as the SDK cannot pull without creating a VM.
func (b *Backend) Pull(ctx context.Context, image string, cachedOK bool) error {
	if cachedOK {
		if _, err := m.Image.Get(ctx, image); err == nil {
			return nil
		} else if !m.IsKind(err, m.ErrImageNotFound) {
			return err
		}
	}
	// --force: msb does not otherwise re-check a cached tag. A digest names one image, and only needs fetching.
	args := []string{"pull", "--force", image}
	if strings.Contains(image, "@") {
		args = []string{"pull", image}
	}
	cmd := exec.CommandContext(ctx, b.msbPath, args...)
	cmd.Stdout, cmd.Stderr = b.out, b.out
	return cmd.Run()
}

// CreateVM boots a VM that keeps running after omv exits.
func (b *Backend) CreateVM(ctx context.Context, vm create.VM) error {
	mounts := map[string]m.MountConfig{}
	for _, mount := range vm.Mounts {
		opts := m.MountOptions{Readonly: mount.ReadOnly, Noexec: mount.NoExec, Nosuid: mount.NoSuid, Nodev: mount.NoDev}
		if mount.IsDir {
			mounts[mount.Target] = m.Mount.Bind(mount.Source, opts)
		} else {
			mounts[mount.Target] = m.Mount.Named(mount.Source, opts)
		}
	}
	var ports []m.PortBinding
	for _, p := range vm.Ports {
		protocol := m.PortProtocolTCP
		if p.UDP {
			protocol = m.PortProtocolUDP
		}
		ports = append(ports, m.PortBinding{Bind: p.Bind, HostPort: uint16(p.Host), GuestPort: uint16(p.Guest), Protocol: protocol})
	}
	opts := []m.SandboxOption{
		m.WithImage(vm.Image),
		m.WithPullPolicy(m.PullPolicyIfMissing),
		m.WithDetached(),
		m.WithCPUs(uint8(vm.CPUs)),
		m.WithMemory(uint32(vm.MemoryMiB)),
		m.WithMounts(mounts),
		m.WithPortBindings(ports...),
		m.WithEnv(vm.Env),
		m.WithLabels(vm.Labels),
		m.WithIdleTimeout(vm.IdleTimeout),
		m.WithMaxDuration(vm.MaxDuration),
	}
	if vm.Init != "" {
		opts = append(opts, m.WithInit(m.InitConfig{Cmd: vm.Init, Args: vm.InitArgs, Env: vm.InitEnv}))
	}
	// Empty leaves the image's.
	if vm.Workdir != "" {
		opts = append(opts, m.WithWorkdir(vm.Workdir))
	}
	if vm.Shell != "" {
		opts = append(opts, m.WithShell(vm.Shell))
	}
	if vm.User != "" {
		opts = append(opts, m.WithUser(vm.User))
	}
	if vm.Hostname != "" {
		opts = append(opts, m.WithHostname(vm.Hostname))
	}
	if vm.MaxCPUs > vm.CPUs {
		opts = append(opts, m.WithMaxCPUs(uint8(vm.MaxCPUs)))
	}
	if vm.MaxMemoryMiB > vm.MemoryMiB {
		opts = append(opts, m.WithMaxMemory(uint32(vm.MaxMemoryMiB)))
	}
	if vm.RootDiskMiB > 0 {
		opts = append(opts, m.WithOCIUpperSize(uint32(vm.RootDiskMiB)))
	}
	if vm.NestedVirt {
		opts = append(opts, m.WithNestedVirt(true))
	}
	opts = append(opts, secretOptions(vm.Passthrough, vm.Secrets)...)
	sb, err := m.CreateSandbox(ctx, vm.Name, opts...)
	// The caller removes a VM that failed here.
	if err == nil {
		if err = attachSecrets(ctx, sb, vm.Secrets); err != nil {
			return fmt.Errorf("attach secrets: %w", err)
		}
	}
	// msb's Unix sockets live below its home, and their paths are limited. It says to set MSB_HOME, which omv
	// replaces.
	if err != nil && strings.Contains(err.Error(), "socket path is too long") {
		return fmt.Errorf("omv's directory %s has too long a path for msb; set OMV_HOME to a shorter one", b.dir)
	}
	return err
}

func execOptions(c create.Command) []m.ExecOption {
	opts := []m.ExecOption{m.WithExecUser(c.User), m.WithExecEnv(c.Env)}
	if c.Dir != "" {
		opts = append(opts, m.WithExecCwd(c.Dir))
	}
	return opts
}

// Exec runs a command in a VM, showing its output.
func (b *Backend) Exec(ctx context.Context, name string, c create.Command) error {
	return b.exec(ctx, name, c, b.out)
}

// Output runs a command in a VM, returning its stdout and showing its stderr.
func (b *Backend) Output(ctx context.Context, name string, c create.Command) (string, error) {
	var out bytes.Buffer
	err := b.exec(ctx, name, c, &out)
	return out.String(), err
}

// exec runs a command in a VM, writing its stdout to stdout and its stderr to b.out.
func (b *Backend) exec(ctx context.Context, name string, c create.Command, stdout io.Writer) error {
	sb, err := m.GetSandbox(ctx, name)
	if err != nil {
		return err
	}
	// This would boot a stopped VM, attached: see StartVM.
	h, err := sb.ExecStream(ctx, c.Args[0], c.Args[1:], execOptions(c)...)
	if err != nil {
		if strings.Contains(err.Error(), "OS credential") {
			return b.storeError(err)
		}
		return err
	}
	defer h.Close()
	for {
		event, err := h.Recv(ctx)
		if err != nil {
			return err
		}
		switch event.Kind {
		case m.ExecEventStdout:
			if _, err := stdout.Write(event.Data); err != nil {
				return err
			}
		case m.ExecEventStderr:
			if _, err := b.out.Write(event.Data); err != nil {
				return err
			}
		case m.ExecEventFailed:
			return fmt.Errorf("%s did not start: %+v", c.Args[0], *event.Failure)
		case m.ExecEventExited:
			if event.ExitCode != 0 {
				return fmt.Errorf("%s exited with status %d", c.Args[0], event.ExitCode)
			}
			return nil
		case m.ExecEventDone:
			return errors.New("lost the connection to the VM")
		}
	}
}
