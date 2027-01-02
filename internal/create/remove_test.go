package create

import (
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// removing returns a harness with a stopped VM "a", which has its own volumes and "data", added with -v.
func removing(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	h.must(t, Options{Name: "a", NestedVirt: true, Mounts: []Mount{{Source: "data", Target: "/data"}}})
	h.f.stopped["a"] = true
	return h
}

var aVolumes = []string{"a-home-orca", "a-msb", "a-omv-images", "data"}

// rm removes a VM, with answer typed at a terminal, or without one if answer is "-".
func (h *harness) rm(name, answer string, o RemoveOptions) error {
	h.f.calls = nil
	h.out.Reset()
	h.Interactive = answer != "-"
	h.In = strings.NewReader(answer + "\n")
	return h.Remove(context.Background(), name, o)
}

func wantOut(t *testing.T, h *harness, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(h.out.String(), w) {
			t.Errorf("output lacks %q:\n%s", w, h.out)
		}
	}
}

func TestRemoveStoppedKeepsVolumes(t *testing.T) {
	h := removing(t)
	// Nothing to ask, terminal or not.
	if err := h.rm("a", "-", RemoveOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(h.f.vms) != 0 || !slices.Equal(volumes(h.f), aVolumes) {
		t.Errorf("VMs %v, volumes %v", h.f.vms, volumes(h.f))
	}
	if want := []string{"rm a"}; !slices.Equal(h.f.calls, want) {
		t.Errorf("calls %q", h.f.calls)
	}
	wantOut(t, h, "VM a is removed.", "a-home-orca", "a-msb", "3 MiB", "omv rm --volumes a deletes them", "(data)")
	if h.port(t, "a") != 0 {
		t.Error("the port is still reserved")
	}
}

// Like docker and msb: rm stops nothing, whatever it is told.
func TestRemoveRefusesRunning(t *testing.T) {
	for _, o := range []RemoveOptions{{}, {Yes: true}, {Volumes: true}, {Volumes: true, Yes: true}} {
		for _, answer := range []string{"a", "-"} {
			h := removing(t)
			h.f.stopped["a"] = false
			err := h.rm("a", answer, o)
			if err == nil || !strings.Contains(err.Error(), "omv stop a") || len(h.f.calls) != 0 || h.f.stopped["a"] {
				t.Errorf("%+v, answer %q: %v, calls %q", o, answer, err, h.f.calls)
			}
			if strings.Contains(h.out.String(), "Type a") {
				t.Errorf("%+v: asked about a VM it refuses:\n%s", o, h.out)
			}
		}
	}
}

func TestRemoveVolumes(t *testing.T) {
	// "y" is not enough to delete data.
	for _, answer := range []string{"", "y", "b"} {
		h := removing(t)
		if err := h.rm("a", answer, RemoveOptions{Volumes: true}); !errors.Is(err, errCancelled) {
			t.Errorf("answer %q: %v", answer, err)
		}
		if len(h.f.calls) != 0 || len(h.f.vms) != 1 {
			t.Errorf("answer %q changed something: %q", answer, h.f.calls)
		}
	}
	h := removing(t)
	err := h.rm("a", "-", RemoveOptions{Volumes: true})
	if err == nil || !strings.Contains(err.Error(), "--yes") || len(h.f.calls) != 0 {
		t.Errorf("without a terminal: %v, calls %q", err, h.f.calls)
	}

	for _, tt := range []struct {
		answer string
		yes    bool
	}{{"a", false}, {"-", true}} {
		h := removing(t)
		if err := h.rm("a", tt.answer, RemoveOptions{Volumes: true, Yes: tt.yes}); err != nil {
			t.Fatal(err)
		}
		want := []string{"rm a", "volume-rm a-home-orca", "volume-rm a-omv-images", "volume-rm a-msb"}
		if !slices.Equal(h.f.calls, want) {
			t.Errorf("calls %q", h.f.calls)
		}
		// Not the one added with -v.
		if !slices.Equal(volumes(h.f), []string{"data"}) {
			t.Errorf("volumes %v", volumes(h.f))
		}
		wantOut(t, h, "cannot be brought back", "omv does not delete volumes added with -v (data)")
	}
}

func TestRemoveUnknown(t *testing.T) {
	h := removing(t)
	for _, o := range []RemoveOptions{{}, {Volumes: true, Yes: true}} {
		err := h.rm("b", "-", o)
		if err == nil || !strings.Contains(err.Error(), "there is no VM b") || len(h.f.calls) != 0 {
			t.Errorf("%+v: %v, calls %q", o, err, h.f.calls)
		}
	}
}

func TestRemoveVolumesOfRemovedVM(t *testing.T) {
	h := removing(t)
	if err := h.rm("a", "-", RemoveOptions{Yes: true}); err != nil {
		t.Fatal(err)
	}
	err := h.rm("a", "-", RemoveOptions{Yes: true})
	if err == nil || !strings.Contains(err.Error(), "omv rm --volumes a") || len(h.f.calls) != 0 {
		t.Errorf("%v, calls %q", err, h.f.calls)
	}
	if err := h.rm("a", "", RemoveOptions{Volumes: true}); !errors.Is(err, errCancelled) || len(h.f.calls) != 0 {
		t.Errorf("%v, calls %q", err, h.f.calls)
	}
	if err := h.rm("a", "a", RemoveOptions{Volumes: true}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(volumes(h.f), []string{"data"}) {
		t.Errorf("volumes %v", volumes(h.f))
	}
}

func TestRemoveRefusesSharedVolume(t *testing.T) {
	// b mounts a volume of the name a's will have, before there is an a.
	h := newHarness(t)
	// As an older omv or omsb allows: create does not.
	h.f.vms["b"] = VM{Name: "b", Mounts: []Mount{{Source: "a-home-orca", Target: "/a"}}}
	h.f.stopped["b"] = true
	// a's own by its label, as after omsb gave it to b.
	h.f.volumes["a-home-orca"], h.f.owners["a-home-orca"] = 1, "a"
	h.f.vms["a"], h.f.stopped["a"] = VM{Name: "a"}, true
	err := h.rm("a", "-", RemoveOptions{Volumes: true, Yes: true})
	if err == nil || !strings.Contains(err.Error(), "also mounted by VM b") || len(h.f.calls) != 0 {
		t.Errorf("%v, calls %q", err, h.f.calls)
	}
	// So does a VM that is only saved.
	config, err := h.f.Config(context.Background(), "b")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Store.Save("b", config); err != nil {
		t.Fatal(err)
	}
	delete(h.f.vms, "b")
	err = h.rm("a", "-", RemoveOptions{Volumes: true, Yes: true})
	if err == nil || !strings.Contains(err.Error(), "also mounted by VM b") || len(h.f.calls) != 0 {
		t.Errorf("%v, calls %q", err, h.f.calls)
	}
	if err := h.rm("a", "-", RemoveOptions{Yes: true}); err != nil {
		t.Errorf("keeping the volumes: %v", err)
	}
}

// msb modify --volume-rm --next-start takes a mount from a running VM's settings, not from the VM.
func TestRemoveRefusesAVolumeARunningVMStillHas(t *testing.T) {
	h := removing(t)
	h.must(t, Options{Name: "b"})
	holding := h.f.vms["b"]
	holding.Mounts = append(slices.Clone(holding.Mounts), Mount{Source: "a-home-orca", Target: "/data"})
	h.f.active = map[string]VM{"b": holding}
	err := h.rm("a", "-", RemoveOptions{Volumes: true, Yes: true})
	if err == nil || !strings.Contains(err.Error(), "also mounted by VM b") || len(h.f.calls) != 0 {
		t.Errorf("%v, calls %q", err, h.f.calls)
	}
	// A stopped VM holds nothing: what it had mounted does not count.
	h.f.stopped["b"] = true
	if err := h.rm("a", "-", RemoveOptions{Volumes: true, Yes: true}); err != nil {
		t.Error(err)
	}
}

// "Start fresh" does not delete what rm --volumes would refuse to.
func TestStartFreshKeepsSharedVolumes(t *testing.T) {
	share := func(h *harness) {
		h.f.vms["b"] = VM{Name: "b", Mounts: []Mount{{Source: "a-home-orca", Target: "/data"}}}
		h.f.stopped["b"] = true
	}
	// b is stopped, or only saved.
	for _, saved := range []bool{false, true} {
		h := removing(t)
		if err := h.rm("a", "-", RemoveOptions{}); err != nil {
			t.Fatal(err)
		}
		share(h)
		if saved {
			config, err := h.f.Config(context.Background(), "b")
			if err != nil {
				t.Fatal(err)
			}
			if err := h.Store.Save("b", config); err != nil {
				t.Fatal(err)
			}
			delete(h.f.vms, "b")
		}
		h.f.calls, h.Interactive, h.In = nil, true, strings.NewReader("d\na\n")
		h.out.Reset()
		err := h.Run(context.Background(), Options{Name: "a"})
		if !errors.Is(err, errCancelled) || len(h.f.calls) != 0 || !slices.Equal(volumes(h.f), aVolumes) {
			t.Errorf("saved %v: %v, calls %q", saved, err, h.f.calls)
		}
		wantOut(t, h, "a-home-orca is also mounted by VM b", "[r]euse them, or [c]ancel?")
	}

	// b takes one while omv waits: none of them is deleted.
	h := removing(t)
	if err := h.rm("a", "-", RemoveOptions{}); err != nil {
		t.Fatal(err)
	}
	h.f.calls, h.Interactive = nil, true
	h.In = &answering{strings.NewReader("d\na\n"), func() { share(h) }}
	err := h.Run(context.Background(), Options{Name: "a"})
	if err == nil || !strings.Contains(err.Error(), "also mounted by VM b") || !slices.Equal(volumes(h.f), aVolumes) ||
		slices.ContainsFunc(h.f.calls, func(c string) bool { return strings.HasPrefix(c, "volume-rm") }) {
		t.Errorf("%v, calls %q", err, h.f.calls)
	}
}

// A --recreate that failed leaves only saved settings, which reserve the ports.
func TestRemoveSavedOnly(t *testing.T) {
	h := removing(t)
	h.f.fail = "create a"
	if err := h.run(Options{Name: "a", Recreate: true}); err == nil {
		t.Fatal("recreated")
	}
	h.f.fail = ""
	if len(h.f.vms) != 0 || h.port(t, "a") == 0 {
		t.Fatalf("VMs %v", h.f.vms)
	}
	if err := h.rm("a", "-", RemoveOptions{}); err != nil {
		t.Fatal(err)
	}
	if stopped, saved, err := h.Store.Recorded("a"); stopped || saved || err != nil {
		t.Errorf("stopped %v, saved %v, %v", stopped, saved, err)
	}
	if h.port(t, "a") != 0 || !slices.Equal(volumes(h.f), aVolumes) {
		t.Errorf("port %d, volumes %v", h.port(t, "a"), volumes(h.f))
	}
	wantOut(t, h, "saved settings of VM a are removed", "(data)")
}

func TestRemoveFailures(t *testing.T) {
	h := removing(t)
	h.f.fail = "rm a"
	if err := h.rm("a", "-", RemoveOptions{Volumes: true, Yes: true}); err == nil {
		t.Error("removed")
	}
	if _, ok := h.f.vms["a"]; !ok || !slices.Equal(volumes(h.f), aVolumes) {
		t.Errorf("VMs %v, volumes %v", h.f.vms, volumes(h.f))
	}

	// A volume that cannot be deleted does not stop the others, and the command says how to try again.
	h = removing(t)
	h.f.fail = "volume-rm a-home-orca"
	err := h.rm("a", "-", RemoveOptions{Volumes: true, Yes: true})
	if err == nil || !strings.Contains(err.Error(), "omv rm --volumes a tries again") {
		t.Errorf("%v", err)
	}
	if want := []string{"a-home-orca", "data"}; !slices.Equal(volumes(h.f), want) {
		t.Errorf("volumes %v, want %v", volumes(h.f), want)
	}
	if got := slices.Sorted(maps.Keys(h.f.vms)); len(got) != 0 {
		t.Errorf("VMs %v", got)
	}
	h.f.fail = ""
	if err := h.rm("a", "-", RemoveOptions{Volumes: true, Yes: true}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(volumes(h.f), []string{"data"}) {
		t.Errorf("after the retry: volumes %v", volumes(h.f))
	}
}

// An older omv's -v, and omsb, make volumes of any name, also one like a VM's own.
func TestRemoveKeepsVolumesOmvCannotShowItMade(t *testing.T) {
	h := newHarness(t)
	h.f.volumes["a-home-orca"] = 1
	all := volumes(h.f)
	unchanged := func(o RemoveOptions, want string) {
		t.Helper()
		err := h.rm("a", "-", o)
		if err == nil || !strings.Contains(err.Error(), want) || len(h.f.calls) != 0 || !slices.Equal(volumes(h.f), all) {
			t.Errorf("%+v: %v, calls %q, volumes %v", o, err, h.f.calls, volumes(h.f))
		}
	}
	// There never was a VM a.
	unchanged(RemoveOptions{Volumes: true, Yes: true}, "cannot show that it made a-home-orca")
	unchanged(RemoveOptions{}, "cannot show that it made a-home-orca")

	// Nor does a VM a that reuses it make it a's: none of a's volumes are deleted then.
	h.In, h.Interactive = strings.NewReader("r\n"), true
	h.must(t, Options{Name: "a"})
	h.f.stopped["a"] = true
	all = volumes(h.f)
	unchanged(RemoveOptions{Volumes: true, Yes: true}, "cannot show that it made these volumes for VM a, so it does not delete them: a-home-orca\n")
	if err := h.rm("a", "-", RemoveOptions{Yes: true}); err != nil {
		t.Fatal(err)
	}
	wantOut(t, h, "cannot show that it made a-home-orca for it")
	if !slices.Equal(volumes(h.f), all) {
		t.Errorf("volumes %v, want %v", volumes(h.f), all)
	}
}

func TestRemoveVolumesWithoutTerminalNeedsYes(t *testing.T) {
	// A stopped VM without volumes, and saved settings alone.
	h := newHarness(t)
	h.f.vms["a"], h.f.stopped["a"] = VM{Name: "a"}, true
	if err := h.Store.Save("b", []byte("{}")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "b"} {
		if err := h.rm(name, "-", RemoveOptions{Volumes: true}); !errors.Is(err, errNeedsYes) || len(h.f.calls) != 0 {
			t.Errorf("%s: %v, calls %q", name, err, h.f.calls)
		}
	}
	if saved, err := h.Store.Load("b"); saved == nil || err != nil {
		t.Errorf("saved settings are gone: %v", err)
	}
	for _, name := range []string{"a", "b"} {
		if err := h.rm(name, "-", RemoveOptions{Volumes: true, Yes: true}); err != nil {
			t.Errorf("%s with --yes: %v", name, err)
		}
	}
}

// omv pair takes no lock, and its command boots a VM that stopped after it looked.
func TestRemoveDoesNotStopAVMStartedMeanwhile(t *testing.T) {
	h := removing(t)
	h.f.started = "a"
	unchanged := func(err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "omv stop a") || len(h.f.calls) != 0 {
			t.Errorf("%v, calls %q", err, h.f.calls)
		}
		if _, ok := h.f.vms["a"]; !ok || h.f.stopped["a"] || !slices.Equal(volumes(h.f), aVolumes) {
			t.Errorf("VMs %v, volumes %v", h.f.vms, volumes(h.f))
		}
	}
	// Right as it is removed, which msb refuses.
	unchanged(h.rm("a", "-", RemoveOptions{Volumes: true, Yes: true}))
	if h.f.removes != 1 {
		t.Errorf("%d removes tried", h.f.removes)
	}

	// While omv waits for the answer: it does not even try.
	h = removing(t)
	h.f.calls, h.Interactive = nil, true
	h.In = &answering{strings.NewReader("a\n"), func() { h.f.stopped["a"] = false }}
	unchanged(h.Remove(context.Background(), "a", RemoveOptions{Volumes: true}))
	if h.f.removes != 0 {
		t.Errorf("%d removes tried", h.f.removes)
	}
}

// omsb can make or replace a VM while omv waits, which was not what the user was asked about.
func TestRemoveStopsIfTheVMChangesAtTheQuestion(t *testing.T) {
	for _, tt := range []struct {
		name    string
		removed bool // before rm, which then only has volumes to delete
		then    func(*harness)
	}{
		{"made", true, func(h *harness) { h.f.vms["a"], h.f.stopped["a"] = VM{Name: "a"}, true }},
		{"replaced", false, func(h *harness) { h.f.vmIDs["a"] = "another" }},
		{"removed", false, func(h *harness) { delete(h.f.vms, "a") }},
	} {
		h := removing(t)
		if tt.removed {
			if err := h.rm("a", "-", RemoveOptions{}); err != nil {
				t.Fatal(err)
			}
		}
		h.f.calls, h.Interactive = nil, true
		h.In = &answering{strings.NewReader("a\n"), func() { tt.then(h) }}
		err := h.Remove(context.Background(), "a", RemoveOptions{Volumes: true})
		if err == nil || !strings.Contains(err.Error(), "while omv was waiting") || len(h.f.calls) != 0 ||
			!slices.Equal(volumes(h.f), aVolumes) {
			t.Errorf("%s: %v, calls %q, volumes %v", tt.name, err, h.f.calls, volumes(h.f))
		}
	}
}

// writing runs then when a line with the text is written, which can take as long as the reader likes.
type writing struct {
	io.Writer
	text string
	then func()
}

func (w *writing) Write(p []byte) (int, error) {
	if w.then != nil && strings.Contains(string(p), w.text) {
		w.then()
		w.then = nil
	}
	return w.Writer.Write(p)
}

// A volume that takes the name after the last look at its label is not deleted either.
func TestVolumeReplacedAfterTheLastCheck(t *testing.T) {
	replace := func(h *harness) func() {
		return func() { delete(h.f.owners, "a-home-orca"); h.f.volumeIDs["a-home-orca"] = "another" }
	}
	check := func(h *harness, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "was replaced") || h.f.volumes["a-home-orca"] == 0 {
			t.Errorf("%v, volumes %v", err, h.f.volumes)
		}
	}
	h := removing(t)
	h.Out = &writing{h.out, "Deleting volume a-home-orca", replace(h)}
	check(h, h.rm("a", "-", RemoveOptions{Volumes: true, Yes: true}))

	// Nor by create's start fresh.
	h = removing(t)
	if err := h.rm("a", "-", RemoveOptions{}); err != nil {
		t.Fatal(err)
	}
	h.Out = &writing{h.out, "Deleting volume a-home-orca", replace(h)}
	h.Interactive, h.In = true, strings.NewReader("d\na\n")
	check(h, h.run(Options{Name: "a", NestedVirt: true}))
}

func TestRemoveCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	h := newHarness(t)
	if err := h.Store.Save("a", []byte("{}")); err != nil {
		t.Fatal(err)
	}
	// Nothing is asked, and msb has no part in removing saved settings.
	if err := h.Remove(ctx, "a", RemoveOptions{}); !errors.Is(err, errCancelled) {
		t.Errorf("%v", err)
	}
	if saved, err := h.Store.Load("a"); saved == nil || err != nil {
		t.Errorf("saved settings are gone: %v", err)
	}
}

// The record that a VM is to be left stopped can be left without VM or saved settings.
func TestRemoveStoppedRecordAlone(t *testing.T) {
	h := newHarness(t)
	h.f.vms["a"], h.f.stopped["a"] = VM{Name: "a"}, true
	// A directory with a file in it cannot be removed as the record is.
	record := h.Store.stoppedPath("a")
	if err := os.MkdirAll(filepath.Join(record, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := h.rm("a", "-", RemoveOptions{}); err == nil || !strings.Contains(err.Error(), "Run this again") {
		t.Fatalf("%v", err)
	}
	if err := os.Remove(filepath.Join(record, "x")); err != nil {
		t.Fatal(err)
	}
	if err := h.rm("a", "-", RemoveOptions{}); err != nil {
		t.Fatal(err)
	}
	if stopped, saved, err := h.Store.Recorded("a"); stopped || saved || err != nil {
		t.Errorf("stopped %v, saved %v, %v", stopped, saved, err)
	}
}

// A volume named like a VM's own is only mounted into that VM, with or without the label, and whether or not
// there is such a VM or volume.
func TestCannotMountAVolumeNamedLikeAnotherVMsOwn(t *testing.T) {
	h := removing(t)
	if err := h.rm("a", "-", RemoveOptions{Yes: true}); err != nil {
		t.Fatal(err)
	}
	// From an older omv or omsb.
	h.f.volumes["c-msb"] = 1
	h.must(t, Options{Name: "b"})
	for _, volume := range []string{"a-home-orca", "c-msb", "new-omv-images"} {
		for _, o := range []Options{{Name: "d"}, {Name: "b", Recreate: true}} {
			o.Mounts = []Mount{{Source: volume, Target: "/data"}}
			err := h.run(o)
			if err == nil || !strings.Contains(err.Error(), "only a VM named") || len(h.f.calls) != 0 {
				t.Errorf("%s into %s: %v, calls %q", volume, o.Name, err, h.f.calls)
			}
		}
	}
	// Other names are anyone's, also ones that only look alike.
	h.must(t, Options{Name: "e", Mounts: []Mount{
		{Source: "data", Target: "/data"}, {Source: "msb", Target: "/b"}, {Source: "a-msb-cache", Target: "/c"},
	}})
}

// A VM given such a volume before this rule keeps it, as --recreate changes only what is named.
func TestRecreateKeepsAMountNamedLikeAnotherVMsOwn(t *testing.T) {
	h := newHarness(t)
	h.must(t, Options{Name: "b", Mounts: []Mount{{Source: "shared", Target: "/data"}}})
	vm := h.f.vms["b"]
	for i := range vm.Mounts {
		if vm.Mounts[i].Source == "shared" {
			vm.Mounts[i].Source = "a-home-orca"
		}
	}
	h.f.volumes["a-home-orca"] = 1
	h.must(t, Options{Name: "b", Recreate: true})
	if !slices.ContainsFunc(h.f.vms["b"].Mounts, func(m Mount) bool { return m.Source == "a-home-orca" }) {
		t.Errorf("mounts %v", h.f.vms["b"].Mounts)
	}
}

// answering runs then when the answer is read, as something else may while omv waits for it.
type answering struct {
	io.Reader
	then func()
}

func (a *answering) Read(p []byte) (int, error) {
	if a.then != nil {
		a.then()
		a.then = nil
	}
	return a.Reader.Read(p)
}

// omsb takes no lock, so what was listed can be something else by the time of the answer.
func TestRemoveChecksAgainAfterTheQuestion(t *testing.T) {
	for _, tt := range []struct {
		name, want string
		then       func(*harness)
	}{
		{"replaced", "no longer says", func(h *harness) { delete(h.f.owners, "a-omv-images") }},
		{"mounted", "also mounted by VM b", func(h *harness) {
			h.f.vms["b"] = VM{Name: "b", Mounts: []Mount{{Source: "a-home-orca", Target: "/data"}}}
		}},
	} {
		h := removing(t)
		h.f.calls, h.Interactive = nil, true
		h.In = &answering{strings.NewReader("a\n"), func() { tt.then(h) }}
		err := h.Remove(context.Background(), "a", RemoveOptions{Volumes: true})
		if err == nil || !strings.Contains(err.Error(), tt.want) || len(h.f.calls) != 0 || !slices.Equal(volumes(h.f), aVolumes) {
			t.Errorf("%s: %v, calls %q, volumes %v", tt.name, err, h.f.calls, volumes(h.f))
		}
	}

	// Replaced while the VM is removed: that one stays, and the others are deleted.
	h := removing(t)
	h.f.onRemove = func() { delete(h.f.owners, "a-omv-images") }
	err := h.rm("a", "-", RemoveOptions{Volumes: true, Yes: true})
	if err == nil || !strings.Contains(err.Error(), "a-omv-images is not deleted") {
		t.Errorf("%v", err)
	}
	if want := []string{"a-omv-images", "data"}; !slices.Equal(volumes(h.f), want) {
		t.Errorf("volumes %v, want %v", volumes(h.f), want)
	}
}

func TestLeftoverVolumeReplacedAtThePrompt(t *testing.T) {
	h := newHarness(t)
	h.f.volumes["a-home-orca"], h.f.owners["a-home-orca"] = 1, "a"
	h.Interactive = true
	h.In = &answering{strings.NewReader("d\na\n"), func() { delete(h.f.owners, "a-home-orca") }}
	err := h.run(Options{Name: "a"})
	if err == nil || !strings.Contains(err.Error(), "a-home-orca is not deleted") || h.f.volumes["a-home-orca"] != 1 {
		t.Errorf("%v, volumes %v", err, h.f.volumes)
	}
}
