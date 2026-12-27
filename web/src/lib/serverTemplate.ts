import type { ResourceClient } from "@/lib/endpoints";
import type { GameTemplate } from "@/types";

// A server may still use an earlier revision than the installed catalog.
// Keep the effective transport bound to this server, including scoped views.
export function getServerTemplate(client: ResourceClient, name: string, ns?: string): Promise<GameTemplate> {
  return client.Servers.effectiveTemplate(name, ns);
}
