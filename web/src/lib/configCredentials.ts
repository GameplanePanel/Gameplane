import type { GameServer, GameTemplate } from "@/types";

// The API returns this in place of stored credentials. A round trip keeps
// the original only in its original position.
export const CONFIG_REDACTED_MARKER = "__gameplane_redacted__";

export function credentialEnvironment(template: GameTemplate) {
  const names = new Set<string>();
  const {rcon, configSchema, capabilities} = template.spec;
  if (rcon?.passwordEnv) names.add(rcon.passwordEnv);
  for (const field of configSchema ?? []) {
    if (field.target !== "file" && field.type === "password") names.add(field.envName || field.name);
  }
  const providers = capabilities?.mods?.registry?.providers;
  if (Array.isArray(providers)) for (const provider of providers) {
    if (provider?.modpacks?.apiKeyEnv) names.add(provider.modpacks.apiKeyEnv);
  }
  return names;
}

// Mirror the public names in serveraccess.CredentialReserved. Only the API
// can check labels, owner UID, external aliases and non-public references.
export function reservedEnvironmentSecrets(
  baseline: GameServer | null, draft: GameServer | null, template?: GameTemplate,
) {
  const names = new Set([
    "gameplane-sftp-host-key", "gameplane-sftp-service-token", "gameplane-agent-ca", "gameplane-agent-client",
    "gameplane-tls", "gameplane-audit-syslog-bridge-token", "gameplane-dns-hub-tls", "gameplane-ca",
  ]);
  const include = (name?: string) => { if (name) names.add(name); };
  for (const server of [baseline, draft]) {
    if (!server) continue;
    for (const suffix of ["-tunnel-auth","-agent-tls","-capture-tls","-config","-files","-rcon","-curseforge-key"]) {
      include(server.metadata.name + suffix);
    }
    include(server.spec.networking?.tunnel?.credentialsSecretRef?.name);
    include(server.spec.backupPolicy?.repoRef?.name);
  }
  const registry = template?.spec.capabilities?.mods?.registry;
  include(template?.spec.rcon?.passwordSecretRef?.name);
  include(registry?.credentialsSecretRef?.name);
  if (Array.isArray(registry?.providers)) {
    for (const provider of registry.providers) include(provider?.credentialsSecretRef?.name);
  }
  return names;
}
