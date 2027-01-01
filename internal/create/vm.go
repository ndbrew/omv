package create

import "time"

// VM is what to boot: what omv sets for a new one, or what msb reports for the one it replaces.
type VM struct {
	Name                    string
	Image                   string
	ImageDigest             string // of the image an existing VM runs
	CPUs, MaxCPUs           int    // MaxCPUs 0: CPUs
	MemoryMiB, MaxMemoryMiB int    // MaxMemoryMiB 0: MemoryMiB
	RootDiskMiB             int    // 0: msb's default
	NestedVirt              bool
	Ports                   []Port
	Mounts                  []Mount
	Init                    string // runs as PID 1, and so starts what the VM serves
	InitArgs                []string
	InitEnv                 map[string]string
	Env                     map[string]string // of every process in the VM, over restarts too
	Labels                  map[string]string
	// Empty: the image's.
	Workdir, Shell, User, Hostname string
	IdleTimeout, MaxDuration       time.Duration
	Secrets                        []VMSecret
	// Passthrough hosts receive any secret's placeholder unchanged.
	Passthrough []string
}

// VMSecret is a secret a VM holds a placeholder for. Its value is in the secret store under Store, or in the
// host's environment variable HostEnv, which only msb itself can set up.
type VMSecret struct {
	Env                string
	Store, HostEnv     string
	Hosts, Passthrough []string
	Placeholder        string // empty: msb's default
	HeaderFields       []string
	NoHeaders          bool
	Query, Body        bool
}
