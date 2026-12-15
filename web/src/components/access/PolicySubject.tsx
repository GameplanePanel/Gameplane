import { useOptionalIntl } from "@/lib/i18n/format";
import { activeSubject, type PolicyTarget } from "@/lib/serverAccess";

/** Dormant assignments stay in the review. They do not provide live access. */
export function PolicySubject({target}: {target: PolicyTarget}) {
  const intl = useOptionalIntl();
  if (activeSubject(target)) return null;
  const state = target.suspended ? target.pendingSetup ? "both" : "suspended" : "pending";
  return <div className="flex flex-wrap items-center gap-2 text-xs text-muted">
    {target.suspended && <span className="rounded bg-surface-secondary px-2 py-1">
      {intl.formatMessage({id:"web.access.template_impact.suspended",defaultMessage:"Suspended",description:"This account will receive the displayed access only after it is re-enabled"})}
    </span>}
    <span>{intl.formatMessage({
      id: "web.access.prospective_changes",
      defaultMessage: "{state, select, both {Access changes apply after reactivation and account setup.} suspended {Access changes apply after reactivation.} other {Access changes apply after account setup.}}",
      description: "A dormant assignment's permissions are prospective, pending activation, setup or both.",
    }, {state})}</span>
  </div>;
}
