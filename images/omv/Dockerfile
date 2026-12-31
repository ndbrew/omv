# omv image: Orca server, bubblewrap and podman. Agents are not installed on this filesystem; each runs
# through a bwrap shim, from images that podman pulls inside the VM.
FROM debian:trixie-slim AS orca

ARG ORCA_VERSION=latest
# Optional pin. If empty, the checksum file published next to the tarball is used (weaker).
ARG ORCA_SHA256=""

RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl \
    && rm -rf /var/lib/apt/lists/*

# Orca server-only tarball for this architecture.
RUN set -eux; \
    arch=$(uname -m | sed 's/x86_64/x64/; s/aarch64/arm64/'); \
    if [ "$ORCA_VERSION" = latest ]; then base=https://github.com/stablyai/orca/releases/latest/download; \
    else base=https://github.com/stablyai/orca/releases/download/v${ORCA_VERSION}; fi; \
    f=orca-server-linux-$arch.tar.gz; \
    cd /tmp; curl -fsSLO "$base/$f"; \
    if [ -n "$ORCA_SHA256" ]; then echo "$ORCA_SHA256  $f" | sha256sum -c -; \
    else curl -fsSLO "$base/orca-server-sha256sums.txt"; sha256sum --check --ignore-missing orca-server-sha256sums.txt; fi; \
    mkdir -p /opt/orca-server; \
    tar -xzf "$f" -C /opt/orca-server --strip-components=1

FROM debian:trixie-slim

# git/openssh-client, gh: Orca's repos, worktrees and GitHub features. podman, jq: the shims' images.
# bubblewrap 0.11 or newer is needed for overlays.
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates bubblewrap gh git jq openssh-client podman uidmap \
    && rm -rf /var/lib/apt/lists/*

COPY --from=orca /opt/orca-server /opt/orca-server
# The Linux binary is `orca-ide` (not `orca`: GNOME's screen reader owns that name).
RUN ln -s /opt/orca-server/bin/orca-ide /usr/local/bin/orca-ide

RUN useradd -m -u 1000 -s /bin/bash orca

# podman only stores images here; bwrap mounts their layers. The subordinate IDs are commented out, so every
# file belongs to orca and bwrap can read them all. Uncomment them (uidmap is installed) to let podman keep
# file ownership, as running containers may need. The store is a disk volume: see scripts/update-vm.sh.
RUN echo "#orca:100000:65536" > /etc/subuid && echo "#orca:100000:65536" > /etc/subgid \
 && mkdir -p /etc/containers /var/lib/omv-images && chown orca:orca /var/lib/omv-images \
 && printf '%s\n' '[storage]' 'driver = "overlay"' 'rootless_storage_path = "/var/lib/omv-images/storage"' \
      '[storage.options.overlay]' 'ignore_chown_errors = "true"' > /etc/containers/storage.conf \
 && printf '%s\n' '[engine]' 'image_copy_tmp_dir = "/var/lib/omv-images"' > /etc/containers/containers.conf

USER orca
WORKDIR /home/orca
ENV PATH=/home/orca/.local/bin:/usr/local/bin:/usr/bin:/bin

# Shims sit where each agent would install itself, so Orca detects them as the agents. /home/orca is a
# volume, so scripts/update-vm.sh copies them there.
COPY lib/sandbox.sh /usr/local/lib/orca-shim/sandbox.sh
COPY --chmod=755 shims/ /usr/local/lib/orca-shim/bin/

# Smoke test. bwrap userns check is non-fatal (some builders block it); re-test inside the VM.
RUN command -v orca-ide bwrap podman jq gh \
 && bwrap --version \
 && (bwrap --unshare-user --ro-bind / / true && echo "bwrap userns OK" || echo "bwrap userns unavailable at build time")

CMD ["orca-ide", "serve", "--bind", "0.0.0.0", "--port", "6768"]

# Notes
# - Start the server in the VM: orca-ide serve --bind 0.0.0.0 --port 6768 --pairing-address <addr>
#   Then: orca-ide account add --agent claude ; orca-ide account add --agent codex
# - Pin Orca: --build-arg ORCA_VERSION=<x.y.z> --build-arg ORCA_SHA256=<sum>
