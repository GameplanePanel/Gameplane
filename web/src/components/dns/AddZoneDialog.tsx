// Add DNS zone dialog (spec 046, T059; designs 440032010-3836 Cloudflare,
// -4364 OVH, -4906 Hetzner, -5434 RFC 2136, -5978 Hosted). A provider zone can
// be created in several clusters at once; a hosted zone lives in exactly one.
// Field validation is minimal and client-side; the server's message is shown
// inline.
import { useState } from "react";
import {
  Button,
  Checkbox,
  Input,
  Label,
  ListBox,
  ModalBackdrop,
  ModalBody,
  ModalContainer,
  ModalDialog,
  ModalFooter,
  ModalHeader,
  ModalHeading,
  Radio,
  RadioGroup,
  Select,
} from "@heroui/react";
import { Loader2 } from "lucide-react";
import { TextOption } from "@/components/ui/TextOption";
import { useOptionalIntl } from "@/lib/i18n/format";
import type { DNSProvider, DNSZoneCreate, DNSZoneKind } from "@/types";
import { DialogField, HINT_CLASS, LABEL_CLASS, MONO_INPUT_CLASS } from "./fields";
import { HostedZoneFields, hostedFromForm, initialHostedForm, type HostedForm } from "./HostedZoneFields";
import { dnsCommonMessages as C, zoneDialogMessages as M } from "./messages";
import { CREDENTIAL_FIELDS, DNS_DEFAULT_TTL, DNS_PROVIDERS, PROVIDER_LABEL, parseTTL, type DnsCluster } from "./model";

export interface AddZoneFormState {
  zone: string;
  kind: DNSZoneKind;
  provider: DNSProvider;
  credentials: Record<string, string>;
  ttl: string;
  clusters: string[];
  hosted: HostedForm;
}

function initialCredentials(provider: DNSProvider): Record<string, string> {
  return Object.fromEntries(CREDENTIAL_FIELDS[provider].map((f) => [f.key, f.initial ?? ""]));
}

export function initialAddZoneForm(clusters: readonly DnsCluster[]): AddZoneFormState {
  return {
    zone: "",
    kind: "Provider",
    provider: "cloudflare",
    credentials: initialCredentials("cloudflare"),
    ttl: String(DNS_DEFAULT_TTL),
    clusters: clusters[0] ? [clusters[0].name] : [],
    hosted: initialHostedForm(),
  };
}

export interface AddZoneRequest {
  body: DNSZoneCreate;
  /** The cluster the request is sent to (?cluster=). */
  cluster: string;
}

// buildZoneCreate maps the form onto the POST /dns/zones body, or null when a
// required value is missing or out of range.
export function buildZoneCreate(f: AddZoneFormState): AddZoneRequest | null {
  const zone = f.zone.trim().toLowerCase().replace(/\.$/, "");
  const ttl = parseTTL(f.ttl);
  const cluster = f.clusters[0];
  if (zone === "" || Number.isNaN(ttl) || cluster === undefined) return null;
  const defaultTTL = ttl ?? DNS_DEFAULT_TTL;
  if (f.kind === "Hosted") {
    const hosted = hostedFromForm(f.hosted);
    if (!hosted) return null;
    return { body: { zone, kind: "Hosted", defaultTTL, hosted, clusters: [cluster] }, cluster };
  }
  const credentials: Record<string, string> = {};
  for (const field of CREDENTIAL_FIELDS[f.provider]) {
    const value = (f.credentials[field.key] ?? "").trim();
    if (value === "") return null;
    credentials[field.key] = value;
  }
  return { body: { zone, kind: "Provider", provider: f.provider, credentials, defaultTTL, clusters: [...f.clusters] }, cluster };
}

export interface AddZoneDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** Clusters whose DNS layer is on. */
  clusters: readonly DnsCluster[];
  busy: boolean;
  error: string | null;
  onSubmit: (request: AddZoneRequest) => void;
}

export function AddZoneDialog({ open, ...rest }: AddZoneDialogProps) {
  // The form remounts per open, so it always starts empty.
  if (!open) return null;
  return <AddZoneForm {...rest} />;
}

function AddZoneForm({ onOpenChange, clusters, busy, error, onSubmit }: Omit<AddZoneDialogProps, "open">) {
  const intl = useOptionalIntl();
  const [f, setF] = useState<AddZoneFormState>(() => initialAddZoneForm(clusters));
  const [touched, setTouched] = useState(false);
  const set = (patch: Partial<AddZoneFormState>) => setF((cur) => ({ ...cur, ...patch }));
  const request = buildZoneCreate(f);
  const hosted = f.kind === "Hosted";

  const submit = () => {
    setTouched(true);
    if (!request || busy) return;
    onSubmit(request);
  };

  const setKind = (kind: DNSZoneKind) =>
    // A hosted zone takes one cluster: keep the first selected one.
    set({ kind, clusters: kind === "Hosted" ? f.clusters.slice(0, 1) : f.clusters });

  const toggleCluster = (name: string, selected: boolean) =>
    set({ clusters: selected ? [...f.clusters.filter((c) => c !== name), name] : f.clusters.filter((c) => c !== name) });

  return (
    <ModalBackdrop
      isOpen onOpenChange={onOpenChange}
      isDismissable={!busy} isKeyboardDismissDisabled={busy}
    >
        <ModalContainer>
          <ModalDialog className="w-[480px] max-w-[calc(100vw-2rem)]">
            <ModalHeader>
              <ModalHeading>{intl.formatMessage(M.addTitle)}</ModalHeading>
              <p className="text-xs text-muted">{intl.formatMessage(M.addDescription)}</p>
            </ModalHeader>
            <ModalBody className="max-h-[70vh] gap-4 overflow-y-auto">
              <DialogField id="dns-zone" label={intl.formatMessage(M.zone)} hint={intl.formatMessage(M.zoneHint)}>
                <Input id="dns-zone" className={MONO_INPUT_CLASS} spellCheck={false} autoFocus value={f.zone} onChange={(e) => set({ zone: e.target.value })} placeholder={intl.formatMessage(M.zonePlaceholder)} />
              </DialogField>

              <div className="flex flex-col gap-1.5">
                <span id="dns-kind-label" className={LABEL_CLASS}>{intl.formatMessage(M.kind)}</span>
                <RadioGroup
                  aria-labelledby="dns-kind-label"
                  orientation="horizontal"
                  value={f.kind}
                  onChange={(v) => setKind(v === "Hosted" ? "Hosted" : "Provider")}
                  className="flex flex-row flex-wrap gap-x-6 gap-y-2"
                >
                  <Radio value="Provider">
                    <Radio.Content className="flex items-center gap-2">
                      <Radio.Control className="shrink-0" />
                      <span className="text-sm">{intl.formatMessage(C.kindProviderApi)}</span>
                    </Radio.Content>
                  </Radio>
                  <Radio value="Hosted">
                    <Radio.Content className="flex items-center gap-2">
                      <Radio.Control className="shrink-0" />
                      <span className="text-sm">{intl.formatMessage(C.kindHostedByGameplane)}</span>
                    </Radio.Content>
                  </Radio>
                </RadioGroup>
                <p className={HINT_CLASS}>{intl.formatMessage(hosted ? M.kindHostedHint : M.kindProviderHint)}</p>
              </div>

              {!hosted && (
                <>
                  <Select
                    className="flex flex-col gap-1.5"
                    value={f.provider}
                    onChange={(v) => {
                      const provider = v as DNSProvider;
                      set({ provider, credentials: initialCredentials(provider) });
                    }}
                    aria-label={intl.formatMessage(M.provider)}
                  >
                    <Label className={LABEL_CLASS}>{intl.formatMessage(M.provider)}</Label>
                    <Select.Trigger className="w-full items-center rounded border border-border bg-surface px-3 py-2 text-sm hover:bg-surface/80">
                      <Select.Value />
                      <Select.Indicator className="ml-auto h-4 w-4" />
                    </Select.Trigger>
                    <Select.Popover className="rounded border border-border">
                      <ListBox aria-label={intl.formatMessage(M.provider)}>
                        {DNS_PROVIDERS.map((p) => (
                          <TextOption key={p} id={p}>{intl.formatMessage(PROVIDER_LABEL[p])}</TextOption>
                        ))}
                      </ListBox>
                    </Select.Popover>
                  </Select>

                  {CREDENTIAL_FIELDS[f.provider].map((field) => (
                    <DialogField
                      key={`${f.provider}-${field.key}`}
                      id={`dns-cred-${field.key}`}
                      label={intl.formatMessage(field.label)}
                      hint={field.hint ? intl.formatMessage(field.hint) : undefined}
                    >
                      <Input
                        id={`dns-cred-${field.key}`}
                        type={field.plain ? "text" : "password"}
                        autoComplete={field.plain ? "off" : "new-password"}
                        className={field.plain ? MONO_INPUT_CLASS : undefined}
                        spellCheck={false}
                        value={f.credentials[field.key] ?? ""}
                        onChange={(e) => set({ credentials: { ...f.credentials, [field.key]: e.target.value } })}
                        placeholder={field.placeholder ? intl.formatMessage(field.placeholder) : undefined}
                      />
                    </DialogField>
                  ))}
                </>
              )}

              {hosted && <HostedZoneFields value={f.hosted} onChange={(next) => set({ hosted: next })} />}

              <DialogField id="dns-default-ttl" label={intl.formatMessage(M.defaultTtl)} hint={intl.formatMessage(M.defaultTtlHint)}>
                <Input id="dns-default-ttl" inputMode="numeric" value={f.ttl} onChange={(e) => set({ ttl: e.target.value })} />
              </DialogField>

              {hosted ? (
                <div className="flex flex-col gap-1.5">
                  <span id="dns-cluster-label" className={LABEL_CLASS}>{intl.formatMessage(M.cluster)}</span>
                  <RadioGroup
                    aria-labelledby="dns-cluster-label"
                    value={f.clusters[0] ?? ""}
                    onChange={(v) => set({ clusters: [String(v)] })}
                    className="space-y-2"
                  >
                    {clusters.map((c) => (
                      <Radio key={c.name} value={c.name}>
                        <Radio.Content className="flex items-center gap-2">
                          <Radio.Control className="shrink-0" />
                          <span className="text-sm">{c.label}</span>
                        </Radio.Content>
                      </Radio>
                    ))}
                  </RadioGroup>
                  <p className={HINT_CLASS}>{intl.formatMessage(M.clusterHint)}</p>
                </div>
              ) : (
                <div className="flex flex-col gap-1.5" role="group" aria-labelledby="dns-clusters-label">
                  <span id="dns-clusters-label" className={LABEL_CLASS}>{intl.formatMessage(M.clusters)}</span>
                  {clusters.map((c) => (
                    <Checkbox
                      key={c.name}
                      isSelected={f.clusters.includes(c.name)}
                      onChange={(selected) => toggleCluster(c.name, selected)}
                      className="flex-row items-center gap-2"
                    >
                      <Checkbox.Control>
                        <Checkbox.Indicator />
                      </Checkbox.Control>
                      <Checkbox.Content className="text-sm font-normal text-fg">{c.label}</Checkbox.Content>
                    </Checkbox>
                  ))}
                  <p className={HINT_CLASS}>{intl.formatMessage(M.clustersHint)}</p>
                </div>
              )}

              {!hosted && <p className="rounded border border-border bg-surface/40 px-3 py-2 text-xs text-muted">{intl.formatMessage(M.writeTestNote)}</p>}

              {touched && !request && <p role="alert" className="text-xs text-danger">{intl.formatMessage(M.required)}</p>}
              {error && <p role="alert" className="text-xs text-danger">{error}</p>}
            </ModalBody>
            <ModalFooter className="gap-2">
              <Button variant="ghost" size="sm" className="text-xs" onPress={() => onOpenChange(false)} isDisabled={busy}>{intl.formatMessage(C.cancel)}</Button>
              <Button variant="primary" size="sm" className="text-xs" isDisabled={busy} onPress={submit}>
                {busy ? <Loader2 className="h-4 w-4 animate-spin" /> : null}
                {intl.formatMessage(M.submitAdd)}
              </Button>
            </ModalFooter>
          </ModalDialog>
        </ModalContainer>
    </ModalBackdrop>
  );
}
