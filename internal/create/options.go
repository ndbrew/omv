// Package create implements `omv create`.
package create

import (
	"fmt"
	"net/netip"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Options is what the user asked for.
type Options struct {
	Name       string
	CPUs       int // 0: half the host's
	MemoryMiB  int // 0: DefaultMemoryMiB
	NestedVirt bool
	// NoNestedVirt is --nested-virt=false, which turns it off for a recreated VM.
	NoNestedVirt bool
	Ports        []Port
	Mounts       []Mount
	Recreate     bool
	// PairingAddress is the HOST or HOST:PORT at which the Orca client reaches the VM.
	PairingAddress string
	// With Recreate, every option left unset keeps the VM's setting. Ports and Mounts add to the VM's, and
	// Secrets replaces them.
	Secrets   []string
	NoSecrets bool
}

// DefaultMemoryMiB is the VM's memory without --memory.
const DefaultMemoryMiB = 4096

// Port is one published port.
type Port struct {
	Bind  string `json:"bind"`
	Host  int    `json:"host"`
	Guest int    `json:"guest"`
	UDP   bool   `json:"udp,omitempty"`
}

// Mount is a host directory or a named volume mounted into the VM.
type Mount struct {
	Source string // absolute host path, or volume name
	Target string
	IsDir  bool // Source is a host directory
	// Mount options, as msb names them.
	ReadOnly, NoExec, NoSuid, NoDev bool
}

// Where the VM's own volumes are mounted.
const (
	homeDir   = "/home/orca"
	imagesDir = "/var/lib/omv-images"
	// msb derives a disk ID from the mount path, and rejects one with a dot near its start.
	msbDir = "/msb"
)

type ownVolume struct {
	suffix, target string
	sizeMiB        int
	nestedOnly     bool
}

var ownVolumes = []ownVolume{
	{suffix: "-home-orca", target: homeDir, sizeMiB: 1024},
	{suffix: "-omv-images", target: imagesDir, sizeMiB: 10 * 1024},
	{suffix: "-msb", target: msbDir, sizeMiB: 10 * 1024, nestedOnly: true},
}

var nameRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,62}$`)

// ValidateName checks a VM name, which also names files and volumes.
func ValidateName(name string) error {
	if !nameRE.MatchString(name) {
		return fmt.Errorf("invalid VM name %q: use up to 63 letters, digits, '.', '_' or '-', starting with a letter or digit", name)
	}
	return nil
}

var memoryRE = regexp.MustCompile(`^([0-9]+)([mMgG])$`)

// ParseMemory reads a size such as 512M or 4G, in MiB.
func ParseMemory(s string) (int, error) {
	m := memoryRE.FindStringSubmatch(s)
	if m == nil {
		return 0, fmt.Errorf("invalid memory size %q: use a number with M or G, such as 4G", s)
	}
	n, err := strconv.Atoi(m[1])
	if err != nil || n < 1 || n > 1<<22 {
		return 0, fmt.Errorf("invalid memory size %q", s)
	}
	if strings.EqualFold(m[2], "g") {
		n *= 1024
	}
	return n, nil
}

func parsePortNumber(s string) (int, error) {
	n, err := strconv.ParseUint(s, 10, 16)
	if err != nil || n == 0 {
		return 0, fmt.Errorf("invalid port %q", s)
	}
	return int(n), nil
}

// ParsePort reads [BIND:]HOST:GUEST[/tcp|/udp]. Like msb, it binds to 127.0.0.1 by default.
func ParsePort(s string) (Port, error) {
	p := Port{Bind: "127.0.0.1"}
	bad := func() (Port, error) {
		return Port{}, fmt.Errorf("invalid port %q: use [BIND:]HOST:GUEST[/udp]", s)
	}
	spec, proto, hasProto := strings.Cut(s, "/")
	if hasProto {
		switch proto {
		case "udp":
			p.UDP = true
		case "tcp":
		default:
			return bad()
		}
	}
	i := strings.LastIndex(spec, ":")
	if i < 0 {
		return bad()
	}
	rest, guest := spec[:i], spec[i+1:]
	host := rest
	if j := strings.LastIndex(rest, ":"); j >= 0 {
		bind := strings.TrimSuffix(strings.TrimPrefix(rest[:j], "["), "]")
		if _, err := netip.ParseAddr(bind); err != nil {
			return bad()
		}
		p.Bind, host = bind, rest[j+1:]
	}
	var err error
	if p.Host, err = parsePortNumber(host); err != nil {
		return bad()
	}
	if p.Guest, err = parsePortNumber(guest); err != nil {
		return bad()
	}
	return p, nil
}

// ParseVolume reads SOURCE:DEST[:OPTIONS]. A source starting with '/' or '.' is a host directory,
// anything else a named volume.
func ParseVolume(s string) (Mount, error) {
	parts := strings.Split(s, ":")
	if len(parts) < 2 || len(parts) > 3 || parts[0] == "" {
		return Mount{}, fmt.Errorf("invalid volume %q: use SOURCE:DEST[:ro]", s)
	}
	m := Mount{Source: parts[0], Target: parts[1]}
	if !path.IsAbs(m.Target) {
		return Mount{}, fmt.Errorf("invalid volume %q: %q is not an absolute path", s, m.Target)
	}
	m.Target = path.Clean(m.Target)
	if strings.HasPrefix(m.Source, "/") || strings.HasPrefix(m.Source, ".") {
		abs, err := filepath.Abs(m.Source)
		if err != nil {
			return Mount{}, err
		}
		info, err := os.Stat(abs)
		if err != nil {
			return Mount{}, fmt.Errorf("volume %q: %w", s, err)
		}
		if !info.IsDir() {
			return Mount{}, fmt.Errorf("volume %q: %s is not a directory", s, abs)
		}
		m.Source, m.IsDir = abs, true
	} else if !nameRE.MatchString(m.Source) {
		return Mount{}, fmt.Errorf("invalid volume %q: %q is not a volume name", s, m.Source)
	}
	if len(parts) == 3 {
		for _, o := range strings.Split(parts[2], ",") {
			switch o {
			case "ro":
				m.ReadOnly = true
			case "rw":
			case "noexec":
				m.NoExec = true
			case "nosuid":
				m.NoSuid = true
			case "nodev":
				m.NoDev = true
			default:
				return Mount{}, fmt.Errorf("invalid volume %q: unsupported option %q", s, o)
			}
		}
	}
	return m, nil
}

// volumeVM returns the VM that omv gives a volume of this name to as its own. No suffix of ownVolumes ends
// another, so there is at most one.
func volumeVM(volume string) (string, bool) {
	for _, v := range ownVolumes {
		if vm, ok := strings.CutSuffix(volume, v.suffix); ok && nameRE.MatchString(vm) {
			return vm, true
		}
	}
	return "", false
}

// checkMounts rejects mounts that would hide or take over the volumes of the VM called name or of another. A
// volume named like a VM's own is that VM's, whether or not there is such a VM or volume: omv rm --volumes of it
// would delete what another VM wrote there, if the volume is labelled.
func checkMounts(mounts []Mount, name string) error {
	seen := map[string]bool{}
	for _, m := range mounts {
		if seen[m.Target] {
			return fmt.Errorf("two volumes are mounted at %s", m.Target)
		}
		seen[m.Target] = true
		// All of them, msbDir included, so that --nested-virt can be added later.
		for _, v := range ownVolumes {
			// Below the VM's volume is fine; on it or above it would replace it.
			if m.Target == v.target || strings.HasPrefix(v.target+"/", strings.TrimSuffix(m.Target, "/")+"/") {
				return fmt.Errorf("cannot mount at %s: it would replace the VM's volume at %s", m.Target, v.target)
			}
		}
		if m.IsDir {
			continue
		}
		switch vm, ok := volumeVM(m.Source); {
		case !ok:
		case vm == name:
			return fmt.Errorf("cannot mount volume %s with -v: omv mounts it itself, as VM %s's own", m.Source, vm)
		default:
			return fmt.Errorf("cannot mount volume %s: omv names a VM's own volumes that way, so only a VM named %s "+
				"gets it\nNothing was changed. Use a volume with another name", m.Source, vm)
		}
	}
	return nil
}
