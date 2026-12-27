import { Button } from "@heroui/react";
import { useOptionalIntl } from "@/lib/i18n/format";
import { settingLabels } from "@/lib/settingFields";
import { templateRevision, type TemplateRollout } from "@/lib/templateRollout";

export function TemplateRolloutEditor({value, desired, disabled, onChange}: {
  value?: TemplateRollout | null;
  desired?: string;
  disabled: boolean;
  onChange: (next: TemplateRollout | null) => void;
}) {
  const intl = useOptionalIntl();
  const available = templateRevision(desired);
  const requested = value?.requestedRevision;
  return (
    <div className="max-w-xl space-y-3">
      <label className="block text-sm font-medium">
        <span className="mb-1 block">{intl.formatMessage(settingLabels.rollout)}</span>
        <select className="min-h-9 w-full rounded-md border border-border bg-surface px-3 py-1.5 disabled:opacity-65"
          disabled={disabled} value={value?.policy ?? ""}
          onChange={(event) => {
            const policy = event.target.value;
            if (policy === "Automatic" || policy === "OnRequest") onChange({policy});
            else if (policy === "") onChange(null);
          }}>
          <option value="">{intl.formatMessage({
            id: "web.routes.tabs.settings.version.rollout_default", defaultMessage: "Use default (automatic)",
            description: "Clear the server override for template updates",
          })}</option>
          <option value="Automatic">{intl.formatMessage({
            id: "web.routes.tabs.settings.version.rollout_automatic", defaultMessage: "Automatic",
            description: "Automatically adopt the installed template revision",
          })}</option>
          <option value="OnRequest">{intl.formatMessage({
            id: "web.routes.tabs.settings.version.rollout_on_request", defaultMessage: "On request",
            description: "Wait for an explicit request before adopting an installed template revision",
          })}</option>
        </select>
      </label>
      <p className="text-xs text-muted">{intl.formatMessage({
        id: "web.routes.tabs.settings.version.rollout_hint",
        defaultMessage: "Automatic applies installed template updates as they arrive. On request keeps the current template until you request a specific revision. Applying an update can restart the server.",
        description: "How the template update policy affects a running server",
      })}</p>
      {requested && (
        <div className="space-y-1 text-xs">
          <p>{intl.formatMessage({
            id: "web.routes.tabs.settings.version.rollout_requested", defaultMessage: "Requested revision",
            description: "The exact template digest in the current server settings draft",
          })}</p>
          <code className="block break-all">{requested}</code>
          {!disabled && <Button size="sm" variant="ghost" onPress={() => onChange(value?.policy ? {policy: value.policy} : null)}>
            {intl.formatMessage({
              id: "web.routes.tabs.settings.version.rollout_clear", defaultMessage: "Clear request",
              description: "Remove the requested revision from the settings draft",
            })}
          </Button>}
        </div>
      )}
      {value?.policy === "OnRequest" && !available && <p className="text-xs text-muted">{intl.formatMessage({
        id: "web.routes.tabs.settings.version.rollout_unavailable",
        defaultMessage: "No installed template revision is available to request.",
        description: "A template revision must be advertised by the selected server before it can be requested",
      })}</p>}
      {value?.policy === "OnRequest" && available && requested !== desired && (
        <div className="space-y-1 text-xs">
          <p>{intl.formatMessage({
            id: "web.routes.tabs.settings.version.rollout_installed", defaultMessage: "Installed revision",
            description: "The exact installed template digest this server can request",
          })}</p>
          <code className="block break-all">{desired}</code>
          {!disabled && <Button size="sm" variant="outline"
            onPress={() => onChange({policy: "OnRequest", requestedRevision: desired})}>
            {intl.formatMessage({
              id: "web.routes.tabs.settings.version.rollout_request", defaultMessage: "Request this revision",
              description: "Select the displayed template revision for the next settings save",
            })}
          </Button>}
        </div>
      )}
    </div>
  );
}
