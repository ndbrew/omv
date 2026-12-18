# Orca microsandbox image: Orca server + claude, codex, pi + bubblewrap, all running as user "orca".
# Minimal base (no node image). Untested build; see notes at the bottom.
FROM debian:bookworm-slim

ARG ORCA_VERSION=latest
# Optional pin. If empty, the checksum file published next to the tarball is used (weaker).
ARG ORCA_SHA256=""

ENV DEBIAN_FRONTEND=noninteractive

# curl/tar/xz: installers (pi's installer may fetch a standalone Node and needs tar + xz).
# bubblewrap/python3/procps: used by the claude bwrap shim. git/openssh-client: worktrees.
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates curl tar gzip xz-utils git openssh-client \
      bubblewrap python3 procps ripgrep jq less \
    && rm -rf /var/lib/apt/lists/*

# Orca server-only tarball for this architecture -> /opt/orca-server, linked into PATH globally.
# The Linux binary is `orca-ide` (not `orca`: GNOME's screen reader owns that name).
RUN set -eux; \
    arch=$(uname -m | sed 's/x86_64/x64/; s/aarch64/arm64/'); \
    if [ "$ORCA_VERSION" = latest ]; then base=https://github.com/stablyai/orca/releases/latest/download; \
    else base=https://github.com/stablyai/orca/releases/download/v${ORCA_VERSION}; fi; \
    f=orca-server-linux-$arch.tar.gz; \
    cd /tmp; curl -fsSLO "$base/$f"; \
    if [ -n "$ORCA_SHA256" ]; then echo "$ORCA_SHA256  $f" | sha256sum -c -; \
    else curl -fsSLO "$base/orca-server-sha256sums.txt"; sha256sum --check --ignore-missing orca-server-sha256sums.txt; fi; \
    mkdir -p /opt/orca-server; \
    tar -xzf "$f" -C /opt/orca-server --strip-components=1; \
    ln -s /opt/orca-server/bin/orca-ide /usr/local/bin/orca-ide; \
    rm -f /tmp/orca-server*

RUN useradd -m -u 1000 -s /bin/bash orca

USER orca
WORKDIR /home/orca
ENV HOME=/home/orca \
    PATH=/home/orca/.local/bin:/usr/local/bin:/usr/bin:/bin \
    CLAUDE_BIN=/home/orca/.local/bin/claude \
    HOST_CLAUDE=/home/orca/.claude

# Each agent's own install script, run as orca.
RUN curl -fsSL https://claude.ai/install.sh | bash
RUN curl -fsSL https://chatgpt.com/codex/install.sh | sh
# pi's installer needs Node >= 22.19 + npm; if missing it fetches a standalone Node into ~/.local/share/pi-node.
#RUN curl -fsSL https://pi.dev/install.sh | sh

RUN mkdir -p /home/orca/.claude /home/orca/.codex

# Smoke test: fail the build if anything is missing from PATH. bwrap userns check is non-fatal
# (some builders block it); re-test inside the VM.
RUN command -v orca-ide claude codex bwrap \
 && claude --version && codex --version && bwrap --version \
 && (bwrap --unshare-user --ro-bind / / true && echo "bwrap userns OK" || echo "bwrap userns unavailable at build time")

CMD ["orca-ide", "serve", "--bind", "0.0.0.0", "--port", "6768"]

# Notes
# - Start the server in the VM: orca-ide serve --bind 0.0.0.0 --port 6768 --pairing-address <addr>
#   Then: orca-ide account add --agent claude ; orca-ide account add --agent codex
# - Pin Orca: --build-arg ORCA_VERSION=<x.y.z> --build-arg ORCA_SHA256=<sum>
# - Agents live under /home/orca/.local and /home/orca/.pi. The claude shim's sandbox binds only /usr
#   plus the claude binary, so codex and pi (and pi's Node) are not visible inside it unless the shim
#   adds --ro-bind for them.
