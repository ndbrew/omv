# Sourced by the agent shims. Runs an agent in a bubblewrap sandbox whose filesystem is that agent's
# image, with its config and the workspace mounted from the VM. The Orca CLI is left out unless
# OMS_ENABLE_ORCA_CLI=1: with it, the sandbox is not a security boundary. /dev/kvm is left out unless
# OMS_ENABLE_MSB=1.
#
#   sandbox_init <image>         start the sandbox arguments from the image's root filesystem, or from
#                                the <image>--<environment> variant if one is selected
#   bind_config_dir <dir>        mount a VM directory read-write, creating it; empty is ignored
#   sandbox_exec <agent> [arg..] mount the workspace and Orca's files, run /usr/local/bin/<agent>
#
# Shims append anything else they need to the args array before sandbox_exec.

sandbox_die() {
  echo "${0##*/} shim: $1" >&2
  exit 127
}

# Sets image_env to the selected environment, or empty for the agent's base image. OMS_SANDBOX_IMAGE wins
# over .sandbox-image at the top of the workspace.
select_image_env() {
  local top file
  image_env=${OMS_SANDBOX_IMAGE:-}
  if [ -z "$image_env" ]; then
    top=$(git rev-parse --show-toplevel 2>/dev/null) || top=$PWD
    file=$top/.sandbox-image
    # The agent can write this file: don't follow a link out of the workspace.
    [ ! -L "$file" ] || sandbox_die "$file must not be a symlink"
    [ -f "$file" ] || return 0
    read -r image_env < "$file" || true
    image_env=${image_env%$'\r'}
  fi
  # A name, never a path.
  [[ -z "$image_env" || "$image_env" =~ ^[a-z0-9][a-z0-9._-]*$ ]] || sandbox_die "invalid sandbox image name"
}

sandbox_init() {
  local root entry top image_env
  select_image_env
  # A selected image that is missing is an error, not a reason to fall back to the base image.
  root=${OMS_AGENT_ROOTFS_DIR:-/opt/rootfs}/$1${image_env:+--$image_env}
  [ -d "$root/usr" ] || sandbox_die "no root filesystem at $root"

  args=(--unshare-user --unshare-pid --unshare-ipc --unshare-uts --die-with-parent)

  # The image's top-level entries, read-only. / itself stays a tmpfs so any host path can be mounted.
  for entry in "$root"/*; do
    top=/${entry##*/}
    case "$top" in /dev|/proc|/tmp|/home|/opt) continue ;; esac
    if [ -L "$entry" ]; then args+=(--symlink "$(readlink "$entry")" "$top")
    else args+=(--ro-bind "$entry" "$top"); fi
  done
  # /opt is assembled entry by entry, so that the VM's Orca install can be mounted next to the image's.
  args+=(--dir /opt)
  for entry in "$root"/opt/*; do
    [ ! -e "$entry" ] || args+=(--ro-bind "$entry" "/opt/${entry##*/}")
  done
  args+=(--dev /dev --proc /proc --tmpfs /tmp --dir "$HOME"
         --ro-bind-try /etc/resolv.conf /etc/resolv.conf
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

# The Orca CLI, only with OMS_ENABLE_ORCA_CLI=1: its token lets the agent run commands outside the
# sandbox. Never mount the whole data directory: it holds the pairing keys and every account's
# credentials. Sets orca_path to the CLI's directory, if it is mounted.
bind_orca_cli() {
  local data=${ORCA_USER_DATA_PATH:-$HOME/.config/orca} socket path
  orca_path=
  [ "${OMS_ENABLE_ORCA_CLI:-}" = 1 ] || return 0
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

# What msb needs to run nested microVMs from inside the sandbox, only with OMS_ENABLE_MSB=1: it exposes the
# VM's KVM device. msb itself comes from the sandbox's image. Sandboxes it starts see only what this sandbox
# sees, and stop when the agent exits. MSB_HOME (images and sandbox state) is writable and shared by every
# agent that has this enabled.
bind_msb() {
  local home=${MSB_HOME:-$HOME/.microsandbox}
  [ "${OMS_ENABLE_MSB:-}" = 1 ] || return 0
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
  local agent=$1 cwd common orca_path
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
  [ "${OMS_ENABLE_MSB:-}" = 1 ] || args+=(--ro-bind-data 7 /proc/sys/kernel/random/boot_id)
  # Skills installed for all agents.
  args+=(--ro-bind-try "$HOME/.agents" "$HOME/.agents")

  # bwrap does not apply an image's ENV, so PATH is set here and other variables in the shims.
  args+=(--setenv PATH "${orca_path}/usr/local/bin:/usr/bin:/bin")

  exec bwrap "${args[@]}" -- "/usr/local/bin/$agent" "$@" \
    7</dev/null 8< <(grep -vi microsandbox /etc/hosts) 9</dev/null
}
