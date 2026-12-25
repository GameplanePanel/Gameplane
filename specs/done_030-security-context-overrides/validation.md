# Validation: spec 030 quickstart walks

Walks of [quickstart.md](quickstart.md) (task T072) on a disposable single-cluster k3s test install. The walk is optional per scenario; CI E2E is the authority.

## Result

The last full walk ran on 2026-12-04 on master `7f261c7` (just after v0.6.0). No scenario failed.

Steps not run in that walk:

| Step | Why |
|---|---|
| S5 step 4 (the root setting is per cluster) | needs a second registered cluster |
| S6 steps 1 and 2 (upgrade from before this feature) | needs an install older than this feature |
| S6 step 5 (start time with 100,000 files) | same: compares with the earlier release |

## Deviations found by earlier walks

| Step | Deviation | Fix |
|---|---|---|
| S5b step 3 | in restricted mode a refused override was not shown as pending | #1174 |
| S1, S5, S5a | the text did not say which restricted workload mode each scenario needs | #1174 |
| S4 | the text expected 201 for a clone; the API returns 200 | #1221 (quickstart text) |
| S9 | the audit log page did not show the reason | #1230, test in #1234 |
