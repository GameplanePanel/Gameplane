import { useOptionalIntl } from "@/lib/i18n/format";
import { accessMessages as m } from "./accessMessages";

interface Contribution {
  selected: boolean;
  view: boolean;
  selections?: string[];
  viewSelections?: string[];
  broad?: boolean;
}
export interface IssuanceEffect {
  duty: string;
  viewDuty: string;
  scope: {cluster: string; registrationUid: string; namespace?: string};
  before: Contribution;
  after: Contribution;
  lifetimeHours?: number;
}

export function CredentialImpact({effects}: {effects: IssuanceEffect[]}) {
  const intl = useOptionalIntl();
  return <section className="space-y-3">
    <h4 className="font-semibold">{intl.formatMessage({id:"web.access.credential_impact", defaultMessage:"Credential issuance by this role",description:"Before and after credential issuance rights provided by the edited role or assignment"})}</h4>
    {effects.map(effect=><article className="space-y-1 border-t border-border pt-2 text-sm" key={JSON.stringify([effect.scope.cluster,effect.scope.registrationUid,effect.duty])}>
      <strong>{effect.duty}</strong>
      <p className="font-mono text-xs">{[effect.scope.cluster,effect.scope.registrationUid].filter(Boolean).join(" / ")}</p>
      {(["before","after"] as const).map(phase=>{
        const grant=effect[phase];
        const status=grant.selected ? grant.view ? "granted" : "missing" : grant.view ? "view" : "absent";
        return <div key={phase}>
          <p>{intl.formatMessage({id:"web.access.credential_grant",defaultMessage:"{phase} · {status, select, granted {Issuance and its required view are granted} missing {Issuance selected; requires {view}} view {Required view {view} is granted. Another role can supply the issuance permission.} other {Issuance unavailable from this role}}",description:"Credential impact from the current or proposed role and its matching view prerequisite"}, {phase:intl.formatMessage(m[phase]),status,view:effect.viewDuty})}</p>
          {!!grant.selections?.length && <p className="font-mono text-xs">{[effect.duty,...grant.selections].join(" / ")}</p>}
          {!!grant.viewSelections?.length && <p className="font-mono text-xs">{[effect.viewDuty,...grant.viewSelections].join(" / ")}</p>}
          {grant.broad && effect.duty==="sftp:tokens:issue" && <p>{intl.formatMessage({id:"web.access.credential_historical_scope",defaultMessage:"The cluster management grant permits issuance on every registered cluster.",description:"Trust scope of the historical cluster:manage service-token permission"})}</p>}
        </div>;
      })}
      <p>{effect.duty==="cluster:joinNode" ? intl.formatMessage({id:"web.access.join_token_lifetime",defaultMessage:"Joining a node requires cluster operations to be enabled. A previously issued bootstrap token stays valid until cluster-side revocation or expiry after {hours} hours.",description:"Impact and lifetime of an issued Kubernetes bootstrap token"},{hours:effect.lifetimeHours}) : effect.duty==="cluster:issueKubeconfig" ? intl.formatMessage({id:"web.access.kubeconfig_lifetime",defaultMessage:"Issuance requires cluster operations to be enabled. The requested client certificate lifetime is {hours, plural, one {# hour} other {# hours}}. The cluster controls its actual expiry and access after issuance.",description:"Cluster-side lifetime and authorization of a minted reader kubeconfig"},{hours:effect.lifetimeHours}) : intl.formatMessage({id:"web.access.service_token_trust",defaultMessage:"An issued token authenticates a trusted SFTP service for this registration. Removing issuance rights leaves existing tokens valid until separately revoked.",description:"Trust scope and independent revocation of SFTP service credentials"})}</p>
    </article>)}
  </section>;
}
