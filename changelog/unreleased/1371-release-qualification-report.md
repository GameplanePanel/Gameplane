# Test report with every release

Each release now has a `qualification-report.md` attached, and a short version in
its notes. It lists what CI tested for that release (end-to-end tests,
upgrades, image scans and signatures, Kubernetes versions) and what it did
not. It is built from the CI results, not written by hand. See
[Version compatibility](../../docs/compatibility.md). [PR #1371](https://github.com/GameplanePanel/Gameplane/pull/1371)
