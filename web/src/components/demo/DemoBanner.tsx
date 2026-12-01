import { Button } from "@heroui/react";
import { buttonVariants } from "@heroui/styles";
import { Info } from "lucide-react";
import { useOptionalIntl } from "@/lib/i18n/format";
import { INSTALL_GUIDE_URL } from "@/lib/links";
import { demoBannerMessages } from "./messages";

/**
 * Banner of the website demo (design: "Login — Demo", "Dashboard Home — Demo").
 * main.tsx renders it above every page, sign-in included, only in the demo
 * build. The demo keeps its data in memory, so Reset is a reload.
 */
export function DemoBanner({ onReset = () => location.reload() }: { onReset?: () => void }) {
  const intl = useOptionalIntl();
  return (
    <div role="note" className="flex w-full shrink-0 items-center justify-between gap-3 border-b border-accent bg-surface px-4 py-2.5">
      <div className="flex min-w-0 items-center gap-2 text-sm text-accent">
        <Info aria-hidden="true" className="h-4 w-4 shrink-0" />
        <span className="truncate font-medium">{intl.formatMessage(demoBannerMessages.notice)}</span>
      </div>
      <div className="flex shrink-0 items-center gap-2">
        <a
          href={INSTALL_GUIDE_URL}
          className={`${buttonVariants({ variant: "primary", size: "sm" })} rounded-full px-3.5`}
        >
          {intl.formatMessage(demoBannerMessages.install)}
        </a>
        <Button variant="outline" size="sm" onPress={onReset} className="rounded-full px-3.5">
          {intl.formatMessage(demoBannerMessages.reset)}
        </Button>
      </div>
    </div>
  );
}
