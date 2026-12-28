#!/usr/bin/env bash
# Run Gameplane's end-to-end suite on grsecurity-patched kernels.
#
#   ./test.sh [--smoke] [--control] [--buckets "operator api-auth"] <patchfolder>
#
# For every grsecurity patch in <patchfolder> this builds the matching kernel
# inside a throwaway VM, boots a second VM on it, proves the patch is active,
# and runs the e2e buckets there. See README.md.
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO="$(cd "$HERE/../.." && pwd)"
CACHE="${BENCH_CACHE:-$HERE/.cache}"
CPUS="${BENCH_CPUS:-$(nproc)}"
MEM="${BENCH_MEM:-16G}"
DISK="${BENCH_DISK:-200G}"
ACCEL="${BENCH_ACCEL:-kvm}"
IMAGE_URL="https://cloud-images.ubuntu.com/noble/current"
IMAGE=noble-server-cloudimg-amd64.img
# Kubernetes documents 5.8 as the oldest kernel for cgroup v2, which kind needs.
MIN_KERNEL=5.8

SMOKE=0 CONTROL=0 BUCKETS="" PATCHES=""
die() { echo "error: $*" >&2; exit 2; }
say() { echo "[$(date +%H:%M:%S)] $*"; }
usage() { sed -n '2,8p' "$0" | sed 's/^# \{0,1\}//'; }

while [ $# -gt 0 ]; do
    case "$1" in
    --smoke) SMOKE=1 ;;
    --control) CONTROL=1 ;;
    --buckets) [ $# -ge 2 ] || die "--buckets needs a value"; BUCKETS="$2"; shift ;;
    -h | --help) usage; exit 0 ;;
    -*) die "unknown option $1" ;;
    *) [ -z "$PATCHES" ] || die "only one patch folder is accepted"; PATCHES="$1" ;;
    esac
    shift
done
[ -n "$PATCHES" ] || { usage >&2; exit 2; }
[ -d "$PATCHES" ] || die "no such folder: $PATCHES"
[ "$(uname -m)" = x86_64 ] || die "the bench only supports x86_64 hosts"
[ -d "$REPO/.git" ] || die "run this from a normal clone; a linked git worktree cannot be copied into the VM"

for tool in qemu-system-x86_64 qemu-img curl ssh ssh-keygen scp tar git sha256sum setsid; do
    command -v "$tool" >/dev/null || die "missing $tool (Debian/Ubuntu: apt install qemu-system-x86 qemu-utils genisoimage openssh-client curl git)"
done
for MKISO in genisoimage mkisofs xorrisofs ""; do
    [ -n "$MKISO" ] || die "missing genisoimage, mkisofs or xorrisofs"
    command -v "$MKISO" >/dev/null && break
done
case "$ACCEL" in
kvm) [ -r /dev/kvm ] && [ -w /dev/kvm ] || die "/dev/kvm is not usable; enable virtualization, join the kvm group, or set BENCH_ACCEL=tcg (very slow)"; CPU=host BOOT_WAIT=300 ;;
tcg) CPU=max BOOT_WAIT=1800 ;;
*) die "BENCH_ACCEL must be kvm or tcg" ;;
esac

# grsecurity-3.1-5.10.41-202105280954.patch.gz -> 5.10.41
patch_version() { basename "$1" | sed -nE 's/^.*-([0-9]+\.[0-9]+(\.[0-9]+)?)-20[0-9]{6,10}\.patch(\.gz|\.xz)?$/\1/p'; }
supported() { [ "$(printf '%s\n%s\n' "$MIN_KERNEL" "$1" | sort -V | head -n1)" = "$MIN_KERNEL" ]; }

mkdir -p "$CACHE"
CACHE="$(cd "$CACHE" && pwd)"
STAMP="$(date +%Y%m%d-%H%M%S)"
RESULTS="$HERE/results/$STAMP"
WORK="$CACHE/run-$STAMP-$$"
SUMMARY="$RESULTS/summary.tsv"
mkdir -p "$RESULTS" "$WORK"
VM_PID="" PORT=""

vm_kill() {
    [ -n "$VM_PID" ] || return 0
    kill "$VM_PID" 2>/dev/null || true
    wait "$VM_PID" 2>/dev/null || true
    VM_PID=""
}
cleanup() { vm_kill; rm -rf "$WORK"; }
trap cleanup EXIT
trap 'exit 130' INT TERM

# Ignore the user's ssh config: it could forward their agent into the VM.
SSH_OPTS=(-F /dev/null -o IdentitiesOnly=yes -o ForwardAgent=no -i "$CACHE/id_ed25519" -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null
    -o LogLevel=ERROR -o BatchMode=yes -o ConnectTimeout=10 -o ServerAliveInterval=15 -o ServerAliveCountMax=20)
vm() { ssh "${SSH_OPTS[@]}" -p "$PORT" bench@127.0.0.1 "$@"; }
vm_put() { scp -q "${SSH_OPTS[@]}" -P "$PORT" "${@:2}" "bench@127.0.0.1:$1"; }
vm_get() { scp -qr "${SSH_OPTS[@]}" -P "$PORT" "bench@127.0.0.1:$1" "$2"; }

overlay() { qemu-img create -q -f qcow2 -b "$1" -F qcow2 "$2" ${3:+"$3"}; }

# vm_start <disk> <serial-log> [bzImage]: boot and wait for ssh.
vm_start() {
    local boot=() deadline
    PORT=$((20000 + RANDOM % 20000))
    while (exec 3<>"/dev/tcp/127.0.0.1/$PORT") 2>/dev/null; do PORT=$((PORT + 1)); done
    [ -z "${3:-}" ] || boot=(-kernel "$3" -append "root=/dev/vda1 ro console=ttyS0 panic=5")
    # Its own session, so Ctrl-C reaches the cleanup trap first.
    setsid qemu-system-x86_64 -machine "q35,accel=$ACCEL" -cpu "$CPU" -smp "$CPUS" -m "$MEM" \
        -display none -monitor none -serial "file:$2" -no-reboot \
        -drive "file=$1,if=virtio,format=qcow2,cache=unsafe,discard=unmap" \
        -drive "file=$CACHE/seed.iso,if=virtio,format=raw,readonly=on" \
        -netdev "user,id=net0,hostfwd=tcp:127.0.0.1:$PORT-:22" -device virtio-net-pci,netdev=net0 \
        -device virtio-rng-pci "${boot[@]}" </dev/null >"$2.qemu" 2>&1 &
    VM_PID=$!
    deadline=$((SECONDS + BOOT_WAIT))
    until vm true 2>/dev/null; do
        if ! kill -0 "$VM_PID" 2>/dev/null; then echo "VM exited during boot, see $2" >&2; vm_kill; return 1; fi
        if [ "$SECONDS" -ge "$deadline" ]; then echo "VM gave no ssh after ${BOOT_WAIT}s, see $2" >&2; vm_kill; return 1; fi
        sleep 3
    done
    vm 'cloud-init status --wait >/dev/null 2>&1 || true'
}

# Clean shutdown, for disks that are kept.
vm_stop() {
    vm 'sudo systemctl poweroff' 2>/dev/null || true
    local i
    for i in $(seq 1 "$BOOT_WAIT"); do
        kill -0 "$VM_PID" 2>/dev/null || { wait "$VM_PID" 2>/dev/null || true; VM_PID=""; return 0; }
        sleep 1
    done
    echo "VM did not power off after ${i}s" >&2
    return 1
}

prepare_base() {
    [ -f "$CACHE/id_ed25519" ] || ssh-keygen -q -t ed25519 -N '' -C grsec-bench -f "$CACHE/id_ed25519"
    printf 'instance-id: grsec-bench\nlocal-hostname: grsec-bench\n' >"$WORK/meta-data"
    cat >"$WORK/user-data" <<EOF
#cloud-config
users:
  - name: bench
    shell: /bin/bash
    sudo: ALL=(ALL) NOPASSWD:ALL
    ssh_authorized_keys: ["$(cat "$CACHE/id_ed25519.pub")"]
EOF
    "$MKISO" -quiet -o "$CACHE/seed.iso" -V cidata -J -r "$WORK/user-data" "$WORK/meta-data"
    if [ ! -f "$CACHE/base.img" ]; then
        say "downloading the Ubuntu cloud image"
        curl -fsSL --retry 3 -o "$WORK/base.img" "$IMAGE_URL/$IMAGE"
        local want
        want="$(curl -fsSL --retry 3 "$IMAGE_URL/SHA256SUMS" | awk -v f="*$IMAGE" '$2 == f {print $1}')"
        [ -n "$want" ] || die "no published checksum for $IMAGE"
        echo "$want  $WORK/base.img" | sha256sum --quiet -c - || die "cloud image checksum mismatch"
        mv "$WORK/base.img" "$CACHE/base.img"
    fi
    local key
    key="$({ echo "$DISK"; cat "$HERE/provision.sh" "$REPO/.devcontainer/versions.toml" "$CACHE/base.img" "$CACHE/id_ed25519.pub"; } | sha256sum | cut -c1-16)"
    TOOLS="$CACHE/tools-$key.qcow2"
    if [ ! -f "$TOOLS" ]; then
        say "installing the toolchain in the VM image (cached for later runs)"
        overlay "$CACHE/base.img" "$WORK/tools.qcow2" "$DISK"
        vm_start "$WORK/tools.qcow2" "$RESULTS/provision-serial.log"
        vm_put . "$HERE/provision.sh" "$REPO/.devcontainer/versions.toml"
        vm 'bash provision.sh versions.toml' >"$RESULTS/provision.log" 2>&1 ||
            { tail -n 30 "$RESULTS/provision.log" >&2; die "provisioning failed, see $RESULTS/provision.log"; }
        vm_stop
        mv "$WORK/tools.qcow2" "$TOOLS"
    fi
}

# build_kernel <version> <patch or ""> <logdir>: sets KERNEL.
build_kernel() {
    local version="$1" patch="$2" out="$3" key name=""
    [ -z "$patch" ] || name="$(basename "$patch")"
    # The tools image is part of the key: it holds the compiler.
    key="$({ basename "$TOOLS"; cat "$HERE/build-kernel.sh" "$HERE/base.config" "$HERE/grsec.config" ${patch:+"$patch"}; } | sha256sum | cut -c1-16)"
    KERNEL="$CACHE/bzImage-$version-$key"
    [ ! -f "$KERNEL" ] || { say "using the cached kernel"; return 0; }
    say "building the kernel"
    overlay "$TOOLS" "$WORK/build.qcow2"
    vm_start "$WORK/build.qcow2" "$out/build-serial.log" || return 1
    vm_put . "$HERE/build-kernel.sh" "$HERE/base.config" "$HERE/grsec.config" || return 1
    if [ -n "$patch" ]; then vm_put "$name" "$patch" || return 1; fi
    if ! vm "bash build-kernel.sh $version $name" >"$out/build.log" 2>&1; then
        tail -n 20 "$out/build.log" >&2
        return 1
    fi
    vm_get kernel.config "$out/kernel.config" || return 1
    vm_get bzImage "$WORK/bzImage" || return 1
    vm_kill
    rm -f "$WORK/build.qcow2"
    mv "$WORK/bzImage" "$KERNEL"
}

# Tracked and unignored files plus .git, so ignored files such as .env stay on
# the host. Git config files can hold tokens and are left out as well.
send_repo() {
    (
        cd "$REPO"
        # Not recursive: an untracked nested repository is listed as a folder.
        {
            git ls-files -z --recurse-submodules
            git ls-files -z -o --exclude-standard
            git submodule foreach -q 'echo "$sm_path"' | while read -r p; do
                git -C "$p" ls-files -z -o --exclude-standard | sed -z "s#^#$p/#"
            done
            hack/submodules.sh components | while read -r c; do printf '%s/.git\0' "$c"; done
        } >"$WORK/files"
        tar -c --ignore-failed-read --exclude='.git/config' --exclude='.git/modules/*/config' \
            --no-recursion --null -T "$WORK/files" --recursion .git 2>"$WORK/tar.log"
    ) | vm 'mkdir -p gameplane && tar -x -C gameplane'
}

record() { printf '%s\t%s\t%s\t%s\n' "$1" "$2" "$3" "$4" >>"$SUMMARY"; }

# run_one <name> <version> <patch or "">
run_one() {
    local name="$1" version="$2" patch="$3" out="$RESULTS/$1" mode=grsec rc=0
    [ -n "$patch" ] || mode=control
    mkdir -p "$out"
    say "== $name (Linux $version, $mode)"
    if ! build_kernel "$version" "$patch" "$out"; then
        vm_kill; rm -f "$WORK/build.qcow2"; record "$name" kernel-build FAIL 0; return 0
    fi
    overlay "$TOOLS" "$WORK/run.qcow2"
    if ! vm_start "$WORK/run.qcow2" "$out/serial.log" "$KERNEL"; then
        record "$name" boot FAIL 0; rm -f "$WORK/run.qcow2"; return 0
    fi
    vm_put . "$HERE/check-kernel.sh" "$HERE/run-e2e.sh" || rc=1
    vm "bash check-kernel.sh $mode" 2>&1 | tee "$out/check-kernel.log" || rc=1
    if [ "$rc" -ne 0 ]; then
        record "$name" kernel-check FAIL 0
    else
        record "$name" kernel-check PASS 0
        if [ "$SMOKE" -eq 0 ]; then
            say "copying the repository and running the e2e buckets"
            if send_repo; then
                vm "bash run-e2e.sh $BUCKETS" 2>&1 | tee "$out/e2e.log" || rc=1
            else
                rc=1
            fi
            vm_get 'results/*' "$out/" 2>"$out/copy.log" || true
            # If the VM died, the console output still has the finished buckets.
            [ -f "$out/buckets.tsv" ] || awk '/^(PASS|FAIL|SKIP)  [^ ]+  [0-9]+s$/ {sub(/s$/, "", $3); print $2 "\t" $1 "\t" $3}' "$out/e2e.log" >"$out/buckets.tsv"
            while IFS=$'\t' read -r b s t; do record "$name" "$b" "$s" "$t"; done <"$out/buckets.tsv"
            # A VM that died part-way leaves a short list; never call that a pass.
            [ -f "$out/complete" ] || record "$name" e2e-run FAIL 0
        fi
    fi
    vm 'sudo dmesg' >"$out/dmesg.log" 2>/dev/null || true
    grep -hE 'grsec:|PAX:|PaX:|BUG:|Oops|Kernel panic' "$out/serial.log" "$out/dmesg.log" 2>/dev/null |
        sort -u >"$out/kernel-events.log" || true
    say "$(wc -l <"$out/kernel-events.log") grsecurity/PaX/crash lines in $out/kernel-events.log"
    vm_kill
    rm -f "$WORK/run.qcow2"
}

[[ "$BUCKETS" =~ ^[a-z\ -]*$ ]] || die "bucket names use only a-z and -"
for b in $BUCKETS; do
    "$REPO/test/e2e/buckets.sh" buckets | grep -qx "$b" || die "unknown bucket $b"
done

runs=()
while IFS= read -r -d '' f; do
    v="$(patch_version "$f")"
    if [ -z "$v" ]; then echo "ignoring $(basename "$f"): not a <...>-<kernel>-<date>.patch[.gz|.xz] name"; continue; fi
    # The name reaches a shell inside the VM.
    [[ "$(basename "$f")" =~ ^[A-Za-z0-9._+-]+$ ]] || die "unsupported characters in $(basename "$f")"
    n="$(basename "$f")"
    n="${n%.gz}"; n="${n%.xz}"; n="${n%.patch}"
    if ! supported "$v"; then
        echo "skipping $n: Kubernetes needs Linux $MIN_KERNEL or newer"
        record "$n" kernel-version SKIP 0
        continue
    fi
    runs+=("$n|$v|$f")
done < <(find "$PATCHES" -maxdepth 1 -type f -print0 | sort -zV)
[ "${#runs[@]}" -gt 0 ] || die "no usable grsecurity patch in $PATCHES"
echo "${#runs[@]} patch(es) to test, results in $RESULTS"

if [ "$SMOKE" -eq 0 ]; then
    # "ensure" only checks out missing components; it never moves an existing one.
    for c in $("$REPO/hack/submodules.sh" components); do "$REPO/hack/submodules.sh" ensure "$c"; done
fi
prepare_base
control_done=" "
for run in "${runs[@]}"; do
    IFS='|' read -r n v f <<<"$run"
    if [ "$CONTROL" -eq 1 ] && [[ "$control_done" != *" $v "* ]]; then
        run_one "control-$v" "$v" ""
        control_done+="$v "
    fi
    run_one "$n" "$v" "$f"
done

echo
awk -F'\t' 'BEGIN {printf "%-48s %-24s %-6s %s\n", "KERNEL", "STEP", "RESULT", "SECONDS"} {printf "%-48s %-24s %-6s %s\n", $1, $2, $3, $4}' "$SUMMARY"
echo "logs: $RESULTS"
awk -F'\t' '$3 == "FAIL" {bad = 1} END {exit bad}' "$SUMMARY"
