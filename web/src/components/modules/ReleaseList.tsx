import { Alert, Chip } from "@heroui/react";
import { AlertCircle, Info, TriangleAlert } from "lucide-react";
import type { ReactNode } from "react";
import { ReleaseNotes } from "@/components/ui/ReleaseNotes";
import { useOptionalIntl } from "@/lib/i18n/format";
import type { ModuleRelease } from "@/types";
import { cn } from "@/lib/utils";

/** The note of one module version. An important one has an icon and a word, not only a colour. */
export function ReleaseCard({ release }: { release: ModuleRelease }) {
  const intl = useOptionalIntl();
  const date = release.date ? new Date(release.date + "T00:00:00Z") : undefined;
  return (
    <article aria-label={release.version} className={cn(
      "space-y-2 rounded-xl border p-4",
      release.important ? "border-warning bg-warning/15" : "border-border",
    )}>
      <div className="flex flex-wrap items-center gap-2 text-sm">
        {release.important && <>
          <TriangleAlert className="h-4 w-4 shrink-0 text-warning" aria-hidden="true" />
          <Chip size="sm" variant="soft" color="warning">
            {intl.formatMessage({ id: "web.components.modules.release_list.important", defaultMessage: "Important", description: "Release notes: label on the note of a version that the reader must act on; keep it short" })}
          </Chip>
        </>}
        <span className="font-mono">{release.version}</span>
        {date && !Number.isNaN(date.getTime()) && (
          <time dateTime={release.date} className="text-muted">{intl.formatDate(date, { dateStyle: "long", timeZone: "UTC" })}</time>
        )}
      </div>
      <ReleaseNotes notes={release.notes} />
    </article>
  );
}

/** A short statement about the notes, such as that they cannot be read. */
export function NotesAlert({ status, title, children }: { status: "danger" | "accent"; title: string; children?: ReactNode }) {
  const Icon = status === "danger" ? AlertCircle : Info;
  return (
    <Alert status={status} className={status === "danger" ? "bg-danger-soft" : "bg-accent/10"}>
      <Alert.Indicator><Icon className="h-4 w-4" aria-hidden="true" /></Alert.Indicator>
      <Alert.Content>
        <Alert.Title>{title}</Alert.Title>
        {children && <Alert.Description className="text-xs text-foreground">{children}</Alert.Description>}
      </Alert.Content>
    </Alert>
  );
}
