# Environment for working on this repository, on top of the default one.
#   docker build --build-arg BASE=<registry>/omv-sandbox -t <registry>/omv-toolchain images/omv-toolchain
ARG BASE

# msb, to boot test VMs from the sandbox (needs OMV_ENABLE_MSB=1). It looks for libkrunfw in ../lib.
FROM debian:trixie-slim AS msb
ARG MSB_VERSION=0.8.7
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl \
    && rm -rf /var/lib/apt/lists/*
RUN set -eux; \
    base=https://github.com/superradcompany/microsandbox/releases/download/v${MSB_VERSION}; \
    f=microsandbox-linux-$(uname -m).tar.gz; \
    mkdir -p /tmp/msb /out/bin /out/lib; cd /tmp/msb; \
    curl -fsSLO "$base/$f"; curl -fsSLO "$base/checksums.sha256"; \
    sha256sum --check --ignore-missing checksums.sha256; \
    tar -xzf "$f"; \
    install -m 755 msb /out/bin/msb; \
    cp libkrunfw.so.*.*.* /out/lib/

FROM ${BASE}
RUN apt-get update && apt-get install -y --no-install-recommends jq ripgrep shellcheck \
    && rm -rf /var/lib/apt/lists/*
COPY --from=msb /out/ /usr/local/
RUN msb --version
