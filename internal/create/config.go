package create

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"
)

// defaults are the settings that omv cannot set, as msb reports them for a VM that omv made. A VM may leave
// any of them out, but one that has another value cannot be replaced without losing it.
const defaults = `{
  "deployment_profile": "single_tenant",
  "external_mount_policy": "strict",
  "lifecycle": {"ephemeral": false},
  "resources": {},
  "runtime": {"disable_metrics_sample": false, "metrics_sample_interval_ms": 1000},
  "security_profile": "default",
  "network": {
    "dns": {"nameservers": [], "query_timeout_ms": 5000, "rebind_protection": true},
    "enabled": true,
    "http": {"deny_response": true, "deny_response_format": "json"},
    "nat64_prefixes": ["64:ff9b::/96"],
    "policy": {"default_egress": "deny", "default_ingress": "allow", "rules": [
      {"action": "allow", "destination": {"group": "host"}, "direction": "egress",
       "ports": [{"start": 53, "end": 53}], "protocols": ["udp", "tcp"]},
      {"action": "allow", "destination": {"group": "public"}, "direction": "egress", "ports": [], "protocols": []}
    ]},
    "strict": true,
    "tls": {"block_quic_on_intercept": true, "bypass": [], "cache": {"capacity": 1000, "validity_hours": 24},
      "intercepted_ports": [443], "scoped_upstream_ca_cert": [], "scoped_verify_upstream": [],
      "upstream_ca_cert": [], "verify_upstream": true},
    "trust_host_cas": false
  }
}`

type hostPattern struct {
	Exact    string `json:"exact"`
	Wildcard string `json:"wildcard"`
}

// config is the part of `msb inspect`'s "config" that omv reads.
type config struct {
	Env   []struct{ Key, Value string }
	Image struct {
		Oci *struct {
			Reference string
			RootDisk  struct {
				Kind    string
				SizeMiB int `json:"size_mib"`
			} `json:"root_disk"`
		}
	}
	ManifestDigest string `json:"manifest_digest"`
	Init           *struct {
		Cmd  string
		Args []string
		Env  [][2]string
	}
	Labels    map[string]string
	Lifecycle struct {
		IdleTimeoutSecs *int `json:"idle_timeout_secs"`
		MaxDurationSecs *int `json:"max_duration_secs"`
	}
	Mounts []struct {
		Type, Guest, Name, Host string
		Options                 struct{ Readonly, Noexec, Nosuid, Nodev bool }
		HostPermissions         string `json:"host_permissions"`
		StatVirtualization      string `json:"stat_virtualization"`
		FollowRootSymlinks      bool   `json:"follow_root_symlinks"`
		QuotaMiB                *int   `json:"quota_mib"`
		Owner                   any
	}
	Resources struct {
		CPUs         int
		MaxCPUs      int  `json:"max_cpus"`
		MemoryMiB    int  `json:"memory_mib"`
		MaxMemoryMiB int  `json:"max_memory_mib"`
		NestedVirt   bool `json:"nested_virt"`
	}
	Runtime struct {
		Workdir, Shell, User, Hostname string
	}
	CommandProvenance struct {
		Configured, Defaults []string
	} `json:"command_provenance"`
	Network struct {
		Ports []struct {
			GuestPort int    `json:"guest_port"`
			HostPort  int    `json:"host_port"`
			HostBind  string `json:"host_bind"`
			Protocol  string
		}
		Secrets *struct {
			Passthrough     []hostPattern `json:"passthrough_hosts"`
			ViolationAction string        `json:"violation_action"`
			Secrets         []struct {
				Env         string        `json:"env_var"`
				Allowed     []hostPattern `json:"allowed_hosts"`
				Passthrough []hostPattern `json:"passthrough_hosts"`
				Placeholder string
				TLSIdentity bool `json:"require_tls_identity"`
				Source      *struct {
					Kind, Reference, Var string
				}
				Substitution struct {
					Headers, Query, Body bool
					HeaderFields         []string `json:"header_fields"`
				}
			}
		}
	}
}

// ParseConfig reads the "config" of `msb inspect` into the VM that would recreate it. It fails, naming them,
// if there are settings that omv cannot give a new VM.
func ParseConfig(name string, raw []byte) (VM, error) {
	vm := VM{Name: name, Env: map[string]string{}}
	var c config
	if err := json.Unmarshal(raw, &c); err != nil {
		return vm, fmt.Errorf("read the settings of VM %s: %w", name, err)
	}
	var lost []string
	if c.Image.Oci == nil || c.ManifestDigest == "" {
		lost = append(lost, "image (not an OCI image)")
	} else {
		vm.Image, vm.ImageDigest = c.Image.Oci.Reference, c.ManifestDigest
		if disk := c.Image.Oci.RootDisk; disk.Kind == "managed" {
			vm.RootDiskMiB = disk.SizeMiB
		} else {
			lost = append(lost, "root disk of kind "+disk.Kind)
		}
	}
	r := c.Resources
	vm.CPUs, vm.MaxCPUs, vm.MemoryMiB, vm.MaxMemoryMiB, vm.NestedVirt = r.CPUs, r.MaxCPUs, r.MemoryMiB, r.MaxMemoryMiB, r.NestedVirt
	for _, e := range c.Env {
		vm.Env[e.Key] = e.Value
	}
	if c.Init != nil {
		vm.Init, vm.InitArgs = c.Init.Cmd, c.Init.Args
		for _, e := range c.Init.Env {
			if vm.InitEnv == nil {
				vm.InitEnv = map[string]string{}
			}
			vm.InitEnv[e[0]] = e[1]
		}
	}
	vm.Labels = c.Labels
	vm.Workdir, vm.Shell, vm.User, vm.Hostname = c.Runtime.Workdir, c.Runtime.Shell, c.Runtime.User, c.Runtime.Hostname
	if s := c.Lifecycle.IdleTimeoutSecs; s != nil {
		vm.IdleTimeout = time.Duration(*s) * time.Second
	}
	if s := c.Lifecycle.MaxDurationSecs; s != nil {
		vm.MaxDuration = time.Duration(*s) * time.Second
	}
	// The image's command is not a setting of the VM, unless another was given.
	if !slices.Equal(c.CommandProvenance.Configured, c.CommandProvenance.Defaults) {
		lost = append(lost, "command")
	}
	for _, m := range c.Mounts {
		mount := Mount{Target: m.Guest, ReadOnly: m.Options.Readonly, NoExec: m.Options.Noexec,
			NoSuid: m.Options.Nosuid, NoDev: m.Options.Nodev}
		switch m.Type {
		case "Named":
			mount.Source = m.Name
		case "Bind":
			mount.Source, mount.IsDir = m.Host, true
		default:
			lost = append(lost, fmt.Sprintf("%s mount at %s", m.Type, m.Guest))
			continue
		}
		if m.HostPermissions != "private" || m.StatVirtualization != "strict" || m.FollowRootSymlinks ||
			m.QuotaMiB != nil || m.Owner != nil {
			lost = append(lost, "mount options at "+m.Guest)
		}
		vm.Mounts = append(vm.Mounts, mount)
	}
	for _, p := range c.Network.Ports {
		vm.Ports = append(vm.Ports, Port{Bind: p.HostBind, Host: p.HostPort, Guest: p.GuestPort, UDP: p.Protocol == "udp"})
	}
	hosts := func(patterns []hostPattern) (all []string) {
		for _, p := range patterns {
			switch {
			case p.Exact != "":
				all = append(all, p.Exact)
			case p.Wildcard != "":
				all = append(all, p.Wildcard)
			default:
				lost = append(lost, "secret host pattern")
			}
		}
		return all
	}
	if s := c.Network.Secrets; s != nil {
		vm.Passthrough = hosts(s.Passthrough)
		if s.ViolationAction != "" && s.ViolationAction != "block-and-log" {
			lost = append(lost, "secret violation action "+s.ViolationAction)
		}
		for _, e := range s.Secrets {
			secret := VMSecret{Env: e.Env, Hosts: hosts(e.Allowed), Passthrough: hosts(e.Passthrough),
				HeaderFields: e.Substitution.HeaderFields, NoHeaders: !e.Substitution.Headers,
				Query: e.Substitution.Query, Body: e.Substitution.Body}
			if e.Placeholder != "$MSB_"+e.Env {
				secret.Placeholder = e.Placeholder
			}
			switch {
			case e.Source != nil && e.Source.Kind == "store":
				secret.Store = e.Source.Reference
			case e.Source != nil && e.Source.Kind == "env":
				secret.HostEnv = e.Source.Var
			default:
				lost = append(lost, "secret "+e.Env+" (its value is stored in the VM)")
			}
			if !e.TLSIdentity {
				lost = append(lost, "secret "+e.Env+" without TLS identity")
			}
			vm.Secrets = append(vm.Secrets, secret)
		}
	}
	others, err := otherSettings(raw, len(vm.Secrets) > 0)
	if err != nil {
		return vm, err
	}
	if lost = append(lost, others...); len(lost) > 0 {
		return vm, fmt.Errorf("VM %s has settings that omv cannot give a new VM: %s", name, strings.Join(lost, ", "))
	}
	return vm, nil
}

// otherSettings names the settings that ParseConfig does not read and that differ from the defaults. Anything
// it does not know, such as a setting of a newer msb, is one of them.
func otherSettings(raw []byte, hasSecrets bool) ([]string, error) {
	var got, want map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(defaults), &want); err != nil {
		return nil, err
	}
	drop := func(m map[string]any, keys ...string) {
		for _, k := range keys {
			delete(m, k)
		}
	}
	object := func(m map[string]any, key string) map[string]any {
		o, _ := m[key].(map[string]any)
		return o
	}
	// Read by ParseConfig, or msb's notes about the other settings.
	drop(got, "command_provenance", "env", "environment_provenance", "field_presence", "http_defaults_implicit",
		"image", "init", "init_provenance", "labels", "manifest_digest", "mounts", "name", "pull_policy")
	drop(object(got, "resources"), "cpus", "max_cpus", "memory_mib", "max_memory_mib", "nested_virt")
	drop(object(got, "lifecycle"), "idle_timeout_secs", "max_duration_secs")
	drop(object(got, "runtime"), "cmd", "entrypoint", "shell", "user", "workdir", "hostname")
	network := object(got, "network")
	drop(network, "ports", "secrets")
	// Secrets turn TLS interception on, with a CA of the VM's own.
	tls := object(network, "tls")
	drop(tls, "intercept_ca")
	if tls != nil && tls["enabled"] == hasSecrets {
		delete(tls, "enabled")
	}
	var names []string
	var compare func(path string, got, want any)
	compare = func(path string, got, want any) {
		g, isObject := got.(map[string]any)
		if w, ok := want.(map[string]any); ok && isObject {
			for _, k := range slices.Sorted(maps.Keys(g)) {
				compare(strings.TrimPrefix(path+"."+k, "."), g[k], w[k])
			}
			return
		}
		// Unset and empty settings are not there to lose.
		empty := got == nil || (isObject && len(g) == 0)
		if list, ok := got.([]any); ok {
			empty = len(list) == 0 && want == nil
		}
		if !empty && !reflect.DeepEqual(got, want) {
			names = append(names, path)
		}
	}
	compare("", got, want)
	return names, nil
}

// usage is what a VM takes up on the host, and the stored secrets it uses, read even from a config that
// ParseConfig rejects.
func usage(raw []byte) (u Usage, err error) {
	var c config
	if err := json.Unmarshal(raw, &c); err != nil {
		return u, err
	}
	for _, m := range c.Mounts {
		if m.Type == "Named" {
			u.Volumes = append(u.Volumes, m.Name)
		}
	}
	for _, p := range c.Network.Ports {
		u.Ports = append(u.Ports, Port{Bind: p.HostBind, Host: p.HostPort, Guest: p.GuestPort, UDP: p.Protocol == "udp"})
	}
	if s := c.Network.Secrets; s != nil {
		for _, e := range s.Secrets {
			if e.Source != nil && e.Source.Kind == "store" {
				u.Secrets = append(u.Secrets, e.Source.Reference)
			}
		}
	}
	return u, nil
}
