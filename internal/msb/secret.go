package msb

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	m "github.com/superradcompany/microsandbox/sdk/go"

	"github.com/ndbrew/omv/internal/secrets"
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

// unsetSecret is what a secret is created with, until it is attached to its value in the store.
const unsetSecret = "unset"

func secretOptions(all []secrets.Secret) []m.SandboxOption {
	if len(all) == 0 {
		return nil
	}
	// msb intercepts TLS when there are secrets, and installs its CA in the VM.
	opts := []m.SandboxOption{m.WithAllowSecretPlaceholdersFor(secrets.PassthroughHosts...)}
	for _, s := range all {
		opts = append(opts, m.WithSecrets(m.Secret.Env(s.Env, unsetSecret, m.SecretEnvOptions{
			Allow:        s.Hosts,
			Substitution: m.SecretSubstitution{HeaderFields: s.Headers()},
		})))
	}
	return opts
}

// attachSecrets makes a new VM's secrets refer to the store, so that it holds no copy of the values and gets
// a new one when it restarts. The SDK can do this only for a VM that exists.
func attachSecrets(ctx context.Context, sb *m.Sandbox, all []secrets.Secret) error {
	if len(all) == 0 {
		return nil
	}
	specs := map[string]m.SecretModifySpec{}
	for _, s := range all {
		specs[s.Env] = m.SecretModifySpec{Store: s.Name}
	}
	_, err := sb.Modify(ctx, m.ModifyOptions{Secrets: specs})
	return err
}
