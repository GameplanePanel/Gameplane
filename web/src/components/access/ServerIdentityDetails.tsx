import { useOptionalIntl } from "@/lib/i18n/format";

export function ServerIdentityDetails({ uid, registrationUid, namespaceUid }: { uid?: string; registrationUid?: string; namespaceUid?: string }) {
  const intl = useOptionalIntl();
  if (!uid && !registrationUid && !namespaceUid) return null;
  return (
    <details className="text-xs text-muted">
      <summary className="cursor-pointer">{uid ? intl.formatMessage({
        id: "web.access.server_identity", defaultMessage: "Server identity", description: "Expand to inspect the immutable UID of the server receiving this change",
      }) : intl.formatMessage({
        id: "web.access.review_identity_details", defaultMessage: "Identity details", description: "Expand immutable cluster, namespace and server IDs recorded during the upgrade",
      })}</summary>
      {registrationUid || namespaceUid ? (
        <dl className="mt-2 grid min-w-0 gap-2">
          {[
            { label: intl.formatMessage({ id: "web.access.review_server_uid", defaultMessage: "Server UID", description: "Immutable server in an upgrade review item" }), value: uid },
            { label: intl.formatMessage({ id: "web.access.review_registration_uid", defaultMessage: "Cluster registration UID", description: "Immutable cluster registration in an upgrade review item" }), value: registrationUid },
            { label: intl.formatMessage({ id: "web.access.review_namespace_uid", defaultMessage: "Namespace UID", description: "Immutable namespace in an upgrade review item" }), value: namespaceUid },
          ].filter(field => field.value).map(field => <div key={field.label}>
            <dt>{field.label}</dt>
            <dd className="break-all font-mono">{field.value}</dd>
          </div>)}
        </dl>
      ) : <code className="break-all">{uid}</code>}
    </details>
  );
}
