# Feature Specification: Interactive guides on the docs website

**Feature Branch**: `spec/060-interactive-guides`

**Created**: 2026-12-26

**Status**: Draft; OD-1 was settled by the maintainer on 2026-12-26, OD-2 is open (see [OPEN-DECISIONS.md](OPEN-DECISIONS.md)). This text is written on the recommended answer to OD-2.

**Input**: User description: "on the docs website, add interactive guide that will fully user side mock up the real interaction for the most important or add to explain by text only"

Read as: for the tasks that matter most, or that are **hard** to explain by text only, the docs get a guide the reader can click through. It imitates the real thing and runs entirely in the reader's browser.

## Context

The docs explain the dashboard almost only in words. Of about 100 pages, one (Themes) has pictures of it. "Create a server" describes a five-step wizard without showing any step.

The website already has a **demo**: the real dashboard with sample data, at `/demo/`. It runs fully in the browser, talks to no server, and starts again on reload. It opens on the home page and leaves the visitor to explore: nothing says what to click, and no docs page links to it.

| Fact about the demo today | Consequence for this spec |
|---|---|
| It shows the real screens, not a copy | Guides can look exactly like the product |
| It is built from one chosen Gameplane commit | What a guide shows changes only when someone moves that choice, so it can be checked then |
| Creating, starting, stopping and deleting servers, schedules, restores and users work; most other writes are accepted but change nothing visible | Several guides need more of the product imitated |
| New servers and restores are finished at once | A guide has to show the waiting states a real user sees |

### Words used here

- **Guide**: one task, such as "restore a backup", split into steps the reader carries out.
- **Step**: one thing to do, with a short text saying what to do and why.
- **Practice dashboard**: the website's demo, shown in a frame inside the docs page. Nothing in it is real.
- **Overlay**: the step text shown on top of the practice dashboard, next to the control it is about.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Learn a task by doing it (Priority: P1)

Someone deciding on Gameplane, or using it for the first time, reads "Create a server". On that page they start the guide. The practice dashboard opens inside the page, on the screen the task starts from, and an overlay says what to click and points at it. They click and type themselves, and each step moves on once it is done. At the end they have created a practice server and watched it start.

**Why this priority**: this is the request. One guide for the most common task is already useful alone.

**Independent Test**: open "Create a server" on a machine with no Gameplane, start the guide, follow only its texts to the end, and check that the server is listed as running and that nothing was sent to any server beyond the website's own files.

**Acceptance Scenarios**:

1. **Given** the "Create a server" page, **When** the reader starts the guide, **Then** the practice dashboard opens inside that page, already signed in and on the screen of the first step.
2. **Given** a step that asks for a click or a value, **When** the reader does it, **Then** the guide confirms it and shows the next step without a separate "Next" click.
3. **Given** a step that only explains something, **When** the reader has read it, **Then** they continue with one click.
4. **Given** a step in progress, **When** the reader enters a value the real dashboard refuses, **Then** they see the same message as in the real dashboard, and the step stays open.
5. **Given** the last step is done, **When** the guide ends, **Then** it sums up what the reader did, and links to the matching docs section and one next guide or page.
6. **Given** a guide the reader has not started, **When** the docs page loads, **Then** the page reads as before and the practice dashboard has not been loaded.

---

### User Story 2 - Practise something risky or complicated first (Priority: P1)

An administrator has to restore a backup, and has never done it. They run the guide first. It shows which choice overwrites data, the safety backup taken before it, and the states the restore goes through. They then do it on the real server knowing what to expect.

**Why this priority**: these tasks are where text falls short and where a mistake costs the most.

**Independent Test**: run each guide of the first set from start to end, and compare every screen, choice, warning and state with a real install of the same version.

**Acceptance Scenarios**:

1. **Given** a task that takes time in reality, **When** the reader starts it in the guide, **Then** they see the same states in the same order, within seconds, and the guide says how long it usually takes for real.
2. **Given** a step that would delete or overwrite data on a real server, **When** the reader reaches it, **Then** the guide says so before they act.
3. **Given** a task with steps outside the dashboard, such as preparing a relay, **When** the guide reaches them, **Then** it says what must be done there and links to the docs, and does not pretend it was done.
4. **Given** a step that needs a secret, **When** the reader reaches it, **Then** the guide provides a made-up value and says not to enter a real one.

---

### User Story 3 - Never get stuck (Priority: P2)

A reader clicks something else, misses the button, or wants to see an earlier step again. The guide helps them back instead of leaving them lost.

**Why this priority**: a guide people abandon halfway teaches less than the text did, but Stories 1 and 2 already work for readers who follow the steps.

**Independent Test**: in the middle of each guide, go to an unrelated screen, then return; use "Show me" on every step; go back two steps; start over.

**Acceptance Scenarios**:

1. **Given** the reader left the screen a step belongs to, **When** they look at the guide, **Then** it says so and offers one click to return.
2. **Given** a step the reader cannot do, **When** they choose **Show me**, **Then** the guide does it in the practice dashboard and moves on.
3. **Given** any step, **When** the reader goes back one step or starts over, **Then** the practice dashboard shows what it showed at that step.
4. **Given** any step, **When** the reader leaves the guide, **Then** they are back at the same place in the docs page.

---

### User Story 4 - Find the guides (Priority: P2)

A visitor wants to try Gameplane in a directed way. One docs page lists all guides with what each teaches and how long it takes.

**Why this priority**: guides on their own pages are already found by people reading about the task. The list helps those who do not know the docs yet.

**Independent Test**: from the docs home and from the demo, reach the list, and start each guide from it.

**Acceptance Scenarios**:

1. **Given** the docs navigation, **When** the visitor opens the list, **Then** each guide shows its title, its goal, its length in minutes and the page it belongs to.
2. **Given** the free demo, **When** the visitor wants direction, **Then** they can reach the list from it.

---

### User Story 5 - Guides stay true (Priority: P2)

A maintainer updates the dashboard the website shows. A button used in a guide was moved. The maintainer learns this before the website is published, not from a confused reader.

**Why this priority**: a guide that points at a button that is gone is worse than text. It is not needed for the first guide to be useful, but no second release should go out without it.

**Independent Test**: rename a button used by a guide, try to publish, and check that it is refused with the name of the guide and step.

**Acceptance Scenarios**:

1. **Given** a change to the website, to a guide or to the dashboard version shown, **When** it is proposed, **Then** every guide is run from start to end automatically.
2. **Given** a step that can no longer be completed, **When** that check runs, **Then** it fails, names the guide and the step, and the change cannot be published.

### Edge Cases

- **Scripts are blocked or fail to load**: the docs page keeps its full text, and the guide's place says it needs JavaScript.
- **The browser refuses what the practice dashboard needs** (for example some private modes): the guide says it cannot run here and points to the text. It never shows an empty frame.
- **Small phone screen**: the step text and the control it points at are visible together. A guide that cannot offer this says a larger screen is needed.
- **Reload in the middle of a guide**: it starts again from the first step, as the demo does. Nothing is remembered.
- **Two guides, or a guide and the demo, open in two tabs**: they do not affect each other.
- **The reader does a step before the guide asks for it**: the step counts as done.
- **The reader deletes something a later step needs**: the guide notices and offers to restore that step's state.
- **The reader runs an older or newer Gameplane**: the guide names the version it shows.
- **A link that leaves the practice dashboard** (single sign-on, a download): it does not break the guide; the reader is told this needs a real install.

## Requirements *(mandatory)*

### Functional Requirements

**The practice dashboard**

- **FR-001**: Guides MUST use the real dashboard as shown in the website's demo, not a redrawn copy, in a frame inside the docs page about the task (OD-1).
- **FR-002**: Everything a reader does MUST happen in their browser. No account, install or server is needed, and no request leaves for anything but the website's own files.
- **FR-003**: What the reader types MUST NOT be sent or kept after the page closes.
- **FR-004**: It MUST be clear at all times that the reader is in a practice dashboard with sample data.
- **FR-005**: Every run of a guide MUST start from the same sample data.
- **FR-006**: Choices, checks, messages, warnings and order of states MUST match the Gameplane version shown. Waiting times are shortened, and the guide says so.
- **FR-007**: Actions used by a guide MUST have their visible result, such as an installed modpack appearing in the list.

**Steps**

- **FR-008**: Each step MUST say what to do, and why where that is not obvious, in at most 60 words, as an overlay on the dashboard that points at the control concerned and does not cover it.
- **FR-009**: A step that asks for an action MUST recognise by itself that the action was done.
- **FR-010**: A step MUST stay open when the action was not done or was refused.
- **FR-011**: Readers MUST see their place in the guide and MUST be able to go back, start over, leave, and have a step done for them.
- **FR-012**: Readers MUST be able to use the rest of the practice dashboard during a guide, and return to the step in one click.
- **FR-013**: Steps that delete or overwrite data in reality MUST say so before the action.
- **FR-014**: Steps with passwords, tokens or keys MUST offer made-up values and tell the reader not to use real ones.
- **FR-015**: Work outside the dashboard MUST be named and linked, not imitated.

**On the docs website**

- **FR-016**: A guide MUST run inside the docs page about its task, open on the dashboard screen the task starts from, and return the reader to where they were. The reader MUST be able to enlarge it to the full window.
- **FR-017**: The page's text MUST remain complete without the guide. No fact may exist only in a guide.
- **FR-018**: The practice dashboard MUST load only after the reader starts a guide.
- **FR-019**: The docs MUST have one page that lists all guides, reachable from the docs navigation and from the demo.
- **FR-020**: Each guide MUST name the Gameplane version it shows.
- **FR-021**: Each guide MUST have an address that can be shared and opens it at its first step.
- **FR-022**: Guides MUST be fully usable with the keyboard alone and with a screen reader, MUST respect the reader's reduced-motion setting, and MUST work in light and dark mode.
- **FR-023**: When a guide cannot run, the reader MUST be told why and pointed to the text.

**First set of guides (OD-2)**

- **FR-024**: The first set MUST contain these six guides:

| Guide | Docs page | Why it is in the set |
|---|---|---|
| Create a server | Create a server | The first thing everyone does |
| Schedule backups and restore one | Backups and recovery | Data loss if done wrong; several states to wait through |
| Bring an existing world | Backup archives | Upload, automatic checks, review and a 30-minute limit to confirm |
| Install a modpack | Mods and modpacks | Registry, version, backup and restart in one flow |
| Reach a server through a tunnel | Server networking and tunnels | The longest set-up in the docs, half of it outside the dashboard |
| Invite someone and give them access | User administration | Roles are hard to picture in words; a mistake gives too much access |

- **FR-025**: Guides MUST be deliverable one at a time. "Create a server" comes first.
- **FR-026**: Adding a guide for screens the practice dashboard already imitates MUST need only the guide's own content, and the docs for contributors MUST explain how.

**Keeping guides true**

- **FR-027**: Every guide MUST be run from start to end automatically on each change to the website, to a guide or to the dashboard version shown.
- **FR-028**: A guide that cannot be completed MUST block publishing, with the guide and step named.

### Key Entities

- **Guide**: title, goal, length in minutes, the docs page it belongs to, starting sample data, ordered steps, closing summary and next link.
- **Step**: text, the screen and control it concerns, whether it asks for an action or only explains, what counts as done, and whether it is destructive in reality.
- **Practice state**: the sample servers, backups, users and so on, as changed by the reader. It lives only in the open page.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: At least four of five people who have never used Gameplane finish "Create a server" in under 5 minutes, with no help but the guide.
- **SC-002**: After a guide, at least four of five people do the same task on a real install without opening the docs again.
- **SC-003**: Every guide of the first set can be finished in under 8 minutes.
- **SC-004**: During a complete run of every guide, zero requests go anywhere but the website.
- **SC-005**: A guide's first step is usable within 5 seconds of starting it on an ordinary home connection.
- **SC-006**: A docs page with a guide loads as fast as before for readers who do not start it.
- **SC-007**: Every guide can be finished with the keyboard alone, and on a phone-sized screen or it says beforehand that it needs a larger one.
- **SC-008**: Zero published website versions contain a guide with a step that cannot be completed.

## Assumptions

- "Add to explain" in the request means "hard to explain".
- "Fully user side" means that everything runs in the reader's browser.
- The existing demo stays, and is what the practice dashboard is based on. Guides and the demo improve together.
- Guides are in English, like the rest of the docs website.
- The guides show the same version as the demo, which should be the latest release or close to it.
- Building starts after spec 039 (per-server access) merges. It changes the server and access screens that the guides walk through, and nothing new enters Gameplane before it.
- The look of the overlay and the list page is designed before it is built, as for every dashboard and website screen.
- SC-001 and SC-002 are checked by the maintainer with a few volunteers. The website gets no usage tracking for this.

### Out of scope

- Imitating a terminal: installing Gameplane, Helm, `kubectl` and SFTP clients stay as text with commands to copy.
- Guides inside a real Gameplane install, such as a welcome tour.
- Videos and animated pictures.
- Remembering progress, scores, badges or accounts.
- Translating the guides.
- More guides than the first set. Candidates for later: SSO group role rules, themes, uploading a module, custom game versions.
