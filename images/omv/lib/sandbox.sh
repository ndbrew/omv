# shellcheck shell=bash
# Sourced by the agent shims. Runs an agent in a bubblewrap sandbox. The root filesystem is the project's
# environment image and the agent's own image is mounted at /opt/agent/<agent>, with its config and the
# workspace mounted from the VM. The Orca CLI is left out unless OMV_ENABLE_ORCA_CLI=1: with it, the
# sandbox is not a security boundary. /dev/kvm is left out unless OMV_ENABLE_MSB=1.
#
#   sandbox_init <agent>         start the sandbox arguments from the two images
#   bind_config_dir <dir>        mount a VM directory read-write, creating it; empty is ignored
#   sandbox_exec <cmd> [arg..]   mount the workspace and Orca's files, run the command
#
# Shims append anything else they need to the args array before sandbox_exec.
#
#   OMV_IMAGE_REGISTRY      registry of the agent and default images, default ghcr.io/ndbrew
#   OMV_SANDBOX_IMAGE       environment image, default $OMV_IMAGE_REGISTRY/omv-sandbox:$OMV_IMAGE_TAG
#   OMV_SANDBOX_PULL=1      pull the environment image again, for a tag that has moved
#   OMV_SANDBOX_TMPFS_SIZE  size limit of each of $HOME and /tmp, which are held in memory; default 1G

sandbox_die() {
  echo "${0##*/} shim: $1" >&2
  exit 127
}

podman_quiet() {
  podman --log-level=error "$@"
}

# Sets layers to the image's layer directories, bottom first, pulling the image if it is missing.
# A second argument of 1 pulls even if it is present.
image_layers() {
  local ref=$1 dirs
  [[ "$ref" =~ ^[A-Za-z0-9][A-Za-z0-9._/:@-]*$ ]] || sandbox_die "invalid image reference: $ref"
  if [ "${2:-}" = 1 ] || ! podman_quiet image exists "$ref"; then
    echo "${0##*/} shim: pulling $ref" >&2
    podman_quiet pull "$ref" >&2 || sandbox_die "could not pull $ref"
  fi
  dirs=$(podman_quiet image inspect "$ref" | jq -r '
    .[0].GraphDriver.Data | [.UpperDir] + ((.LowerDir // "") | split(":")) | reverse[] | select(. != null and . != "")') ||
    sandbox_die "could not read the layers of $ref"
  mapfile -t layers <<< "$dirs"
  [ -d "${layers[0]}" ] || sandbox_die "no layers for $ref"
}

# bwrap does not apply an image's configuration, so set its ENV, and the variables a devcontainer image
# records in its metadata label. Sets image_path to the image's PATH.
apply_image_env() {
  local ref=$1 name value
  image_path=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
  while IFS= read -r -d '' name && IFS= read -r -d '' value; do
    case "$name" in
      HOME) ;;
      PATH) image_path=$value ;;
      *) args+=(--setenv "$name" "$value") ;;
    esac
  done < <(podman_quiet image inspect "$ref" | jq -j '
    .[0].Config as $c
    | (($c.Env // []) | map(capture("^(?<key>[^=]+)=(?<value>(.|\n)*)$")) | from_entries) as $env
    | (($c.Labels // {})["devcontainer.metadata"] // "[]" | fromjson | if type == "array" then . else [.] end) as $meta
    | reduce ($meta[] | (.containerEnv, .remoteEnv) | select(. != null) | to_entries[] | select(.value != null)) as $e
        ($env; . as $now | .[$e.key] = ($e.value | gsub("\\$\\{containerEnv:(?<n>[^}:]+)(:[^}]*)?\\}"; $now[.n] // "")))
    | to_entries[] | "\(.key)\u0000\(.value)\u0000"')
}

sandbox_init() {
  local agent=$1 registry tag ref layer layers size
  registry=${OMV_IMAGE_REGISTRY:-ghcr.io/ndbrew}
  tag=${OMV_IMAGE_TAG:-latest}
  size=$(numfmt --from=iec "${OMV_SANDBOX_TMPFS_SIZE:-1G}") || sandbox_die "invalid OMV_SANDBOX_TMPFS_SIZE"
  args=(--unshare-user --unshare-pid --unshare-ipc --unshare-uts --die-with-parent)

  # The environment image as /. Writes go to a layer in memory, so that mount points can be created;
  # sandbox_exec then makes / read-only.
  ref=${OMV_SANDBOX_IMAGE:-$registry/omv-sandbox:$tag}
  image_layers "$ref" "${OMV_SANDBOX_PULL:-}"
  for layer in "${layers[@]}"; do args+=(--overlay-src "$layer"); done
  args+=(--tmp-overlay /)
  apply_image_env "$ref"
  agent_bin=/opt/agent/$agent/bin

  # $HOME comes before anything mounted inside it.
  args+=(--dev /dev --proc /proc
         --size "$size" --tmpfs /tmp
         --size "$size" --tmpfs "$HOME")

  # The agent's files. bwrap needs two layers for a read-only overlay, so a single one is bound.
  image_layers "$registry/omv-agent-$agent:$tag"
  if [ "${#layers[@]}" = 1 ]; then
    args+=(--ro-bind "${layers[0]}" "/opt/agent/$agent")
  else
    for layer in "${layers[@]}"; do args+=(--overlay-src "$layer"); done
    args+=(--ro-overlay "/opt/agent/$agent")
  fi

  args+=(--ro-bind-try /etc/resolv.conf /etc/resolv.conf
         # fd 8 and 9, and 7 below, are opened by sandbox_exec.
         --ro-bind-data 8 /etc/hosts
         # The kernel command line names the hypervisor. Show it empty.
         --ro-bind-data 9 /proc/cmdline)
}

# Git outside the sandbox runs what hooks and config name, so keep those read-only, along with the
# pointer files that say where to find them.
protect_git() {
  local common=$1 path
  mkdir -p "$common/hooks"
  for path in "$common/hooks" "$common/config" "$common/config.worktree" \
    "$common"/worktrees/*/{commondir,gitdir,config.worktree}; do
    args+=(--ro-bind-try "$path" "$path")
  done
}

# Config, sessions and credentials live on the VM so Orca can read and manage them.
bind_config_dir() {
  [ -n "$1" ] || return 0
  mkdir -p "$1"
  args+=(--bind "$1" "$1")
}

# Agent status hooks: always mounted, so Orca can show what a sandboxed agent is doing. Read-only,
# because hooks outside the sandbox run or read these files. The rest of agent-hooks stays private to
# the sandbox for the same reason.
bind_orca_hooks() {
  local data=${ORCA_USER_DATA_PATH:-$HOME/.config/orca} path
  for path in "$HOME/.orca/agent-hooks" "$data/agent-hooks/endpoint.env" "$data/agent-hooks/endpoint.curl"; do
    args+=(--ro-bind-try "$path" "$path")
  done
}

# The Orca CLI, only with OMV_ENABLE_ORCA_CLI=1: its token lets the agent run commands outside the
# sandbox. Never mount the whole data directory: it holds the pairing keys and every account's
# credentials. Sets orca_path to the CLI's directory, if it is mounted.
bind_orca_cli() {
  local data=${ORCA_USER_DATA_PATH:-$HOME/.config/orca} socket path
  orca_path=
  [ "${OMV_ENABLE_ORCA_CLI:-}" = 1 ] || return 0
  [ -f "$data/orca-runtime.json" ] || return 0

  # The socket and token change when the server restarts; a running agent keeps the old ones.
  socket=$(grep -o '"endpoint": *"/[^"]*\.sock"' "$data/orca-runtime.json" | head -n 1 | cut -d '"' -f 4) || true
  [ -S "$socket" ] || return 0

  for path in /opt/orca-server "$data/orca-runtime.json" "$socket" "$data/cli"; do
    args+=(--ro-bind-try "$path" "$path")
  done
  args+=(--setenv ORCA_USER_DATA_PATH "$data")
  orca_path=$data/cli/bin:
}

# What msb needs to run nested microVMs from inside the sandbox, only with OMV_ENABLE_MSB=1: it exposes the
# VM's KVM device. msb itself comes from the sandbox's image. Sandboxes it starts see only what this sandbox
# sees, and stop when the agent exits. MSB_HOME (images and sandbox state) is writable and shared by every
# agent that has this enabled.
bind_msb() {
  local home=${MSB_HOME:-$HOME/.microsandbox}
  [ "${OMV_ENABLE_MSB:-}" = 1 ] || return 0
  # msb refuses a home that others can write to.
  [ -d "$home" ] || mkdir -p -m 700 "$home"
  args+=(--bind "$home" "$home" --setenv MSB_HOME "$home")
  if [ -c /dev/kvm ]; then
    args+=(--dev-bind /dev/kvm /dev/kvm)
  else
    echo "${0##*/} shim: no /dev/kvm, so msb cannot start sandboxes (is nested virtualization on?)" >&2
  fi
}

sandbox_exec() {
  local command=$1 cwd common orca_path
  shift

  # Workspace, at the same path so session records match. Never mount / or all of $HOME.
  cwd=$(pwd -P)
  case "$HOME/" in
    "${cwd%/}"/*) args+=(--chdir "$HOME") ;;
    *)
      args+=(--bind "$cwd" "$cwd" --chdir "$cwd")
      # A worktree keeps its git data in the main repository, outside the workspace.
      if common=$(git rev-parse --path-format=absolute --git-common-dir 2>/dev/null); then
        args+=(--bind "$common" "$common")
        protect_git "$common"
        # In a worktree, .git is a file pointing into the main repository.
        [ ! -f "$cwd/.git" ] || args+=(--ro-bind "$cwd/.git" "$cwd/.git")
      fi
      ;;
  esac

  bind_orca_hooks
  bind_orca_cli
  bind_msb
  # Orca's hooks report the agent's PID, which the server would look up outside this PID namespace. They
  # leave it out when the boot ID is empty. msb needs the real one, so with it that PID is reported.
  [ "${OMV_ENABLE_MSB:-}" = 1 ] || args+=(--ro-bind-data 7 /proc/sys/kernel/random/boot_id)
  # Skills installed for all agents.
  args+=(--ro-bind-try "$HOME/.agents" "$HOME/.agents")

  # The agent's directory goes last, so that the image's own tools (pi's node) win.
  args+=(--setenv PATH "${orca_path}${image_path}:${agent_bin}")
  # After every mount, as mount points cannot be created in a read-only /.
  args+=(--remount-ro /)

  exec bwrap "${args[@]}" -- "$command" "$@" \
    7</dev/null 8< <(grep -vi microsandbox /etc/hosts) 9</dev/null
}
