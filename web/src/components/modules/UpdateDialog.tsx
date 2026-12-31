import { useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { Button, Checkbox, ModalBackdrop, ModalBody, ModalContainer, ModalDialog, ModalFooter, ModalHeader, ModalHeading } from "@heroui/react";
import { ChevronRight } from "lucide-react";
import { defineMessages } from "react-intl";
import { ErrorBanner } from "@/components/ui/ErrorBanner";
import { ErrorCard } from "@/components/ui/ErrorCard";
import { LoadingCard } from "@/components/ui/LoadingCard";
import { ExternalNoteLink } from "@/components/ui/ReleaseNotes";
import { Modules, moduleUpdateRefusal } from "@/lib/endpoints";
import { useOptionalIntl } from "@/lib/i18n/format";
import { safeAddress } from "@/lib/releaseNotes";
import type { CatalogEntry, ModuleRelease, ModuleUpdate, ModuleUpdateRequest } from "@/types";
import { cn } from "@/lib/utils";
import { NotesAlert, ReleaseCard } from "./ReleaseList";

const EFFECTS = defineMessages({
  restarts: { id: "web.components.modules.update_dialog.effect_restarts", defaultMessage: "Restarts now", description: "Module update window: what the update does to a running server; keep it short" },
  "next-start": { id: "web.components.modules.update_dialog.effect_next_start", defaultMessage: "Takes it at the next start", description: "Module update window: a stopped server takes the new module version when it starts; keep it short" },
  waits: { id: "web.components.modules.update_dialog.effect_waits", defaultMessage: "Waits until someone applies it", description: "Module update window: this server only takes a new module version when someone applies it; keep it short" },
});

interface UpdateDialogProps {
  entry: CatalogEntry;
  cluster?: string;
  disabled?: boolean;
  onClose: () => void;
  onUpdated: () => Promise<void> | void;
}

/**
 * Shows what an update of an installed module brings and starts it. Important
 * notes come first and must be confirmed; the API refuses the update otherwise.
 */
export function UpdateDialog({ entry, cluster = "local", disabled, onClose, onUpdated }: UpdateDialogProps) {
  const intl = useOptionalIntl();
  const module = entry.moduleName ?? entry.name;
  // Read once: notes must not change under the reader without a word. A newer
  // state arrives with the refusal of the update.
  const { data, error, refetch, isFetching } = useQuery({
    queryKey: ["module-update", cluster, module],
    queryFn: ({ signal }) => Modules.updateWindow(module, cluster, signal),
    retry: false, gcTime: 0, staleTime: Infinity, refetchOnWindowFocus: false, refetchOnReconnect: false,
  });
  const [changed, setChanged] = useState<ModuleUpdate>();
  const [confirmed, setConfirmed] = useState(false);
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>();
  const win = changed ?? data;
  // A version that left the catalog can only be replaced by what is offered,
  // which is not always newer. Then there are no notes to show.
  const replacement = moduleUpdateRefusal(error)?.code === "module_up_to_date" && entry.latestVersion !== entry.installedVersion
    ? entry.latestVersion : undefined;
  const target = win?.targetVersion ?? replacement;

  async function start() {
    if (!target || busy || disabled || win?.requiresConfirmation && !confirmed) return;
    setBusy(true);
    setFailure(undefined);
    try {
      await Modules.update(module, updateRequest(win, target), cluster);
      await onUpdated();
    } catch (err) {
      const refusal = moduleUpdateRefusal(err);
      if (refusal?.code === "module_up_to_date") {
        await onUpdated();
      } else if (refusal?.update) {
        setChanged(refusal.update);
        setConfirmed(false);
      } else {
        setFailure(err);
      }
    } finally {
      setBusy(false);
    }
  }

  return (
    <ModalBackdrop isOpen onOpenChange={(open) => !open && onClose()} isDismissable={!busy} isKeyboardDismissDisabled={busy}>
      <ModalContainer>
        <ModalDialog className="flex max-h-[90vh] w-[640px] max-w-[calc(100vw-2rem)] flex-col">
          <ModalHeader>
            <ModalHeading className="text-base font-semibold">{intl.formatMessage({ id: "web.components.modules.update_dialog.title", defaultMessage: "Update {name}", description: "Module update window: title; {name} is the module's display name" }, { name: entry.displayName ?? entry.name })}</ModalHeading>
          </ModalHeader>
          <ModalBody className="gap-4 overflow-y-auto text-foreground">
            {target && (
              <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 rounded-xl border border-border px-3 py-2 text-sm">
                <dt className="text-muted">{intl.formatMessage({ id: "web.components.modules.update_dialog.from", defaultMessage: "From", description: "Module update window: label before the installed version; keep it short" })}</dt>
                <dd>{(win?.installedVersion ?? entry.installedVersion) || intl.formatMessage({ id: "web.common.empty_value", defaultMessage: "—", description: "Shown in place of a value that is not set" })}</dd>
                <dt className="text-muted">{intl.formatMessage({ id: "web.components.modules.update_dialog.to", defaultMessage: "To", description: "Module update window: label before the new version; keep it short" })}</dt>
                <dd>{target}</dd>
              </dl>
            )}
            {changed && <div role="alert"><NotesAlert status="accent" title={intl.formatMessage({ id: "web.components.modules.update_dialog.changed", defaultMessage: "The notes changed", description: "Module update window: title shown when the update was not started because its notes are different now" })}>
              {data && changed.targetVersion !== data.targetVersion
                ? intl.formatMessage({ id: "web.components.modules.update_dialog.changed_newer", defaultMessage: "A newer version came out while this window was open. Read the notes again and confirm them.", description: "Module update window: why the update was not started: another version is offered now" })
                : intl.formatMessage({ id: "web.components.modules.update_dialog.changed_text", defaultMessage: "The notes changed while this window was open. Read them again and confirm them.", description: "Module update window: why the update was not started: the notes of the same version are different now" })}
            </NotesAlert></div>}
            {win ? <><Notes win={win} /><ServerList servers={win.servers} /></>
              : replacement ? <NotesAlert status="accent" title={intl.formatMessage({ id: "web.components.modules.update_dialog.not_newer", defaultMessage: "There are no new release notes", description: "Module update window: title shown when the offered version is not newer than the installed one" })}>
                  {intl.formatMessage({ id: "web.components.modules.update_dialog.not_newer_text", defaultMessage: "The offered version is not newer than the installed one.", description: "Module update window: why there are no new notes" })}
                </NotesAlert>
              : isFetching ? <LoadingCard message={intl.formatMessage({ id: "web.components.modules.release_list.loading", defaultMessage: "Loading release notes…", description: "Release notes and module update windows: loading text" })} />
              : moduleUpdateRefusal(error) ? <NotesAlert status="accent" title={intl.formatMessage({ id: "web.components.modules.update_dialog.up_to_date", defaultMessage: "This module is up to date", description: "Module update window: shown when the module was updated in the meantime" })} />
              : <ErrorCard message={intl.formatMessage({ id: "web.components.modules.update_dialog.failed", defaultMessage: "Failed to load what this update brings.", description: "Module update window: error text with a retry button beside it" })} onRetry={() => void refetch()} />}
            {win?.requiresConfirmation && (
              <Checkbox isSelected={confirmed} onChange={setConfirmed} isDisabled={busy} className="flex-row items-center gap-2">
                <Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>
                <Checkbox.Content className="text-sm">
                  {win.releases.some((r) => r.important)
                    ? intl.formatMessage({ id: "web.components.modules.update_dialog.confirm_read", defaultMessage: "I have read the important notes", description: "Module update window: checkbox that must be ticked before an update with important notes" })
                    : intl.formatMessage({ id: "web.components.modules.update_dialog.confirm_without", defaultMessage: "Update without the notes", description: "Module update window: checkbox that must be ticked before an update whose notes cannot be read" })}
                </Checkbox.Content>
              </Checkbox>
            )}
            {failure !== undefined && <div role="alert"><ErrorBanner err={failure} /></div>}
          </ModalBody>
          <ModalFooter className="flex items-center justify-end gap-2">
            <Button variant="outline" onPress={onClose} isDisabled={busy}>{intl.formatMessage({ id: "web.components.modules.update_dialog.cancel", defaultMessage: "Cancel", description: "Module update window: button that closes it without an update; keep it short" })}</Button>
            <Button onPress={() => void start()} isDisabled={!target || busy || disabled || win?.requiresConfirmation && !confirmed}>{intl.formatMessage({ id: "web.components.modules.update_dialog.update", defaultMessage: "Update", description: "Module update window: button that starts the update; keep it short" })}</Button>
          </ModalFooter>
        </ModalDialog>
      </ModalContainer>
    </ModalBackdrop>
  );
}

function updateRequest(win: ModuleUpdate | undefined, target: string): ModuleUpdateRequest {
  if (!win) return { version: target };
  const confirm = { version: target, notesFingerprint: win.notesFingerprint };
  // Without a version, a module that follows its source keeps following it.
  if (win.follows) return { confirm };
  return win.requiresConfirmation ? { version: target, confirm } : { version: target };
}

function Notes({ win }: { win: ModuleUpdate }) {
  const intl = useOptionalIntl();
  if (win.changelogState !== "Available") {
    const none = win.changelogState === "None";
    const homepage = win.homepage ? safeAddress(win.homepage) : undefined;
    return <>
      {none ? <NotesAlert status="accent" title={intl.formatMessage({ id: "web.components.modules.release_list.none", defaultMessage: "This module has no release notes", description: "Release notes and module update windows: title shown when the author wrote no notes" })}>
        {homepage
          ? intl.formatMessage({ id: "web.components.modules.update_dialog.none_homepage", defaultMessage: "Something may still have changed. Look at the module’s home page before you update.", description: "Module update window: advice when the module has no notes; a link to its home page follows" })
          : intl.formatMessage({ id: "web.components.modules.update_dialog.none_text", defaultMessage: "Something may still have changed.", description: "Module update window: advice when the module has neither notes nor a home page" })}
      </NotesAlert> : <NotesAlert status="danger" title={intl.formatMessage({ id: "web.components.modules.release_list.unreadable", defaultMessage: "The release notes cannot be read", description: "Release notes and module update windows: title of the warning about damaged, unsigned or not yet checked notes" })}>
        {win.changelogState === ""
          ? intl.formatMessage({ id: "web.components.modules.update_dialog.unknown_text", defaultMessage: "Gameplane has not looked for them yet. The notes may hold something important.", description: "Module update window: why the notes are not shown: this version was not checked for notes yet" })
          : intl.formatMessage({ id: "web.components.modules.update_dialog.unreadable_text", defaultMessage: "The file is damaged or its signature is not valid. The notes may hold something important.", description: "Module update window: why the notes are not shown" })}
      </NotesAlert>}
      {homepage && <p className="text-sm"><ExternalNoteLink href={homepage} /></p>}
    </>;
  }
  const important = win.releases.filter((r) => r.important);
  const other = win.releases.filter((r) => !r.important);
  return <>
    {important.length > 0 && <Section title={intl.formatMessage({ id: "web.components.modules.update_dialog.read_first", defaultMessage: "Read this first", description: "Module update window: heading above the important notes" })}>
      {important.map((release) => <ReleaseCard key={release.version} release={release} />)}
    </Section>}
    {other.length > 0 && <Section title={important.length > 0
      ? intl.formatMessage({ id: "web.components.modules.update_dialog.other_changes", defaultMessage: "Other changes", description: "Module update window: heading above the ordinary notes when important ones come before them" })
      : intl.formatMessage({ id: "web.components.modules.update_dialog.changes", defaultMessage: "Changes", description: "Module update window: heading above the notes when none is important" })}>
      <ReleaseCard release={other[0]} />
      {other.length > 1 && <OlderReleases releases={other.slice(1)} />}
    </Section>}
    {win.missingVersions.length > 0 && <p className="text-xs text-muted">
      {intl.formatMessage({ id: "web.components.modules.update_dialog.missing", defaultMessage: "The author wrote no note for {versions}.", description: "Module update window: versions on the way that have no note; {versions} is a list of version numbers" }, { versions: intl.formatList(win.missingVersions) })}
    </p>}
  </>;
}

function Section({ title, children }: { title: string; children: ReactNode }) {
  return <section className="space-y-3"><h3 className="text-sm font-medium">{title}</h3>{children}</section>;
}

function OlderReleases({ releases }: { releases: ModuleRelease[] }) {
  const intl = useOptionalIntl();
  const [open, setOpen] = useState(false);
  return <>
    <Button variant="ghost" size="sm" aria-expanded={open} onPress={() => setOpen(!open)}>
      <ChevronRight className={cn("h-3.5 w-3.5 transition-transform", open && "rotate-90")} aria-hidden="true" />
      {intl.formatMessage({ id: "web.components.modules.update_dialog.older", defaultMessage: "Show {count, plural, one {# older version} other {# older versions}}", description: "Module update window: button that unfolds the notes of the older versions; {count} is how many" }, { count: releases.length })}
    </Button>
    {open && releases.map((release) => <ReleaseCard key={release.version} release={release} />)}
  </>;
}

function ServerList({ servers }: { servers: ModuleUpdate["servers"] }) {
  const intl = useOptionalIntl();
  const names = servers.items.map((s) => s.name);
  // The namespace only helps when two servers have the same name.
  const label = ({ name, namespace }: ModuleUpdate["servers"]["items"][number]) =>
    names.filter((n) => n === name).length > 1 ? `${namespace}/${name}` : name;
  return (
    <Section title={intl.formatMessage({ id: "web.components.modules.update_dialog.servers", defaultMessage: "Servers that use this module", description: "Module update window: heading above the list of servers that the update concerns" })}>
      {servers.items.length > 0 && (
        <ul className="rounded-xl border border-border">
          {servers.items.map((server) => (
            <li key={server.namespace + "/" + server.name} className="flex flex-wrap items-center justify-between gap-x-4 px-3 py-2 text-sm">
              <span className="min-w-0 wrap-anywhere">{label(server)}</span>
              <span className="text-xs text-muted">{intl.formatMessage(EFFECTS[server.effect])}</span>
            </li>
          ))}
        </ul>
      )}
      {servers.hidden > 0 ? <p className="text-xs text-muted">{servers.items.length > 0
        ? intl.formatMessage({ id: "web.components.modules.update_dialog.hidden_more", defaultMessage: "And {count, plural, one {# server} other {# servers}} you cannot see.", description: "Module update window: under the server list; {count} is how many more servers use the module without the reader being allowed to see them" }, { count: servers.hidden })
        : intl.formatMessage({ id: "web.components.modules.update_dialog.hidden_only", defaultMessage: "{count, plural, one {# server} other {# servers}} you cannot see.", description: "Module update window: in place of the server list when the reader may see none of the servers; {count} is how many there are" }, { count: servers.hidden })}</p>
        : servers.items.length === 0 && <p className="text-xs text-muted">{intl.formatMessage({ id: "web.components.modules.update_dialog.no_servers", defaultMessage: "No server uses this module.", description: "Module update window: in place of the server list when no server uses the module" })}</p>}
    </Section>
  );
}
