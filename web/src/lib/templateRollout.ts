import type { GameServer } from "@/types";

export type TemplateRollout = NonNullable<GameServer["spec"]["templateRollout"]>;

export function templateRevision(value: unknown): value is string {
  return typeof value === "string" && /^[0-9a-f]{64}$/.test(value);
}

export function validTemplateRollout(value: unknown): value is TemplateRollout | null | undefined {
  if (value == null) return true;
  if (typeof value !== "object" || Array.isArray(value) ||
    Object.keys(value).some(key => key !== "policy" && key !== "requestedRevision")) return false;
  const {policy, requestedRevision} = value as TemplateRollout;
  return (policy === undefined || policy === "Automatic" || policy === "OnRequest") &&
    (requestedRevision === undefined || templateRevision(requestedRevision));
}

export function validRolloutEdit(value: unknown, desired?: string) {
  return validTemplateRollout(value) && (!value?.requestedRevision ||
    value.policy === "OnRequest" && value.requestedRevision === desired);
}
