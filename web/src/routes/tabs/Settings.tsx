import { useServerAddressPools, useServerSecrets } from "@/lib/clusterChoices";
import { useResourceClient, useResourceAccess, useResourceTarget, resourceKey } from "@/lib/resourceTarget";
import { controlledTemplate } from "@/lib/contentConfig";
import { useEffect, useMemo, useRef, useState, Suspense, lazy } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Button, Tabs } from "@heroui/react";
import type { GameServer, GameTemplate } from "@/types";
import { APIError } from "@/lib/api";
import { useMediaQuery } from "@/lib/media";
import { errorTextIntl } from "@/lib/errors";
import { mergeDraftOntoLatest, SettingsConflictError } from "@/lib/settingsMerge";
import { settingsConfigErrors } from "@/lib/jvmStartup";


import { GeneralSection } from "./settings/General";
import { VersionSection } from "./settings/Version";
import { VersionChangeDialog } from "./settings/VersionChangeDialog";
import { TemplateRolloutEditor } from "./settings/TemplateRolloutEditor";
import { resolveCustomVersion, selectedVersion } from "@/lib/customVersion";
import { MAX_SAVE_ATTEMPTS, isWriteConflict } from "@/lib/backupBeforeChange";
import { versionChangeRisks, type VersionRisk } from "@/lib/versionChange";
import { GameConfigSection } from "./settings/GameConfig";
import { ResourcesSection } from "./settings/Resources";
import { NetworkingSection } from "./settings/Networking";
import { EnvVarsSection } from "./settings/EnvVars";
import { LifecycleSection } from "./settings/Lifecycle";
import { BackupsSection } from "./settings/Backups";
import { NetworkCaptureSection } from "./settings/NetworkCapture";
import { ShareLinksSection } from "./settings/ShareLinks";
import { DangerSection } from "./settings/Danger";
import { ScopedSettings, FieldEditor } from "./settings/ScopedSettings";
import { useSettingsDrafts } from "./settings/useTypedSettings";
import { useFullSettingsControls } from "./settings/useFullSettingsControls";
import { sameTunnel } from "./settings/useTunnelPresence";
import { useInlineBackupPolicy } from "./settings/useInlineBackupPolicy";
import { samePolicy } from "@/lib/scheduleChanges";
import { applyCapture, PartialCaptureSave, splitCaptureChange, useCaptureSettings, withCapture } from "./settings/captureSettings";
import { visibleSections, sectionActions, type SectionKey } from "./settings/sections";
import { BackupsTab } from "./Backups";
import { CaptureWidget } from "@/components/CaptureWidget";
import { SecuritySection, needsFileAccessWarning } from "./settings/Security";
import { ConfirmDialog } from "@/components/ui/ConfirmDialog";
import { useOptionalIntl } from "@/lib/i18n/format";
import { useModuleText } from "@/lib/i18n/moduleText";
import type { IntlShape } from "react-intl";
const PlacementSection = lazy(() =>
  import("./settings/Placement").then((m) => ({ default: m.PlacementSection })),
);

// A save waiting for the user's confirmation. It keeps the draft being
// confirmed, so nothing that happens meanwhile can change what is saved.
interface PendingSave {
  step: "files" | "version";
  draft: GameServer;
  baseline: GameServer;
  versionRisks: VersionRisk[];
}

export interface SettingsTabProps {
  gs?: GameServer;
  initialSection?: SectionKey;
  name: string;
  ns?: string;
  onDirtyChange?: (dirty: boolean) => void;
}

export function SettingsTab(props: SettingsTabProps) {
  const access = useResourceAccess();
  const {onDirtyChange} = props;
  // Leaving Settings must release the pause on the server's status poll.
  useEffect(() => () => onDirtyChange?.(false), [onDirtyChange]);
  const target = useResourceTarget({ name: props.name, namespace: props.ns });
  if (!access) return null;
  if (access.fullSettings !== true || !access.canWrite) {
    const sections = visibleSections(access).map(({ key, label }) => ({ key: sectionActions[key] ?? key, label }));
    const extraPanel = (key: string) => {
      switch (key) {
        case "danger":
          return <DangerSection name={props.name} ns={props.ns} />;
        case "sharelinks":
          return <ShareLinksSection name={props.name} ns={props.ns} />;
        case "backups":
          return <BackupsTab name={props.name} ns={props.ns} />;
        case "capture":
          return <CaptureWidget name={props.name} ns={props.ns} gs={props.gs} />;
      }
      return null;
    };
    return (
      <ScopedSettings
        key={JSON.stringify(target)}
        target={target}
        sections={sections}
        initialSection={sectionActions[props.initialSection ?? "general"] ?? props.initialSection}
        extraPanel={extraPanel}
        onDirtyChange={props.onDirtyChange}
      />
    );
  }
  return <FullSettingsTab key={JSON.stringify(target)} {...props} />;
}

function FullSettingsTab({ gs, name, ns, initialSection = "general", onDirtyChange }: SettingsTabProps) {
  const mobile = useMediaQuery("(max-width: 767px)");
  const intl = useOptionalIntl();
  const resourceTarget = useResourceTarget({ name, namespace: ns });
  const access = useResourceAccess();
  const { drafts, changeDraft } = useSettingsDrafts();
  const resourceClient = useResourceClient(resourceTarget);
  const { Servers } = resourceClient;
  const qc = useQueryClient();
  const [selected, setSection] = useState<SectionKey>(initialSection);
  const [draft, setDraft] = useState<GameServer | null>(null);
  const [conflict, setConflict] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [savedAt, setSavedAt] = useState<number | null>(null);
  const [sectionValidity, setSectionValidity] = useState<Partial<Record<SectionKey, boolean>>>({});
  const [draftRevision, setDraftRevision] = useState(0);
  const [pendingSave, setPendingSave] = useState<PendingSave | null>(null);
  const savingRef = useRef(false);
  const validityCallbacks = useMemo(() => {
    const report = (key: SectionKey) => (valid: boolean) => {
      if (savingRef.current) return;
      setSectionValidity((previous) => previous[key] === valid ? previous : { ...previous, [key]: valid });
    };
    return { config: report("config"), networking: report("networking"), capture: report("capture"), placement: report("placement"), security: report("security") };
  }, []);
  // `dirty` (does draft differ from the last known-good server snapshot) is
  // read directly in JSX, so it's tracked as its own piece of state,
  // recomputed imperatively at every site that mutates `draft` or the
  // baseline. That keeps `baselineRef` a plain ref (safe to read in effects
  // and handlers, never during render) instead of needing its `.current` in
  // a render-time computation.
  const [dirty, setDirty] = useState(false);
  const [editedSchema, setEditedSchema] = useState<string>();
  const baselineRef = useRef<GameServer | null>(null);
  const [baseline, setBaseline] = useState<GameServer | null>(null);
  const lastSeenRef = useRef<GameServer | undefined>(undefined);

  // Initialize / reset the draft whenever a fresh server arrives and
  // the local form has no unsaved edits. We compare against the last gs
  // we processed (not against draft) so this effect only fires on real
  // gs changes, not on draft mutations.
  useEffect(() => {
    if (!gs) return;
    if (gs === lastSeenRef.current) return;
    lastSeenRef.current = gs;
    if (savingRef.current || (baselineRef.current && draft && isDirty(draft, baselineRef.current))) {
      // Local edits in flight — don't clobber.
      return;
    }
    const sameSettings = baselineRef.current && !isDirty(gs, baselineRef.current);
    const clone = structuredClone(gs);
    baselineRef.current = clone;
    setBaseline(clone);
    setDraft(clone);
    if (sameSettings) return;
    setEditedSchema(undefined);
    setConflict(false);
    setDirty(false);
    setSectionValidity({});
    setDraftRevision((revision) => revision + 1);
  }, [gs, draft]);

  useEffect(() => {
    onDirtyChange?.(dirty || Object.keys(drafts).length > 0);
  }, [dirty, drafts, onDirtyChange]);

  const revision = draft?.metadata.annotations?.["gameplane.local/effective-template-revision"];
  const source = useQuery({
    queryKey: resourceKey(resourceTarget, "template", draft?.spec.templateRef.name, access?.availableActions, revision),
    queryFn: ({ signal }) => resourceClient.withSignal(signal).Servers.effectiveTemplate(name, ns),
    enabled: !!draft?.spec.templateRef.name,
    retry: false,
    refetchInterval: 10000,
  });
  // The display projection omits the schema and the raw image. Its absence
  // cannot prove that any existing key is obsolete.
  const current = source.isSuccess ? source.data : undefined;
  const schema = useMemo(() => current && schemaIdentity(current), [current]);
  const schemaChanged = dirty && editedSchema !== undefined && editedSchema !== schema;
  const raw = !schemaChanged && !!current?.spec.image;
  const template = useMemo(() => schemaChanged ? undefined :
    current && raw ? controlledTemplate(current, false) : current, [current, raw, schemaChanged]);
  const controls = useFullSettingsControls(resourceTarget, selected, baseline, draft, raw ? template : undefined);
  const capture = useCaptureSettings(resourceTarget, selected === "capture", baseline, draft);
  const poolChoices = useServerAddressPools(resourceClient, resourceTarget, !!draft && selected === "networking");
  const secrets = useServerSecrets(resourceClient, resourceTarget,
    raw && selected === "env" && !controls.envLocked && !controls.restrictedEnv);
  const policy = useInlineBackupPolicy(resourceTarget, selected === "backups", baseline, draft);
  const moduleText = useModuleText(draft?.spec.templateRef.name, resourceTarget.cluster);

  // Validate config from the shared draft even when its section is unmounted.
  // Other sections retain their reported validity across navigation, including
  // invalid editor text that has not yet been committed into the draft.
  const draftValid = controls.valid && capture.valid && policy.valid && !!template && !!draft &&
    settingsConfigErrors(template, draft, intl, baseline?.spec.config).length === 0 &&
    (selectedVersion(draft.spec) === selectedVersion(baseline?.spec) || customVersionOk(template, draft)) &&
    Object.values(sectionValidity).every(Boolean);

  // The version step stays open: a refresh that fails while its backup runs
  // must not end the wait. The save checks the draft again.
  if (!draftValid && pendingSave?.step === "files") setPendingSave(null);

  const save = useMutation({
    onMutate: () => { savingRef.current = true; },
    onSettled: () => { savingRef.current = false; },
    mutationFn: async ({ draft: next, backedUp = false }: { draft: GameServer; backedUp?: boolean }) => {
      if (!draftValid || !template) {
        throw new Error(intl.formatMessage({ id: "web.routes.tabs.settings.correct_invalid_before_saving", defaultMessage: "Correct invalid settings before saving.", description: "Settings: error shown when saving is attempted while some settings are invalid" }));
      }
      // Re-fetch latest to merge edits onto the freshest copy. This
      // keeps fields the UI doesn't model (e.g. operator-managed status,
      // newly-added spec keys) from being clobbered.
      for (let attempt = 1; ; attempt++) {
        const latest = await Servers.get(name, ns);
        if (latest.spec.templateRef.name !== next.spec.templateRef.name ||
            latest.metadata.annotations?.["gameplane.local/effective-template-revision"] !== revision) {
          throw new SettingsConflictError(intl);
        }
        const original = baselineRef.current!;
        // Enabling or editing a tunnel must never merge onto a different relay.
        const tunnel = original.spec.networking?.tunnel;
        if (!sameTunnel(tunnel, next.spec.networking?.tunnel) && !sameTunnel(tunnel, latest.spec.networking?.tunnel))
          throw new SettingsConflictError(intl);
        if (policy.changed && !samePolicy(original.spec.backupPolicy, latest.spec.backupPolicy)) throw new SettingsConflictError(intl);
        const {general, toggle} = splitCaptureChange(original, next);
        const merged = mergeDraftOntoLatest(general, original, latest, intl);
        if (settingsConfigErrors(template, merged, intl, latest.spec.config).length > 0) throw new SettingsConflictError(intl);
        const changed = isDirty(general, original);
        let saved = latest;
        try {
          if (changed) saved = await Servers.update(name, merged, ns, policy.destinationUid);
        } catch (err) {
          // The operator still updates the server right after a backup, so a
          // conflict here is expected. The merge above catches real ones.
          if (backedUp && attempt < MAX_SAVE_ATTEMPTS && isWriteConflict(err)) continue;
          throw err;
        }
        if (toggle === undefined) return saved;
        try {
          return await applyCapture(resourceClient, resourceTarget, saved, toggle);
        } catch (reason) {
          if (changed && saved.metadata.uid === original.metadata.uid) throw new PartialCaptureSave(saved, toggle, reason);
          throw reason;
        }
      }
    },
    onSuccess: (saved) => {
      void qc.invalidateQueries({ queryKey: ["fleet"] });
      void qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "typed-settings") });
      void qc.invalidateQueries({ queryKey: controls.tunnel.queryKey });
      void qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "access") });
      void qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "captures") });
      const clone = structuredClone(saved);
      baselineRef.current = clone;
      setBaseline(clone);
      setDraft(clone);
      setEditedSchema(undefined);
      setDirty(false);
      setConflict(false);
      setError(null);
      setSavedAt(Date.now());
      setSectionValidity({});
      setDraftRevision((revision) => revision + 1);
      return qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "server", name, ns) });
    },
    onError: (err) => {
      if (err instanceof PartialCaptureSave) {
        // Retrying the toggle must never repeat an already-accepted settings PUT.
        baselineRef.current = err.saved;
        setBaseline(err.saved);
        setDraft(withCapture(err.saved, err.desired));
        setEditedSchema(undefined);
        setSectionValidity({});
        setDraftRevision(revision => revision + 1);
        setError(intl.formatMessage({
          id: "web.routes.tabs.settings.capture_partial",
          defaultMessage: "Your other settings were saved. The capture change could not be confirmed. Try again. {reason}",
          description: "A server settings save succeeded but a subsequent capture enable or disable request failed",
        }, {reason:errMsg(err.reason, intl)}));
        void qc.invalidateQueries({ queryKey: ["fleet"] });
        void qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "typed-settings") });
        void qc.invalidateQueries({ queryKey: controls.tunnel.queryKey });
        void qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "server") });
      } else if (err instanceof SettingsConflictError || (err instanceof APIError && [409,412].includes(err.status))) {
        setConflict(true);
        setError(null);
      } else {
        setError(errMsg(err, intl));
      }
    },
  });

  if (!draft || !access) {
    return <div className="p-6 text-sm text-muted">{intl.formatMessage({ id: "web.routes.tabs.settings.loading", defaultMessage: "Loading…", description: "Settings tab: loading text shown while the settings are fetched or a settings section is still loading" })}</div>;
  }

  const reset = () => {
    setEditedSchema(undefined);
    if (baselineRef.current) {
      setDraft(structuredClone(baselineRef.current));
      setDirty(false);
    }
    setConflict(false);
    setError(null);
    setSectionValidity({});
    setDraftRevision((revision) => revision + 1);
  };

  const reload = async () => {
    try {
      const fresh = await Servers.get(name, ns);
      if (resourceTarget.uid && fresh.metadata.uid !== resourceTarget.uid) throw new SettingsConflictError(intl);
      const clone = structuredClone(fresh);
      baselineRef.current = clone;
      setBaseline(clone);
      setDraft(clone);
      setEditedSchema(undefined);
      setDirty(false);
      setConflict(false);
      setError(null);
      setSectionValidity({});
      setDraftRevision((revision) => revision + 1);
      qc.setQueryData(resourceKey(resourceTarget, "server", name, ns), fresh);
    } catch (err) {
      setError(errMsg(err, intl));
    }
  };

  const onChangeDraft = (next: GameServer) => {
    if (savingRef.current || pendingSave) return;
    const original = baselineRef.current?.spec;
    const changed = JSON.stringify(next.spec.config) !== JSON.stringify(original?.config) ||
      JSON.stringify(next.spec.env) !== JSON.stringify(original?.env) || selectedVersion(next.spec) !== selectedVersion(original);
    setEditedSchema(changed ? editedSchema ?? schema : undefined);
    setDraft(next);
    setDirty(baselineRef.current ? isDirty(next, baselineRef.current) : false);
    if (savedAt) setSavedAt(null);
  };

  const sections = visibleSections(access, {
    draft, template, raw,
    projectedVersion: !source.isPending && (!!controls.rolloutControl || (!raw && !!controls.catalogControl)),
  });
  const section = sections.find(({key}) => key === selected)?.key ?? "general";
  const typed = !raw ? sectionActions[section] : undefined;
  const readOnlyConfig = section === "security" && controls.securityFields.length === 0;

  // Saving a changed run-as user or group on a server that already started
  // needs confirmation: existing files keep their old owner.
  // So does a version change that can damage the world. When both apply, the
  // version dialog comes last because its backup leads straight to the save.
  const requestSave = () => {
    if (!draftValid || savingRef.current || !baseline) return;
    const versionRisks = versionChangeRisks(template?.spec, baseline.spec, draft.spec);
    if (needsFileAccessWarning(baseline, draft)) {
      setPendingSave({ step: "files", draft, baseline, versionRisks });
    } else if (versionRisks.length > 0) {
      setPendingSave({ step: "version", draft, baseline, versionRisks });
    } else {
      save.mutate({ draft });
    }
  };
  const locked = save.isPending || pendingSave !== null;

  return (
    <div className="flex h-full min-h-0 flex-col md:flex-row md:p-6">
      <nav className="min-w-0 shrink-0 overflow-x-auto border-b border-border bg-surface-secondary p-2 md:w-56 md:border-b-0 md:border-r">
        <Tabs
          selectedKey={section}
          onSelectionChange={(k) => {
            setSection(k as SectionKey);
          }}
          orientation={mobile ? "horizontal" : "vertical"}
        >
          <Tabs.List className="max-md:w-max">
            {sections.map((s) => (
              <Tabs.Tab key={s.key} id={s.key} className={s.key === "danger" ? "text-danger" : undefined}>
                {intl.formatMessage(s.label)}
              </Tabs.Tab>
            ))}
          </Tabs.List>
        </Tabs>
      </nav>

      <div className="flex min-h-0 min-w-0 flex-1 flex-col">
        {/* Share dialogs own their state independently of the settings draft.
            A status refresh must not discard a newly issued, one-time token. */}
        <fieldset key={section === "sharelinks" ? "sharelinks" : draftRevision} disabled={locked} inert={locked} className="min-w-0 flex-1 overflow-auto border-0 p-6 scrollbar-thin">
          {typed && <FieldEditor key={typed} section={typed} target={resourceTarget} draft={drafts[typed]}
            changeDraft={(next) => changeDraft(typed, next)} />}
          {section === "general"    && <GeneralSection canOverrideImage={access.canOverrideImage} draft={draft} onChange={onChangeDraft} template={template} />}
          {section === "version" && raw && <div className="space-y-6">
            {!controls.catalogControl && !controls.rolloutControl && (controls.loadingVersion
              ? <p role="status">{intl.formatMessage({ id: "web.routes.tabs.settings.loading", defaultMessage: "Loading…", description: "Settings tab: loading text shown while the settings are fetched or a settings section is still loading" })}</p>
              : <p role="alert">{intl.formatMessage({ id: "web.routes.tabs.settings.scoped.denied", defaultMessage: "This change is unavailable for the selected server.", description: "A server field or the operation required by the proposed value is unavailable." })}</p>)}
            {controls.catalogControl && <VersionSection disabled={!controls.canEditVersion}
              canOverrideImage={access.canOverrideImage} draft={draft} onChange={onChangeDraft} template={template} moduleText={moduleText} storedServer={baseline ?? undefined} />}
            {controls.rolloutControl && <TemplateRolloutEditor value={draft.spec.templateRollout}
              desired={controls.rolloutControl.desiredTemplateRevision} disabled={!controls.rolloutControl.editable}
              onChange={value => {
                const spec = {...draft.spec};
                if (value) spec.templateRollout = value;
                else delete spec.templateRollout;
                onChangeDraft({...draft, spec});
              }} />}
          </div>}
          {section === "config" && raw && <GameConfigSection draft={draft} onChange={onChangeDraft} template={template} moduleText={moduleText} storedConfig={baseline?.spec.config} locked={controls.locked} removalOnly={controls.removalOnly} onValidityChange={validityCallbacks.config} />}
          {section === "resources"  && <ResourcesSection  draft={draft} onChange={onChangeDraft} template={template} />}
          {section === "networking" && <NetworkingSection draft={draft} onChange={onChangeDraft} template={template}
            poolChoices={poolChoices} tunnelControls={controls.tunnel} storedTunnel={baseline?.spec.networking?.tunnel}
            onValidityChange={validityCallbacks.networking} />}
          {section === "env" && raw && <EnvVarsSection secrets={secrets} locked={controls.envLocked} aliases={controls.aliases}
            credentials={controls.credentials} reserved={controls.reserved} stored={baseline?.spec.env}
            restricted={controls.restrictedEnv} draft={draft} onChange={onChangeDraft} template={template} />}
          {section === "lifecycle"  && <LifecycleSection  draft={draft} onChange={onChangeDraft} template={template} />}
          {section === "backups"    && <BackupsSection    draft={draft} onChange={onChangeDraft} review={policy} />}
          {section === "capture" && access.capture?.enabled !== undefined &&
            <NetworkCaptureSection draft={draft} controls={capture.controls} onChange={onChangeDraft} onValidityChange={validityCallbacks.capture} />}
          {section === "capture" && capture.history &&
            <CaptureWidget name={name} ns={resourceTarget.namespace} historyOnly />}
          {section === "placement"  && (
            <Suspense fallback={<div className="text-sm text-muted">{intl.formatMessage({ id: "web.routes.tabs.settings.loading", defaultMessage: "Loading…", description: "Settings tab: loading text shown while the settings are fetched or a settings section is still loading" })}</div>}>
              <PlacementSection
                draft={draft}
                onChange={onChangeDraft}
                template={template}
                onValidityChange={validityCallbacks.placement}
              />
            </Suspense>
          )}
          {section === "security"   && <SecuritySection editableFields={controls.securityFields} draft={draft} onChange={onChangeDraft} template={template} onValidityChange={validityCallbacks.security} />}
          {section === "sharelinks" && <ShareLinksSection name={name} ns={ns} />}
          {section === "danger"     && <DangerSection     name={name} ns={ns} />}
        </fieldset>

        {!typed && section !== "danger" && section !== "sharelinks" && (
          <footer className="flex flex-wrap items-center justify-between gap-4 border-t border-border bg-surface/30 px-6 py-3">
            <div className="min-w-0 text-xs">
              {conflict && !error && (
                <span className="text-warning">{intl.formatMessage({ id: "web.routes.tabs.settings.server_changed_since_you_opened_this", defaultMessage: "Server changed since you opened this page.", description: "Settings tab: warning in the footer saying the server changed after the page was opened; followed by a Reload button and the sentence after it" })} <button onClick={() => void reload()} className="underline hover:text-fg">{intl.formatMessage({ id: "web.routes.tabs.settings.reload", defaultMessage: "Reload", description: "Settings tab: inline button in the footer warning that reloads the latest server settings; keep it short" })}</button> {intl.formatMessage({ id: "web.routes.tabs.settings.to_discard_your_edits_and_load_the", defaultMessage: "to discard your edits and load the latest.", description: "Settings tab: sentence after the Reload button in the footer warning, saying reloading discards edits and loads the latest settings" })}</span>
              )}
              {error && (
                <span className="text-danger">
                  {error}
                  {conflict && (
                    <> <button onClick={() => void reload()} className="underline hover:text-fg">{intl.formatMessage({ id: "web.routes.tabs.settings.retry_reload", defaultMessage: "Retry reload", description: "Settings tab: inline button shown after a failed reload that tries the reload again; keep it short" })}</button>
                    </>
                  )}
                </span>
              )}
              {!conflict && !error && (schemaChanged || source.isError || dirty &&
                (!controls.valid && !controls.checking || !capture.valid && !capture.checking || !policy.valid && !policy.checking)) && (
                <span role="alert" className="text-danger">{intl.formatMessage({ id: "web.routes.tabs.settings.scoped.denied", defaultMessage: "This change is unavailable for the selected server.", description: "A server field or the operation required by the proposed value is unavailable." })}</span>
              )}
              {!conflict && !error && dirty && controls.valid && capture.valid && policy.valid && (
                <span className="text-muted">{intl.formatMessage({ id: "web.routes.tabs.settings.unsaved_changes", defaultMessage: "Unsaved changes", description: "Settings tab: footer status text shown when the settings form has edits that are not saved yet" })}</span>
              )}
              {!conflict && !error && !dirty && savedAt && (
                <span className="text-muted">{intl.formatMessage({ id: "web.routes.tabs.settings.saved", defaultMessage: "Saved.", description: "Settings tab: footer status text shown briefly after the settings are saved" })}</span>
              )}
              {readOnlyConfig && (
                <span className="text-muted">{intl.formatMessage({ id: "web.routes.tabs.settings.you_need_permission_to_change_this", defaultMessage: "You need permission to change this server's settings.", description: "Settings tab: footer text shown to users who can view but not change this server's settings" })}</span>
              )}
            </div>
            {!readOnlyConfig && (
            <div className="flex items-center gap-2">
              <Button
                variant="ghost"
                size="sm"
                onPress={reset}
                isDisabled={!dirty || save.isPending}
              >{intl.formatMessage({ id: "web.routes.tabs.settings.discard", defaultMessage: "Discard", description: "Settings tab: footer button that throws away unsaved settings edits; disabled when nothing changed; keep it short" })}</Button>
              <Button
                size="sm"
                onPress={requestSave}
                isDisabled={!access?.canWrite || !dirty || !draftValid || save.isPending}
              >
                {save.isPending
                  ? intl.formatMessage({ id: "web.routes.tabs.settings.saving", defaultMessage: "Saving…", description: "Settings: label of the save button while the save is running" })
                  : intl.formatMessage({ id: "web.routes.tabs.settings.save_changes", defaultMessage: "Save changes", description: "Settings: label of the button that saves the server settings" })}
              </Button>
            </div>
            )}
          </footer>
        )}
        <ConfirmDialog
          open={pendingSave?.step === "files"}
          onOpenChange={(open) => { if (!open) setPendingSave(null); }}
          title={intl.formatMessage({ id: "web.routes.server_settings.security_file_warning_title", defaultMessage: "Change who the game runs as?", description: "Settings: title of the confirmation shown before saving a new run-as user or group on a server that already has data" })}
          description={intl.formatMessage({ id: "web.routes.server_settings.security_file_warning_body", defaultMessage: "This server already has data. After the next restart the game runs with the new user or group. Files written before keep their old owner; if the game cannot read or change them, set a filesystem group or clear the override. Saving does not restart the server.", description: "Settings: body of the confirmation shown before saving a new run-as user or group on a server that already has data; explains files keep their old owner and saving does not restart" })}
          confirmLabel={intl.formatMessage({ id: "web.routes.server_settings.security_file_warning_confirm", defaultMessage: "Save anyway", description: "Settings: confirm button label in the run-as user or group warning, saving the change despite the existing files" })}
          onConfirm={() => {
            if (!pendingSave) return;
            if (pendingSave.versionRisks.length > 0) {
              setPendingSave({ ...pendingSave, step: "version" });
              return;
            }
            setPendingSave(null);
            if (draftValid && !savingRef.current) save.mutate({ draft: pendingSave.draft });
          }}
        />
        {pendingSave?.step === "version" && (
          <VersionChangeDialog
            target={resourceTarget}
            options={template?.spec}
            moduleText={moduleText}
            from={pendingSave.baseline.spec}
            to={pendingSave.draft.spec}
            risks={pendingSave.versionRisks}
            onCancel={() => setPendingSave(null)}
            onProceed={({ backedUp }) => {
              setPendingSave(null);
              save.mutate({ draft: pendingSave.draft, backedUp });
            }}
          />
        )}
      </div>
    </div>
  );
}

function isDirty(a: GameServer, b: GameServer): boolean {
  return JSON.stringify(serializeForDiff(a)) !== JSON.stringify(serializeForDiff(b));
}

// Ignore display-only changes and status polls. A changed field type could
// otherwise present an unsaved password as a plain text field.
function schemaIdentity(template: GameTemplate): string {
  const { configSchema, capabilities, versions, customVersion, image, rcon } = template.spec;
  return JSON.stringify([template.metadata.uid, image, configSchema, capabilities?.mods, versions, customVersion, rcon?.passwordEnv, rcon?.passwordSecretRef]);
}

// Strip status + resourceVersion before diffing so server-side updates
// (heartbeats, conditions) don't mark the form as dirty.
function serializeForDiff(gs: GameServer) {
  const meta = { ...gs.metadata };
  delete meta.resourceVersion;
  return { metadata: meta, spec: gs.spec };
}

function errMsg(err: unknown, intl: IntlShape): string {
  return errorTextIntl(intl, err, intl.formatMessage({ id: "web.routes.tabs.settings.save_failed", defaultMessage: "save failed", description: "Settings: error shown when saving the server settings fails and the error has no message" }));
}

// customVersionOk is false while Settings → Version holds a typed version the
// template refuses (spec 050); the API would refuse it too.
function customVersionOk(template: GameTemplate, server: GameServer): boolean {
  const sel = server.spec.customVersion;
  return !sel || resolveCustomVersion(template.spec.customVersion, sel).ok;
}
