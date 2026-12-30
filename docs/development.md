# Developing omv inside omv

The agent works on this repository from a bubblewrap sandbox in a development VM, and runs `msb` there to
boot test VMs:

```
host → development VM (--nested-virt) → agent in bwrap (OMS_ENABLE_MSB=1) → test VMs
```

These are the manual steps for the first environment. Run them on the host, from a checkout of this
repository. You need Docker, and `msb` 0.8 or newer.

## 1. Check nested virtualization

On Linux this must print `Y` or `1` (AMD: `kvm_amd`):

```sh
cat /sys/module/kvm_intel/parameters/nested
```

If it doesn't, stop all VMs, then reload the module:

```sh
echo 'options kvm_intel nested=1' | sudo tee /etc/modprobe.d/kvm-nested.conf
sudo modprobe -r kvm_intel && sudo modprobe kvm_intel
```

## 2. Build the images and load them into msb

```sh
docker build -t localhost/omv images/omv
docker build -t localhost/orca-agent-claude images/agents/claude
docker build -t localhost/orca-agent-claude--dev \
  --build-arg BASE=localhost/orca-agent-claude images/omv-toolchain

docker save localhost/omv | msb load -t localhost/omv
docker save localhost/orca-agent-claude--dev | msb load -t localhost/orca-agent-claude--dev
```

## 3. Start the development VM

`orca-msb` holds the images and sandboxes of the development VM's `msb`. It is mounted at `/msb`: `msb` derives a
disk ID from the mount path, and rejects a path with a dot near its start, such as `/home/orca/.microsandbox`.

```sh
msb volume create orca-msb --kind disk --size 40G
```

This replaces the `omv` VM, ending any agent running in it. `/home/orca` is kept. Change the port or
`orca-home` if you normally use others.

```sh
msb create --replace --name omv --cpus 4 --memory 8G --nested-virt \
  -p 6768:6768 \
  -v orca-home:/home/orca \
  -v orca-msb:/msb \
  localhost/omv
```

Let `orca` use KVM and the new volume:

```sh
msb exec omv -u root -- sh -c '
  chgrp orca /dev/kvm && chmod 660 /dev/kvm &&
  chown orca:orca /msb && chmod 700 /msb &&
  ls -l /dev/kvm'
```

## 4. Extract the environment

Copy the dev image's filesystem to where the shim looks for it:

```sh
msb create --replace --name orca-extract localhost/orca-agent-claude--dev

msb exec orca-extract -u root --no-tty --no-stdin -- tar --one-file-system -C / -cf - . |
  msb exec omv -u root --no-tty -- sh -c '
    d=/opt/rootfs/claude--dev
    mkdir -p $d && tar -xf - -C $d && touch $d/etc/resolv.conf $d/etc/hosts'

msb rm --force orca-extract
```

## 5. Install the shim and start Orca

The shim goes in as `claude-shim`, next to any `claude` you installed by hand.

```sh
msb exec omv -u orca -e HOME=/home/orca -- \
  install -D -m 755 /usr/local/lib/orca-shim/bin/claude /home/orca/.local/bin/claude-shim

msb exec omv --detach -u orca -e HOME=/home/orca -w /home/orca --no-stdin -- \
  orca-ide serve --bind 0.0.0.0 --port 6768 --pairing-address omv
```

## 6. Check it

In an Orca terminal, in this project's worktree:

```sh
OMS_SANDBOX_IMAGE=dev OMS_ENABLE_MSB=1 MSB_HOME=/msb claude-shim
```

Then ask the agent to run:

```sh
msb doctor
msb run alpine -- uname -a
```
