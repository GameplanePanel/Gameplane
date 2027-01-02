import { useEffect, useState } from "react";
import { Button, Input, ListBox, Select, Switch } from "@heroui/react";
import { TextOption } from "@/components/ui/TextOption";
import { AlertCircle, X } from "lucide-react";
import type { ResourceTarget } from "@/lib/resourceTarget";
import type { GameServerNetworking, GameServerTunnel, RemotePortMapping } from "@/types";
import { useOptionalIntl } from "@/lib/i18n/format";
import { publicCertificatePem, settingLabels } from "@/lib/settingFields";
import { Field } from "./Field";
import { ScopedTunnelCredentials } from "./ScopedTunnelCredentials";
import { sameTunnel, type TunnelControls } from "./useTunnelPresence";

const TUNNEL_PROVIDER_OPTIONS: Array<{ value: "frp" | "tailscale" | "playit"; label: string }> = [
  { value: "frp", label: "frp" },
  { value: "tailscale", label: "Tailscale" },
  { value: "playit", label: "playit.gg" },
];

interface Props {
  target: ResourceTarget;
  controls: TunnelControls;
  stored?: GameServerTunnel;
  resourceVersion?: string;
  settingsRevision?: string;
  net: GameServerNetworking;
  setNet: (value: GameServerNetworking) => void;
  onValidityChange?: (valid: boolean) => void;
}

export function FullTunnelSettings({ target, controls, stored, resourceVersion, settingsRevision, net, setNet, onValidityChange }: Props) {
  const intl = useOptionalIntl();
  const tunnel = net.tunnel;
  const changed = !sameTunnel(stored, tunnel);
  const locked = !controls.status || controls.bound || !!stored?.enabled || controls.saving;
  const canEnable = !!stored && tunnel?.provider === stored.provider && controls.status?.configured === true;
  const invalidCA = tunnel?.frp?.caCertificate !== stored?.frp?.caCertificate &&
    !publicCertificatePem(tunnel?.frp?.caCertificate);
  const providerLabel = intl.formatMessage({ id: "web.routes.tabs.settings.networking.provider", defaultMessage: "Provider", description: "Networking: field label for the tunnel provider picker." });

  // Keep the raw tags text while typing so a comma survives until the next tag is typed.
  const storedTags = tunnel?.tailscale?.tags ?? [];
  const storedTagsJoined = storedTags.join(", ");
  const [tagDraft, setTagDraft] = useState({ from: storedTagsJoined, text: storedTagsJoined });
  if (tagDraft.from !== storedTagsJoined) {
    setTagDraft({
      from: storedTagsJoined,
      text: parseTailscaleTags(tagDraft.text).join() === storedTags.join() ? tagDraft.text : storedTagsJoined,
    });
  }

  // Compute tunnel configuration validity.
  let computedValidityError: string | null = null;
  if (tunnel && changed) {
    const errors: string[] = [];

    if (tunnel.enabled && !stored?.enabled && !canEnable) {
      errors.push(intl.formatMessage({ id: "web.routes.tabs.settings.networking.tunnel_credentials_required", defaultMessage: "Tunnel credentials are required", description: "Networking: validation error when a tunnel is enabled without credentials" }));
    }

    // Provider-specific validation.
    if (tunnel.provider === "frp" && (tunnel.enabled || JSON.stringify(tunnel.frp) !== JSON.stringify(stored?.frp) || stored?.provider !== "frp")) {
      if (invalidCA) errors.push(intl.formatMessage(settingLabels.caInvalid));
      if (!tunnel.frp?.serverAddr) {
        errors.push(intl.formatMessage({ id: "web.routes.tabs.settings.networking.frp_server_address_required", defaultMessage: "Server address is required for frp", description: "Networking: validation error when the frp server address is empty" }));
      }
      const ports = tunnel.frp?.remotePorts ?? [];
      if (ports.length === 0) {
        errors.push(intl.formatMessage({ id: "web.routes.tabs.settings.networking.frp_port_mapping_required", defaultMessage: "At least one port mapping is required for frp", description: "Networking: validation error when no frp port mapping is configured" }));
      } else {
        // Check each port mapping is valid.
        for (let i = 0; i < ports.length; i++) {
          const p = ports[i];
          if (!p.name) {
            errors.push(intl.formatMessage({ id: "web.routes.tabs.settings.networking.port_mapping_name_required", defaultMessage: "Port mapping {index}: name is required", description: "Networking: validation error when a port mapping has no name; {index} is the 1-based position of the mapping" }, { index: i + 1 }));
          }
          if (!Number.isInteger(p.remotePort) || p.remotePort < 1 || p.remotePort > 65535) {
            errors.push(intl.formatMessage({ id: "web.routes.tabs.settings.networking.port_mapping_remote_port_range", defaultMessage: "Port mapping {index}: remote port must be 1–65535", description: "Networking: validation error when a port mapping's remote port is out of range; {index} is the 1-based position of the mapping" }, { index: i + 1 }));
          }
        }
      }
    }
    // tailscale and playit have no additional required fields beyond credentials.

    computedValidityError = errors.length === 0 ? null : errors[0];
  }

  // Call validity change callback whenever computed result changes.
  useEffect(() => {
    const isValid = computedValidityError === null;
    onValidityChange?.(isValid);
  }, [computedValidityError, onValidityChange]);

  return (
    <div className="border-t border-border pt-6">
      <div className="space-y-4">
        <div className="space-y-2">
          <div className="flex items-center gap-3">
            <Switch
              isSelected={tunnel?.enabled ?? false}
              isDisabled={controls.saving || !tunnel || (!tunnel.enabled && !canEnable)}
              onChange={(enabled) => {
                if (tunnel && (!enabled || canEnable)) setNet({ ...net, tunnel: { ...tunnel, enabled } });
              }}
              aria-label={intl.formatMessage({ id: "web.routes.tabs.settings.networking.enable_tunnel", defaultMessage: "Enable tunnel", description: "Networking: switch that turns a relay tunnel on or off; the text is its accessible name, not shown as text" })}
            >
              <Switch.Content>
                <Switch.Control>
                  <Switch.Thumb />
                </Switch.Control>
              </Switch.Content>
            </Switch>
            <span className="text-sm font-medium">{intl.formatMessage({ id: "web.routes.tabs.settings.networking.enable_tunnel", defaultMessage: "Enable tunnel", description: "Networking: switch that turns a relay tunnel on or off; the text is its accessible name, not shown as text" })}</span>
          </div>
          <div className="text-xs text-muted">{intl.formatMessage({ id: "web.routes.tabs.settings.networking.route_players_through_a_relay_so_they", defaultMessage: "Route players through a relay so they can connect without port-forwarding or a public IP.", description: "Networking: hint under the Enable tunnel switch explaining a relay lets players connect without port forwarding or a public IP" })}</div>
        </div>

        <div className="space-y-4 rounded-lg border border-border bg-surface/40 p-4">
          <Field label={providerLabel} hint="">
            <Select
              aria-label={providerLabel}
              isDisabled={locked}
              selectedKey={tunnel?.provider ?? null}
              placeholder={intl.formatMessage({
                id: "web.routes.tabs.settings.scoped.choose_provider",
                defaultMessage: "Select a provider",
                description: "Prompt before choosing the tunnel provider that will receive a credential.",
              })}
              onSelectionChange={(value) => {
                const provider = TUNNEL_PROVIDER_OPTIONS.find(item => item.value === value)?.value;
                if (provider && !locked && provider !== tunnel?.provider) {
                  // Switching away drops the previous provider's fields only
                  // via a reviewed full save, never by mutating a credential.
                  setNet({ ...net, tunnel: stored?.provider === provider ? stored : { provider, enabled: false } });
                }
              }}
            >
              <Select.Trigger className="w-full">
                <Select.Value />
                <Select.Indicator />
              </Select.Trigger>
              <Select.Popover>
                <ListBox className="p-0">
                  {TUNNEL_PROVIDER_OPTIONS.map((opt) => (
                    <TextOption key={opt.value} id={opt.value}>
                      {opt.label}
                    </TextOption>
                  ))}
                </ListBox>
              </Select.Popover>
            </Select>
          </Field>

          {tunnel?.provider === "tailscale" && (
            <div className="rounded-md border-l-4 border-warning bg-warning/10 p-3 text-sm">
              <div className="flex gap-2">
                <AlertCircle className="h-5 w-5 shrink-0 text-warning-soft-foreground" />
                <div>
                  <div className="font-medium text-warning-soft-foreground">{intl.formatMessage({ id: "web.routes.tabs.settings.networking.tailnet_only_not_public", defaultMessage: "Tailnet only — not public", description: "Networking: warning title shown for the Tailscale provider; the line below says the server is reachable only from the Tailscale network" })}</div>
                  <div className="pt-0.5 text-xs text-warning-soft-foreground">{intl.formatMessage({ id: "web.routes.tabs.settings.networking.the_server_becomes_reachable_only_from", defaultMessage: "The server becomes reachable only from your Tailscale network, never from the public internet.", description: "Networking: text under the Tailnet only warning saying the server is reachable only from the user's Tailscale network, never from the public internet" })}</div>
                </div>
              </div>
            </div>
          )}

          <ScopedTunnelCredentials
            target={target}
            controls={controls}
            resourceVersion={resourceVersion ?? ""}
            settingsRevision={settingsRevision}
            savedProvider={stored?.provider ?? null}
            enabled={stored?.enabled}
            locked={changed}
          />

          {tunnel?.provider === "frp" && (
            <>
              <Field label={intl.formatMessage({ id: "web.routes.tabs.settings.networking.server_address", defaultMessage: "Server address", description: "Networking: field label for the frp relay server address" })} hint={intl.formatMessage({ id: "web.routes.tabs.settings.networking.frp_server_address", defaultMessage: "frp server address.", description: "Networking: hint under the frp server address field; frp is a technical term, usually left untranslated" })}>
                <Input
                  disabled={locked}
                  value={tunnel.frp?.serverAddr ?? ""}
                  onChange={(e) =>
                    setNet({
                      ...net,
                      tunnel: {
                        ...tunnel,
                        frp: {
                          ...tunnel.frp,
                          serverAddr: e.target.value,
                          serverPort: tunnel.frp?.serverPort,
                          remotePorts: tunnel.frp?.remotePorts ?? [],
                        },
                      },
                    })
                  }
                  placeholder={intl.formatMessage({ id: "web.routes.tabs.settings.networking.relay_example_com", defaultMessage: "relay.example.com", description: "Networking: example placeholder in the frp server address box; an example host, not a default" })}
                  spellCheck={false}
                />
              </Field>
              <Field label={intl.formatMessage({ id: "web.routes.tabs.settings.networking.server_port", defaultMessage: "Server port", description: "Networking: field label for the port of the frp relay server" })} hint={intl.formatMessage({ id: "web.routes.tabs.settings.networking.frp_server_port_default_7000", defaultMessage: "frp server port (default 7000).", description: "Networking: hint under the frp server port field giving the default port 7000" })}>
                <Input
                  type="number"
                  disabled={locked}
                  value={tunnel.frp?.serverPort ?? 7000}
                  onChange={(e) =>
                    setNet({
                      ...net,
                      tunnel: {
                        ...tunnel,
                        frp: {
                          ...tunnel.frp,
                          serverAddr: tunnel.frp?.serverAddr ?? "",
                          serverPort: e.target.value ? Number(e.target.value) : undefined,
                          remotePorts: tunnel.frp?.remotePorts ?? [],
                        },
                      },
                    })
                  }
                  placeholder={intl.formatMessage({ id: "web.routes.tabs.settings.networking.frp_server_port_placeholder", defaultMessage: "7000", description: "Networking: default frp server port shown as the server port input placeholder" })}
                  inputMode="numeric"
                />
              </Field>
              <Field label={intl.formatMessage(settingLabels.caCertificate)} hint={intl.formatMessage(settingLabels.caHint)}>
                <textarea aria-label={intl.formatMessage(settingLabels.caCertificate)}
                  aria-invalid={invalidCA || undefined}
                  className="block w-full rounded-md border border-border bg-surface px-3 py-2 font-mono text-sm disabled:opacity-65"
                  rows={5} disabled={locked} spellCheck={false} value={tunnel.frp?.caCertificate ?? ""}
                  onChange={event => setNet({
                    ...net,
                    tunnel: {...tunnel, frp: {
                      ...tunnel.frp, serverAddr: tunnel.frp?.serverAddr ?? "", remotePorts: tunnel.frp?.remotePorts ?? [],
                      caCertificate: event.target.value || undefined,
                    }},
                  })} />
              </Field>
              <div>
                <div className="text-sm text-fg">{intl.formatMessage({ id: "web.routes.tabs.settings.networking.port_mappings", defaultMessage: "Port mappings", description: "Networking: heading of the frp port mappings list; the line under it explains each entry names a game port and its remote port" })}</div>
                <div className="pt-1 text-xs text-muted">{intl.formatMessage({ id: "web.routes.tabs.settings.networking.name_and_remote_port_for_each_game_port", defaultMessage: "Name and remote port for each game port.", description: "Networking: hint under the port mappings heading saying each entry holds a name and the remote port for each game port" })}</div>
                <div className="pt-2">
                  <FrpPortMappingEditor
                    values={tunnel.frp?.remotePorts ?? []}
                    onChange={(v) =>
                      setNet({
                        ...net,
                        tunnel: {
                          ...tunnel,
                          frp: {
                            ...tunnel.frp,
                            serverAddr: tunnel.frp?.serverAddr ?? "",
                            serverPort: tunnel.frp?.serverPort,
                            remotePorts: v,
                          },
                        },
                      })
                    }
                  />
                </div>
              </div>
            </>
          )}

          {tunnel?.provider === "tailscale" && (
            <>
              <Field label={intl.formatMessage({ id: "web.routes.tabs.settings.networking.hostname", defaultMessage: "Hostname", description: "Networking: field label for an optional hostname, used for Tailscale or for ingress and external-dns annotations" })} hint={intl.formatMessage({ id: "web.routes.tabs.settings.networking.hostname_in_your_tailnet_optional", defaultMessage: "Hostname in your tailnet (optional).", description: "Networking: hint under the Tailscale hostname field saying it is the hostname in the tailnet and is optional" })}>
                <Input
                  value={tunnel.tailscale?.hostname ?? ""}
                  onChange={(e) =>
                    setNet({
                      ...net,
                      tunnel: {
                        ...tunnel,
                        tailscale: {
                          ...tunnel.tailscale,
                          hostname: e.target.value || undefined,
                          tags: tunnel.tailscale?.tags,
                        },
                      },
                    })
                  }
                  placeholder={intl.formatMessage({ id: "web.routes.tabs.settings.networking.game_server", defaultMessage: "game-server", description: "Networking: example placeholder in the Tailscale hostname box; an example value, not a default" })}
                  spellCheck={false}
                />
              </Field>
              <Field label={intl.formatMessage({ id: "web.routes.tabs.settings.networking.tags", defaultMessage: "Tags", description: "Networking: field label for the optional Tailscale tags" })} hint={intl.formatMessage({ id: "web.routes.tabs.settings.networking.comma_separated_tags_optional", defaultMessage: "Comma-separated tags (optional).", description: "Networking: hint under the Tailscale tags field saying tags are comma-separated and optional" })}>
                <Input
                  value={tagDraft.text}
                  onChange={(e) => {
                    const text = e.target.value;
                    setTagDraft({ from: storedTagsJoined, text });
                    setNet({
                      ...net,
                      tunnel: {
                        ...tunnel,
                        tailscale: {
                          hostname: tunnel.tailscale?.hostname,
                          tags: text ? parseTailscaleTags(text) : undefined,
                        },
                      },
                    });
                  }}
                  placeholder={intl.formatMessage({ id: "web.routes.tabs.settings.networking.tag_server_tag_minecraft", defaultMessage: "tag:server, tag:minecraft", description: "Networking: example placeholder in the Tailscale tags box showing the tag format; an example value, not a default" })}
                  spellCheck={false}
                />
              </Field>
            </>
          )}

          {tunnel?.provider === "playit" && (
            <Field label={intl.formatMessage({ id: "web.routes.tabs.settings.networking.tunnel_name", defaultMessage: "Tunnel name", description: "Label for the playit.gg tunnel name" })} hint={intl.formatMessage({ id: "web.routes.tabs.settings.networking.name_of_the_tunnel_on_playit_gg", defaultMessage: "Name of the tunnel on playit.gg.", description: "Networking: hint under the playit tunnel name field saying it is the name of the tunnel on playit.gg; playit is a technical term" })}>
              <Input
                value={tunnel.playit?.tunnelName ?? ""}
                onChange={(e) =>
                  setNet({
                    ...net,
                    tunnel: {
                      ...tunnel,
                      playit: {
                        tunnelName: e.target.value || undefined,
                      },
                    },
                  })
                }
                placeholder={intl.formatMessage({ id: "web.routes.tabs.settings.networking.my_server", defaultMessage: "my-server", description: "Networking: example placeholder in the playit tunnel name box; an example value, not a default" })}
                spellCheck={false}
              />
            </Field>
          )}
          {tunnel?.provider === "playit" && (
            <div className="rounded-md border-l-4 border-info bg-info/10 p-3 text-sm">
              <div className="text-xs font-medium text-info">{intl.formatMessage({ id: "web.routes.tabs.settings.networking.public_address_assigned_at_runtime", defaultMessage: "Public address assigned at runtime", description: "Networking: title of the info note for playit saying the public address is assigned at runtime" })}</div>
              <div className="pt-0.5 text-xs text-info/80">{intl.formatMessage({ id: "web.routes.tabs.settings.networking.the_tunnel_s_public_address_will_be", defaultMessage: "The tunnel's public address will be assigned by playit.gg and displayed on the connection card.", description: "Networking: text under the playit info note saying playit.gg assigns the public address, which then shows on the connection card" })}</div>
            </div>
          )}
          {computedValidityError && (
            <div className="rounded-md border-l-4 border-danger bg-danger/10 p-3 text-sm">
              <div className="flex gap-2">
                <AlertCircle className="h-5 w-5 shrink-0 text-danger" />
                <div className="text-xs text-danger">{computedValidityError}</div>
              </div>
            </div>
          )}
        </div>
      </div>
    </div>
  );
}

function parseTailscaleTags(text: string): string[] {
  return text
    .split(",")
    .map((t) => t.trim())
    .filter(Boolean);
}

function FrpPortMappingEditor({
  values,
  onChange,
}: {
  values: RemotePortMapping[];
  onChange: (v: RemotePortMapping[]) => void;
}) {
  const intl = useOptionalIntl();
  const update = (idx: number, patch: Partial<RemotePortMapping>) => {
    // Keep incomplete entries in the parent draft. Filtering them out
    // would silently delete a mapping on a save from another section.
    onChange(values.map((port, index) => index === idx ? { ...port, ...patch } : port));
  };
  const remove = (idx: number) => {
    if (values.length > 1) onChange(values.filter((_, index) => index !== idx));
  };
  const add = () => {
    if (values.length < 16) onChange([...values, { name: "", remotePort: 0 }]);
  };

  return (
    <div className="space-y-2">
      {values.length > 0 && (
        <div className="hidden gap-2 text-xs text-muted sm:grid sm:grid-cols-[1fr_120px_32px] sm:items-center">
          <span>{intl.formatMessage({ id: "web.routes.tabs.settings.networking.port_name", defaultMessage: "Port name", description: "Column label for the game port name of a port mapping" })}</span>
          <span>{intl.formatMessage({ id: "web.routes.tabs.settings.networking.remote_port", defaultMessage: "Remote port", description: "Column label for the remote port of a port mapping" })}</span>
          <span />
        </div>
      )}
      {values.map((p, idx) => (
        <div
          key={idx}
          className="grid grid-cols-1 gap-2 rounded border border-border bg-surface/30 p-2 sm:grid-cols-[1fr_120px_32px] sm:items-center sm:border-0 sm:bg-transparent sm:p-0"
        >
          <Input
            value={p.name}
            onChange={(e) => update(idx, { name: e.target.value })}
            placeholder={intl.formatMessage({ id: "web.routes.tabs.settings.networking.game", defaultMessage: "game", description: "Networking: example placeholder in a frp port mapping's name box; an example value, not a default" })}
          />
          <Input
            type="number"
            value={p.remotePort !== 0 ? p.remotePort.toString() : ""}
            onChange={(e) =>
              update(idx, {
                remotePort: e.target.value ? Number(e.target.value) : 0,
              })
            }
            inputMode="numeric"
            placeholder={intl.formatMessage({ id: "web.routes.tabs.settings.networking.remote_port_placeholder", defaultMessage: "8080", description: "Networking: example remote port shown as the port mapping input placeholder" })}
          />
          <Button
            variant="ghost"
            size="sm"
            isIconOnly
            className="justify-self-start sm:justify-self-auto"
            aria-label={intl.formatMessage({ id: "web.routes.tabs.settings.networking.remove", defaultMessage: "Remove", description: "Networking: icon-only button that removes one port mapping or key-value entry; read by screen readers; keep it short" })}
            isDisabled={values.length <= 1}
            onPress={() => remove(idx)}
          >
            <X className="h-3 w-3" />
          </Button>
        </div>
      ))}
      <Button size="sm" variant="secondary" onPress={add} isDisabled={values.length >= 16}>{intl.formatMessage({ id: "web.routes.tabs.settings.networking.add_port_mapping", defaultMessage: "Add port mapping", description: "Button that adds an empty frp port mapping row" })}</Button>
    </div>
  );
}
