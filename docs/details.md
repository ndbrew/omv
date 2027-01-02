# Details

- `images/omv`: Orca server, bubblewrap, podman and the agent shims.
- `images/omv-sandbox`: the default environment, the root filesystem agents get.
- `images/agents/<agent>`: one image per agent (`claude`, `codex`, `pi`), holding only the agent's files.

The images are built independently and pushed to a registry. `scripts/update-vm.sh` pulls `omv` into `msb`
and, inside the VM, pulls the agent and default environment images with podman. An agent already installed by
hand in `~/.local/bin` is not replaced by its shim; to try a shim next to it, copy it under another name,
such as `claude-shim`.

`~/.local/bin/{claude,codex,pi}` are shims (`images/omv/shims/`, one per agent) that start the real agent in
bwrap. They share `images/omv/lib/sandbox.sh`; agent-specific mounts and variables go in the agent's shim.
bwrap overlays the environment image's layers as `/` and mounts the agent's image at `/opt/agent/<agent>`.
Nothing is unpacked twice, and images with layers in common store them once. Config directories and the
workspace are mounted from the microVM, so Orca can index sessions and manage credentials.

## Codex's command sandbox

Codex runs each command in a bubblewrap sandbox of its own, inside the one the shim makes. bubblewrap refuses to
start with capabilities unless it is root, and agents have two of them, to [build images](#building-images). So
in Codex sessions the `bwrap` first on `PATH` is built from `images/omv/lib/codex-bwrap.c`: it drops them and
starts the `bwrap` that comes with Codex. Codex sets up its command sandbox with that one, not with a `bwrap` of
the environment image. It is a static binary, so that nothing from the image or the workspace runs while it still
has the capabilities. The sandbox around Codex is the same as for other agents.

What a command may do is then up to Codex's settings. With its defaults it writes only to the workspace and
`/tmp`, not to `.git`, and has no network, and Codex asks before it runs a command without those limits.
Building images is one of those, since Codex's sandbox has no capabilities.

## Boot and supervision

The VM's init is [s6-overlay](https://github.com/just-containers/s6-overlay): msb hands PID 1 to `/init`
(`--init /init`), and `msb exec` keeps working. On every boot, from `images/omv/rootfs/`:

1. `omv-prepare`, as root: ownership of the volumes, `/dev/kvm`, the log folder, the shims in `/home/orca`, and
   removal of the state that a stopped or killed VM leaves behind.
2. `omv-boot-tasks`, as root: the executables in `/etc/omv/boot.d`, in name order. If one fails, the rest are
   skipped and `orca serve` does not start. Their `PATH` has only system directories, as the VM's starts with one
   that its user can write to.
3. `orca-serve`, as `orca`: restarted whenever it exits, and stopped cleanly with the VM.

On shutdown, once every other process is killed, `unmount-volumes` unmounts the disk volumes. msb leaves this to the
VM's init, and s6-overlay does not do it, as it is made for containers, so the image adds the step to what s6 runs
last. It covers shutdowns that go through the VM's init, as `omv stop` and `msb stop` do. A kill, a crash of the
host, or msb's `--max-duration`, which ends the VM without asking it, leaves the filesystems to recover on the next
mount. Nothing tells the host whether unmounting worked; a failure is said in the VM's `kernel.log`.

The VM's environment (`msb create -e`) reaches all of them, and stays over restarts:

| Variable | Meaning | Default |
|---|---|---|
| `OMV_PAIRING_ADDRESS` | Address the client dials; without a port, `OMV_ORCA_PORT` is added. `omv` always sets a port: the one given to it, else the host port | `127.0.0.1` |
| `OMV_ORCA_PORT` | Port `orca serve` listens on in the VM | `6768` |

In the VM, as `orca`:

```sh
omv-pair                                  # the pairing URL (keep it secret)
tail -f /var/log/orca-serve/current       # orca serve's log: 5 files of 1 MB
```

The setup steps log to the VM's console, `$MSB_HOME/sandboxes/NAME/logs/kernel.log` on the host. The pairing URL
is in neither log; `orca serve`'s names the pairing address, so `omv-ready` leaves those lines out of the end of the log
it shows when `orca serve` does not get ready. The logs are not on a volume, so replacing the VM drops them.

## Project environments

Set `OMV_SANDBOX_IMAGE` in the project's environment in Orca to a full image reference, for example
`mcr.microsoft.com/devcontainers/go:1-bookworm`. All of the project's agents then run on it. Without it they
get `ghcr.io/ndbrew/omv-sandbox` (from `images/omv-sandbox`). Only the environment variable selects an image, so an agent cannot choose its own.

The image needs:

- glibc (not Alpine), for the agent binaries;
- `git`, `curl` and CA certificates;
- to be public. Private registries are not supported yet.

A prebuilt devcontainer image works as it is. The shim applies the image's `ENV`, and `containerEnv` and
`remoteEnv` from its devcontainer metadata. It does not run lifecycle commands such as `postCreateCommand`,
build Features, or start Compose services.

The shim writes its own `/etc/passwd`, `/etc/group` and CA bundle over the image's, keeping what the image has in
them. Where the image has symlinks there, it follows them as a container does: to files of the image, never of the
VM. Where a link leads into a directory that is mounted from the VM, such as the workspace, that directory hides
the shim's file. A link to a file that the image does not have counts as a missing file, with a warning for `passwd`, `group`
and the CA bundle. A symlink loop at one of these three stops the shim. The shim also looks in the image's
`containers.conf` files for volumes, following links the same way, and ignores one that loops.

Login shells (`bash -lc`) get the same `PATH`. `/etc/profile` would replace it, so the shim adds
`00-0omv-path.sh` to the image's `/etc/profile.d` to set it again. The image's other files there run after it
and can change `PATH` as usual. What is not covered:

- changes to `PATH` in `/etc/profile` itself, before it reads `profile.d`, and in files there that sort before
  `00-0omv-path.sh`, are replaced;
- an image without `/etc/profile.d`, whose `/etc/profile` does not read it, or that has its own
  `00-0omv-path.sh` there, still loses `PATH` in login shells.

The shim pulls a missing image when the agent starts. To fetch a tag that has moved, set
`OMV_SANDBOX_PULL=1` for one launch. Images are kept on the `omv-images` volume and never removed
automatically. Don't remove one while an agent is using it.

## Building images

Agents can build and run containers with `podman` or `buildah` if the environment image has them, as
`omv-toolchain` does. The image needs `podman`, `buildah`, `crun` and `uidmap`, and a `containers.conf` like the
one in `images/omv-toolchain/Dockerfile`: the sandbox has no cgroups and shares the VM's network.

To make this work, every sandbox has a range of user IDs from the VM's `/etc/subuid` and may change between
them (`CAP_SETUID`, `CAP_SETGID`). That gives an agent more of the VM's kernel to attack; the VM remains the
security boundary. It also gets an empty `/run` and `/var`, hiding what the environment image has there.

Images and build cache are in `/var/lib/omv-images/build` on the VM, shared by every agent: agents can change
each other's images, and running containers from several agents at once is not supported. Nothing is removed
automatically; `podman system prune` frees space.

## TLS interception

Where msb intercepts TLS, as for a VM with [secrets](omv.md#secrets), the sandbox adds msb's CA to the
environment image's bundle. It also gives it to containers and build steps run with `podman` or `buildah`, as one
mounted file, `/etc/ssl/certs/<hash>.0`. It does this with its own `CONTAINERS_CONF_OVERRIDE`, which replaces one
that the image sets. Volumes that the image sets in `containers.conf` are kept.

- In Debian, Ubuntu and Alpine containers, curl, git, Go and OpenSSL-based tools find the CA there.
- Fedora and RHEL-family containers are not supported: curl in Fedora, UBI 9 and Rocky 9 does not search that
  directory, so it does not trust the CA.
- Tools that only read the CA bundle, or have their own list, don't: `wget`, Java, Python's `requests` and `pip`,
  and Node. For Node, set `NODE_OPTIONS=--use-openssl-ca` and install `ca-certificates`, as
  `images/agents/pi/Dockerfile` does.
- The environment image needs Podman 4.5 or later: older ones, as in Debian bookworm and Ubuntu 22.04, ignore the
  override. With 4.5 to 4.7, an image that sets volumes cannot run `podman` at all under interception.
- Docker outside the sandbox is not covered.

The mounted file itself is not saved in an image being built, which may keep an empty file of that name. A build
step that copies the certificate, such as `RUN cp -a /etc/ssl/certs /exported`, does keep it. The mount also has
side effects:

- `podman run -v ./certs:/etc/ssl/certs` can leave an empty `<hash>.0` in `./certs`.
- A build step that removes the directory, such as `rm -rf /etc/ssl`, fails as the file is busy.
- A container created under interception does not start once `/.msb/tls/ca.pem` is gone. Create it again.

A test VM booted from the sandbox needs msb's CA: create it with `msb create --trust-host-cas`. That gives the VM
every CA the sandbox trusts, including those of the environment image. `scripts/ci/test.sh` shows how to pass only
msb's, with `SSL_CERT_FILE`. The sandbox in that VM adds the CA to the bundle, but sets no variables, so Node
there does not trust it, and neither do containers and build steps.

## What the agent can write

`/` is read-only, so system packages cannot be installed at run time: put them in the image. The workspace is
on disk. `$HOME`, `/tmp`, `/run` and `/var` are held in memory, private to each agent run and lost when it exits. Each is
limited to 1G; set `OMV_SANDBOX_TMPFS_SIZE` to change it. The limit is per mount, so several busy agents can
still run the VM out of memory: raise `OMV_VM_MEMORY` if they do.

## Git in the sandbox

The shim mounts the repository's git data (the directory all its worktrees share), so that the agent can commit.
`hooks`, `config` and the files that say where a worktree is are read-only, because git outside the sandbox runs
what they name.

The checkouts of other worktrees are hidden, so git in the sandbox takes those worktrees for deleted. To stop
`git worktree prune` or `git gc` from removing their `HEAD` and index, their entries under `.git/worktrees/` are
read-only. This includes worktrees added while the agent runs. Worktrees whose checkout is inside the workspace,
such as the current one, stay writable.

In the sandbox this means:

- `git worktree add` fails, as do `remove`, `move` and `repair` for other worktrees. Add worktrees outside the
  sandbox, for example in Orca.
- `git worktree prune`, and sometimes `git gc`, print `failed to delete ... Read-only file system` for hidden
  worktrees. Nothing is lost.
- `git gc` does not expire reflogs, which it cannot do for a read-only worktree. The shim sets
  `gc.reflogExpire` and `gc.reflogExpireUnreachable` to `never`; `git gc` outside the sandbox still expires them.
- A worktree added inside the workspace from outside is read-only until the agent restarts.

So that git never removes `.git/worktrees/` from under a running sandbox, the shim keeps a locked placeholder,
`.git/worktrees/.omv-keep`. Git does not list it as a worktree.

### Writable worktrees

For agents that manage worktrees themselves, set `OMV_GIT_WORKTREES_WRITABLE=1` in the project's environment in
Orca to make `.git/worktrees/` writable. It is off by default.

**This brings back the data loss.** The sandbox still hides other worktrees' checkouts, so `git worktree prune`
in it deletes their `HEAD` and index, including staged changes that were never committed. `git gc` does the same
once it considers them old enough (by default, three months).

With it on:

- `git worktree add`, `remove`, `move` and `repair` work. The shim does not set the reflog expiry or create the
  `.omv-keep` placeholder.
- Add worktrees inside the workspace. Elsewhere, a checkout cannot be made or is lost when the agent exits.
- `git worktree remove` on a hidden worktree removes only its git data and leaves the checkout on the VM, no
  longer usable.
- `config` and `hooks` stay read-only. But the files that say where a worktree's git data and config are become
  writable, except those of the current worktree. An agent can use them to make git outside the sandbox, run in
  another worktree, use config and hooks of the agent's choosing.

The limits:

- Only the repository of the directory the agent starts in is protected. A repository that is merely somewhere
  inside the workspace is not, and git there can still prune worktrees that the sandbox cannot see.
- Branches, objects and stashes are shared by all worktrees, and the agent can change or delete them.

## Orca CLI in the sandbox

Off by default. Set `OMV_ENABLE_ORCA_CLI=1` in the project's environment to mount the VM's Orca CLI, runtime
socket and token read-only, so the `orca-cli` and `orchestration` skills work from inside bwrap. Workers need
it too, to report back. `orca` and `orca-ide` are also in `/usr/local/bin` there, so login shells find them.

**Enabling it lets the agent leave the sandbox.** The token is not scoped: with it an agent can open a
terminal on the VM and run any command as `orca`, as if it were not sandboxed.

Status hooks are mounted either way, so Orca can show what the agent is doing. Restart agents after
restarting the Orca server: a running sandbox keeps the old socket, token and hook port.

## Secrets

Agents mount their config directories, so a login stored there is readable by the agent. In a VM made with
`omv create --secret`, give agents [secrets](omv.md#secrets) instead: they only get placeholders. VMs made by
`scripts/update-vm.sh` don't have this yet.

## msb in the sandbox

Off by default. Set `OMV_ENABLE_MSB=1` to mount `/dev/kvm` and `MSB_HOME` (`~/.microsandbox`) into the
sandbox, so the agent can run nested microVMs with an `msb` installed in its environment image. It needs a VM
with nested virtualization; see [development](development.md).

Nested sandboxes run inside the agent's bubblewrap, so they can mount only what the agent sees, and they stop
when the agent exits. `MSB_HOME` is writable and shared by every agent that has this enabled, so those agents
can change each other's images and sandboxes. KVM access also widens what an agent can attack in the VM's and
the host's kernels.

`msb` needs the real boot ID, which is otherwise hidden. With it visible, Orca's hooks report a process ID from
inside the sandbox, which the server cannot match to the agent.

## Updating the microVM

Run `scripts/update-vm.sh` on the host. It replaces the VM, keeping `/home/orca`
on the `orca-home` volume, so the Orca server stays paired, and images on the `omv-images` volume. Everything
else is reset.

`msb` runs no entrypoint, so the script sets up `/home/orca` and starts the server with `msb exec`.
Restarting the VM by hand does not restart the server; run the script again.

To upgrade Orca, rebuild and push the `omv` image with `--build-arg ORCA_VERSION=<x.y.z>`.

VMs made with [`omv create`](omv.md) are separate from these, and are updated with [`omv update`](omv.md#update).


## CI

`.github/workflows/images.yml` builds and tests every image on `amd64` and `arm64`. Pushes to `main`,
version tags (`v*`), the weekly run and manual runs on `main` also publish them to `ghcr.io/<owner>`: `main`
as `latest`, a version tag under its own name, and each as `sha-<commit>`. Pull requests only build and test.

New GitHub packages are private, and private images are not supported yet, so make each package public once
after its first publish. Then use `OMV_IMAGE_REGISTRY=ghcr.io/<owner>` with `scripts/update-vm.sh`.

To run the same build and tests locally, with Docker:

```sh
scripts/ci/build.sh && scripts/ci/test.sh
```

The `omv` CLI has unit tests (`go test ./...`), and on `amd64` `scripts/ci/omv.sh` creates real VMs with it,
from the `omv` image just built. It needs KVM, Go and gcc.
