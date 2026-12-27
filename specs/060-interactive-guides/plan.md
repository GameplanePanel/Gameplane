# Implementation Plan: Interactive guides on the docs website

**Branch**: `spec/060-interactive-guides` | **Date**: 2026-12-26 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `specs/060-interactive-guides/spec.md` (OD-1 and OD-2 settled). Building starts after spec 039 is on `master`.

## Summary

The website already serves the real dashboard with sample data at `/demo/`. A docs page opens it in an iframe with `?guide=<name>`. In that mode the demo starts a **guide player**: it lays the step text over the dashboard, points at the control, and moves on when the reader has done the step. Guides are data files in Gameplane next to the dashboard code, so a pull request that moves a button also fails the guide that uses it. The website holds only a small component, the list page and the pages' text.

```mermaid
flowchart LR
    subgraph Website
        D["Docs page"] --> C["Guide component"]
        L["List page"] --> D
    end
    C -->|"iframe /demo/?guide=…"| P
    subgraph Demo["Demo build of the dashboard"]
        P["Guide player (overlay)"] --> S["Real screens"]
        S --> M["In-browser mock API"]
        M --> P
    end
    P -->|"step, finished, cannot run"| C
```

## Technical Context

**Language/Version**: TypeScript strict; React 19 (demo build of `web/`), Astro 7 (website).

**Primary Dependencies**: none new in `web/` (MSW, React Aria, TanStack Router and Playwright are there). The website gets no new runtime dependency.

**Storage**: none. Everything lives in the open page ([R7](research.md#r7-nothing-kept-nothing-sent)).

**Testing**: vitest for the player and the mock API; Playwright runs every guide from start to end, in Gameplane's CI and again on the website's own pages before publishing. Changes to existing tests need the maintainer's sign-off first.

**Target Platform**: current Chrome, Firefox, Safari and Edge, desktop and phone; GitHub Pages as static host.

**Project Type**: static website plus a special build of the dashboard.

**Performance Goals**: first step usable within 5 seconds on a home connection. Measured today without the player: 0.9 MB compressed, about 1.3 seconds at 20 Mbit/s ([R1](research.md#r1-the-demo-in-an-iframe)). A docs page loads nothing extra until a guide starts.

**Constraints**: production dashboards ship no player and no guide; only small `data-guide` attributes stay in the markup. No request leaves the website's origin.

**Scale/Scope**: 6 guides of roughly 8 to 14 steps, 1 player, 1 list page; 7 delivery steps, the second one split into four pull requests in Gameplane.

## Constitution Check

*Checked before research and again after the design below.*

| Principle | Result | How |
|---|---|---|
| I. E2E-tested delivery | Justified exception | Guides never touch a cluster, so a `test/e2e/` bucket would test nothing of them. See Complexity Tracking |
| II. Design first | Pass | Overlay, guide bar and end card are drawn in `design.fig`; the docs frame and the list page in `website.fig`. Both are approved before code |
| III. Language practice | Pass | Strict TypeScript, no suppressions |
| IV. Spec-driven | Pass | `web/specs.md` changes in the same PR as the behaviour |
| V. Delegation | Pass | One guide is one independent piece of work once the player exists |
| VI. CI verifies | Pass | Only compile checks run locally |
| Rule 3, login privacy | Pass | Guides run only in the demo build |

## Design

### 1. Where things live

| Part | Repository | Why |
|---|---|---|
| Player, guide files, mock API | Gameplane, `web/src/demo/` | Steps point at dashboard controls, so they must change with them ([R2](research.md#r2-where-guides-live)) |
| Frame, start button, list page, guide text around it | Website | Part of the docs |
| Which dashboard version is shown | Website, `demo/gameplane-ref` (exists today) | One choice for the demo and all guides |

### 2. The guide player (`web/src/demo/guides/`)

`main.tsx` starts it only in the demo build and only when `?guide=` is in the address, through a dynamic import. It consists of:

- **Bar** in place of the demo banner: "Practice dashboard, sample data", the version, the place in the guide, **Back**, **Start over** and **Leave guide**.
- **Step card** next to the control, with a ring around it. On narrow screens it is docked to the bottom or the top edge, whichever does not cover the control. If the control sits in the closed menu, the card first points at the menu button.
- **Buttons on the card**: **Continue** on steps that only explain, **Show me** on steps that ask for something.
- **End card**: what was done, a link to the docs section, one next guide or page.

The card must work above the dashboard's dialogs, which make everything outside them unusable. React Aria exempts elements marked `data-react-aria-top-layer`; with that mark and a z-index above the dialogs' 100000 the card stays clickable and the dialog stays open. Both were tried in a browser ([R3](research.md#r3-an-overlay-above-dialogs)).

### 3. Guides as data

[contracts/guide-definition.md](contracts/guide-definition.md) defines a guide. A step names its control by a `data-guide` attribute, never by its text or CSS class. What counts as done is a **result** (a screen, a dialog, a changed sample server), not a click. So a step also counts when the reader did it earlier or another way, and does not count when the dashboard refused it ([R4](research.md#r4-knowing-that-a-step-is-done)).

Each step also lists the actions that perform it. **Show me** uses them, and so do **Back**, **Start over** and "take me back": the demo reloads, performs the earlier steps unseen with the reader's own entries, and stops at the wanted one ([R5](research.md#r5-going-back)).

The texts are plain English data and stay out of the dashboard's language packs. Guide mode sets the dashboard to English, so that button names match the texts.

### 4. The mock API

The mock gets what the six guides need ([contracts/first-guides.md](contracts/first-guides.md) lists it per guide):

- Servers, backups, restores and modpack installs pass through their real states within seconds, instead of being finished at once. The states come from one table per kind ([data-model.md](data-model.md#simulated-states)).
- Each state change is also sent on the mock event stream if the screen listens to it; otherwise the screen's own polling (3 to 10 seconds) shows it. The timings take that into account.
- New answers for modpacks, archive uploads, tunnel addresses, invitations and access.

The free demo gets these improvements too.

### 5. Docs page

`<InteractiveGuide id="create-server" />` sits near the top of the docs page. Before the start it shows the title, goal, minutes, version and **Start guide**, and nothing is loaded. After it:

- The frame takes the width of the text plus the right column. On a 1440-pixel window that is 1096 pixels, enough for the desktop layout, which needs 1024.
- On smaller laptops the frame would fall just below that, so it opens enlarged to the full window. Phones also open enlarged, with the phone layout.
- **Enlarge** and **Shrink** switch at any time. The guide keeps its place.
- Leaving removes the frame and puts the reader back where they were.

`?guide=create-server` on the docs page's address starts the guide directly; that is the address to share. If the frame reports that it cannot run, or says nothing for 20 seconds, the page says why and points to the text. Today a browser that refuses the demo's service worker shows an empty page ([R1](research.md#r1-the-demo-in-an-iframe)). [contracts/frame-protocol.md](contracts/frame-protocol.md) defines the messages.

The list page "Interactive guides" goes under START HERE. It is built from `src/data/guides.json`, which a script copies from the pinned Gameplane commit. The demo's banner gets a **Guided tours** link to it.

### 6. Checks

[contracts/checks.md](contracts/checks.md) has the details.

| Where | What runs | Effect |
|---|---|---|
| Gameplane, every PR that changes `web/` | Every guide by mouse, by keyboard, with **Show me**, and on a phone screen | A PR that breaks a guide is red and names guide and step |
| Website, every PR | The same suite, on the docs pages themselves, plus: no foreign request, nothing loaded before the start, `guides.json` up to date, each guide on exactly one page | The PR is red |
| Website, publishing | The website suite again, before the upload | The old site stays online |

### 7. Version shown

A guide shows the version of the pinned commit: `v0.7.0` if it is a release tag, else "development version after v0.7.0". Normally the pin moves with each release, as the docs do.

## Delivery

Pull requests in Gameplane are stacked with the GitHub stack feature. A website PR follows once its Gameplane PR is merged and the pin can move.

| # | Gameplane | Website |
|---|---|---|
| 1 | Design: card, bar, end card, phone, "cannot run" | Design: guide block, enlarged frame, list page |
| 2 | Player, simulated states, "Create a server", checks | Component, list page, checks, first guide |
| 3 | "Schedule backups and restore one" | the same |
| 4 | "Bring an existing world" | the same |
| 5 | "Install a modpack" | the same |
| 6 | "Reach a server through a tunnel" | the same |
| 7 | "Invite someone and give them access" | the same |

After row 2 the feature is useful and complete in itself. Rows 3 to 7 do not depend on each other, only on row 2. No changelog entry: nothing changes for installs.

**First task**: check the facts of this plan again on `master` after spec 039. That branch changes 383 files of `web/`, among them the server page, the settings, the modpack screen and everything about access.

## Project Structure

### Documentation (this feature)

```text
specs/060-interactive-guides/
├── spec.md
├── OPEN-DECISIONS.md
├── plan.md
├── research.md
├── data-model.md
├── quickstart.md
├── contracts/
│   ├── guide-definition.md
│   ├── frame-protocol.md
│   ├── first-guides.md
│   └── checks.md
├── checklists/requirements.md
└── tasks.md
```

### Source Code

```text
Gameplane/web/
  src/main.tsx                      start the player in guide mode, report a failed start
  src/demo/start.ts, handlers.ts    simulated states on; new answers
  src/demo/practice/                NEW: practice state, state tables, clock, sample files
  src/demo/guides/
    types.ts                        NEW: guide and step types
    player/                         NEW: bar, card, ring, placement, conditions, replay, frame messages
    content/<guide>.ts              NEW: one file per guide
    manifest.ts                     NEW: writes guides.json into the demo build
  src/components/demo/DemoBanner.tsx  link to the list
  src/routes/, src/components/      data-guide attributes only
  e2e/guides/                       NEW: Playwright suite, usable against either host
  specs.md                          "Website demo" section
Gameplane/docs/contributing.md      how to write a guide
Gameplane/.github/workflows/ci.yaml new job "web guides"

website/
  src/components/docs/InteractiveGuide.astro   NEW
  src/scripts/interactive-guide.ts             NEW: frame, messages, enlarge
  src/data/guides.json                         NEW: copied from the pinned commit
  src/content/docs/interactive-guides.mdx      NEW: list page
  src/content/docs/<six pages>.mdx             one component each
  scripts/build-demo.sh, scripts/check-guides.sh
  .github/workflows/{ci,deploy}.yaml           run the guides
```

**Structure Decision**: everything that knows dashboard controls lives in Gameplane's demo code; the website knows only names, titles and pages.

## Complexity Tracking

| Violation | Why Needed | Simpler Alternative Rejected Because |
|---|---|---|
| Principle I: no test in `test/e2e/` | A guide runs in the browser with a mock API and never reaches a cluster. The end-to-end path of this feature is docs page, frame, player, dashboard, and Playwright runs exactly that before each publish | A cluster test would exercise the product flows, which existing buckets already do. That a guide matches the real product is checked by hand per release ([quickstart.md](quickstart.md)) |
