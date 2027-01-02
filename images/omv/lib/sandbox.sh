# shellcheck shell=bash
# Sourced by the agent shims. Runs an agent in a bubblewrap sandbox. The root filesystem is the project's
# environment image and the agent's own image is mounted at /opt/agent/<agent>, with its config and the
# workspace mounted from the VM. The Orca CLI is left out unless OMV_ENABLE_ORCA_CLI=1: with it, the
# sandbox is not a security boundary. /dev/kvm is left out unless OMV_ENABLE_MSB=1. The git data of other
# worktrees is read-only unless OMV_GIT_WORKTREES_WRITABLE=1.
#
#   sandbox_init <agent>         start the sandbox arguments from the two images
#   bind_config_dir <dir>        mount a VM directory read-write, creating it; empty is ignored
#   sandbox_exec <cmd> [arg..]   mount the workspace and Orca's files, run the command
#
# Shims append anything else they need to the args array before sandbox_exec, and may set path_prefix to
# directories, each ending in a colon, to put first on PATH.
#
#   OMV_IMAGE_REGISTRY      registry of the agent and default images, default ghcr.io/ndbrew
#   OMV_SANDBOX_IMAGE       environment image, default $OMV_IMAGE_REGISTRY/omv-sandbox:$OMV_IMAGE_TAG
#   OMV_SANDBOX_PULL=1      pull the environment image again, for a tag that has moved
#   OMV_SANDBOX_TMPFS_SIZE  size limit of each of $HOME, /tmp, /run and /var, held in memory; default 1G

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

# Building images needs more than one user ID. Puts a user namespace holding the VM user and a range of
# subordinate IDs on fd 6, for bwrap to use. Only newuidmap, outside the sandbox, can create it.
build_userns() {
  local holder
  coproc NS { exec unshare --user --map-current-user --map-auto -- sh -c "echo; read -r _"; }
  # NS_PID is unset as soon as the holder exits, so copy it.
  holder=$NS_PID
  read -r _ <&"${NS[0]}" || sandbox_die "no subordinate IDs for $(id -un): the VM needs them to build images"
  exec 6< "/proc/$holder/ns/user"
  echo >&"${NS[1]}"
  wait "$holder"
}

sandbox_init() {
  local agent=$1 registry tag ref layer layers
  registry=${OMV_IMAGE_REGISTRY:-ghcr.io/ndbrew}
  tag=${OMV_IMAGE_TAG:-latest}
  tmpfs_size=$(numfmt --from=iec "${OMV_SANDBOX_TMPFS_SIZE:-1G}") || sandbox_die "invalid OMV_SANDBOX_TMPFS_SIZE"
  build_userns
  path_prefix=
  # Only the two capabilities needed to hand IDs on to build containers. CAP_SYS_ADMIN would let the agent
  # undo the read-only mounts.
  args=(--userns 6 --cap-add CAP_SETUID --cap-add CAP_SETGID
        --unshare-pid --unshare-ipc --unshare-uts --die-with-parent)

  # The environment image as /. Writes go to a layer in memory, so that mount points can be created;
  # sandbox_exec then makes / read-only.
  ref=${OMV_SANDBOX_IMAGE:-$registry/omv-sandbox:$tag}
  image_layers "$ref" "${OMV_SANDBOX_PULL:-}"
  for layer in "${layers[@]}"; do args+=(--overlay-src "$layer"); done
  args+=(--tmp-overlay /)
  env_layers=("${layers[@]}")
  apply_image_env "$ref"
  agent_bin=/opt/agent/$agent/bin

  # $HOME comes before anything mounted inside it.
  args+=(--dev /dev --proc /proc
         --size "$tmpfs_size" --tmpfs /tmp
         --size "$tmpfs_size" --tmpfs "$HOME")

  # The agent's files. bwrap needs two layers for a read-only overlay, so a single one is bound.
  image_layers "$registry/omv-agent-$agent:$tag"
  if [ "${#layers[@]}" = 1 ]; then
    args+=(--ro-bind "${layers[0]}" "/opt/agent/$agent")
  else
    for layer in "${layers[@]}"; do args+=(--overlay-src "$layer"); done
    args+=(--ro-overlay "/opt/agent/$agent")
  fi

  args+=(--ro-bind-try /etc/resolv.conf /etc/resolv.conf
         # fd 8 and 9, and 5 and 7 below, are opened by sandbox_exec.
         --ro-bind-data 8 /etc/hosts
         # The kernel command line names the hypervisor. Show it empty.
         --ro-bind-data 9 /proc/cmdline)

  # The files written into the image come before any directory of the VM is mounted writable: the image's
  # links, at them or on the way, may lead to where one goes, and bwrap would create the file on the VM.
  bind_users
  bind_secret_ca
  bind_login_path
  # For the same reason, and a shim's own mounts at paths of the image go right after sandbox_init.
  bind_orca_cli
}

# Git outside the sandbox runs what hooks and config name, so keep those read-only, along with the
# pointer files that say where to find them.
#
# The checkouts of other worktrees are hidden, so git in the sandbox takes those worktrees for deleted, and
# prune or gc would delete their HEAD and index. Keep $common/worktrees read-only, which also covers the
# ones added later, except for worktrees whose checkout is in the workspace.
#
# OMV_GIT_WORKTREES_WRITABLE=1 gives that up, so that git can add, remove, move and repair worktrees. Only
# the pointer files of the workspace's own worktree stay read-only: a mounted file cannot be removed or
# replaced, which would break those commands for any other.
protect_git() {
  local common=$1 workspace=$2 writable=${OMV_GIT_WORKTREES_WRITABLE:-} checkouts='*' path admin link count
  mkdir -p "$common/hooks"
  for path in "$common/hooks" "$common/config" "$common/config.worktree"; do
    args+=(--ro-bind-try "$path" "$path")
  done
  if [ "$writable" = 1 ]; then
    checkouts=.git
  else
    # The directory must exist to be mounted. Git removes it with the last worktree, which would drop the
    # mount, so leave an entry in it: git ignores one without a gitdir, and does not prune a locked one.
    mkdir -p "$common/worktrees/.omv-keep"
    : >> "$common/worktrees/.omv-keep/locked"
    args+=(--ro-bind "$common/worktrees" "$common/worktrees")
  fi

  for admin in "$common"/worktrees/*; do
    [ -f "$admin/gitdir" ] || continue
    # The path of the checkout's .git file, which may be relative to the entry.
    link=$(< "$admin/gitdir")
    [[ "$link" == /* ]] || link=$admin/$link
    # shellcheck disable=SC2053  # $checkouts is a pattern.
    [ -f "$link" ] && [[ "$(realpath "$link")" == "$workspace"/$checkouts ]] || continue
    args+=(--bind "$admin" "$admin")
    for path in "$admin"/{commondir,gitdir,config.worktree}; do
      args+=(--ro-bind-try "$path" "$path")
    done
  done

  [ "$writable" != 1 ] || return 0
  # gc expires the reflogs of every worktree, and fails on the read-only ones. Leave expiry to git outside.
  count=${GIT_CONFIG_COUNT:-0}
  args+=(--setenv "GIT_CONFIG_KEY_$count" gc.reflogExpire --setenv "GIT_CONFIG_VALUE_$count" never
         --setenv "GIT_CONFIG_KEY_$((count + 1))" gc.reflogExpireUnreachable
         --setenv "GIT_CONFIG_VALUE_$((count + 1))" never
         --setenv GIT_CONFIG_COUNT "$((count + 2))")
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
# credentials. Sets orca_path to the CLI's directory, if it is mounted. Adds the mounts at paths of the image
# to args, and sets orca_args to the rest, for sandbox_exec, so that they stay above what is mounted before them.
bind_orca_cli() {
  local data=${ORCA_USER_DATA_PATH:-$HOME/.config/orca} socket path
  orca_path='' orca_args=()
  [ "${OMV_ENABLE_ORCA_CLI:-}" = 1 ] || return 0
  [ -f "$data/orca-runtime.json" ] || return 0

  # The socket and token change when the server restarts; a running agent keeps the old ones.
  socket=$(grep -o '"endpoint": *"/[^"]*\.sock"' "$data/orca-runtime.json" | head -n 1 | cut -d '"' -f 4) || true
  [ -S "$socket" ] || return 0

  args+=(--ro-bind-try /opt/orca-server /opt/orca-server)
  for path in "$data/orca-runtime.json" "$socket" "$data/cli"; do
    orca_args+=(--ro-bind-try "$path" "$path")
  done
  # Also in /usr/local/bin: a login shell resets PATH from /etc/profile, which drops the CLI's directory.
  for path in orca orca-ide; do
    args+=(--ro-bind-try "$data/cli/bin/$path" "/usr/local/bin/$path")
  done
  orca_args+=(--setenv ORCA_USER_DATA_PATH "$data")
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

# msb installs extra CAs in the VM, which the environment image does not have: ca.pem when it intercepts TLS
# (with secrets), host-cas.pem with --trust-host-cas, as for a test VM booted where TLS is intercepted. Adds
# them to the image's bundle, or uses the VM's if the image has none where Debian keeps it. Only ca.pem sets
# variables and reaches containers: with host-cas.pem alone, the image's own CA settings stay.
bind_secret_ca() {
  local ca=/.msb/tls/ca.pem bundle=/etc/ssl/certs/ca-certificates.crt certs fd file node_ca
  local -a cas=()
  for file in "$ca" /.msb/tls/host-cas.pem; do
    [ ! -f "$file" ] || cas+=("$file")
  done
  [ "${#cas[@]}" != 0 ] || return 0
  image_file "$bundle"
  certs=$image_content
  if [ -n "$certs" ]; then certs+=$'\n'$(cat "${cas[@]}"); else certs=$(cat "$bundle"); fi
  exec {fd}<<< "$certs"
  for file in "${cas[@]}"; do args+=(--ro-bind "$file" "$file"); done
  # bwrap does not mount onto a symlink, so mount where the image's path leads.
  args+=(--ro-bind-data "$fd" "$image_dest")
  [ -f "$ca" ] || return 0
  # Node adds this file to its own roots.
  node_ca=$ca
  [ "${#cas[@]}" = 1 ] || node_ca=$bundle
  # As msb sets them in the VM; an image's ENV must not point them elsewhere.
  args+=(--setenv NODE_EXTRA_CA_CERTS "$node_ca" --setenv SSL_CERT_FILE "$bundle"
         --setenv REQUESTS_CA_BUNDLE "$bundle" --setenv CURL_CA_BUNDLE "$bundle")
  bind_container_ca "$ca"
}

# Gives msb's CA to containers and build steps that podman and buildah run in the sandbox. It is mounted
# alone, under the name OpenSSL looks it up by: curl, OpenSSL and Go find it there, and what is mounted is not
# saved in the image being built. The bundle cannot be mounted instead, as update-ca-certificates replaces
# it. Only containers.conf volumes reach build steps: its env does not, and build --env is saved in the image.
bind_container_ca() {
  local ca=$1 hash fd append=
  hash=$(openssl x509 -noout -subject_hash -in "$ca") || return 0
  # The override replaces the image's volumes unless it says to append. Only say so where there are some:
  # Podman 4.5 to 4.7 read the override but cannot parse this, and then every command fails.
  ! image_sets_volumes || append=', {append=true}'
  exec {fd}<<< "[containers]"$'\n'"volumes = [\"$ca:/etc/ssl/certs/$hash.0:ro\"$append]"
  args+=(--ro-bind-data "$fd" /run/omv/containers.conf --setenv CONTAINERS_CONF_OVERRIDE /run/omv/containers.conf)
}

# Whether a containers.conf of the environment image sets volumes.
image_sets_volumes() {
  local found
  found=$(in_image find_volumes) || sandbox_die "could not read the containers.conf of the environment image"
  [ -n "$found" ]
}

# Reads a file of the environment image. Sets image_dest to the path it leads to, which is where to mount over
# it, and image_content to the file's contents, which are empty if there is no file.
image_file() {
  image_dest=
  { IFS= read -r -d '' image_dest && image_content=$(cat); } \
    < <(in_image read_file "$1" "${0##*/}") || true
  wait "$!" && [ -n "$image_dest" ] || sandbox_die "could not read $1 of the environment image"
}

# Runs one of the functions below with the environment image mounted at /mnt, as it is at / in the sandbox.
# The image can put a symlink at any path, and on the VM it would lead to the VM's files, so nothing opens a
# path of the image without resolve_in_image.
in_image() {
  local layer mount=()
  # bwrap needs two layers for a read-only overlay, so a single one is bound.
  if [ "${#env_layers[@]}" = 1 ]; then
    mount=(--ro-bind "${env_layers[0]}" /mnt)
  else
    for layer in "${env_layers[@]}"; do mount+=(--overlay-src "$layer"); done
    mount+=(--ro-overlay /mnt)
  fi
  bwrap --ro-bind / / "${mount[@]}" --die-with-parent -- \
    bash -euc "$(declare -f resolve_in_image read_file find_volumes new_file_path); \"\$@\"" in_image "$@"
}

# Sets resolved to where a path leads in the image mounted at /mnt, following symlinks as a container does:
# absolute targets start from the image's root, and .. does not go above it. The result has no symlinks, and
# need not exist. Sets links to the number followed, and fails if there are too many.
resolve_in_image() {
  local todo=$1 part target
  resolved='' links=0
  while [ -n "$todo" ]; do
    part=${todo%%/*}
    if [[ "$todo" == */* ]]; then todo=${todo#*/}; else todo=; fi
    case "$part" in
      '' | .) ;;
      ..) resolved=${resolved%/*} ;;
      *)
        if [ -L "/mnt$resolved/$part" ]; then
          links=$((links + 1))
          [ "$links" -le 40 ] || return 1
          # The x keeps newlines at the end of the target.
          target=$(readlink -n -- "/mnt$resolved/$part" && echo x)
          target=${target%x}
          [[ "$target" != /* ]] || resolved=
          todo=$target${todo:+/$todo}
        else
          resolved+=/$part
        fi
        ;;
    esac
  done
}

# For image_file: the resolved path, ending in a NUL, then the contents if it is a file.
read_file() {
  local path=$1 shim=$2 resolved links
  resolve_in_image "$path" || { echo "$shim shim: too many symlinks at $path in the image" >&2; return 1; }
  if [ -f "/mnt$resolved" ]; then
    printf '%s\0' "$resolved"
    cat "/mnt$resolved"
  else
    [ "$links" = 0 ] ||
      echo "$shim shim: $path in the image is a link to ${resolved:-/}, which is not a file in the image" >&2
    printf '%s\0' "${resolved:-/}"
  fi
}

# For bind_login_path: prints the path for a new file in a directory of the image. Fails if there is no such
# directory, or it has something of that name. The whole path is printed, so that a command substitution cannot
# strip newlines from the end of the directory's name.
new_file_path() {
  local resolved links file
  resolve_in_image "$1" && [ -d "/mnt$resolved" ] || return 1
  file=$resolved/$2
  [ ! -e "/mnt$file" ] && [ ! -L "/mnt$file" ] && printf %s "$file"
}

# For image_sets_volumes: prints a line if the image's containers.conf, or a drop-in, sets volumes.
find_volumes() {
  local path resolved links file dropins
  # As podman reads a drop-in directory: every *.conf in it, and nothing in its subdirectories. Listing deeper
  # would go through a link to a directory, into the VM.
  shopt -s nullglob dotglob
  for path in /{etc,usr/share}/containers/containers.conf{,.d}; do
    resolve_in_image "$path" || continue
    dropins=("/mnt$resolved")
    [ ! -d "/mnt$resolved" ] || dropins=("/mnt$resolved"/*.conf)
    for file in "${dropins[@]}"; do
      resolve_in_image "${file#/mnt}" || continue
      [ -f "/mnt$resolved" ] && grep -qsE '^[[:space:]]*volumes[[:space:]]*=' "/mnt$resolved" || continue
      echo yes
      return
    done
  done
}

# The user and ID files that the shim writes into the image, and the empty directories they may lead to.
bind_users() {
  local uid user ids passwd_dest group_dest
  uid=$(id -u) user=$(id -un)
  # Every ID in the namespace (0 to 65535, from useradd's range) but the user's own, which build containers
  # see as root.
  ids=$(printf "%s:1:%s\n%s:%s:%s" "$user" "$((uid - 1))" "$user" "$((uid + 1))" "$((65535 - uid))")
  # Empty and writable, in memory. Nothing of the VM's /sys is needed: crun only needs a filesystem at
  # /sys/fs/cgroup. Before the files below, as the image's links may lead here.
  args+=(--size "$tmpfs_size" --tmpfs /run --size "$tmpfs_size" --tmpfs /var --dir /var/tmp --tmpfs /sys/fs/cgroup)
  image_file /etc/passwd
  passwd_dest=$image_dest
  exec {passwd}< <(
    [ -z "$image_content" ] || grep -v "^[^:]*:[^:]*:$uid:" <<< "$image_content" || true
    echo "$user:x:$uid:$uid::$HOME:/bin/sh")
  image_file /etc/group
  exec {group}< <(
    [ -z "$image_content" ] || grep -v "^[^:]*:[^:]*:$uid:" <<< "$image_content" || true
    echo "$user:x:$uid:")
  group_dest=$image_dest
  exec {subuid}<<< "$ids"
  exec {subgid}<<< "$ids"
  args+=(--ro-bind-data "$passwd" "$passwd_dest" --ro-bind-data "$group" "$group_dest"
         --ro-bind-data "$subuid" /etc/subuid --ro-bind-data "$subgid" /etc/subgid)
}

# What podman and buildah need to build images inside the sandbox; they come from its image. Images and
# build cache are kept on the VM and shared by every agent, so agents can change each other's images.
bind_build() {
  local store=/var/lib/omv-images/build uid
  uid=$(id -u)
  # storage/tmp: where the image's containers.conf keeps large downloads, off the in-memory /var/tmp.
  mkdir -p "$store/storage/tmp"
  args+=(--perms 0700 --dir "/run/user/$uid" --setenv XDG_RUNTIME_DIR "/run/user/$uid"
         --bind "$store" "$HOME/.local/share/containers")
}

# A login shell runs /etc/profile, which replaces PATH. Adds a file to the image's profile.d that sets it again,
# which sandbox_exec writes to fd 5. Its name sorts early, so that the image's files there run after it and
# find PATH as other shells do.
bind_login_path() {
  local file
  file=$(in_image new_file_path /etc/profile.d 00-0omv-path.sh) || return 0
  args+=(--perms 0644 --ro-bind-data 5 "$file")
}

sandbox_exec() {
  local command=$1 cwd common path quote="'\\''"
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
        protect_git "$common" "$cwd"
        # In a worktree, .git is a file pointing into the main repository.
        [ ! -f "$cwd/.git" ] || args+=(--ro-bind "$cwd/.git" "$cwd/.git")
      fi
      ;;
  esac

  bind_orca_hooks
  args+=("${orca_args[@]}")
  bind_msb
  bind_build
  # Orca's hooks report the agent's PID, which the server would look up outside this PID namespace. They
  # leave it out when the boot ID is empty. msb needs the real one, so with it that PID is reported.
  [ "${OMV_ENABLE_MSB:-}" = 1 ] || args+=(--ro-bind-data 7 /proc/sys/kernel/random/boot_id)
  # Skills installed for all agents.
  args+=(--ro-bind-try "$HOME/.agents" "$HOME/.agents")

  # The agent's directory goes last, so that the image's own tools (pi's node) win.
  path=${path_prefix}${orca_path}${image_path}:${agent_bin}
  args+=(--setenv PATH "$path")
  # After every mount, as mount points cannot be created in a read-only /.
  args+=(--remount-ro /)

  exec bwrap "${args[@]}" -- "$command" "$@" \
    5<<< "export PATH='${path//\'/$quote}'" 7</dev/null 8< <(grep -vi microsandbox /etc/hosts) 9</dev/null
}
