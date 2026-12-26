# Tasks: Interactive guides on the docs website

**Input**: `specs/060-interactive-guides/` ([spec.md](spec.md), [plan.md](plan.md), [research.md](research.md), [data-model.md](data-model.md), [contracts/](contracts/), [quickstart.md](quickstart.md), [OPEN-DECISIONS.md](OPEN-DECISIONS.md))

**Tests**: required with every change (coverage floors of `web/`, FR-027). They run in CI only; locally only compile checks. New tests are part of the tasks below. A change to an **existing** test is shown to the maintainer first (file, before, after, why) and waits for the answer.

**Gates**:

- **No task starts before spec 039 (#1237) is on `master`.** T001 then checks the plan against that code.
- **No React or Astro before the maintainer approves the drawings** (T006).

## Format: `[ID] [P?] [Story] Description`

- **[P]**: can run at the same time as its neighbours (other files, no open dependency)
- **[Story]**: US1 learn by doing, US2 practise risky tasks, US3 never get stuck, US4 find the guides, US5 guides stay true
- Paths starting with `website/` are in the repository `GameplanePanel/website`. All others are in Gameplane, as of `master` before spec 039; T001 corrects them.

Tasks are grouped by story. The pull requests cut across the stories, so build in the order of [Pull requests](#pull-requests).

---

## Phase 1: Setup

- [ ] T001 After #1237 merges, check every fact named in `specs/060-interactive-guides/plan.md`, `research.md`, `data-model.md` and `contracts/` against fresh `origin/master`, and correct them. At least: the demo's start and handlers; the state names in `data-model.md` against `operator/api/v1alpha1/*_types.go` and the code that sets them; the mocks for access and invitations that spec 039 adds; the first screen and docs page of each guide in `contracts/first-guides.md`
- [ ] T002 Write the implementation brief (AGENTS.md rule 18) to `/mnt/project-files/notes/060/brief.md`: exact files, functions and before/after shapes per pull request; list every existing test that must change (`web/src/demo/*.test.ts` and `web/src/components/demo/DemoBanner.test.tsx` are the likely ones) and ask for sign-off on one card
- [ ] T003 [P] Try in a real browser what the plan could not prove (R3, R8), and record the results in `specs/060-interactive-guides/research.md`: the overlay above an open dialog, the storage replacement and the demo in a frame in Firefox and Safari (WebKit); a state change sent through the mock `/events` stream; upload progress through the mock. Where the stream fails, use the screens' polling. Where upload progress fails, change T030 before it starts

---

## Phase 2: Foundational (blocks all stories)

**Design**

- [ ] T004 Draw in `design.fig` through OpenPencil: guide bar, step card (explaining, asking, waiting, with each notice, away from the step's screen), ring, "Preparing this step" cover, end card, "cannot run", the card docked top and bottom on a phone, light and dark, and the demo banner with the **Guided tours** link. Run `hack/design/fig-export.ts` and commit `assets/design-export/` with it
- [ ] T005 [P] Draw in `website/website.fig`: the guide block before the start, running, enlarged, "cannot run", without JavaScript, on a phone; and the list page. Export to `website/website-export/` in the same commit
- [ ] T006 Show the screenshots of T004 and T005 to the maintainer and wait for approval. Record it in `specs/060-interactive-guides/OPEN-DECISIONS.md`

**Shared code**

- [ ] T007 Create the guide, step, result and action types and the `Anchor` union in `web/src/demo/guides/types.ts` exactly as in `contracts/guide-definition.md`, with `web/src/demo/guides/content/index.ts` as the list of guides
- [ ] T008 [P] Create the clock (normal, zero, driven by tests) in `web/src/demo/practice/clock.ts` and the state tables in `web/src/demo/practice/phases.ts` from `data-model.md`; each state lasts at least one polling interval of its screen (R8). Unit tests next to both
- [ ] T009 Move the demo's in-memory data out of `web/src/demo/handlers.ts` into `web/src/demo/practice/state.ts` behind one readable `PracticeState`, with a fixed starting set per `SampleName`. Two commits: the pure move, then the changes. `buildDemoHandlers(base)` keeps its immediate results unless timed states are asked for, so its existing tests stay unchanged
- [ ] T010 [P] Replace `localStorage` and `sessionStorage` with in-memory versions in new `web/src/demo/guides/storage.ts`, called before anything else in guide mode (R7), and set the language to English. Unit test: the real stores stay empty

**Checkpoint**: the free demo behaves as before, and practice state, clock and types exist.

---

## Phase 3: User Story 1 - Learn a task by doing it (P1) - MVP

**Goal**: the reader finishes "Create a server" inside the docs page.

**Independent test**: [quickstart part 1](quickstart.md#1-a-readers-first-guide-us1-us3), steps 1 to 3 and 7.

**In the demo**

- [ ] T011 [US1] In `web/src/main.tsx` and `web/src/demo/start.ts`: read `guide` and `step` before `restoreRoute` rewrites the address, remove `step` from it at once, turn on timed states, load the player by dynamic import, and catch a failed start (refused service worker, any error) so that the page never stays empty. The production build must contain neither player nor guides
- [ ] T012 [US1] Build the messages of `contracts/frame-protocol.md` in `web/src/demo/guides/player/messages.ts`: own origin only, all six types, nothing sent when the demo is not in a frame. Unit tests
- [ ] T013 [P] [US1] Build result checking in `web/src/demo/guides/player/results.ts`: `visible`, `path`, `chosen`, `practice`; checked on page, address and practice state changes; a result that already holds counts at once (R4). Unit tests, including a refused value that must not count and a step done early
- [ ] T014 [P] [US1] Build placement in `web/src/demo/guides/player/placement.ts`: card beside the control and never over it, scrolling the control into view, docked at top or bottom on narrow screens, menu button first when the control sits in the closed menu (FR-008). Unit tests
- [ ] T015 [US1] Build the player in `web/src/demo/guides/player/` (`Player.tsx`, `GuideBar.tsx`, `StepCard.tsx`, `Ring.tsx`, `EndCard.tsx`) from the approved drawings: own React root, `data-react-aria-top-layer="true"` and a z-index above 100000 (R3); the bar replaces `DemoBanner` and names the practice data, the version and the place in the guide; **Continue** on explaining steps, automatic progress on others. Unit tests, among them one that guards the top-layer mark
- [ ] T016 [US1] Accessibility of the player in `web/src/demo/guides/player/StepCard.tsx` and `Player.tsx`: named region, each new step announced once, **F6** between card and control also with a dialog open, no pulsing or smooth scrolling with reduced motion, light and dark (FR-022). Unit tests
- [ ] T017 [US1] Show the version in the guide bar: pass `GAMEPLANE_DEMO_VERSION` through `web/vite.config.ts`; without it the bar says "development version"
- [ ] T018 [US1] Give a new server its start states and an address in `web/src/demo/handlers.ts` with `practice/phases.ts`. Unit tests
- [ ] T019 [US1] Add the `data-guide` attributes that guide 1 needs to the wizard and the servers pages in `web/src/routes/` and `web/src/components/` (attributes only, no other change)
- [ ] T020 [US1] Walk the real flow, then write `web/src/demo/guides/content/create-server.ts` after `contracts/first-guides.md` section 1. Unit test in `web/src/demo/guides/content/content.test.ts` that covers every guide file: at most 60 words, unique names, notices with their links, no real hosts

**On the website**

- [ ] T021 [US1] Build `website/src/components/docs/InteractiveGuide.astro` and `website/src/scripts/interactive-guide.ts` from the approved drawings: button without any `<iframe>` or preload before the start, a sentence without JavaScript, frame over text and right column, messages checked for origin and frame, 20-second limit, reasons in plain words with a pointer to the text, `?guide=<id>` to start directly and a redirect to the right page
- [ ] T022 [US1] Add enlarging to the same two files: by CSS, without moving or reloading the frame, page behind not scrolling, switch outside the frame, open enlarged on phones and whenever the frame would be under 1024 pixels wide in a wider window (FR-016)
- [ ] T023 [US1] In `website/scripts/build-demo.sh` compute the version for `GAMEPLANE_DEMO_VERSION` from the pinned commit (release tag, else "development version after" the newest release before it), and keep the checkout when a folder is given, for T048
- [ ] T024 [US1] Move `website/demo/gameplane-ref` to the merged commit and add the guide block to `website/src/content/docs/create-a-server.mdx`. Correct that page's text where the guide shows something it lacks (FR-017)

**Checkpoint**: the first guide works from start to end.

---

## Phase 4: User Story 2 - Practise something risky or complicated first (P1)

**Goal**: the other five guides, each with the product's real states and warnings.

**Independent test**: [quickstart part 3](quickstart.md#3-against-the-real-product-us2-fr-006) for each guide.

- [ ] T025 [US2] Show `usually`, the three notices and the step's link in `web/src/demo/guides/player/StepCard.tsx`: `overwrites` and `made-up-secret` before the action, `outside` with its link in a new tab (FR-013 to FR-015). Unit tests

Each guide below is three tasks: mock with unit tests; attributes and guide file after walking the real flow; website block, pin and page text. The five guides do not depend on each other.

**Schedule backups and restore one** (`contracts/first-guides.md` section 2)

- [ ] T026 [US2] Mock in `web/src/demo/handlers.ts` and `practice/state.ts`: new backups and the safety backup stay in the list; states of backup and restore; the server stops and starts again
- [ ] T027 [US2] `data-guide` attributes in the backups screens and `web/src/demo/guides/content/backup-restore.ts`
- [ ] T028 [US2] Block in `website/src/content/docs/backups-recovery.mdx`, `website/demo/gameplane-ref`, `website/src/data/guides.json`

**Bring an existing world** (section 3)

- [ ] T029 [US2] Made-up sample archive in `web/src/demo/practice/files.ts`, small and built in code; the guide puts it into the file field, and a file the reader picks is never read (R7)
- [ ] T030 [US2] Mock of the upload route in `web/src/demo/handlers.ts`: progress, `Receiving`, checks and warnings, `AwaitingConfirmation` with the 30-minute limit, confirmation, result.
- [ ] T031 [US2] `data-guide` attributes in the upload dialog and `web/src/demo/guides/content/bring-world.ts`
- [ ] T032 [US2] Block in `website/src/content/docs/backup-archives.mdx`, `website/demo/gameplane-ref`, `website/src/data/guides.json`

**Install a modpack** (section 4)

- [ ] T033 [US2] Mock in `web/src/demo/handlers.ts` and `practice/state.ts`: made-up packs with versions, install states, restart, active pack
- [ ] T034 [US2] `data-guide` attributes in the Modpacks tab and `web/src/demo/guides/content/install-modpack.ts`
- [ ] T035 [US2] Block in `website/src/content/docs/mods-modpacks.mdx`, `website/demo/gameplane-ref`, `website/src/data/guides.json`

**Reach a server through a tunnel** (section 5)

- [ ] T036 [US2] Mock in `web/src/demo/handlers.ts` and `practice/state.ts`: saved tunnel settings and credentials, ready state, an address from the documentation ranges
- [ ] T037 [US2] `data-guide` attributes in the server's network settings and `web/src/demo/guides/content/tunnel.ts`
- [ ] T038 [US2] Block in `website/src/content/docs/server-networking-tunnels.mdx`, `website/demo/gameplane-ref`, `website/src/data/guides.json`

**Invite someone and give them access** (section 6)

- [ ] T039 [US2] Mock in `web/src/demo/handlers.ts` and `practice/state.ts`: invitations, access per server with its preview, later changes and removal, on top of what spec 039 mocks
- [ ] T040 [US2] `data-guide` attributes in the users and access screens and `web/src/demo/guides/content/give-access.ts`
- [ ] T041 [US2] Block in `website/src/content/docs/user-administration.mdx`, `website/demo/gameplane-ref`, `website/src/data/guides.json`

**Checkpoint**: all six guides of FR-024 are online.

---

## Phase 5: User Story 3 - Never get stuck (P2)

**Goal**: show me, back, start over, return, leave.

**Independent test**: [quickstart part 1](quickstart.md#1-a-readers-first-guide-us1-us3), steps 4 to 7, and part 2.

- [ ] T042 [US3] Build the actions `press`, `type`, `choose`, `file` and `wait` in `web/src/demo/guides/player/actions.ts` with real pointer and input events, and **Show me** on asking steps in `StepCard.tsx`. Unit tests with React Aria selects and dialogs
- [ ] T043 [US3] Build replay in `web/src/demo/guides/player/replay.ts` (R5): reload at `step`, cover, clock at zero, earlier steps performed with the reader's own entries carried in `window.name` and cleared at once, sample file for uploads. If replay fails, say so and offer **Start over**. Unit tests
- [ ] T044 [US3] Add **Back**, **Start over** and **Leave guide** to `GuideBar.tsx`, and the "you left this step" state with **Take me back** (first the address, then replay) to `StepCard.tsx`; a step waiting for a simulated state never counts as left. Unit tests
- [ ] T045 [US3] Links out of the demo open in a new tab, and single sign-on and downloads show "This needs a real install", in `web/src/demo/guides/player/links.ts`. Unit tests
- [ ] T046 [US3] In `website/src/scripts/interactive-guide.ts`: on leaving, remove the frame and restore focus and scroll position; follow `open` only to addresses of the website

---

## Phase 6: User Story 5 - Guides stay true (P2)

**Goal**: a broken guide is found in Gameplane's CI and cannot be published.

**Independent test**: [quickstart part 4](quickstart.md#4-a-broken-guide-cannot-be-published-us5).

- [ ] T047 [US5] Build the suite of `contracts/checks.md` in `web/e2e/guides/` (`playwright.config.ts`, `guides.spec.ts`, `runner.ts`): the five runs, the checks at every step, no foreign request, no browser error, empty storage, `GUIDES_HOST` and `GUIDES_VIA`, failures that name guide and step. It imports the guide files, so a new guide needs no test code
- [ ] T048 [US5] Add the job **web guides** to `.github/workflows/ci.yaml`: `npm run build:demo`, serve `web/dist-demo`, run the suite with `GUIDES_VIA=demo`; same conditions as `web-e2e-mock`; part of `ci gate`; one worker per guide, under ten minutes
- [ ] T049 [US5] Run the pinned commit's suite with `GUIDES_VIA=docs` against `dist/` in `website/.github/workflows/ci.yaml` and, before the upload, in `website/.github/workflows/deploy.yaml`; also check that a docs page requests nothing under `/demo/` before the start (FR-018, FR-028)
- [ ] T050 [US5] Create `website/scripts/check-guides.sh`: `src/data/guides.json` equals the one in the built demo, and each guide has exactly one block, on its `docsPage`. Run it in both workflows

---

## Phase 7: User Story 4 - Find the guides (P2)

**Goal**: one page lists all guides.

**Independent test**: reach the list from the docs navigation and from the demo, and start each guide from it.

- [ ] T051 [US4] Write `guides.json` into the demo build from `web/src/demo/guides/manifest.ts` through `web/vite.config.ts` (fields in `data-model.md`). Unit test
- [ ] T052 [US4] Copy it to `website/src/data/guides.json` with `website/scripts/build-demo.sh --write-guides`, and read titles, goals and minutes from it in `InteractiveGuide.astro`
- [ ] T053 [US4] Create `website/src/content/docs/interactive-guides.mdx` under START HERE: title, goal, minutes and page of each guide, each starting on its own page
- [ ] T054 [US4] Add **Guided tours** to `web/src/components/demo/DemoBanner.tsx` with its text in `messages.ts` and the language packs, linking to `/docs/interactive-guides/`. The page must be online first, so this ships with the pin that brings the first guide

---

## Phase 8: Polish

- [ ] T055 [P] Bring "Website demo" in `web/specs.md` up to date in **every** Gameplane pull request that changes how the demo or the guides behave (constitution IV), and explain in `docs/contributing.md` how to write a guide and what a `data-guide` attribute means for whoever edits a component (FR-026)
- [ ] T056 [P] Update `website/src/content/docs/public-website-development.mdx` and `website/README.md`: moving the pin, `guides.json`, running the checks
- [ ] T057 [P] Add the guides to `website/src/content/docs/roadmap.mdx` and then to `docs/roadmap.md`, and move them to done after the last guide
- [ ] T058 Measure on the published site (SC-005, SC-006): first step within 5 seconds at 20 Mbit/s, docs pages as fast as before. Record both in `specs/060-interactive-guides/research.md`
- [ ] T059 Walk `specs/060-interactive-guides/quickstart.md` parts 1 to 4, part 3 on a disposable cluster of the version shown
- [ ] T060 The maintainer checks SC-001 and SC-002 with volunteers (`quickstart.md` part 5); record the result there
- [ ] T061 After everything is merged and online, archive the spec as `specs/done_060-interactive-guides/` and update references (AGENTS.md rule 16)

---

## Pull requests

T055 is spread over the Gameplane pull requests from 2a on: each updates its part of `web/specs.md`. The contributor text comes with 2d.

Gameplane pull requests are stacked with the GitHub stack feature. A website pull request opens once its Gameplane pull request is merged, because the pin needs a commit on `master`.

| Step | Gameplane | Website |
|---|---|---|
| Before | T001 to T003, spec corrections | |
| 1 Design | T004 | T005; then T006 for both |
| 2 First guide | 2a: T007 to T010 · 2b: T011 to T020 · 2c: T025, T042 to T045 · 2d: T047, T048, T051, T054, contributor text of T055 | T021 to T024, T046, T049, T050, T052, T053, T056 |
| 3 Backups | T026, T027 | T028 |
| 4 Existing world | T029, T030, T031 | T032 |
| 5 Modpack | T033, T034 | T035 |
| 6 Tunnel | T036, T037 | T038 |
| 7 Access | T039, T040 | T041 |
| After | T057 to T061 | T057 |

A pin that contains a new guide needs that guide's block in the same website pull request, or T050 fails. If several Gameplane steps are merged at once, their website tasks go together.

## Dependencies

- T001, T002 before everything; T006 before T011 and later.
- **US1** needs phase 2. T015 needs T012, T013 and T014; T016 follows T015. T020 needs T018 and T019. T021 needs T012, T022 follows T021, T024 comes last.
- **US2** needs US1, and the actions of T042, because each guide's checks use them.
- **US3** needs T015. T043 needs T042, T044 needs T043.
- **US5** needs T020 and US3. T049 needs T023, T024 and T048; T050 needs T052.
- **US4** needs T020. T052 needs T051, T053 needs T052.

Not depending on each other: the five guides of US2, but all edit `handlers.ts` and `state.ts`, so either stack them or give each its own file under `web/src/demo/practice/`.

## Parallel examples

- **Phase 2**: T004 and T005; then T008 and T010 beside T007.
- **US1**: T013 and T014 beside T012; the website's T021 and T022 can be written against the contract while T015 is built.
- **US2**: one person or agent per guide after step 2.
- **US5 and US4**: T047 and T051 are separate files.

## Implementation strategy

**MVP**: US1, "Create a server". **What ships first is step 2**, which adds US3, US5 and the list. Without **Show me** and **Back** a reader can get stuck, and without the checks the next pin could publish a broken guide.

Then one guide at a time, in the order of the table. Each is useful as soon as it is online, and the work can stop after any of them.

## Requirement coverage

| Requirement | Tasks |
|---|---|
| FR-001 | T011, T021 |
| FR-002, FR-003, FR-005 | T009, T010, T047 |
| FR-004, FR-020 | T015, T017, T023 |
| FR-006, FR-007 | T008, T018, T026, T030, T033, T036, T039, T059 |
| FR-008 | T014, T015, T020 |
| FR-009, FR-010 | T013 |
| FR-011 | T042, T043, T044 |
| FR-012 | T044 |
| FR-013, FR-014, FR-015 | T025 |
| FR-016 | T021, T022, T046 |
| FR-017 | T024, T028, T032, T035, T038, T041 |
| FR-018 | T021, T049 |
| FR-019 | T053, T054 |
| FR-021 | T021 |
| FR-022 | T016, T047 |
| FR-023 | T011, T012, T021 |
| FR-024, FR-025 | T020, T027, T031, T034, T037, T040 |
| FR-026 | T047, T055 |
| FR-027, FR-028 | T047 to T050 |
| SC-001, SC-002 | T060 |
| SC-003, SC-004, SC-007, SC-008 | T047 to T050, T059 |
| SC-005, SC-006 | T058 |
