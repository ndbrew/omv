# Codex image: only the agent's files, which the shim mounts at /opt/agent/codex over the project's
# environment image.
FROM debian:bookworm-slim AS build
ARG CODEX_VERSION=latest
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl \
    && rm -rf /var/lib/apt/lists/*
# Copy out the whole release directory (codex plus its bundled helpers).
RUN mkdir -p /tmp/home \
 && curl -fsSL -o /tmp/install.sh https://chatgpt.com/codex/install.sh \
 && HOME=/tmp/home CODEX_HOME=/tmp/codex-home CODEX_INSTALL_DIR=/tmp/bin \
    CODEX_RELEASE="$CODEX_VERSION" CODEX_NON_INTERACTIVE=1 sh /tmp/install.sh \
 && cp -a "$(readlink -f /tmp/codex-home/packages/standalone/current)" /out \
 && HOME=/tmp/smoke /out/bin/codex --version

FROM scratch
COPY --from=build /out/ /
