# Default environment: the root filesystem agents get when OMV_SANDBOX_IMAGE is unset. Any glibc image
# with git, curl and CA certificates works in its place.
FROM debian:trixie-slim
# curl: Orca's status hooks. gh: GitHub, with the GH_TOKEN secret.
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl gh git openssh-client \
    && rm -rf /var/lib/apt/lists/*
