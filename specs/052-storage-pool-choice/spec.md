# Feature Specification: Storage choice for game servers

**Feature**: `052-storage-pool-choice`
**Status**: Draft; OD-1 to OD-3 settled by the maintainer on 2026-12-21 (see `OPEN-DECISIONS.md`)
**Asked by**: the maintainer, 2026-12-21 ("let the user choose on what storage pool the game server will be. currently everything is on the default in my case low capacity ssd and not hdd as most should get"; "not manual select but from a dropdown menu")

"Storage" below means a Kubernetes StorageClass: the name a cluster gives to a pool of disks (for example an SSD pool and an HDD pool).

## Problem

Every server created in the dashboard lands on the default storage. The New Server wizard asks for a size but never for the storage, so on a cluster with a small SSD pool and a large HDD pool everything fills the SSD.

What exists today does not solve it:

- `GameServer.spec.storage.storageClassName` works, but only through kubectl or GitOps at creation.
- The Helm value `operator.gameDataStorage.storageClassName` changes the default for all new servers. It cannot be chosen per server.
- Settings → Resources has a free-text StorageClass field on an existing server. It has no list to pick from, and it does not move the server's data: Kubernetes never changes the class of an existing volume. Only volumes created later (a mod volume for another version) use the new name, which splits one server over two storages.

## User scenarios

### Story 1: pick the storage of a new server (P1)

A user creates a server and picks its storage from a dropdown of the storages the target cluster really has.

**Independent test**: on a cluster with two StorageClasses, create one server on each and check the class of their volumes.

1. **Given** a cluster with `ssd` (default) and `hdd`, **when** the user opens the Configure step, **then** a Storage dropdown lists "Default (ssd)", `hdd`, `ssd` and "Type a name", with the default selected.
2. **Given** the user picks `hdd` and creates the server, **then** all of its volumes (data, extra and mod volumes) are on `hdd`.
3. **Given** the user leaves the default, **then** the server is created exactly as today.
4. **Given** the user switches the wizard to another cluster, **then** the list is that cluster's and the choice returns to the default.
5. **Given** a user who may create servers but not read cluster inventory, **then** the dropdown still works.

### Story 2: see where a server's data is (P2)

A user opens Settings → Resources and sees the storage the server's data is really on, including servers that never chose one.

**Independent test**: open a server created before this feature; its storage name is shown.

1. **Given** a server created with no explicit storage, **then** the page names the storage its data volume uses.
2. **Given** any existing server, **then** the storage cannot be edited there, and the page says that existing data stays where it is.

### Story 3: type a name (P3)

Same behaviour as the pickers of spec 053, where the maintainer chose that a name can always be typed as the last list entry.

1. **Given** a remote cluster whose credentials may not list StorageClasses, **when** the user opens the Configure step, **then** a message says the list is unavailable and a text box accepts a storage name; empty means the default.
2. **Given** a readable list, **when** the user picks the last entry "Type a name" and types one that is not listed, **then** a warning says the server will wait until that storage exists, and creation is allowed.

### Edge cases

- The chosen storage is removed between listing and creating: the server is created and the existing `PVCProvisioningFailed` condition names the missing storage.
- The Helm default is changed after a server exists: its later volumes and its snapshot restores stay on the storage its data is on.
- No StorageClass is marked default and no Helm default is set: the option reads "Default" with no name, and a warning says the server will wait for storage unless one is picked.
- The template names its own storage: "Default" names that one, because it wins over the Helm value.
- A server pinned to a node that the storage cannot serve stays Pending with the scheduler's reason, as today.

## Requirements

- **FR-001**: The New Server wizard's Configure step MUST offer a storage dropdown next to the size, filled from the target cluster's StorageClasses.
- **FR-002**: The first option MUST be the default and be preselected. It MUST name the storage it resolves to when that is known (template, then Helm value, then cluster default) and MUST NOT claim a name when it is not known.
- **FR-003**: Leaving the default MUST write no storage name, so today's precedence and the resulting server are unchanged.
- **FR-004**: The list MUST be readable by a user who may create servers in the selected cluster and namespace, without cluster inventory permission. It returns names, provisioner and default flag only.
- **FR-005**: When the list cannot be read, the wizard MUST still create servers on the default and MUST show a text box for the name directly. When it can be read, the last entry of the dropdown MUST be "Type a name".
- **FR-006**: The wizard MUST warn when a typed name is not in the list, without blocking creation. The operator reports a missing storage in the server's conditions, as today, and the server continues once the storage exists.
- **FR-007**: All volumes of a server MUST use one storage. When a server has no explicit name, volumes created after its data volume follow the data volume, not the current default.
- **FR-008**: A volume-snapshot restore MUST create the new server on the storage of the source server's data volume.
- **FR-009**: The operator MUST report the storage of the data volume in the server's status.
- **FR-010**: Settings → Resources MUST show that storage read-only, and nothing else in the dashboard may change it (OD-3). The API keeps accepting a changed name, which moves nothing (OD-4). Editing the size MUST keep every other storage field.
- **FR-011**: The review step and the YAML preview MUST show the chosen storage.
- **FR-012**: `docs/install.md` MUST explain the dropdown and the Helm default together, and how to move a server by hand: back it up, create a new server on the other storage, restore the backup onto it.

## Success criteria

- **SC-001**: With two storages, a user places a new server on the non-default one without kubectl, Helm or typing a name.
- **SC-002**: Servers created with the default are identical to those created before this feature.
- **SC-003**: Every running server shows the storage its data is on.
- **SC-004**: No server created after this feature has volumes on two storages unless someone set that outside the panel.

## Out of scope

- Moving an existing server to another storage (OD-1).
- A default-storage setting in the panel (OD-2).
- Free space per storage. Most local provisioners do not report it.
- Hiding or renaming StorageClasses, and per-user limits on them.
- Resizing an existing volume. The size field in Settings writes the spec but the operator applies it only at creation; this is an existing gap.
- Storage for upload staging (`backups.uploadStagingStorageClass`), captures and the panel database.
- Dropdowns for other cluster values (spec 053).
