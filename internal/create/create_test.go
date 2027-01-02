package create

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fake keeps VMs and volumes in memory, and fails the call named in fail.
type fake struct {
	vms     map[string]VM
	volumes map[string]int    // size in MiB
	owners  map[string]string // VM each volume was made for
	// Identities; a VM or volume put there by a test has none until it is replaced.
	vmIDs, volumeIDs map[string]string
	made             int // VMs and volumes
	removes          int // calls of RemoveStoppedVM
	// What a VM runs with, if a change waits for its next start.
	active map[string]VM
	// Run while a VM is removed.
	onRemove func()
	// A VM that something else boots just before it is removed.
	started  string
	calls    []string
	execs    []Command
	fail     string
	output   string
	storeErr error
	images   map[string]string // digest by reference
	digests  map[string]string // of each VM's image
	noValue  map[string]bool   // secret references the store has no value for
	stopped  map[string]bool
	// A VM on the image with this digest cannot be removed.
	stuck string
	// What a Pull of a tag finds in the registry, and what each image, by digest, gives its VMs.
	remote  map[string]string
	configs map[string]ImageConfig
}

func newFake() *fake {
	return &fake{vmIDs: map[string]string{}, volumeIDs: map[string]string{}, vms: map[string]VM{}, volumes: map[string]int{}, owners: map[string]string{}, images: map[string]string{}, digests: map[string]string{}, noValue: map[string]bool{}, stopped: map[string]bool{}, remote: map[string]string{}, configs: map[string]ImageConfig{}, output: "Paste this link in Orca:\n\norca://pair?code=x\n"}
}

func (f *fake) do(call string) error {
	f.calls = append(f.calls, call)
	if f.fail != "" && strings.HasPrefix(call, f.fail) {
		return errors.New("failed: " + call)
	}
	return nil
}

func (f *fake) Setup(context.Context) error { return nil }
func (f *fake) Names(context.Context) ([]string, error) {
	return slices.Sorted(maps.Keys(f.vms)), nil
}
func (f *fake) VMExists(_ context.Context, name string) (bool, error) {
	_, ok := f.vms[name]
	return ok, nil
}
func (f *fake) Home() string { return "/omv/msb" }
func (f *fake) Running(_ context.Context, name string) (bool, error) {
	return !f.stopped[name], nil
}
func (f *fake) CheckSecretStore() error { return f.storeErr }
func (f *fake) StartVM(_ context.Context, name string) (bool, error) {
	if !f.stopped[name] {
		return false, nil
	}
	if err := f.do("start " + name); err != nil {
		return false, err
	}
	f.stopped[name] = false
	return true, nil
}
func (f *fake) KillVM(ctx context.Context, name string) error {
	return f.halt(ctx, "kill ", name)
}
func (f *fake) StopVM(ctx context.Context, name string) error {
	return f.halt(ctx, "stop ", name)
}

// halt stops a VM, which keeps running if that fails.
func (f *fake) halt(ctx context.Context, how, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := f.do(how + name); err != nil {
		return err
	}
	f.stopped[name] = true
	return nil
}
func (f *fake) RemoveVM(_ context.Context, name string) error {
	if f.stuck != "" && f.digests[name] == f.stuck {
		return errors.New("timed out")
	}
	if err := f.do("rm " + name); err != nil {
		return err
	}
	delete(f.vms, name)
	return nil
}
func (f *fake) VolumeExists(_ context.Context, name string) (bool, error) {
	_, ok := f.volumes[name]
	return ok, nil
}
func (f *fake) CreateVolume(_ context.Context, name string, size int, owner string) error {
	if err := f.do("volume " + name); err != nil {
		return err
	}
	f.volumes[name], f.owners[name], f.volumeIDs[name] = size, owner, f.identity()
	return nil
}
func (f *fake) identity() string {
	f.made++
	return strconv.Itoa(f.made)
}
func (f *fake) VolumeOwner(_ context.Context, name string) (string, string, error) {
	return f.owners[name], "volume " + name + " " + f.volumeIDs[name], nil
}
func (f *fake) VMID(_ context.Context, name string) (string, error) {
	if _, ok := f.vms[name]; !ok {
		return "", nil
	}
	return "VM " + name + " " + f.vmIDs[name], nil
}
func (f *fake) ActiveConfig(ctx context.Context, name string) ([]byte, error) {
	vm, ok := f.active[name]
	if !ok {
		return nil, nil
	}
	return (&fake{vms: map[string]VM{name: vm}}).Config(ctx, name)
}
func (f *fake) DestroyVolume(ctx context.Context, name, id string) error {
	if _, now, _ := f.VolumeOwner(ctx, name); now != id {
		return errors.New("volume " + name + " was replaced")
	}
	return f.RemoveVolume(ctx, name)
}
func (f *fake) RemoveStoppedVM(ctx context.Context, name, id string) error {
	f.removes++
	if now, _ := f.VMID(ctx, name); now != id {
		return errors.New("VM " + name + " was replaced")
	}
	if f.started == name {
		f.stopped[name] = false
	}
	if !f.stopped[name] {
		return errors.New("VM " + name + " is running")
	}
	if err := f.do("rm " + name); err != nil {
		return err
	}
	delete(f.vms, name)
	if f.onRemove != nil {
		f.onRemove()
	}
	return nil
}
func (f *fake) RemoveVolume(_ context.Context, name string) error {
	if err := f.do("volume-rm " + name); err != nil {
		return err
	}
	delete(f.volumes, name)
	delete(f.owners, name)
	return nil
}
func (f *fake) VolumeUsage(_ context.Context, _ string) (int64, error) { return 3 << 20, nil }
func (f *fake) Pull(_ context.Context, image string, cachedOK bool) error {
	if err := f.do("pull " + image); err != nil {
		return err
	}
	if d, ok := f.remote[image]; ok && !cachedOK {
		f.images[image] = d
	}
	return nil
}

func (f *fake) ImageConfig(_ context.Context, image string) (ImageConfig, error) {
	d, _ := f.ImageDigest(context.Background(), image)
	return f.configs[d], f.do("image-config " + image)
}
func (f *fake) CreateVM(_ context.Context, vm VM) error {
	// Like msb, which records a VM even if it fails to boot.
	// It also records what the image sets as settings of the VM.
	image := f.configs[f.digest(vm.Image)]
	for _, kv := range image.Env {
		if k, v, _ := strings.Cut(kv, "="); vm.Env[k] == "" {
			vm.Env = maps.Clone(vm.Env)
			vm.Env[k] = v
		}
	}
	vm.User, vm.Workdir = cmp.Or(vm.User, image.User), cmp.Or(vm.Workdir, image.Workdir)
	f.vms[vm.Name], f.vmIDs[vm.Name] = vm, f.identity()
	delete(f.stopped, vm.Name)
	_, digest, pinned := strings.Cut(vm.Image, "@")
	if !pinned {
		digest = f.digest(vm.Image)
	}
	f.digests[vm.Name] = digest
	return f.do("create " + vm.Name)
}
func (f *fake) Exec(_ context.Context, _ string, c Command) error {
	f.execs = append(f.execs, c)
	return f.do("exec " + strings.Join(c.Args, " "))
}
func (f *fake) Output(_ context.Context, _ string, c Command) (string, error) {
	return f.output, f.do("output " + strings.Join(c.Args, " "))
}

func (f *fake) digest(image string) string {
	if _, d, ok := strings.Cut(image, "@"); ok {
		return d
	}
	if d, ok := f.images[image]; ok {
		return d
	}
	return "sha256:first"
}

func (f *fake) ImageDigest(_ context.Context, image string) (string, error) {
	return f.digest(image), nil
}

func (f *fake) VerifySecret(reference string) error {
	if f.noValue[reference] {
		return errors.New("no value")
	}
	return nil
}

// Config reports a VM as msb inspect does.
func (f *fake) Config(_ context.Context, name string) ([]byte, error) {
	vm, ok := f.vms[name]
	if !ok {
		return nil, errors.New("no VM " + name)
	}
	type m = map[string]any
	var env, mounts, ports, secretList []any
	for _, k := range slices.Sorted(maps.Keys(vm.Env)) {
		env = append(env, m{"key": k, "value": vm.Env[k]})
	}
	for _, mount := range vm.Mounts {
		kind, source := "Named", "name"
		if mount.IsDir {
			kind, source = "Bind", "host"
		}
		mounts = append(mounts, m{"type": kind, source: mount.Source, "guest": mount.Target, "host_permissions": "private",
			"stat_virtualization": "strict", "options": m{"readonly": mount.ReadOnly, "noexec": mount.NoExec}})
	}
	for _, p := range vm.Ports {
		protocol := "tcp"
		if p.UDP {
			protocol = "udp"
		}
		ports = append(ports, m{"host_bind": p.Bind, "host_port": p.Host, "guest_port": p.Guest, "protocol": protocol})
	}
	patterns := func(hosts []string) (all []any) {
		for _, h := range hosts {
			all = append(all, m{"exact": h})
		}
		return all
	}
	for _, s := range vm.Secrets {
		secretList = append(secretList, m{"env_var": s.Env, "allowed_hosts": patterns(s.Hosts),
			"placeholder": "$MSB_" + s.Env, "require_tls_identity": true, "source": m{"kind": "store", "reference": s.Store},
			"substitution": m{"headers": true, "header_fields": s.HeaderFields}})
	}
	network := m{"ports": ports}
	if len(secretList) > 0 {
		network["secrets"] = m{"secrets": secretList, "passthrough_hosts": patterns(vm.Passthrough)}
	}
	return json.Marshal(m{
		"env": env, "mounts": mounts, "network": network, "manifest_digest": f.digests[name],
		"runtime": m{"user": vm.User, "workdir": vm.Workdir},
		"image":   m{"Oci": m{"reference": vm.Image, "root_disk": m{"kind": "managed", "size_mib": 4096}}},
		"init":    m{"cmd": vm.Init, "args": []string{}, "env": []any{}},
		"resources": m{"cpus": vm.CPUs, "max_cpus": max(vm.CPUs, vm.MaxCPUs), "memory_mib": vm.MemoryMiB,
			"max_memory_mib": max(vm.MemoryMiB, vm.MaxMemoryMiB), "nested_virt": vm.NestedVirt},
	})
}

type harness struct {
	*Creator
	f    *fake
	out  *strings.Builder
	busy map[int]bool
	// address is the --pair-address of the following runs.
	address string
}

func newHarness(t *testing.T) *harness {
	h := &harness{f: newFake(), out: &strings.Builder{}, busy: map[int]bool{}, address: "192.0.2.5"}
	h.Creator = &Creator{
		Backend:  h.f,
		Store:    NewStore(t.TempDir()),
		Images:   Images{VM: "reg/omv:1", Registry: "reg", Tag: "1"},
		HostCPUs: 8,
		In:       strings.NewReader(""),
		Out:      h.out,
		listen: func(p Port) error {
			if h.busy[p.Host] {
				return syscall.EADDRINUSE
			}
			return nil
		},
		holder: func(Port, string, string) string { return "nginx (pid 7)" },
	}
	return h
}

func (h *harness) run(o Options) error {
	h.f.calls, h.f.execs = nil, nil
	o.PairingAddress = h.address
	return h.Run(context.Background(), o)
}

func (h *harness) must(t *testing.T, o Options) {
	t.Helper()
	if err := h.run(o); err != nil {
		t.Fatal(err)
	}
}

// port is the one a VM, existing or saved, has reserved for orca serve.
func (h *harness) port(t *testing.T, name string) int {
	t.Helper()
	all, err := h.Store.Usages(context.Background(), h.f)
	if err != nil {
		t.Fatal(err)
	}
	if u := all[name]; len(u.Ports) > 0 {
		return u.Ports[0].Host
	}
	return 0
}

func volumes(f *fake) []string { return slices.Sorted(maps.Keys(f.volumes)) }

func TestDefaults(t *testing.T) {
	h := newHarness(t)
	h.must(t, Options{Name: "a"})
	vm := h.f.vms["a"]
	if vm.CPUs != 4 || vm.MemoryMiB != 4096 || vm.NestedVirt || vm.Image != "reg/omv:1" {
		t.Errorf("VM: %+v", vm)
	}
	if want := []Port{serverPort(6768)}; !slices.Equal(vm.Ports, want) {
		t.Errorf("ports: %v", vm.Ports)
	}
	if want := map[string]int{"a-home-orca": 1024, "a-omv-images": 10240}; !maps.Equal(h.f.volumes, want) {
		t.Errorf("volumes: %v", h.f.volumes)
	}
	if vm.Init != "/init" {
		t.Errorf("init: %q", vm.Init)
	}
	want := map[string]string{"OMV_ORCA_PORT": "6768", "OMV_PAIRING_ADDRESS": "192.0.2.5:6768", "OMV_PAIRING_PORT_ADDED": "6768", "OMV_IMAGE_REGISTRY": "reg", "OMV_IMAGE_TAG": "1"}
	if !maps.Equal(vm.Env, want) {
		t.Errorf("VM environment: %v", vm.Env)
	}
	if len(h.f.execs) == 0 || h.f.execs[0].Args[0] != "omv-ready" || h.f.execs[0].User != "orca" {
		t.Errorf("did not wait for orca serve: %v", h.f.execs)
	}
	if !slices.Contains(h.f.calls, "exec podman --log-level=error pull reg/omv-agent-pi:1") {
		t.Errorf("agents not pulled: %v", h.f.calls)
	}
	if out := h.out.String(); strings.Contains(out, "orca://") || !strings.Contains(out, "run `omv pair a`.") {
		t.Errorf("how to pair: %s", out)
	}

	h.HostCPUs = 1
	h.must(t, Options{Name: "b"})
	if h.f.vms["b"].CPUs != 1 || h.port(t, "b") != 6769 {
		t.Errorf("second VM: %+v", h.f.vms["b"])
	}
}

func TestNestedVirt(t *testing.T) {
	h := newHarness(t)
	h.must(t, Options{Name: "a", NestedVirt: true})
	if h.f.volumes["a-msb"] != 10240 || !h.f.vms["a"].NestedVirt {
		t.Errorf("volumes %v, VM %+v", h.f.volumes, h.f.vms["a"])
	}
}

func TestExistingVMIsUntouched(t *testing.T) {
	h := newHarness(t)
	h.must(t, Options{Name: "a"})
	if err := h.run(Options{Name: "a"}); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatal(err)
	}
	if len(h.f.calls) != 0 {
		t.Errorf("calls: %v", h.f.calls)
	}
}

func TestRecreateKeepsVolumesAndPort(t *testing.T) {
	h := newHarness(t)
	h.busy[6768] = true
	h.must(t, Options{Name: "a"})
	h.busy[6768] = false
	h.must(t, Options{Name: "a", Recreate: true, NestedVirt: true})
	if h.port(t, "a") != 6769 {
		t.Errorf("port %d", h.port(t, "a"))
	}
	for _, call := range h.f.calls {
		if strings.HasPrefix(call, "volume") && call != "volume a-msb" {
			t.Errorf("unexpected %s", call)
		}
	}
}

func TestRecreateWithBusyPortKeepsVM(t *testing.T) {
	h := newHarness(t)
	h.must(t, Options{Name: "a"})
	h.busy[6768] = true
	if err := h.run(Options{Name: "a", Recreate: true}); err == nil || !strings.Contains(err.Error(), "in use") {
		t.Fatal(err)
	}
	if _, ok := h.f.vms["a"]; !ok || h.port(t, "a") != 6768 {
		t.Errorf("VM or port lost")
	}
}

func TestFailedPullChangesNothing(t *testing.T) {
	h := newHarness(t)
	h.must(t, Options{Name: "a"})
	h.f.fail = "pull"
	if err := h.run(Options{Name: "a", Recreate: true}); err == nil {
		t.Fatal("no error")
	}
	if len(h.f.calls) != 1 {
		t.Errorf("calls: %v", h.f.calls)
	}
}

func TestFailureRemovesOnlyWhatItMade(t *testing.T) {
	for _, step := range []string{"volume a-omv-images", "create", "exec omv-ready", "exec podman", "output omv-pair", "exec /usr/bin/sync"} {
		t.Run(step, func(t *testing.T) {
			h := newHarness(t)
			h.f.volumes["data"] = 0
			h.f.fail = step
			o := Options{Name: "a", Mounts: []Mount{{Source: "data", Target: "/data"}, {Source: "new", Target: "/new"}}}
			if err := h.run(o); err == nil {
				t.Fatal("no error")
			}
			if len(h.f.vms) != 0 || !slices.Equal(volumes(h.f), []string{"data"}) || h.port(t, "a") != 0 {
				t.Errorf("left: VMs %v, volumes %v, port %d", h.f.vms, volumes(h.f), h.port(t, "a"))
			}
		})
	}
}

func TestNoPairingURL(t *testing.T) {
	h := newHarness(t)
	h.f.output = "Paste this link in Orca\n"
	if err := h.run(Options{Name: "a"}); err == nil || !strings.Contains(err.Error(), "printed none") {
		t.Fatal(err)
	}
}

func TestPair(t *testing.T) {
	h := newHarness(t)
	if _, err := h.Pair(context.Background(), "a"); err == nil || !strings.Contains(err.Error(), "no VM a") {
		t.Fatal(err)
	}
	h.must(t, Options{Name: "a"})
	h.f.calls = nil
	url, err := h.Pair(context.Background(), "a")
	if err != nil || url != "orca://pair?code=x" || !slices.Equal(h.f.calls, []string{"output omv-pair"}) {
		t.Errorf("%q, %v, calls %q", url, err, h.f.calls)
	}
	// A stopped VM is not started, and nothing runs in it, as that would boot it.
	h.f.stopped["a"], h.f.calls = true, nil
	url, err = h.Pair(context.Background(), "a")
	if url != "" || err == nil || !strings.Contains(err.Error(), "omv start a") {
		t.Errorf("%q, %v", url, err)
	}
	if !h.f.stopped["a"] || len(h.f.calls) != 0 {
		t.Errorf("calls %q", h.f.calls)
	}
}

func TestFailedRecreateCanBeRetried(t *testing.T) {
	h := newHarness(t)
	h.must(t, Options{Name: "a"})
	h.f.fail = "create"
	for range 2 {
		if err := h.run(Options{Name: "a", Recreate: true}); err == nil {
			t.Fatal("no error")
		}
		if len(h.f.volumes) != 2 || h.port(t, "a") != 6768 {
			t.Fatalf("volumes %v, port %d", h.f.volumes, h.port(t, "a"))
		}
	}
	h.f.fail = ""
	h.must(t, Options{Name: "a", Recreate: true}) // without a terminal
	if h.port(t, "a") != 6768 {
		t.Errorf("port %d", h.port(t, "a"))
	}
}

func TestLeftoverVolumes(t *testing.T) {
	tests := []struct {
		name        string
		interactive bool
		recreate    bool
		input       string
		ok, deleted bool
		unlabelled  bool
	}{
		{name: "no terminal", input: "r\n"},
		{name: "no terminal, --recreate", recreate: true},
		{name: "default is cancel", interactive: true, input: "\n"},
		{name: "end of input", interactive: true},
		{name: "reuse", interactive: true, input: "r\n", ok: true},
		{name: "delete unconfirmed", interactive: true, input: "d\nyes\n"},
		{name: "delete", interactive: true, input: "d\na\n", ok: true, deleted: true},
		{name: "reuse unlabelled", interactive: true, input: "r\n", unlabelled: true, ok: true},
		{name: "delete unlabelled", interactive: true, input: "d\na\n", unlabelled: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			h.f.volumes["a-home-orca"] = 1
			if !tt.unlabelled {
				h.f.owners["a-home-orca"] = "a"
			}
			h.Interactive, h.In = tt.interactive, strings.NewReader(tt.input)
			err := h.run(Options{Name: "a", Recreate: tt.recreate})
			if (err == nil) != tt.ok {
				t.Fatal(err)
			}
			if deleted := slices.Contains(h.f.calls, "volume-rm a-home-orca"); deleted != tt.deleted {
				t.Errorf("deleted: %v", h.f.calls)
			}
			// 1 is the old volume, 1024 a new one.
			want := 1
			if tt.deleted {
				want = 1024
			}
			if h.f.volumes["a-home-orca"] != want {
				t.Errorf("home volume: %v", h.f.volumes)
			}
			if !tt.ok && len(h.f.calls) != 0 {
				t.Errorf("calls: %v", h.f.calls)
			}
		})
	}
}

func TestPortsAreNotShared(t *testing.T) {
	h := newHarness(t)
	h.Out = io.Discard
	h.must(t, Options{Name: "a", Ports: []Port{{Bind: "127.0.0.1", Host: 6769, Guest: 80}}})
	// a is "stopped": nothing listens, yet its ports stay taken.
	h.must(t, Options{Name: "b"})
	if h.port(t, "b") != 6770 {
		t.Errorf("port %d", h.port(t, "b"))
	}
	for _, port := range []int{6768, 6769, 6770} {
		err := h.run(Options{Name: "c", Ports: []Port{{Bind: "127.0.0.1", Host: port, Guest: 80}}})
		if err == nil || !strings.Contains(err.Error(), "reserved") {
			t.Errorf("port %d: %v", port, err)
		}
	}
	err := h.run(Options{Name: "b", Recreate: true, Ports: []Port{{Bind: "127.0.0.1", Host: 1000, Guest: 6770}}})
	if err == nil || !strings.Contains(err.Error(), "taken by orca serve") {
		t.Error(err)
	}
}

func TestCannotTakeAnotherVMsVolume(t *testing.T) {
	h := newHarness(t)
	h.must(t, Options{Name: "a"})
	err := h.run(Options{Name: "b", Mounts: []Mount{{Source: "a-home-orca", Target: "/a"}}})
	if err == nil || !strings.Contains(err.Error(), "only a VM named a") {
		t.Fatal(err)
	}
}

func TestClosedPipeAtPrompt(t *testing.T) {
	for _, command := range []string{"create", "update"} {
		t.Run(command, func(t *testing.T) {
			h := updatable(t)
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			r.Close()
			defer w.Close()
			input := strings.NewReader("y\n")
			h.Interactive, h.In, h.Out = true, input, w
			if command == "create" {
				h.f.volumes["b-home-orca"] = 1
				err = h.run(Options{Name: "b"})
			} else {
				err = h.update(false)
			}
			if !errors.Is(err, syscall.EPIPE) || input.Len() != len("y\n") || changed(h.f.calls) {
				t.Fatalf("error %v, unread bytes %d, calls %v", err, input.Len(), h.f.calls)
			}
			unlock, err := h.Store.Lock()
			if err != nil {
				t.Fatal(err)
			}
			unlock()
		})
	}
}

func TestInterruptAtPrompt(t *testing.T) {
	h := newHarness(t)
	h.f.volumes["a-home-orca"] = 1
	r, w := io.Pipe() // nobody types anything
	defer w.Close()
	h.Interactive, h.In = true, r
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if err := h.Run(ctx, Options{Name: "a"}); !errors.Is(err, errCancelled) {
		t.Fatal(err)
	}
}
