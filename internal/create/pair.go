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

// Pair returns a pairing URL of a running VM. It does not start a stopped one, and no copy of the URL, which is
// a secret, is kept to show then. No lock is taken, so that a VM can be paired during other omv commands.
func (c *Creator) Pair(ctx context.Context, name string) (string, error) {
	if err := c.find(ctx, name); err != nil {
		return "", err
	}
	running, err := c.Backend.Running(ctx, name)
	if err != nil {
		return "", err
	}
	// Asked first, as running a command in a stopped VM would boot it.
	if !running {
		return "", fmt.Errorf("VM %s is stopped, and has to be running to be paired\nStart it with omv start %s, "+
			"then run omv pair %s again", name, name, name)
	}
	return pairingURL(ctx, c.Backend, name)
}
