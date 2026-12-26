import { destinationReferences } from "@/lib/destinations";
import { httpAction, useServerActionDecisions } from "@/lib/useServerActionDecisions";
import { hasServerAction, useResourceClient, useResourceTarget, resourceKey, useResourceAccess } from "@/lib/resourceTarget";
import { useLayoutEffect, useRef, useState } from "react";
import { modpackSources, useRegistryProviders } from "@/lib/useRegistryProviders";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Package, X } from "lucide-react";
import { Button, Card, Alert } from "@heroui/react";

import type { GameTemplate, ModpackInstallBody, ModpackView, RegistryProject, RegistryVersion } from "@/types";

import { APIError } from "@/lib/api";
import { errorTextIntl } from "@/lib/errors";
import { resolveGameVersion } from "@/lib/capabilities";
import { versionChoice } from "@/lib/customVersion";
import { gameVersionControl, useTypedSettings } from "./settings/useTypedSettings";
import { RegistryBrowser, RegistryIcon, registryDownloads, providerLabel } from "@/components/registry-browser";
import { ModpackActiveCard } from "@/components/modpack-active-card";
import { ModpackMissingFiles } from "@/components/modpack-missing-files";
import { ModpackVersionPicker, serverVersionSwitch } from "@/components/modpack-version-picker";
import { ModpackConfirmDialog } from "@/components/modpack-confirm-dialog";
import { useOptionalIntl } from "@/lib/i18n/format";
import { defineMessages, type IntlShape, type MessageDescriptor } from "react-intl";

type Banner = { kind: "ok" | "err"; text: string };

// A modpack chosen in the registry browser, waiting for a version pick.
// change is true when the picker switches the pack already on the server.
// allLoaders lists every version the server can run (install only).
type PickerState = { source: string; provider: string; project: string; title: string; pinnedVersionId?: string; change?: boolean; allLoaders?: boolean };

// A chosen version waiting for confirmation. mode is decided by the caller.
type ConfirmState = {
  mode: "install" | "change" | "downgrade";
  source: string;
  provider: string;
  project: string;
  title: string;
  version: RegistryVersion;
};

// Curated Modrinth modpack categories for the filter chips (shown only when
// the active provider is Modrinth).
const MODPACK_CATEGORY_LABELS = defineMessages({
  adventure: { id: "web.routes.tabs.modpacks.category_adventure", defaultMessage: "Adventure", description: "Modpacks: category filter chip for adventure modpacks" },
  technology: { id: "web.routes.tabs.modpacks.category_technology", defaultMessage: "Tech", description: "Modpacks: category filter chip for technology modpacks" },
  magic: { id: "web.routes.tabs.modpacks.category_magic", defaultMessage: "Magic", description: "Modpacks: category filter chip for magic modpacks" },
  optimization: { id: "web.routes.tabs.modpacks.category_optimization", defaultMessage: "Optimized", description: "Modpacks: category filter chip for optimization modpacks" },
  multiplayer: { id: "web.routes.tabs.modpacks.category_multiplayer", defaultMessage: "Multiplayer", description: "Modpacks: category filter chip for multiplayer modpacks" },
});

const MODPACK_CATEGORIES: { value: string; label: MessageDescriptor }[] = [
  { value: "adventure", label: MODPACK_CATEGORY_LABELS.adventure },
  { value: "technology", label: MODPACK_CATEGORY_LABELS.technology },
  { value: "magic", label: MODPACK_CATEGORY_LABELS.magic },
  { value: "optimization", label: MODPACK_CATEGORY_LABELS.optimization },
  { value: "multiplayer", label: MODPACK_CATEGORY_LABELS.multiplayer },
];

// Phases (and pending removals) during which the view is polled.
function modpackInFlight(v: ModpackView | undefined): boolean {
  if (!v) return false;
  return v.phase === "Pending" || v.phase === "BackingUp" || v.phase === "Applying" || v.active?.pendingRemoval === true;
}

function versionNameOf(v: RegistryVersion): string {
  return v.name || v.versionNumber || v.id;
}

// ModpacksTab browses whole modpacks and installs one. Env-mode providers
// (e.g. CurseForge/Modrinth via itzg) pin one version of a pack on the server
// and restart it; the active pack is shown in a card above the browser.
// Deps-mode providers (e.g. Thunderstore) resolve the pack's dependencies and
// install each mod.
export function ModpacksTab({
  name,
  tmpl,
  ns,
  onOpenFiles,
}: {
  name: string;
  tmpl?: GameTemplate;
  ns?: string;
  // Switches to the Files tab; the missing-files notice hides its button without it.
  onOpenFiles?: () => void;
}) {
  const intl = useOptionalIntl();
  const resourceTarget = useResourceTarget({ name, namespace: ns });
  const resourceClient = useResourceClient(resourceTarget);
  const { Servers } = resourceClient;
  const qc = useQueryClient();
  const access = useResourceAccess();
  const canView = hasServerAction(access, "content.view");
  const canBrowse = hasServerAction(access, "content.browse");
  const verified = !!resourceTarget.uid && !!resourceTarget.namespace;

  const providers = tmpl?.spec.capabilities?.mods?.registry?.providers ?? [];
  const live = useRegistryProviders(resourceTarget, resourceClient, canBrowse && verified);
  const sources = modpackSources(tmpl, live.providers);
  const modeFor = (provider: string) => {
    const decl = providers.find(p => p.provider === provider)?.modpacks;
    return decl?.refEnv ? "env" : decl?.mode;
  };
  const hasEnvMode = providers.some(p => modeFor(p.provider) === "env");
  // An installed pack can outlive its original provider. Its independent
  // remove permission still applies on the current server.
  const readActive = canView && (hasEnvMode || hasServerAction(access, "content.packRemove"));
  // Older scoped responses redact refEnv to an empty object. Only an
  // explicit dependency mode can authorize the per-file URL installation path.
  const hasDepsMode = providers.some(p => sources.has(p.provider) && modeFor(p.provider) === "deps");

  const [banner, setBanner] = useState<Banner | null>(null);
  const [busy, setBusy] = useState<{ provider: string; id: string } | null>(null);
  const [picker, setPicker] = useState<PickerState | null>(null);
  const [confirm, setConfirm] = useState<ConfirmState | null>(null);
  const [confirmRemove, setConfirmRemove] = useState(false);
  // All loaders toggle for the browser; off by default.
  const version = useTypedSettings(resourceTarget, "version", hasEnvMode &&
    (canView || canBrowse) && hasServerAction(access, "settings.version.view"));
  const control = gameVersionControl(version.data);
  const maySwitchVersion = control?.editable === true && hasServerAction(access, "settings.version.edit");
  const [showAll, setAllLoaders] = useState(false);
  const allLoaders = maySwitchVersion && showAll;

  const modpackKey = resourceKey(resourceTarget, "modpack", name, ns);
  const serverKey = resourceKey(resourceTarget, "server", name, ns);

  const viewQuery = useQuery({
    queryKey: modpackKey,
    queryFn: ({ signal }) => resourceClient.withSignal(signal).Servers.modpack(name, ns),
    enabled: readActive,
    retry: false,
    refetchInterval: (q) => modpackInFlight(q.state.data) ? 3000 : 10_000,
  });
  const view = readActive && viewQuery.isSuccess ? viewQuery.data : undefined;
  const destination = view?.backupAvailable === true ? destinationReferences([
    {name:view.backupDestination,uid:view.backupDestinationUid},
  ])?.[0] : undefined;
  const viewError = readActive ? viewQuery.error : null;
  if ((!canBrowse || !canView || viewError) && banner) setBanner(null);
  const canInstallDeps = hasDepsMode && verified && canView && canBrowse && !viewError &&
    hasServerAction(access, "content.installUrl");

  const gv = control && resolveGameVersion(control.versionChoices, versionChoice(String(version.data?.fields.version ?? "")));
  const loaderLabel = gv?.loader ? gv.loader.charAt(0).toUpperCase() + gv.loader.slice(1) : "";
  const gameVersion = gv && (gv.gameVersion ?? tmpl?.spec.versions?.find(entry => entry.id === gv.id)?.gameVersion);
  const mcVersionLabel = gameVersion
    ? intl.formatMessage({ id: "web.routes.tabs.modpacks.minecraft_version", defaultMessage: "Minecraft {version}", description: "Modpacks: label for the server's Minecraft version in the active modpack card; {version} is the version number" }, { version: gameVersion })
    : "";
  const mcLabel = [mcVersionLabel, loaderLabel].filter(Boolean).join(" · ");
  const currentVersionId = gv?.id;

  const installMut = useMutation({
    mutationFn: (body: ModpackInstallBody) => Servers.installModpack(name, body, ns, destination?.uid),
    onSuccess: (nv, body) => {
      qc.setQueryData(modpackKey, nv);
      void qc.invalidateQueries({ queryKey: ["fleet"] });
      setConfirm(null);
      setBanner({ kind: "ok", text: intl.formatMessage({ id: "web.routes.tabs.modpacks.banner_set", defaultMessage: "Set modpack {title}. The server is restarting to install it.", description: "Modpacks: banner shown after a modpack is set on the server; {title} is the modpack title" }, { title: body.title ?? body.project }) });
      void qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "modpack-versions") });
      if (body.serverVersion || body.customVersion) {
        void qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "registry-providers") });
        void qc.invalidateQueries({ queryKey: version.queryKey });
      }
      return qc.invalidateQueries({ queryKey: serverKey });
    },
  });

  const removeMut = useMutation({
    mutationFn: (backupFirst: boolean) => Servers.removeModpack(name, backupFirst, ns, destination?.uid),
    onSuccess: (nv) => {
      qc.setQueryData(modpackKey, nv);
      void qc.invalidateQueries({ queryKey: ["fleet"] });
      setConfirmRemove(false);
      return qc.invalidateQueries({ queryKey: serverKey });
    },
  });

  // A withdrawn permission or a target change stops the remaining requests
  // even if dependency resolution or an earlier file install is still pending.
  const currentInstall = useRef<{ controller: AbortController; provider: string; source: string } | null>(null);
  useLayoutEffect(() => () => currentInstall.current?.controller.abort(), [resourceTarget]);
  useLayoutEffect(() => {
    const pending = currentInstall.current;
    if (pending && (!canInstallDeps || sources.get(pending.provider) !== pending.source)) {
      pending.controller.abort();
    }
  });
  const installDeps = useMutation({
    mutationFn: async (v: { p: RegistryProject; provider: string; signal: AbortSignal }) => {
      v.signal.throwIfAborted();
      const client = resourceClient.withSignal(v.signal).Servers;
      const files = await client.modpackDeps(name, v.p.id, v.provider, ns);
      for (const f of files) {
        v.signal.throwIfAborted();
        await client.installMod(name, { url: f.downloadUrl, name: f.filename }, ns);
      }
      return files.length;
    },
    onMutate: (v) => setBusy({ provider: v.provider, id: v.p.id }),
    onSuccess: (count, v) => {
      void qc.invalidateQueries({ queryKey: ["fleet"] });
      if (!v.signal.aborted) setBanner({ kind: "ok", text: intl.formatMessage({ id: "web.routes.tabs.modpacks.banner_installed", defaultMessage: "Installed {title} — {count, plural, one {# mod} other {# mods}}.", description: "Modpacks: banner shown after a modpack's dependency mods are installed; {title} is the modpack title, {count} the number of mods installed" }, { title: v.p.title, count }) });
    },
    onError: (err, { signal }) => {
      if (!signal.aborted) setBanner({ kind: "err", text: errMsg(err, intl) });
    },
    onSettled: () => {
      currentInstall.current = null;
      setBusy(null);
      return qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "mods", name) });
    },
  });

  const activePack = view?.active ?? null;
  const packAction = activePack ? "content.packReplace" : "content.packInstall";
  const canChange = verified && !!view && canBrowse &&
    providers.some(p => sources.has(p.provider) && modeFor(p.provider) === "env") && hasServerAction(access, packAction);
  const canRemove = verified && !!activePack && hasServerAction(access, "content.packRemove");
  const readyToChange = canChange && !modpackInFlight(view);
  const readyToRemove = canRemove && (!modpackInFlight(view) || view?.phase === "BackupFailed");
  const review = JSON.stringify([resourceTarget, maySwitchVersion, currentVersionId, activePack, destination]);
  const [previous, setPrevious] = useState(review);
  if (previous !== review) setPrevious(review);
  const selection = picker ?? confirm;
  if (previous !== review || !readyToChange || (selection && sources.get(selection.provider) !== selection.source)) {
    if (picker) setPicker(null);
    if (confirm) setConfirm(null);
  }
  if (confirmRemove && (previous !== review || !readyToRemove)) setConfirmRemove(false);

  // The active pack's version is only a valid "older than" reference for the
  // same project, and only when it could be read.
  const pinnedFor = (provider: string, project: string): string | undefined =>
    activePack && activePack.provider === provider && activePack.project === project && activePack.pinned
      ? activePack.version
      : undefined;

  const install = (p: RegistryProject, provider: string) => {
    const source = sources.get(provider);
    if (!source) return;
    if (modeFor(provider) === "env" && readyToChange) {
      // The reference the game image installs by: FTB takes the numeric pack
      // id, Modrinth and CurseForge take the slug.
      const project = provider === "ftb" ? p.id : p.slug || p.id;
      setPicker({ source, provider, project, title: p.title, pinnedVersionId: pinnedFor(provider, project), allLoaders });
      return;
    }
    if (!canInstallDeps || modeFor(provider) !== "deps" || currentInstall.current) return;
    const controller = new AbortController();
    currentInstall.current = { controller, source, provider };
    installDeps.mutate({ p, provider, signal: controller.signal });
  };

  const onPicked = (pk: PickerState, v: RegistryVersion, isOlder: boolean) => {
    const sameProject = activePack !== null && activePack.provider === pk.provider && activePack.project === pk.project;
    const mode = sameProject ? (isOlder ? "downgrade" : "change") : "install";
    setPicker(null);
    installMut.reset();
    setConfirm({ source: pk.source, mode, provider: pk.provider, project: pk.project, title: pk.title, version: v });
  };

  const openChangeVersion = () => {
    if (!activePack || !readyToChange || modeFor(activePack.provider) !== "env") return;
    const source = sources.get(activePack.provider);
    if (!source) return;
    setPicker({
      source, provider: activePack.provider,
      project: activePack.project,
      title: activePack.title,
      pinnedVersionId: activePack.pinned ? activePack.version : undefined,
      change: true,
    });
  };

  const openRemove = () => {
    if (!readyToRemove) return;
    removeMut.reset();
    setConfirmRemove(true);
  };

  const confirmErrorText = (err: unknown): string | undefined =>
    err ? errorTextIntl(intl, err, intl.formatMessage({ id: "web.routes.tabs.modpacks.error_request_failed", defaultMessage: "request failed", description: "Modpacks: fallback error text when the error has no message" })) : undefined;

  const showSubtitleNew = hasEnvMode;

  // Set when the picked pack version needs a different server version.
  const switchTo = confirm && maySwitchVersion ? serverVersionSwitch(confirm.version, currentVersionId) : undefined;
  // Spec 050: a custom version target or current version reads "… (custom)".
  const customSuffix = (label: string, custom: boolean) =>
    custom ? intl.formatMessage({ id: "web.routes.tabs.modpacks.custom_version_name", defaultMessage: "{name} (custom)", description: "Modpacks: server version name of a custom version (spec 050) in the confirm dialog, e.g. 1.7.10 · Forge (custom); {name} is the version and loader" }, { name: label }) : label;
  const serverVersionChange =
    confirm && switchTo
      ? {
          from: customSuffix(gv?.displayName || gv?.id || "", !!gv?.custom),
          to: customSuffix(confirm.version.serverVersionName || switchTo, !!confirm.version.customVersion),
        }
      : undefined;

  // The reviewed selection must be exactly the one submitted. The custom
  // version ID is only a comparison key in the picker.
  const packBody: ModpackInstallBody | null = confirm ? {
    provider: confirm.provider, project: confirm.project, version: confirm.version.id,
    title: confirm.title, versionName: versionNameOf(confirm.version),
    ...(switchTo && (confirm.version.customVersion
      ? { customVersion: confirm.version.customVersion }
      : { serverVersion: switchTo })),
  } : null;
  const operation = confirmRemove ? "DELETE /servers/{name}/modpack" : "POST /servers/{name}/modpack";
  const packRequest = httpAction(confirmRemove ? "content.packRemove" : packAction, operation);
  const allowed = useServerActionDecisions(resourceTarget, (confirmRemove ? readyToRemove : confirm && readyToChange) ? {
    change: {...packRequest, value: {...packBody, backupFirst:false}},
    withBackup: {...packRequest, value:{...packBody, backupFirst:true}},
  } : {});
  const denied = !allowed.checking && !allowed("change")
    ? intl.formatMessage({ id: "web.routes.tabs.modpacks.change_unavailable", defaultMessage: "This modpack change is unavailable. Review your access and the selected version.", description: "Modpack change or removal did not pass the exact authorization preview" })
    : undefined;
  if (!canView && !canBrowse) return null;
  return (
    <div className="flex h-full flex-col gap-4 p-6">
      {view?.active && (
        <ModpackActiveCard
          view={view}
          mcLabel={mcLabel}
          canManage={canChange && sources.has(view.active.provider) && modeFor(view.active.provider) === "env"}
          canRemove={canRemove}
          onChangeVersion={openChangeVersion}
          onRemove={openRemove}
        />
      )}

      {viewError && (
        <Alert status="danger">
          <Alert.Content>
            <Alert.Description className="text-sm">{errMsg(viewError, intl)}</Alert.Description>
          </Alert.Content>
        </Alert>
      )}

      {view && <ModpackMissingFiles view={view} onOpenFiles={onOpenFiles} />}

      {!canBrowse && view && !activePack && <p className="text-sm text-muted">
        {intl.formatMessage({ id: "web.routes.tabs.modpacks.none", defaultMessage: "No modpack is active.", description: "Read-only modpack state when the registry is unavailable to the viewer" })}
      </p>}
      {canBrowse && <header className="space-y-0.5">
        <h2 className="text-sm text-muted">{intl.formatMessage({ id: "web.routes.tabs.modpacks.browse_modpacks", defaultMessage: "Browse modpacks", description: "Modpacks tab: heading of the section where modpacks are browsed from a registry" })}</h2>
        {(canChange || canInstallDeps) && <p className="text-[11px] text-muted">
          {showSubtitleNew
            ? intl.formatMessage({ id: "web.routes.tabs.modpacks.pick_a_pack_and_a_version", defaultMessage: "Pick a pack and a version. The server pins that version and restarts to install it; a restart never upgrades it.", description: "Modpacks tab: hint under the modpacks heading for registries that pin one version of a pack; the server restarts to install it and a restart never upgrades it" })
            : intl.formatMessage({ id: "web.routes.tabs.modpacks.installing_a_modpack_either_pins_it_on", defaultMessage: "Installing a modpack either pins it on the server (and restarts) or adds all of its mods, depending on the registry.", description: "Modpacks tab: hint under the modpacks heading saying an install either pins the modpack and restarts the server, or adds all its mods, depending on the registry" })}
        </p>}
      </header>}

      {canBrowse && canView && banner && (
        <Alert status={banner.kind === "ok" ? "success" : "danger"} className="flex items-start justify-between gap-3">
          <Alert.Content className="flex flex-1 flex-col gap-0.5">
            <Alert.Description className="text-sm">{banner.text}</Alert.Description>
          </Alert.Content>
          <Button variant="ghost" size="sm" onPress={() => setBanner(null)} isIconOnly aria-label={intl.formatMessage({ id: "web.routes.tabs.modpacks.dismiss", defaultMessage: "dismiss", description: "Modpacks tab: icon-only button that closes the result banner; read by screen readers; keep it short" })}>
            <X className="h-3 w-3" />
          </Button>
        </Alert>
      )}

      <div className="min-h-0 flex-1">
        {canBrowse && <RegistryBrowser
          name={name}
          ns={ns}
          type="modpack"
          categories={MODPACK_CATEGORIES.map((c) => ({ value: c.value, label: intl.formatMessage(c.label) }))}
          pillButtons={true}
          allLoaders={allLoaders}
          onAllLoadersChange={setAllLoaders}
          hasAllLoaders={(p) => maySwitchVersion && modeFor(p) === "env"}
          renderItem={(p, provider) => {
            const envMode = modeFor(provider) === "env";
            const canManage = sources.has(provider) && (envMode ? readyToChange : modeFor(provider) === "deps" && canInstallDeps);
            return (
              <Card className="flex flex-row items-center gap-3 p-4">
                <div className="shrink-0">
                  <RegistryIcon url={p.iconUrl} fallback={<Package className="h-9 w-9 rounded p-2 text-muted" />} />
                </div>
                <div className="min-w-0 flex-1">
                  <div className="truncate text-sm font-medium">{p.title}</div>
                  <div className="truncate text-xs text-muted">
                    {[p.author, p.downloads != null ? registryDownloads(intl, p.downloads) : null]
                      .filter(Boolean)
                      .join(" · ")}
                  </div>
                </div>
                {canManage && (
                  <Button
                    size="sm"
                    variant="primary"
                    className="rounded-full"
                    isDisabled={!envMode && busy !== null}
                    onPress={() => install(p, provider)}
                  >
                    {envMode
                      ? intl.formatMessage({ id: "web.routes.tabs.modpacks.install_ellipsis", defaultMessage: "Install…", description: "Modpacks: label of the button that opens the version picker to install a modpack; the ellipsis means more steps follow" })
                      : busy?.provider === provider && busy.id === p.id
                        ? intl.formatMessage({ id: "web.routes.tabs.modpacks.installing", defaultMessage: "Installing…", description: "Modpacks: label of the install button while this modpack is installing" })
                        : intl.formatMessage({ id: "web.routes.tabs.modpacks.install", defaultMessage: "Install", description: "Modpacks: label of the button that installs a modpack" })}
                  </Button>
                )}
              </Card>
            );
          }}
        />}
      </div>

      {picker && readyToChange && (
        <ModpackVersionPicker
          open
          onOpenChange={(o) => {
            if (!o) setPicker(null);
          }}
          name={name}
          ns={ns}
          provider={picker.provider}
          project={picker.project}
          title={picker.title}
          mcLabel={mcLabel}
          pinnedVersionId={picker.pinnedVersionId}
          allLoaders={picker.allLoaders === true}
          currentVersionId={currentVersionId}
          confirmLabel={picker.change ? intl.formatMessage({ id: "web.routes.tabs.modpacks.continue", defaultMessage: "Continue", description: "Modpacks: button that continues from the version picker to the confirmation step" }) : undefined}
          onContinue={(v, isOlder) => onPicked(picker, v, isOlder)}
        />
      )}

      {confirm && packBody && readyToChange && (
        <ModpackConfirmDialog
          open
          onOpenChange={(o) => {
            if (!o && !installMut.isPending) setConfirm(null);
          }}
          mode={confirm.mode}
          packTitle={confirm.title}
          providerLabel={providerLabel(confirm.provider)}
          versionName={versionNameOf(confirm.version)}
          fromVersionName={confirm.mode === "install" ? undefined : activePack?.versionName}
          serverName={name}
          backupAvailable={!!destination && allowed("withBackup")}
          canConfirm={allowed("change")}
          checking={allowed.checking}
          backupDestination={destination?.name}
          pending={installMut.isPending}
          error={installMut.error ? errMsg(installMut.error, intl) : denied}
          serverVersionChange={serverVersionChange}
          onConfirm={({ backupFirst }) => installMut.mutate({ ...packBody, backupFirst })}
        />
      )}

      {confirmRemove && activePack && readyToRemove && (
        <ModpackConfirmDialog
          open
          onOpenChange={(o) => {
            if (!o && !removeMut.isPending) setConfirmRemove(false);
          }}
          mode="remove"
          packTitle={activePack.title}
          providerLabel={providerLabel(activePack.provider)}
          serverName={name}
          backupAvailable={!!destination && allowed("withBackup")}
          canConfirm={allowed("change")}
          checking={allowed.checking}
          backupDestination={destination?.name}
          pending={removeMut.isPending}
          error={confirmErrorText(removeMut.error) ?? denied}
          onConfirm={({ backupFirst }) => removeMut.mutate(backupFirst)}
        />
      )}
    </div>
  );
}

function errMsg(err: unknown, intl: IntlShape): string {
  if (err instanceof APIError) {
    try {
      const parsed = JSON.parse(err.body) as { error?: string };
      if (parsed.error) return parsed.error;
    } catch {
      // fall through
    }
    if (err.status === 403) return intl.formatMessage({ id: "web.routes.tabs.modpacks.error_not_permitted", defaultMessage: "Your role does not allow managing this server.", description: "Modpacks: error shown when the user's role cannot manage this server" });
    return err.body || intl.formatMessage({ id: "web.routes.tabs.modpacks.error_request_failed_status", defaultMessage: "request failed ({status})", description: "Modpacks: fallback error text for an API error with no body; {status} is the HTTP status code" }, { status: String(err.status) });
  }
  return errorTextIntl(intl, err, intl.formatMessage({ id: "web.routes.tabs.modpacks.error_request_failed", defaultMessage: "request failed", description: "Modpacks: fallback error text when the error has no message" }));
}
