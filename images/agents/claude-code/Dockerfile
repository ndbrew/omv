# Claude Code base image: the agent and what it needs to run. Add tools in images built FROM this.
FROM debian:bookworm-slim AS build
ARG CLAUDE_VERSION=latest
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl \
    && rm -rf /var/lib/apt/lists/*
# The installer only installs under $HOME, so copy the resulting binary out.
RUN curl -fsSL -o /tmp/install.sh https://claude.ai/install.sh \
 && HOME=/tmp/home bash /tmp/install.sh "$CLAUDE_VERSION" \
 && cp "$(readlink -f /tmp/home/.local/bin/claude)" /tmp/claude

FROM debian:bookworm-slim
# curl: Orca's status hooks.
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl \
    && rm -rf /var/lib/apt/lists/*
COPY --from=build /tmp/claude /usr/local/bin/claude
# The image is the unit of versioning; no self-update.
ENV DISABLE_AUTOUPDATER=1
RUN HOME=/tmp/smoke claude --version && rm -rf /tmp/smoke
CMD ["claude"]
