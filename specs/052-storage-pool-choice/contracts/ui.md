# Contract: dashboard

Designed in `design.fig` first, then exported; these are the rules the design and the code follow.

## New Server wizard, Configure step

- A "Storage class" dropdown sits beside the size field, full width below it on mobile.
- Options: "Default (`name`)" first and preselected, or "Default" when the name is unknown; then every class by name, with the provisioner as secondary text and a "Cluster default" tag where it applies; "Type a name" is always last and opens a text box in place of the dropdown, with "Back to the list" (053 `contracts/ui.md`).
- A typed name that is not in the list: a warning that the server will wait until that storage exists. It does not block creation.
- The name in the default option is the template's class, else `defaultName`.
- Hint: the storage cannot be changed after the server is created.
- `defaultSource: none` with the default selected and no template class: a warning that the server will wait for storage. It does not block creation.
- Loading: the dropdown is disabled and shows the default; the user can continue.
- `available: false`, a failed request, an empty list or no answer after 5 seconds: the dropdown is replaced by a text box (empty = default), with a message that the list is unavailable and a Retry button. The text is checked as a Kubernetes name.
- Changing the target cluster clears the choice.
- Shown only with `servers:write` in the chosen cluster and namespace, like node placement. A caller with only `servers:create` may set nothing but the size (spec 039).
- The review step has a Storage row with size and storage. The YAML preview shows `storageClassName` only when one is chosen.

## Settings → Resources (OD-3)

- The text field becomes a read-only row with `status.storageClassName`, or "Not created yet" when empty.
- Hint: existing data stays on this storage; to move it, back up and restore onto a new server (link to the docs).
- Saving a new size keeps `storageClassName`, `mountPath`, `extra` and `dataSource`.

All text goes through the i18n packs. The dropdown works by keyboard and has an accessible name.

## Look of every dropdown (maintainer, 2026-12-31)

- The arrow sits inside the box, at its right edge.
- The field whose list is open has the accent border and its arrow points up (`Gameplane/Select Open` in the design). Its list hangs directly below it and is at least as wide as the field.
- The size field takes the width up to the storage class.
