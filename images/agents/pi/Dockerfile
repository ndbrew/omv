# pi image: only the agent's files, which the shim mounts at /opt/agent/pi over the project's
# environment image. pi needs Node >= 22.19, so it brings its own; npm is left out.
FROM node:22-bookworm-slim AS build
ARG PI_VERSION=latest
RUN npm install -g --prefix /out --ignore-scripts "@earendil-works/pi-coding-agent@$PI_VERSION" \
 && cp /usr/local/bin/node /out/bin/node \
 && HOME=/tmp/smoke /out/bin/node /out/bin/pi --version

FROM scratch
COPY --from=build /out/ /
