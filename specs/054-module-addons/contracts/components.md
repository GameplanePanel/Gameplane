# Contract: shared components

Every component has its own loading, empty, stale and failed state (FR-011), follows theme, language and mobile layout, and works by keyboard. An author sets data and options, never colors or sizes.

| Component | Main properties | Notes |
|---|---|---|
| `section` | `title`, `children` | Groups; two columns on wide screens |
| `tabs` | `items[]` | Address keeps the open tab |
| `table` | `source`, `columns[]`, `search`, `sort`, `filters[]`, `rowScreen`, `actions[]` | Windowed beyond 100 rows |
| `playerList` | `source`, `offlineSource`, `rowScreen`, `actions[]` | Table preset; name, ID, ping, time, health; addresses only for users with console rights |
| `playerDetails` | `source`, `actions[]`, `tabs` | Names, sessions, notes, actions received |
| `feed` | `event` or `source`, `channels[]`, `reply` | Chat and events; pauses when scrolled up; reply uses `game.chatOut` |
| `stat` | `source`, `field`, `unit`, `warnAbove`, `warnBelow` | Number tile |
| `chart` | `source`, `fields[]`, `ranges` | Lines over time; gaps stay gaps |
| `form` | `action`, `fields` | Fields from the action's parameters |
| `actionButton` | `action`, `confirm` | `danger` actions always ask |
| `listEditor` | `source`, `add`, `remove`, `columns[]` | Bans, words, exempt players |
| `ruleEditor` | `templates[]` | Triggers and effects of this addon only; "Test" button; execution log |
| `scheduleEditor` | `templates[]` | Next three run times in the chosen time zone |
| `executionLog` | `rule` | |
| `notice` | `level`, `text`, `when`, `link` | For example "needs Oxide", with a link to Mods |
| `empty` | `text`, `action` | |
| `custom` | `name` | See [frame-bridge.md](frame-bridge.md) |

Common to all: `showWhen` (a comparison on a source field; no expressions), `title`, `help`.

Behaviour rules:

- An action a user has no right to is not shown; the API refuses it as well.
- Values from the game are always shown as text.
- Data older than three times its `maxAge` is marked stale with its time.
- A field that could not be read shows "Could not read" with the source's name; the rest of the component stays.
- A command result is `done`, `failed` with the game's answer, or `unknown`. There is no automatic repeat.
