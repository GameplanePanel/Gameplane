# Data model: Changelog when updating a module

## Release note

One entry of `changelog.yaml`; rules in [contracts/changelog-file.md](contracts/changelog-file.md).

| Field | Type | Rule |
|---|---|---|
| version | semantic version | required, unique, not above the module's version |
| date | `YYYY-MM-DD` | optional |
| important | true or false | default false |
| notes | text | required, 1 byte to 8 KiB |

## Module history

All release notes of one bundle, newest first. `modulenotes` offers:

- `Parse(data) (Changelog, error)`
- `Between(installed, target) []Release`: versions above `installed` up to `target`
- `Important(installed, target) []Release`
- `Missing(installed, target, offered) []string`: offered versions in the range without a note
- `Fingerprint([]Release) string`: SHA-256 over the notes in a range, for confirmations

### State of the notes

| State | Meaning | Panel | API update without confirmation | Following module |
|---|---|---|---|---|
| `Available` | file read | shows notes | refused if one is important | held if one is important |
| `None` | the module ships no file | "the author gave no notes" | accepted | installs |
| `Invalid` | damaged or too large | "the notes cannot be read", asks to confirm | refused | held |
| `Unverified` | signature check failed | says so, shows no text, asks to confirm | refused | the install itself fails its signature check, as today |
| empty | not indexed yet by a new enough operator | "notes not loaded yet", asks to confirm | accepted, as today | not applicable |

If the state is `Available` but the stored text cannot be read, the panel and the API treat it as `Invalid`.

## Module (CRD, cluster-scoped)

| Field | Meaning |
|---|---|
| `spec.acceptedVersion` (new, optional) | important notes up to and including this version are confirmed; used only while `spec.version` is empty |
| `status.heldUpdate` (new, optional) | `version`, `digest`, `reason` (`ImportantNotes` or `NotesInvalid`), `importantVersions` |

### States of a following module

```mermaid
stateDiagram-v2
    [*] --> Current
    Current --> Current: ordinary version, installs
    Current --> Held: important or unreadable note ahead
    Held --> Held: newer version offered, still blocked
    Held --> Current: acceptedVersion covers it, installs
    Held --> Current: spec.version set, installs that version
```

`Held` keeps phase `Ready`. The first install is never held.

## ModuleSource catalog entry (`status.modules[]`)

| Field | Meaning |
|---|---|
| `changelogState` (new) | one of the states above |
| `homepage` (new) | the module's homepage from `module.yaml`; shown when there are no notes |
| `importantVersions` (new, at most 50) | important versions in the offered history, newest first |

If a history has more than 50 important versions, the oldest listed one also stands for everything below it: an update that starts under it always asks for a confirmation.

## Stored notes (ConfigMaps in the module namespace)

| Object | Owner | Written when |
|---|---|---|
| `module-changelog-<hash of source and module>` | ModuleSource | the offered digest changes; removed when the module leaves the catalog |
| `<template>-changelog` | GameTemplate | a module version is installed; removed if that version has no file |

Details in [contracts/cluster-objects.md](contracts/cluster-objects.md).

## Update confirmation

Not stored as an object. It is part of the update request, and is kept as an audit entry `module.update_confirmed` with `module`, `source`, `from`, `to` and `notes` (the fingerprint). For a following module, `spec.acceptedVersion` also stays.

## Server notice

Computed when a server's page is read:

- **seen** = annotation `gameplane.local/module-notes-seen`
- **runs** = annotation `gameplane.local/module-version`
- **done** = important notes above *seen*, up to *runs* (from the installed history, or the offered one when the module went back below *runs* and the source offers a newer version than the installed one)
- **ahead** = important notes above the higher of *seen* and *runs*, up to the offered version (from the offered history, or the installed one when nothing newer is offered)
- **dismiss** sets *seen* to *runs*; it never covers *ahead*

| Situation | What shows |
|---|---|
| Offered, not installed | *ahead*, "not installed yet" |
| Module updated, server waits for a request | *ahead*, "this server still runs …" |
| Server runs the new version | *done*, until dismissed |
| Dismissed, nothing new | nothing |
| Server created on the current version | nothing: *seen* starts at *runs* |
| Template not from a module | nothing |
