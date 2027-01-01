# shellcheck shell=bash
# Runs as orca inside the omv image, with the agent and environment images loaded. See test.sh.
set -euo pipefail

shims=/usr/local/lib/orca-shim/bin

fail() {
  echo "FAIL: $1" >&2
  exit 1
}

# A worktree, as Orca makes them.
cd "$HOME"
git init -q repo
git -C repo -c user.name=ci -c user.email=ci@localhost commit -q --allow-empty -m init
git -C repo worktree add -q "$HOME/wt"
cd "$HOME/wt"

for agent in claude codex pi; do
  "$shims/$agent" --version || fail "$agent shim"
done

# The claude shim, running a shell in place of the agent.
sed 's|^sandbox_exec .*|sandbox_exec /bin/bash "$@"|' "$shims/claude" > /tmp/probe
sandbox() {
  bash /tmp/probe -euc "$1"
}

echo "-- filesystem"
sandbox '
  ! touch /etc/x 2>/dev/null || exit 1
  ! touch /x 2>/dev/null || exit 1
  touch "$HOME/h" /tmp/t ws-file
  claude --version
  ! command -v orca' || fail "default sandbox"
[ -f ws-file ] || fail "workspace not mounted from the VM"
[ ! -e "$HOME/h" ] || fail "\$HOME is not private to the sandbox"
sandbox '! touch "$HOME/repo/.git/hooks/x" 2>/dev/null' || fail "git hooks are writable"
OMV_SANDBOX_TMPFS_SIZE=10M sandbox '! head -c 20M /dev/zero > "$HOME/big" 2>/dev/null' ||
  fail "no size limit on \$HOME"

echo "-- GitHub"
OMV_SANDBOX_IMAGE=localhost/omv-toolchain GH_TOKEN=ci-placeholder sandbox 'gh --version; test "$(gh auth token)" = ci-placeholder' ||
  fail "gh or GH_TOKEN in the sandbox"

echo "-- image configuration"
mkdir /tmp/meta
cat > /tmp/meta/Containerfile <<'IMAGE'
FROM localhost/omv-sandbox
ENV FOO="a b=c"
LABEL devcontainer.metadata="[{\"containerEnv\":{\"FROM_META\":\"yes\"}},{\"remoteEnv\":{\"PATH\":\"/custom/bin:\${containerEnv:PATH}\"}}]"
IMAGE
podman --log-level=error build -q -t localhost/meta /tmp/meta >/dev/null
OMV_SANDBOX_IMAGE=localhost/meta sandbox '
  test "$FOO" = "a b=c"
  test "$FROM_META" = yes
  case "$PATH" in /custom/bin:*/usr/bin*) ;; *) exit 1 ;; esac' || fail "image environment"

echo "-- public devcontainer image, pulled by the shim"
OMV_SANDBOX_IMAGE=mcr.microsoft.com/devcontainers/base:bookworm sandbox '
  git --version
  curl -fsS -o /dev/null https://github.com
  /opt/agent/claude/bin/claude --version' || fail "devcontainer image"

if OMV_SANDBOX_IMAGE=invalid.invalid/none:1 sandbox true 2>/dev/null; then
  fail "a missing image did not stop the shim"
fi

echo "-- building images"
mkdir build
printf '%s\n' 'FROM docker.io/library/debian:trixie-slim' 'RUN useradd -m u && chown u /etc/hostname' > build/Containerfile
# --pid=host: CI runs this in a Docker container, where the kernel refuses a build step its own /proc.
OMV_SANDBOX_IMAGE=localhost/omv-toolchain sandbox 'podman build --pid=host -q -t localhost/built build' ||
  fail "image build"

echo "-- Orca CLI"
orca-ide serve --bind 127.0.0.1 --port 6768 --pairing-address localhost > /tmp/orca.log 2>&1 &
server=$!
for _ in $(seq 60); do
  orca-ide status 2>/dev/null | grep -q 'runtimeReachable: true' && break
  sleep 1
done
OMV_ENABLE_ORCA_CLI=1 sandbox 'orca status | grep "runtimeReachable: true"' ||
  { cat /tmp/orca.log; fail "Orca CLI in the sandbox"; }
OMV_ENABLE_ORCA_CLI=1 sandbox 'bash -lc "orca-ide status" | grep "runtimeReachable: true"' ||
  fail "Orca CLI in a login shell"
kill "$server"
