import { useEffect, useRef } from "react";
import { Button } from "@heroui/react";
import { Download, X } from "lucide-react";

import { useOptionalIntl } from "@/lib/i18n/format";

// The export worker can take about this long before bytes flow. The browser's
// own download manager owns the transfer after the click, so the page cannot
// see it start or fail: the note says where to look and hides by itself once
// this window has passed.
export const DOWNLOAD_NOTE_MS = 30_000;

interface Props {
  onDismiss: () => void;
}

// DownloadStartedNote is the inline note a backups page shows after the
// download dialog handed a download to the browser.
export function DownloadStartedNote({ onDismiss }: Props) {
  const intl = useOptionalIntl();

  // Parents pass onDismiss inline and re-render while they poll, so keep the
  // latest one in a ref: the timer must not restart on a parent re-render.
  const onDismissRef = useRef(onDismiss);
  useEffect(() => {
    onDismissRef.current = onDismiss;
  });
  useEffect(() => {
    const timer = setTimeout(() => onDismissRef.current(), DOWNLOAD_NOTE_MS);
    return () => clearTimeout(timer);
  }, []);

  return (
    <div role="status" className="flex items-center gap-3 rounded-xl border border-border bg-surface px-4 py-3 text-sm">
      <Download className="h-4 w-4 shrink-0" aria-hidden="true" />
      <p className="min-w-0 flex-1">
        <span className="me-1 font-medium">{intl.formatMessage({ id: "web.components.backups.download_started_note.title", defaultMessage: "Download started.", description: "Backups: start of the note shown above the backups table after a backup download was handed to the browser" })}</span>
        <span>{intl.formatMessage({ id: "web.components.backups.download_started_note.hint", defaultMessage: "Your browser shows it within about 30 seconds. If it fails, the browser's download list shows the reason.", description: "Backups: rest of the download note; the backup worker needs up to about 30 seconds before the file appears, and the page cannot see a failed download" })}</span>
      </p>
      <Button
        isIconOnly
        size="sm"
        variant="ghost"
        aria-label={intl.formatMessage({ id: "web.components.backups.download_started_note.dismiss", defaultMessage: "Dismiss", description: "Backups: accessible name of the button that closes the download note; keep it short" })}
        onPress={onDismiss}
      >
        <X className="h-3.5 w-3.5" aria-hidden="true" />
      </Button>
    </div>
  );
}
