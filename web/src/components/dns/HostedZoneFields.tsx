// SOA, name server and secondary fields of a zone hosted by Gameplane (spec
// 046, design 440032010-5978). Used by the add and the edit zone dialogs.
import { Button, Input } from "@heroui/react";
import { Plus, Trash2 } from "lucide-react";
import { useOptionalIntl } from "@/lib/i18n/format";
import type { DNSZoneHosted } from "@/types";
import { DialogField, HINT_CLASS, LABEL_CLASS, MONO_INPUT_CLASS } from "./fields";
import { zoneDialogMessages as M } from "./messages";

export interface HostedForm {
  mname: string;
  rname: string;
  refresh: string;
  retry: string;
  expire: string;
  minimum: string;
  nameservers: string[];
  secondaries: Array<{ address: string; tsigSecretRef: string }>;
}

// The API limits (api/internal/handlers/dns_zones.go).
export const MAX_NAMESERVERS = 16;
export const MAX_SECONDARIES = 16;

export function initialHostedForm(hosted?: DNSZoneHosted): HostedForm {
  return {
    mname: hosted?.soa.mname ?? "",
    rname: hosted?.soa.rname ?? "",
    refresh: String(hosted?.soa.refresh ?? 3600),
    retry: String(hosted?.soa.retry ?? 600),
    expire: String(hosted?.soa.expire ?? 1209600),
    minimum: String(hosted?.soa.minimum ?? 300),
    nameservers: hosted?.nameservers.length ? [...hosted.nameservers] : [""],
    secondaries: (hosted?.secondaries ?? []).map((s) => ({ address: s.address, tsigSecretRef: s.tsigSecretRef })),
  };
}

function wholeNumber(text: string, min: number): number | null {
  const trimmed = text.trim();
  if (!/^\d+$/.test(trimmed)) return null;
  const n = Number(trimmed);
  return n >= min ? n : null;
}

// hostedFromForm maps the form onto the API's hosted block, or null when a
// required value is missing. Blank name server and secondary rows are dropped;
// a secondary row with only one of its two values is an error.
export function hostedFromForm(f: HostedForm): DNSZoneHosted | null {
  const refresh = wholeNumber(f.refresh, 1);
  const retry = wholeNumber(f.retry, 1);
  const expire = wholeNumber(f.expire, 1);
  const minimum = wholeNumber(f.minimum, 0);
  const mname = f.mname.trim();
  const rname = f.rname.trim();
  if (mname === "" || rname === "" || refresh === null || retry === null || expire === null || minimum === null) return null;
  const nameservers = f.nameservers.map((ns) => ns.trim()).filter((ns) => ns !== "");
  if (nameservers.length === 0) return null;
  const secondaries: NonNullable<DNSZoneHosted["secondaries"]> = [];
  for (const row of f.secondaries) {
    const address = row.address.trim();
    const tsigSecretRef = row.tsigSecretRef.trim();
    if (address === "" && tsigSecretRef === "") continue;
    if (address === "" || tsigSecretRef === "") return null;
    secondaries.push({ address, tsigSecretRef });
  }
  return {
    soa: { mname, rname, refresh, retry, expire, minimum },
    nameservers,
    ...(secondaries.length > 0 ? { secondaries } : {}),
  };
}

export function HostedZoneFields({ value, onChange }: { value: HostedForm; onChange: (next: HostedForm) => void }) {
  const intl = useOptionalIntl();
  const set = (patch: Partial<HostedForm>) => onChange({ ...value, ...patch });
  const setNameserver = (i: number, text: string) =>
    set({ nameservers: value.nameservers.map((ns, idx) => (idx === i ? text : ns)) });
  const setSecondary = (i: number, patch: Partial<HostedForm["secondaries"][number]>) =>
    set({ secondaries: value.secondaries.map((s, idx) => (idx === i ? { ...s, ...patch } : s)) });

  const soaNumber = (id: string, label: string, key: "refresh" | "retry" | "expire" | "minimum") => (
    <DialogField id={id} label={label}>
      <Input id={id} inputMode="numeric" value={value[key]} onChange={(e) => set({ [key]: e.target.value })} />
    </DialogField>
  );

  return (
    <>
      <section className="flex flex-col gap-3" aria-labelledby="dns-soa-heading">
        <h3 id="dns-soa-heading" className="text-sm font-medium">{intl.formatMessage(M.soaRecord)}</h3>
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <DialogField id="dns-soa-mname" label={intl.formatMessage(M.soaMname)}>
            <Input id="dns-soa-mname" className={MONO_INPUT_CLASS} spellCheck={false} value={value.mname} onChange={(e) => set({ mname: e.target.value })} placeholder={intl.formatMessage(M.soaMnamePlaceholder)} />
          </DialogField>
          <DialogField id="dns-soa-rname" label={intl.formatMessage(M.soaRname)}>
            <Input id="dns-soa-rname" className={MONO_INPUT_CLASS} spellCheck={false} value={value.rname} onChange={(e) => set({ rname: e.target.value })} placeholder={intl.formatMessage(M.soaRnamePlaceholder)} />
          </DialogField>
        </div>
        <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
          {soaNumber("dns-soa-refresh", intl.formatMessage(M.soaRefresh), "refresh")}
          {soaNumber("dns-soa-retry", intl.formatMessage(M.soaRetry), "retry")}
          {soaNumber("dns-soa-expire", intl.formatMessage(M.soaExpire), "expire")}
          {soaNumber("dns-soa-minimum", intl.formatMessage(M.soaMinimum), "minimum")}
        </div>
        <p className={HINT_CLASS}>{intl.formatMessage(M.soaHint)}</p>
      </section>

      <section className="flex flex-col gap-3" aria-labelledby="dns-ns-heading">
        <h3 id="dns-ns-heading" className="text-sm font-medium">{intl.formatMessage(M.nameServers)}</h3>
        {value.nameservers.map((ns, i) => (
          // Rows have no identity besides their position.
          <div key={i} className="flex items-center gap-2">
            <Input
              className={`min-w-0 flex-1 ${MONO_INPUT_CLASS}`}
              spellCheck={false}
              aria-label={intl.formatMessage(M.nameServerN, { n: i + 1 })}
              value={ns}
              onChange={(e) => setNameserver(i, e.target.value)}
              placeholder={intl.formatMessage(M.soaMnamePlaceholder)}
            />
            <Button
              isIconOnly
              variant="ghost"
              size="sm"
              className="text-danger hover:bg-danger/10"
              aria-label={intl.formatMessage(M.removeNameServer, { n: i + 1 })}
              isDisabled={value.nameservers.length <= 1}
              onPress={() => set({ nameservers: value.nameservers.filter((_, idx) => idx !== i) })}
            >
              <Trash2 className="h-4 w-4" />
            </Button>
          </div>
        ))}
        <div>
          <Button
            variant="outline"
            size="sm"
            className="text-xs"
            isDisabled={value.nameservers.length >= MAX_NAMESERVERS}
            onPress={() => set({ nameservers: [...value.nameservers, ""] })}
          >
            <Plus className="h-3.5 w-3.5" />
            {intl.formatMessage(M.addNameServer)}
          </Button>
        </div>
        <p className={HINT_CLASS}>{intl.formatMessage(M.nameServersHint)}</p>
      </section>

      <section className="flex flex-col gap-3" aria-labelledby="dns-secondaries-heading">
        <h3 id="dns-secondaries-heading" className="text-sm font-medium">{intl.formatMessage(M.secondaries)}</h3>
        {value.secondaries.length > 0 && (
          <div className="hidden grid-cols-[1fr_1fr_2rem] gap-2 sm:grid" aria-hidden="true">
            <span className={LABEL_CLASS}>{intl.formatMessage(M.secondaryAddress)}</span>
            <span className={LABEL_CLASS}>{intl.formatMessage(M.secondarySecret)}</span>
            <span />
          </div>
        )}
        {value.secondaries.map((s, i) => (
          <div key={i} className="grid grid-cols-[1fr_2rem] items-center gap-2 sm:grid-cols-[1fr_1fr_2rem]">
            <Input
              className={`min-w-0 ${MONO_INPUT_CLASS}`}
              spellCheck={false}
              aria-label={intl.formatMessage(M.secondaryAddressN, { n: i + 1 })}
              value={s.address}
              onChange={(e) => setSecondary(i, { address: e.target.value })}
              placeholder={intl.formatMessage(M.secondaryAddressPlaceholder)}
            />
            <Input
              className={`order-3 min-w-0 sm:order-none ${MONO_INPUT_CLASS}`}
              spellCheck={false}
              aria-label={intl.formatMessage(M.secondarySecretN, { n: i + 1 })}
              value={s.tsigSecretRef}
              onChange={(e) => setSecondary(i, { tsigSecretRef: e.target.value })}
              placeholder={intl.formatMessage(M.secondarySecretPlaceholder)}
            />
            <Button
              isIconOnly
              variant="ghost"
              size="sm"
              className="text-danger hover:bg-danger/10"
              aria-label={intl.formatMessage(M.removeSecondary, { n: i + 1 })}
              onPress={() => set({ secondaries: value.secondaries.filter((_, idx) => idx !== i) })}
            >
              <Trash2 className="h-4 w-4" />
            </Button>
          </div>
        ))}
        <div>
          <Button
            variant="outline"
            size="sm"
            className="text-xs"
            isDisabled={value.secondaries.length >= MAX_SECONDARIES}
            onPress={() => set({ secondaries: [...value.secondaries, { address: "", tsigSecretRef: "" }] })}
          >
            <Plus className="h-3.5 w-3.5" />
            {intl.formatMessage(M.addSecondary)}
          </Button>
        </div>
        <p className={HINT_CLASS}>{intl.formatMessage(M.secondariesHint)}</p>
      </section>
    </>
  );
}
