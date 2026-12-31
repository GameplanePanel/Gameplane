# Data model: Cluster pickers with live data

No CRD, database or stored-value change. Every field keeps saving the plain name it saves today.

## Choice list (API answer)

| Field | Type | Meaning |
|---|---|---|
| `available` | bool | the list was read; `false` means nothing can be said about any name |
| `partial` | bool | more entries exist than were returned |
| `items` | list of Choice | sorted by name, no duplicates |
| `manager` | string | address pools only: `metallb`, `cilium`, `none` or `unknown` |

`available: false` always comes with empty `items`.

## Choice

| Field | Type | Meaning |
|---|---|---|
| `name` | string | the value that gets saved |
| `hint` | string, optional | address ranges of a pool |
| `keys` | list of strings | server Secrets only: key names, sorted; never a value |

## Address manager ConfigMap

`gameplane-address-manager`, in each cluster's operator control-plane namespace, written by the chart only.

| Key | Value |
|---|---|
| `manager` | `operator.addressManager` |
| `metalLBNamespace` | `operator.metalLBNamespace` |

Any other `manager` value, or a missing object, reads as `unknown`.

## Picker state (browser)

| State | When | Shown |
|---|---|---|
| Loading | request running, under 5 s, nothing cached | disabled dropdown with the saved value |
| List | `available`, at least one item | dropdown |
| Typing | "Type a name" chosen | text box with "Back to the list" |
| Empty | `available`, no item | text box, "none found" note |
| Unavailable | `available: false`, request failed or 5 s passed | text box, note and Retry |
| Not applied | pools with `manager: none` | text box, note that the preference is saved but not applied |

Rules:

- Saved value in `items`: selected. Not in `items`: kept and shown, marked "not found" only in the List and Empty states, and never while `partial` is true.
- Typing, Empty, Unavailable and Not applied accept exactly what the field accepts today.
- Once the text box is shown because of time or failure, a late answer does not replace it. Retry, or opening the form again, does.
- Changing the cluster in the wizard clears the value and restarts from Loading. Changing the Secret clears a key the new Secret does not have, only when its keys are known.
