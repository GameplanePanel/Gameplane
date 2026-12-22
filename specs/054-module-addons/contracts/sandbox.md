# Contract: sandbox

## Pods

Created only while the addon is on and declares a program. Labels: `gameplane.local/addon: <object>`, `gameplane.local/addon-part: gate|program|database`.

| | Gate | Program | Database |
|---|---|---|---|
| Image | `addon-gate` | `addon-runtime`, or the addon's by digest | official `postgres` by digest, plus `addon-gate db-guard` |
| Memory limit | 48 MiB | 96 MiB | 160 MiB, both containers |
| Volume | small `emptyDir` for the journal | none (`/tmp` 16 MiB) | its own claim |
| Secrets | outside secrets, own certificates | own certificate | own certificate |

All: no service account token, non-root, all capabilities dropped, no privilege escalation, `RuntimeDefault` seccomp, read-only root, process limit, no service environment variables, `restricted` pod security. The program and the database have no DNS: `dnsPolicy: None` with an unusable server, and host entries for the services they need.

No kubelet network probes: that would open them to the node. The gate watches the program; the database is probed with a command inside its container.

## Network rules

| Pod | Incoming | Outgoing |
|---|---|---|
| Gate | API and gateway pods on 8443; program on 9443; program and database on canary A (9444) | agent of its own server on 8090; program on 8443; DNS and public addresses on 443, only when an outside service is approved |
| Program | gate on 8443 | gate on 9443 and canary B (9445); database on 5432 |
| Database | program on 5432 | nothing |

Canary A is allowed in by the gate but not out by the program and database. Canary B is allowed out by the program but not in by the gate. If either answers, a direction is not enforced. The database has no outgoing rule, so for it both canaries test the outgoing side.

The game pod gets one owned rule: its gates may reach port 8090.

## Start order

1. Operator checks policy, approvals, image registry, agent support and foreign NetworkPolicies.
2. NetworkPolicies, certificates, services, then the gate. Wait until the gate is ready.
3. Database pod: `sandbox-check`, then PostgreSQL.
4. Program pod: `sandbox-check`, then the program.
5. Gate sends the configuration. Phase `On`.

`sandbox-check` passes when the gate's port 9443 answers (program only) and both canaries stay closed three times over 5 seconds. After 60 seconds it exits with an error; the operator sets `SandboxNotEnforced` and removes program and database.

A change to an owned NetworkPolicy is put back at once. A new foreign policy that selects these pods stops them.

## Identities

| From | To | Certificate | Checked |
|---|---|---|---|
| API, gateway | Gate 8443 | existing API client certificate | agent CA |
| Gate | API, gateway (as server) | signed by the agent CA | server name |
| Gate | Agent 8090 | addon CA, URI name with server UID and addon | see [agent-game-link.md](agent-game-link.md) |
| Program | Gate 9443 | addon CA, name `program` | |
| Gate | Program 8443 | addon CA, name `gate` | |
| Program | Database 5432 | addon CA, database user `addon` (not a superuser) | |

The addon CA key exists only in the operator's memory while it issues the set. All are renewed together 30 days before they end after one year, with a restart of the addon's pods only.

## What a hostile program still can do

Run any command on its own game server, fill its own database up to the limit, and send what it knows to a domain that was approved for it. The maintainer accepted this (OD-2, OD-3) and FR-004 shows it before the addon is turned on.
