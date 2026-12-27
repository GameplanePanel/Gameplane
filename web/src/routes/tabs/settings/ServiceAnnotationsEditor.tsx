import { Button, Input } from "@heroui/react";
import { useState } from "react";
import { X } from "lucide-react";
import { useOptionalIntl } from "@/lib/i18n/format";

export function ServiceAnnotationsEditor({
  values,
  onChange,
  keyPlaceholder,
  valuePlaceholder,
}: {
  values: Record<string, string>;
  onChange: (v: Record<string, string>) => void;
  keyPlaceholder: string;
  valuePlaceholder: string;
}) {
  const intl = useOptionalIntl();
  const [draftKV, setDraftKV] = useState({ key: "", value: "" });
  const add = () => {
    const key = draftKV.key.trim();
    if (!key) return;
    onChange({ ...values, [key]: draftKV.value });
    setDraftKV({ key: "", value: "" });
  };
  return (
    <div className="space-y-2">
      {Object.entries(values).map(([k, v]) => (
        <div
          key={k}
          className="flex items-center gap-2 rounded border border-border bg-surface/40 px-2 py-1"
        >
          <span className="flex-1 truncate font-mono text-xs">{k}</span>
          <span className="text-muted">{intl.formatMessage({ id: "web.routes.tabs.settings.networking.key_value_separator", defaultMessage: "=", description: "Networking: separator shown between an annotation key and its value" })}</span>
          <span className="flex-1 truncate font-mono text-xs">{v}</span>
          <Button
            variant="ghost"
            size="sm"
            isIconOnly
            aria-label={intl.formatMessage({ id: "web.routes.tabs.settings.networking.remove", defaultMessage: "Remove", description: "Networking: icon-only button that removes one port mapping or key-value entry; read by screen readers; keep it short" })}
            onPress={() => {
              const next = { ...values };
              delete next[k];
              onChange(next);
            }}
          >
            <X className="h-3 w-3" />
          </Button>
        </div>
      ))}
      <div className="flex items-center gap-2">
        <Input
          value={draftKV.key}
          onChange={(e) => setDraftKV({ ...draftKV, key: e.target.value })}
          placeholder={keyPlaceholder}
        />
        <Input
          value={draftKV.value}
          onChange={(e) => setDraftKV({ ...draftKV, value: e.target.value })}
          placeholder={valuePlaceholder}
        />
        <Button size="sm" variant="secondary" onPress={add} isDisabled={!draftKV.key.trim()}>{intl.formatMessage({ id: "web.routes.tabs.settings.networking.add", defaultMessage: "Add", description: "Button that adds the typed annotation key and value" })}</Button>
      </div>
    </div>
  );
}
