# Release test report covers the whole CI and is easier to read

The `qualification-report.md` attached to a release now always describes a full
CI run, not the partial run of a pull request. It opens with the verdict, then
lists what did not pass, what was not tested, and every job by area with its test
counts and coverage. `qualification-report.json` has the same answer in short
under `results`. [PR #1526](https://github.com/GameplanePanel/Gameplane/pull/1526)
