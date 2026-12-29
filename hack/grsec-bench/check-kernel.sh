#!/usr/bin/env bash
# Runs inside the test VM: proves which kernel is running and that it can run
# containers. Usage: check-kernel.sh grsec|control
set -uo pipefail
MODE="$1" fail=0
check() {
    local what="$1"; shift
    if "$@"; then echo "ok    $what"; else echo "FAIL  $what"; fail=1; fi
}
is_bench() { [[ "$(uname -r)" == *-bench* ]]; }
has_grsec() { sudo test -d /proc/sys/kernel/grsecurity; }
# PaX MPROTECT must refuse memory that is both writable and executable.
# Prints "denied" only for EPERM or EACCES, so another error proves nothing.
rwx_is() {
    [ "$(python3 -c 'import mmap
try:
    mmap.mmap(-1, 4096, prot=mmap.PROT_READ | mmap.PROT_WRITE | mmap.PROT_EXEC)
    print("allowed")
except PermissionError:
    print("denied")')" = "$1" ]
}
not() { ! "$@"; }
cgroup2() { [ "$(stat -fc %T /sys/fs/cgroup)" = cgroup2fs ]; }
container() { sudo docker run --rm mirror.gcr.io/library/busybox:1.37 true; }

uname -a
check "running the kernel the bench built" is_bench
if [ "$MODE" = grsec ]; then
    check "grsecurity is active" has_grsec
    check "PaX refuses writable and executable memory" rwx_is denied
else
    check "grsecurity is absent" not has_grsec
    check "writable and executable memory is allowed" rwx_is allowed
fi
check "cgroup v2 is mounted" cgroup2
check "Docker starts a container" container
exit "$fail"
