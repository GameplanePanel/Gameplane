import { useRef, useState, type SetStateAction } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { APIError } from "./api";
import { cleanupVersion, credentialCleanupFailed, useUpdateConfigSection, type AllConfig } from "./config";
import { errorTextIntl } from "./errors";
import { useOptionalIntl } from "./i18n/format";

// A change to an API-managed Secret, staged alongside a section draft.
// Save runs writes before the config PUT (the saved rows reference them)
// and removals only after the PUT succeeds. Leaving the section without
// saving discards every staged change.
type StagedSecret =
  | { kind: "write"; run: () => Promise<void> }
  | { kind: "remove"; name: string; run: (version: string) => Promise<void> };

// useSectionForm wires the common pattern: hold a draft of the section
// payload, submit on Save, surface server validation errors as the
// rendered SaveStatus, and reset the "Saved" indicator on next edit.
// Managed-Secret changes are staged with the draft (stageSecret) and
// applied only by Save, so the stored config and its Secrets change
// together. prepare, when given, turns the draft into the body Save sends
// (the auth section writes old-form role mappings as roleRules).
export function useSectionForm<T>(
  initial: T,
  section: Parameters<typeof useUpdateConfigSection>[0],
  prepare?: (value: T) => T,
  beforeWrite?: (body: T, config: AllConfig) => Promise<void>,
) {
  const [draft, setDraft] = useState<T>(initial);
  const [base, setBase] = useState<T>(initial);
  const [dirty, setDirty] = useState(false);
  const revision = useRef(0);
  const saving = useRef(false);
  // A successful PUT must not be undone by the cache from before that write.
  const [committedAfter, setCommittedAfter] = useState<number | null>(null);
  const qc = useQueryClient();
  const configState = qc.getQueryState<AllConfig>(["config"]);
  const [syncedSource, setSyncedSource] = useState({ initial, count: configState?.dataUpdateCount });
  const [error, setError] = useState<string | null>(null);
  const [saved, setSaved] = useState(false);
  const [writing, setWriting] = useState(false);
  // Keyed per Secret (for example "sink:<name>"): a later change to the
  // same Secret replaces the earlier one.
  const [staged, setStaged] = useState<Record<string, StagedSecret>>({});
  const mut = useUpdateConfigSection(section);
  const intl = useOptionalIntl();

  // Adjust this component's state before rendering children for a new source.
  // Remember its identity and successful-read count so this converges on the
  // next render, including when a refetch returns structurally identical data.
  if (!dirty && !writing && !mut.isPending && configState?.status === "success"
    && (committedAfter === null || configState.dataUpdateCount > committedAfter)
    && (syncedSource.initial !== initial || syncedSource.count !== configState.dataUpdateCount)) {
    setSyncedSource({ initial, count: configState.dataUpdateCount });
    setDraft(initial);
    setBase(initial);
  }

  const markEdited = () => {
    revision.current++;
    setDirty(true);
    setError(null);
    setSaved(false);
  };

  const update = (patch: Partial<T>) => {
    markEdited();
    setDraft((d) => ({ ...d, ...patch }));
  };

  const replace = (next: SetStateAction<T>) => {
    markEdited();
    setDraft(next);
  };

  // A successful dedicated reset changes both the stored baseline and draft.
  const acceptReset = (transform: (value: T) => T) => {
    markEdited();
    setBase(transform);
    setDraft(transform);
  };

  const stageSecret = (key: string, change: StagedSecret) => {
    markEdited();
    setStaged((s) => {
      // Cancelling an unsaved addition must never delete a credential that
      // belongs to a different configuration.
      if (change.kind === "remove" && s[key]?.kind === "write") {
        const next = {...s};
        delete next[key];
        return next;
      }
      return { ...s, [key]: change };
    });
  };

  const stageAddition = (key: string, reference: string, create: () => Promise<{ name: string }>) => {
    let created = false;
    stageSecret(key, {
      kind: "write",
      run: async () => {
        // After a failed configuration write, retry the same draft using its
        // successful creation receipt. Never overwrite an existing credential.
        if (created) return;
        try {
          const receipt = await create();
          if (receipt?.name === reference) {
            created = true;
            return;
          }
        } catch (error) {
          if (!(error instanceof APIError && [409, 412].includes(error.status))) throw error;
        }
        throw new Error(intl.formatMessage({
          id: "web.routes.admin_settings.secret_name_conflict",
          defaultMessage: "The new credential could not be linked safely. Choose a different name.",
          description: "Adding a provider or notification sink would reuse a stored credential or the server returned a different reference.",
        }));
      },
    });
  };

  const fail = (message: string) => {
    setSaved(false);
    setError(message);
  };

  const run = async () => {
    setSaved(false);
    setError(null);
    const submittedRevision = revision.current;
    // A navigation refresh may still be in flight. Await that same request
    // before checking the baseline or performing any staged Secret writes.
    if (beforeWrite || Object.keys(staged).length > 0 || qc.isFetching({ queryKey: ["config"] })) {
      await qc.refetchQueries({ queryKey: ["config"] }, { cancelRefetch: false });
    }
    const verified = qc.getQueryState<AllConfig>(["config"]);
    if (verified?.status !== "success"
      || (committedAfter !== null && verified.dataUpdateCount <= committedAfter)) {
      setError(intl.formatMessage({ id: "web.routes.admin_settings.could_not_refresh_configuration", defaultMessage: "Could not refresh configuration. Retry the refresh before saving.", description: "Admin settings: error shown when the config could not be re-fetched before a save" }));
      return;
    }
    const latest = verified.data?.[section] ?? initial;
    if (JSON.stringify(latest) !== JSON.stringify(base)) {
      setError(intl.formatMessage({ id: "web.routes.admin_settings.configuration_changed", defaultMessage: "Configuration changed. Copy your edits and reopen this section before saving.", description: "Admin settings: error shown when the saved config changed under an open edit form" }));
      return;
    }
    const body = prepare ? prepare(draft) : draft;
    if (beforeWrite) await beforeWrite(body, verified.data ?? {});
    const changes = staged;
    const list = Object.values(changes);
    try {
      for (const change of list) if (change.kind === "write") await change.run();
    } catch (e) {
      setError(errorTextIntl(intl, e, intl.formatMessage({ id: "web.routes.admin_settings.failed_to_store_a_secret", defaultMessage: "Failed to store a secret", description: "Admin settings: fallback error when a Secret write fails" })));
      return;
    }
    const beforeSave = qc.getQueryState(["config"])?.dataUpdateCount ?? 0;
    const result = await mut.mutateAsync(body as AllConfig[typeof section]);
    // A failed removal does not roll back the configuration. Do not leave it
    // staged for a later save, when that name might belong to a new credential.
    const cleanup = await Promise.allSettled(list.filter(c => c.kind === "remove").map(async c => {
      const version = cleanupVersion(result, section, c.name);
      if (!version) throw new Error(intl.formatMessage(credentialCleanupFailed));
      await c.run(version);
    }));
    setStaged((s) =>
      Object.fromEntries(Object.entries(s).filter(([key, c]) => changes[key] !== c)),
    );
    // Invalidation awaits the GET but swallows its errors. Only a new,
    // successful response supersedes the value that the PUT committed.
    setCommittedAfter(beforeSave);
    const refreshedState = qc.getQueryState<AllConfig>(["config"]);
    const refreshed = refreshedState?.status === "success" && refreshedState.dataUpdateCount > beforeSave
      ? (refreshedState.data?.[section] ?? body) as T
      : body;
    setBase(refreshed);
    const unchanged = revision.current === submittedRevision;
    if (unchanged) {
      setDraft(refreshed);
      setDirty(false);
    }
    if (cleanup.some(result => result.status === "rejected")) {
      fail(intl.formatMessage(credentialCleanupFailed));
    } else setSaved(unchanged);
  };

  const save = () => {
    if (saving.current) return;
    saving.current = true;
    setWriting(true);
    void run().catch(e => {
      fail(errorTextIntl(intl, e, intl.formatMessage({ id: "web.routes.admin_settings.save_failed", defaultMessage: "Save failed", description: "Admin settings: fallback error when saving a section fails" })));
    }).finally(() => {
      saving.current = false;
      setWriting(false);
    });
  };

  return { draft, base, update, replace, acceptReset, save, stageSecret, stageAddition, fail, pending: writing, error, saved };
}
