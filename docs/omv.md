# The omv CLI

`omv` creates VMs that run Orca, with its own pinned copy of [msb](https://github.com/superradcompany/microsandbox).
It is new: so far it creates, lists, [starts, stops](#start-and-stop), [removes](#remove-a-vm), [pairs](#pair-a-client) and [updates](#update) VMs, [grows their volumes](#expand-a-volume), and manages their [secrets](#secrets). It runs on
Linux with KVM.

## Build

Needs Go 1.27 or newer and gcc.

```sh
scripts/build.sh    # writes dist/omv, and the debug tool dist/omsb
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

The first run downloads msb. `create` then pulls the images, boots the VM and waits for `orca serve`, which the
VM's [init starts](details.md#boot-and-supervision). It does not print a pairing URL; to add the VM to Orca,
[pair a client](#pair-a-client).

| Option | Meaning | Default |
|---|---|---|
| `-c`, `--cpus N` | CPUs | half of the host's, at least 1 |
| `-m`, `--memory SIZE` | Memory, such as `8G` or `512M` | `4G` |
| `--nested-virt` | Nested virtualization, and a volume for msb in the VM | off |
| `-p`, `--port [BIND:]HOST:GUEST[/udp]` | Publish another port (repeatable). Binds to `127.0.0.1` unless `BIND` is given | |
| `-v`, `--volume SOURCE:DEST[:ro]` | Mount a host directory (`SOURCE` starts with `/` or `.`) or a named volume, which is created if missing (repeatable). Also takes `noexec`, `nosuid`, `nodev` | |
| `--secret NAME` | Let the VM use a [secret](#secrets) without holding it (repeatable) | |
| `--pair-address HOST[:PORT]` | Where the Orca client reaches the VM; see [ports](#ports) | `127.0.0.1`; with `--recreate`, the VM's |
| `--recreate` | Replace the VM, [keeping its settings](#recreate), volumes and image | |
| `--no-secrets` | With `--recreate`, drop the VM's secrets | |

`omv` does not accept other `msb` flags and commands; [`omsb`](#omsb) does.

### Ports

`orca serve` gets a free host port, the first from 6768 up, which is also its port in the VM. It is bound to
`127.0.0.1`, and stays the VM's for as long as the VM exists, so no other omv VM gets it, even while this one
is stopped, as do the ports published with `-p`.

The pairing URL says where to connect: the pairing address, `127.0.0.1` unless you give `--pair-address`.
If the desktop app runs elsewhere, forward the port to this machine (for example with `ssh -L` or
`tailscale serve`) and give the hostname or IP address the app uses:

```sh
omv create my-dev-vm --pair-address proxy.example:7000
```

| `--pair-address` | The client dials |
|---|---|
| `vm.example.com` | `vm.example.com` at the VM's host port |
| `vm.example.com:443` | `vm.example.com:443`, such as a proxy in front of this machine |

A port given here is only part of the pairing address. It changes nothing about which port `orca serve` listens
on in the VM, or which host port that is forwarded to. IPv6 addresses with a port need brackets:
`[2001:db8::1]:443`. URLs such as `wss://…` are not accepted.

[`create --recreate`](#recreate) keeps the address and the forward, so Orca does not have to be paired again.

#### Port conflicts

`create` fails, without removing the old VM, if a host port it needs is:

| Case | The error names |
|---|---|
| reserved by another VM, running or not | that VM and its state |
| in use | the port, and the process or msb VM using it, if omv can see it |
| in use by a VM of the same name in another `OMV_HOME` or a separately installed msb | that VM's msb directory, which is why it is not taken to be this one |

A port that the old VM itself publishes can only be checked after stopping it, so such a failure leaves it
stopped.

See [pairing address](pairing.md) for tunnels and what has been tried.

### Volumes

| Volume | Mounted at | Size | Created |
|---|---|---|---|
| `NAME-home-orca` | `/home/orca` | 1G | always |
| `NAME-omv-images` | `/var/lib/omv-images` | 10G | always |
| `NAME-msb` | `/msb` | 10G | with `--nested-virt` |

A disk volume can be made [larger](#expand-a-volume). `-v` cannot mount anything over these.

**A volume named like one of these belongs to the VM of that name.** `create -v`, also with `--recreate`, refuses
`NAME-home-orca`, `NAME-omv-images` and `NAME-msb` for any other VM, whether or not there is a VM or volume `NAME`.
So give a volume of your own a name that does not end in `-home-orca`, `-omv-images` or `-msb`. `-v` does not take
these for `NAME` either, as omv mounts them itself. A VM that already mounts another VM's volume, which an older
`omv` or [`omsb`](#omsb) allows, keeps it through `--recreate` and [`update`](#update).

With `--nested-virt`, `MSB_HOME` is `/msb` for Orca and what it starts. Agents still only get msb and KVM with
[`OMV_ENABLE_MSB=1`](details.md#msb-in-the-sandbox).

If these volumes exist but the VM does not, `create` asks whether to reuse them, delete them (type the VM's name
to confirm) or cancel. Without a terminal it fails and leaves them alone. Such volumes are what [`omv rm`](#remove-a-vm)
keeps. Deleting them is only offered if omv [labelled](#remove-a-vm) all of them for a VM of that name and no other
VM mounts one. To get at the data, create a VM of that name and reuse the volumes, or mount them with
[`omsb`](#omsb).

### Expand a volume

```sh
omv volume expand my-dev-vm-home-orca 20G
```

This grows a disk volume and keeps its data. The size is the new total, with `M` or `G`, and must be larger than
the current one: volumes cannot be made smaller. Directory volumes cannot be expanded.

It needs `e2fsck` and `resize2fs` on the host, from e2fsprogs, which most Linux distributions install by default.

No running VM may use the volume. omv then refuses: stop the VM with `omv stop NAME`, expand, and start it again with
`omv start NAME`. While the volume is being expanded, VMs that use it do not start. The VM sees the new size when it
starts; there is no need to recreate it.

**Nothing backs the volume up.** To have a copy, stop the VM and copy `OMV_HOME/msb/volumes/VOLUME/disk.raw`
with `cp --sparse=always`. A first expand may add a `lost+found` directory to the volume.

If it fails, the message says what to do. An expand that stopped after the disk had grown, but not its
filesystem, is finished by running it again with the same size.

msb keeps its own note of a disk volume's size, which omv does not change: `omsb volume list` still shows the old
size, and msb refuses a mount of your own that asks for the new one (`size=20G`). omv's own mounts ask for no size.

### Recreate

`create --recreate NAME` replaces the VM with one that has the same settings, volumes and image:

```sh
omv create --recreate my-dev-vm              # the same VM again
omv create --recreate my-dev-vm --memory 8G  # with more memory
```

When it finishes, or fails while creating the new VM, it prints the configuration, all but the pairing address, so
check it for anything that is not as you expect. Environment variables are shown with their values, so mind who sees
the output if any are sensitive; [secrets](#secrets) are only named.

`--recreate` leaves the VM as it found it, so **do not stop or start it yourself**. A running VM is restarted,
which ends its agent sessions. A stopped one is booted to check that it gets ready, then stopped again, as `omv stop`
does; if that stop fails, the VM is recreated, but the command fails and says that it may be running. A retry after
a failure leaves the VM as it was before the first attempt.

The settings are read from msb (`msb inspect`), so changes made with msb itself are kept too. Anything outside the
volumes is reset. The VM stays on its image, even after omv is upgraded or a newer image is released under the
same tag (`omv ls` then lists the image by its digest); only [`omv update`](#update) changes it. The images that podman in the VM already has are not
updated either.

An option replaces only what it names:

| Option | With `--recreate` |
|---|---|
| `--cpus`, `--memory` | Replaces the VM's |
| `--nested-virt[=false]` | Turns it on, or off. Turning it off keeps the `NAME-msb` volume |
| `-p` | Adds a port, replacing any that publishes the same VM port (and protocol). Fails if another VM port has the host port |
| `-v` | Adds a mount, replacing the one at the same path |
| `--secret` | Adds a secret, replacing the one for the same variable |
| `--no-secrets` | Drops all the VM's secrets. With `--secret`, the VM gets only those named |
| `--pair-address` | Replaces the VM's. An address given without a port follows the VM's host port |

Nothing is removed unless you ask. To remove a port or mount, first use [`omsb`](#omsb) `modify --port-rm` or
`--volume-rm`.
The image variables are ignored.

**Settings that are kept:** image, CPUs and memory (and their maximums), root disk size, nested virtualization,
published ports, named volume and host directory mounts, environment, labels, secrets, init, working directory,
shell, user, hostname, idle timeout and maximum duration. msb reports all of these. It does not report secret
values, only where it reads them from, so a secret keeps the variable and hosts it has in the VM; after changing
them with `omv secret set`, apply them with `--secret`.

**Settings that cannot be kept**, such as network rules, a security profile, other kinds of mounts or a secret
whose value is stored in the VM, make `--recreate` stop before changing anything and name them. To drop them,
remove the VM with [`omv rm`](#remove-a-vm) and run `omv create`, which offers to reuse the volumes.

**If it fails** after removing the old VM, the volumes are kept, and the settings are saved in
`OMV_HOME/recreate/NAME.json`, readable only by you, as they include environment variables. Fix the problem and
run `create --recreate NAME` again, repeating any options. The file is deleted once the VM is created. Until then,
`create` without `--recreate` refuses the name; [`omv rm NAME`](#remove-a-vm) deletes the file, to start over.

`--recreate` of a name that omv has no VM, saved settings or volumes for fails rather than make a new, unpaired VM.

## Update

A VM stays on the image it was made from. `update` is the only command that moves it to another:

```sh
omv update my-dev-vm          # shows both images and asks first
omv update --yes my-dev-vm    # without asking; needed without a terminal
```

The target is the VM image of the configured registry and tag: a release of `omv` uses its own version's, and a
development build uses `latest`. `omv update` takes them from [the environment](#environment) where it runs, not
from the VM, so set the same `OMV_IMAGE_REGISTRY` or `OMV_IMAGE_TAG` as when creating a VM that used others.

**An update is not backward compatible.** The new image may migrate the home directory, runs another version of
Orca, and cannot simply be undone. Before changing anything, `update` shows the current and target images with
their digests (and the version and commit, if the image says), and asks. Declining changes nothing, and does not
boot a stopped VM. If the VM is on the target image already, it says so and changes nothing. The image is
downloaded into omv's cache before the question.

**Do not stop the VM first.** `update` stops it when it needs to, and leaves it as it found it:

- A running VM is restarted, which ends its running agent sessions, and is running afterwards.
- A stopped VM is booted to finish the update and check that the new image gets ready, then stopped again,
  as `omv stop` does. If that last stop fails, the VM is updated, but `update` fails and says that it may be running.
- After an update or `--recreate` that did not finish, the VM is left as it was before that one.

The VM keeps what [`--recreate`](#recreate) keeps: volumes, port, pairing address and pairing, secrets, CPUs,
memory, mounts, environment and other settings. Settings the VM only has from
its old image, such as `PATH`, are replaced by the new image's. The images that podman in the VM already has,
such as the sandbox and agent images, are not updated.

**If it fails**, the message says what state the VM and its volumes are in:

| Failed | State | What to do |
|---|---|---|
| before the old VM was stopped, such as a pull | unchanged | fix the problem and run `update` again |
| on a port taken by something else | stopped, otherwise unchanged | free the port and run `update` again |
| while creating the new VM | removed; volumes kept, settings saved in `OMV_HOME/recreate/NAME.json` | run `update` again, or `omv create --recreate NAME` to go back to the old image |
| to stop the VM again, after updating a stopped one | updated, may be running | `omv stop NAME`, or `update` again, which asks before stopping it |

A failed update does not forget that the VM was stopped. The VM is not left running if omv can help it, and the
`update` that succeeds later leaves it stopped, or running if it was running. omv records this next to the saved
settings until then; `omv start` and `stop` change it. This holds for `create --recreate` too. If the VM runs
again by the time of the retry, omv warns that it ends its agent sessions and stops it.

If the new VM started booting, the new image may have changed the home volume, and going back to the old image
may then not work. Nothing backs the volume up.

A pull that fails with `cache error ... .tar.gz: No such file or directory` is a fault in msb's forced pull. It
changes nothing; run the command again, possibly several times.

There is no way yet to choose a version, and nothing stops `create` from attaching a volume to an older image than
the one that last used it.

## Secrets

A secret stays on the host. The VM, and every agent sandbox in it, gets a placeholder such as `$MSB_GH_TOKEN` in
an environment variable. msb replaces the placeholder with the value in HTTPS requests to the secret's own hosts.

```sh
omv secret set GH_TOKEN                    # asks for the value; also reads standard input
claude setup-token                         # prints a token that lasts a year
omv secret set CLAUDE_CODE_OAUTH_TOKEN
omv create my-dev-vm --secret GH_TOKEN --secret CLAUDE_CODE_OAUTH_TOKEN
omv secret ls                              # names, variables, hosts and the VMs using each; never values
omv secret ls my-dev-vm                    # only the secrets of one VM
omv secret rm GH_TOKEN
```

| Variable | For | Sent to |
|---|---|---|
| `GH_TOKEN` | `gh`, and `git` over HTTPS | `github.com`, `api.github.com`, `uploads.github.com`, `raw.githubusercontent.com` |
| `CLAUDE_CODE_OAUTH_TOKEN` | `claude` with a subscription | `api.anthropic.com` |
| `ANTHROPIC_API_KEY` | `claude` or `pi` with an API key | `api.anthropic.com` |
| `OPENAI_API_KEY` | `codex` or `pi` | `api.openai.com` |

A secret's name is the variable it sets, unless you give `--env`. So VMs can have different values for one
variable (a VM takes only one of them):

```sh
omv secret set github-work --env GH_TOKEN
omv secret set github-personal --env GH_TOKEN
omv create work --secret github-work
omv create personal --secret github-personal
```

For another service, name the environment variable its tool reads and each host that may receive the value:

```sh
omv secret set NPM_TOKEN --host registry.npmjs.org
omv secret set EXAMPLE_KEY --host api.example.com --host '*.eu.example.com'
```

Hosts given with `--host` replace the defaults. The variables above are only substituted in the headers their
services use (`Authorization`, and `x-api-key` for `ANTHROPIC_API_KEY`); others in any request header.

**Use tokens that don't need refreshing.** OAuth logins write new tokens to disk, so don't log in to an agent
inside the VM (including with `orca-ide account add`). `codex` works with an API key only, not a ChatGPT login: its shim
writes the placeholder to `~/.codex/auth.json` unless a login is already there. Codex may log a 401 from
`chatgpt.com` while listing models; that host only ever gets the placeholder.

**Logins made earlier stay in the VM.** `create` warns about the files it knows to hold them, such as
`~/.claude/.credentials.json`. Delete them and revoke those credentials.

**Rotating.** Run `omv secret set` again, which keeps the variable and hosts. A VM gets the new value when it
restarts, for example with `omv create --recreate NAME`; changes to the variable or hosts need `--recreate --secret NAME`.

**Removing.** After `omv secret rm`, a VM that used the secret does not start again. Recreate it with
`--no-secrets`, naming any secrets to keep with `--secret`, or replace it with another secret for the same variable. A running VM keeps the value until it stops; revoke
the credential if it must stop working now.

**On the host**, values are in the [OS keyring](#keyring). `OMV_HOME/secrets/` holds each secret's variable and
hosts.

### Keyring

omv keeps secret values in the OS keyring: the Secret Service on Linux (such as GNOME Keyring or KWallet) and
Keychain on macOS. It must be running and unlocked when you set or remove a secret, create a VM that uses one, and
start that VM. VMs without secrets don't need it.

On Linux, omv reaches the keyring over the user's D-Bus session, so a headless machine needs a Secret Service
running and unlocked there. Where there is none, such as in a test VM or CI, you can have msb keep the values in
files instead. They are **not encrypted**, and only you can read them:

```sh
mkdir -p -m 700 ~/.local/share/omv/msb      # or $OMV_HOME/msb
echo '{"secrets":{"store":"file"}}' > ~/.local/share/omv/msb/config.json
```

Choose before setting secrets: values are not moved when you change this.

**What this protects, and what it doesn't.**

- An agent can't read the value, but it can still *use* it: anything the token may do, the agent may do. Give
  tokens the least access that works.
- A host that echoes request headers back would hand the value to the VM. List only hosts you trust.
- A request with a placeholder to any other host is blocked and logged, except to `api.anthropic.com`,
  `api.openai.com` and `chatgpt.com`, which receive the placeholder as it is. Without that, an agent that had printed
  its environment could no longer talk to its provider.
- Only HTTPS is covered. SSH keys are not: use HTTPS remotes (`https://github.com/...`) and don't copy keys into
  the VM. Values placed in request bodies or query strings are not substituted.
- With any secret, msb intercepts the VM's TLS on port 443 with its own CA. The VM and the agent sandboxes trust
  it, as do Debian, Ubuntu and Alpine containers and builds in them, with
  [limits](details.md#tls-interception): not Fedora or RHEL ones. Tools that pin certificates or keep their own
  trust store (such as Java) don't, unless you add `/.msb/tls/ca.pem` to them. Nested VMs need
  `msb create --trust-host-cas`, and containers and builds inside their sandboxes don't get the CA.

## Pair a client

```sh
omv pair my-dev-vm        # the VM has to be running
```

Add the URL it prints as a server in the Orca desktop app. **Keep the URL secret**: it grants access to the VM.

`pair` is the only `omv` command that prints the pairing URL and the [pairing address](#ports). `create`,
`create --recreate` and `update` end by saying to run it, after `omv start` if they leave the VM stopped. A script
that needs the URL takes it from `omv pair`, whose standard output is the URL alone.

`pair` does not start a stopped VM: it fails and says to run [`omv start`](#start-and-stop) first. omv keeps no copy
of the URL to show instead.

## Start and stop

```sh
omv stop my-dev-vm
omv start my-dev-vm
```

`stop` shuts the VM down, so that what it wrote reaches its disks. **It ends the VM's agent sessions**, and does not
ask first. The VM keeps its volumes, its other files, port and pairing.

While shutting down, the VM unmounts its volumes. `omv` cannot see whether that worked: `stop` succeeds either way,
and a failure is only in the VM's log, `msb/sandboxes/NAME/logs/kernel.log` in omv's directory. A volume left mounted
has to recover when next mounted.

A VM made from an image older than this unmounting does not unmount its volumes. `omv update` moves it to a newer
image; the stop inside that update is still one of the old kind. The filesystems normally recover when next mounted,
and `omv volume expand` checks them first. If it refuses one, run the repair it names.

`start` boots a stopped VM, such as one stopped by a reboot of the host, and waits for `orca serve`. The VM keeps
running after `omv` exits. No other command leaves a stopped VM running: [`pair`](#pair-a-client) refuses one.

Starting a running VM and stopping a stopped one succeed and say so.

If the VM does not shut down within 30 seconds, or does not respond, `stop` fails and leaves it. Try again, or kill
it with `omv stop --force my-dev-vm`, which loses what it had not written to disk yet.

`start` fails if something else has taken one of the VM's ports, or if one of its [secrets](#secrets) was removed.

## Remove a VM

```sh
omv rm my-dev-vm              # remove the VM, keep its volumes
omv rm --volumes my-dev-vm    # delete its volumes too; asks for the VM's name
```

`rm` removes the VM, its settings and anything in it that is not on a volume, and frees its ports. Secrets stay in
`omv secret`. It **keeps the volumes**, and so the home directory, and lists them with the space they take up on
the host. `omv create my-dev-vm` then offers to reuse the [volumes omv made](#volumes). It does not remember the
rest: give `-v`, `--secret`, `-p`, `--nested-virt` and other options again.

As with `docker rm` and `msb rm`, the VM must be stopped: `rm` refuses one that is not, and stops nothing. Run
[`omv stop`](#start-and-stop) first. A crashed VM counts as stopped. A stopped VM is removed without a question.

`--volumes` also deletes `NAME-home-orca`, `NAME-omv-images` and `NAME-msb`. **Nothing backs them up.** It shows
them and asks you to type the VM's name. It also deletes the volumes of a VM that `rm` removed earlier.

A name alone does not show that omv made a volume. omv labels the volumes it makes for a VM,
and **if one of those three names has a volume without the VM's label, `--volumes` deletes nothing** and says which.
That is so for volumes made by an `omv` that had no `rm`, and for any made with `omsb`. Delete such a
volume with `omsb volume rm VOLUME` once you know you no longer need it. `omsb volume inspect VOLUME` shows its
labels.

`--volumes` also never deletes:

- volumes you added with `-v`, which another VM may need: `omsb volume rm VOLUME` does;
- host directories;
- a volume that another VM mounts too. `rm --volumes` then fails and changes nothing. That includes a running VM
  that still has the volume after `omsb modify --next-start` removed it from its settings: stop that VM.

`omsb` has none of these checks and takes none of omv's locks. After your answer `rm` checks again that the VM is
the one there was, and the labels and other VMs. It deletes the very volume it checked: one that `omsb` put in its
place is left. A mount that `omsb` adds to another VM after that check is not seen, and msb only refuses to delete
the volume if that VM is running. A VM that `omsb` replaces with one of the same name in the instant before `rm`
removes it is removed, unless it runs.

Declining changes nothing. Without a terminal, `--volumes` needs `--yes`, also when there turns out to be no
volume. In a terminal there is then no question: a stopped VM without volumes to delete is removed at once. `--yes`
does nothing else: `omv rm --volumes --yes NAME` deletes a stopped VM and its data without asking.

After a `--recreate` or update that did not finish, there may be no VM, only its saved settings and volumes:
`rm` removes the settings.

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
`--recreate` removed is not listed, although its volumes, port and pairing address are kept.

The `msb list` options `--label`, `--remote`, `--local`, `--tree` (with `-L`, `-C`, `-b`) and the log levels are
not accepted.

## omsb

`omsb` is `msb` for debugging `omv`: omv's own pinned copy, run on omv's VMs, volumes and images. It takes plain
`msb` syntax, including what `omv` does not offer.

```sh
omsb list
omsb volume list
omsb logs my-dev-vm
omsb exec my-dev-vm -u orca -e HOME=/home/orca -w /home/orca -- bash
```

It passes every argument on as it is, and then is `msb`: input, output, the terminal, signals and the exit status
are msb's. It finds msb and its storage as `omv` does, from [`OMV_HOME`](#environment), and downloads msb first if it
is not there yet. It is the same copy in the same place: msb downloaded by either `omv` or `omsb` is used by both.
`MSB_*` variables are ignored, so `MSB_HOME` does not point it elsewhere.

**There are no guards.** `omsb` does whatever you ask, without the checks and confirmations of `omv`, and `omv` does
not repair what it changes. Removing or changing a VM or volume can lose data, or leave a VM that `omv` cannot
[recreate](#recreate) or update. Leave msb's own installation alone: `omv` chooses the msb version, so do not run
`omsb self update`, `downgrade` or `uninstall`.

### Get omsb

`omsb` is a program of its own, which you only need for debugging. **Take `omv` and `omsb` from the same build**:
each has its msb version built in, so with different builds `omsb` may run another msb than `omv` on the same
data.

`scripts/build.sh` writes it to `dist/omsb`; copy it as you do [`omv`](#getting-a-build-without-a-release). From CI,
download it from the same run as `omv`, as `omsb-linux-amd64` or `omsb-linux-arm64`:

```sh
gh run download <run-id> -n omsb-linux-amd64
chmod +x omsb
```

Put it in a directory on your `PATH`, and replace it whenever you replace `omv`.

## Limitations

- `omv` cannot list volumes or their sizes yet; `omsb volume list` does.
- A separately installed `msb` does not list these VMs (use [`omsb`](#omsb)), and `omv ls` does not list its VMs.
  This guards against accidents; it is not a security
  boundary.
- VMs made by `scripts/update-vm.sh` cannot be moved under `omv` yet.

## Environment

| Variable | Meaning | Default |
|---|---|---|
| `OMV_HOME` | omv's directory. Keep the path short: msb's Unix sockets live below it | `$XDG_DATA_HOME/omv`, else `~/.local/share/omv` |
| `OMV_IMAGE_REGISTRY` | Registry of the images | `ghcr.io/ndbrew` |
| `OMV_IMAGE_TAG` | Tag of the images | the release's own, or `latest` for a development build |
| `OMV_VM_IMAGE` | Another image for the VM itself, such as a local build loaded into omv's msb | `$OMV_IMAGE_REGISTRY/omv:$OMV_IMAGE_TAG` |

`MSB_*` variables are ignored.

A release build sets the version, which pins the images to that release:
`go build -ldflags "-X github.com/ndbrew/omv/internal/cli.Version=v1.2.3" -o omv ./cmd/omv`.
