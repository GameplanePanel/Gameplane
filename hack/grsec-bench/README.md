# grsecurity test bench

Runs Gameplane's end-to-end suite on Linux kernels patched with grsecurity, in
virtual machines the bench creates and throws away.

```bash
cd hack/grsec-bench
./test.sh path/to/patchfolder
```

It is a compatibility check, run by hand. It is not part of CI, and these
kernels are years behind on security fixes: never use one in production.

## Patches

Put one or more patches in a folder, with their original names
(`grsecurity-3.1-5.10.41-202105280954.patch.gz`; `.patch` and `.patch.xz` also
work). The kernel version comes from the name. The bench tests every patch in
the folder. It skips kernels older than 5.8, the oldest Kubernetes documents
for cgroup v2.

The [grsecurity collection on archive.org](https://archive.org/download/grsecurity/)
has usable patches for 5.10.15, 5.10.18, 5.10.21, 5.10.23 and 5.10.41. It is a
third-party upload with no signatures for these files. The bench compiles and
runs patches only inside its VMs.

## What a run does

1. Downloads an Ubuntu 24.04 cloud image and installs the toolchain (cached).
2. For each patch, downloads the matching kernel from kernel.org, checks its
   checksum, applies the patch and builds it in a VM (cached). The profile is
   grsecurity's own automatic one for a KVM guest server with security as the
   priority; see `grsec.config`.
3. Boots a fresh VM on that kernel and checks that grsecurity is active, that
   PaX refuses writable and executable memory, and that Docker starts a container.
4. Copies this checkout into the VM, uncommitted changes included. Files Git
   ignores and Git config files stay on the host.
5. Builds the e2e images and runs every bucket in `test/e2e/buckets.sh`, each on
   a fresh kind cluster. kind nodes share the VM's kernel, so everything,
   game servers included, runs on the patched kernel.

It prints a table and exits 1 if anything failed. `SKIP` means every test in
that bucket skipped itself, for example because it needs a cloud account.

One gap against CI: CI also repeats the `api-auth`, `api-roles` and `api-rbac`
buckets on PostgreSQL. The bench runs them on SQLite only.

A full run is long: CI spreads the same buckets over dozens of parallel jobs,
and here they run one after another. Start small:

| Command | Does |
|---|---|
| `./test.sh --smoke patches` | Steps 1 to 3 only |
| `./test.sh --buckets "operator api-auth" patches` | Only those buckets |
| `./test.sh --control patches` | Also runs the same kernel version without the patch |

Use `--control` before blaming grsecurity. A failure on both kernels comes from
the old kernel version or the bench.

## Host

An x86_64 Linux machine with KVM:

```bash
sudo apt install qemu-system-x86 qemu-utils genisoimage openssh-client curl git
```

| Variable | Default | |
|---|---|---|
| `BENCH_CPUS` | all | VM processors |
| `BENCH_MEM` | `16G` | VM memory |
| `BENCH_DISK` | `200G` | Largest size the VM disk can grow to |
| `BENCH_CACHE` | `.cache` here | Images and built kernels; safe to delete |
| `BENCH_ACCEL` | `kvm` | `tcg` works without KVM, but only `--smoke` is practical |

## Results

`results/<date>/` holds `summary.tsv` and one folder per kernel:

| File | |
|---|---|
| `build.log`, `kernel.config` | Kernel build (absent when the kernel was cached) |
| `check-kernel.log` | The checks in step 3 |
| `<bucket>.log` | Test output; failed buckets also get `<bucket>-cluster/` |
| `kernel-events.log` | grsecurity and PaX denials, and kernel crashes |
| `serial.log` | Full console; `grsec-bench: start <bucket>` marks where each bucket begins |

Game servers that generate code at run time (Java, .NET, LuaJIT) are the likeliest
failures, because PaX refuses writable and executable memory.
