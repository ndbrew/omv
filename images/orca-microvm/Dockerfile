# Orca microVM image: Orca server + bubblewrap. Agents are not installed on this filesystem; each
# agent runs through a bwrap shim from its own image (../agents), which is not part of this one.
# Untested build.
FROM debian:bookworm-slim AS orca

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

FROM debian:bookworm-slim

# git/openssh-client: Orca's repos and worktrees.
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates bubblewrap git openssh-client \
    && rm -rf /var/lib/apt/lists/*

COPY --from=orca /opt/orca-server /opt/orca-server
# The Linux binary is `orca-ide` (not `orca`: GNOME's screen reader owns that name).
RUN ln -s /opt/orca-server/bin/orca-ide /usr/local/bin/orca-ide

RUN useradd -m -u 1000 -s /bin/bash orca
# Agent images are kept separate: scripts/update-vm.sh copies them to /opt/rootfs/<agent>.

USER orca
WORKDIR /home/orca
ENV PATH=/home/orca/.local/bin:/usr/local/bin:/usr/bin:/bin

# Shims sit where each agent would install itself, so Orca detects them as the agents. /home/orca is a
# volume, so scripts/update-vm.sh copies them there.
COPY lib/sandbox.sh /usr/local/lib/orca-shim/sandbox.sh
COPY --chmod=755 shims/ /usr/local/lib/orca-shim/bin/

# Smoke test. bwrap userns check is non-fatal (some builders block it); re-test inside the VM.
RUN command -v orca-ide bwrap \
 && bwrap --version \
 && (bwrap --unshare-user --ro-bind / / true && echo "bwrap userns OK" || echo "bwrap userns unavailable at build time")

CMD ["orca-ide", "serve", "--bind", "0.0.0.0", "--port", "6768"]

# Notes
# - Start the server in the VM: orca-ide serve --bind 0.0.0.0 --port 6768 --pairing-address <addr>
#   Then: orca-ide account add --agent claude ; orca-ide account add --agent codex
# - Pin Orca: --build-arg ORCA_VERSION=<x.y.z> --build-arg ORCA_SHA256=<sum>
