# External Outreach Tracking

**Last updated**: 2026-12-25
**Feature**: 012 — Documentation Refresh, Comparison Table, and External Outreach

Where Gameplane is listed, where it can be talked about, and what each place
allows. The first table is the submission record required by the
[feature specification](./spec.md) (FR-020 to FR-025). The rest was added on
2026-12-25, see the [contract amendment](./contracts/outreach-todo.md#amendment-2026-12-25).

The maintainer posts and submits everything. Agents only prepare facts and
drafts, and only where the venue accepts AI-written text.

## Read this first

1. **Some places ban AI-written text or AI-assisted projects.** Gameplane is
   built with heavy AI assistance, so check the "AI rule" column before posting.
   Never paste a draft from an agent into Awesome-Selfhosted, Hacker News or
   LinuxFr.
2. **Say how AI was used** everywhere else. Several venues remove posts that
   leave it out.
3. **One venue at a time.** Space posts by a few days and stay around to answer.
4. **Rules change.** "Confirmed" means read on the venue's own site on the date
   shown. Reddit blocks agents and Discord rules are not public, so those rows
   are marked "unconfirmed": read the sidebar or `#rules` before posting.

## Submission status

| Target | Submission URL | Status | Submitted Reference | Notes / History |
|--------|---|---|---|---|
| AlternativeTo | https://alternativeto.net/software/gameplane/ | submitted [2026-10-11] | 2026-10-11 — https://alternativeto.net/software/gameplane/ | Submitted by the maintainer. The date is when the listing was reported, not when the form was sent. Submitted while v0.3.0 was current, so the text is probably out of date, see [Refresh the AlternativeTo listing](#refresh-the-alternativeto-listing). |
| Awesome-Selfhosted | https://github.com/awesome-selfhosted/awesome-selfhosted-data | deferred [2026-09-02, first release 2026-06-22 is under the 4-month minimum; eligible from 2026-10-22] | N/A | Original entry, kept as written. Replaced by the next row. |
| Awesome-Selfhosted (re-evaluated 2026-12-25) | https://github.com/awesome-selfhosted/awesome-selfhosted-data | pending | pending | Old enough now: the rule is "first released more than 4 months ago", and the first GitHub release is v0.2.0-beta.3 of 2026-06-27. If the reviewers count only non-beta releases, v0.3.0 (2026-10-06) passes from 2027-02-06. **The maintainer must write the entry by hand**, see [below](#awesome-selfhosted-facts-only). |
| Awesome-Kubernetes | https://github.com/ramitsurana/awesome-kubernetes | deferred [2026-09-02, 25-star / 3-contributor eligibility rule not verified; revisit in a later release] | N/A | Original entry, kept as written. Replaced by the next row. |
| Awesome-Kubernetes (re-evaluated 2026-12-25) | https://github.com/ramitsurana/awesome-kubernetes/pulls | pending | pending | Now meets the criteria: 26 stars (25 needed), 4 people with commits (3 needed), documentation. The list has 79 open pull requests, so expect a long wait. Draft [below](#awesome-kubernetes-draft). |
| selfh.st | https://selfh.st/submit/ | submitted [2026-11-23] | 2026-11-23 — web form, no public reference | Submitted by the maintainer. Not in the selfh.st app directory on 2026-12-25. |
| Artifact Hub | https://artifacthub.io | pending | pending | No Gameplane package found on 2026-12-25. Steps [below](#artifact-hub-steps). |
| OpenAlternative | https://openalternative.co/submit | pending | pending | Lists open-source alternatives to commercial products, which fits "alternative to CubeCoders AMP". Submission needs a sign-in. Criteria not confirmed. |
| awesome-k8s-resources | https://github.com/tomhuang12/awesome-k8s-resources | deferred [2026-12-25, 26 stars; the guideline is 50, or someone else vouching for the project] | N/A | The 50-star line is "not a strict requirement", but a self-submitted entry under it needs a voucher. |
| GitHub About (description + topics) | https://github.com/GameplanePanel/Gameplane | submitted [2026-09-02] | 2026-09-02 — About box | Checked 2026-12-25: description, website (`https://gameplane.net`) and 18 topics are set. |

## Where to talk about Gameplane

### Good places now

| Venue | Why it fits | Rules for a post | AI rule | Checked | Posted |
|---|---|---|---|---|---|
| [k3s discussions, "Show and tell"](https://github.com/k3s-io/k3s/discussions/categories/show-and-tell) | Single-node k3s is the main target | The category exists and people show their own projects there. Quiet: two posts since October 2026. | None found | 2026-12-25, category and post list only | no |
| [Lemmy, c/selfhosted](https://lemmy.world/c/selfhosted) | Self-hosters, many run Kubernetes | Account at least 30 days old, no exceptions. Fully free and open-source projects are exempt from the 10% self-promotion limit. Do not paste the README next to a link. | Tag the title `[AIP]` and add the [disclosure](#ai-disclosure), or the post is removed | 2026-12-25, confirmed | no |
| [r/selfhosted](https://www.reddit.com/r/selfhosted/) | Largest matching audience | Projects under 3 months go in the megathread; Gameplane is older. Do not over-promote. Next post only with real news, such as a new minor release. | Disclose AI use | 2026-12-25, unconfirmed (third-party copy dated 2026-12-23) | 2026-11-20. A v0.6.0 post was drafted on 2026-12-04; whether it went out is not recorded. |
| [r/homelab](https://www.reddit.com/r/homelab/) | k3s homelabs that also host games | "Project: Software" flair, explain why it matters to a homelab, minimum karma | Disclose AI use in the flair and in the text | 2026-12-25, unconfirmed | no |
| [r/kubernetes](https://www.reddit.com/r/kubernetes/) | Operator and CRD design | Comment in the weekly "show off your new tools and projects" thread, not a new post | Obviously AI-generated comments are removed, a model is fine as a starting point: write it in your own words | 2026-12-25, unconfirmed | no |
| [r/k3s](https://www.reddit.com/r/k3s/) | Main target platform, small community | Not found | Not found | unconfirmed | no |
| [r/admincraft](https://www.reddit.com/r/admincraft/) | Minecraft server admins; Minecraft is the most complete module | One promotional text post a month about your own content, no server ads | Not found | 2026-11-23, unconfirmed | no |
| [Home Operations Discord](https://discord.gg/home-operations) | About 8,600 members running Kubernetes at home, mostly GitOps | Read `#rules`; post once, in the showcase channel if there is one | Not found | unconfirmed | no |
| [dev.to](https://dev.to) | A technical article keeps bringing readers | Real content, "not designed primarily for the purposes of promotion" | Disclose AI assistance; an AI-assisted article must not promote your own business, program or course | 2026-12-25, confirmed | 2026-12-25: [Scaling game servers to zero without losing the player who wakes them](https://dev.to/valgulnecron/scaling-game-servers-to-zero-without-losing-the-player-who-wakes-them-3f7o) |

### Only in the maintainer's own words

| Venue | Rules for a post | AI rule | Checked | Posted |
|---|---|---|---|---|
| [Show HN](https://news.ycombinator.com/showhn.html) | Title starts with "Show HN". Easy to try without sign-up: link the [demo](https://gameplane.net/demo/). Must be non-trivial and personal, no "quickly-generated one-offs". Version updates do not count. Never ask for upvotes. Stay for the comments. | "Please don't put generated text in HN posts"; comments may not be AI-written or AI-edited either | 2026-12-25, confirmed | no |
| [LinuxFr.org](https://linuxfr.org) (in French) | Not an ad platform. Prefers software that has existed for some time. A personal *journal* is a lighter start than a *dépêche*. | Moderators may refuse any text fully or partly AI-generated | 2026-12-25, confirmed | no |

### Later, or low priority

| Venue | What to wait for |
|---|---|
| [r/golang](https://www.reddit.com/r/golang/) | Front-page posts need real-world use and several weeks of work; smaller projects go in the pinned Small Projects thread. AI use must be disclosed and mostly generated work is unwelcome. Post about one Go design topic, not the panel. Unconfirmed. |
| [Lobsters](https://lobste.rs/about) | Needs an invitation. No self-promotion in the first 70 days, then under a quarter of your activity. Confirmed 2026-12-25. |
| [homelab Discord](https://discord.gg/homelab) | About 38,500 members. Rules not public; read them after joining. |
| [r/gameservers](https://www.reddit.com/r/gameservers/) | No rules found. Read the sidebar first. |
| [Product Hunt](https://www.producthunt.com) | Audience is mostly SaaS. Better kept for v1. Never ask for upvotes. |
| [CNCF landscape](https://landscape.cncf.io) | 300 stars. |

### Do not post

| Venue | Reason |
|---|---|
| r/opensource | Since 2026-10-24 it bars projects that use AI, are made with AI or are meant for AI, and projects under one year old. Asking the moderators for an exception after trying to post is reported to bring a **permanent ban**. Sources: [Help Net Security](https://www.helpnetsecurity.com/?p=389020), [Runtime Wire](https://runtimewire.com/article/r-opensource-bars-ai-projects-and-requires-a-year-of-maintenance-for-promotion). |
| Kubernetes Slack | Promotion is treated as spam and there is no showcase channel (checked 2026-11-23). Answering questions as yourself is fine. |

## Suggested order

1. Artifact Hub, Awesome-Kubernetes and OpenAlternative. These are listings, so there is no audience to wear out.
2. k3s "Show and tell", then Lemmy if the account is 30 days old.
3. r/homelab, r/k3s and the r/kubernetes weekly thread, a few days apart.
4. r/admincraft, with a Minecraft-only post.
5. Awesome-Selfhosted, written by hand.
6. Show HN on a weekday with a few free hours, written by hand.
7. r/selfhosted again with the next minor release.

## Facts for every post

Checked 2026-12-25. Recheck the version and counts before posting.

- **What it is:** a Kubernetes-native game server control panel, an open-source alternative to CubeCoders AMP and Pterodactyl. The same install runs on one k3s machine or a multi-node cluster.
- **Version:** v0.6.4 (2026-12-22), pre-v1.
- **License:** AGPL-3.0-or-later. Self-hosted only, no paid tier.
- **Links:** website and docs <https://gameplane.net>, demo <https://gameplane.net/demo/>, code <https://github.com/GameplanePanel/Gameplane>, Discord <https://discord.gg/qg4TAHJjyx>.
- **Games:** v0.6.4 ships 29 games plus Minecraft Proxy. `master` has 34; Minecraft Bedrock, Conan Exiles, Core Keeper, Unturned and Vintage Story come with the next release.
- **Features:** live console, file manager, SFTP, mods from 10 registries, CurseForge and FTB modpacks, restic backups with restore and download, auto-sleep with wake-on-connect, frp/Tailscale/playit.gg tunnels, DNS records, themes, OIDC sign-in, roles and an audit log. Maturity of each: [FEATURES.md](../../FEATURES.md).
- **Say these too:**
  - Pre-v1: keep backups of anything you care about.
  - Games need Kubernetes 1.30 or newer; single-node k3s is enough. The panel can run on Docker Compose, the games cannot.
  - Usage telemetry (daily counts) is on by default for new installs and can be turned off in the Telemetry settings.
  - Built with heavy AI assistance.

### AI disclosure

Lemmy asks for a level per area: hint, assisted, pair or generated. The
maintainer picks the level that is true; delete areas that do not apply.

```text
AI disclosure (Claude):
- Design:
- Implementation:
- Testing:
- Documentation:
- Review:
- Deployment (CI/CD):
```

## Drafts

### Awesome-Kubernetes draft

Pull request to the main list. Its guidelines ask to mention work in progress.

```markdown
* [Gameplane](https://github.com/GameplanePanel/Gameplane) - Game server control panel built on an operator and CRDs, with a web dashboard, backups and scale-to-zero. Runs Minecraft, Valheim, Factorio and other game servers on k3s or larger clusters. Pre-v1.
```

### Awesome-Selfhosted, facts only

Its guidelines say "Machine/LLM-generated contributions are not allowed and
will result in a ban", and the form has a box confirming that a human made the
submission. The entry drafted here on 2026-09-02 was removed for that reason;
do not reuse it from git history. Write the file and the description yourself.

- Rules: [CONTRIBUTING.md](https://github.com/awesome-selfhosted/awesome-selfhosted-data/blob/master/CONTRIBUTING.md) and the [entry template](https://github.com/awesome-selfhosted/awesome-selfhosted-data/blob/master/.github/ISSUE_TEMPLATE/addition.md).
- One new file in `software/`, one entry per pull request. An issue works too.
- Description: your words, under 250 characters.
- Values to look up: website, source code and demo links from the facts above, license `AGPL-3.0`, and the category Pterodactyl uses, "Games - Administrative Utilities & Control Panels".

### Artifact Hub steps

1. Sign in at <https://artifacthub.io> with GitHub.
2. Control panel → Repositories → Add. Kind: Helm charts. Name: `gameplane`. URL: `oci://ghcr.io/gameplanepanel/charts/gameplane`.
3. Optional: the Verified Publisher badge needs an `artifacthub-repo.yml` pushed next to the chart, which is a separate change in this repository.

### Refresh the AlternativeTo listing

```text
Website:      https://gameplane.net
License:      Open Source (AGPL-3.0-or-later)
Description:  Kubernetes-native game server control panel. Runs Minecraft,
              Valheim, Factorio and other game servers on a single k3s machine
              or a multi-node cluster. Live console, file manager, SFTP, mods
              and modpacks, backups, auto-sleep with wake-on-connect, OIDC
              sign-in and roles. Requires Kubernetes 1.30 or newer.
Tags:         Kubernetes, Game Servers, Self-Hosted, Control Panel
Alternative to: CubeCoders AMP, Pterodactyl, Pelican, PufferPanel
```

## GitHub repository About

Set by the maintainer in the repository settings; agents cannot change it.
Live on 2026-12-25:

```text
Kubernetes-native game server control panel. Idle auto-sleep with wake-on-connect, restic backups, OIDC + RBAC, OCI game templates, relay tunnels. Open-source (AGPL-3.0) alternative to CubeCoders AMP and Pterodactyl that runs the same way on a k3s homelab and a multi-node cluster. https://discord.gg/qg4TAHJjyx
```

Topics: `amp-alternative`, `control-panel`, `game-panel`, `game-server`,
`game-server-management`, `game-servers`, `go`, `golang`, `helm`, `homelab`,
`k3s`, `kubernetes`, `kubernetes-operator`, `operator`, `pterodactyl`,
`pterodactyl-alternative`, `react`, `self-hosted`. Two of the 20 slots are free;
`minecraft` and `valheim` were in the first draft and are not set.

## Status vocabulary

- **`pending`** — not submitted yet; the target is eligible.
- **`in-progress [YYYY-MM-DD]`** — submission started.
- **`submitted [YYYY-MM-DD]`** — submission made. Final.
- **`rejected [YYYY-MM-DD, reason]`** — the third party said no. Final.
- **`deferred [YYYY-MM-DD, reason]`** — cannot be submitted yet. Final; a later re-evaluation gets its own row.

Acceptance by the third party goes in "Notes / History" and never changes the
status (FR-023). Each status change is its own `docs:` commit (FR-022). When a
post goes out, record its date and link in the "Posted" column.
