import {httpAction, useServerActionDecisions} from "@/lib/useServerActionDecisions";
import { useResourceClient, useResourceTarget, resourceKey } from "@/lib/resourceTarget";
import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ArrowLeft, Download, Package, Upload, X } from "lucide-react";
import { Button, Input } from "@heroui/react";
import type { RegistryProject } from "@/types";
import { RegistryBrowser, RegistryIcon, registryDownloads } from "@/components/registry-browser";
import { cn } from "@/lib/utils";
import type { MessageDescriptor } from "react-intl";
import { useOptionalIntl } from "@/lib/i18n/format";
import { MOD_CATEGORIES, errMsg, INSTALL_MODE_LABELS, type Banner, type InstallBody } from "./modContent";

type InstallMode = "search" | "url" | "upload";

// InstallPage is the dedicated in-tab install view (replaces the old
// popup): browse a registry (when the template declares one), add a mod
// from a URL (when the module allows downloads), or upload a local file
// (always — uploads carry no SSRF risk, so they need no allowlist). All
// paths converge on agent endpoints that enforce the same checks.
export function InstallPage({
  name,
  ns,
  canInstall,
  canBrowse,
  canUpload,
  canInstallProject,
  allowedHosts,
  extensions,
  pending,
  uploadPending,
  banner,
  onDismiss,
  onBack,
  onInstall,
  onUpload,
}: {
  name: string;
  ns?: string;
  canInstall: boolean;
  canBrowse: boolean;
  canUpload: boolean;
  canInstallProject: boolean;
  allowedHosts: string[];
  extensions: string[];
  pending: boolean;
  uploadPending: boolean;
  banner: Banner | null;
  onDismiss: () => void;
  onBack: () => void;
  onInstall: (body: InstallBody) => void;
  onUpload: (file: File) => void;
}) {
  const intl = useOptionalIntl();
  const modes: { key: InstallMode; label: MessageDescriptor }[] = [
    ...(canBrowse ? [{ key: "search" as const, label: INSTALL_MODE_LABELS.search }] : []),
    ...(canInstall ? [{ key: "url" as const, label: INSTALL_MODE_LABELS.url }] : []),
    ...(canUpload ? [{ key: "upload" as const, label: INSTALL_MODE_LABELS.upload }] : []),
  ];
  const [chosenMode, setMode] = useState<InstallMode>(modes[0].key);
  const mode = modes.some(m => m.key === chosenMode) ? chosenMode : modes[0].key;
  if (mode !== chosenMode) setMode(mode);
  const readOnly = !canInstallProject && !canInstall && !canUpload;
  // Prefilled by the browse view for registry files the panel can't
  // one-click install (requiresAuth, e.g. the Factorio portal) — the user
  // appends their own credentials in the URL form.
  const [urlPrefill, setUrlPrefill] = useState("");
  if (urlPrefill && !canInstall) setUrlPrefill("");
  const browsing = mode === "search" && canBrowse;
  const useUrlForm = (url: string) => {
    setUrlPrefill(url);
    setMode("url");
  };

  return (
    <div className="flex h-full flex-col gap-4 p-6">
      <header className="space-y-2">
        <Button
          variant="ghost"
          size="sm"
          className="text-xs"
          onPress={onBack}
          aria-label={intl.formatMessage({ id: "web.routes.tabs.mods.back_to_installed_mods", defaultMessage: "Back to installed mods", description: "Mods tab: accessible label of the back button that returns to the installed mods list; read by screen readers; keep it short" })}
        >
          <ArrowLeft className="h-3.5 w-3.5" /> {intl.formatMessage({ id: "web.routes.tabs.mods.installed_mods", defaultMessage: "Installed mods", description: "Mods tab: visible text of the back button that returns to the installed mods list; keep it short" })}</Button>
        <div className="flex items-center justify-between gap-3">
          <div className="space-y-0.5">
            <h2 className="text-base font-semibold">{readOnly ? intl.formatMessage(INSTALL_MODE_LABELS.search) : intl.formatMessage({ id: "web.routes.tabs.mods.install_mods", defaultMessage: "Install mods", description: "Mods tab: heading of the page for installing mods, shown above the install options" })}</h2>
            {(!browsing || canInstallProject) && <p className="text-[11px] text-muted">
              {browsing
                ? intl.formatMessage({ id: "web.routes.tabs.mods.install_hint_browse", defaultMessage: "Browse a registry and install for this server’s version + loader.", description: "Mods: hint under the install heading in browse mode" })
                : mode === "upload"
                  ? intl.formatMessage({ id: "web.routes.tabs.mods.install_hint_upload", defaultMessage: "Upload a mod file from your machine into the server’s mods directory.", description: "Mods: hint under the install heading in upload mode" })
                  : intl.formatMessage({ id: "web.routes.tabs.mods.install_hint_url", defaultMessage: "Download a mod from a URL into the server’s mods directory.", description: "Mods: hint under the install heading in URL download mode" })}
            </p>}
          </div>
          {modes.length > 1 && (
            <div className="flex w-fit rounded border border-border text-xs">
              {modes.map((m, i) => (
                <button
                  key={m.key}
                  type="button"
                  onClick={() => setMode(m.key)}
                  aria-pressed={mode === m.key}
                  className={cn(
                    "h-8 px-3 rounded-none border-none bg-transparent cursor-pointer",
                    i === 0 && "rounded-l",
                    i === modes.length - 1 && "rounded-r",
                    i > 0 && "border-l border-border",
                    mode === m.key
                      ? m.key === "search"
                        ? "bg-primary font-medium text-primary-foreground"
                        : "bg-surface font-medium"
                      : "text-muted",
                  )}
                >
                  {intl.formatMessage(m.label)}
                </button>
              ))}
            </div>
          )}
        </div>
      </header>

      {banner && (
        <div
          className={cn(
            "rounded border px-3 py-2 text-sm",
            banner.kind === "ok"
              ? "border-border bg-surface/40 text-fg"
              : "border-danger/40 bg-danger/10 text-danger",
          )}
        >
          <div className="flex items-start justify-between gap-3">
            <span className="font-mono break-all">{banner.text}</span>
            <Button variant="ghost" size="sm" onPress={onDismiss} isIconOnly aria-label={intl.formatMessage({ id: "web.routes.tabs.mods.dismiss", defaultMessage: "dismiss", description: "Mods tab: icon-only button that closes the message banner; read by screen readers; keep it short" })}>
              <X className="h-3 w-3" />
            </Button>
          </div>
        </div>
      )}

      {browsing ? (
        <div className="min-h-0 flex-1">
          <BrowseForm name={name} ns={ns} pending={pending} onInstall={canInstallProject ? onInstall : undefined} onUseUrl={canInstall ? useUrlForm : undefined} />
        </div>
      ) : mode === "upload" ? (
        <UploadForm
          extensions={extensions}
          pending={uploadPending}
          onCancel={onBack}
          onUpload={onUpload}
        />
      ) : (
        <UrlForm
          key={urlPrefill}
          initialUrl={urlPrefill}
          allowedHosts={allowedHosts}
          pending={pending}
          onCancel={onBack}
          onInstall={onInstall}
        />
      )}
    </div>
  );
}

// UrlForm collects a download URL (and optional filename); a light http(s)
// check only, with the allowed hosts shown as a hint.
function UrlForm({
  allowedHosts,
  pending,
  onCancel,
  onInstall,
  initialUrl = "",
}: {
  allowedHosts: string[];
  pending: boolean;
  onCancel: () => void;
  onInstall: (body: InstallBody) => void;
  initialUrl?: string;
}) {
  const intl = useOptionalIntl();
  const [url, setUrl] = useState(initialUrl);
  const [fileName, setFileName] = useState("");
  const trimmed = url.trim();
  const validURL = /^https?:\/\/.+/i.test(trimmed);

  return (
    <>
      <div className="space-y-3 pt-4">
        <div>
          <label className="block pb-1 text-xs text-muted" htmlFor="mod-url">{intl.formatMessage({ id: "web.routes.tabs.mods.download_url", defaultMessage: "Download URL", description: "Mods tab: field label for the download URL of a mod; the red asterisk marks the field as required" })} <span className="text-danger">{intl.formatMessage({ id: "web.routes.tabs.mods.required_marker", defaultMessage: "*", description: "Mods: marker shown after the label of a required field" })}</span>
          </label>
          <Input
            id="mod-url"
            autoFocus
            placeholder={intl.formatMessage({ id: "web.routes.tabs.mods.https_cdn_modrinth_com_mod_jar", defaultMessage: "https://cdn.modrinth.com/…/mod.jar", description: "Mods tab: example placeholder in the download URL field showing the expected form; an example address, not a default" })}
            value={url}
            onChange={(e) => setUrl(e.target.value)}
            spellCheck={false}
          />
          {trimmed !== "" && !validURL && (
            <p className="pt-1 text-xs text-danger">{intl.formatMessage({ id: "web.routes.tabs.mods.must_be_an_http_s_url", defaultMessage: "Must be an http(s) URL.", description: "Mods tab: validation error under the download URL field when the text is not an http or https address" })}</p>
          )}
        </div>
        <div>
          <label className="block pb-1 text-xs text-muted" htmlFor="mod-name">{intl.formatMessage({ id: "web.routes.tabs.mods.filename", defaultMessage: "Filename", description: "Mods tab: field label for the optional file name the mod is saved under" })}</label>
          <Input
            id="mod-name"
            placeholder={intl.formatMessage({ id: "web.routes.tabs.mods.optional_derived_from_the_url", defaultMessage: "optional — derived from the URL", description: "Mods tab: placeholder in the file name field saying the name is taken from the URL when the field is left empty" })}
            value={fileName}
            onChange={(e) => setFileName(e.target.value)}
            spellCheck={false}
          />
        </div>
        {allowedHosts.length > 0 && (
          <p className="text-[11px] text-muted">{intl.formatMessage({ id: "web.routes.tabs.mods.allowed_hosts", defaultMessage: "Allowed hosts:", description: "Mods tab: hint under the download URL form; the list after the label shows the host names the URL may come from" })} <span className="font-mono">{allowedHosts.join(", ")}</span>
          </p>
        )}
      </div>

      <div className="flex items-center justify-end gap-2 pt-5">
        <Button variant="ghost" size="sm" onPress={onCancel} isDisabled={pending}>{intl.formatMessage({ id: "web.routes.tabs.mods.cancel", defaultMessage: "Cancel", description: "Mods tab: ghost button that closes the download URL or upload form without installing; keep it short" })}</Button>
        <Button
          size="sm"
          isDisabled={!validURL || pending}
          onPress={() =>
            onInstall({ url: trimmed, ...(fileName.trim() ? { name: fileName.trim() } : {}) })
          }
        >
          {pending ? intl.formatMessage({ id: "web.routes.tabs.mods.installing", defaultMessage: "Installing…", description: "Mods: label of the install button while the mod installs" }) : intl.formatMessage({ id: "web.routes.tabs.mods.install", defaultMessage: "Install", description: "Mods: label of the button that installs a mod" })}
        </Button>
      </div>
    </>
  );
}

// UploadForm sends a local file to the agent (multipart). The agent applies
// the same name/extension/size checks as URL installs; extract-mode loaders
// unpack archives the same way. Uploads are recorded as provider "upload"
// in the manifest and are never update-checked.
function UploadForm({
  extensions,
  pending,
  onCancel,
  onUpload,
}: {
  extensions: string[];
  pending: boolean;
  onCancel: () => void;
  onUpload: (file: File) => void;
}) {
  const intl = useOptionalIntl();
  const [file, setFile] = useState<File | null>(null);

  return (
    <>
      <div className="space-y-3 pt-4">
        <label
          htmlFor="mod-file"
          className="flex cursor-pointer flex-col items-center gap-1.5 rounded-lg border border-dashed border-border px-6 py-10 text-center hover:bg-surface/40"
          onDragOver={(e) => e.preventDefault()}
          onDrop={(e) => {
            e.preventDefault();
            const dropped = e.dataTransfer.files?.[0];
            if (dropped) setFile(dropped);
          }}
        >
          <Upload className="h-6 w-6 text-muted" />
          <span className="text-sm font-medium">
            {file ? file.name : intl.formatMessage({ id: "web.routes.tabs.mods.drop_mod_file", defaultMessage: "Drop a mod file here, or click to browse", description: "Mods: prompt in the upload drop zone when no file is chosen" })}
          </span>
          <span className="text-[11px] text-muted">
            {extensions.length > 0
              ? intl.formatMessage({ id: "web.routes.tabs.mods.accepted_extensions", defaultMessage: "Accepted: {extensions} · lands in the active loader’s mod volume", description: "Mods: upload hint listing the accepted file extensions; {extensions} is a comma-separated list of extensions" }, { extensions: extensions.join(", ") })
              : intl.formatMessage({ id: "web.routes.tabs.mods.lands_in_loader_volume", defaultMessage: "Lands in the active loader’s mod volume", description: "Mods: upload hint saying the file lands in the active loader's mod volume" })}
          </span>
          <input
            id="mod-file"
            type="file"
            className="sr-only"
            accept={extensions.join(",") || undefined}
            onChange={(e) => setFile(e.target.files?.[0] ?? null)}
          />
        </label>
        <p className="text-[11px] text-muted">{intl.formatMessage({ id: "web.routes.tabs.mods.uploads_are_recorded_as_provider_upload", defaultMessage: "Uploads are recorded as provider “upload” in the manifest — they’re never update-checked.", description: "Mods tab: note under the upload field saying uploaded mods are recorded with the upload provider and are never checked for updates" })}</p>
      </div>

      <div className="flex items-center justify-end gap-2 pt-5">
        <Button variant="ghost" size="sm" onPress={onCancel} isDisabled={pending}>{intl.formatMessage({ id: "web.routes.tabs.mods.cancel", defaultMessage: "Cancel", description: "Mods tab: ghost button that closes the download URL or upload form without installing; keep it short" })}</Button>
        <Button size="sm" isDisabled={!file || pending} onPress={() => file && onUpload(file)}>
          {pending ? intl.formatMessage({ id: "web.routes.tabs.mods.uploading", defaultMessage: "Uploading…", description: "Mods: label of the upload button while the file uploads" }) : intl.formatMessage({ id: "web.routes.tabs.mods.upload", defaultMessage: "Upload", description: "Mods: label of the button that uploads a mod file" })}
        </Button>
      </div>
    </>
  );
}


// BrowseForm is the full mod browser inside the install dialog: the shared
// RegistryBrowser (popular by default, search, sort, category chips,
// load-more) with each result expandable to a version picker + Install.
export function BrowseForm({
  name,
  ns,
  pending,
  onInstall,
  onUseUrl,
}: {
  name: string;
  ns?: string;
  pending: boolean;
  onInstall?: (body: InstallBody) => void;
  onUseUrl?: (url: string) => void;
}) {
  const intl = useOptionalIntl();
  return (
    <div className="flex min-h-0 flex-1 flex-col pt-3">
      <RegistryBrowser
        name={name}
        ns={ns}
        type="mod"
        categories={MOD_CATEGORIES.map((c) => ({ value: c.value, label: intl.formatMessage(c.label) }))}
        renderItem={(p, provider) => (
          <ModCard
            name={name}
            ns={ns}
            project={p}
            provider={provider}
            pending={pending}
            onInstall={onInstall}
            onUseUrl={onUseUrl}
          />
        )}
      />
    </div>
  );
}

// ModCard is one browser result; expanding it loads the project's versions
// (from the active provider) and offers a version/file picker + Install.
function ModCard({
  name,
  ns,
  project,
  provider,
  pending,
  onInstall,
  onUseUrl,
}: {
  name: string;
  ns?: string;
  project: RegistryProject;
  provider: string;
  pending: boolean;
  onInstall?: (body: InstallBody) => void;
  onUseUrl?: (url: string) => void;
}) {
  const intl = useOptionalIntl();
  const resourceTarget = useResourceTarget({ name, namespace: ns });
  const resourceClient = useResourceClient(resourceTarget);
  const [open, setOpen] = useState(false);
  const [selId, setSelId] = useState("");
  const versions = useQuery({
    queryKey: resourceKey(resourceTarget, "mod-versions", name, provider, project.id, ns),
    queryFn: ({ signal }) => resourceClient.withSignal(signal).Servers.modVersions(name, project.id, provider, ns),
    enabled: open,
  });
  const list = versions.isSuccess ? versions.data : [];

  // Default to the first version once it loads. Adjusted directly during
  // render (not in an effect) — the condition becomes false as soon as
  // selId is set, so this can't loop.
  const firstVersion = list[0];
  if (firstVersion && !selId) setSelId(firstVersion.id);

  const chosen = list.find((v) => v.id === selId);
  const file = chosen?.files.find((f) => f.primary) ?? chosen?.files[0];
  const allowed = useServerActionDecisions(resourceTarget, open && onInstall && file?.downloadUrl && chosen && !file.requiresAuth ? {install: {
    ...httpAction("content.install", "POST /servers/{name}/mods/install"), value:{provider, project:project.id, version:chosen.id, file:file.downloadUrl},
  }} : {});

  return (
    <div className="rounded-md border border-border bg-surface/30">
      <button type="button" onClick={() => setOpen((o) => !o)} className="flex w-full items-center gap-3 p-2.5 text-left">
        <RegistryIcon url={project.iconUrl} fallback={<Package className="h-9 w-9 shrink-0 rounded p-2 text-muted" />} />
        <div className="min-w-0 flex-1">
          <div className="truncate text-sm font-medium">{project.title}</div>
          <div className="truncate text-xs text-muted">
            {[project.author, project.downloads != null ? registryDownloads(intl, project.downloads) : null]
              .filter(Boolean)
              .join(" · ")}
          </div>
        </div>
        <span className="shrink-0 rounded-full border border-border px-2 py-0.5 text-[10px] capitalize text-muted">
          {project.provider}
        </span>
      </button>
      {open && (
        <div className="flex items-center gap-2 border-t border-border p-2.5">
          {versions.isLoading ? (
            <span className="text-xs text-muted">{intl.formatMessage({ id: "web.routes.tabs.mods.loading_versions", defaultMessage: "Loading versions…", description: "Mods tab: loading text in a mod row's version area while the list of versions is fetched" })}</span>
          ) : versions.isError ? (
            <span className="text-xs text-danger">{errMsg(versions.error, intl)}</span>
          ) : list.length === 0 ? (
            <span className="text-xs text-muted">{intl.formatMessage({ id: "web.routes.tabs.mods.no_compatible_files", defaultMessage: "No compatible files.", description: "Mods tab: text in a mod row's version area when no file fits the server's version and loader" })}</span>
          ) : (
            <>
              <select
                value={chosen?.id ?? ""}
                onChange={(e) => setSelId(e.target.value)}
                className="h-8 min-w-0 flex-1 rounded border border-border bg-surface px-2 text-xs"
                aria-label={intl.formatMessage({ id: "web.routes.tabs.mods.version", defaultMessage: "Version", description: "Mods tab: accessible label of the version dropdown in a mod row; not shown as text" })}
              >
                {!chosen && <option value="" disabled>{intl.formatMessage({ id: "web.routes.tabs.mods.choose_version", defaultMessage: "Choose a version", description: "A selected registry version disappeared from the refreshed catalog" })}</option>}
                {list.map((v) => {
                  const f = v.files.find((x) => x.primary) ?? v.files[0];
                  const fileSuffix = f ? " " + intl.formatMessage({ id: "web.routes.tabs.mods.version_file_suffix", defaultMessage: "· {filename}", description: "Mods: suffix on a version option naming its file; {filename} is the file name" }, { filename: f.filename }) : "";
                  return (
                    <option key={v.id} value={v.id}>
                      {(v.versionNumber ?? v.name ?? v.id) + fileSuffix}
                    </option>
                  );
                })}
              </select>
              {file?.requiresAuth ? (
                // Portal files (e.g. Factorio) download only with the
                // player's own credentials — hand off to the URL form so
                // the user can append them; never one-click install. The
                // hint lives on a wrapping element's title (not the
                // Button's aria-label) so the button's accessible name
                // stays its visible text, "Use URL form".
                onUseUrl && <span title={intl.formatMessage({ id: "web.routes.tabs.mods.this_registry_s_downloads_need_your_own", defaultMessage: "This registry's downloads need your own account credentials appended to the URL", description: "Mods tab: tooltip on the Use URL form button explaining the registry needs the user's own account credentials appended to the URL" })}>
                  <Button
                    size="sm"
                    variant="outline"
                    isDisabled={pending}
                    onPress={() => onUseUrl(file.downloadUrl)}
                  >{intl.formatMessage({ id: "web.routes.tabs.mods.use_url_form", defaultMessage: "Use URL form", description: "Mods tab: button that moves a mod to the URL form so the user can add their own credentials; it is not a one-click install; keep it short" })}</Button>
                </span>
              ) : (
                onInstall && allowed("install") && <Button
                  size="sm"
                  isDisabled={!file || pending}
                  onPress={() =>
                    file &&
                    onInstall({
                      url: file.downloadUrl,
                      name: file.filename,
                      meta: {
                        provider: project.provider,
                        projectId: project.id,
                        projectName: project.title,
                        versionId: chosen?.id,
                        versionNumber: chosen?.versionNumber,
                        loader: chosen?.loaders?.[0],
                        gameVersion: chosen?.gameVersions?.[0],
                      },
                    })
                  }
                >
                  <Download className="h-3 w-3" /> {pending ? intl.formatMessage({ id: "web.routes.tabs.mods.installing", defaultMessage: "Installing…", description: "Mods: label of the install button while the mod installs" }) : intl.formatMessage({ id: "web.routes.tabs.mods.install", defaultMessage: "Install", description: "Mods: label of the button that installs a mod" })}
                </Button>
              )}
            </>
          )}
        </div>
      )}
    </div>
  );
}
