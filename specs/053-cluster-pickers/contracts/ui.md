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
| 1, 2 | Address pool | `/address-pools` | "Let the address manager choose" | `manager: none`: text box with the existing "saved but not applied" message |
| 3 | Tunnel, existing Secret | none in the wizard | "None" | empty state: a new server has no Secret yet |
| 4 | Secret name | `/server-secrets` | none | one request per server, shared by all rows |
| 5 | Secret key | `keys` of the Secret in field 4 | none | text box when the Secret is typed or not in the list |
| 6 | Grant namespace | `/managed-namespaces` | none | an "All namespaces" entry replaces the button and is offered only when that button is enabled today; typing `*` keeps today's error |
| 7 | Default namespace | `/managed-namespaces` | none | |

- Opening and saving without touching the field sends the same request body as today.
- In the wizard and the grant form, changing the cluster clears the value.
- Demo mode answers all three reads with sample names.
