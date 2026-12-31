# The omv CLI

`omv` creates VMs that run Orca, with its own pinned copy of [msb](https://github.com/superradcompany/microsandbox).
It is new: it can only create and list VMs, and pair with them, so far. It runs on Linux with KVM.

## Build

Needs Go 1.27 or newer and gcc.

```sh
scripts/build.sh    # writes dist/omv
```

### Getting a build without a release

To build inside a development VM and copy the binary to the host, run `scripts/build.sh` in the VM, then on the
host, with the VM's name and the checkout's path in it:

```sh
msb copy omv:/path/to/checkout/dist/omv ./omv
chmod +x ./omv
```

CI also builds it for `amd64` and `arm64` on every pull request and push to `main`. Download `omv-linux-amd64`
or `omv-linux-arm64` from the run's page (you must be signed in to GitHub), or with `gh`, then make it executable:

```sh
gh run download <run-id> -n omv-linux-amd64
chmod +x omv
```

These builds are for Linux with glibc 2.34 or newer.

## Create a VM

```sh
omv create my-dev-vm
```

The first run downloads msb. `create` then pulls the images, boots the VM, waits for `orca serve`, which the
VM's [init starts](details.md#boot-and-supervision), and prints a pairing URL: add it as a server in the Orca
desktop app. **Keep the URL secret**: it grants access to the VM. To print it again:

```sh
omv pair my-dev-vm        # starts the VM if it is stopped
```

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

See [pairing address](pairing.md) for tunnels and what has been tried.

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

## List VMs

```sh
omv ls          # or: omv list
```

This is `msb list` for omv's own VMs: a table with each VM's name, image, status and creation time.

| Option | Meaning |
|---|---|
| `--running` | Only running VMs |
| `--stopped` | Only stopped VMs; crashed and other states are left out. Ignored with `--running` |
| `-q`, `--quiet` | Names only |
| `--format json` | JSON with `name`, `status`, `created_at` and `image`. Overrides `-q` |

The status is `created`, `starting`, `running`, `draining`, `paused`, `stopped` or `crashed`; JSON capitalizes it
(`Running`). With nothing to show, the table form prints `No sandboxes found.` to standard error, `-q` prints
nothing and JSON prints `[]`. All three succeed.

`running` says that the VM runs, not that `orca serve` does. A VM that a failed
`--recreate` removed is not listed, although its volumes and port are kept.

The `msb list` options `--label`, `--remote`, `--local`, `--tree` (with `-L`, `-C`, `-b`) and the log levels are
not accepted.

## Limitations

- `omv` has no `start` or `stop` command yet. A stopped VM, such as after a reboot of the host, starts with
  `omv pair NAME`, and `orca serve` with it.
- A separately installed `msb` does not list these VMs, and `omv ls` does not list its VMs. This guards against accidents; it is not a security
  boundary.
- VMs made by `scripts/update-vm.sh` cannot be moved under `omv` yet.

## Environment

| Variable | Meaning | Default |
|---|---|---|
| `OMV_HOME` | omv's directory. Keep the path short: msb's Unix sockets live below it | `$XDG_DATA_HOME/omv`, else `~/.local/share/omv` |
| `OMV_PAIRING_ADDRESS` | Address the Orca client uses to reach this machine. The VM keeps the one it was created with | `127.0.0.1` |
| `OMV_IMAGE_REGISTRY` | Registry of the images | `ghcr.io/ndbrew` |
| `OMV_IMAGE_TAG` | Tag of the images | the release's own, or `latest` for a development build |
| `OMV_VM_IMAGE` | Another image for the VM itself, such as a local build loaded into omv's msb | `$OMV_IMAGE_REGISTRY/omv:$OMV_IMAGE_TAG` |

`MSB_*` variables are ignored.

A release build sets the version, which pins the images to that release:
`go build -ldflags "-X github.com/ndbrew/omv/internal/cli.Version=v1.2.3" -o omv ./cmd/omv`.
