# Codex base image: the agent and what it needs to run. Add tools in images built FROM this.
FROM debian:bookworm-slim AS build
ARG CODEX_VERSION=latest
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl \
    && rm -rf /var/lib/apt/lists/*
# Copy out the whole release directory (codex plus its bundled helpers).
RUN mkdir -p /tmp/home \
 && curl -fsSL -o /tmp/install.sh https://chatgpt.com/codex/install.sh \
 && HOME=/tmp/home CODEX_HOME=/tmp/codex-home CODEX_INSTALL_DIR=/tmp/bin \
    CODEX_RELEASE="$CODEX_VERSION" CODEX_NON_INTERACTIVE=1 sh /tmp/install.sh \
 && cp -a "$(readlink -f /tmp/codex-home/packages/standalone/current)" /tmp/codex

FROM debian:bookworm-slim
# curl: Orca's status hooks.
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl \
    && rm -rf /var/lib/apt/lists/*
COPY --from=build /tmp/codex /opt/codex
RUN ln -s /opt/codex/bin/codex /usr/local/bin/codex \
 && HOME=/tmp/smoke codex --version && rm -rf /tmp/smoke
CMD ["codex"]
