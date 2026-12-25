# Contract: database choice

The first row that matches wins. Rows 1 to 3 do not look at the cluster.

| # | `api.db.driver` | Connection set | Cluster holds | Result |
|---|---|---|---|---|
| 1 | `sqlite` | any | any | SQLite |
| 2 | `postgres` | yes | any | that server, no bundled database |
| 3 | `postgres` | no | any | bundled database |
| 4 | empty | Secret or PostgreSQL `dsn` | any | stop: set `driver` |
| 5 | empty | no | render cannot see the cluster | stop: set `driver` (OD-7) |
| 6 | empty | no | running API uses an own PostgreSQL | stop: its values were dropped |
| 7 | empty | no | SQLite volume and `gameplane-db` | stop: name both and the setting |
| 8 | empty | no | SQLite volume | SQLite |
| 9 | empty | no | `gameplane-db` | bundled database |
| 10 | empty | no | neither | new bundled database |

**SQLite volume** means the claim `gameplane-api-data`, a set `api.storage.existingClaim`, or a running API Deployment started with `--db-driver=sqlite`.

Rows 3, 9 and 10 need CloudNativePG 1.30 or newer, else the render stops. It never falls back to SQLite.

A stop happens while rendering, so nothing in the cluster has changed and the panel keeps running.

## Messages

Each names the fact, the setting and the page. Tests compare the setting names, not the whole text.

- **Row 5**: `This render cannot see the cluster, so it cannot tell a new install from an existing one. Set api.db.driver to sqlite for an install that already runs on SQLite, or to postgres for a new one.`
- **Row 7**: `Namespace <ns> holds a SQLite database (PersistentVolumeClaim gameplane-api-data) and a PostgreSQL database (Cluster gameplane-db). Set api.db.driver to sqlite or postgres to say which one the panel uses.`
- **CloudNativePG**: `The panel database needs CloudNativePG 1.30 or newer, which is not installed. Install it first (<docs link>), or set api.db.driver=sqlite.`

## Required tests

Every row, for a combined install; rows 1, 3, 8 and 10 also for a standalone panel. Row 8 runs on data written by the last published release, through `helm upgrade` with each values flag. Applying an offline render with `driver: sqlite` must give the same data.

Tools: Flux installs through Helm and behaves like `helm upgrade`. Argo CD, `helm template` and `helm diff` without cluster access hit row 5.
