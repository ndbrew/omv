// The bwrap on PATH in Codex sessions, which Codex runs to sandbox each command. It starts the one that comes
// with Codex without the capabilities that the shim gives the agent for building images: bwrap refuses to run
// with any unless it is root. This only takes privileges away.
//
// It still has those capabilities when it starts, before Codex's sandbox exists, so nothing from the
// environment image or the workspace may run in it. Hence a static binary: no shell, PATH or shared libraries.
#include <linux/capability.h>
#include <stdio.h>
#include <sys/prctl.h>
#include <sys/syscall.h>
#include <unistd.h>

#define BWRAP "/opt/agent/codex/codex-resources/bwrap"

int main(int argc, char **argv) {
  struct __user_cap_header_struct header = {.version = _LINUX_CAPABILITY_VERSION_3};
  struct __user_cap_data_struct none[_LINUX_CAPABILITY_U32S_3] = {0};

  (void)argc;
  if (prctl(PR_CAP_AMBIENT, PR_CAP_AMBIENT_CLEAR_ALL, 0, 0, 0) != 0 || syscall(SYS_capset, &header, none) != 0) {
    perror("codex-bwrap: dropping capabilities");
    return 126;
  }
  execv(BWRAP, argv);
  perror("codex-bwrap: " BWRAP);
  return 127;
}
