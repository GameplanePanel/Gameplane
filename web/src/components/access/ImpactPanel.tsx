import { useEffect, useId, useRef, type ReactNode } from "react";
import { ScanEye } from "lucide-react";
import { useOptionalIntl } from "@/lib/i18n/format";
import { accessMessages as m } from "./accessMessages";

export function ImpactPanel({title, subtitle, children}: {title: ReactNode; subtitle?: ReactNode; children: ReactNode}) {
  const headingId = useId();
  const heading = useRef<HTMLHeadingElement>(null);
  useEffect(() => { heading.current?.focus(); }, []);
  return <section aria-labelledby={headingId} className="min-w-0 overflow-hidden rounded-xl border border-border bg-background">
    <header className="flex items-start gap-3 border-b border-border bg-accent/5 px-4 py-3 sm:px-5">
      <span className="grid size-9 shrink-0 place-items-center rounded-lg bg-accent/10 text-accent">
        <ScanEye aria-hidden size={19} />
      </span>
      <div className="min-w-0 self-center">
        <h3 ref={heading} tabIndex={-1} id={headingId} className="wrap-anywhere text-base font-semibold">{title}</h3>
        {subtitle && <div className="mt-0.5 wrap-anywhere text-sm text-muted">{subtitle}</div>}
      </div>
    </header>
    <div className="min-w-0 space-y-4 wrap-anywhere p-3 sm:p-5">{children}</div>
  </section>;
}

export function ImpactComparison({before, after, nested = false}: {before: ReactNode; after: ReactNode; nested?: boolean}) {
  const intl = useOptionalIntl();
  const Label = nested ? "p" : "h4";
  return <div className="grid min-w-0 gap-2 sm:grid-cols-2">
    <div className="min-w-0 rounded-lg border border-border bg-surface-secondary/50 p-3">
      <Label className="mb-2 text-xs font-semibold text-muted">{intl.formatMessage(m.before)}</Label>
      <div className="min-w-0 space-y-1.5 wrap-anywhere text-sm">{before}</div>
    </div>
    <div className="min-w-0 rounded-lg border border-accent/25 bg-accent/5 p-3">
      <Label className="mb-2 text-xs font-semibold text-accent">{intl.formatMessage(m.after)}</Label>
      <div className="min-w-0 space-y-1.5 wrap-anywhere text-sm">{after}</div>
    </div>
  </div>;
}
