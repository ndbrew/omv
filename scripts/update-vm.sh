#!/bin/sh
# Run on the host: replace the microVM with the images in the registry. /home/orca (Orca's pairing keys,
# accounts, sessions, workspaces) stays on a volume. Needs only msb; images are built and pushed elsewhere.
#
#   OMV_IMAGE_REGISTRY  registry holding the images, default ghcr.io/ndbrew
#   OMV_IMAGE_TAG       tag of all the images, default latest
#   OMV_VM_IMAGE_VOLUME_SIZE  disk for images inside the VM, set when first created, default 40G
set -eu

registry=${OMV_IMAGE_REGISTRY:-ghcr.io/ndbrew}
tag=${OMV_IMAGE_TAG:-latest}
image=$registry/omv:$tag
name=${OMV_VM_NAME:-omv}
agents="claude codex pi"

# An auto-created volume would be empty, and the VM would come up unpaired.
msb volume inspect "${OMV_VM_VOLUME:-orca-home}" >/dev/null

# Pull before replacing the VM, so a failed pull leaves it running. --force: msb does not otherwise
# re-check a cached tag.
msb pull --force "$image"

# create only boots the VM: msb runs no entrypoint, so boot setup and the server are exec'd below.
# The port and pairing address must stay the same, or the paired client can't reach the server.
msb create --replace --name "$name" \
  --cpus "${OMV_VM_CPUS:-1}" --memory "${OMV_VM_MEMORY:-2G}" \
  -p "${OMV_VM_PORT:-6768:6768}" \
  -v "${OMV_VM_VOLUME:-orca-home}:/home/orca" \
  --mount-named "${OMV_VM_IMAGE_VOLUME:-omv-images}:/var/lib/omv-images:kind=disk,size=${OMV_VM_IMAGE_VOLUME_SIZE:-40G}" \
  "$image"

# A new disk volume belongs to root. Then fetch the agents and the default environment, so that updating
# the VM also updates them. The shims pull project environments on first use.
msb exec "$name" -u root --no-tty --no-stdin -- chown orca:orca /var/lib/omv-images
for repo in $(printf 'omv-agent-%s ' $agents) omv-sandbox; do
  msb exec "$name" -u orca -e HOME=/home/orca --no-stdin -- podman --log-level=error pull "$registry/$repo:$tag"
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

msb exec "$name" --detach -u orca -e HOME=/home/orca \
  -e OMV_IMAGE_REGISTRY="$registry" -e OMV_IMAGE_TAG="$tag" -w /home/orca --no-stdin -- \
  orca-ide serve --bind 0.0.0.0 --port 6768 --pairing-address "${OMV_PAIRING_ADDRESS:-omv}"
