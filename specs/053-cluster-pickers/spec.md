# Feature Specification: Cluster pickers with live data

**Feature**: `053-cluster-pickers`
**Status**: Draft; OD-1 settled by the maintainer on 2026-12-21, OD-2 open (see `OPEN-DECISIONS.md`). The text below follows the recommended option of OD-2.
**Asked by**: the maintainer, 2026-12-21 ("make all cluster selection that already exist (ie the current ip pool choice and other) have a dropdown with data from the cluster"; "with fall back to manual").

## Problem

Several dashboard forms ask for the name of something that already exists in
the cluster (a load-balancer address pool, a Secret, a namespace) in an empty
text box. The user has to know the exact name, usually by asking the cluster
admin or running kubectl. A typo is saved without complaint and only shows up
later, for example as "The requested address pool was not found" on a server
that never gets its address.

### Fields covered

Every existing free-text field that names one object in the cluster, from a
read of the dashboard on 2026-12-21 (master `3a8c674`):

| # | Screen | Field | What it names | Where the object lives |
|---|---|---|---|---|
| 1 | New Server wizard | Address pool | Load-balancer address pool | The server's cluster |
| 2 | Server → Settings → Networking | Address pool | Load-balancer address pool | The server's cluster |
| 3 | New Server wizard, tunnel | Or use existing Secret (GitOps) | Secret | The server's namespace |
| 4 | Server → Settings → Environment | Secret name | Secret | The server's namespace |
| 5 | Server → Settings → Environment | Secret key | Key inside the Secret of field 4 | The server's namespace |
| 6 | Module source dialog | Pull secret, Credentials secret (git, HTTP), Public key secret | Secret | Gameplane's control-plane namespace |
| 7 | Theme source dialog | Pull secret, Credentials secret (git, HTTP) | Secret | Gameplane's control-plane namespace |
| 8 | DNS hosted zone form | TSIG Secret name of each secondary | Secret | Gameplane's control-plane namespace |
| 9 | Users, role grant | Namespace | Games namespace | The cluster picked in the same form |
| 10 | Admin settings, General | Default namespace | Games namespace | The panel's own cluster |

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Pick an address pool (Priority: P1)

A server owner exposes a server through a load balancer and opens the Address
pool dropdown. It lists the pools of that server's cluster. They pick one and
save, without knowing its name beforehand.

**Why this priority**: it is the example the maintainer gave, and a wrong pool name leaves a server without an address.

**Independent Test**: on a cluster with two address pools, set each one from the dropdown in the wizard and in Settings → Networking, and check the server gets an address from it.

**Acceptance Scenarios**:

1. **Given** a cluster with pools `public` and `lan`, **When** the user opens the Address pool dropdown in the wizard or in Settings → Networking, **Then** it lists `lan` and `public`, plus a first entry that leaves the choice to the address manager.
2. **Given** a wizard with a second cluster selected, **When** the user switches cluster, **Then** the list is reloaded from the new cluster and a pool picked for the old cluster is cleared.
3. **Given** a server whose saved pool no longer exists, **When** the user opens its settings, **Then** the saved name is still shown, marked as not found, and stays saved unless the user changes it.

---

### User Story 2 - Fall back to typing (Priority: P1)

The list cannot be read, or the name the user needs is not in it. They type
the name by hand, as today.

**Why this priority**: the maintainer asked for it, and without it a read failure would block a form that works today.

**Independent Test**: refuse the panel the right to list address pools, then set a pool by typing it and save.

**Acceptance Scenarios**:

1. **Given** the list cannot be read, **When** the form opens, **Then** the field is a text box with a short note that the list could not be loaded and a way to retry; the rest of the form is usable.
2. **Given** a loaded list without the wanted name, **When** the user chooses "Type a name", **Then** a text box replaces the dropdown, takes any name the field accepts today, and offers a way back to the list.
3. **Given** a cluster with nothing to list, **When** the form opens, **Then** the field is a text box with a note that none were found.

---

### User Story 3 - Pick a Secret for a server (Priority: P2)

A server owner adds an environment variable from a Secret. They pick the
Secret, then the key inside it, from two dropdowns.

**Why this priority**: two exact names are needed today, and the panel refuses most Secrets only after Save.

**Independent Test**: give a server one Secret it owns and leave an unrelated one in the namespace; only the first is offered, and its keys are listed.

**Acceptance Scenarios**:

1. **Given** a namespace with a Secret that belongs to this server and others that do not, **When** the user opens the Secret name dropdown, **Then** only the names the panel would accept on save are listed.
2. **Given** a picked Secret, **When** the user opens the Secret key dropdown, **Then** it lists that Secret's key names and never a value.
3. **Given** a picked key, **When** the user picks another Secret, **Then** a key the new Secret does not have is cleared.

---

### User Story 4 - Pick a Secret in admin forms (Priority: P2)

An admin adds a private module source, a theme source or a secondary DNS
server and picks the Secret from a dropdown.

**Why this priority**: same gain as story 3, for fewer and more expert users.

**Independent Test**: create a registry pull Secret in the control-plane namespace and select it for a module source without typing.

**Acceptance Scenarios**:

1. **Given** Secrets in the control-plane namespace, **When** an admin who may edit module sources opens Pull secret, **Then** only Secrets of a kind that field can use are listed, by name.
2. **Given** a user without the right to change that form, **When** they ask for the list by any route, **Then** they are refused and learn no name.

---

### User Story 5 - Pick a namespace (Priority: P3)

An admin grants a role in one namespace, or sets the default namespace, by
picking from the games namespaces Gameplane manages.

**Why this priority**: most installs have a single games namespace.

**Independent Test**: on an install with two games namespaces, grant a role in the second one from the dropdown.

**Acceptance Scenarios**:

1. **Given** two games namespaces, **When** the admin opens the dropdown, **Then** exactly those two are listed, not every namespace of the cluster.
2. **Given** a role that may be granted on all namespaces of a remote cluster, **When** the admin opens the dropdown, **Then** "All namespaces" is one of the entries, under the same rules as today.

### Edge Cases

- **No address manager set up**: the pool field stays a text box and says that a pool preference is saved but not applied on this cluster (the message Settings → Networking already shows).
- **Cluster offline**: only the lists of that cluster fall back to typing; the form still opens.
- **Slow cluster**: the field shows a loading state and becomes a text box after 5 seconds; a list that arrives later never replaces what the user is typing.
- **Many entries**: more than 10 entries can be filtered by typing part of the name.
- **Entry deleted after the list loaded**: saving behaves as it does today for an unknown name, and the error stays on the field.
- **List read but cut short or partly refused**: the names that were read are listed with a note that the list may be incomplete.
- **Panel in demo mode**: the dropdowns show sample names.

## Requirements *(mandatory)*

### Functional Requirements

**Behaviour shared by every covered field**

- **FR-001**: Each field in the "Fields covered" table MUST be a dropdown filled with names read from the cluster and namespace the form is about, not from the panel's own cluster by default.
- **FR-002**: The list MUST be read when the form opens, or when the cluster, namespace or parent Secret it depends on changes. An object created in the cluster MUST appear the next time the form is opened.
- **FR-003**: Every field MUST keep a way to enter a name by hand: as the last entry of every dropdown ("Type a name"), and directly as a text box when the list cannot be read, is empty, or takes longer than 5 seconds (OD-1).
- **FR-004**: A hand-typed name MUST go through the same checks as today; a dropdown MUST NOT make a value acceptable that is refused today, nor refuse one that is accepted today.
- **FR-005**: Opening and saving a form without touching the field MUST leave the saved value unchanged. A saved value that is not in the list MUST be shown and marked as not found; when the list could not be read it MUST be shown without that mark.
- **FR-006**: An optional field MUST have a first entry for "no choice" that says what happens then (for example "Let the address manager choose") and saves the same as an empty box does today.
- **FR-007**: When the cluster or namespace of a form changes, a value picked for the previous one MUST be cleared.
- **FR-008**: All covered fields MUST look and behave the same, work with keyboard and screen reader, and have their texts translatable. The storage picker of spec 052 follows the same behaviour.

**What each list holds**

- **FR-009**: The address pool lists MUST hold the names Gameplane accepts as a pool preference on that cluster, for each address manager Gameplane supports (MetalLB and Cilium). For Cilium that is the name a pool is matched by, which can differ from the pool object's own name.
- **FR-010**: The Secret lists of server forms MUST hold only Secrets the panel would accept for that server and that user on save. The rule for which Secrets a server may use does not change.
- **FR-011**: The Secret key list MUST hold the key names of the selected Secret.
- **FR-012**: The Secret lists of admin forms MUST hold only Secrets whose kind and key names fit the field, and MUST leave out Secrets that Gameplane creates for its own use.
- **FR-013**: The namespace lists MUST hold only the games namespaces Gameplane manages on that cluster. The existing rules on who may grant what, and where, do not change.

**Privacy**

- **FR-014**: A list MUST be available only to users who may change the field it serves, on that cluster and namespace. Everyone else MUST be refused, without learning any name.
- **FR-015**: No Secret value may reach the browser, a log or an audit entry through this feature; only Secret names and key names.
- **FR-016**: The web-facing panel service MUST NOT gain the right to read Secrets in the control-plane namespace. Names for the admin forms come from the part of Gameplane that already reads those Secrets (OD-2).
- **FR-017**: Any new cluster permission MUST be read-only and limited to the listed object kinds. On a cluster where it is missing (an older install or a restricted one), the field MUST fall back to typing rather than fail.

**Delivery**

- **FR-018**: The dropdown, its text-box fallback and its "not found" state MUST be designed in the dashboard design file before any code, for desktop and mobile widths.
- **FR-019**: The feature MUST work on the panel's own cluster and on registered remote clusters.

### Out of scope

- The StorageClass field in Settings → Resources and storage choice in the wizard: spec 052 owns both.
- Fields that are not the name of one existing object: requested address, hostnames, ports, tolerations and affinity (free-form rules), and names of things being created.
- Control-plane namespace in the Register cluster dialog: the panel has no connection to that cluster yet, so there is nothing to list.
- Collaborators in Settings → Access: they are panel users, not cluster data.
- Fields that already are dropdowns (cluster and namespace in the wizard, backup destinations, templates).
- Creating pools, Secrets or namespaces from a dropdown.
- The mobile app.

### Key Entities

- **Cluster choice list**: the names one field can offer. Belongs to one cluster, sometimes one namespace, and one kind of object; carries whether it was read fully, partly or not at all.
- **Cluster choice**: one entry: a name, and optionally a short hint (such as a pool's address range) that helps tell entries apart.
- **Saved value**: the plain name already stored today. Its format does not change, so nothing needs migrating.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: All ten rows of the "Fields covered" table offer a dropdown filled from the cluster; no covered field is left as text only.
- **SC-002**: On a cluster with pools set up, a user can choose a pool without leaving the dashboard and without typing.
- **SC-003**: With list reading refused, slow or offline, every covered form can still be filled in and saved by typing.
- **SC-004**: Lists show within 2 seconds on a healthy cluster with 500 Secrets in the namespace, and no form waits more than 5 seconds for one.
- **SC-005**: Saving any existing server, source, zone or setting without changes, before and after the upgrade, stores identical values.
- **SC-006**: For each list, a user without the right to change its field gets no names, and no response contains a Secret value; both are checked by automated tests.
- **SC-007**: Choosing any listed Secret for a server never ends in a "not permitted" refusal on save.

## Assumptions

- "Cluster selection" means picking something that exists in the cluster, not picking which cluster; choosing the cluster itself is already a dropdown.
- "Fall back to manual" means the typed field of today stays reachable at all times (OD-1).
- Spec 039 (per-server access) rewrites the New Server wizard, Networking, module source and user access screens. Whichever ships second adapts: fields 1, 3, 6 and 9 are covered in the form they have on master when this is built, and a field that 039 removes drops out of the table. FR-014 then follows 039's permissions.
- The panel already refuses, on save, any Secret that does not belong to the server (fields 3 and 4). A server that does not exist yet can own no Secret, so on today's master field 3 has nothing valid to offer in the wizard and the refusal also applies to typed names. That is an existing problem, handled apart from this spec; field 3 shows the empty-list fallback until it is solved.
- MetalLB and Cilium remain the only address managers Gameplane supports.
