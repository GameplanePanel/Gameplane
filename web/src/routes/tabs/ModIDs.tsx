import { httpAction, useServerActionDecisions, type ActionRequest } from "@/lib/useServerActionDecisions";
import { hasServerAction, useResourceClient, useResourceTarget, resourceKey, useResourceAccess } from "@/lib/resourceTarget";
import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowLeft, Compass, Info, Package, Plus, RotateCcw, RotateCw, TriangleAlert, X } from "lucide-react";
import { Button, Input, Chip } from "@heroui/react";
import type { GameTemplate, ModID, RegistryProject } from "@/types";
import { APIError } from "@/lib/api";
import { RegistryBrowser, RegistryIcon, registryDownloads, providerLabel } from "@/components/registry-browser";
import { cn } from "@/lib/utils";
import { useOptionalIntl } from "@/lib/i18n/format";
import { MOD_CATEGORIES, errMsg, type Banner } from "./modContent";

// modIDPattern mirrors the API's modIDPattern (api/internal/handlers/
// mod_ids.go) and the CRD's ModRef.ID validation — client-side so the Add
// button/input give immediate feedback instead of round-tripping to a 400.
const modIDPattern = /^[A-Za-z0-9._-]{1,64}$/;

// A row's local, unsaved status relative to the last-saved list. "kept"
// mirrors the server; "added" is a new selection not yet saved; "removed"
// is marked for removal but still rendered (dimmed, with Undo) until Save.
type ModIDRowState = "kept" | "added" | "removed";
interface ModIDRow extends ModID {
  state: ModIDRowState;
}

// ModsByIdTab is the mods editor for games whose server downloads its own
// mods given a list of ids (spec.capabilities.mods.idList) — ARK: Survival
// Ascended's CurseForge ids, Project Zomboid's MOD_IDS, generic Steam
// Workshop lists. There is no mods directory and no per-mod file, so the
// file-based list/install/upload UI (FileModsTab) is meaningless here.
//
// Saving changes the game container's env and restarts the server (see
// GameTemplate.spec.capabilities.mods.idList and the operator's env
// projection), so this is a batch-then-save editor: adds/removes are held
// in local `rows` state and only reach the API as a single PUT — never a
// per-row write, which would cost one restart per mod.
export function ModsByIdTab({
  name,
  tmpl,
  ns,
}: {
  name: string;
  tmpl?: GameTemplate;
  ns?: string;
}) {
  const intl = useOptionalIntl();
  const resourceTarget = useResourceTarget({ name, namespace: ns });
  const resourceClient = useResourceClient(resourceTarget);
  const { Servers } = resourceClient;
  const qc = useQueryClient();
  const access = useResourceAccess();
  const verified = !!resourceTarget.uid && !!resourceTarget.namespace;
  const mayBrowse = hasServerAction(access, "content.browse");
  const mayAdd = verified && mayBrowse && hasServerAction(access, "content.install");
  const mayRemove = verified && hasServerAction(access, "content.remove");

  const caps = tmpl?.spec.capabilities?.mods;
  // A registry provider (e.g. ARK declares curseforge) enables in-app
  // browse; the RegistryBrowser itself falls back to a message when the
  // provider is declared but unavailable (e.g. no CurseForge API key) — in
  // either case Add-by-ID below keeps working on its own.
  const provider = caps?.registry?.providers?.find(p => !p.modpacksOnly)?.provider;
  const providerName = provider ? providerLabel(provider) : undefined;

  const [browsing, setBrowsing] = useState(false);
  const [draft, setDraft] = useState<{ rows: ModIDRow[]; version: string }>();
  const [rejected, setRejected] = useState(false);
  const [idInput, setIdInput] = useState("");
  const [banner, setBanner] = useState<Banner | null>(null);

  const { data, isFetching, isError, error: listError, refetch } = useQuery({
    queryKey: resourceKey(resourceTarget, "mod-ids", name, ns),
    queryFn: ({ signal }) => resourceClient.withSignal(signal).Servers.reviewModIDs(name, ns),
    refetchInterval: 10_000,
    retry: false,
  });
  // Keep an edit across transient failures, but do not expose a cached list
  // once this server denies the underlying read.
  const refused = listError instanceof APIError && [401, 403, 404, 409].includes(listError.status);
  const saved = refused ? undefined : data;
  const rows: ModIDRow[] = draft?.rows ?? saved?.ids.map(mod => ({ ...mod, state: "kept" })) ?? [];
  const dirty = !!draft;
  const conflict = dirty && (rejected || (!!saved && saved.version !== draft.version));
  const listAvailable = !!saved?.version && !isError && !conflict;
  const canBrowse = !!saved && !isError && !!provider && mayBrowse;
  const canAdd = listAvailable && mayAdd;
  const canRemove = listAvailable && mayRemove;
  if (refused && draft) setDraft(undefined);
  if (refused && rejected) setRejected(false);
  if (refused && banner) setBanner(null);
  if (refused && idInput) setIdInput("");
  if (browsing && !canBrowse) setBrowsing(false);
  const setRows = (change: (current: ModIDRow[]) => ModIDRow[]) => {
    if (!saved?.version || !listAvailable) return;
    const next = change(rows);
    if (next.some(row => row.state !== "kept")) setDraft({ rows: next, version: saved.version });
    else setDraft(undefined);
  };
  const selectedIDs = rows.filter(r => r.state !== "removed").map(({id, name: label}) => label ? {id, name: label} : {id});
  const adds = rows.some(r => r.state === "added");
  const removes = rows.some(r => r.state === "removed");
  const editable = listAvailable && (!adds || canAdd) && (!removes || canRemove);
  const edits: Record<string, ActionRequest> = {};
  if (editable && adds) edits.add = {...httpAction("content.install", "PUT /servers/{name}/mods/ids"), value: selectedIDs};
  if (editable && removes) edits.remove = {...httpAction("content.remove", "PUT /servers/{name}/mods/ids"), value: selectedIDs};
  const editAllowed = useServerActionDecisions(resourceTarget, edits);
  const canSave = dirty && editable && Object.keys(edits).every(key => editAllowed(key));

  const save = useMutation({
    mutationFn: (version: string) => Servers.setModIDs(name, selectedIDs, ns, version),
    onSuccess: (updated) => {
      void qc.invalidateQueries({ queryKey: ["fleet"] });
      setDraft(undefined);
      setBanner({
        kind: "ok",
        text: intl.formatMessage({ id: "web.routes.tabs.mods.banner_saved_restart", defaultMessage: "Saved — the server will restart to apply {count, plural, one {# mod} other {# mods}}.", description: "Mods: banner shown after the mod list is saved; {count} is the number of mods applied on restart" }, { count: updated.length }),
      });
      return qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "mod-ids", name) });
    },
    onError: async (err) => {
      if (err instanceof APIError && err.status === 412) {
        setRejected(true);
        setBanner(null);
        await refetch();
      } else setBanner({ kind: "err", text: errMsg(err, intl) });
    },
  });

  const discard = () => {
    setDraft(undefined);
    setRejected(false);
    setIdInput("");
    setBanner(null);
  };

  // addModID adds an id to the pending list. Re-adding an id that's
  // currently marked for removal just undoes the removal (the intuitive
  // outcome); adding an id already selected is a no-op.
  const validAddition = (id: string, label?: string) => canAdd && selectedIDs.length < 200 &&
    modIDPattern.test(id) && new TextEncoder().encode(label ?? "").length <= 128 &&
    !selectedIDs.some(mod => mod.id === id);
  const addModID = (id: string, label?: string) => {
    if (save.isPending || !validAddition(id.trim(), label)) return;
    const trimmed = id.trim();
    setRows((prev) => {
      const existing = prev.find((r) => r.id === trimmed);
      if (existing) {
        if (existing.state === "removed") {
          return prev.map((r) => (r.id === trimmed ? { ...r, state: "kept" as const } : r));
        }
        return prev;
      }
      return [...prev, { id: trimmed, name: label, state: "added" as const }];
    });
  };

  // markRemoved drops a never-saved "added" row outright (nothing to
  // undo — it never reached the server); a "kept" row is marked
  // "removed" so it stays visible (dimmed, with Undo) until Save.
  const markRemoved = (id: string) => {
    if (save.isPending) return;
    setRows((prev) =>
      prev.flatMap((r) => {
        if (r.id !== id) return [r];
        if (r.state === "added") return [];
        return [{ ...r, state: "removed" as const }];
      }),
    );
  };

  const undoRemove = (id: string) => {
    if (save.isPending) return;
    setRows((prev) => prev.map((r) => (r.id === id ? { ...r, state: "kept" as const } : r)));
  };

  // Every row renders (a "removed" row stays visible, dimmed, until Save
  // actually drops it); the header count excludes rows marked for removal.
  const selectedCount = rows.filter((r) => r.state !== "removed").length;

  if (browsing && canBrowse) {
    return (
      <div className="flex h-full flex-col gap-4 p-6">
        <header className="space-y-2">
          <Button
            variant="ghost"
            size="sm"
            className="text-xs"
            onPress={() => setBrowsing(false)}
            aria-label={intl.formatMessage({ id: "web.routes.tabs.mods.back_to_selected_mods", defaultMessage: "Back to selected mods", description: "Mods tab: accessible label of the back button that returns from the registry browser to the selected mods list; keep it short" })}
          >
            <ArrowLeft className="h-3.5 w-3.5" /> {intl.formatMessage({ id: "web.routes.tabs.mods.selected_mods", defaultMessage: "Selected mods", description: "Mods tab: visible text of the back button in the registry browser, and the heading of the selected mods list; keep it short" })}</Button>
          <h2 className="text-base font-semibold">{intl.formatMessage({ id: "web.routes.tabs.mods.browse", defaultMessage: "Browse", description: "Mods tab: word Browse that starts the registry browse heading and button; the registry name follows it; keep it short" })} {providerName ?? intl.formatMessage({ id: "web.routes.tabs.mods.registry", defaultMessage: "registry", description: "Mods: fallback name of the mod registry when the provider has no name" })}</h2>
        </header>
        <div className="min-h-0 flex-1">
          <RegistryBrowser
            name={name}
            ns={ns}
            type="mod"
            categories={MOD_CATEGORIES.map((c) => ({ value: c.value, label: intl.formatMessage(c.label) }))}
            renderItem={(p) => (
              <IdModCard
                project={p}
                allowed={validAddition(p.id, p.title)}
                added={rows.some((r) => r.id === p.id && r.state !== "removed")}
                onAdd={() => addModID(p.id, p.title)}
              />
            )}
          />
        </div>
      </div>
    );
  }

  return (
    <div className="space-y-6 p-6">
      <header className="flex items-center justify-between gap-3">
        <div className="space-y-0.5">
          <h2 className="text-sm text-muted">{saved !== undefined
            ? intl.formatMessage({ id: "web.routes.tabs.mods.selected_count", defaultMessage: "{count} selected", description: "Mods: heading with how many mods are selected; {count} is that number" }, { count: selectedCount })
            : isError
              ? intl.formatMessage({ id: "web.routes.tabs.mods.couldnt_load", defaultMessage: "Couldn’t load mods", description: "Mods: heading shown when the mod list fails to load" })
              : intl.formatMessage({ id: "web.routes.tabs.mods.loading", defaultMessage: "Loading…", description: "Mods: heading shown while the mod list loads" })}</h2>
          <p className="text-[11px] text-muted">
            {[tmpl?.spec.displayName, providerName ? intl.formatMessage({ id: "web.routes.tabs.mods.provider_mod_ids", defaultMessage: "{provider} mod IDs", description: "Mods: subtitle line naming the mod provider whose mod IDs are listed; {provider} is the provider name" }, { provider: providerName }) : null].filter(Boolean).join(" · ")}
          </p>
        </div>
        <Button
          isIconOnly
          variant="ghost"
          size="sm"
          onPress={() => void refetch()}
          isDisabled={isFetching}
          aria-label={intl.formatMessage({ id: "web.routes.tabs.mods.refresh", defaultMessage: "Refresh", description: "Mods tab: icon-only button that reloads the mod list and checks for updates; read by screen readers; keep it short" })}
          className="h-auto w-auto"
        >
          <RotateCw className={cn("h-4 w-4", isFetching && "animate-spin")} />
        </Button>
      </header>

      <div className="flex items-start gap-2 rounded-lg border border-border bg-surface/40 p-3 text-xs text-fg">
        <Info className="h-4 w-4 shrink-0 text-muted" />
        <p>{intl.formatMessage({ id: "web.routes.tabs.mods.this_game_s_server_downloads_its_own", defaultMessage: "This game’s server downloads its own mods. Select them here — Gameplane passes the list to the server at launch.", description: "Mods tab: info note at the top of the by-ID mods view saying the game server downloads its own mods and Gameplane passes the list at launch" })}</p>
      </div>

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

      {isError && (
        <div className="rounded border border-danger/40 bg-danger/10 px-3 py-2 text-sm text-danger">
          {errMsg(listError, intl)} {intl.formatMessage({ id: "web.routes.tabs.mods.error_retry_separator", defaultMessage: "·", description: "Mods: separator between the list error and the retry button" })} <Button variant="ghost" size="sm" className="underline" onPress={() => void refetch()} aria-label={intl.formatMessage({ id: "web.routes.tabs.mods.retry", defaultMessage: "retry", description: "Mods: label of the retry button after a failed list load" })}>{intl.formatMessage({ id: "web.routes.tabs.mods.retry", defaultMessage: "retry", description: "Mods: label of the retry button after a failed list load" })}</Button>
        </div>
      )}

      <div className="flex flex-wrap items-center gap-3">
        {canBrowse && (
          <>
            <Button
              variant="outline"
              size="sm"
              onPress={() => setBrowsing(true)}
              isDisabled={save.isPending}
            >
              <Compass className="h-4 w-4" /> {intl.formatMessage({ id: "web.routes.tabs.mods.browse", defaultMessage: "Browse", description: "Mods tab: word Browse that starts the registry browse heading and button; the registry name follows it; keep it short" })} {providerName ?? intl.formatMessage({ id: "web.routes.tabs.mods.registry", defaultMessage: "registry", description: "Mods: fallback name of the mod registry when the provider has no name" })}
            </Button>
            <div className="h-6 w-px bg-border" />
          </>
        )}
        {mayAdd && <div className="flex items-center gap-2">
          <Input
            placeholder={providerName
              ? intl.formatMessage({ id: "web.routes.tabs.mods.paste_provider_mod_id", defaultMessage: "Paste a {provider} mod ID…", description: "Mods: placeholder of the mod ID input when the provider has a name; {provider} is the provider name" }, { provider: providerName })
              : intl.formatMessage({ id: "web.routes.tabs.mods.paste_mod_id", defaultMessage: "Paste a mod ID…", description: "Mods: placeholder of the mod ID input when the provider has no name" })}
            value={idInput}
            onChange={(e) => setIdInput(e.target.value)}
            disabled={!canAdd || save.isPending}
            className="w-56"
            spellCheck={false}
          />
          <Button
            size="sm"
            isDisabled={!validAddition(idInput.trim()) || save.isPending}
            onPress={() => {
              addModID(idInput.trim());
              setIdInput("");
            }}
          >
            <Plus className="h-4 w-4" /> {intl.formatMessage({ id: "web.routes.tabs.mods.add", defaultMessage: "Add", description: "Mods: label of the button that adds a mod to the list" })}</Button>
        </div>}
      </div>

      <div className="space-y-2">
        <h3 className="text-sm font-semibold">{intl.formatMessage({ id: "web.routes.tabs.mods.selected_mods", defaultMessage: "Selected mods", description: "Mods tab: visible text of the back button in the registry browser, and the heading of the selected mods list; keep it short" })}</h3>
        {saved === undefined ? null : rows.length === 0 ? (
          <div className="flex flex-col items-center gap-2 rounded-lg border border-dashed border-border py-12 text-center">
            <Package className="h-6 w-6 text-muted" />
            <p className="text-sm text-muted">{intl.formatMessage({ id: "web.routes.tabs.mods.no_mods_selected", defaultMessage: "No mods selected.", description: "Mods tab: empty-state text in the selected mods list when no mods are selected" })}</p>
            {canAdd && canBrowse && <p className="text-xs text-muted">{intl.formatMessage({ id: "web.routes.tabs.mods.browse", defaultMessage: "Browse", description: "Mods tab: word Browse that starts the registry browse heading and button; the registry name follows it; keep it short" })} {providerName ?? intl.formatMessage({ id: "web.routes.tabs.mods.a_registry", defaultMessage: "a registry", description: "Mods: fallback that reads 'a registry' when the provider has no name" })} {intl.formatMessage({ id: "web.routes.tabs.mods.or_add_a_mod_id", defaultMessage: "or add a mod ID.", description: "Mods tab: end of the empty-state hint that tells the user to browse a registry or add a mod ID" })}</p>}
          </div>
        ) : (
          <ul className="space-y-2">
            {rows.map((r) => (
              <li
                key={r.id}
                className={cn(
                  "flex items-center justify-between gap-3 rounded-lg border border-border bg-card px-3.5 py-3.5",
                  r.state === "removed" && "opacity-60",
                )}
              >
                <div className="flex min-w-0 items-center gap-3">
                  <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded bg-surface">
                    <Package className="h-4 w-4 text-muted" />
                  </div>
                  <div className="min-w-0">
                    <div className={cn("truncate text-sm font-semibold", r.state === "removed" && "line-through")}>
                      {r.name || r.id}
                    </div>
                    {r.name && <div className="truncate text-xs text-muted">{intl.formatMessage({ id: "web.routes.tabs.mods.id_id", defaultMessage: "ID {id}", description: "Mods: label showing a mod's registry ID; {id} is the ID" }, { id: r.id })}</div>}
                  </div>
                </div>
                <div className="flex shrink-0 items-center gap-2">
                  {r.state === "added" && (
                    <Chip size="sm" color="success" variant="soft">{intl.formatMessage({ id: "web.routes.tabs.mods.added", defaultMessage: "Added", description: "Mods: shown when a mod is already in the list (chip or button label)" })}</Chip>
                  )}
                  {r.state === "removed" && (
                    <Chip size="sm" color="warning" variant="soft">{intl.formatMessage({ id: "web.routes.tabs.mods.marked_for_removal", defaultMessage: "Marked for removal", description: "Mods tab: badge on a mod row showing it is marked for removal and will be removed when saved; keep it short" })}</Chip>
                  )}
                  {(canRemove || r.state !== "kept") &&
                    (r.state === "removed" ? (
                      <Button
                        variant="ghost"
                        size="sm"
                        onPress={() => undoRemove(r.id)}
                        isDisabled={!listAvailable || save.isPending}
                      >
                        <RotateCcw className="h-3 w-3" /> {intl.formatMessage({ id: "web.routes.tabs.mods.undo", defaultMessage: "Undo", description: "Mods tab: row button that cancels a pending removal of a mod; keep it short" })}</Button>
                    ) : (
                      <Button
                        variant="ghost"
                        size="sm"
                        onPress={() => markRemoved(r.id)}
                        isDisabled={!listAvailable || save.isPending}
                      >
                        <X className="h-3 w-3" /> {intl.formatMessage({ id: "web.routes.tabs.mods.remove", defaultMessage: "Remove", description: "Mods tab: the word Remove, used as the confirm button of the removal dialog, as the start of its sentence, and as a row button marking a mod for removal; keep it short" })}</Button>
                    ))}
                </div>
              </li>
            ))}
          </ul>
        )}
      </div>

      {(mayAdd || mayRemove || dirty) && <div className="flex flex-wrap items-center justify-between gap-3 border-t border-border pt-4">
        <div className="flex items-center gap-2 text-xs text-warning">
          <TriangleAlert className="h-4 w-4" />
          {conflict
            ? intl.formatMessage({ id: "web.routes.tabs.mods.stale_list", defaultMessage: "The mod list changed on the server. Discard your draft to load the current list.", description: "Another edit invalidated this mod ID draft" })
            : saved && !saved.version
              ? intl.formatMessage({ id: "web.routes.tabs.mods.list_unverified", defaultMessage: "The mod list revision is unavailable. Refresh before editing.", description: "A mod ID edit needs the server's current revision" })
              : intl.formatMessage({ id: "web.routes.tabs.mods.saving_restarts_the_server_to_apply_the", defaultMessage: "Saving restarts the server to apply the new mod list.", description: "Mods tab: warning note above the save bar saying that saving restarts the server to apply the new mod list" })}
        </div>
        <div className="flex items-center gap-2">
          <Button
            variant="ghost"
            size="sm"
            onPress={discard}
            isDisabled={!dirty || save.isPending}
          >{intl.formatMessage({ id: "web.routes.tabs.mods.discard", defaultMessage: "Discard", description: "Mods tab: footer button that throws away unsaved mod list changes; disabled when nothing changed; keep it short" })}</Button>
          <Button
            size="sm"
            onPress={() => { if (canSave && !save.isPending) save.mutate(draft.version); }}
            isDisabled={!dirty || save.isPending || !canSave}
          >
            {save.isPending ? intl.formatMessage({ id: "web.routes.tabs.mods.saving", defaultMessage: "Saving…", description: "Mods: label of the save button while the mod list is saving" }) : intl.formatMessage({ id: "web.routes.tabs.mods.save_changes", defaultMessage: "Save changes", description: "Mods: label of the button that saves the mod list" })}
          </Button>
        </div>
      </div>}
    </div>
  );
}

// IdModCard is one registry-browse result in id-managed mode: no
// version/file picker (unlike FileModsTab's ModCard) — the operator only
// ever needs the provider-native project id, not a specific downloadable
// file, since the *game server itself* fetches the mod at launch.
function IdModCard({
  project,
  added,
  allowed,
  onAdd,
}: {
  project: RegistryProject;
  added: boolean;
  allowed: boolean;
  onAdd: () => void;
}) {
  const intl = useOptionalIntl();
  return (
    <div className="flex items-center gap-3 rounded-md border border-border bg-surface/30 p-2.5">
      <RegistryIcon url={project.iconUrl} fallback={<Package className="h-9 w-9 shrink-0 rounded p-2 text-muted" />} />
      <div className="min-w-0 flex-1">
        <div className="truncate text-sm font-medium">{project.title}</div>
        <div className="truncate text-xs text-muted">
          {[project.author, project.downloads != null ? registryDownloads(intl, project.downloads) : null]
            .filter(Boolean)
            .join(" · ")}
        </div>
      </div>
      {(added || allowed) && <Button
        size="sm"
        variant={added ? "outline" : "primary"}
        isDisabled={added || !allowed}
        onPress={onAdd}
      >
        {added ? intl.formatMessage({ id: "web.routes.tabs.mods.added", defaultMessage: "Added", description: "Mods: shown when a mod is already in the list (chip or button label)" }) : intl.formatMessage({ id: "web.routes.tabs.mods.add", defaultMessage: "Add", description: "Mods: label of the button that adds a mod to the list" })}
      </Button>}
    </div>
  );
}
