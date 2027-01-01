package msb

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	m "github.com/superradcompany/microsandbox/sdk/go"

	"github.com/ndbrew/omv/internal/create"
)

// probeRef is written to check the store. A secret cannot have this name, as it has a dot.
const probeRef = "omv.probe"

// CheckSecretStore fails if msb cannot use its secret store, such as a locked or missing OS keyring. Setup
// must have run.
func (b *Backend) CheckSecretStore() error {
	store, err := m.SecretLocal()
	if err == nil {
		err = store.Set(probeRef, "probe")
	}
	if err == nil {
		err = store.Remove(probeRef)
	}
	if err != nil {
		return b.storeError(err)
	}
	return nil
}

// storeError explains a failure to use the secret store.
func (b *Backend) storeError(err error) error {
	// msb's own advice is to set MSB_SECRET_STORE, which omv ignores.
	cause, _, _ := strings.Cut(err.Error(), " (if no OS credential store")
	config := filepath.Join(b.dir, "msb", "config.json")
	return fmt.Errorf("cannot use the secret store: %s\nSecrets are kept in the OS keyring, which must be running and unlocked. "+
		"On a machine without one, this keeps them in unencrypted files instead:\n  echo '{\"secrets\":{\"store\":\"file\"}}' >%s", cause, config)
}

// SetSecret stores a value in msb's host secret store. Setup must have run.
func (b *Backend) SetSecret(name, value string) error {
	store, err := m.SecretLocal()
	if err != nil {
		return err
	}
	return store.Set(name, value)
}

// RemoveSecret deletes a value from msb's host secret store. Setup must have run.
func (b *Backend) RemoveSecret(name string) error {
	store, err := m.SecretLocal()
	if err != nil {
		return err
	}
	return store.Remove(name)
}

// VerifySecret fails if the store does not hold a value for a reference. Setup must have run.
func (b *Backend) VerifySecret(reference string) error {
	store, err := m.SecretLocal()
	if err != nil {
		return err
	}
	return store.Verify(reference)
}

// unsetSecret is what a secret is created with, until it is attached to its value in the store.
const unsetSecret = "unset"

func secretOptions(passthrough []string, all []create.VMSecret) []m.SandboxOption {
	if len(all) == 0 {
		return nil
	}
	// msb intercepts TLS when there are secrets, and installs its CA in the VM.
	var opts []m.SandboxOption
	if len(passthrough) > 0 {
		opts = append(opts, m.WithAllowSecretPlaceholdersFor(passthrough...))
	}
	for _, s := range all {
		headers := !s.NoHeaders
		value := unsetSecret
		if s.HostEnv != "" {
			value = os.Getenv(s.HostEnv)
		}
		opts = append(opts, m.WithSecrets(m.Secret.Env(s.Env, value, m.SecretEnvOptions{
			Allow:               s.Hosts,
			AllowPlaceholderFor: s.Passthrough,
			Placeholder:         s.Placeholder,
			Substitution: m.SecretSubstitution{
				Headers: &headers, HeaderFields: s.HeaderFields, Query: s.Query, Body: s.Body,
			},
		})))
	}
	return opts
}

// attachSecrets makes a new VM's secrets refer to the store, or to the host's environment, so that it holds no
// copy of the values and gets new ones when it restarts. The SDK can do this only for a VM that exists.
func attachSecrets(ctx context.Context, sb *m.Sandbox, all []create.VMSecret) error {
	if len(all) == 0 {
		return nil
	}
	specs := map[string]m.SecretModifySpec{}
	for _, s := range all {
		specs[s.Env] = m.SecretModifySpec{Store: s.Store, Env: s.HostEnv}
	}
	_, err := sb.Modify(ctx, m.ModifyOptions{Secrets: specs})
	return err
}
