import { useQuery } from "@tanstack/react-query";
import { Button, Description, ModalBackdrop, ModalBody, ModalContainer, ModalDialog, ModalFooter, ModalHeader, ModalHeading } from "@heroui/react";
import { ErrorCard } from "@/components/ui/ErrorCard";
import { LoadingCard } from "@/components/ui/LoadingCard";
import { Modules } from "@/lib/endpoints";
import { useOptionalIntl } from "@/lib/i18n/format";
import { packageVersions } from "@/lib/modulePermissions";
import type { CatalogEntry } from "@/types";
import { NotesAlert, ReleaseCard } from "./ReleaseList";

/** All release notes of a module, up to its installed or its offered version. */
export function ChangelogDialog({ entry, cluster = "local", onClose }: { entry: CatalogEntry; cluster?: string; onClose: () => void }) {
  const intl = useOptionalIntl();
  const { name, moduleName } = entry;
  const installed = entry.installed && moduleName;
  // The same source that the install window picks first.
  const source = (entry.sources.find((s) => packageVersions(entry, s).length) ?? entry.sources[0])?.name ?? "";
  const { data, error, refetch } = useQuery({
    queryKey: ["module-changelog", cluster, installed ? moduleName : "", name, source, entry.installedVersion, entry.latestVersion],
    queryFn: ({ signal }) => installed
      ? Modules.changelog(moduleName, cluster, signal)
      : Modules.catalogChangelog(name, source, cluster, signal),
    retry: false,
  });
  const unreadable = data && data.changelogState !== "Available" && data.changelogState !== "None";

  return (
    <ModalBackdrop isOpen onOpenChange={(open) => !open && onClose()}>
      <ModalContainer>
        <ModalDialog className="flex max-h-[90vh] w-[640px] max-w-[calc(100vw-2rem)] flex-col">
          <ModalHeader>
            <ModalHeading className="text-base font-semibold">{intl.formatMessage({ id: "web.components.modules.changelog_dialog.title", defaultMessage: "Release notes of {name}", description: "Release notes window: title; {name} is the module's display name" }, { name: entry.displayName ?? name })}</ModalHeading>
            {data?.version && <Description className="text-sm text-muted">
              {installed
                ? intl.formatMessage({ id: "web.components.modules.changelog_dialog.up_to_installed", defaultMessage: "Up to the installed version, {version}", description: "Release notes window: line under the title for an installed module; {version} is its version" }, { version: data.version })
                : intl.formatMessage({ id: "web.components.modules.changelog_dialog.up_to_offered", defaultMessage: "Up to the offered version, {version}", description: "Release notes window: line under the title for a module that is not installed; {version} is the version that can be installed" }, { version: data.version })}
            </Description>}
          </ModalHeader>
          <ModalBody className="gap-4 overflow-y-auto text-foreground">
            {error ? <ErrorCard message={intl.formatMessage({ id: "web.components.modules.changelog_dialog.failed", defaultMessage: "Failed to load the release notes.", description: "Release notes window: error text with a retry button beside it" })} onRetry={() => void refetch()} />
              : !data ? <LoadingCard message={intl.formatMessage({ id: "web.components.modules.release_list.loading", defaultMessage: "Loading release notes…", description: "Release notes and module update windows: loading text" })} />
              : unreadable ? <NotesAlert status="danger" title={intl.formatMessage({ id: "web.components.modules.release_list.unreadable", defaultMessage: "The release notes cannot be read", description: "Release notes and module update windows: title of the warning about damaged, unsigned or not yet checked notes" })}>
                  {intl.formatMessage({ id: "web.components.modules.changelog_dialog.unreadable_text", defaultMessage: "The file is damaged or its signature is not valid.", description: "Release notes window: reason why the notes are not shown" })}
                </NotesAlert>
              : data.releases.length === 0 ? <NotesAlert status="accent" title={intl.formatMessage({ id: "web.components.modules.release_list.none", defaultMessage: "This module has no release notes", description: "Release notes and module update windows: title shown when the author wrote no notes" })} />
              : data.releases.map((release) => <ReleaseCard key={release.version} release={release} />)}
          </ModalBody>
          <ModalFooter>
            <Button variant="outline" onPress={onClose}>{intl.formatMessage({ id: "web.components.modules.changelog_dialog.close", defaultMessage: "Close", description: "Release notes window: button that closes it; keep it short" })}</Button>
          </ModalFooter>
        </ModalDialog>
      </ModalContainer>
    </ModalBackdrop>
  );
}
