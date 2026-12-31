import { ModuleTarget } from "@/components/ModuleTarget";
import { useMemo, useState, type ReactNode } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Filter, Plus, Search, Settings2, Upload } from "lucide-react";
import { Button, Input, Label, ListBox, ListBoxItem, Popover, Select } from "@heroui/react";

import { RemoveUploadDialog, useRefreshUploads } from "@/components/modules/ModuleUploadActions";
import { ModuleCard } from "@/components/modules/ModuleCard";
import { ChangelogDialog } from "@/components/modules/ChangelogDialog";
import { InstallDialog } from "@/components/modules/InstallDialog";
import { UpdateDialog } from "@/components/modules/UpdateDialog";
import { UploadModuleDialog } from "@/components/modules/UploadModuleDialog";
import { BuildModuleDialog } from "@/components/modules/BuildModuleDialog";
import { ClusterModuleSources } from "@/components/modules/ModuleSourcesPanel";
import { ConfirmDialog } from "@/components/ui/ConfirmDialog";
import { PageHeader } from "@/components/PageHeader";
import { ErrorCard } from "@/components/ui/ErrorCard";
import { LoadingCard } from "@/components/ui/LoadingCard";
import { Fleet } from "@/lib/fleet";
import { installationVersions, installedEntry, packageVersions, type ModulePermissions } from "@/lib/modulePermissions";
import { Modules, ModuleSources } from "@/lib/endpoints";
import { APIError } from "@/lib/api";
import { verifyForEntry } from "@/lib/verify";
import { categoryFilters, categoryLabel, matchesAllCategories, resolveCategories } from "@/lib/games";
import type { CatalogEntry } from "@/types";
import { cn } from "@/lib/utils";
import { useOptionalIntl } from "@/lib/i18n/format";

// ModulesPage renders the catalog merged across every ModuleSource. The
// install/upgrade/uninstall actions all hit /modules — install creates
// a Module CR, the operator's Module reconciler pulls the bundle and
// materializes the GameTemplate.
export function ModulesPage() {
  return <div className="min-w-0 space-y-4 p-4 sm:p-6">
    <ModuleTarget renderFallback={catalogFallback}>
      {(cluster, access, clusterDisplayName, selector, unavailable) => access.catalog || access.installed
        ? <ModulesCatalog cluster={cluster} clusterDisplayName={clusterDisplayName} access={access} clusterSelector={selector} unavailable={unavailable} />
        : <>{selector}<ClusterModuleSources cluster={cluster} access={access} unavailable={unavailable} /></>}
    </ModuleTarget>
  </div>;
}

function catalogFallback(state: ReactNode, clusterSelector: ReactNode) {
  return <>{clusterSelector && <ModuleSearchFilters clusterSelector={clusterSelector} />}{state}</>;
}

interface CatalogSearch {
  query: string;
  onQueryChange: (value: string) => void;
  sources: string[];
  source: string;
  onSourceChange: (value: string) => void;
}

function ModuleSearchFilters({ clusterSelector, catalog }: { clusterSelector: ReactNode; catalog?: CatalogSearch }) {
  const intl = useOptionalIntl();
  const filters = intl.formatMessage({ id: "web.routes.modules.filters", defaultMessage: "Filters", description: "Modules: button and popover for choosing the workload cluster and module source" });
  const allSources = intl.formatMessage({ id: "web.routes.modules.all_sources", defaultMessage: "All sources", description: "Modules: source filter option that shows every source" });
  return <div className="ms-auto flex w-full min-w-0 items-center gap-2 sm:w-fit">
    <div className="relative min-w-0 flex-1 sm:w-48 sm:flex-none">
      <Search aria-hidden="true" className="pointer-events-none absolute start-3 top-1/2 h-4 w-4 -translate-y-1/2 text-muted" />
      <Input
        className="h-9 w-full ps-9"
        placeholder={intl.formatMessage({ id: "web.routes.modules.search_modules", defaultMessage: "Search modules…", description: "Modules: grey placeholder of the search field that filters the module list by name" })}
        aria-label={intl.formatMessage({ id: "web.routes.modules.search_modules_2", defaultMessage: "Search modules", description: "Modules: accessible name of the module search field" })}
        disabled={!catalog}
        value={catalog?.query ?? ""}
        onChange={(event) => catalog?.onQueryChange(event.target.value)}
      />
    </div>
    <Popover>
      <Button variant="outline" className="h-9 shrink-0">
        <Filter aria-hidden="true" className="size-4" /> {filters}
      </Button>
      <Popover.Content placement="bottom end" className="w-64 max-w-[calc(100vw-2rem)]">
        <Popover.Dialog aria-label={filters} className="space-y-3 p-3">
          {clusterSelector}
          <Select className="w-full" isDisabled={!catalog} value={catalog?.source ?? ""} onChange={(value) => catalog?.onSourceChange(String(value ?? ""))}>
            <Label>{intl.formatMessage({ id: "web.routes.modules.source", defaultMessage: "Source", description: "Modules: label for the source selector in the Filters popover" })}</Label>
            <Select.Trigger><Select.Value /><Select.Indicator className="ms-auto size-4" /></Select.Trigger>
            <Select.Popover>
              <ListBox>
                <ListBoxItem id="" textValue={allSources}>{allSources}</ListBoxItem>
                {catalog?.sources.map((source) => <ListBoxItem key={source} id={source} textValue={source}>{source}</ListBoxItem>)}
              </ListBox>
            </Select.Popover>
          </Select>
        </Popover.Dialog>
      </Popover.Content>
    </Popover>
  </div>;
}

function denied(error: unknown) {
  return error instanceof APIError && [401, 403].includes(error.status);
}

function ModulesCatalog({ cluster, clusterDisplayName, access, clusterSelector, unavailable }: {
  cluster: string; clusterDisplayName: string; access: ModulePermissions; clusterSelector: ReactNode; unavailable: boolean;
}) {
  const intl = useOptionalIntl();
  const qc = useQueryClient();
  const refreshUploads = useRefreshUploads(cluster);
  const { data, isLoading, isError, error, refetch } = useQuery({
    queryKey: ["modules-catalog", cluster, access.actor, access.catalog, access.installed, access.legacy],
    queryFn: async () => access.catalog ? Modules.catalog(cluster) : {items:(await Modules.list(cluster)).items.map(installedEntry)},
    retry: false,
    refetchInterval: 5_000, // pick up phase transitions promptly
  });
  const sourcesQuery = useQuery({
    queryKey: ["module-sources", cluster, access.actor],
    queryFn: () => ModuleSources.list(cluster),
    enabled: access.sources,
    retry: false,
    refetchInterval: 10_000,
  });
  const placements = useQuery({
    queryKey: ["fleet", "placements", cluster, access.actor],
    queryFn: ({signal}) => Fleet.placements({cluster}, signal),
    enabled: access.provision,
    refetchInterval: 10_000,
    retry: false,
  });
  const deployable = new Set(access.provision && placements.isSuccess
    ? placements.data.items.filter(row => row.cluster === cluster && row.namespace).flatMap(row => row.templates.map(t => t.metadata.name))
    : []);
  const sourcesError = access.sources && sourcesQuery.isError;
  const sourcesData = access.sources && !denied(sourcesQuery.error) ? sourcesQuery.data : undefined;
  const blocked = unavailable || isError;

  const [q, setQ] = useState("");
  const [sourceFilter, setSourceFilter] = useState("");
  const [catFilter, setCatFilter] = useState<Set<string>>(new Set());
  const [installTarget, setInstallTarget] = useState<CatalogEntry | null>(null);
  const [updateTarget, setUpdateTarget] = useState<string | null>(null);
  const [notesTarget, setNotesTarget] = useState<string | null>(null);
  const [uninstallTarget, setUninstallTarget] = useState<CatalogEntry | null>(null);
  const [removeUploadTarget, setRemoveUploadTarget] = useState<{entry: CatalogEntry; receipt: string} | null>(null);
  const [uploadOpen, setUploadOpen] = useState(false);
  const [buildOpen, setBuildOpen] = useState(false);
  const [sourcesOpen, setSourcesOpen] = useState(false);
  const [pageError, setPageError] = useState<string | null>(null);

  const uploads = (sourcesData?.items ?? []).filter(s => s.spec.type === "upload");
  const uploadSources = uploads.map(s => s.metadata.name);
  const sourceUIDs = new Map(uploads.map(s => [s.metadata.name, s.metadata.uid]));
  const items = useMemo(() => (data?.items ?? []).map(installationVersions), [data]);
  // Discard a receipt if the package or the selected upload source changes.
  const current = (target: CatalogEntry) => !denied(error) && items.some(e => e.name === target.name && JSON.stringify(e) === JSON.stringify(target));
  // The update and release notes windows stay open while the catalog refreshes:
  // the API checks again what was read there.
  const opened = (key: string | null) => denied(error) ? undefined : items.find(e => entryKey(e) === key);
  const updating = access.upgrade ? opened(updateTarget) : undefined;
  const reading = opened(notesTarget);
  if (updateTarget && !updating) setUpdateTarget(null);
  if (notesTarget && !reading) setNotesTarget(null);
  if (installTarget && !current(installTarget)) setInstallTarget(null);
  if (uninstallTarget && (!current(uninstallTarget) || blocked)) setUninstallTarget(null);
  function removalReceipt(entry: CatalogEntry) {
    if (!access.removeUpload || sourcesError || blocked) return;
    const [candidate, multiple] = entry.sources.filter(s => s.type === "upload");
    if (!candidate || multiple) return;
    const source = uploads.find(s => s.metadata.name === candidate.name);
    const row = source?.status?.modules?.find(m => m.name === entry.name);
    if (source && row) return JSON.stringify([source.metadata.name, source.metadata.uid, row]);
  }
  const uploadSource = removeUploadTarget?.entry.sources.find(s => s.type === "upload");
  if (removeUploadTarget && (!current(removeUploadTarget.entry) || removalReceipt(removeUploadTarget.entry) !== removeUploadTarget.receipt)) {
    setRemoveUploadTarget(null);
  }
  if (uploadOpen && (!uploadSources.length || denied(error))) setUploadOpen(false);
  if (buildOpen && denied(error)) setBuildOpen(false);
  const sources = useMemo(() => {
    const out = new Set<string>();
    for (const it of items) for (const s of it.sources) out.add(s.name);
    return Array.from(out).sort();
  }, [items]);

  const catChips = useMemo(
    () => categoryFilters((data?.items ?? []).map((e) => resolveCategories(e.categories, e.game ?? ""))),
    [data],
  );

  const catActive = (c: string) => (c === "all" ? catFilter.size === 0 : catFilter.has(c));
  const toggleCat = (c: string) => {
    if (c === "all") {
      setCatFilter(new Set());
      return;
    }
    setCatFilter((prev) => {
      const next = new Set(prev);
      if (next.has(c)) next.delete(c);
      else next.add(c);
      return next;
    });
  };

  const visible = items.filter((e) => {
    if (sourceFilter && !e.sources.some((s) => s.name === sourceFilter)) return false;
    if (!matchesAllCategories(e.categories, e.game ?? "", catFilter)) return false;
    if (q && !(e.displayName ?? e.name).toLowerCase().includes(q.toLowerCase())) {
      return false;
    }
    return true;
  });

  const installMutation = useMutation({
    mutationFn: (args: { source: string; module: string; name: string; version: string }) =>
      Modules.install(args, cluster),
    onSuccess: async () => {
      setInstallTarget(null);
      setPageError(null);
      await qc.invalidateQueries({ queryKey: ["modules-catalog", cluster] });
    },
    onError: (err: Error) => setPageError(formatErr(err)),
  });

  const uninstallMutation = useMutation({
    mutationFn: (name: string) => Modules.uninstall(name, cluster),
    onSuccess: async () => {
      setUninstallTarget(null);
      setPageError(null);
      await qc.invalidateQueries({ queryKey: ["modules-catalog", cluster] });
    },
    onError: (err: Error) => setPageError(formatErr(err)),
  });


  if (isLoading) return catalogFallback(<LoadingCard message={intl.formatMessage({ id: "web.routes.modules.loading_module_catalog", defaultMessage: "Loading module catalog…", description: "Modules: loading text shown in place of the catalog while the module list is fetched" })} />, clusterSelector);
  if (isError && (!data || denied(error))) return catalogFallback(<ErrorCard message={intl.formatMessage({ id: "web.routes.modules.failed_to_load_module_catalog", defaultMessage: "Failed to load module catalog.", description: "Modules: error text shown when the module catalog fails to load; a retry button sits next to it" })} onRetry={() => void refetch()} />, clusterSelector);

  return (
    <div className="min-w-0 space-y-4">
      <PageHeader
        title={intl.formatMessage({ id: "web.routes.modules.modules", defaultMessage: "Modules", description: "Modules: page title at the top of the modules screen; keep it short" })}
        subtitle={intl.formatMessage({ id: "web.routes.modules.pre_packaged_game_server_templates", defaultMessage: "Pre-packaged game-server templates pulled from your configured module sources.", description: "Modules: subtitle under the title: pre-packaged game-server templates pulled from your configured module sources" })}
        actions={
          <>
            {access.author && <Button variant="outline" isDisabled={blocked} onPress={() => setBuildOpen(true)}>
              <Plus className="h-4 w-4" /> {intl.formatMessage({ id: "web.routes.modules.create_module", defaultMessage: "Create module", description: "Modules: button that opens the dialog to build a new module; keep it short" })}</Button>}
            {access.upload && uploadSources.length > 0 && (
              <Button variant="outline" isDisabled={blocked || sourcesError} onPress={() => setUploadOpen(true)}>
                <Upload className="h-4 w-4" /> {intl.formatMessage({ id: "web.routes.modules.upload_module", defaultMessage: "Upload module", description: "Modules: button that opens the dialog to upload a module bundle; keep it short" })}</Button>
            )}
            {access.sources && <Button variant="outline" onPress={() => setSourcesOpen((open) => !open)} aria-expanded={sourcesOpen}>
              <Settings2 className="h-4 w-4" /> {intl.formatMessage({ id: "web.routes.modules.manage_sources", defaultMessage: "Manage sources", description: "Modules: button that shows or hides the module sources panel; keep it short" })}</Button>}
          </>
        }
      />

      {isError && <ErrorCard message={intl.formatMessage({ id: "web.routes.modules.failed_to_load_module_catalog", defaultMessage: "Failed to load module catalog.", description: "Modules: error text shown when the module catalog fails to load; a retry button sits next to it" })} onRetry={() => void refetch()} />}
      {access.sources && sourcesOpen ? <ClusterModuleSources cluster={cluster} access={access} unavailable={unavailable} />
        : sourcesError && <ErrorCard message={intl.formatMessage({ id: "web.routes.modules.failed_to_load_module_sources", defaultMessage: "Failed to load module sources.", description: "Modules: error text shown when the module sources panel fails to load; a retry button sits next to it" })} onRetry={() => void sourcesQuery.refetch()} />}

      <div className="flex flex-wrap items-start gap-3">
        <div role="group" aria-label={intl.formatMessage({ id: "web.routes.modules.categories", defaultMessage: "Categories", description: "Modules: accessible label for the group of category filters" })}
          className="flex min-w-0 flex-1 basis-full flex-wrap gap-1 rounded-md border border-border bg-card p-[3px] sm:basis-80">
          {catChips.map((c) => (
            <Button
              key={c}
              onPress={() => toggleCat(c)}
              variant="ghost"
              aria-pressed={catActive(c)}
              className={cn(
                "h-auto min-h-7 max-w-full px-2 py-0 text-xs whitespace-normal wrap-anywhere",
                catActive(c)
                  ? "bg-primary/15 text-primary"
                  : "text-muted hover:text-fg",
              )}
            >
              {c === "all" ? intl.formatMessage({ id: "web.routes.modules.all_categories", defaultMessage: "All categories", description: "Modules: category filter chip that shows every category" }) : categoryLabel(c, intl)}
            </Button>
          ))}
        </div>
        <ModuleSearchFilters clusterSelector={clusterSelector} catalog={{ query: q, onQueryChange: setQ, sources, source: sourceFilter, onSourceChange: setSourceFilter }} />
      </div>

      {pageError && (
        <div className="rounded border border-danger/40 bg-danger/10 px-3 py-2 text-xs text-danger">
          {pageError}
        </div>
      )}

      <div
        className="grid items-start gap-x-4 gap-y-6 md:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4"
        data-testid="modules-grid"
      >
        {visible.map((entry) => (
          <ModuleCard
            cluster={cluster}
            clusterDisplayName={clusterDisplayName}
            readTemplates={access.templates}
            installationOnly={!access.catalog}
            canDeploy={!blocked && !!entry.moduleName && deployable.has(entry.moduleName)}
            key={entryKey(entry)}
            entry={entry}
            verify={verifyForEntry(entry, sourcesData?.items ?? [])}
            onInstall={access.install && entry.sources.some(s => packageVersions(entry,s).length > 0) ? setInstallTarget : undefined}
            onUpgrade={access.upgrade && entry.moduleName && entry.latestVersion ? e => setUpdateTarget(entryKey(e)) : undefined}
            onReleaseNotes={access.catalog ? e => setNotesTarget(entryKey(e)) : undefined}
            onUninstall={access.uninstall && entry.moduleName ? setUninstallTarget : undefined}
            onRemoveUpload={removalReceipt(entry) ? e => {
              const receipt = removalReceipt(e);
              if (receipt) setRemoveUploadTarget({entry: e, receipt});
            } : undefined}
            busy={blocked || installMutation.isPending || uninstallMutation.isPending}
          />
        ))}
        {visible.length === 0 && (
          <div className="col-span-full rounded-lg border border-dashed border-border bg-card/40 p-12 text-center text-sm text-muted">
            {items.length === 0 && access.sources && access.catalog
              ? intl.formatMessage({ id: "web.routes.modules.no_modules_in_any_catalog_yet", defaultMessage: "No modules in any catalog yet — open Manage sources to add a source or check its sync status.", description: "Modules: empty state when no catalog has any module" })
              : intl.formatMessage({ id: "web.routes.modules.no_modules_match_the_current_filter", defaultMessage: "No modules match the current filter.", description: "Modules: empty state when the search or filters hide every module" })}
          </div>
        )}
      </div>

      {access.install && <InstallDialog
        disabled={blocked}
        open={!!installTarget}
        onOpenChange={(o) => !o && setInstallTarget(null)}
        entry={installTarget}
        busy={installMutation.isPending}
        onConfirm={async ({ source, version, name }) => {
          if (!installTarget || blocked || !current(installTarget)) return;
          await installMutation.mutateAsync({
            source,
            module: installTarget.name,
            name,
            version,
          });
        }}
      />}

      {updating && <UpdateDialog
        key={entryKey(updating)}
        cluster={cluster}
        entry={updating}
        disabled={blocked}
        onClose={() => setUpdateTarget(null)}
        onUpdated={async () => {
          setUpdateTarget(null);
          setPageError(null);
          await qc.invalidateQueries({ queryKey: ["modules-catalog", cluster] });
        }}
      />}
      {reading && <ChangelogDialog cluster={cluster} entry={reading} onClose={() => setNotesTarget(null)} />}

      {access.upload && <UploadModuleDialog
        disabled={blocked || sourcesError}
        cluster={cluster}
        open={uploadOpen}
        onOpenChange={setUploadOpen}
        sources={uploadSources}
        sourceUIDs={sourceUIDs}
        onUploaded={async () => {
          setPageError(null);
          await refreshUploads();
        }}
      />}

      {access.author && <BuildModuleDialog
        disabled={blocked}
        cluster={cluster}
        open={buildOpen}
        onOpenChange={setBuildOpen}
        sources={access.upload && !sourcesError ? uploadSources : []}
        requireUploadPreview={!access.upgrade}
        sourceUIDs={sourceUIDs}
        onInstalled={async () => {
          setPageError(null);
          await refreshUploads();
        }}
      />}

      <ConfirmDialog
        open={!!uninstallTarget && !blocked && access.uninstall}
        onOpenChange={(o) => !o && setUninstallTarget(null)}
        title={intl.formatMessage({ id: "web.routes.modules.uninstall_title", defaultMessage: "Uninstall {name}?", description: "Modules: title of the uninstall ConfirmDialog; {name} is the module display name" }, { name: uninstallTarget?.displayName ?? uninstallTarget?.name ?? "" })}
        description={
          <>
            <p>{intl.formatMessage({ id: "web.routes.modules.deletes_the_module_resource_and_its", defaultMessage: "Deletes the Module resource and its managed GameTemplate. Game servers using this template must be removed first.", description: "Modules: explanation in the uninstall dialog: deletes the Module resource and its managed GameTemplate, and game servers using it must be removed first" })}</p>
          </>
        }
        confirmLabel={intl.formatMessage({ id: "web.routes.modules.uninstall", defaultMessage: "Uninstall", description: "Modules: confirm button of the uninstall dialog that removes the module; keep it short" })}
        destructive
        busy={uninstallMutation.isPending}
        onConfirm={() => {
          if (!uninstallTarget?.moduleName || blocked || !access.uninstall || !current(uninstallTarget)) return;
          uninstallMutation.mutate(uninstallTarget.moduleName);
        }}
      />

      {removeUploadTarget && uploadSource && !blocked && !sourcesError && access.removeUpload &&
        <RemoveUploadDialog cluster={cluster} source={uploadSource.name} name={removeUploadTarget.entry.name}
          onClose={() => setRemoveUploadTarget(null)} />}
    </div>
  );
}

// A module can be installed several times; each copy has its own card.
function entryKey(entry: CatalogEntry): string {
  return JSON.stringify([entry.name, entry.moduleName]);
}

function formatErr(err: Error): string {
  if (err instanceof APIError) {
    return err.body || err.message;
  }
  return err.message;
}
