# Data model: Interactive guides

Nothing here is stored. Guide and Step are source files; the rest exists only while a guide is open. The exact types are in [contracts/guide-definition.md](contracts/guide-definition.md).

## Guide

| Field | Meaning | Rule |
|---|---|---|
| `id` | Name in addresses | lower case and hyphens, unique, never changed once published |
| `title`, `goal` | Shown on the docs page and in the list | goal: one sentence |
| `minutes` | Expected length | at most 7 (SC-003) |
| `docsPage` | The docs page it belongs to | exactly one guide block on that page |
| `start` | First dashboard screen | an address inside the demo |
| `sample` | Name of the starting data | the same on every run (FR-005) |
| `steps` | Ordered | at least one asks for an action |
| `end` | Summary and what to do next | links to one docs section and one next guide or page |

## Step

| Field | Meaning | Rule |
|---|---|---|
| `id` | Named in failed checks | unique in the guide |
| `text` | What to do and why | at most 60 words (FR-008) |
| `target` | `data-guide` name of the control, or of the part being explained | required |
| `kind` | `explain` or `act` | |
| `done` | The result that ends an `act` step | never free text alone (R4) |
| `show` | Actions that perform the step | required on `act`; must lead to `done` |
| `notice` | `overwrites`, `made-up-secret` or `outside` | see below |
| `usually` | How long the real thing takes | required when the step waits |

Notices are shown before the action: `overwrites` says that data would be lost on a real server (FR-013), `made-up-secret` gives a value and says not to use a real one (FR-014), `outside` names work outside the dashboard and must have a link (FR-015).

## Run

```mermaid
stateDiagram-v2
    [*] --> Starting
    Starting --> CannotRun: worker refused, or error
    Starting --> Preparing: opened at a later step
    Starting --> AtStep
    Preparing --> AtStep
    AtStep --> AtStep: done, next step
    AtStep --> OffTrack: control not reachable for 1 s
    OffTrack --> AtStep: reader returns
    OffTrack --> Preparing: "Take me back" and the screen alone is not enough
    AtStep --> Preparing: Back or Start over
    AtStep --> Finished: last step done
    AtStep --> [*]: Leave
    Finished --> [*]
```

A step that is waiting for a simulated state is `AtStep`, never `OffTrack`.

## Practice state

What the mock API holds: servers, backups, schedules, restores, users, and new: uploads, modpacks per server, tunnel addresses, invitations and access per server. Conditions may read it; only the mock API changes it.

## Simulated states

State names are the real ones. Durations are starting values and are set per screen, at least one polling interval each (R8).

| Kind | States |
|---|---|
| Server, new or started | Pending, Starting, Running |
| Backup | Pending, Running, Succeeded |
| Restore from a backup | Pending, Suspending, Running, Succeeded |
| Restore from an upload | Receiving, AwaitingConfirmation, Suspending, Running, Succeeded |
| Modpack | Pending, BackingUp, Applying, Applied |
| Tunnel address | none, then an address from the documentation ranges |

`Receiving` covers the dialog's own steps "Upload" and "Check", which show progress but are not states. The API also defines `Resuming` for restores, but the operator never sets it.

The first task compares this table with the CRD types on `master`.

## Manifest (`guides.json`)

One entry per guide: `id`, `title`, `goal`, `minutes`, `docsPage`, `steps` (count). Sorted as in the list page.
