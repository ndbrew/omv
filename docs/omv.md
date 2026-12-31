# The omv CLI

`omv` creates VMs that run Orca, with its own pinned copy of [msb](https://github.com/superradcompany/microsandbox).
It is new: `create` is the only command that does something with VMs yet. It runs on Linux with KVM.

## Build

Needs Go 1.27 or newer and gcc.

```sh
go build -o omv ./cmd/omv
```

## Create a VM

```sh
omv create my-dev-vm
```

The first run downloads msb. `create` then pulls the images, boots the VM, starts `orca serve` and prints a
pairing URL: add it as a server in the Orca desktop app. **Keep the URL secret**: it grants access to the VM.

| Option | Meaning | Default |
|---|---|---|
| `-c`, `--cpus N` | CPUs | half of the host's, at least 1 |
| `-m`, `--memory SIZE` | Memory, such as `8G` or `512M` | `4G` |
| `--nested-virt` | Nested virtualization, and a volume for msb in the VM | off |
| `-p`, `--port [BIND:]HOST:GUEST[/udp]` | Publish another port (repeatable). Binds to `127.0.0.1` unless `BIND` is given | |
| `-v`, `--volume SOURCE:DEST[:ro]` | Mount a host directory (`SOURCE` starts with `/` or `.`) or a named volume, which is created if missing (repeatable). Also takes `noexec`, `nosuid`, `nodev` | |
| `--recreate` | Replace the VM, keeping its volumes and port | |

Other `msb` flags and commands are not accepted.

### Ports

`orca serve` gets a free host port, the first from 6768 up, which is also its port in the VM. It is bound to
`127.0.0.1`, and stays the VM's for as long as the VM exists, so no other omv VM gets it, even while this one
is stopped. If something else holds it, `create --recreate` fails and leaves the VM stopped.

The pairing URL says to connect to `127.0.0.1`. If the desktop app runs elsewhere, forward the port to this
machine (for example with `ssh -L` or `tailscale serve`) and set `OMV_PAIRING_ADDRESS` to the address the app
uses.

### Volumes

| Volume | Mounted at | Size | Created |
|---|---|---|---|
| `NAME-home-orca` | `/home/orca` | 1G | always |
| `NAME-omv-images` | `/var/lib/omv-images` | 10G | always |
| `NAME-msb` | `/msb` | 10G | with `--nested-virt` |

The sizes cannot be changed yet. `-v` cannot mount anything over these, or another VM's volumes.

With `--nested-virt`, `MSB_HOME` is `/msb` for Orca. Agents still only get msb and KVM with
[`OMV_ENABLE_MSB=1`](details.md#msb-in-the-sandbox).

If these volumes exist but the VM does not, `create` asks whether to reuse them, delete them (type the VM's name
to confirm) or cancel. Without a terminal it fails and leaves them alone.

### Recreate

`create --recreate NAME` updates or restarts a VM: it pulls the images again and replaces the VM, keeping the
volumes and port. The other options are **not** remembered, so pass `--cpus`, `--nested-virt`, `-p`, `-v` and so
on again. Anything outside the volumes is reset.

If it fails after removing the old VM, the volumes and port are kept: run it again with `--recreate`.

## Limitations

- **A stopped VM does not restart its server.** `orca serve` is started by `create`, not by the VM's init, and
  `omv` has no `start` command yet. After a reboot of the host, run `create --recreate`.
- A separately installed `msb` does not list these VMs. This guards against accidents; it is not a security
  boundary.
- VMs made by `scripts/update-vm.sh` cannot be moved under `omv` yet.

## Environment

| Variable | Meaning | Default |
|---|---|---|
| `OMV_HOME` | omv's directory. Keep the path short: msb's Unix sockets live below it | `$XDG_DATA_HOME/omv`, else `~/.local/share/omv` |
| `OMV_PAIRING_ADDRESS` | Address the Orca client uses to reach this machine | `127.0.0.1` |
| `OMV_IMAGE_REGISTRY` | Registry of the images | `ghcr.io/ndbrew` |
| `OMV_IMAGE_TAG` | Tag of the images | the release's own, or `latest` for a development build |
| `OMV_VM_IMAGE` | Another image for the VM itself, such as a local build loaded into omv's msb | `$OMV_IMAGE_REGISTRY/omv:$OMV_IMAGE_TAG` |

`MSB_*` variables are ignored.

A release build sets the version, which pins the images to that release:
`go build -ldflags "-X github.com/ndbrew/omv/internal/cli.Version=v1.2.3" -o omv ./cmd/omv`.
