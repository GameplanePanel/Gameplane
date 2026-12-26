import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { api } from "@/lib/api";
import type { ContentControl } from "@/lib/contentConfig";
import { resourceKey, type ResourceTarget } from "@/lib/resourceTarget";
import { httpAction, type ActionRequest } from "@/lib/useServerActionDecisions";
import type { GameTemplate } from "@/types";

interface Control {
  kind: string;
  label?: string;
  choices?: string[];
  versionChoices?: Pick<GameTemplate["spec"], "versions" | "customVersion">;
  desiredTemplateRevision?: string;
  editable: boolean;
  contentControl?: ContentControl;
  removalOnly?: boolean;
}
export function editableControl(control?: Control, base?: Control): control is Control {
  if (!control?.editable || !base?.editable || control.kind !== base.kind ||
    control.contentControl !== base.contentControl || !!control.removalOnly !== !!base.removalOnly ||
    control.desiredTemplateRevision !== base.desiredTemplateRevision ||
    JSON.stringify(control.versionChoices) !== JSON.stringify(base.versionChoices) ||
      JSON.stringify(control.choices) !== JSON.stringify(base.choices)) return false;
  return control.contentControl === undefined || control.contentControl === "appendMods" ||
    (control.removalOnly === true && ["mods", "modpack", "protected"].includes(control.contentControl));
}
export interface Section {
  uid: string;
  resourceVersion: string;
  fields: Record<string, unknown>;
  controls?: Record<string, Control>;
  securityStatus?: Record<string, { desired?: { value?: unknown }; applied?: { value?: unknown } }>;
}
export interface Draft {
  base: Section;
  edits: Record<string, string>;
}

// A grant on templateRollout can make the Version section available without
// authorizing a game version read or switch.
export function gameVersionControl(data?: Section) {
  const control = data?.controls?.version;
  if (!data || !Object.hasOwn(data.fields, "version") || control?.kind !== "string" ||
    (!control.versionChoices?.versions?.length && !control.versionChoices?.customVersion) ||
    (data.fields.version != null && typeof data.fields.version !== "string")) return;
  return control;
}

export function useTypedSettings(target: ResourceTarget, section: string, enabled = true) {
  const params = new URLSearchParams({ namespace: target.namespace ?? "", expectedUid: target.uid ?? "" });
  const path =
    "/servers/" + encodeURIComponent(target.name) + "/settings/" + encodeURIComponent(section) + "?" + params;
  const queryKey = resourceKey(target, "typed-settings", section);
  const query = useQuery({
    queryKey,
    enabled: enabled && !!target.uid && !!target.namespace,
    retry: false,
    refetchInterval: 10000,
    queryFn: ({ signal }) => api<Section>(path, { cluster: target.cluster, signal }),
  });
  const data = !enabled || query.isError || query.data?.uid !== target.uid ? undefined : query.data;
  return { queryKey, query, data, path };
}

export function fieldPreview(section: string, key: string, value: unknown, password: boolean): ActionRequest {
  // Password values never enter query keys or cached query functions. The
  // effective password schema validates length; the PUT rechecks the secret.
  const previewValue =
    password && typeof value === "string"
      ? "x".repeat(new TextEncoder().encode(value).length)
      : value;
  return {
    ...httpAction("settings." + section + ".edit", "PUT /servers/{name}/settings/" + section),
    selector: { field: key },
    value: previewValue,
  };
}

export function useSettingsDrafts() {
  const [drafts, setDrafts] = useState<Record<string, Draft>>({});
  const changeDraft = (section: string, draft?: Draft) => {
    setDrafts((previous) => {
      const next = { ...previous };
      if (draft && Object.keys(draft.edits).length) next[section] = draft;
      else delete next[section];
      return next;
    });
  };
  return { drafts, changeDraft };
}
