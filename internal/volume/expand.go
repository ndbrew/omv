// Package volume implements `omv volume expand`.
package volume

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	"github.com/ndbrew/omv/internal/create"
)

// Info is what msb knows about a volume. Its capacity is left out: expand does not update it.
type Info struct {
	Disk           bool   // else a directory
	Format, Fstype string // of a disk
	Image          string // a disk's file
}

// ErrNotFound is returned by Backend.Volume for a volume msb does not have.
var ErrNotFound = errors.New("no such volume")

// Backend is what expand needs from msb.
type Backend interface {
	create.VMs
	Volume(ctx context.Context, name string) (Info, error)
	Running(ctx context.Context, vm string) (bool, error)
}

const (
	mib = int64(1) << 20
	// The largest file ext4 itself can hold, and far beyond any volume omv makes.
	maxSize = int64(16) << 40
)

var sizeRE = regexp.MustCompile(`^([0-9]+)([mMgG])$`)

// ParseSize reads a volume size such as 512M or 20G, in bytes.
func ParseSize(s string) (int64, error) {
	m := sizeRE.FindStringSubmatch(s)
	if m == nil {
		return 0, fmt.Errorf("invalid size %q: give the new total size as a number with M or G, such as 20G", s)
	}
	unit := mib
	if strings.EqualFold(m[2], "g") {
		unit <<= 10
	}
	n, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil || n < 1 || n > maxSize/unit {
		return 0, fmt.Errorf("invalid size %q", s)
	}
	return n * unit, nil
}

func formatSize(n int64) string {
	switch {
	case n%(mib<<10) == 0:
		return fmt.Sprintf("%dG", n/(mib<<10))
	case n%mib == 0:
		return fmt.Sprintf("%dM", n/mib)
	}
	return fmt.Sprintf("%d bytes", n)
}

// Expander grows disk volumes with the host's e2fsprogs.
type Expander struct {
	Backend Backend
	Store   create.Store
	Out     io.Writer

	// Replaced in tests.
	lookPath func(string) (string, error)
}

// Expand grows the disk volume called name to size bytes, keeping its data. It changes nothing if it
// refuses.
func (e *Expander) Expand(ctx context.Context, name string, size int64) error {
	// So that no omv command removes the volume, or makes a VM with it, meanwhile.
	unlock, err := e.Store.Lock()
	if err != nil {
		return err
	}
	defer unlock()

	v, err := e.Backend.Volume(ctx, name)
	if errors.Is(err, ErrNotFound) {
		return fmt.Errorf("omv has no volume %s", name)
	}
	if err != nil {
		return err
	}
	if !v.Disk {
		return fmt.Errorf("volume %s is a directory volume; only disk volumes can be expanded", name)
	}
	if !strings.EqualFold(v.Format, "raw") || !strings.EqualFold(v.Fstype, "ext4") {
		return fmt.Errorf("volume %s is a %s disk with %s; only raw ext4 disks can be expanded", name, v.Format, v.Fstype)
	}

	f, err := os.OpenFile(v.Image, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	// msb locks a disk for as long as a VM has it. Holding the lock also keeps VMs from starting with it.
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); errors.Is(err, syscall.EWOULDBLOCK) {
		return e.inUse(ctx, name)
	} else if err != nil {
		return fmt.Errorf("lock %s: %w", v.Image, err)
	}

	info, err := f.Stat()
	if err != nil {
		return err
	}
	// The filesystem is smaller than the file if an earlier expand stopped halfway.
	current, err := ext4Size(f)
	if err != nil {
		return fmt.Errorf("%s: %w", v.Image, err)
	}
	if size <= current {
		return fmt.Errorf("volume %s is already %s; it can only be made larger", name, formatSize(current))
	}
	if size < info.Size() {
		return fmt.Errorf("the disk of volume %s is already %s, from an expand that did not finish; expand it to "+
			"at least that", name, formatSize(info.Size()))
	}
	e2fsck, resize2fs, err := e.tools()
	if err != nil {
		return err
	}
	// The last chance to stop: what follows must not be cut short.
	if err := ctx.Err(); err != nil {
		return err
	}

	e.say("Checking the filesystem of %s", name)
	// -p repairs only what is safe to. Status 1 says that it did, such as by replaying the journal, which a
	// stopped VM leaves behind.
	err = e.run(f, e2fsck, "-f", "-p", v.Image)
	var exit *exec.ExitError
	if err != nil && !(errors.As(err, &exit) && exit.ExitCode() == 1) {
		return fmt.Errorf("e2fsck: %w\nVolume %s was not expanded. Repair it with `%s -f %s`, with no VM using it, "+
			"and try again", err, name, shellQuote(e2fsck), shellQuote(v.Image))
	}
	e.say("Growing %s from %s to %s", name, formatSize(current), formatSize(size))
	if err := f.Truncate(size); err != nil {
		return fmt.Errorf("grow %s: %w", v.Image, err)
	}
	if err := e.run(f, resize2fs, v.Image); err != nil {
		return fmt.Errorf("resize2fs: %w\nThe disk of volume %s is larger, but its filesystem may not be. Fix the "+
			"problem and run the same command again", err, name)
	}
	if err := f.Sync(); err != nil {
		return err
	}
	e.say("Volume %s is now %s. A VM sees the new size when it starts.", name, formatSize(size))
	return nil
}

var plainWord = regexp.MustCompile(`^[a-zA-Z0-9_./-]+$`)

// shellQuote writes s so that a shell reads it as one word, for commands the user is told to run.
func shellQuote(s string) string {
	if plainWord.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// tools finds e2fsck and resize2fs, also in the sbin directories that a user's PATH may leave out.
func (e *Expander) tools() (e2fsck, resize2fs string, err error) {
	look := e.lookPath
	if look == nil {
		look = lookTool
	}
	if e2fsck, err = look("e2fsck"); err == nil {
		resize2fs, err = look("resize2fs")
	}
	if err != nil {
		err = fmt.Errorf("%w\nomv volume expand needs e2fsck and resize2fs; install e2fsprogs on this machine", err)
	}
	return e2fsck, resize2fs, err
}

func lookTool(name string) (string, error) {
	path, err := exec.LookPath(name)
	if !errors.Is(err, exec.ErrNotFound) {
		return path, err
	}
	for _, dir := range []string{"/usr/sbin", "/sbin"} {
		if path, err := exec.LookPath(filepath.Join(dir, name)); err == nil {
			return path, nil
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
	}
	return "", err
}

// run runs a tool on the locked disk.
func (e *Expander) run(disk *os.File, tool string, args ...string) error {
	cmd := exec.Command(tool, args...)
	cmd.Stdout, cmd.Stderr = e.Out, e.Out
	// Ctrl-C must not cut a write to the filesystem short. Should omv be killed all the same, the tool keeps
	// the disk locked until it is done.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.ExtraFiles = []*os.File{disk}
	return cmd.Run()
}

// inUse is the error for a locked disk, naming the running VMs that mount it if they can be found.
func (e *Expander) inUse(ctx context.Context, volume string) error {
	var using, stop, start []string
	// Errors only cost the names.
	names, _ := e.Backend.Names(ctx)
	for _, vm := range names {
		data, err := e.Backend.Config(ctx, vm)
		if err != nil {
			continue
		}
		var config struct {
			Mounts []struct{ Type, Name string }
		}
		if json.Unmarshal(data, &config) != nil {
			continue
		}
		for _, m := range config.Mounts {
			if running, err := e.Backend.Running(ctx, vm); m.Type == "Named" && m.Name == volume && err == nil && running {
				using = append(using, vm)
				stop = append(stop, "  omv stop "+vm)
				start = append(start, "  omv start "+vm)
				break
			}
		}
	}
	if len(using) == 0 {
		return fmt.Errorf("volume %s is in use by another process; nothing was changed", volume)
	}
	return fmt.Errorf("volume %s is in use by running VM %s; nothing was changed. Stop it first:\n\n%s\n\n"+
		"Then run this again. Afterwards, start it with:\n\n%s", volume, strings.Join(using, ", "), strings.Join(stop, "\n"),
		strings.Join(start, "\n"))
}

func (e *Expander) say(format string, args ...any) {
	fmt.Fprintf(e.Out, format+"\n", args...)
}
