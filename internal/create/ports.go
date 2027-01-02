package create

import (
	"cmp"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// defaultAddress is the pairing address of a VM that was given none.
const defaultAddress = "127.0.0.1"

// addedPortEnv is set in the VM to the port omv added to OMV_PAIRING_ADDRESS. A later --recreate drops that
// port, which follows the host port, and keeps any other, which the user gave.
const addedPortEnv = "OMV_PAIRING_PORT_ADDED"

var hostnameRE = regexp.MustCompile(`^([A-Za-z0-9_]([A-Za-z0-9_-]{0,61}[A-Za-z0-9_])?\.)*[A-Za-z0-9_]([A-Za-z0-9_-]{0,61}[A-Za-z0-9_])?\.?$`)

// A last label of digits only is a mistyped IP address.
var numericEndRE = regexp.MustCompile(`(^|\.)[0-9]+\.?$`)

// ParsePairingAddress reads where the Orca client dials: HOST or HOST:PORT, where HOST is a hostname or an IP
// address. A port is that of something in front of this machine, such as a proxy, and changes nothing else.
func ParsePairingAddress(s string) (string, error) {
	bad := func() (string, error) {
		return "", fmt.Errorf("%q is not a pairing address: use HOST or HOST:PORT, where HOST is a hostname or an IP address, "+
			"such as vm.example.com or [2001:db8::1]:443", s)
	}
	host, port, err := net.SplitHostPort(s)
	if err != nil {
		// No port. An IPv6 address may still be in brackets.
		host = s
		if inner, ok := strings.CutPrefix(s, "["); ok {
			if inner, ok = strings.CutSuffix(inner, "]"); ok && strings.Contains(inner, ":") {
				host = inner
			}
		}
	} else {
		n, err := parsePortNumber(port)
		if err != nil {
			return bad()
		}
		port = strconv.Itoa(n)
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Zone() != "" {
			return bad()
		}
		if ip.IsUnspecified() {
			return "", fmt.Errorf("%q is not an address a client can connect to", s)
		}
		host = ip.String()
	} else if len(host) > 253 || !hostnameRE.MatchString(host) || numericEndRE.MatchString(host) {
		return bad()
	}
	if port == "" {
		return host, nil
	}
	return net.JoinHostPort(host, port), nil
}

// setAddress sets what vm tells the Orca client to dial: the address given, else the one vm had. Without a
// port of its own, it gets port, that of orca serve on this machine.
func setAddress(vm *VM, given string, port int) error {
	address := given
	if address == "" {
		address = vm.Env["OMV_PAIRING_ADDRESS"]
		if host, had, err := net.SplitHostPort(address); err == nil && had == vm.Env[addedPortEnv] {
			address = host
		}
		var err error
		if address, err = ParsePairingAddress(cmp.Or(address, defaultAddress)); err != nil {
			return fmt.Errorf("the pairing address of VM %s: %w\nSet the one to use instead with "+
				"omv create --recreate %s --pair-address HOST[:PORT]", vm.Name, err, vm.Name)
		}
	}
	delete(vm.Env, addedPortEnv)
	if _, _, err := net.SplitHostPort(address); err != nil {
		address = net.JoinHostPort(address, strconv.Itoa(port))
		vm.Env[addedPortEnv] = strconv.Itoa(port)
	}
	vm.Env["OMV_PAIRING_ADDRESS"] = address
	return nil
}

// publishes reports whether ports has p's host port.
func publishes(ports []Port, p Port) bool {
	return slices.ContainsFunc(ports, func(q Port) bool { return q.Host == p.Host && q.UDP == p.UDP })
}

// listen fails if nothing could listen where p would.
func listen(p Port) error {
	addr := net.JoinHostPort(p.Bind, strconv.Itoa(p.Host))
	if p.UDP {
		c, err := net.ListenPacket("udp", addr)
		if err != nil {
			return err
		}
		return c.Close()
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	return l.Close()
}
