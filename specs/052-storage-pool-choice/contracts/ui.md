# Contract: dashboard

Designed in `design.fig` first, then exported; these are the rules the design and the code follow.

## New Server wizard, Configure step

- A "Storage" dropdown sits beside the size field, full width below it on mobile.
- Options: "Default (`name`)" first and preselected, or "Default" when the name is unknown; then every class by name, with the provisioner as secondary text and a "Cluster default" tag where it applies.
- The name in the default option is the template's class, else `defaultName`.
- Hint: the storage cannot be changed after the server is created.
- `defaultSource: none` with the default selected and no template class: a warning that the server will wait for storage. It does not block creation.
- Loading: the dropdown is disabled and shows the default; the user can continue.
- `available: false` or a failed request: the dropdown is replaced by a text box (empty = default), with a message that the list is unavailable and a Retry button. The text is checked as a Kubernetes name.
- Changing the target cluster clears the choice.
- The review step has a Storage row with size and storage. The YAML preview shows `storageClassName` only when one is chosen.
- A `class_unknown` refusal is shown in the wizard, and the list is read again.

## Settings → Resources (OD-3)

- The text field becomes a read-only row with `status.storageClassName`, or "Not created yet" when empty.
- Hint: existing data stays on this storage; to move it, back up and restore onto a new server (link to the docs).
- Saving a new size keeps `storageClassName`, `mountPath`, `extra` and `dataSource`.

All text goes through the i18n packs. The dropdown works by keyboard and has an accessible name.
