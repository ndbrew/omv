# omv

A microVM for running [Orca](https://github.com/stablyai/orca) and its coding agents (Claude Code, Codex, Pi)
in a sandbox, away from your host.

- **The microVM** ([microsandbox](https://github.com/superradcompany/microsandbox)) is the security boundary:
  agents run on their own kernel.
- **[bubblewrap](https://github.com/containers/bubblewrap)** runs each agent in its own filesystem view inside
  the VM.

## Why use it

- **Protect your host.** Agents can't reach your host filesystem or kernel.
- **Less cross-talk.** An agent sees its own config and its current workspace, not other agents' files or other
  worktrees' checkouts, so it is less likely to wander into them and get confused.
- **Keep secrets on the host.** The VM holds placeholders for your tokens, with [`omv`](docs/omv.md#secrets).
- **Per-project environments.** Give each project its own image, such as a prebuilt devcontainer image, in the
  same VM.

The bubblewrap layer is for isolation and tidiness, not a second security boundary. Agents of the same kind
share a config directory (including session history), worktrees of a repository share its git data, and the
network is not isolated.

Agents have no Orca CLI by default. `OMV_ENABLE_ORCA_CLI=1` lets them collaborate through Orca, but also lets
them run any command in the VM, outside bubblewrap. See [details](docs/details.md#orca-cli-in-the-sandbox).

## Requirements

Linux with KVM, or macOS on Apple Silicon.

**Ubuntu / Debian**

```sh
sudo apt-get update && sudo apt-get install -y curl git
curl -fsSL https://install.microsandbox.dev | sh
```

**Arch**

```sh
sudo pacman -S --needed curl git
curl -fsSL https://install.microsandbox.dev | sh
```

**macOS** (with [Homebrew](https://brew.sh))

```sh
brew install git superradcompany/tap/microsandbox
```

Then check your setup with `msb doctor`. On Linux, if you can't access `/dev/kvm`, run
`sudo usermod -aG kvm "$USER"` and log in again.

## Quickstart

No build needed: the images are pulled from `ghcr.io/ndbrew`. Set `OMV_IMAGE_REGISTRY` to use another registry.

```sh
git clone <repository-url> omv && cd omv
msb volume create orca-home                              # first time only
scripts/update-vm.sh
```

The script ends by printing a pairing URL for your Orca client, which connects to port 6768. Set `OMV_PAIRING_ADDRESS` to the address the client uses to reach
this machine (default `omv`). `OMV_VM_CPUS` (default 1) and `OMV_VM_MEMORY` (default 2G) size the VM.

Run the script again to update or restart. `/home/orca` is kept; everything else in the VM is reset.

## omv CLI

`omv create` sets up a VM without installing `msb`: it downloads its own copy, and keeps it, its VMs and their
volumes in `~/.local/share/omv`. It is new and works on Linux only so far. Build it with Go 1.27 and gcc:

```sh
go build -o omv ./cmd/omv
./omv create my-dev-vm
./omv ls                  # or: ./omv list
./omv stop my-dev-vm      # shut it down; ./omv start boots it again
./omv pair my-dev-vm      # print the pairing URL, to add the running VM to Orca
./omv update my-dev-vm    # move it to the newer image; asks first, needs no stop before
./omv rm my-dev-vm        # remove the stopped VM, keeping its volumes
```

To debug what `omv` made, `omsb` runs its `msb` with any `msb` command. Build it from the same checkout with
`go build -o omsb ./cmd/omsb`; see [omsb](docs/omv.md#omsb).

See [docs/omv.md](docs/omv.md).

## Building the images

Only needed to customize them. Requires Docker and a registry you can push to.

```sh
export OMV_IMAGE_REGISTRY=<registry>
docker build -t $OMV_IMAGE_REGISTRY/omv-sandbox images/omv-sandbox
docker push $OMV_IMAGE_REGISTRY/omv-sandbox
for a in claude codex pi; do
  docker build -t $OMV_IMAGE_REGISTRY/omv-agent-$a images/agents/$a
  docker push $OMV_IMAGE_REGISTRY/omv-agent-$a
done
docker build -t $OMV_IMAGE_REGISTRY/omv images/omv
docker push $OMV_IMAGE_REGISTRY/omv
```

Build for the architecture of the machine that will run the VM (`arm64` on Apple Silicon).

## More

To work on this repository from inside the microVM, see [development](docs/development.md).

[docs/details.md](docs/details.md) covers how the shims work, the Orca CLI, updating, and project environments.

To use your own tools, set `OMV_SANDBOX_IMAGE` in a project's environment in Orca to a public image, such as
a prebuilt devcontainer image. See [project environments](docs/details.md#project-environments).
