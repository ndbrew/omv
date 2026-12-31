# Developing omv inside omv

The agent works on this repository from a bubblewrap sandbox in a development VM, and runs `msb` there to
boot test VMs:

```
host → development VM (--nested-virt) → agent in bwrap (OMV_ENABLE_MSB=1) → test VMs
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

## 2. Build the images

```sh
docker build -t localhost/omv images/omv
docker build -t localhost/omv-sandbox images/omv-sandbox
docker build -t localhost/omv-toolchain --build-arg BASE=localhost/omv-sandbox images/omv-toolchain
docker build -t localhost/omv-agent-claude images/agents/claude

docker save localhost/omv | msb load -t localhost/omv
```

## 3. Start the development VM

`orca-msb` holds the images and sandboxes of the development VM's `msb`. It is mounted at `/msb`: `msb` derives a
disk ID from the mount path, and rejects a path with a dot near its start, such as `/home/orca/.microsandbox`.
`omv-images` holds the images the shims use.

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
  --mount-named omv-images:/var/lib/omv-images:kind=disk,size=40G \
  localhost/omv
```

Let `orca` use KVM and the new volumes:

```sh
msb exec omv -u root -- sh -c '
  chgrp orca /dev/kvm && chmod 660 /dev/kvm &&
  chown orca:orca /msb /var/lib/omv-images && chmod 700 /msb &&
  ls -l /dev/kvm'
```

## 4. Load the images into the VM

```sh
for i in omv-toolchain omv-agent-claude; do
  docker save localhost/$i | msb exec omv -u orca -e HOME=/home/orca --no-tty -- podman load
done
```

## 5. Install the shim and start Orca

The shim goes in as `claude-shim`, next to any `claude` you installed by hand.

```sh
msb exec omv -u orca -e HOME=/home/orca -- \
  install -D -m 755 /usr/local/lib/orca-shim/bin/claude /home/orca/.local/bin/claude-shim

msb exec omv --detach -u orca -e HOME=/home/orca -e OMV_IMAGE_REGISTRY=localhost -w /home/orca --no-stdin -- \
  orca-ide serve --bind 0.0.0.0 --port 6768 --pairing-address omv
```

## 6. Check it

In an Orca terminal, in this project's worktree:

```sh
OMV_SANDBOX_IMAGE=localhost/omv-toolchain OMV_ENABLE_MSB=1 MSB_HOME=/msb claude-shim
```

Then ask the agent to run:

```sh
msb doctor
msb run alpine -- uname -a
```

## The omv CLI

The toolchain image has Go and gcc (the microsandbox SDK needs CGO). In the sandbox, with `OMV_ENABLE_MSB=1`:

```sh
go test ./...
scripts/ci/build.sh
TMPDIR=/msb scripts/ci/omv.sh   # /tmp is in memory, too small for the VM's images and disks
```

To try `omv create` by hand against a local `omv` image, use a throwaway `OMV_HOME` on a disk with a short path,
let a first `create` download msb, then load the image into it:

```sh
export OMV_HOME=/msb/omv-try OMV_VM_IMAGE=localhost/omv:latest
go run ./cmd/omv create try            # fails: there is no such image yet
podman save localhost/omv | MSB_HOME=$OMV_HOME/msb $OMV_HOME/runtime/*/bin/msb load -t localhost/omv
go run ./cmd/omv create try
```
