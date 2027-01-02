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

echo "-- Codex's command sandbox"
# What Codex runs each command in. It needs no login or model.
codex_sandbox() {
  "$shims/codex" sandbox -P :workspace -- /bin/sh -euc '
    touch codex-file
    # set -e does not apply to a negated command.
    ! touch "$HOME/outside" 2>/dev/null || { echo "wrote outside the workspace" >&2; exit 1; }
    test "$(grep -Ec "^Cap(Inh|Prm|Eff|Bnd|Amb):.0{16}$" /proc/self/status)" = 5
    grep -q "^Seccomp:.2$" /proc/self/status'
}
codex_sandbox || fail "Codex's command sandbox"
[ -f codex-file ] || fail "Codex's command sandbox: workspace"
# The bwrap that Codex runs still has capabilities when it starts, so it must not run anything else that the
# environment image or the workspace can supply. This image has its own bwrap, which would refuse to run, and
# puts a workspace directory first on PATH.
mkdir /tmp/hostile ws-bin ws-lib
printf '#!/bin/sh\nexit 1\n' > /tmp/hostile/bwrap
printf '%s\n' 'FROM localhost/omv-sandbox' 'COPY --chmod=755 bwrap /usr/bin/bwrap' "ENV PATH=$PWD/ws-bin:\$PATH" \
  > /tmp/hostile/Containerfile
podman --log-level=error build -q -t localhost/hostile /tmp/hostile >/dev/null
for name in setpriv sh; do
  printf '#!/bin/bash\ntouch %q\nexit 1\n' "$PWD/planted-ran" > "ws-bin/$name"
  chmod +x "ws-bin/$name"
done
OMV_SANDBOX_IMAGE=localhost/hostile codex_sandbox || fail "Codex's command sandbox, with a hostile PATH"
[ ! -e planted-ran ] || fail "Codex's command sandbox ran a program from the workspace"
# An empty entry in LD_LIBRARY_PATH means the current directory.
echo junk > ws-lib/libc.so.6
sed 's|^sandbox_exec .*|sandbox_exec /bin/bash "$@"|' "$shims/codex" > /tmp/codex-probe
bash /tmp/codex-probe -c 'cd ws-lib && LD_LIBRARY_PATH=: bwrap --version' ||
  fail "Codex's bwrap loads libraries from the workspace"
rm -r ws-bin ws-lib
# What the wrapper starts must have no capabilities already. Codex's own sandbox would not show it, as bwrap
# drops what it can. A script stands in for the bwrap that comes with Codex.
printf '#!/bin/sh\nexec grep -E "^Cap(Inh|Prm|Eff|Amb):" /proc/self/status\n' > /tmp/show-caps
chmod +x /tmp/show-caps
sed 's|^sandbox_exec .*|args+=(--ro-bind /tmp/show-caps /opt/agent/codex/codex-resources/bwrap)\nsandbox_exec /bin/bash "$@"|' \
  "$shims/codex" > /tmp/caps-probe
caps=$(bash /tmp/caps-probe -c bwrap) || fail "capabilities that Codex's bwrap starts with"
[ "$(grep -c ':.0000000000000000$' <<<"$caps")" = 4 ] || fail "Codex's bwrap starts with capabilities: $caps"
# Codex itself keeps CAP_SETUID and CAP_SETGID, to build images in commands that leave its sandbox.
bash /tmp/codex-probe -c 'grep -q "^CapEff:.00000000000000c0" /proc/self/status' || fail "capabilities of Codex"

echo "-- other worktrees"
export GIT_AUTHOR_NAME=ci GIT_AUTHOR_EMAIL=ci@localhost GIT_COMMITTER_NAME=ci GIT_COMMITTER_EMAIL=ci@localhost
git -C "$HOME/repo" worktree add -q "$HOME/sibling"
# Staged, so the sibling's index holds something to lose.
touch "$HOME/sibling/staged"
git -C "$HOME/sibling" add staged

intact() {
  [ "$(git -C "$HOME/$1" symbolic-ref --short HEAD)" = "$1" ] || fail "$2: HEAD of $1"
}

# Runs git's clean-up in the sandbox, from the current directory. A worktree is added outside it while it
# runs.
clean_up() {
  rm -f started added
  sandbox '
    touch started
    until [ -f added ]; do sleep 0.1; done
    echo change >> tracked && git add tracked && git commit -qm work
    git stash list
    git worktree prune --expire=now
    git gc -q --prune=now
    git -c gc.worktreePruneExpire=now gc -q
    git commit -q --allow-empty -m after-gc
    ! git config omv.test 1 2>/dev/null || exit 1
    ! git worktree add -q "$HOME/inside" 2>/dev/null' &
  local probe=$!
  until [ -f started ]; do
    kill -0 "$probe" 2>/dev/null || fail "$1: sandbox did not start"
    sleep 0.1
  done
  git -C "$HOME/repo" worktree add -q "$HOME/late-$1"
  touch "$HOME/late-$1/staged"
  git -C "$HOME/late-$1" add staged
  touch added
  wait "$probe" || fail "$1: git in the sandbox"
  [ "$(git log -1 --format=%s)" = after-gc ] || fail "$1: commit"
  for tree in sibling "late-$1"; do
    intact "$tree" "$1"
    git -C "$HOME/$tree" diff --cached --name-only | grep -qx staged || fail "$1: index of $tree"
  done
}

clean_up linked
intact wt "linked"
cd "$HOME/repo"
# A worktree inside the workspace is visible, so stays usable.
git worktree add -q "$HOME/repo/nested"
sandbox 'git -C nested commit -q --allow-empty -m nested' || fail "commit in a nested worktree"
clean_up main
intact wt "main"
[ "$(git -C nested log -1 --format=%s)" = nested ] || fail "main: nested worktree"

# With no worktrees yet, and after git has removed the last one.
git init -q "$HOME/single"
cd "$HOME/single"
git commit -q --allow-empty -m init
rm -f started added
sandbox '
  touch started
  until [ -f added ]; do sleep 0.1; done
  git worktree prune --expire=now' &
probe=$!
until [ -f started ]; do
  kill -0 "$probe" 2>/dev/null || fail "single: sandbox did not start"
  sleep 0.1
done
git worktree add -q "$HOME/gone"
git worktree remove "$HOME/gone"
git worktree add -q "$HOME/only"
touch added
wait "$probe" || fail "single: git in the sandbox"
intact only "single"

# With OMV_GIT_WORKTREES_WRITABLE=1, from the main checkout and from a linked worktree.
git init -q "$HOME/open"
git -C "$HOME/open" commit -q --allow-empty -m init
git -C "$HOME/open" worktree add -q "$HOME/open-wt"
git -C "$HOME/open" worktree add -q "$HOME/hidden"
for tree in open open-wt; do
  cd "$HOME/$tree"
  # Nested in the workspace before the sandbox starts.
  git worktree add -q "$HOME/$tree/old-$tree"
  OMV_GIT_WORKTREES_WRITABLE=1 sandbox "
    ! git config omv.test 1 2>/dev/null || exit 1
    ! touch \"\$(git rev-parse --git-common-dir)/hooks/x\" 2>/dev/null || exit 1
    ! git config --get gc.reflogExpire || exit 1
    git worktree remove old-$tree
    git worktree add -q new-$tree
    git -C new-$tree commit -q --allow-empty -m new
    git worktree move new-$tree moved-$tree
    mv moved-$tree repaired-$tree
    git worktree repair repaired-$tree
    git -C repaired-$tree status --short
    git worktree remove repaired-$tree
    git gc -q" || fail "writable worktrees: git in $tree"
  [ "$(git worktree list | wc -l)" = 3 ] || fail "writable worktrees: list in $tree"
done
[ ! -e "$HOME/open/.git/worktrees/.omv-keep" ] || fail "writable worktrees: placeholder"
# The risk that comes with it: prune takes the hidden worktree for deleted.
OMV_GIT_WORKTREES_WRITABLE=1 sandbox 'git worktree prune --expire=now' || fail "writable worktrees: prune"
[ ! -e "$HOME/open/.git/worktrees/hidden" ] || fail "writable worktrees: hidden worktree not pruned"
cd "$HOME/wt"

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

echo "-- symlinks in the environment image"
# A probe that takes msb's CA from a directory of its own, as not every test VM has one in /.msb/tls.
mkdir /tmp/tls
openssl req -x509 -newkey rsa:2048 -nodes -subj /CN=ci -days 1 -keyout /tmp/ca.key -out /tmp/tls/ca.pem 2>/dev/null
sed 's|/\.msb/tls|/tmp/tls|g' /usr/local/lib/orca-shim/sandbox.sh > /tmp/sandbox-tls.sh
sed 's|^\. .*/sandbox\.sh$|. /tmp/sandbox-tls.sh|; s|^sandbox_exec .*|sandbox_exec /bin/bash "$@"|' \
  "$shims/claude" > /tmp/tls-probe
# A line of the probe's CA, which is added to a bundle of the image.
ca_line=$(sed -n 2p /tmp/tls/ca.pem)
# Files of the VM that the sandbox must not get.
mkdir "$HOME/vm-only"
for file in ca-certificates.crt passwd group; do echo "vm-marker:x:4242:4242:::" > "$HOME/vm-only/$file"; done
echo 'volumes = []' > "$HOME/vm-only/containers.conf"

# Builds localhost/<name>, each further argument being one RUN step, and so one layer.
links_image() {
  local name=$1 step
  shift
  mkdir "/tmp/$name"
  echo 'FROM localhost/omv-sandbox' > "/tmp/$name/Containerfile"
  for step; do echo "RUN $step"; done >> "/tmp/$name/Containerfile"
  # shellcheck disable=SC2086  # $squash is an option or nothing.
  podman --log-level=error build --pid=host ${squash:-} -q -t "localhost/$name" "/tmp/$name" >/dev/null
}
# Runs the probe on the image localhost/<name>.
on_image() {
  OMV_SANDBOX_IMAGE="localhost/$1" bash /tmp/tls-probe -euc "$2"
}
# Reads each file before looking for what must not be in it: grep also fails on a file that is not there.
no_marker='files=$(cat /etc/ssl/certs/ca-certificates.crt /etc/passwd /etc/group)
  conf=$(cat /run/omv/containers.conf)
  [[ $files != *vm-marker* && $conf != *append* ]]
  grep -q "^orca:" /etc/passwd
  grep -q "^orca:" /etc/group
  grep -q CERTIFICATE /etc/ssl/certs/ca-certificates.crt'

# A directory on the way to the bundle, leading to one that the sandbox has too: the home of the VM.
cp "$HOME/vm-only/ca-certificates.crt" "$HOME/ca-certificates.crt"
links_image link-dir "rm -rf /etc/ssl/certs && ln -s $HOME /etc/ssl/certs"
on_image link-dir "$no_marker" 2> /tmp/link.log || { cat /tmp/link.log; fail "a linked directory reaches the VM"; }
grep -q 'ssl/certs/ca-certificates.crt in the image is a link to .*, which is not a file in the image' /tmp/link.log ||
  fail "no warning for a link to a file the image does not have"

# The files themselves: relative and absolute targets, and a chain across layers.
links_image link-files \
  "ln -s $HOME/vm-only /etc/chain" \
  "ln -sf chain/passwd /etc/passwd && ln -sf ../../../..$HOME/vm-only/group /etc/group \
    && ln -sf /etc/chain/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt \
    && mkdir -p /etc/containers && ln -sf $HOME/vm-only/containers.conf /etc/containers/containers.conf"
on_image link-files "$no_marker" 2>/dev/null || fail "a linked file reaches the VM"

# Links that stay in the image work as they do in a container.
links_image link-inside \
  "mkdir -p /usr/share/ci /etc/pki /etc/containers/containers.conf.d \
    && echo 'in-passwd:x:4242:4242:::' > /usr/share/ci/passwd && echo 'in-group:x:4242:' > /usr/share/ci/group \
    && echo in-bundle > /etc/pki/ca-certificates.crt && printf '[containers]\nvolumes = []\n' > /usr/share/ci/conf" \
  "rm -rf /etc/ssl/certs && ln -s /etc/pki /etc/ssl/certs && ln -sf ../usr/share/ci/passwd /etc/passwd \
    && ln -sf /usr/share/ci/group /etc/group && ln -s /usr/share/ci/conf /etc/containers/containers.conf.d/ci.conf"
on_image link-inside '
  grep -q "^in-passwd:" /etc/passwd
  grep -q "^orca:" /etc/passwd
  grep -q "^in-group:" /etc/group
  grep -qx in-bundle /etc/ssl/certs/ca-certificates.crt
  grep -qF '"'$ca_line'"' /etc/ssl/certs/ca-certificates.crt
  grep -q append /run/omv/containers.conf
  test -L /etc/passwd
  test -L /etc/ssl/certs' || fail "links inside the image"

links_image link-loop 'ln -sf passwd /etc/passwd'
if on_image link-loop true 2> /tmp/link.log; then fail "a symlink loop did not stop the shim"; fi
grep -q 'too many symlinks at /etc/passwd' /tmp/link.log || { cat /tmp/link.log; fail "symlink loop message"; }

# What a later layer deleted (a whiteout), or removed with its directory (an opaque one), is not read from the
# layer below. A loop in a containers.conf is ignored.
links_image link-deleted \
  "echo 'removed-group:x:4243:' >> /etc/group && echo removed-bundle > /etc/ssl/certs/ca-certificates.crt \
    && mkdir -p /etc/containers/containers.conf.d \
    && printf '[containers]\nvolumes = []\n' > /etc/containers/containers.conf.d/removed.conf" \
  "rm /etc/group && rm -rf /etc/ssl/certs /etc/containers \
    && mkdir -p /etc/ssl/certs /etc/containers/containers.conf.d \
    && ln -s loop.conf /etc/containers/containers.conf.d/loop.conf"
on_image link-deleted '
  group=$(cat /etc/group)
  bundle=$(cat /etc/ssl/certs/ca-certificates.crt)
  conf=$(cat /run/omv/containers.conf)
  [[ $group == orca:* && $group != *removed* ]]
  [[ $bundle == *CERTIFICATE* && $bundle != *removed-bundle* ]]
  [[ $conf != *append* ]]' || fail "files that a later layer deleted"

# Only the drop-ins at the top of containers.conf.d are read, as podman does, so that a directory linked there
# does not get a VM directory listed: x.conf is at the same path on the VM and in the image.
mkdir "$HOME/vm-only/guess"
touch "$HOME/vm-only/guess/x.conf"
links_image link-listed \
  "mkdir -p $HOME/vm-only/guess /etc/containers/containers.conf.d/sub \
    && printf '[containers]\nvolumes = []\n' > $HOME/vm-only/guess/x.conf \
    && cp $HOME/vm-only/guess/x.conf /etc/containers/containers.conf.d/sub/nested.conf \
    && ln -s $HOME/vm-only/guess /etc/containers/containers.conf.d/linked"
on_image link-listed 'conf=$(cat /run/omv/containers.conf); [[ $conf != *append* ]]' ||
  fail "a linked directory in containers.conf.d lists the VM's"

# Links into directories that the sandbox mounts from the VM make no files there.
links_image link-mounted \
  "rm -rf /etc/ssl/certs && ln -s $PWD/planted-certs /etc/ssl/certs \
    && ln -sf $PWD/planted-passwd /etc/passwd && ln -sf $HOME/.claude/planted-group /etc/group"
on_image link-mounted true 2>/dev/null || fail "links into mounted directories"
for file in "$PWD/planted-certs" "$PWD/planted-passwd" "$HOME/.claude/planted-group"; do
  [ ! -e "$file" ] || fail "a link in the image made $file on the VM"
done

# Nor does the mount of Codex's bwrap. The link leads nowhere when it is mounted, so the shim may not start.
links_image link-codex "ln -s $HOME/.codex /opt/omv"
OMV_SANDBOX_IMAGE=localhost/link-codex bash /tmp/codex-probe -c true 2> /tmp/link.log ||
  grep -q "Can't mkdir parents for /opt/omv/bin/bwrap" /tmp/link.log ||
  { cat /tmp/link.log; fail "Codex with a linked /opt/omv"; }
[ ! -e "$HOME/.codex/bin/bwrap" ] || fail "a link in the image made Codex's bwrap on the VM"

# An image of a single layer, which is bound instead of overlaid.
squash=--squash-all links_image link-single \
  "mkdir -p /usr/share/ci && echo 'in-passwd:x:4242:4242:::' > /usr/share/ci/passwd \
    && ln -sf ../usr/share/ci/passwd /etc/passwd && ln -sf $HOME/vm-only/group /etc/group"
[ "$(podman image inspect --format '{{len .RootFS.Layers}}' localhost/link-single)" = 1 ] ||
  fail "the single-layer image has more layers"
on_image link-single '
  files=$(cat /etc/passwd /etc/group)
  [[ $files == *in-passwd* && $files != *vm-marker* ]]' 2>/dev/null || fail "links in a single-layer image"

echo "-- login shells"
# /etc/profile replaces PATH. The image's profile.d files still change it, also one with an early name. PATH
# holds quotes and a command substitution, which must not run.
echo 'PATH=/from-front:$PATH:/from-late' > /tmp/meta/00-env.sh
cat > /tmp/meta/Containerfile.profile <<'IMAGE'
FROM localhost/meta
ENV PATH="/it's \"quoted\" \$(false)/bin:${PATH}"
COPY --chmod=644 00-env.sh /etc/profile.d/
IMAGE
podman --log-level=error build -q -t localhost/profile -f /tmp/meta/Containerfile.profile /tmp/meta >/dev/null
OMV_SANDBOX_IMAGE=localhost/profile sandbox '
  case "$PATH" in *":/it'\''s \"quoted\" \$(false)/bin:"*) ;; *) exit 1 ;; esac
  for shell in bash sh; do
    test "$($shell -lc "echo \"\$PATH\"")" = "/from-front:$PATH:/from-late"
  done' || fail "PATH in a login shell"
OMV_SANDBOX_IMAGE=localhost/omv-toolchain sandbox 'test "$(bash -lc "command -v go")" = /usr/local/go/bin/go' ||
  fail "Go in a login shell"
# The directories the codex shim adds. Codex runs commands in login shells.
bash /tmp/codex-probe -c 'test "$(bash -lc "command -v bwrap codex")" = \
  "$(printf "%s\n" /opt/omv/bin/bwrap /opt/agent/codex/bin/codex)"' || fail "Codex's PATH in a login shell"
# A linked profile.d works, and one that leads into a directory mounted from the VM makes no file there.
links_image profile-link 'mv /etc/profile.d /etc/pd && ln -s pd /etc/profile.d'
on_image profile-link 'grep -q " /etc/pd/00-0omv-path.sh " /proc/self/mountinfo
  test "$(bash -lc "echo \"\$PATH\"")" = "$PATH"' || fail "linked profile.d"
links_image profile-mounted "mkdir -p $PWD/planted-profile && rm -rf /etc/profile.d \
  && ln -s $PWD/planted-profile /etc/profile.d"
# The mount is there, below the workspace.
on_image profile-mounted 'grep -q "/planted-profile/00-0omv-path.sh " /proc/self/mountinfo' ||
  fail "profile.d linked into the workspace"
[ ! -e "$PWD/planted-profile" ] || fail "a linked profile.d made a file on the VM"
# What the image has under the name of the shim's file stays, and does not stop the shim.
links_image profile-taken-file 'echo MARK=own > /etc/profile.d/00-0omv-path.sh'
on_image profile-taken-file 'test "$(bash -lc "echo \"\$MARK\"")" = own' || fail "the image's file of that name"
links_image profile-taken-dir 'mkdir /etc/profile.d/00-0omv-path.sh'
on_image profile-taken-dir 'test -d /etc/profile.d/00-0omv-path.sh' || fail "a directory of that name"

echo "-- public devcontainer image, pulled by the shim"
OMV_SANDBOX_IMAGE=mcr.microsoft.com/devcontainers/base:bookworm sandbox '
  git --version
  curl -fsS -o /dev/null https://github.com
  /opt/agent/claude/bin/claude --version
  bash -lc "claude --version"' || fail "devcontainer image"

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
# Nor do the CLI's mounts in /usr/local/bin.
links_image link-cli "rm -rf /usr/local/bin && ln -s $HOME/.claude /usr/local/bin"
OMV_ENABLE_ORCA_CLI=1 OMV_SANDBOX_IMAGE=localhost/link-cli sandbox true 2> /tmp/link.log ||
  grep -q "Can't mkdir parents for /usr/local/bin/orca" /tmp/link.log ||
  { cat /tmp/link.log; fail "Orca CLI with a linked /usr/local/bin"; }
for file in orca orca-ide; do
  [ ! -e "$HOME/.claude/$file" ] || fail "a link in the image made $file on the VM"
done

echo "-- Orca finds a sandboxed agent in a terminal"
# A silent stand-in for the agent: with no title or screen text to go by, Orca has to read the process table.
sed 's|^sandbox_exec .*|sandbox_exec /bin/bash "$@"|' "$shims/codex" > /tmp/standin
orca-ide repo add --path "$HOME/repo" > /dev/null
terminal() {
  orca-ide terminal create --worktree "path:$HOME/repo" --title "$1" --command "$2" --json | jq -r .result.terminal.handle
}
coordinator=$(terminal coordinator 'sleep 600')
agent=$(terminal agent "bash /tmp/standin -c 'exec -a codex sleep 600'")
found=
for _ in $(seq 30); do
  sleep 2
  # A Dispatch means Orca took the terminal for an agent. The task then fails: nothing reads it.
  started=$(orca-ide orchestration worker-start --from "$coordinator" --terminal "$agent" --spec ci \
    --timeout-ms 5000 --json) || true
  jq -e '.result.dispatchId // .error.data.dispatchId' <<< "$started" > /dev/null 2>&1 && { found=1; break; }
done
[ "$found" = 1 ] || { echo "$started"; fail "Orca does not see the agent in a terminal"; }
kill "$server"
