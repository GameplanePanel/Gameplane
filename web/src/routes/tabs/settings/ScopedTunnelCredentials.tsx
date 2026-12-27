import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Button } from "@heroui/react";
import { defineMessages } from "react-intl";
import { api, APIError, settingsRevisionHeaders } from "@/lib/api";
import { useOptionalIntl } from "@/lib/i18n/format";
import { resourceKey, type ResourceTarget } from "@/lib/resourceTarget";
import { httpAction, useServerActionDecisions } from "@/lib/useServerActionDecisions";
import type { TunnelControls } from "./useTunnelPresence";

const keys = { frp: "token", tailscale: "authKey", playit: "secretKey" } as const;
const operation = "/servers/{name}:tunnel-credentials";
const presence = defineMessages({
  configured: {
    id: "web.routes.tabs.settings.scoped.configured",
    defaultMessage: "Configured",
    description: "Server tunnel credential is present.",
  },
  unconfigured: {
    id: "web.routes.tabs.settings.scoped.unconfigured",
    defaultMessage: "Not configured",
    description: "Server tunnel credential is absent.",
  },
});
const requests = {
  replace: httpAction("tunnelCredentials.replace", "PUT " + operation),
  remove: httpAction("tunnelCredentials.remove", "DELETE " + operation),
};

export function ScopedTunnelCredentials({
  target,
  resourceVersion,
  settingsRevision,
  controls,
  savedProvider,
  enabled,
  locked,
}: {
  target: ResourceTarget;
  resourceVersion: string;
  settingsRevision?: string;
  controls: TunnelControls;
  savedProvider?: unknown;
  enabled?: boolean;
  locked?: boolean;
}) {
  const intl = useOptionalIntl();
  const client = useQueryClient();
  const allowed = useServerActionDecisions(target, requests);
  const [provider, setProvider] = useState<keyof typeof keys | "">("");
  const [secret, setSecret] = useState("");
  const [editVersion, setEditVersion] = useState<{ resourceVersion: string; settingsRevision?: string }>();
  const {path, status, queryKey, saving} = controls;
  // A credentials-only delegate can know the provider without being allowed
  // to read that separate setting. A visible provider must match exactly.
  const providers = Object.keys(keys).filter(id => savedProvider === undefined || savedProvider === id);
  const replace = status?.canReplace === true && allowed("replace") && providers.length > 0;
  const remove = !enabled && status?.canRemove === true && allowed("remove");
  const ready = !!provider && providers.includes(provider) && !!secret.trim() && !!editVersion?.resourceVersion;
  if ((provider || secret) && (!status?.canReplace || (!allowed.checking && !replace) ||
    (provider && !providers.includes(provider)))) {
    setSecret("");
    setProvider("");
    setEditVersion(undefined);
  }
  const refresh = () => Promise.all([
    client.invalidateQueries({queryKey}),
    client.invalidateQueries({queryKey:resourceKey(target,"typed-settings")}),
    client.invalidateQueries({queryKey:resourceKey(target,"server")}),
  ]);
  const save = useMutation({
    mutationKey: queryKey,
    mutationFn: (mode: "replace" | "remove") => {
      const selected = mode === "replace" ? editVersion : { resourceVersion, settingsRevision };
      if (locked || !resourceVersion || !selected?.resourceVersion || (mode === "replace" ? !replace || !ready : !remove))
        throw new Error("Tunnel credential change unavailable");
      return api<void>(
        path + "&resourceVersion=" + encodeURIComponent(selected.resourceVersion),
        {
          method: mode === "replace" ? "PUT" : "DELETE",
          cluster: target.cluster,
          headers: settingsRevisionHeaders(selected.settingsRevision),
          body:
            mode === "replace" && provider ? { provider, values: { [keys[provider]]: secret } } : undefined,
        },
      );
    },
    onSuccess: () => {
      setSecret("");
      setProvider("");
      setEditVersion(undefined);
      return refresh();
    },
    onError: (err) => {
      if (err instanceof APIError && [403,404,409].includes(err.status)) {
        setSecret("");
        setProvider("");
        setEditVersion(undefined);
        return refresh();
      }
    },
  });
  const label = intl.formatMessage({
    id: "web.routes.tabs.settings.networking.tunnel_credentials",
    defaultMessage: "Tunnel credentials",
    description: "Label for the tunnel credential field and its status section",
  });
  return (
    <fieldset className="space-y-2" disabled={saving || locked}>
      <legend className="text-sm font-medium">{label}</legend>
      {status && (
        <output>
          {intl.formatMessage(status.configured ? presence.configured : presence.unconfigured)}
        </output>
      )}
      <p className="text-xs text-muted">{intl.formatMessage({
        id: "web.routes.tabs.settings.scoped.tunnel_setup",
        defaultMessage: "Save the provider before storing credentials. To change providers, disable the tunnel and remove its credentials first.",
        description: "Explains the order of server tunnel setup and how to change the credential recipient.",
      })}</p>
      {replace && (
        <div className="flex flex-wrap items-end gap-2">
          <label>
            {intl.formatMessage({
              id: "web.routes.tabs.settings.scoped.provider",
              defaultMessage: "Provider",
              description: "Tunnel provider for a credential replacement.",
            })}
            <select
              value={provider}
              onChange={(e) => {
                save.reset();
                setEditVersion({ resourceVersion, settingsRevision });
                setProvider(e.target.value as keyof typeof keys);
                setSecret("");
              }}
              className="block min-h-9 rounded-md border border-border bg-surface px-2"
            >
              <option value="" disabled>
                {intl.formatMessage({
                  id: "web.routes.tabs.settings.scoped.choose_provider",
                  defaultMessage: "Select a provider",
                  description: "Prompt before choosing the tunnel provider that will receive a credential.",
                })}
              </option>
              {providers.map((id) => (
                <option key={id} value={id}>
                  {id}
                </option>
              ))}
            </select>
          </label>
          <input
            aria-label={label}
            type="password"
            autoComplete="new-password"
            value={secret}
            onChange={(e) => setSecret(e.target.value)}
            className="min-h-9 rounded-md border border-border bg-surface px-2"
          />
          <Button
            size="sm"
            isDisabled={!ready || !resourceVersion || saving || locked}
            onPress={() => save.mutate("replace")}
          >
            {intl.formatMessage({
              id: "web.routes.tabs.settings.networking.save_credential",
              defaultMessage: "Save credential",
              description: "Button that saves the tunnel credential",
            })}
          </Button>
        </div>
      )}
      {remove && (
        <Button
          size="sm"
          variant="ghost"
          isDisabled={!resourceVersion || saving || locked}
          onPress={() => save.mutate("remove")}
        >
          {intl.formatMessage({
            id: "web.routes.tabs.settings.networking.remove_tunnel_credentials",
            defaultMessage: "Remove tunnel credentials",
            description:
              "Networking: icon-only button that removes the stored tunnel credentials; read by screen readers; keep it short",
          })}
        </Button>
      )}
      {save.isError && (
        <p role="alert">
          {intl.formatMessage({
            id: "web.routes.tabs.settings.scoped.denied",
            defaultMessage: "This change is unavailable for the selected server.",
            description: "A server field or the operation required by the proposed value is unavailable.",
          })}
        </p>
      )}
    </fieldset>
  );
}
