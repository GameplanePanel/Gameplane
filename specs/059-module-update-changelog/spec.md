# Feature Specification: Changelog when updating a module

**Feature Branch**: `spec/059-module-update-changelog`

**Created**: 2026-12-25

**Status**: Planned ([plan](plan.md), [tasks](tasks.md)); OD-1 to OD-3 were settled by the maintainer on 2026-12-25; building starts after spec 039 merges (see [OPEN-DECISIONS.md](OPEN-DECISIONS.md))

**Input**: User description: "show a changelog when updating module so important info are not lost"

## Context

A module is the versioned package a game comes in. Updating one changes every server that uses it. Today the Modules page shows "v1.0.6 installed · v2.0.0 available" and an **Upgrade** button. One click starts the update: no window opens, and nothing says what changes.

What prompted this is the Project Zomboid module 2.0.0 ([module#111](https://github.com/GameplanePanel/module/pull/111)). Before it, the only copy of a server's world was inside the running container. Owners must copy the world to the server's storage **before** they update, or they lose it. The steps are in the module's README and in Gameplane's release notes. Someone who clicks **Upgrade** sees neither.

### How module updates reach servers today

| Fact | Consequence for this spec |
|---|---|
| The panel offers only the newest version, so one click can skip several versions | Notes must cover every version in between, not only the newest |
| Modules installed from the panel stay on their version until someone updates them | The window before the update is where most people meet the notes |
| A module installed without a fixed version (for example from a file in Git) updates by itself | Nobody clicks, so nobody would see a window (OD-1) |
| Servers take the new version at once and restart, unless set to wait for a request | A note read after the update is often too late |
| The person who updates modules may not be the person who runs the server | The notes may have to reach both (OD-2) |
| A module version carries a README but no list of changes | Authors need a place to write notes |

### Words used here

- **Release note**: what changed in one version of a module, written by its author.
- **Important note**: a release note the author marked because the reader must do something or can lose something.
- **Following module**: an installed module without a fixed version, which takes each new version by itself.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Read what changes before updating (Priority: P1)

An admin sees that an update is available and clicks **Upgrade**. A window opens with the notes of every version between the installed one and the new one, and the servers the update will restart. Important notes come first and stand out. The admin updates, or closes the window and nothing has changed.

**Why this priority**: this is the request. Alone, it would have warned everyone who updates Project Zomboid from the panel.

**Independent Test**: install version 1.0.0 of a test module, publish 1.1.0 and 2.0.0 with 2.0.0 marked important, click **Upgrade**, and check the window, the confirmation and that closing it changes nothing.

**Acceptance Scenarios**:

1. **Given** a module at 1.0.0 with 1.1.0 and 2.0.0 published, **When** the admin clicks **Upgrade**, **Then** the window shows the notes of 2.0.0 and 1.1.0, newest first, and not those of 1.0.0.
2. **Given** the window is open, **When** the admin closes it, **Then** the module and its servers are unchanged.
3. **Given** 1.1.0 is important and 2.0.0 is not, **When** the window opens, **Then** the note of 1.1.0 stands above all others and names its version.
4. **Given** at least one important note, **When** the admin has not confirmed that they read it, **Then** the update cannot be started.
5. **Given** no important note, **When** the window opens, **Then** one click on **Update** starts the update.
6. **Given** three servers use the module, two of them running, **When** the window opens, **Then** it names the servers and says which will restart.
7. **Given** a note contains commands, **When** the admin reads it, **Then** each command block can be copied in one action.

---

### User Story 2 - No important update happens unseen (Priority: P1)

A following module gets a new version marked important. Gameplane keeps the installed version, and the Modules page says the update waits and why. An admin reads the notes, prepares the servers and confirms. Ordinary versions still arrive by themselves.

**Why this priority**: these installs have no click where a window could appear, so the loss would happen with no warning at all.

**Independent Test**: install a test module without a fixed version, publish an ordinary version and check it arrives by itself, publish an important one and check it waits until confirmed.

**Acceptance Scenarios** *(OD-1)*:

1. **Given** a following module at 1.0.0, **When** 1.1.0 is published without an important note, **Then** it installs by itself as today.
2. **Given** a following module at 1.1.0, **When** 2.0.0 is published with an important note, **Then** the module stays at 1.1.0, its servers keep running, and the Modules page says the update waits for confirmation.
3. **Given** 2.0.0 waits, **When** an admin confirms it, **Then** it installs and the module keeps following later versions.
4. **Given** 2.0.0 waits, **When** 2.0.1 is published without an important note, **Then** 2.0.1 waits too, because reaching it passes through 2.0.0.
5. **Given** the module's version is fixed in a file kept in Git, **When** someone changes that version there, **Then** it installs without waiting: writing a version is a deliberate choice.

---

### User Story 3 - Server owners see what concerns them (Priority: P2)

Someone runs a server but does not manage modules. When an important update is offered for the server's module, its page shows the note, so they can prepare. After the update the note stays until someone who may change the server dismisses it.

**Why this priority**: the admin who updates may not know what is on each server. It builds on the notes of User Story 1 and is useful without User Story 2.

**Independent Test**: sign in as a user who can manage one server and no modules, offer an important update, check the server page before and after the update, then dismiss the note.

**Acceptance Scenarios** *(OD-2)*:

1. **Given** an important update is offered but not installed, **When** the owner opens the server, **Then** the page shows the note and says the update has not happened yet.
2. **Given** the update is installed, **When** the owner opens the server, **Then** the page shows the note and says which version the server now runs.
3. **Given** the server is set to wait for a request before taking a new version, **When** the module is updated, **Then** the page says the server still runs the old version.
4. **Given** a shown note after the update, **When** someone who may change the server dismisses it, **Then** it is gone for everyone on that server, and still readable in the module's history.
5. **Given** an update without important notes, **When** the owner opens the server, **Then** no notice appears.

---

### User Story 4 - Read the notes again later (Priority: P2)

After an update, an admin wants to check what changed or finish a step. They open the installed module's history and read the notes of the installed version and earlier ones.

**Why this priority**: "not lost" also means after the window is closed.

**Independent Test**: update a module, close everything, open its history from the Modules page and find the same notes.

**Acceptance Scenarios**:

1. **Given** an installed module, **When** an admin opens its history, **Then** it lists the notes up to the installed version, newest first, with important ones marked.
2. **Given** a source that cannot be reached, **When** the admin opens the history of an installed module, **Then** the notes still show.
3. **Given** a module that is not installed, **When** the admin opens its history, **Then** they see the notes of the offered version and earlier ones.

---

### User Story 5 - Write notes as a module author (Priority: P2)

An author adds a note for each version, inside the module, and marks it important when readers must act. The module check tells them when the current version has no note. For official modules, a version without a note cannot be merged.

**Why this priority**: the window is only as good as the notes. It comes after User Story 1 because one hand-written note is enough to prove the window.

**Independent Test**: check a module whose version has no note, add one, mark it important, check again, and see it in the panel as written.

**Acceptance Scenarios**:

1. **Given** a third-party module whose current version has no note, **When** the author runs the module check, **Then** it warns and does not fail.
2. **Given** a pull request that changes an official module's version without a note, **When** its checks run, **Then** they fail and name the module and version.
3. **Given** the weekly job that refreshes image versions, **When** it raises a module's version, **Then** it writes the note itself.
4. **Given** a note that is malformed or too long, **When** the author runs the check, **Then** it fails and says where.

### Edge Cases

- **No notes at all** (older or third-party modules): the window still opens, says the author gave no notes, links the module's homepage when it has one, and allows the update without the extra confirmation.
- **Notes missing for some versions**: the window names those versions instead of hiding the gap.
- **Notes that cannot be read** (source unreachable, damaged notes): the window says so, and the update needs the same confirmation as an important one. A following module stays on its version and tries again.
- **A newer version appears while the window is open**: the update installs the version whose notes were shown, or stops and shows the new notes. It never installs a version whose notes were not shown.
- **The installed version is no longer offered** ("Update to v…"): the same window and rules apply.
- **Notes changed after publishing**: the notes shown are those shipped in the offered version.
- **Signed sources**: notes from a version whose signature check fails are not shown as the author's words.
- **Hostile notes**: a note cannot run code, load outside content or imitate the panel's own controls.
- **Very long history**: important notes always show in full; older ordinary notes may be folded.
- **Two installs of one module under different names**: each has its own update, confirmation and server list.
- **Servers the admin may not see**: they are counted, not named.
- **Two admins update at once**: the second sees that the version is already installed.
- **Several clusters**: each cluster has its own installed version, so notes and confirmations are per cluster.
- **First install**: no update window; the notes are reachable from the module's history.

## Requirements *(mandatory)*

### Functional Requirements

**Writing notes**

- **FR-001**: A module MUST be able to carry a release note for each of its versions, and mark each one important or not.
- **FR-002**: Each module version MUST carry its own notes and those of earlier versions, so that one version is enough to show everything between any earlier version and itself.
- **FR-003**: Notes MUST work for every kind of module source, including uploaded modules and modules made in the panel.
- **FR-004**: A note MUST support paragraphs, lists, links and command blocks. Anything else MUST show as plain text.
- **FR-005**: The module check MUST warn when the current version has no note, and fail on malformed or oversized notes.
- **FR-006**: Official modules MUST NOT be able to change version without a note. Automatic image refreshes MUST write theirs.
- **FR-007**: The module authoring guide MUST explain notes and when to mark one important: the reader must act before or after the update, can lose data, or loses something that worked.

**Before an update**

- **FR-008**: Every update started in the panel MUST first show the installed version, the new version and the notes of every version after the installed one up to the new one, newest first.
- **FR-009**: Important notes MUST come first, in full, each with its version, and MUST NOT rely on colour alone.
- **FR-010**: With at least one important note, the update MUST require a separate, explicit confirmation. Without one, it MUST NOT.
- **FR-011**: The window MUST list the servers that use the module and say which will restart, respecting what the reader may see.
- **FR-012**: The version installed MUST be the one whose notes were shown.
- **FR-013**: The panel's programming interface MUST offer an update call that refuses an update with important notes when the confirmation is missing, with an answer that contains those notes. The panel MUST use only that call. The older update call MUST keep working as before for existing scripts, and its answer MUST contain the important notes that were passed over (OD-4).
- **FR-014**: Missing or unreadable notes MUST be stated plainly and never shown as "no changes".

**Following modules** *(OD-1)*

- **FR-015**: A following module MUST NOT take a version by itself when an important note lies between the installed version and that version. It MUST keep the installed version working.
- **FR-016**: The Modules page MUST show that an update waits and why, and offer the window of FR-008 to confirm it. Admins who manage modules from files MUST have a documented way to confirm.
- **FR-017**: A confirmation MUST cover only the versions whose notes were shown, and MUST NOT stop the module from following later versions.
- **FR-018**: A version set explicitly on a module MUST install without waiting.

**On servers** *(OD-2)*

- **FR-019**: A server's page MUST show the important notes of an offered update of its module, and say that it is not installed yet.
- **FR-020**: After the update, the server's page MUST keep showing those notes until someone who may change the server dismisses them.
- **FR-021**: The notice MUST say which version the server really runs, also when the server waits before taking a new version.
- **FR-022**: Anyone who may see the server MUST see the notice. It MUST NOT reveal other servers or let the reader update the module.

**After an update**

- **FR-023**: The notes of an installed module MUST stay readable from the Modules page, also when its source is unreachable.
- **FR-024**: The audit log MUST record who confirmed an important update, and from which version to which.

**Safety and quality**

- **FR-025**: Notes MUST be treated as untrusted text: no code, no outside content loaded, links marked as leading outside.
- **FR-026**: Notes MUST follow the source's signature rule, like the rest of the module.
- **FR-027**: The new screens MUST follow the panel's design process, themes, translations, keyboard and screen reader support, and work on a phone.
- **FR-028**: Existing modules without notes MUST keep installing and updating on new panels, and modules with notes MUST keep installing on older panels.
- **FR-029**: The Project Zomboid 2.0.0 note, with its copy steps, MUST be the first important note shipped.

### Key Entities

- **Release note**: belongs to one version of one module; text, important or not, optional date.
- **Module history**: all release notes a module version carries, ordered by version.
- **Update confirmation**: who accepted the important notes, for which installed module, from which version to which, and when.
- **Server notice**: the important notes that concern one server, whether the update is installed yet, and whether it was dismissed.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: No version with an important note is installed from the panel's pages, or by itself, without a recorded confirmation. Deliberate choices made outside those pages (files, `kubectl`, a script on the older update call) are not stopped.
- **SC-002**: For an update that skips five versions, all five notes are visible in the window without leaving it.
- **SC-003**: In a trial with the Project Zomboid update, at least 4 of 5 people who run servers can say what to do before updating, without help and within two minutes of clicking **Upgrade**.
- **SC-004**: An update without important notes takes one more click than today, and no more.
- **SC-005**: Every new version of an official module published after this ships has a note.
- **SC-006**: Someone who missed the window finds the notes of the installed version from the Modules page in under 30 seconds.
- **SC-007**: All modules published before this feature still install and update.

## Assumptions

- Module notes are separate from Gameplane's own changelog, which keeps covering module changes shipped in a release.
- Notes start with this feature. Older versions are not filled in, except where a step still matters, as for Project Zomboid.
- Notes show in the language the author wrote. Labels, buttons and messages around them are translated.
- "Important" is the only level. The author decides; Gameplane does not guess from version numbers.
- Permissions stay as they are: whoever may update a module may confirm its update.

### Out of scope

- Doing the needed steps for the owner, such as copying a world or taking a backup first.
- Email, chat or phone notifications about module updates.
- Going back to an older module version from the panel, and choosing a version other than the newest.
- Notes for game versions, mods, modpacks, themes or Gameplane itself.
- Changing how servers take a new module version.
