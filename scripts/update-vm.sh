#!/bin/sh
# Run on the host: replace the microVM with the images in the registry. /home/orca (Orca's pairing keys,
# accounts, sessions, workspaces) stays on a volume. Needs only msb; images are built and pushed elsewhere.
#
#   OMS_IMAGE_REGISTRY  required, e.g. ghcr.io/my-org
#   OMS_IMAGE_TAG       tag of all the images, default latest
set -eu

registry=${OMS_IMAGE_REGISTRY:?set OMS_IMAGE_REGISTRY to the registry holding the images}
tag=${OMS_IMAGE_TAG:-latest}
image=$registry/orca-microvm:$tag
name=${OMS_VM_NAME:-orca-microvm}
agents="claude-code codex pi"

# An auto-created volume would be empty, and the VM would come up unpaired.
msb volume inspect "${OMS_VM_VOLUME:-orca-home}" >/dev/null

# Pull everything before replacing the VM, so a failed pull leaves it running. --force: msb does not
# otherwise re-check a cached tag.
msb pull --force "$image"
for agent in $agents; do
  msb pull --force "$registry/orca-agent-$agent:$tag"
done

# create only boots the VM: msb runs no entrypoint, so boot setup and the server are exec'd below.
# The port and pairing address must stay the same, or the paired client can't reach the server.
msb create --replace --name "$name" \
  --cpus "${OMS_VM_CPUS:-1}" --memory "${OMS_VM_MEMORY:-2G}" \
  -p "${OMS_VM_PORT:-6768:6768}" \
  -v "${OMS_VM_VOLUME:-orca-home}:/home/orca" \
  "$image"

# Copy each agent image's filesystem to /opt/rootfs/<agent> for the shims, from a temporary sandbox.
# The VM's root filesystem is new after every create. The shims mount over etc/resolv.conf and
# etc/hosts, so both must exist.
tmp=
trap '[ -z "$tmp" ] || msb rm --force "$tmp" >/dev/null' EXIT
for agent in $agents; do
  tmp=$name-extract-$agent
  msb create --replace --name "$tmp" "$registry/orca-agent-$agent:$tag"
  msb exec "$tmp" -u root --no-tty --no-stdin -- tar --one-file-system -C / -cf - . |
    msb exec "$name" -u root --no-tty -- sh -c '
      set -eu
      mkdir -p "$1"
      tar -xf - -C "$1"
      touch "$1/etc/resolv.conf" "$1/etc/hosts"
    ' sh "/opt/rootfs/$agent"
  msb rm --force "$tmp" >/dev/null
  tmp=
done

# /home/orca is a volume, which hides whatever the image has there, so set it up on every new VM.
msb exec "$name" -u orca -e HOME=/home/orca --no-stdin -- sh -c '
  set -eu
  cp -rn /etc/skel/. "$HOME"/
  mkdir -p "$HOME/.local/bin"
  for shim in /usr/local/lib/orca-shim/bin/*; do
    dest=$HOME/.local/bin/${shim##*/}
    # Keep an agent that was installed by hand: it may be the one in use.
    if [ -e "$dest" ] && { [ -L "$dest" ] || ! grep -q orca-shim "$dest"; }; then
      continue
    fi
    # install replaces a symlink instead of writing through it.
    install -m 755 "$shim" "$dest"
  done
'

msb exec "$name" --detach -u orca -e HOME=/home/orca -w /home/orca --no-stdin -- \
  orca-ide serve --bind 0.0.0.0 --port 6768 --pairing-address "${OMS_PAIRING_ADDRESS:-orca-microvm}"
