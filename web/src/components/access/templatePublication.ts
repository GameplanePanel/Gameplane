import { hashKey } from "@tanstack/react-query";
import { activeSubject, policyServerKey, type PolicyTarget } from "@/lib/serverAccess";
import type { Candidate, Policy, Proposal } from "./TemplateAccessDecision";
import type { Change } from "./DecisionChanges";

interface Origin {
  candidate: Candidate;
  templateUid: string;
  serverUid?: string;
}

export interface TemplateSelection extends Origin {
  policy: Policy;
}

export interface Installation {
  cluster: string;
  template: string;
  templateUid: string;
  namespace?: string;
  server?: string;
  serverUid?: string;
}

export interface TemplateImpactData extends Origin {
  installations: {cluster: string; template: string; uid: string}[];
  matchingServers: {cluster: string; namespace: string; server: string; uid: string}[];
  selection: Proposal;
  preview: string;
  before: Policy;
  after: Policy;
  targets: PolicyTarget[];
  usernames?: Record<string, string>;
  affectedServerCount: number;
  partial: boolean;
  future: boolean;
}

export function templatePath(installation: Installation, effectiveUid?: string, preview = false) {
  const {cluster,template,templateUid,server,namespace,serverUid} = installation;
  const params = new URLSearchParams({cluster});
  if (server && namespace && serverUid) {
    params.set("namespace",namespace);
    params.set("server",server);
    params.set("expectedServerUid",serverUid);
    // A running server can pin an earlier revision of this installation.
    if (effectiveUid) params.set("expectedTemplateUid",effectiveUid);
  } else params.set("expectedTemplateUid",templateUid);
  return "/access/templates/" + encodeURIComponent(template) + (preview ? "/preview?" : "?") + params;
}

export function matchesInstallation(installation: Installation, data: TemplateSelection) {
  return !!data?.templateUid && data.serverUid === installation.serverUid &&
    (installation.serverUid || installation.templateUid === data.templateUid) &&
    !!data.candidate?.identity && data.policy?.identity === data.candidate.identity;
}

export function accessChanged(change: Change) {
  return (change.before.status === "permitted") !== (change.after.status === "permitted");
}

export function changedTargets(targets: PolicyTarget[]) {
  return targets.filter(t => activeSubject(t) && t.decisions.some(accessChanged));
}

export function matchesPublication(data: TemplateSelection, proposed: Proposal, review: TemplateImpactData) {
  if (!review || typeof review.preview !== "string" || !review.preview.trim() ||
      review.templateUid !== data.templateUid || review.serverUid !== data.serverUid ||
      review.after?.identity !== data.candidate.identity || review.after.lastDecision !== proposed.operation ||
      hashKey([review.selection, review.candidate, review.before]) !== hashKey([proposed, data.candidate, data.policy]) ||
      !Array.isArray(review.matchingServers) || !Array.isArray(review.installations) || !Array.isArray(review.targets) ||
      typeof review.partial !== "boolean" || review.future !== true) return false;
  // The total counts live changes, not prospective grants or a new source
  // of a permission the account already holds.
  const servers = new Set(review.matchingServers.map(s => hashKey([s.cluster,s.namespace,s.server,s.uid])));
  if (servers.size !== review.matchingServers.length || review.targets.some(t =>
    !servers.has(hashKey([t.cluster,t.namespace,t.server,t.uid])) || !Array.isArray(t.decisions))) return false;
  return new Set(changedTargets(review.targets).map(policyServerKey)).size === review.affectedServerCount;
}

export function distinctNames(items: {id:string; name:string}[]) {
  const names = new Map<string, Set<string>>();
  for (const {id,name} of items) {
    const ids = names.get(name) ?? new Set<string>();
    ids.add(id);
    names.set(name,ids);
  }
  return (id: string, name: string) => names.get(name)?.size === 1 ? name : name + " (" + id + ")";
}
