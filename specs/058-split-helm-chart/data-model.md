# Data model: Split the Helm chart (spec 058)

No database table and no CRD changes. The feature adds two kinds of ConfigMap and four marks on existing objects.

## Objects

| Object | Made by | Read by | Lifetime |
|---|---|---|---|
| Install record `gameplane-install` | Main chart | Add-on charts at render time | The main release |
| Presence record `gameplane-addon-<name>` | Add-on chart | API (all), operator (`dns`, `node-diagnostics`) | The add-on release |
| Hand-over marks on kept objects | Hand-over step of the main chart | Helm, Argo CD, the upgrade test | Permanent |

Fields are in [contracts/addon-presence.md](contracts/addon-presence.md) and [contracts/handover.md](contracts/handover.md).

## States of one add-on, as the panel sees it

```mermaid
stateDiagram-v2
    [*] --> Absent
    Absent --> Present: record appears (helm install)
    Present --> Present: record changes (helm upgrade)
    Present --> Behind: main install upgraded first
    Behind --> Present: add-on upgraded
    Present --> Absent: record disappears (helm uninstall)
    Present --> Unreadable: unknown schema
    Unreadable --> Present: add-on or panel upgraded
```

`Absent`: the panel does not offer the feature. `Present`, `Behind`: it does. `Unreadable`: it does not, and Admin Settings says why.

## States of one feature of a panel that moves (OD-4)

```mermaid
stateDiagram-v2
    [*] --> OldSetting: release before the split
    OldSetting --> AddOn: upgrade that moves the feature (OD-7)
    OldSetting --> Pending: the move could not install the add-on
    Pending --> AddOn: the same upgrade again, or helm install
    OldSetting --> Refused: old setting on where it cannot move
    Refused --> OldSetting: nothing changed
    OldSetting --> HandedOver: old setting removed, main chart upgraded
    HandedOver --> AddOn: helm install of the add-on
    HandedOver --> HandedOver: later main upgrades
    AddOn --> HandedOver: helm uninstall of the add-on
```

`Pending` is `HandedOver` with the old settings still stored for another try. In both the feature is off and its kept objects exist unchanged. There is no state in which the feature runs from both charts.

## Rules

- A presence record name outside the seven known names is ignored.
- Two add-ons never own the same object: every object on the hand-over list belongs to exactly one add-on.
- The install record and the presence records hold no secret.
