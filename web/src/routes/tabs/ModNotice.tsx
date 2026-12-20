import { Button } from "@heroui/react";
import { X } from "lucide-react";
import { useOptionalIntl } from "@/lib/i18n/format";
import { cn } from "@/lib/utils";
import type { Banner } from "./modContent";

export function ModNotice({ banner, onDismiss }: { banner: Banner | null; onDismiss: () => void }) {
  const intl = useOptionalIntl();
  if (!banner) return null;
  const failed = banner.kind === "err";
  return (
    <div className={cn(
      "rounded border px-3 py-2 text-sm",
      failed ? "border-danger/40 bg-danger/10 text-danger" : "border-border bg-surface/40 text-fg",
    )}>
      <div className="flex items-start justify-between gap-3">
        <span role={failed ? "alert" : "status"} className="font-mono break-all">{banner.text}</span>
        <Button variant="ghost" size="sm" onPress={onDismiss} isIconOnly aria-label={intl.formatMessage({ id: "web.routes.tabs.mods.dismiss", defaultMessage: "dismiss", description: "Mods tab: icon-only button that closes the message banner; read by screen readers; keep it short" })}>
          <X className="h-3 w-3" />
        </Button>
      </div>
    </div>
  );
}
