# Sourced by the agent shims. Runs an agent in a bubblewrap sandbox whose filesystem is that agent's
# image, with its config and the workspace mounted from the VM.
#
#   sandbox_init <image>         start the sandbox arguments from the image's root filesystem, or from
#                                the <image>--<environment> variant if one is selected
#   bind_config_dir <dir>        mount a VM directory read-write, creating it; empty is ignored
#   sandbox_exec <agent> [arg..] mount the workspace and run /usr/local/bin/<agent>
#
# Shims append anything else they need to the args array before sandbox_exec.

sandbox_die() {
  echo "${0##*/} shim: $1" >&2
  exit 127
}

# Sets image_env to the selected environment, or empty for the agent's base image. SANDBOX_IMAGE wins
# over .sandbox-image at the top of the workspace.
select_image_env() {
  local top file
  image_env=${SANDBOX_IMAGE:-}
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
  root=${AGENT_ROOTFS_DIR:-/opt/rootfs}/$1${image_env:+--$image_env}
  [ -d "$root/usr" ] || sandbox_die "no root filesystem at $root"

  args=(--unshare-user --unshare-pid --unshare-ipc --unshare-uts --die-with-parent)

  # The image's top-level entries, read-only. / itself stays a tmpfs so any host path can be mounted.
  for entry in "$root"/*; do
    top=/${entry##*/}
    case "$top" in /dev|/proc|/tmp|/home) continue ;; esac
    if [ -L "$entry" ]; then args+=(--symlink "$(readlink "$entry")" "$top")
    else args+=(--ro-bind "$entry" "$top"); fi
  done
  args+=(--dev /dev --proc /proc --tmpfs /tmp --dir "$HOME"
         --ro-bind-try /etc/resolv.conf /etc/resolv.conf
         # fd 8 and 9 are opened by sandbox_exec.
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

sandbox_exec() {
  local agent=$1 cwd common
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

  # bwrap does not apply an image's ENV, so PATH is set here and other variables in the shims.
  args+=(--setenv PATH /usr/local/bin:/usr/bin:/bin)

  exec bwrap "${args[@]}" -- "/usr/local/bin/$agent" "$@" \
    8< <(grep -vi microsandbox /etc/hosts) 9</dev/null
}
