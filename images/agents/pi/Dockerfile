# pi base image: the agent and what it needs to run. Add tools in images built FROM this.
# pi needs Node >= 22.19. The node image is only a source for the build; the result is plain Debian.
FROM node:22-bookworm-slim AS build
ARG PI_VERSION=latest
RUN npm install -g --prefix /opt/pi --ignore-scripts "@earendil-works/pi-coding-agent@$PI_VERSION"

FROM debian:bookworm-slim
# curl: Orca's status hooks.
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl \
    && rm -rf /var/lib/apt/lists/*
# npm is left out, so installing pi packages at runtime needs an image that adds it.
COPY --from=build /usr/local/bin/node /usr/local/bin/node
COPY --from=build /opt/pi /opt/pi
RUN ln -s /opt/pi/bin/pi /usr/local/bin/pi \
 && HOME=/tmp/smoke pi --version && rm -rf /tmp/smoke
CMD ["pi"]
