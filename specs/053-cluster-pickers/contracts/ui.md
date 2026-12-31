# Contract: dashboard

Designed in `design.fig` first, for desktop and mobile widths, then exported. These are the rules the design and the code follow. States are listed in [../data-model.md](../data-model.md).

## `ClusterPicker`

- Entries in order: the "no choice" entry (optional fields only), the names with their hint as secondary text, "Type a name" always last.
- With more than 10 names a search box filters by part of the name. The "no choice" and "Type a name" entries stay visible while filtering.
- "Type a name" opens a text box in place, focused and holding the current value, with "Back to the list".
- A saved name that is not in the list is its own selected entry, marked "Not found in the cluster".
- `partial`: a note under the field that the list may be incomplete.
- A save error stays attached to the field in every state.
- Label, hint and error are linked to the control in every state. State changes are announced. All entries work by keyboard.
- All text goes through the i18n packs.

## Fields

| # | Field | Source | "No choice" entry | Notes |
|---|---|---|---|---|
| 1, 2, 2b | Address pool | wizard: `/address-pools`; settings: `/servers/{name}/address-pools` | "Let the address manager choose" | `manager: none`: text box with the existing "saved but not applied" message |
| 4 | Secret name | `/servers/{name}/secrets` | none | one request per server, shared by all rows; a row whose saved reference is kept as it is stays disabled and is never marked not found |
| 5 | Secret key | `keys` of the Secret in field 4 | none | text box when the Secret is typed or not in the list |
| 7 | Default namespace | `/admin/config/general/namespaces` | none | read-only without manage access, as today: no request is made |

- Opening and saving without touching the field sends the same request body as today.
- In the wizard, changing the cluster clears the value.
- Demo mode answers all four reads with sample names.
