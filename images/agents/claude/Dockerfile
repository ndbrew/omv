# Claude Code image: only the agent's files, which the shim mounts at /opt/agent/claude over the
# project's environment image.
FROM debian:bookworm-slim AS build
ARG CLAUDE_VERSION=latest
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl \
    && rm -rf /var/lib/apt/lists/*
# The installer only installs under $HOME, so copy the resulting binary out.
RUN curl -fsSL -o /tmp/install.sh https://claude.ai/install.sh \
 && HOME=/tmp/home bash /tmp/install.sh "$CLAUDE_VERSION" \
 && mkdir -p /out/bin \
 && cp "$(readlink -f /tmp/home/.local/bin/claude)" /out/bin/claude \
 && HOME=/tmp/smoke /out/bin/claude --version

FROM scratch
COPY --from=build /out/ /
