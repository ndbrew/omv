package create

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// updatable is a harness with VM a on reg/omv:1, which has a newer image in the registry.
func updatable(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	h.f.configs["sha256:first"] = ImageConfig{Env: []string{"PATH=/old", "KEPT=image"}, User: "orca", Workdir: "/home/orca"}
	h.f.configs["sha256:second"] = ImageConfig{Env: []string{"PATH=/new", "KEPT=new"}, User: "orca2", Workdir: "/home/orca",
		Labels: map[string]string{versionLabel: "2.0.1", revisionLabel: "abc123"}}
	h.must(t, Options{Name: "a", CPUs: 2, MemoryMiB: 1024,
		Ports:  []Port{{Bind: "127.0.0.1", Host: 8000, Guest: 80}},
		Mounts: []Mount{{Source: "data", Target: "/data", ReadOnly: true}}})
	vm := h.f.vms["a"]
	// Set by hand, and so kept although the image has the variable.
	vm.Env["KEPT"] = "by hand"
	h.f.vms["a"] = vm
	h.f.images["reg/omv:1"] = "sha256:first"
	h.f.remote["reg/omv:1"] = "sha256:second"
	// Update keeps the VM's address.
	h.address = ""
	h.out.Reset()
	return h
}

func (h *harness) update(yes bool) error {
	h.f.calls, h.f.execs = nil, nil
	return h.Update(context.Background(), "a", yes)
}

// changed reports whether anything but images was touched.
func changed(calls []string) bool {
	return slices.ContainsFunc(calls, func(c string) bool {
		return !strings.HasPrefix(c, "pull ") && !strings.HasPrefix(c, "image-config ")
	})
}

func TestUpdate(t *testing.T) {
	h := updatable(t)
	before := h.f.vms["a"]
	volumesBefore := volumes(h.f)
	if err := h.update(true); err != nil {
		t.Fatal(err)
	}
	got := h.f.vms["a"]
	if got.Image != "reg/omv:1" || h.f.digests["a"] != "sha256:second" {
		t.Errorf("image %s %s", got.Image, h.f.digests["a"])
	}
	if got.CPUs != 2 || got.MemoryMiB != 1024 || !slices.Equal(got.Ports, before.Ports) ||
		!slices.Equal(got.Mounts, before.Mounts) || got.Env["OMV_PAIRING_ADDRESS"] != before.Env["OMV_PAIRING_ADDRESS"] ||
		got.Env["OMV_IMAGE_TAG"] != "1" || !slices.Equal(volumes(h.f), volumesBefore) {
		t.Errorf("got %+v\nbefore %+v", got, before)
	}
	// The new image's own settings apply, but not over one set by hand.
	if got.Env["PATH"] != "/new" || got.User != "orca2" || got.Env["KEPT"] != "by hand" {
		t.Errorf("image settings: %+v", got)
	}
	// The sandbox images in the VM are not updated.
	if !slices.Contains(h.f.calls, "exec sh -c "+pullMissing+" sh reg/omv-sandbox:1") {
		t.Errorf("calls: %v", h.f.calls)
	}
	// The old image is kept under its digest before the tag moves.
	want := []string{"pull reg/omv:1", "image-config reg/omv:1", "pull reg/omv@sha256:first", "pull reg/omv:1"}
	if !slices.Equal(h.f.calls[:len(want)], want) {
		t.Errorf("calls: %v", h.f.calls)
	}
	for _, want := range []string{"current  reg/omv:1 sha256:first", "target   reg/omv:1 sha256:second (version 2.0.1, commit abc123)",
		"not backward compatible", "migrate the home directory", "Orca version", "cannot simply be undone", "ends its running",
		"To pair an Orca client, run `omv pair a`."} {
		if !strings.Contains(h.out.String(), want) {
			t.Errorf("no %q in\n%s", want, h.out)
		}
	}
	if _, err := os.Stat(h.Store.CachePath("a")); !os.IsNotExist(err) {
		t.Errorf("settings still saved: %v", err)
	}

	// --recreate stays on the new image when the tag moves on.
	h.f.images["reg/omv:1"] = "sha256:third"
	h.must(t, Options{Name: "a", Recreate: true})
	if got := h.f.vms["a"].Image; got != "reg/omv@sha256:second" {
		t.Errorf("recreated on %s", got)
	}
}

func TestUpdateUpToDate(t *testing.T) {
	h := updatable(t)
	h.f.remote["reg/omv:1"] = "sha256:first"
	if err := h.update(false); err != nil {
		t.Fatal(err)
	}
	if changed(h.f.calls) || !strings.Contains(h.out.String(), "already up to date") {
		t.Error(h.f.calls, h.out)
	}
}

func TestUpdateLeavesVMAsFound(t *testing.T) {
	for _, stopped := range []bool{false, true} {
		h := updatable(t)
		h.f.stopped["a"] = stopped
		if err := h.update(true); err != nil {
			t.Fatal(err)
		}
		if h.f.stopped["a"] != stopped || h.f.digests["a"] != "sha256:second" {
			t.Errorf("stopped %v: now %v, calls %q", stopped, h.f.stopped["a"], h.f.calls)
		}
		// A running VM is stopped to be replaced, and a stopped one only after the new one got ready.
		stop, ready := slices.Index(h.f.calls, "stop a"), slices.Index(h.f.calls, "exec omv-ready")
		if stop < 0 || ready < 0 || (stop > ready) != stopped {
			t.Errorf("stopped %v: calls %q", stopped, h.f.calls)
		}
		wants := []string{"VM a is running. It is restarted", "You need not stop it first", "Stopping VM a\n",
			"VM a is updated. orca serve listens", "run `omv pair a`."}
		if stopped {
			wants = []string{"VM a is stopped. It is booted", "then stopped again", "need not start or stop it",
				"Stopped VM a again", "VM a is updated, and stopped as before. omv start a",
				"run `omv start a`, then `omv pair a`."}
		}
		for _, want := range wants {
			if !strings.Contains(h.out.String(), want) {
				t.Errorf("stopped %v: no %q in\n%s", stopped, want, h.out)
			}
		}
		if stopped && strings.Contains(h.out.String(), "agent sessions") {
			t.Errorf("warns of sessions of a stopped VM:\n%s", h.out)
		}
	}
}

func TestUpdateDoesNotBootStoppedVMIf(t *testing.T) {
	for name, tc := range map[string]struct {
		set func(h *harness)
		yes bool
	}{
		"declined":         {func(h *harness) { h.Interactive, h.In = true, strings.NewReader("n\n") }, false},
		"without terminal": {func(*harness) {}, false},
		"up to date":       {func(h *harness) { h.f.remote["reg/omv:1"] = "sha256:first" }, true},
		"pull fails":       {func(h *harness) { h.f.fail = "pull reg/omv:1" }, true},
		"port in use":      {func(h *harness) { h.busy[8000] = true }, true},
	} {
		h := updatable(t)
		h.f.stopped["a"] = true
		tc.set(h)
		_ = h.update(tc.yes)
		if !h.f.stopped["a"] || changed(h.f.calls) || h.f.digests["a"] != "sha256:first" {
			t.Errorf("%s: calls %q", name, h.f.calls)
		}
	}
}

// failedUpdate fails an update of VM a, which is stopped or not, as the new image never gets ready.
func failedUpdate(t *testing.T, stopped bool) (*harness, error) {
	t.Helper()
	h := updatable(t)
	h.f.stopped["a"], h.f.fail = stopped, "exec omv-ready"
	err := h.update(true)
	if err == nil {
		t.Fatal("updated")
	}
	h.f.fail = ""
	h.out.Reset()
	return h, err
}

func (h *harness) recorded(t *testing.T) (stopped, saved bool) {
	t.Helper()
	stopped, saved, err := h.Store.Recorded("a")
	if err != nil {
		t.Fatal(err)
	}
	return stopped, saved
}

func TestRetryOfFailedUpdateKeepsState(t *testing.T) {
	for _, stopped := range []bool{true, false} {
		h, err := failedUpdate(t, stopped)
		if _, ok := h.f.vms["a"]; ok {
			t.Fatal("VM kept")
		}
		if strings.Contains(err.Error(), "It was stopped before") != stopped {
			t.Errorf("stopped %v: %v", stopped, err)
		}
		if got, saved := h.recorded(t); got != stopped || !saved {
			t.Errorf("stopped %v: recorded %v, %v", stopped, got, saved)
		}
		// It fails again, and then succeeds.
		h.f.fail = "exec omv-ready"
		if err := h.update(true); err == nil {
			t.Fatal("updated")
		}
		h.f.fail = ""
		h.out.Reset()
		if err := h.update(true); err != nil {
			t.Fatal(err)
		}
		if h.f.stopped["a"] != stopped || slices.Contains(h.f.calls, "stop a") != stopped {
			t.Errorf("stopped %v: calls %q", stopped, h.f.calls)
		}
		want := "It is made and left running"
		if stopped {
			want = "VM a was stopped before an update or --recreate that did not finish"
		}
		if !strings.Contains(h.out.String(), want) {
			t.Errorf("stopped %v: no %q in\n%s", stopped, want, h.out)
		}
		// Nothing is kept once it is done.
		for _, path := range []string{h.Store.CachePath("a"), h.Store.stoppedPath("a")} {
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Errorf("%s: %v", path, err)
			}
		}
	}
}

func TestFailedUpdateThatCannotRemoveTheVM(t *testing.T) {
	for _, stops := range []bool{true, false} {
		h := updatable(t)
		h.f.stopped["a"], h.f.stuck = true, "sha256:second"
		h.Backend = unready{h.f}
		if !stops {
			h.f.fail = "stop"
		}
		err := h.update(true)
		want := "is not running now"
		if !stops {
			want = "may be running now: omv stop a stops it"
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("stops %v: %v", stops, err)
		}
		// The VM is there, and may be running, but is still to be left stopped.
		h.Backend, h.f.stuck, h.f.fail = h.f, "", ""
		h.f.stopped["a"] = false
		h.out.Reset()
		if err := h.update(true); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(h.out.String(), "which ends its running agent sessions") {
			t.Error(h.out)
		}
		if !h.f.stopped["a"] {
			t.Errorf("stops %v: left running, calls %q", stops, h.f.calls)
		}
	}
}

// unready is a fake whose VMs never get ready.
type unready struct{ *fake }

func (u unready) Exec(ctx context.Context, name string, c Command) error {
	if c.Args[0] == "omv-ready" {
		return errors.New("not ready")
	}
	return u.fake.Exec(ctx, name, c)
}

func TestStartAndStopAfterFailedUpdate(t *testing.T) {
	// The VM is left behind, and the user says what it is to be.
	for _, start := range []bool{true, false} {
		h := updatable(t)
		h.f.stopped["a"], h.f.stuck = start, "sha256:second"
		h.Backend = unready{h.f}
		if err := h.update(true); err == nil {
			t.Fatal("updated")
		}
		h.Backend, h.f.stuck = h.f, ""
		var err error
		if start {
			err = h.Start(context.Background(), "a")
		} else {
			err = h.Stop(context.Background(), "a", false)
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := h.update(true); err != nil {
			t.Fatal(err)
		}
		if h.f.stopped["a"] == start {
			t.Errorf("start %v: stopped %v", start, h.f.stopped["a"])
		}
	}
}

func TestUpdateThatCannotStopAgain(t *testing.T) {
	h := updatable(t)
	h.f.stopped["a"], h.f.fail = true, "stop"
	err := h.update(true)
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{"The update itself succeeded", "may still be running", "omv stop --force a"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("no %q in %v", want, err)
		}
	}
	// Not killed, and not left to be made again.
	if h.f.digests["a"] != "sha256:second" || slices.Contains(h.f.calls, "kill a") {
		t.Error(h.f.calls)
	}
	if _, err := os.Stat(h.Store.CachePath("a")); !os.IsNotExist(err) {
		t.Errorf("settings still saved: %v", err)
	}
	if out := h.out.String(); !strings.Contains(out, "updated, but is not stopped") || strings.Contains(out, "stopped as before") {
		t.Error(out)
	}
}

func TestUpdateConfirmation(t *testing.T) {
	for _, tc := range []struct {
		interactive bool
		answer      string
		updates     bool
		want        string
	}{
		{false, "y\n", false, "--yes"},
		{true, "\n", false, "cancelled"},
		{true, "n\n", false, "cancelled"},
		{true, "", false, "cancelled"},
		{true, "y\n", true, ""},
		{true, "yes\n", true, ""},
	} {
		h := updatable(t)
		h.Interactive, h.In = tc.interactive, strings.NewReader(tc.answer)
		err := h.update(false)
		if tc.updates {
			if err != nil || h.f.digests["a"] != "sha256:second" {
				t.Errorf("%q: %v", tc.answer, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), tc.want) || changed(h.f.calls) || h.f.digests["a"] != "sha256:first" {
			t.Errorf("%q: %v, %v", tc.answer, err, h.f.calls)
		}
	}
}

func TestUpdateChangesNothingIf(t *testing.T) {
	for _, fail := range []string{"pull reg/omv:1", "image-config"} {
		h := updatable(t)
		h.f.fail = fail
		err := h.update(true)
		if err == nil || !strings.Contains(err.Error(), "Nothing was changed") || changed(h.f.calls) {
			t.Errorf("%s: %v, %v", fail, err, h.f.calls)
		}
	}
	h := newHarness(t)
	if err := h.update(true); err == nil || !strings.Contains(err.Error(), "there is no VM a") || len(h.f.calls) != 0 {
		t.Error(err, h.f.calls)
	}
	// Volumes alone are not a VM to update.
	h.f.volumes["a-home-orca"] = 1024
	if err := h.update(true); err == nil || !strings.Contains(err.Error(), "there is no VM a") || len(h.f.calls) != 0 {
		t.Error(err, h.f.calls)
	}
}

func TestUpdateWithBusyPortKeepsVM(t *testing.T) {
	h := updatable(t)
	h.busy[8000] = true
	err := h.update(true)
	if err == nil || !strings.Contains(err.Error(), "volumes of VM a are unchanged") || h.f.digests["a"] != "sha256:first" {
		t.Fatal(err)
	}
	if _, ok := h.f.vms["a"]; !ok {
		t.Error("VM removed")
	}
}

func TestFailedUpdateCanBeRecovered(t *testing.T) {
	for _, recover := range []string{"update", "recreate"} {
		h := updatable(t)
		volumesBefore := volumes(h.f)
		h.f.fail = "exec omv-ready"
		err := h.update(true)
		if err == nil {
			t.Fatal("updated")
		}
		for _, want := range []string{"VM a is removed", "volumes are kept", "may have started and changed the home volume",
			h.Store.CachePath("a"), "omv update a", "omv create --recreate a"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("no %q in %v", want, err)
			}
		}
		if _, ok := h.f.vms["a"]; ok || !slices.Equal(volumes(h.f), volumesBefore) {
			t.Fatal(h.f.vms, volumes(h.f))
		}
		h.f.fail = ""
		want := "sha256:second"
		if recover == "update" {
			err = h.update(true)
		} else {
			want = "sha256:first"
			err = h.run(Options{Name: "a", Recreate: true})
		}
		if err != nil || h.f.digests["a"] != want || h.f.vms["a"].CPUs != 2 {
			t.Errorf("%s: %v, %s", recover, err, h.f.digests["a"])
		}
	}
}

func TestUnfinishedVMIsNotUpToDate(t *testing.T) {
	h := updatable(t)
	h.f.fail = "exec omv-ready"
	if err := h.update(true); err == nil {
		t.Fatal("updated")
	}
	// Back on the old image, with the registry back at it too.
	h.f.fail = ""
	h.f.remote["reg/omv:1"], h.f.images["reg/omv:1"] = "sha256:first", "sha256:first"
	if err := h.update(true); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.f.vms["a"]; !ok {
		t.Error("VM not made again")
	}
}

func TestUpdateFailureMessages(t *testing.T) {
	err := errors.New("boom")
	for _, tc := range []struct {
		booted bool
		clean  error
		want   string
	}{
		{false, nil, "volumes are unchanged"},
		{true, errors.New("stuck"), "could not be removed"},
	} {
		if got := updateFailed(err, "a", "/saved", tc.booted, tc.clean).Error(); !strings.Contains(got, tc.want) {
			t.Errorf("no %q in %s", tc.want, got)
		}
	}
}

func TestRecreateLeavesVMAsFound(t *testing.T) {
	for _, stopped := range []bool{false, true} {
		h := updatable(t)
		h.f.stopped["a"], h.f.calls = stopped, nil
		h.must(t, Options{Name: "a", Recreate: true})
		if h.f.stopped["a"] != stopped {
			t.Errorf("stopped %v: now %v, calls %q", stopped, h.f.stopped["a"], h.f.calls)
		}
		stop, ready := slices.Index(h.f.calls, "stop a"), slices.Index(h.f.calls, "exec omv-ready")
		if stop < 0 || ready < 0 || (stop > ready) != stopped {
			t.Errorf("stopped %v: calls %q", stopped, h.f.calls)
		}
		for _, want := range []string{"VM a is stopped. It is booted to check that it gets ready", "stopped as before",
			"run `omv start a`, then `omv pair a`."} {
			if strings.Contains(h.out.String(), want) != stopped {
				t.Errorf("stopped %v: %q in\n%s", stopped, want, h.out)
			}
		}
	}
}

func TestRetryOfFailedRecreateKeepsState(t *testing.T) {
	for _, stopped := range []bool{true, false} {
		for _, retry := range []string{"recreate", "update"} {
			h := updatable(t)
			h.f.stopped["a"], h.f.fail = stopped, "exec omv-ready"
			err := h.run(Options{Name: "a", Recreate: true})
			if err == nil || strings.Contains(err.Error(), "It was stopped before") != stopped {
				t.Fatalf("stopped %v: %v", stopped, err)
			}
			h.f.fail = ""
			if retry == "update" {
				err = h.update(true)
			} else {
				err = h.run(Options{Name: "a", Recreate: true})
			}
			if err != nil {
				t.Fatal(err)
			}
			if h.f.stopped["a"] != stopped {
				t.Errorf("stopped %v, then %s: now %v", stopped, retry, h.f.stopped["a"])
			}
			if _, saved := h.recorded(t); saved {
				t.Error("still saved")
			}
		}
	}
}

func TestRecreateThatCannotStopAgain(t *testing.T) {
	h := updatable(t)
	h.f.stopped["a"], h.f.fail = true, "stop"
	err := h.run(Options{Name: "a", Recreate: true})
	if err == nil || !strings.Contains(err.Error(), "The recreate itself succeeded") {
		t.Fatal(err)
	}
	if out := h.out.String(); !strings.Contains(out, "ready, but is not stopped") || !strings.Contains(out, "run `omv pair a`.") {
		t.Error(out)
	}
}

// hooked is a fake that does something more when a command runs in a VM, or one is stopped.
type hooked struct {
	*fake
	exec func(Command)
	stop func()
}

func (h hooked) Exec(ctx context.Context, name string, c Command) error {
	if h.exec != nil {
		h.exec(c)
	}
	return h.fake.Exec(ctx, name, c)
}

func (h hooked) StopVM(ctx context.Context, name string) error {
	err := h.fake.StopVM(ctx, name)
	if h.stop != nil {
		h.stop()
	}
	return err
}

func TestCancelledRunStillStopsVM(t *testing.T) {
	h := updatable(t)
	h.f.stopped["a"] = true
	ctx, cancel := context.WithCancel(context.Background())
	// As Ctrl-C would, once the VM is ready.
	h.Backend = hooked{fake: h.f, exec: func(c Command) {
		if c.Args[0] == "/usr/bin/sync" {
			cancel()
		}
	}}
	if err := h.Update(ctx, "a", true); err != nil {
		t.Fatal(err)
	}
	if !h.f.stopped["a"] {
		t.Error("left running")
	}
}

// notStopped is a harness whose stopped VM was updated, but could not be stopped again.
func notStopped(t *testing.T) *harness {
	t.Helper()
	h := updatable(t)
	h.f.stopped["a"], h.f.fail = true, "stop"
	if err := h.update(true); err == nil || h.f.stopped["a"] {
		t.Fatal(err)
	}
	if stopped, saved := h.recorded(t); !stopped || saved {
		t.Fatalf("recorded %v, settings saved %v", stopped, saved)
	}
	h.f.fail = ""
	h.out.Reset()
	return h
}

func TestUpdateStopsWhatItCouldNot(t *testing.T) {
	// Only once agreed to, as the VM runs.
	h := notStopped(t)
	h.Interactive, h.In = true, strings.NewReader("n\n")
	if err := h.update(false); err == nil || h.f.stopped["a"] {
		t.Fatal(err, h.f.calls)
	}
	if !strings.Contains(h.out.String(), "ends its running agent sessions") {
		t.Error(h.out)
	}
	if err := h.update(true); err != nil {
		t.Fatal(err)
	}
	if !h.f.stopped["a"] || slices.Contains(h.f.calls, "create a") {
		t.Error(h.f.calls)
	}
	if stopped, _ := h.recorded(t); stopped {
		t.Error("still recorded")
	}
	// --recreate does it too.
	h = notStopped(t)
	h.must(t, Options{Name: "a", Recreate: true})
	if !h.f.stopped["a"] || !strings.Contains(h.out.String(), "ends its running agent sessions") {
		t.Error(h.f.calls, h.out)
	}
}

func TestStartAndStopAfterStopThatFailed(t *testing.T) {
	for _, start := range []bool{true, false} {
		h := notStopped(t)
		var err error
		if start {
			err = h.Start(context.Background(), "a")
		} else {
			err = h.Stop(context.Background(), "a", false)
		}
		if err != nil {
			t.Fatal(err)
		}
		if stopped, _ := h.recorded(t); stopped {
			t.Errorf("start %v: still recorded", start)
		}
		if err := h.update(true); err != nil || h.f.stopped["a"] == start {
			t.Errorf("start %v: %v, stopped %v", start, err, h.f.stopped["a"])
		}
	}
}

func TestRetryAfterPortTakenOnceStopped(t *testing.T) {
	h := updatable(t)
	h.Backend = hooked{fake: h.f, stop: func() { h.busy[8000] = true }}
	if err := h.update(true); err == nil || !strings.Contains(err.Error(), "is stopped but otherwise unchanged") {
		t.Fatal(err)
	}
	h.Backend, h.busy[8000] = h.f, false
	if err := h.update(true); err != nil {
		t.Fatal(err)
	}
	// It was running before the first attempt.
	if h.f.stopped["a"] {
		t.Error("left stopped", h.f.calls)
	}
}

func TestStartAndStopRecordOnlyWhatHappened(t *testing.T) {
	h, _ := failedUpdate(t, true)
	// The VM is there again, stopped, and does not start.
	h.f.vms["a"], h.f.stopped["a"], h.f.fail = VM{Name: "a"}, true, "start"
	if err := h.Start(context.Background(), "a"); err == nil {
		t.Fatal("started")
	}
	if stopped, _ := h.recorded(t); !stopped {
		t.Error("record lost by a start that failed")
	}
	h, _ = failedUpdate(t, false)
	h.f.vms["a"], h.f.fail = VM{Name: "a"}, "stop"
	if err := h.Stop(context.Background(), "a", false); err == nil {
		t.Fatal("stopped")
	}
	if stopped, _ := h.recorded(t); stopped {
		t.Error("recorded a stop that failed")
	}
}

func TestStopsIfItCannotRecordThat(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes anywhere")
	}
	h, _ := failedUpdate(t, false)
	h.f.vms["a"] = VM{Name: "a"}
	dir := filepath.Dir(h.Store.CachePath("a"))
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	err := h.Stop(context.Background(), "a", true)
	if err == nil || !strings.Contains(err.Error(), "is stopped, but omv could not record that") || !h.f.stopped["a"] {
		t.Fatal(err, h.f.calls)
	}
}
