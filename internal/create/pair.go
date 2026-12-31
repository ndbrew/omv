package create

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// orcaCommand runs in the VM as the user orca serve runs as.
func orcaCommand(args ...string) Command {
	return Command{User: "orca", Env: map[string]string{"HOME": homeDir}, Dir: homeDir, Args: args}
}

// pairingURL asks the running orca serve for a link that pairs a client with it.
func pairingURL(ctx context.Context, b Backend, name string) (string, error) {
	// omv-pair uses the pairing address the VM was created with.
	out, err := b.Output(ctx, name, orcaCommand("omv-pair"))
	if err != nil {
		return "", fmt.Errorf("get the pairing URL: %w", err)
	}
	for _, field := range strings.Fields(out) {
		if strings.HasPrefix(field, pairingPrefix) {
			return field, nil
		}
	}
	return "", errors.New("get the pairing URL: orca printed none")
}

// Pair returns a pairing URL of a running VM.
func Pair(ctx context.Context, b Backend, name string) (string, error) {
	if err := ValidateName(name); err != nil {
		return "", err
	}
	if err := b.Setup(ctx); err != nil {
		return "", err
	}
	exists, err := b.VMExists(ctx, name)
	if err != nil {
		return "", err
	}
	if !exists {
		return "", fmt.Errorf("there is no VM %s", name)
	}
	return pairingURL(ctx, b, name)
}
