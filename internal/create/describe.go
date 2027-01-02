package create

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// describe writes every setting a VM is given, also those that are unset, so that a missing one shows. Only the
// pairing address is left out, which of omv's commands only pair prints.
func (c *Creator) describe(vm VM) {
	line := func(name, value string) { c.say("  %-22s %s", name+":", cmp.Or(value, "none")) }
	list := func(name string, values []string) {
		if len(values) == 0 {
			line(name, "")
			return
		}
		c.say("  %s:", name)
		for _, v := range values {
			c.say("    %s", v)
		}
	}
	pairs := func(m map[string]string) (all []string) {
		for _, k := range slices.Sorted(maps.Keys(m)) {
			if k != "OMV_PAIRING_ADDRESS" {
				all = append(all, shown(k)+"="+shown(m[k]))
			}
		}
		return all
	}
	limit := func(value, max int, unit string) string {
		if max > value {
			return fmt.Sprintf("%d%s (at most %d%s)", value, unit, max, unit)
		}
		return fmt.Sprintf("%d%s", value, unit)
	}
	fromImage := func(value string) string { return cmp.Or(shown(value), "the image's") }

	c.say("\nConfiguration of VM %s:", vm.Name)
	image := vm.Image
	if vm.ImageDigest != "" && !strings.Contains(image, "@") {
		image += " (" + vm.ImageDigest + ")"
	}
	line("image", image)
	line("CPUs", limit(vm.CPUs, vm.MaxCPUs, ""))
	line("memory", limit(vm.MemoryMiB, vm.MaxMemoryMiB, " MiB"))
	rootDisk := "msb's default"
	if vm.RootDiskMiB > 0 {
		rootDisk = fmt.Sprintf("%d MiB", vm.RootDiskMiB)
	}
	line("root disk", rootDisk)
	nested := "off"
	if vm.NestedVirt {
		nested = "on"
	}
	line("nested virtualization", nested)

	var ports []string
	for _, p := range vm.Ports {
		protocol := "tcp"
		if p.UDP {
			protocol = "udp"
		}
		ports = append(ports, fmt.Sprintf("%s:%d -> %d/%s", p.Bind, p.Host, p.Guest, protocol))
	}
	list("ports", ports)
	var mounts []string
	for _, m := range vm.Mounts {
		kind := "volume"
		if m.IsDir {
			kind = "directory"
		}
		s := fmt.Sprintf("%s -> %s (%s", shown(m.Source), shown(m.Target), kind)
		for _, o := range []struct {
			set  bool
			name string
		}{{m.ReadOnly, "ro"}, {m.NoExec, "noexec"}, {m.NoSuid, "nosuid"}, {m.NoDev, "nodev"}} {
			if o.set {
				s += ", " + o.name
			}
		}
		mounts = append(mounts, s+")")
	}
	list("mounts", mounts)

	var secretList []string
	for _, s := range vm.Secrets {
		from := "secret " + s.Store
		if s.HostEnv != "" {
			from = "this machine's " + s.HostEnv
		}
		text := fmt.Sprintf("%s from %s, sent to %s", s.Env, from, strings.Join(s.Hosts, ", "))
		var in []string
		switch {
		case s.NoHeaders:
		case len(s.HeaderFields) > 0:
			in = append(in, "headers "+strings.Join(s.HeaderFields, ", "))
		default:
			in = append(in, "any header")
		}
		if s.Query {
			in = append(in, "the query")
		}
		if s.Body {
			in = append(in, "the body")
		}
		text += " in " + cmp.Or(strings.Join(in, " and "), "nothing")
		if len(s.Passthrough) > 0 {
			text += "; placeholder passed to " + strings.Join(s.Passthrough, ", ")
		}
		if s.Placeholder != "" {
			text += "; placeholder " + shown(s.Placeholder)
		}
		secretList = append(secretList, text)
	}
	list("secrets", secretList)
	if len(vm.Secrets) > 0 {
		line("placeholders passed to", strings.Join(vm.Passthrough, ", "))
	}

	list("environment", pairs(vm.Env))
	list("labels", pairs(vm.Labels))
	line("init", shown(strings.Join(append([]string{vm.Init}, vm.InitArgs...), " ")))
	list("init environment", pairs(vm.InitEnv))
	line("working directory", fromImage(vm.Workdir))
	line("shell", fromImage(vm.Shell))
	line("user", fromImage(vm.User))
	line("hostname", cmp.Or(shown(vm.Hostname), "msb's default"))
	idle, longest := "", ""
	if vm.IdleTimeout > 0 {
		idle = vm.IdleTimeout.String()
	}
	if vm.MaxDuration > 0 {
		longest = vm.MaxDuration.String()
	}
	line("idle timeout", idle)
	line("maximum duration", longest)
}

// shown quotes a value that would break up the output or control the terminal.
func shown(s string) string {
	if strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return strconv.Quote(s)
	}
	return s
}
