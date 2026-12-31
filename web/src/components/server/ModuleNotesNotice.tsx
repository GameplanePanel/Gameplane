import { useId, useState, type ReactNode } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Button } from "@heroui/react";
import { TriangleAlert } from "lucide-react";
import { ErrorBanner } from "@/components/ui/ErrorBanner";
import { ReleaseNotes } from "@/components/ui/ReleaseNotes";
import { APIError } from "@/lib/api";
import { useOptionalIntl } from "@/lib/i18n/format";
import { parseNotes } from "@/lib/releaseNotes";
import { hasServerAction, resourceKey, useResourceAccess, useResourceClient, useResourceTarget } from "@/lib/resourceTarget";
import type { ModuleRelease } from "@/types";

interface ModuleNotesNoticeProps {
  name: string;
  ns?: string;
  /** Changes when the server takes over another version of its template. */
  revision?: string;
  /** The server takes a new version only when someone applies it. */
  onRequest?: boolean;
}

/**
 * Shows the important release notes of a server's module: those of a version
 * that the server does not run yet, and those of the last update until someone
 * who may change the server dismisses them.
 */
export function ModuleNotesNotice({ name, ns, revision, onRequest = false }: ModuleNotesNoticeProps) {
  const intl = useOptionalIntl();
  const client = useResourceClient();
  const target = useResourceTarget({ name, namespace: ns });
  const mayDismiss = hasServerAction(useResourceAccess(), "settings.general.edit");
  const qc = useQueryClient();
  const queryKey = resourceKey(target, "module-notes");
  // No error is shown: an older API does not have this route.
  const { data } = useQuery({
    queryKey: [...queryKey, revision],
    queryFn: ({ signal }) => client.withSignal(signal).Servers.moduleNotes(name, ns),
    refetchInterval: 60_000,
    retry: false,
  });
  const dismiss = useMutation({
    mutationFn: (version: string) => client.Servers.dismissModuleNotes(name, version, ns),
    // A refusal with 409 means that the server runs another version by now.
    onSettled: (_, err) => !err || err instanceof APIError && err.status === 409
      ? qc.invalidateQueries({ queryKey }) : undefined,
  });
  if (!data) return null;

  const { runsVersion: runs, installedVersion: installed, offeredVersion: offered } = data;
  const updateAhead = !!offered && offered !== installed;
  const behind = installed !== runs;
  const dismissButton = mayDismiss && (
    <Button variant="outline" size="sm" className="shrink-0" isDisabled={dismiss.isPending} onPress={() => dismiss.mutate(runs)}>
      {intl.formatMessage({ id: "web.components.server.module_notes_notice.dismiss", defaultMessage: "Dismiss", description: "Server page: button that hides the release notes of the last module update for everyone; keep it short" })}
    </Button>
  );
  const title = intl.formatMessage({ id: "web.components.server.module_notes_notice.title", defaultMessage: "Important note for this server’s module", description: "Server page: title of the notice with important release notes of the module that the server uses" });

  return (
    <div className="space-y-3 pb-4 empty:hidden">
      {data.ahead.length > 0 && (
        <Notice title={title} releases={data.ahead} state={!behind
          ? intl.formatMessage({ id: "web.components.server.module_notes_notice.not_installed", defaultMessage: "This server runs {runs}. Version {version} is not installed yet.", description: "Server page: notice about a module version that is offered but not installed; {runs} and {version} are version numbers" }, { runs, version: offered })
          : onRequest
            ? intl.formatMessage({ id: "web.components.server.module_notes_notice.waits", defaultMessage: "Version {version} is installed, but this server still runs {runs}. It takes the new version when someone applies it.", description: "Server page: notice about an installed module version that this server does not run until someone applies it; {runs} and {version} are version numbers" }, { runs, version: installed })
            : intl.formatMessage({ id: "web.components.server.module_notes_notice.next_start", defaultMessage: "Version {version} is installed, but this server still runs {runs}. It takes the new version at its next start.", description: "Server page: notice about an installed module version that this server runs from its next start; {runs} and {version} are version numbers" }, { runs, version: installed })} />
      )}
      {data.done.length > 0 && (
        <Notice title={title} releases={data.done} action={dismissButton}
          state={intl.formatMessage({ id: "web.components.server.module_notes_notice.done", defaultMessage: "This server runs {runs} since the last update.", description: "Server page: notice with the notes of the version that the server now runs; {runs} is a version number" }, { runs })} />
      )}
      {data.notesUnreadable && (updateAhead || behind ? (
        <Notice title={intl.formatMessage({ id: "web.components.server.module_notes_notice.unreadable_title", defaultMessage: "An update of this server’s module has unreadable notes", description: "Server page: title of the notice when the release notes of a module update cannot be read" })}
          state={updateAhead
            ? intl.formatMessage({ id: "web.components.server.module_notes_notice.unreadable_offered", defaultMessage: "This server runs {runs}. Version {version} is not installed yet, and its release notes cannot be read. They may hold something important.", description: "Server page: notice about unreadable notes of a version that is offered; {runs} and {version} are version numbers" }, { runs, version: offered })
            : intl.formatMessage({ id: "web.components.server.module_notes_notice.unreadable_installed", defaultMessage: "This server still runs {runs}. The release notes of the installed version {version} cannot be read. They may hold something important.", description: "Server page: notice about unreadable notes of an installed version that the server does not run yet; {runs} and {version} are version numbers" }, { runs, version: installed })} />
      ) : (
        <Notice title={intl.formatMessage({ id: "web.components.server.module_notes_notice.unreadable_title", defaultMessage: "An update of this server’s module has unreadable notes", description: "Server page: title of the notice when the release notes of a module update cannot be read" })}
          action={data.done.length === 0 && dismissButton}
          state={intl.formatMessage({ id: "web.components.server.module_notes_notice.unreadable_done", defaultMessage: "This server runs {runs} since the last update, and its release notes cannot be read. They may hold something important.", description: "Server page: notice about unreadable notes of the version that the server now runs; {runs} is a version number" }, { runs })} />
      ))}
      {dismiss.error && !(dismiss.error instanceof APIError && dismiss.error.status === 409) &&
        <ErrorBanner err={dismiss.error} onDismiss={() => dismiss.reset()} />}
    </div>
  );
}

function Notice({ title, state, releases = [], action }: { title: string; state: string; releases?: ModuleRelease[]; action?: ReactNode }) {
  const id = useId();
  return (
    <section aria-labelledby={id} className="space-y-2 rounded-xl border border-warning bg-warning/10 p-4">
      <div className="flex items-center justify-between gap-3">
        <h2 id={id} className="flex min-w-0 items-center gap-2.5 text-sm font-medium">
          <TriangleAlert className="h-4 w-4 shrink-0 text-warning" aria-hidden="true" />{title}
        </h2>
        {action}
      </div>
      <p className="text-xs text-muted">{state}</p>
      {releases.map((release) => <ShortRelease key={release.version} release={release} />)}
    </section>
  );
}

/** The first paragraph of a note, and the rest on request. */
function ShortRelease({ release }: { release: ModuleRelease }) {
  const intl = useOptionalIntl();
  const [open, setOpen] = useState(false);
  const long = parseNotes(release.notes).length > 1;
  return (
    <article aria-label={release.version} className="space-y-1">
      <div className="font-mono text-xs">{release.version}</div>
      <ReleaseNotes notes={release.notes} firstBlockOnly={!open} />
      {long && (
        <button type="button" aria-expanded={open} onClick={() => setOpen(!open)} className="text-xs font-medium text-link hover:underline">
          {open
            ? intl.formatMessage({ id: "web.components.server.module_notes_notice.show_less", defaultMessage: "Show less", description: "Server page: button that folds a long release note again; keep it short" })
            : intl.formatMessage({ id: "web.components.server.module_notes_notice.show_all", defaultMessage: "Show the whole note", description: "Server page: button that shows all of a long release note; keep it short" })}
        </button>
      )}
    </article>
  );
}
