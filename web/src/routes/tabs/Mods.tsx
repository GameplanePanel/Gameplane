import { httpAction, useServerActionDecisions, type ActionRequest } from "@/lib/useServerActionDecisions";
import { hasServerAction, useResourceClient, useResourceTarget, resourceKey, useResourceAccess } from "@/lib/resourceTarget";
import { useEffect, useMemo, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowUpCircle, Package, Plus, RotateCw, Trash2, X } from "lucide-react";
import { Button } from "@heroui/react";
import type { GameServer, GameTemplate, InstalledMod, ModUpdate } from "@/types";
import { resolveModVolume } from "@/lib/capabilities";
import { ConfirmDialog } from "@/components/ui/ConfirmDialog";
import { cn, formatBytes, formatRelative } from "@/lib/utils";
import { useOptionalIntl } from "@/lib/i18n/format";
import { INSTALL_MODE_LABELS, errMsg, type Banner, type InstallBody } from "./modContent";
import { BrowseForm, InstallPage } from "./ModInstall";
import { ModsByIdTab } from "./ModIDs";

// ModsTab is the Mods tab's entry point. It's rendered only when the
// template declares spec.capabilities.mods (see serverHasMods). Games
// split into two entirely different UIs here: a template that declares
// idList (its server downloads its own mods given a list of ids — ARK's
// CurseForge ids, Project Zomboid's MOD_IDS, Steam Workshop lists) gets
// the id-managed batch editor; every other game keeps the existing
// file-based list/install/upload flow untouched. The branch happens
// before either side calls a hook, so switching modes cleanly unmounts
// one component and mounts the other rather than reordering hooks within
// one.
export function ModsTab({ name, tmpl, gs, ns }: { name: string; tmpl?: GameTemplate; gs?: GameServer; ns?: string }) {
  const access = useResourceAccess();
  if (!hasServerAction(access, "content.view")) {
    const registry = tmpl?.spec.capabilities?.mods?.registry?.providers?.some(p => !p.modpacksOnly);
    if (!registry || !hasServerAction(access, "content.browse")) return null;
    return <BrowseForm name={name} ns={ns} pending={false} />;
  }
  if (tmpl?.spec.capabilities?.mods?.idList) {
    return <ModsByIdTab name={name} tmpl={tmpl} ns={ns} />;
  }
  return <FileModsTab name={name} tmpl={tmpl} gs={gs} ns={ns} />;
}

// FileModsTab is the generic file-based mod/plugin manager (the original
// ModsTab, unchanged): lists, installs by URL, browses a registry, and
// uploads files into the resolved mods directory.
function FileModsTab({ name, tmpl, gs, ns }: { name: string; tmpl?: GameTemplate; gs?: GameServer; ns?: string }) {
  const intl = useOptionalIntl();
  const resourceTarget = useResourceTarget({ name, namespace: ns });
  const resourceClient = useResourceClient(resourceTarget);
  const { Servers } = resourceClient;
  const qc = useQueryClient();
  const access = useResourceAccess();
  const verified = !!resourceTarget.uid && !!resourceTarget.namespace;
  const can = (action: string) => verified && hasServerAction(access, "content." + action);

  const caps = tmpl?.spec.capabilities?.mods;
  // URL installs need the module's install (allowlist) block; uploads only
  // need a mods directory, so the install page is reachable whenever the
  // template declares mods at all.
  const canInstall = !!caps?.install && can("installUrl");
  const canUpload = can("upload");
  const canBrowse = !!caps?.registry?.providers?.some(p => !p.modpacksOnly) && can("browse");
  const canInstallProject = canBrowse && can("install");
  const canManage = canInstallProject || canInstall || canUpload;
  const canOpen = canBrowse || canManage;

  // The active version+loader fully implies which mod volume this server
  // manages — surface it as a header label (no selector). For the legacy
  // single-path model this is just the path.
  const active = resolveModVolume(tmpl, gs);
  const activeLabel = active
    ? [active.versionLabel ?? active.loader, active.path].filter(Boolean).join(" · ")
    : null;

  const [browsing, setBrowsing] = useState(false);
  const [confirmRemove, setConfirmRemove] = useState<InstalledMod | null>(null);
  const [banner, setBanner] = useState<Banner | null>(null);

  const { data, isFetching, isError, error: listError, refetch } = useQuery({
    queryKey: resourceKey(resourceTarget, "mods", name, ns),
    queryFn: ({ signal }) => resourceClient.withSignal(signal).Servers.mods(name, ns),
    refetchInterval: 10_000,
    retry: false,
  });
  const mods = !isError ? data : undefined;
  if (isError && banner) setBanner(null);
  const canRemove = can("remove") && !!mods;
  if (confirmRemove && (!canRemove || !mods?.includes(confirmRemove))) setConfirmRemove(null);
  if (browsing && (!canOpen || isError)) setBrowsing(false);

  // Update check is on demand (button), not on mount — it fans out to
  // external registries server-side, so the tab shouldn't trigger it on
  // every visit. Results stay cached for the session.
  const updates = useQuery({
    queryKey: resourceKey(resourceTarget, "mod-updates", name, ns),
    queryFn: ({ signal }) => resourceClient.withSignal(signal).Servers.modUpdates(name, ns),
    enabled: false,
  });
  const checked = canBrowse && mods && updates.isSuccess ? updates.data : undefined;
  const updateByName = useMemo(() => {
    const out = new Map<string, ModUpdate>();
    for (const u of checked?.updates ?? []) {
      const current = mods?.find(mod => mod.name === u.name)?.meta;
      if (current && current.provider === u.provider && current.projectId === u.projectId && current.versionId === u.installedVersionId) out.set(u.name, u);
    }
    return out;
  }, [checked, mods]);

  const updateRequests: Record<string, ActionRequest> = {};
  if (can("update")) {
    for (const u of updateByName.values()) if (u.file.downloadUrl && !u.file.requiresAuth) updateRequests["update:" + u.name] = {
      ...httpAction("content.update", "POST /servers/{name}/mods/install"),
      value: {provider: u.provider, project: u.projectId, version: u.latestVersionId, file: u.file.downloadUrl},
    };
  }
  const updateAllowed = useServerActionDecisions(resourceTarget, updateRequests);
  const canUpdateAll = updateByName.size > 0 && [...updateByName.keys()].every(id => updateAllowed("update:" + id));
  const running = useRef<AbortController | null>(null);
  useEffect(() => () => running.current?.abort(), [resourceTarget, canUpdateAll]);

  // Install stays on the browse page (so you can add several); the banner
  // reports each result and the installed list refreshes underneath.
  const install = useMutation({
    mutationFn: (body: InstallBody) => Servers.installMod(name, body, ns),
    onSuccess: (mod, body) => {
      void qc.invalidateQueries({ queryKey: ["fleet"] });
      setBanner({ kind: "ok", text: body.replaces
        ? intl.formatMessage({ id: "web.routes.tabs.mods.banner_updated_to", defaultMessage: "Updated to {name}", description: "Mods: banner shown after a mod is updated to a new file; {name} is the mod name" }, { name: mod.name })
        : intl.formatMessage({ id: "web.routes.tabs.mods.banner_installed", defaultMessage: "Installed {name}", description: "Mods: banner shown after a mod is installed; {name} is the mod name" }, { name: mod.name }) });
      if (body.replaces && checked) void updates.refetch();
      return qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "mods", name) });
    },
    onError: (err) => setBanner({ kind: "err", text: errMsg(err, intl) }),
  });

  // upgradeBody maps one available update to the install request that
  // applies it: the new file lands first, then the old one is removed.
  const upgradeBody = (u: ModUpdate): InstallBody => ({
    url: u.file.downloadUrl,
    name: u.file.filename,
    replaces: u.name,
    meta: {
      provider: u.provider,
      projectId: u.projectId,
      projectName: u.projectName,
      versionId: u.latestVersionId,
      versionNumber: u.latestVersionNumber,
      loader: active?.loader,
    },
  });

  const upload = useMutation({
    mutationFn: (file: File) => Servers.uploadMod(name, file, ns),
    onSuccess: (mod) => {
      void qc.invalidateQueries({ queryKey: ["fleet"] });
      setBanner({ kind: "ok", text: intl.formatMessage({ id: "web.routes.tabs.mods.banner_uploaded", defaultMessage: "Uploaded {name}", description: "Mods: banner shown after a mod file is uploaded; {name} is the mod name" }, { name: mod.name }) });
      return qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "mods", name) });
    },
    onError: (err) => setBanner({ kind: "err", text: errMsg(err, intl) }),
  });

  const updateAll = useMutation({
    mutationFn: async ({ items, signal }: { items: ModUpdate[]; signal: AbortSignal }) => {
      // Sequential on purpose: each install is a download on the agent;
      // parallel requests would just contend on the same volume.
      for (const u of items) {
        signal.throwIfAborted();
        await resourceClient.withSignal(signal).Servers.installMod(name, upgradeBody(u), ns);
      }
      return items.length;
    },
    onSuccess: (n) => {
      void qc.invalidateQueries({ queryKey: ["fleet"] });
      setBanner({ kind: "ok", text: intl.formatMessage({ id: "web.routes.tabs.mods.banner_updated_count", defaultMessage: "Updated {count, plural, one {# mod} other {# mods}}", description: "Mods: banner shown after updating mods; {count} is the number of mods updated" }, { count: n }) });
      void updates.refetch();
      return qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "mods", name) });
    },
    onError: (err, { signal }) => {
      if (!signal.aborted) {
        setBanner({ kind: "err", text: errMsg(err, intl) });
        void updates.refetch();
      }
      return qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "mods", name) });
    },
    onSettled: () => { running.current = null; },
  });

  const remove = useMutation({
    mutationFn: (mod: string) => Servers.removeMod(name, mod, ns),
    onSuccess: (_void, mod) => {
      void qc.invalidateQueries({ queryKey: ["fleet"] });
      setConfirmRemove(null);
      setBanner({ kind: "ok", text: intl.formatMessage({ id: "web.routes.tabs.mods.banner_removed", defaultMessage: "Removed {name}", description: "Mods: banner shown after a mod is removed; {name} is the mod file name" }, { name: mod }) });
      return qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "mods", name) });
    },
    onError: (err) => {
      setConfirmRemove(null);
      setBanner({ kind: "err", text: errMsg(err, intl) });
    },
  });

  // Dedicated install/browse page (replaces the old popup), matching the
  // Modpacks tab. Rendered after all hooks to keep hook order stable.
  const extensions =
    (active?.loader ? caps?.loaders?.[active.loader]?.extensions : undefined) ??
    caps?.extensions ??
    [];

  if (browsing && canOpen && !isError) {
    return (
      <InstallPage
        name={name}
        ns={ns}
        canInstall={canInstall}
        canBrowse={canBrowse}
        canUpload={canUpload}
        canInstallProject={canInstallProject}
        allowedHosts={caps?.install?.allowedHosts ?? []}
        extensions={extensions}
        pending={install.isPending}
        uploadPending={upload.isPending}
        banner={banner}
        onDismiss={() => setBanner(null)}
        onBack={() => {
          setBrowsing(false);
          setBanner(null);
        }}
        onInstall={(body) => install.mutate(body)}
        onUpload={(file) => upload.mutate(file)}
      />
    );
  }

  return (
    <div className="space-y-6 p-6">
      <header className="flex items-center justify-between gap-3">
        <div className="space-y-0.5">
          <h2 className="text-sm text-muted">
            {mods
              ? intl.formatMessage({ id: "web.routes.tabs.mods.installed_count", defaultMessage: "{count} installed", description: "Mods: heading with the number of installed mods; {count} is that number" }, { count: mods.length })
              : isError
                ? intl.formatMessage({ id: "web.routes.tabs.mods.couldnt_load", defaultMessage: "Couldn’t load mods", description: "Mods: heading shown when the mod list fails to load" })
                : intl.formatMessage({ id: "web.routes.tabs.mods.loading", defaultMessage: "Loading…", description: "Mods: heading shown while the mod list loads" })}
            {checked && updateByName.size > 0 && (
              <span className="text-primary"> {intl.formatMessage({ id: "web.routes.tabs.mods.updates_available", defaultMessage: "· {count, plural, one {# update} other {# updates}} available", description: "Mods: shown beside the installed count when mods have updates; {count} is the number of mods with an update" }, { count: updateByName.size })}</span>
            )}
          </h2>
          {(activeLabel || checked) && (
            <p className="text-[11px] text-muted" data-testid="mods-active">
              {[activeLabel, checked ? intl.formatMessage({ id: "web.routes.tabs.mods.checked", defaultMessage: "checked {time}", description: "Relative time of the last mod update check" }, { time: formatRelative(checked.checkedAt, intl) }) : null]
                .filter(Boolean)
                .join(" · ")}
            </p>
          )}
        </div>
        <div className="flex items-center gap-2">
          <Button variant="ghost" size="sm" onPress={() => void refetch()} isDisabled={isFetching} aria-label={intl.formatMessage({ id: "web.routes.tabs.mods.refresh", defaultMessage: "Refresh", description: "Mods tab: icon-only button that reloads the mod list and checks for updates; read by screen readers; keep it short" })}>
            <RotateCw className={cn("h-3 w-3", isFetching && "animate-spin")} />
          </Button>
          {canBrowse && !isError && (
            <Button
              variant="outline"
              size="sm"
              onPress={() => void updates.refetch()}
              isDisabled={updates.isFetching || !mods?.some((m) => m.meta && m.meta.provider !== "upload")}
            >
              <RotateCw className={cn("h-3 w-3", updates.isFetching && "animate-spin")} /> {updates.isFetching ? intl.formatMessage({ id: "web.routes.tabs.mods.checking", defaultMessage: "Checking…", description: "Mods: label of the check-for-updates button while checking" }) : intl.formatMessage({ id: "web.routes.tabs.mods.check_updates", defaultMessage: "Check updates", description: "Mods: label of the button that checks installed mods for updates" })}
            </Button>
          )}
          {canUpdateAll && (
            <Button
              size="sm"
              variant="secondary"
              onPress={() => {
                if (running.current) return;
                running.current = new AbortController();
                updateAll.mutate({ items: [...updateByName.values()], signal: running.current.signal });
              }}
              isDisabled={updateAll.isPending || install.isPending}
            >
              <ArrowUpCircle className="h-4 w-4" /> {updateAll.isPending ? intl.formatMessage({ id: "web.routes.tabs.mods.updating", defaultMessage: "Updating…", description: "Mods: label of the update-all button while updates run" }) : intl.formatMessage({ id: "web.routes.tabs.mods.update_all_count", defaultMessage: "Update all ({count})", description: "Mods: label of the button that updates every mod; {count} is how many mods have an update" }, { count: updateByName.size })}
            </Button>
          )}
          {canOpen && !isError && (
            <Button
              size="sm"
              onPress={() => setBrowsing(true)}
            >
              {canManage
                ? <><Plus className="h-4 w-4" /> {intl.formatMessage({ id: "web.routes.tabs.mods.install_mod", defaultMessage: "Install mod", description: "Mods tab: button that opens the form to add a mod" })}</>
                : intl.formatMessage(INSTALL_MODE_LABELS.search)}
            </Button>
          )}
        </div>
      </header>

      {banner && (
        <div
          className={cn(
            "rounded border px-3 py-2 text-sm",
            banner.kind === "ok"
              ? "border-border bg-surface/40 text-fg"
              : "border-danger/40 bg-danger/10 text-danger",
          )}
        >
          <div className="flex items-start justify-between gap-3">
            <span className="font-mono break-all">{banner.text}</span>
            <Button variant="ghost" size="sm" onPress={() => setBanner(null)} isIconOnly aria-label={intl.formatMessage({ id: "web.routes.tabs.mods.dismiss", defaultMessage: "dismiss", description: "Mods tab: icon-only button that closes the message banner; read by screen readers; keep it short" })}>
              <X className="h-3 w-3" />
            </Button>
          </div>
        </div>
      )}

      {isError && !mods && (
        <div className="rounded border border-danger/40 bg-danger/10 px-3 py-2 text-sm text-danger">
          {errMsg(listError, intl)} {intl.formatMessage({ id: "web.routes.tabs.mods.error_retry_separator", defaultMessage: "·", description: "Mods: separator between the list error and the retry button" })} <Button variant="ghost" size="sm" className="underline" onPress={() => void refetch()} aria-label={intl.formatMessage({ id: "web.routes.tabs.mods.retry", defaultMessage: "retry", description: "Mods: label of the retry button after a failed list load" })}>{intl.formatMessage({ id: "web.routes.tabs.mods.retry", defaultMessage: "retry", description: "Mods: label of the retry button after a failed list load" })}</Button>
        </div>
      )}

      {mods && mods.length === 0 ? (
        <div className="flex flex-col items-center gap-2 rounded-lg border border-dashed border-border py-12 text-center">
          <Package className="h-6 w-6 text-muted" />
          <p className="text-sm text-muted">{intl.formatMessage({ id: "web.routes.tabs.mods.no_mods_installed", defaultMessage: "No mods installed.", description: "Mods tab: empty-state text shown when no mods are installed; a hint below it explains how to add one" })}</p>
            {canUpload && (
            <p className="text-xs text-muted">
              {canBrowse && canInstall
                ? intl.formatMessage({ id: "web.routes.tabs.mods.empty_hint_browse", defaultMessage: "Use “Install mod” to search a registry, add one from a URL, or upload a file.", description: "Mods: hint under the empty list when the user can browse, install from a URL and upload" })
                : canInstall
                  ? intl.formatMessage({ id: "web.routes.tabs.mods.empty_hint_install", defaultMessage: "Use “Install mod” to add one from a URL or upload a file.", description: "Mods: hint under the empty list when the user can install from a URL or upload" })
                  : intl.formatMessage({ id: "web.routes.tabs.mods.empty_hint_upload", defaultMessage: "Use “Install mod” to upload a file.", description: "Mods: hint under the empty list when the user can only upload a file" })}
            </p>
          )}
        </div>
      ) : (
        <ul className="space-y-1">
          {mods?.map((m) => {
            const update = updateByName.get(m.name);
            return (
              <li
                key={m.name}
                className="flex items-center justify-between gap-3 rounded border border-border bg-surface/30 px-3 py-2"
              >
                <div className="flex min-w-0 items-center gap-3">
                  <Package className="h-4 w-4 shrink-0 text-muted" />
                  <div className="min-w-0">
                    <div className="flex min-w-0 items-center gap-2">
                      <span className="truncate font-mono text-sm">{m.name}</span>
                      {m.meta ? (
                        <span className="shrink-0 rounded-full border border-border px-2 py-0.5 text-[10px] capitalize text-muted">
                          {[m.meta.provider, m.meta.versionNumber].filter(Boolean).join(" · ")}
                        </span>
                      ) : (
                        <span
                          className="shrink-0 rounded-full bg-surface px-2 py-0.5 text-[10px] text-muted"
                          aria-label={intl.formatMessage({ id: "web.routes.tabs.mods.placed_outside_the_panel_no_update", defaultMessage: "Placed outside the panel — no update checks", description: "Mods tab: accessible label of the grey tag on a mod placed outside the panel; the tag tells the user update checks do not run for it" })}
                        >{intl.formatMessage({ id: "web.routes.tabs.mods.unmanaged", defaultMessage: "unmanaged", description: "Mods tab: grey tag on a mod that was placed outside the panel, meaning no update checks run for it; keep it short" })}</span>
                      )}
                    </div>
                    <div className="text-xs text-muted">
                      {formatBytes(m.size)}
                      {m.modTime ? <> {intl.formatMessage({ id: "web.routes.tabs.mods.modified_relative", defaultMessage: "· {time}", description: "Mods: suffix after a mod's version showing when it was modified; {time} is how long ago" }, { time: formatRelative(m.modTime, intl) })}</> : ""}
                    </div>
                  </div>
                </div>
                <div className="flex shrink-0 items-center gap-2">
                  {update && (
                    <>
                      <span className="rounded-full border border-primary/40 bg-primary/10 px-2 py-0.5 text-[10px] font-medium text-primary">
                        {update.latestVersionNumber || intl.formatMessage({ id: "web.routes.tabs.mods.new_version", defaultMessage: "new version", description: "Mods: stand-in for the latest version number when it is unknown" })} {intl.formatMessage({ id: "web.routes.tabs.mods.available", defaultMessage: "available", description: "Mods tab: word after the latest version number in the update badge, meaning a newer version is available; keep it short" })}</span>
                      {updateAllowed("update:" + update.name) && (
                        <Button
                          size="sm"
                          onPress={() => install.mutate(upgradeBody(update))}
                          isDisabled={install.isPending || updateAll.isPending}
                        >
                          <ArrowUpCircle className="h-3 w-3" /> {intl.formatMessage({ id: "web.routes.tabs.mods.update", defaultMessage: "Update", description: "Mods tab: button on a mod row that updates it to the newer version; keep it short" })}</Button>
                      )}
                    </>
                  )}
                  {canRemove && (
                    <Button
                      variant="ghost"
                      size="sm"
                      aria-label={intl.formatMessage({ id: "web.routes.tabs.mods.remove_mod_aria", defaultMessage: "Remove {name}", description: "Mods: aria-label of the remove button on a mod row; {name} is the mod name" }, { name: m.name })}
                      onPress={() => setConfirmRemove(m)}
                      isDisabled={remove.isPending}
                    >
                      <Trash2 className="h-3 w-3" />
                    </Button>
                  )}
                </div>
              </li>
            );
          })}
        </ul>
      )}

      <ConfirmDialog
        open={confirmRemove !== null && canRemove}
        onOpenChange={(o) => !o && setConfirmRemove(null)}
        title={intl.formatMessage({ id: "web.routes.tabs.mods.remove_mod", defaultMessage: "Remove mod", description: "Mods tab: title of the confirmation dialog that asks before a mod is removed from the server" })}
        description={
          <>{intl.formatMessage({ id: "web.routes.tabs.mods.remove", defaultMessage: "Remove", description: "Mods tab: the word Remove, used as the confirm button of the removal dialog, as the start of its sentence, and as a row button marking a mod for removal; keep it short" })} <span className="font-mono text-fg">{confirmRemove?.name}</span> {intl.formatMessage({ id: "web.routes.tabs.mods.from_the_server_it_will_be_gone_on_the", defaultMessage: "from the server? It will be gone on the next restart.", description: "Mods tab: rest of the removal confirmation sentence after the mod name, saying the mod will be gone on the next restart" })}</>
        }
        confirmLabel={intl.formatMessage({ id: "web.routes.tabs.mods.remove", defaultMessage: "Remove", description: "Mods tab: the word Remove, used as the confirm button of the removal dialog, as the start of its sentence, and as a row button marking a mod for removal; keep it short" })}
        destructive
        busy={remove.isPending}
        onConfirm={() => canRemove && confirmRemove && remove.mutate(confirmRemove.name)}
      />
    </div>
  );
}
