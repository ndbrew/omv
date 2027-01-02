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

# Go, for the omv CLI. Debian's is older than the current release.
FROM debian:trixie-slim AS go
ARG GO_VERSION=1.27.5
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl \
    && rm -rf /var/lib/apt/lists/*
RUN set -eux; \
    f=go${GO_VERSION}.linux-$(dpkg --print-architecture).tar.gz; \
    cd /tmp; curl -fsSLO "https://dl.google.com/go/$f"; \
    echo "$(curl -fsSL "https://dl.google.com/go/$f.sha256")  $f" | sha256sum -c -; \
    mkdir /out; tar -xzf "$f" -C /out

# gh, for GitHub. Debian's 2.46.0 fails at `gh pr edit`: it asks for Projects (classic), which GitHub removed.
FROM debian:trixie-slim AS gh
ARG GH_VERSION=2.108.0
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl \
    && rm -rf /var/lib/apt/lists/*
RUN set -eux; \
    base=https://github.com/cli/cli/releases/download/v${GH_VERSION}; \
    d=gh_${GH_VERSION}_linux_$(dpkg --print-architecture); \
    cd /tmp; \
    curl -fsSLO "$base/$d.tar.gz"; curl -fsSLO "$base/gh_${GH_VERSION}_checksums.txt"; \
    sha256sum --check --ignore-missing "gh_${GH_VERSION}_checksums.txt"; \
    tar -xzf "$d.tar.gz"; \
    install -D -m 755 "$d/bin/gh" /out/bin/gh

FROM ${BASE}
# gcc, libc6-dev: the microsandbox Go SDK needs CGO. podman and the rest: building images.
RUN apt-get update && apt-get install -y --no-install-recommends \
      buildah crun gcc jq libc6-dev podman ripgrep shellcheck uidmap \
    && rm -rf /var/lib/apt/lists/*
COPY --from=msb /out/ /usr/local/
COPY --from=go /out/go /usr/local/go
# It uses the GH_TOKEN secret.
COPY --from=gh /out/ /usr/local/
# local: fail instead of downloading another toolchain for a newer go.mod.
ENV PATH=/usr/local/go/bin:$PATH \
    GOTOOLCHAIN=local
# The sandbox has no cgroups and shares the VM's network.
RUN mkdir -p /etc/containers \
 && printf '%s\n' '[containers]' 'netns = "host"' 'cgroups = "disabled"' '[engine]' 'cgroup_manager = "cgroupfs"' \
      'events_logger = "file"' 'image_copy_tmp_dir = "storage"' > /etc/containers/containers.conf \
 && printf '%s\n' 'unqualified-search-registries = ["docker.io"]' > /etc/containers/registries.conf
RUN msb --version && gh --version && go version && gcc --version && podman --version && buildah --version
