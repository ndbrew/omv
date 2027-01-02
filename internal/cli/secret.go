package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/pflag"
	"golang.org/x/term"

	"github.com/ndbrew/omv/internal/create"
	"github.com/ndbrew/omv/internal/msb"
	"github.com/ndbrew/omv/internal/secrets"
)

// maxSecret stops a wrong file from being stored.
const maxSecret = 64 << 10

func runSecret(ctx context.Context, args []string, in *os.File, out, errOut io.Writer) error {
	f := pflag.NewFlagSet("secret", pflag.ContinueOnError)
	f.SetOutput(io.Discard)
	f.Usage = func() {}
	env := f.String("env", "", "")
	hosts := f.StringArray("host", nil, "")
	err := f.Parse(args)
	if errors.Is(err, pflag.ErrHelp) || (err == nil && f.NArg() == 0) {
		fmt.Fprint(out, secretUsage)
		return nil
	}
	if err != nil {
		return usageError{err}
	}
	action, rest := f.Arg(0), f.Args()[1:]
	// The fewest and most arguments of each.
	want := map[string][2]int{"set": {1, 1}, "ls": {0, 1}, "list": {0, 1}, "rm": {1, 1}}
	n, ok := want[action]
	if !ok || len(rest) < n[0] || len(rest) > n[1] || (action != "set" && (f.Changed("env") || f.Changed("host"))) {
		// The arguments are not repeated: one may be a value typed by mistake.
		return usageError{errors.New("wrong arguments; see omv help secret")}
	}
	dir, err := msb.Dir()
	if err != nil {
		return err
	}
	store := secrets.NewStore(dir)
	backend := msb.New(dir, output(errOut))
	switch action {
	case "set":
		return setSecret(ctx, store, backend, rest[0], *env, *hosts, in, out, errOut)
	case "rm":
		return removeSecret(ctx, store, backend, create.NewStore(dir), rest[0], errOut)
	}
	vm := ""
	if len(rest) == 1 {
		vm = rest[0]
	}
	vms, err := create.NewStore(dir).Usages(ctx, backend)
	if err != nil {
		return err
	}
	return listSecrets(store, vms, vm, output(out))
}

// listSecrets shows every secret with the VMs made with it, or only those of one VM.
func listSecrets(store secrets.Store, vms map[string]create.Usage, vm string, out io.Writer) error {
	all, err := store.List()
	if err != nil {
		return err
	}
	if vm != "" {
		used, ok := vms[vm]
		if !ok {
			return fmt.Errorf("there is no VM %s", vm)
		}
		// A secret the VM was made with is shown even if it has been removed since.
		var linked []secrets.Secret
		for _, name := range slices.Sorted(slices.Values(used.Secrets)) {
			s := secrets.Secret{Name: name, Env: "(removed)"}
			if i := slices.IndexFunc(all, func(s secrets.Secret) bool { return s.Name == name }); i >= 0 {
				s = all[i]
			}
			linked = append(linked, s)
		}
		all = linked
	}
	w := tabwriter.NewWriter(out, 0, 0, 3, ' ', 0)
	header := "NAME\tENV\tHOSTS"
	if vm == "" {
		header += "\tVM"
	}
	fmt.Fprintln(w, header)
	for _, s := range all {
		fmt.Fprintf(w, "%s\t%s\t%s", s.Name, s.Env, orDash(s.Hosts))
		if vm == "" {
			fmt.Fprintf(w, "\t%s", orDash(usedBy(vms, s.Name)))
		}
		fmt.Fprintln(w)
	}
	return w.Flush()
}

// usedBy names the VMs made with a secret.
func usedBy(all map[string]create.Usage, name string) []string {
	var vms []string
	for _, vm := range slices.Sorted(maps.Keys(all)) {
		if slices.Contains(all[vm].Secrets, name) {
			vms = append(vms, vm)
		}
	}
	return vms
}

func orDash(values []string) string {
	if len(values) == 0 {
		return "-"
	}
	return strings.Join(values, ",")
}

func setSecret(ctx context.Context, store secrets.Store, backend *msb.Backend, name, env string, hosts []string,
	in *os.File, out, errOut io.Writer) error {
	// A new value keeps the variable and hosts the secret had, unless others are given.
	old, err := store.Get(name)
	if err == nil {
		if env == "" {
			env = old.Env
		}
		// Hosts chosen for one variable do not carry over to another.
		if len(hosts) == 0 && env == old.Env {
			hosts = old.Hosts
		}
	}
	// Checked before asking for the value.
	s, err := secrets.New(name, env, hosts)
	if err != nil {
		return usageError{err}
	}
	var data []byte
	if term.IsTerminal(int(in.Fd())) {
		if _, err := fmt.Fprintf(errOut, "Value of %s (not shown): ", name); err != nil {
			return fmt.Errorf("write prompt: %w", err)
		}
		data, err = term.ReadPassword(int(in.Fd()))
		fmt.Fprintln(errOut)
	} else {
		data, err = io.ReadAll(io.LimitReader(in, maxSecret))
	}
	if err != nil {
		return err
	}
	value := strings.TrimRight(string(data), "\r\n")
	if value == "" || strings.ContainsAny(value, "\r\n\x00") {
		return errors.New("the value must be one non-empty line")
	}
	if err := backend.Setup(ctx); err != nil {
		return err
	}
	if err := backend.CheckSecretStore(); err != nil {
		return err
	}
	if err := backend.SetSecret(name, value); err != nil {
		return err
	}
	if err := store.Set(s); err != nil {
		return err
	}
	fmt.Fprintf(out, "Stored %s: sets %s, sent to %s\n", name, s.Env, strings.Join(s.Hosts, ", "))
	return nil
}

func removeSecret(ctx context.Context, store secrets.Store, backend *msb.Backend, vms create.Store, name string,
	errOut io.Writer) error {
	// A damaged description can be removed too.
	if _, err := store.Get(name); errors.Is(err, secrets.ErrNotFound) {
		return err
	}
	if err := secrets.ValidateName(name); err != nil {
		return err
	}
	used, err := vms.Usages(ctx, backend)
	if err != nil {
		return err
	}
	if err := backend.Setup(ctx); err != nil {
		return err
	}
	if err := backend.CheckSecretStore(); err != nil {
		return err
	}
	if err := backend.RemoveSecret(name); err != nil {
		return err
	}
	if err := store.Remove(name); err != nil {
		return err
	}
	for _, vm := range usedBy(used, name) {
		fmt.Fprintf(errOut, "VM %s uses %s and will not start again; replace it with: "+
			"omv create --recreate %s --no-secrets (and --secret for each to keep)\n", vm, name, vm)
	}
	return nil
}
