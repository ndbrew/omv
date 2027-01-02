package create

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// portHolder says what listens where p would, as far as Linux's /proc shows it, or "" if it does not. vm and
// msbHome are the VM that wants the port, to say why an msb VM holding it is not taken to be that one.
func portHolder(proc string, p Port, vm, msbHome string) string {
	inode, uid := listener(proc, p)
	if inode == "" {
		return ""
	}
	pid := socketOwner(proc, inode)
	if pid == "" {
		return fmt.Sprintf("a process of user ID %s that omv cannot look into (sudo ss -lnp 'sport = :%d' shows it)", uid, p.Host)
	}
	args := nulFields(filepath.Join(proc, pid, "cmdline"))
	name := ""
	if len(args) > 1 && filepath.Base(args[0]) == "msb" && args[1] == "machine" {
		if i := slices.Index(args, "--name"); i >= 0 && i+1 < len(args) {
			name = args[i+1]
		}
	}
	if name == "" {
		comm, _ := os.ReadFile(filepath.Join(proc, pid, "comm"))
		return fmt.Sprintf("%s (pid %s)", strings.TrimSpace(string(comm)), pid)
	}
	env := map[string]string{}
	for _, kv := range nulFields(filepath.Join(proc, pid, "environ")) {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	home := env["MSB_HOME"]
	if home == "" {
		home = filepath.Join(env["HOME"], ".microsandbox")
	}
	ours := filepath.Clean(home) == filepath.Clean(msbHome)
	switch {
	case ours && name == vm:
		return fmt.Sprintf("the msb process of VM %s itself (pid %s), still running although the VM is not; kill it", name, pid)
	case ours:
		return fmt.Sprintf("VM %s (pid %s)", name, pid)
	case name == vm:
		return fmt.Sprintf("a VM that is also called %s (pid %s), but is not this one: its msb directory is %s, and omv's is %s",
			name, pid, home, msbHome)
	}
	return fmt.Sprintf("VM %s of another msb, in %s (pid %s)", name, home, pid)
}

// listener finds the socket that stands in the way of p.
func listener(proc string, p Port) (inode, uid string) {
	want, err := netip.ParseAddr(p.Bind)
	if err != nil {
		return "", ""
	}
	tables := []string{"tcp", "tcp6"}
	if p.UDP {
		tables = []string{"udp", "udp6"}
	}
	for _, table := range tables {
		data, err := os.ReadFile(filepath.Join(proc, "net", table))
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(data), "\n") {
			// sl local_address rem_address st tx:rx tr:when retrnsmt uid timeout inode
			f := strings.Fields(line)
			const listening = "0A"
			if len(f) < 10 || (!p.UDP && f[3] != listening) {
				continue
			}
			addr, port, ok := procAddr(f[1])
			if ok && port == p.Host && (addr == want.Unmap() || addr.IsUnspecified() || want.IsUnspecified()) {
				return f[9], f[7]
			}
		}
	}
	return "", ""
}

// procAddr reads an address of /proc/net, whose IP is in 32-bit words of the machine's byte order.
func procAddr(s string) (netip.Addr, int, bool) {
	ip, port, ok := strings.Cut(s, ":")
	b, err := hex.DecodeString(ip)
	n, err2 := strconv.ParseUint(port, 16, 16)
	if !ok || err != nil || err2 != nil || len(b)%4 != 0 {
		return netip.Addr{}, 0, false
	}
	for i := 0; i < len(b); i += 4 {
		binary.NativeEndian.PutUint32(b[i:], binary.BigEndian.Uint32(b[i:]))
	}
	addr, ok := netip.AddrFromSlice(b)
	return addr.Unmap(), int(n), ok
}

// socketOwner returns the ID of the process that has the socket open, if it can be seen.
func socketOwner(proc, inode string) string {
	fds, _ := filepath.Glob(filepath.Join(proc, "[0-9]*", "fd", "*"))
	for _, fd := range fds {
		if link, err := os.Readlink(fd); err == nil && link == "socket:["+inode+"]" {
			return filepath.Base(filepath.Dir(filepath.Dir(fd)))
		}
	}
	return ""
}

func nulFields(path string) []string {
	data, _ := os.ReadFile(path)
	return strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00")
}
