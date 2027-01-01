# Signing key rotations

This page is about the key that signs Gameplane's images and modules. For the
certificates inside an install, see [certificates.md](certificates.md).

Gameplane's cosign signing key has been rotated twice. Each rotation is
cross-signed: the retired key signed the new public key, so anyone who trusted
the old key can confirm the new one is authorized.

| File | Key | Verifies |
| --- | --- | --- |
| [`signing/cosign.pub`](../signing/cosign.pub) | ECDSA P-256, from 2026-12 | **Current** key: v0.6.0 onward, edge images built after the rotation, official modules and themes. <!-- doc-versions: historical --> |
| [`signing/2026-12-03-cosign-legacy.pub`](../signing/2026-12-03-cosign-legacy.pub) | ECDSA P-256, 2026-07 to 2026-12 | v0.2.0-beta.8 through v0.5.0, and the cross-signature over the current key. <!-- doc-versions: historical --> |
| [`signing/2026-07-24-cosign-legacy.pub`](../signing/2026-07-24-cosign-legacy.pub) | Ed25519, retired 2026-07 | v0.2.0-beta.7 and earlier, and the cross-signature over the 2026-07 key. <!-- doc-versions: historical --> |
| [`signing/cosign.pub.legacy-sig`](../signing/cosign.pub.legacy-sig) | — | The 2026-07 key's signature over the current `signing/cosign.pub`. |
| [`signing/2026-12-03-cosign-legacy.pub.legacy-sig`](../signing/2026-12-03-cosign-legacy.pub.legacy-sig) | — | The Ed25519 key's signature over the 2026-07 key. |

## ECDSA P-256 → new ECDSA P-256 (2026-12)

The private half of the 2026-07 key was lost outside CI: only the release
pipeline could still sign with it. A new ECDSA P-256 key replaces it, with the
same type and the same Rekor transparency logging, so nothing about how
signatures are made or checked changes. Before the CI secrets were replaced,
the 2026-07 key signed the new public key one last time.

Verify the cross-signature with openssl:

```sh
base64 -d signing/cosign.pub.legacy-sig > /tmp/xsig.bin
openssl dgst -sha256 -verify signing/2026-12-03-cosign-legacy.pub \
  -signature /tmp/xsig.bin signing/cosign.pub
# → Verified OK
```

Or with cosign:

```sh
cosign verify-blob --key signing/2026-12-03-cosign-legacy.pub --insecure-ignore-tlog \
  --signature signing/cosign.pub.legacy-sig signing/cosign.pub
```

Installs get the new key with the v0.6.0 chart. A v0.5.0 install keeps <!-- doc-versions: historical -->
verifying official modules with the 2026-07 key until it is upgraded, so module
versions first published with v0.6.0 install only after the chart upgrade. <!-- doc-versions: historical -->

## Ed25519 → ECDSA P-256 (2026-07)

Gameplane's cosign signing key was rotated in July 2026 from an **Ed25519** key
to an **ECDSA P-256** key. The rotation is cross-signed: the old key signed the
new key, so anyone who trusted the old key can confirm the new one is authorized.

### Why

Enabling **Sigstore Rekor transparency** (a public, append-only log of every
signing event, so misuse of the project key is detectable) requires a key type
the log accepts. The classic Rekor entry format rejects Ed25519
(`unsupported hash algorithm: "SHA-256" not in [SHA-512]`), and cosign's
blob-signing path panics on Ed25519. ECDSA P-256 uses SHA-256 natively and is
the key type cosign generates by default, so it works cleanly with Rekor.

The retired key vouches for the current one, and each key verifies a different release range:

```mermaid
flowchart LR
  Legacy["Retired Ed25519 key<br/>signing/2026-07-24-cosign-legacy.pub"]
  Current["2026-07 ECDSA P-256 key<br/>signing/2026-12-03-cosign-legacy.pub"]
  Legacy -->|"cross-signature<br/>2026-12-03-cosign-legacy.pub.legacy-sig"| Current
  Legacy -->|"verifies releases before rotation"| Old["Pre-rotation artifacts (keyed, unlogged)"]
  Current -->|"verifies releases until the 2026-12 rotation"| New["2026-07 to 2026-12 artifacts (recorded in Rekor)"]
```

### Verify the cross-signature

Confirm the Ed25519 key endorsed the 2026-07 key. With openssl (portable):

```sh
base64 -d signing/2026-12-03-cosign-legacy.pub.legacy-sig > /tmp/xsig.bin
openssl pkeyutl -verify -pubin -inkey signing/2026-07-24-cosign-legacy.pub -rawin \
  -in signing/2026-12-03-cosign-legacy.pub -sigfile /tmp/xsig.bin
# → Signature Verified Successfully
```

Or with cosign (needs a version ≤ v2.4.3 — newer cosign has Ed25519
`verify-blob` regressions):

```sh
cosign verify-blob --key signing/2026-07-24-cosign-legacy.pub --insecure-ignore-tlog \
  --signature signing/2026-12-03-cosign-legacy.pub.legacy-sig signing/2026-12-03-cosign-legacy.pub
```

### Verifying artifacts

- **From this rotation to v0.5.0:** use `signing/2026-12-03-cosign-legacy.pub` (see <!-- doc-versions: historical -->
  [`install.md`](install.md#verifying-image-signatures)). New signatures are
  recorded in the public Rekor log.
- **Before the rotation:** use `signing/2026-07-24-cosign-legacy.pub` with
  `--insecure-ignore-tlog=true` (those were offline/keyed, unlogged).
