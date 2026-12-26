# Security policy

## Reporting a vulnerability

Please report security problems **privately**. Do not open a public issue,
pull request or discussion for them.

Use GitHub's private vulnerability reporting for this repository:
[report a vulnerability](https://github.com/GameplanePanel/Gameplane/security/advisories/new)
(the **Security** tab, then **Report a vulnerability**). The report is visible
only to you and the maintainers.

This repository takes reports for every part of the project, including the
components that live in their own repositories under
[GameplanePanel](https://github.com/GameplanePanel): the game modules, the
website, `mcp`, `tunnel`, `audit-syslog-bridge`, `capture-sidecar`, `sftp`, `dns`
and the themes.

A useful report includes:

- the Gameplane version, and how it is installed (combined Helm install,
  standalone panel, optional components that are enabled);
- what an attacker needs to start with (no account, a viewer account, a game
  server owner, a compromised game container, network access to a port);
- the steps to reproduce it, and what the attacker gains;
- logs or a proof of concept, with passwords, tokens, kubeconfigs and player
  data removed.

## What to expect

Gameplane is maintained by a small team, so there is no
guaranteed response time. A report is acknowledged, then confirmed or
declined with a reason. A confirmed problem is fixed in private, released,
and then published as a GitHub security advisory that credits the reporter
unless they ask not to be named. Please give the fix time to reach users
before you publish details yourself.

## Supported versions

Gameplane is before v1. Security fixes go into the next release, built from
`master`. Older releases are not patched: upgrade to the latest release to
receive a fix.

## Scope

In scope: the code, container images, Helm chart and official modules and
themes published by this project.

The [security documentation](docs/security.md) describes the threat model and
several limits that are known and documented. A report that restates one of
them is not a new vulnerability, though ideas to remove a limit are welcome as
ordinary issues. Examples:

- a game container and its agent share a process namespace, and a game
  container is not a sandbox for hostile code;
- the audit hash chain is not keyed, so it does not stop someone who can
  already write to the database;
- strict network policies and tenant isolation are optional and off by
  default (see [hardened multi-tenant hosting](docs/hardened-multi-tenant.md));
- signature verification is on by default for the official module and theme
  catalogs only; a module or theme source you add yourself is verified only
  when you configure it;
- the public telemetry receiver accepts unauthenticated reports by design.

Out of scope: vulnerabilities in a game server or a third-party game image
itself, findings that need administrator access to the panel or the cluster to
begin with, and results of automated scanners without a demonstrated impact.

## Verifying what you run

Release images, the chart and the official module bundles are signed with
cosign. The public keys are in [`signing/`](signing/), and the steps are in
[verifying image signatures](docs/install.md#verifying-image-signatures).
