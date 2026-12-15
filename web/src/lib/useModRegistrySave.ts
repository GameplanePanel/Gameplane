import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api, type ConfigUpdateResponse } from "./api";
import { ModRegistries } from "./endpoints";
import { cleanupVersion, credentialCleanupFailed, hasManagedRegistryReference, type AllConfig, type KeyedRegistryProvider, type ModRegistriesCfg, type ModRegistryEntry } from "./config";
import { useOptionalIntl } from "./i18n/format";

export type RegistryChange = {
  provider: KeyedRegistryProvider;
  expected?: ModRegistryEntry;
} & ({ kind: "set"; apiKey: string } | { kind: "remove" });

// Key actions save immediately. Read the latest section before writing so a
// different provider's concurrent update is retained; refuse a stale edit of
// this provider before touching its Secret.
export function useModRegistrySave() {
  const qc = useQueryClient();
  const intl = useOptionalIntl();
  return useMutation({
    gcTime: 0,
    mutationFn: async (change: RegistryChange) => {
      const config = await qc.fetchQuery({
        queryKey: ["config"],
        queryFn: ({ signal }) => api<AllConfig>("/admin/config", { signal }),
        staleTime: 0,
      });
      const registries = config.modRegistries?.registries ?? [];
      const previous = registries.find((entry) => entry.provider === change.provider);
      const managed = hasManagedRegistryReference(previous ?? {provider: change.provider}, registries);
      if (Boolean(previous) !== Boolean(change.expected) || previous?.configRef !== change.expected?.configRef
          || previous?.credentialReferenceManaged !== change.expected?.credentialReferenceManaged
          || previous?.credentialReferenceConfigured !== change.expected?.credentialReferenceConfigured
          || (change.kind === "set" && !managed)) {
        throw new Error(intl.formatMessage({ id: "web.routes.admin_settings.configuration_changed", defaultMessage: "Configuration changed. Copy your edits and reopen this section before saving.", description: "Admin settings: error shown when the saved config changed under an open edit form" }));
      }
      const secretName = `gameplane-modreg-${change.provider}`;
      const next: ModRegistriesCfg = { registries: registries.filter((entry) => entry.provider !== change.provider) };
      if (change.kind === "set") {
        await ModRegistries.putSecret(change.provider, change.apiKey);
        next.registries.push({ provider: change.provider, configRef: secretName });
      }
      const result = await api<ConfigUpdateResponse | undefined>("/admin/config/modRegistries", { method: "PUT", body: next });
      // The config PUT has committed. A failed follow-up read or cleanup must
      // not roll the visible configuration back to an older cached response.
      await qc.cancelQueries({ queryKey: ["config"] });
      qc.setQueryData<AllConfig>(["config"], (cached) => ({ ...cached, modRegistries: next }));
      if (change.kind === "remove" && previous && managed) {
        const version = cleanupVersion(result, "modRegistries", change.provider);
        if (!version) throw new Error(intl.formatMessage(credentialCleanupFailed));
        await ModRegistries.deleteSecret(change.provider, version);
      }
      return next;
    },
    // The share switch reads the managed key's state, which a save or delete changes.
    onSettled: async () => {
      await Promise.all([
        qc.invalidateQueries({ queryKey: ["config"] }),
        qc.invalidateQueries({ queryKey: ["admin", "curseforge-share"] }),
      ]);
    },
  });
}
