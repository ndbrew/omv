# 0001: omv updates follow a channel and only move forward

Date: 2027-01-02
Status: accepted

## Context
omv and its microVM image need a way to update. A newer image may migrate the home directory, and an older image cannot safely use that home. Development builds from main and releases are both wanted.

## Decision
- `omv update` without a VM name updates the omv binary. `omv update <vm>` updates a VM's image.
- There are two channels, chosen by a flag: `stable` follows releases, `dev` follows main.
- Updates only move forward. No command takes a version to install.
- A channel can be switched at any time, but nothing older than what is installed is installed. After `dev`, `stable` takes effect at the first release at least as new as the current build.
- Dev and stable builds are therefore numbered from one increasing `major.minor.build` sequence on main.
- The image channel follows the binary's channel.

## Alternatives rejected
- A flag to choose a version (on update or create): little need, and it can pair an old image with a newer home volume.
- Installing an older release when switching from dev to stable: going back is unsafe after migrations.
- Forbidding the switch from dev to stable: waiting for the next release is enough.

## Consequences
- After switching to stable there may be nothing to install until the next release.
- There is no rollback by choosing an older version.
- Releases are assumed to be cut from main; release branches with backports would also need a commit ancestry check.
- Publishing binaries and versioned images (#24) is needed first.

## Related
#6, #24, #25, #54, PR #47
