import { useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Button } from "@heroui/react";
import { defineMessages } from "react-intl";
import { api, APIError } from "@/lib/api";
import { useOptionalIntl } from "@/lib/i18n/format";
import { resourceKey, type ResourceTarget } from "@/lib/resourceTarget";
import { httpAction, useServerActionDecisions } from "@/lib/useServerActionDecisions";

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
  refresh,
}: {
  target: ResourceTarget;
  resourceVersion: string;
  refresh: () => void;
}) {
  const intl = useOptionalIntl();
  const allowed = useServerActionDecisions(target, requests);
  const [provider, setProvider] = useState<keyof typeof keys | "">("");
  const [secret, setSecret] = useState("");
  const [editVersion, setEditVersion] = useState("");
  const params = new URLSearchParams({ namespace: target.namespace ?? "", expectedUid: target.uid ?? "" });
  const path = "/servers/" + encodeURIComponent(target.name) + ":tunnel-credentials?" + params;
  const credentials = useQuery({
    queryKey: resourceKey(target, "tunnel-credential-presence"),
    enabled: !!target.uid,
    queryFn: ({ signal }) => api<{ configured: boolean }>(path, { cluster: target.cluster, signal }),
    retry: false,
    refetchInterval: 10000,
  });
  const save = useMutation({
    mutationFn: (mode: "replace" | "remove") =>
      api<void>(
        path + "&resourceVersion=" + encodeURIComponent(mode === "replace" ? editVersion : resourceVersion),
        {
          method: mode === "replace" ? "PUT" : "DELETE",
          cluster: target.cluster,
          body:
            mode === "replace" && provider ? { provider, values: { [keys[provider]]: secret } } : undefined,
        },
      ),
    onSuccess: () => {
      setSecret("");
      setProvider("");
      setEditVersion("");
      void credentials.refetch();
      refresh();
    },
    onError: (err) => {
      if (err instanceof APIError && err.status === 409) {
        setSecret("");
        setProvider("");
        setEditVersion("");
        refresh();
      }
    },
  });
  const label = intl.formatMessage({
    id: "web.routes.tabs.settings.networking.tunnel_credentials",
    defaultMessage: "Tunnel credentials",
    description: "Label for the tunnel credential field and its status section",
  });
  return (
    <fieldset className="space-y-2" disabled={save.isPending}>
      <legend className="text-sm font-medium">{label}</legend>
      {credentials.data && !credentials.isError && (
        <output>
          {intl.formatMessage(credentials.data.configured ? presence.configured : presence.unconfigured)}
        </output>
      )}
      {credentials.data && !credentials.isError && allowed("replace") && (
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
                setEditVersion(resourceVersion);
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
              {Object.keys(keys).map((id) => (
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
            isDisabled={!provider || !secret || !editVersion || save.isPending}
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
      {credentials.data?.configured && !credentials.isError && allowed("remove") && (
        <Button
          size="sm"
          variant="ghost"
          isDisabled={!resourceVersion || save.isPending}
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
