# Details

- `images/omv`: Orca server, bubblewrap and the agent shims.
- `images/agents/<agent>`: one base image per agent (`claude`, `codex`, `pi`).
  Build tool images `FROM` these. bwrap uses the resulting filesystem as the agent's environment.

The images are built independently and pushed to a registry. `scripts/update-vm.sh` pulls them and copies
each agent image's filesystem to `/opt/rootfs/<agent>` in the microVM. An agent already installed by hand in
`~/.local/bin` is not replaced by its shim; to try a shim next to it, copy it under another name, such as
`claude-shim`.

`~/.local/bin/{claude,codex,pi}` are shims (`images/omv/shims/`, one per agent)
that start the real agent in bwrap. They share `images/omv/lib/sandbox.sh`; agent-specific
mounts and variables go in the agent's shim. Config directories and the workspace are mounted from the microVM, so Orca can
index sessions and manage credentials.

## Orca CLI in the sandbox

Off by default. Set `OMS_ENABLE_ORCA_CLI=1` in the project's environment to mount the VM's Orca CLI, runtime
socket and token read-only, so the `orca-cli` and `orchestration` skills work from inside bwrap. Workers need
it too, to report back.

**Enabling it lets the agent leave the sandbox.** The token is not scoped: with it an agent can open a
terminal on the VM and run any command as `orca`, as if it were not sandboxed.

Status hooks are mounted either way, so Orca can show what the agent is doing. Restart agents after
restarting the Orca server: a running sandbox keeps the old socket, token and hook port.

## msb in the sandbox

Off by default. Set `OMS_ENABLE_MSB=1` to mount `/dev/kvm` and `MSB_HOME` (`~/.microsandbox`) into the
sandbox, so the agent can run nested microVMs with an `msb` installed in its environment image. It needs a VM
with nested virtualization; see [development](development.md).

Nested sandboxes run inside the agent's bubblewrap, so they can mount only what the agent sees, and they stop
when the agent exits. `MSB_HOME` is writable and shared by every agent that has this enabled, so those agents
can change each other's images and sandboxes. KVM access also widens what an agent can attack in the VM's and
the host's kernels.

`msb` needs the real boot ID, which is otherwise hidden. With it visible, Orca's hooks report a process ID from
inside the sandbox, which the server cannot match to the agent.

## Updating the microVM

Run `OMS_IMAGE_REGISTRY=<registry> scripts/update-vm.sh` on the host. It pulls the images and replaces the VM, keeping `/home/orca`
on the `orca-home` volume, so the Orca server stays paired. Everything outside `/home/orca` is reset.

`msb` runs no entrypoint, so the script sets up `/home/orca` and starts the server with `msb exec`.
Restarting the VM by hand does not restart the server; run the script again.

To upgrade Orca, rebuild and push the `omv` image with `--build-arg ORCA_VERSION=<x.y.z>`.

## Selecting an environment

Each environment is an image built `FROM` an agent image, extracted to `/opt/rootfs/<agent>--<name>`
(for example `/opt/rootfs/claude--go`). The shim uses the first of:

1. `OMS_SANDBOX_IMAGE=<name>` in the agent's environment.
2. `.sandbox-image` at the top of the workspace, containing `<name>`.
3. The agent's base image.

Names use lowercase letters, digits, `.`, `_` and `-`. Selecting a missing image is an error. An agent
can edit `.sandbox-image`, and so choose among the provisioned images for its next launch.

bwrap does not apply an image's `ENV`; the shims set the variables agents need.
