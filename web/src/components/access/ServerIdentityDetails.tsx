import { useOptionalIntl } from "@/lib/i18n/format";

export function ServerIdentityDetails({ uid }: { uid?: string }) {
  const intl = useOptionalIntl();
  if (!uid) return null;
  return (
    <details className="text-xs text-muted">
      <summary className="cursor-pointer">{intl.formatMessage({
        id: "web.access.server_identity", defaultMessage: "Server identity", description: "Expand to inspect the immutable UID of the server receiving this change",
      })}</summary>
      <code className="break-all">{uid}</code>
    </details>
  );
}
