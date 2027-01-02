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

# s6-overlay, the VM's init. msb hands PID 1 to its /init.
FROM debian:trixie-slim AS s6

ARG S6_OVERLAY_VERSION=3.2.3.2
ARG S6_NOARCH_SHA256=5379750ed30a84bbd2e2dd74847ba6b5bd29cd0b2e3ea2ec58049b57eb2eda12
ARG S6_X86_64_SHA256=e6befcc96a437a3831386ecfc51808c5d3e939dc5fe3c02ae9284599e8aa2408
ARG S6_AARCH64_SHA256=b17f17a82e7a515c682a91edaf2ffdabb73f891981b6c1fd712115693a2f8b4c

RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl xz-utils \
    && rm -rf /var/lib/apt/lists/*

RUN set -eux; \
    arch=$(uname -m); \
    case $arch in x86_64) sum=$S6_X86_64_SHA256;; aarch64) sum=$S6_AARCH64_SHA256;; *) exit 1;; esac; \
    cd /tmp; base=https://github.com/just-containers/s6-overlay/releases/download/v${S6_OVERLAY_VERSION}; \
    curl -fsSLO "$base/s6-overlay-noarch.tar.xz"; curl -fsSLO "$base/s6-overlay-$arch.tar.xz"; \
    printf '%s  %s\n' "$S6_NOARCH_SHA256" s6-overlay-noarch.tar.xz "$sum" "s6-overlay-$arch.tar.xz" | sha256sum -c -; \
    mkdir /s6; \
    tar -C /s6 -Jxpf s6-overlay-noarch.tar.xz; tar -C /s6 -Jxpf "s6-overlay-$arch.tar.xz"

# gh, for Orca's GitHub features. Debian's 2.46.0 fails at `gh pr edit`, which Orca runs to change reviewers.
# Keep GH_VERSION the same as in images/omv-toolchain.
FROM debian:trixie-slim AS gh
ARG GH_VERSION=2.108.0
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl \
    && rm -rf /var/lib/apt/lists/*
RUN set -eux; \
    base=https://github.com/cli/cli/releases/download/v${GH_VERSION}; \
    d=gh_${GH_VERSION}_linux_$(dpkg --print-architecture); \
    cd /tmp; \
    curl -fsSLO "$base/$d.tar.gz"; curl -fsSLO "$base/gh_${GH_VERSION}_checksums.txt"; \
    sha256sum --check --ignore-missing "gh_${GH_VERSION}_checksums.txt"; \
    tar -xzf "$d.tar.gz"; \
    install -D -m 755 "$d/bin/gh" /out/bin/gh

# The bwrap that the codex shim puts on PATH; static, see the source.
FROM debian:trixie-slim AS codex-bwrap
RUN apt-get update && apt-get install -y --no-install-recommends gcc libc6-dev \
    && rm -rf /var/lib/apt/lists/*
COPY lib/codex-bwrap.c /tmp/
RUN gcc -static -s -O2 -Wall -Wextra -Werror -o /codex-bwrap /tmp/codex-bwrap.c

FROM debian:trixie-slim

# git/openssh-client: Orca's repos and worktrees. podman, jq: the shims' images.
# bubblewrap 0.11 or newer is needed for overlays. procps: Orca runs ps to tell which agent a terminal is running;
# without it, workers in terminals cannot be started or sent follow-ups.
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates bubblewrap git jq openssh-client podman procps uidmap \
    && rm -rf /var/lib/apt/lists/*

COPY --from=gh /out/ /usr/local/
COPY --from=orca /opt/orca-server /opt/orca-server
# The Linux binary is `orca-ide` (not `orca`: GNOME's screen reader owns that name).
RUN ln -s /opt/orca-server/bin/orca-ide /usr/local/bin/orca-ide

RUN useradd -m -u 1000 -s /bin/bash orca

# The VM's podman only stores images here; bwrap mounts their layers. The subordinate IDs that useradd gives
# orca let agents build images. The store is a disk volume: see scripts/update-vm.sh.
RUN mkdir -p /etc/containers /var/lib/omv-images && chown orca:orca /var/lib/omv-images \
 && printf '%s\n' '[storage]' 'driver = "overlay"' 'rootless_storage_path = "/var/lib/omv-images/storage"' \
      '[storage.options.overlay]' 'ignore_chown_errors = "true"' > /etc/containers/storage.conf \
 && printf '%s\n' '[engine]' 'image_copy_tmp_dir = "/var/lib/omv-images"' > /etc/containers/containers.conf

# s6-overlay's /init and what it needs, then omv's boot sequence.
COPY --from=s6 /s6/init /init
COPY --from=s6 /s6/command /command
COPY --from=s6 /s6/package /package
COPY --from=s6 /s6/etc /etc
COPY rootfs/etc /etc
COPY rootfs/usr /usr
# Unmount the volumes on shutdown.
RUN set -eux; f=/package/admin/s6-overlay/libexec/stage0; \
    sed -i '/^s6-linux-init-maker /a /usr/local/lib/omv/add-unmount "$basedir/run-image/service/.s6-svscan/finish"' "$f"; \
    grep -q '^/usr/local/lib/omv/add-unmount ' "$f"

USER orca
# Keep smoke tests in scripts/ci/test.sh. A read-only RUN can repeat WORKDIR's
# empty layer and trigger a race in msb pull --force (#46).
WORKDIR /home/orca
ENV PATH=/home/orca/.local/bin:/usr/local/bin:/usr/bin:/bin

# Shims sit where each agent would install itself, so Orca detects them as the agents. /home/orca is a
# volume, so they are copied there at boot.
COPY lib/sandbox.sh /usr/local/lib/orca-shim/sandbox.sh
COPY --from=codex-bwrap /codex-bwrap /usr/local/lib/orca-shim/codex-bwrap
COPY --chmod=755 shims/ /usr/local/lib/orca-shim/bin/

CMD ["orca-ide", "serve", "--bind", "0.0.0.0", "--port", "6768"]

# Notes
# - Boot the VM with `msb create --init /init`, which starts orca serve (see rootfs/etc/s6-overlay).
#   OMV_PAIRING_ADDRESS and OMV_ORCA_PORT configure it. Pair with: omv-pair
#   Then: orca-ide account add --agent claude ; orca-ide account add --agent codex
# - Pin Orca: --build-arg ORCA_VERSION=<x.y.z> --build-arg ORCA_SHA256=<sum>
