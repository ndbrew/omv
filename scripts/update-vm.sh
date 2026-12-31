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

# The VM's init, s6-overlay, sets up the volumes and starts orca serve, on this boot and later ones.
# The port and pairing address must stay the same, or the paired client can't reach the server.
msb create --replace --name "$name" \
  --cpus "${OMV_VM_CPUS:-1}" --memory "${OMV_VM_MEMORY:-2G}" \
  --init /init \
  -e OMV_PAIRING_ADDRESS="${OMV_PAIRING_ADDRESS:-omv}" \
  -e OMV_IMAGE_REGISTRY="$registry" -e OMV_IMAGE_TAG="$tag" \
  -p "${OMV_VM_PORT:-6768:6768}" \
  -v "${OMV_VM_VOLUME:-orca-home}:/home/orca" \
  --mount-named "${OMV_VM_IMAGE_VOLUME:-omv-images}:/var/lib/omv-images:kind=disk,size=${OMV_VM_IMAGE_VOLUME_SIZE:-40G}" \
  "$image"

msb exec "$name" -u orca -e HOME=/home/orca --no-stdin -- omv-ready

# Fetch the agents and the default environment, so that updating the VM also updates them. The shims pull
# project environments on first use.
for repo in $(printf 'omv-agent-%s ' $agents) omv-sandbox; do
  msb exec "$name" -u orca -e HOME=/home/orca --no-stdin -- podman --log-level=error pull "$registry/$repo:$tag"
done

msb exec "$name" -u orca -e HOME=/home/orca --no-stdin -- omv-pair
