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
- **Per-project environments.** Give each project its own image, such as a prebuilt devcontainer image, in the
  same VM.

The bubblewrap layer is for isolation and tidiness, not a second security boundary. Agents of the same kind
share a config directory (including session history), worktrees of a repository share its git data, and the
network is not isolated.

Agents have no Orca CLI by default. `OMS_ENABLE_ORCA_CLI=1` lets them collaborate through Orca, but also lets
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

No build needed: the images are pulled from a public registry.

```sh
git clone <repository-url> omv && cd omv
msb volume create orca-home                              # first time only
OMS_IMAGE_REGISTRY=<registry> scripts/update-vm.sh
```

Then connect your Orca client to port 6768. Set `OMS_PAIRING_ADDRESS` to the address the client uses to reach
this machine (default `omv`). `OMS_VM_CPUS` (default 1) and `OMS_VM_MEMORY` (default 2G) size the VM.

Run the script again to update or restart. `/home/orca` is kept; everything else in the VM is reset.

## Building the images

Only needed to customize them. Requires Docker and a registry you can push to.

```sh
export OMS_IMAGE_REGISTRY=<registry>
docker build -t $OMS_IMAGE_REGISTRY/omv-env images/env
docker push $OMS_IMAGE_REGISTRY/omv-env
for a in claude codex pi; do
  docker build -t $OMS_IMAGE_REGISTRY/orca-agent-$a images/agents/$a
  docker push $OMS_IMAGE_REGISTRY/orca-agent-$a
done
docker build -t $OMS_IMAGE_REGISTRY/omv images/omv
docker push $OMS_IMAGE_REGISTRY/omv
```

Build for the architecture of the machine that will run the VM (`arm64` on Apple Silicon).

## More

To work on this repository from inside the microVM, see [development](docs/development.md).

[docs/details.md](docs/details.md) covers how the shims work, the Orca CLI, updating, and project environments.

To use your own tools, set `OMS_SANDBOX_IMAGE` in a project's environment in Orca to a public image, such as
a prebuilt devcontainer image. See [project environments](docs/details.md#project-environments).
