import type { GameServer, GameTemplate, GameVersion, ModpackDecl } from "@/types";
import { resolveCustomVersion } from "@/lib/customVersion";

export type ConsoleMode = "rcon" | "pty" | "none";

// resolveConsoleMode mirrors operator.controller.EffectiveConsoleMode so
// the dashboard agrees with the server on which transport to open (and
// whether to show the Console tab at all). Keep in sync with the operator
// helper if its rules change.
export function resolveConsoleMode(tmpl: GameTemplate | undefined): ConsoleMode {
  if (!tmpl) return "rcon";
  if (tmpl.spec.consoleMode) return tmpl.spec.consoleMode;
  const proto = tmpl.spec.rcon?.protocol;
  if (proto === "cli") return "pty";
  if (proto && proto !== "none") return "rcon";
  return "none";
}

// Only request live readings from a protocol that can return replies.
// The agent can send named commands over its CLI pipe, but gets no output.
export function rconAvailable(tmpl: GameTemplate | undefined): boolean {
  const proto = tmpl?.spec.rcon?.protocol;
  return !!proto && proto !== "none" && proto !== "cli";
}

// activeVersion mirrors the operator's resolveVersion: the server's custom
// version (spec 050), else its chosen version, else the template's default,
// else the first, else undefined when the template declares no version
// catalog. A custom selection the template's rule refuses is undefined (the
// operator fails such a server).
export function activeVersion(
  tmpl: GameTemplate | undefined,
  gs: GameServer | undefined,
): GameVersion | undefined {
  if (tmpl?.spec.capabilities?.mods?.activeLoader !== undefined) return undefined;
  return resolveGameVersion(tmpl?.spec, gs?.spec);
}

export function resolveGameVersion(
  options: Pick<GameTemplate["spec"], "versions" | "customVersion"> | undefined,
  selection: Pick<GameServer["spec"], "version" | "customVersion"> | undefined,
): GameVersion | undefined {
  const custom = selection?.customVersion;
  if (custom) {
    const res = resolveCustomVersion(options?.customVersion, custom);
    return res.ok ? res.entry : undefined;
  }
  const versions = options?.versions;
  if (!versions || versions.length === 0) return undefined;
  const chosen = selection?.version;
  if (chosen) return versions.find((v) => v.id === chosen);
  return versions.find((v) => v.default) ?? versions[0];
}

export interface ActiveModVolume {
  path: string;
  displayName?: string;
  loader?: string;
  versionLabel?: string;
}

// resolveModVolume mirrors the operator's resolveCapabilities: it returns the
// mod directory this server actually manages, or undefined when the server has
// no mod manager — no mods block, or a per-loader mods map whose active loader
// has no entry (e.g. a vanilla Minecraft/Terraria server). For the legacy
// single-path model it returns that path.
export function resolveModVolume(
  tmpl: GameTemplate | undefined,
  gs: GameServer | undefined,
): ActiveModVolume | undefined {
  const mods = tmpl?.spec.capabilities?.mods;
  if (!mods) return undefined;
  const loaders = mods.loaders;
  const ver = activeVersion(tmpl, gs);
  const loader = mods.activeLoader ?? ver?.loader;
  if (loaders && Object.keys(loaders).length > 0) {
    const entry = loader && Object.hasOwn(loaders, loader) ? loaders[loader] : undefined;
    if (!entry) return undefined;
    return { path: entry.path, displayName: entry.displayName, loader, versionLabel: ver?.displayName };
  }
  if (mods.path) {
    return { path: mods.path, loader, versionLabel: ver?.displayName };
  }
  return undefined;
}

// serverHasMods reports whether this server should show the Mods tab. An
// idList template (see ModIDListDecl) has no mods directory at all — it
// installs mods by id instead — so resolveModVolume returns undefined for
// it; the tab still shows, rendering the id-managed editor instead of the
// file list (see ModsTab).
export function serverHasMods(
  tmpl: GameTemplate | undefined,
  gs: GameServer | undefined,
): boolean {
  if (tmpl?.spec.capabilities?.mods?.idList) return true;
  return resolveModVolume(tmpl, gs) !== undefined;
}

// The loaders of an image-installed (env-mode) pack whose module does not
// declare modpacks.loaders: Minecraft Java modules older than that field.
// Such a pack replaces the server type, so it never fits vanilla or the
// Bukkit plugin family (paper/spigot/bukkit/purpur).
const DEFAULT_ENV_MODPACK_LOADERS = ["fabric", "forge", "neoforge", "quilt"];

function modpackFitsLoader(packs: ModpackDecl, loader: string): boolean {
  if (packs.loaders?.length) return packs.loaders.includes(loader);
  // A deps-mode pack only adds mods, so any loader that has a mod directory
  // can take it.
  const envMode = packs.mode === "env" || !!packs.refEnv;
  return !envMode || DEFAULT_ENV_MODPACK_LOADERS.includes(loader);
}

// serverHasModpacks reports whether this server should show the Modpacks
// tab: the template declares a registry provider that offers modpacks AND —
// for the per-loader model — the active version's loader can actually run
// one.
export function serverHasModpacks(
  tmpl: GameTemplate | undefined,
  gs: GameServer | undefined,
): boolean {
  const providers = tmpl?.spec.capabilities?.mods?.registry?.providers ?? [];
  const packs = providers.flatMap((p) => p.modpacks ?? []);
  if (packs.length === 0) return false;
  const loaders = tmpl?.spec.capabilities?.mods?.loaders;
  // Per-loader model (e.g. Minecraft): gate on a modpack-capable loader.
  if (loaders && Object.keys(loaders).length > 0) {
    const loader = tmpl?.spec.capabilities?.mods?.activeLoader ?? activeVersion(tmpl, gs)?.loader;
    return !!loader && Object.hasOwn(loaders, loader) && packs.some((p) => modpackFitsLoader(p, loader));
  }
  // No per-loader model → keep the prior template-level behavior.
  return true;
}
