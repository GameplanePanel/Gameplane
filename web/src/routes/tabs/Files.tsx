import { useResourceAccess, useResourceTarget, resourceKey, type ResourceTarget } from "@/lib/resourceTarget";
import {readServerActionDecisions, useServerActionDecisions, type ActionRequest} from "@/lib/useServerActionDecisions";
import {fileRequest} from "./fileActionPreview";
import { useDirectoryReviews } from "./useDirectoryReviews";
import {
  useEffect,
  useId,
  useMemo,
  useLayoutEffect,
  useRef,
  useState,
  useSyncExternalStore,
  type ChangeEvent,
  type ReactNode,
} from "react";
import { skipToken, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  ModalBackdrop,
  ModalContainer,
  ModalDialog,
  ModalHeader,
  ModalHeading,
  ModalBody,
  ModalFooter,
  Button,
  Input,
} from "@heroui/react";
import Editor, { startFileLanguageService } from "@/lib/monaco-editor";
import {
  ChevronLeft,
  Circle,
  X,
  Download,
  File as FileIcon,
  FilePlus,
  Folder,
  FolderPlus,
  Loader2,
  RefreshCw,
  Save,
  Trash2,
  Upload,
} from "lucide-react";

import { ConfirmDialog } from "@/components/ui/ConfirmDialog";
import { ErrorBanner } from "@/components/ui/ErrorBanner";
import { APIError } from "@/lib/api";
import { watchSession } from "@/lib/browserSession";
import { createResourceClient, type FileEntry } from "@/lib/endpoints";
import { cn } from "@/lib/utils";
import { useOptionalIntl } from "@/lib/i18n/format";
import { FileDrafts } from "@/lib/fileDrafts";
import { FileTreeRows } from "./FileTreeRows";
import { FilesStarting } from "./FilesStarting";
import { UploadTray } from "./UploadTray";
import { classifyUploadError, isFilesStartingError, type UploadItem } from "./uploadQueue";

const ROOT = "/";

interface DeleteError {
  count: number;
  total: number;
  failures: ({ entry: FileEntry; detail: string } | null)[];
}

interface FileLocation {
  path?: string;
  onNavigate?: (path: string) => void;
}

interface FileView {
  location: string;
  cwd: string;
}

interface FileSubmission {
  origin: FileView;
  value: string;
}

export function FilesTab({ name, ns, ...location }: { name: string; ns?: string } & FileLocation) {
  const resourceTarget = useResourceTarget({ name, namespace: ns });
  // A different server incarnation, namespace or cluster starts a fresh browser.
  // Old asynchronous work remains attached to the instance that initiated it.
  return <FilesBrowser key={JSON.stringify(resourceKey(resourceTarget, "file-editor"))} resourceTarget={resourceTarget} {...location} />;
}

function FilesBrowser({ resourceTarget, path, onNavigate }: { resourceTarget: ResourceTarget } & FileLocation) {
  const intl = useOptionalIntl();
  const access = useResourceAccess();
  const canControl = access?.canControl === true;
  const projected = access?.availableActions !== undefined;
  const { name, namespace: ns } = resourceTarget;
  const resourceClient = useMemo(() => createResourceClient(resourceTarget), [resourceTarget]);
  const { Files } = resourceClient;
  const qc = useQueryClient();
  const [sessionChanged] = useState(watchSession);
  const listKey = (cwd: string) => resourceKey(resourceTarget, "files", name, cwd, ns);
  const editorId = useId();

  const [localPath, setLocalPath] = useState(ROOT);
  // The rooted agent treats repeated separators as the same file. All tabs,
  // saves and delete fences must use that same identity for a deep link.
  const location = (path ?? localPath).replace(/\/{2,}/g, "/");
  const isFolder = location.endsWith("/");
  const cwd = isFolder ? location.replace(/\/$/, "") || ROOT : parentOf(location);
  // A response belongs to the visit that started it. Returning to the same
  // path after navigating elsewhere must not revive a previous refusal.
  const view = useMemo(() => ({ location, cwd }), [location, cwd]);
  const selectedPath = isFolder ? undefined : location;
  const selected = selectedPath ? { path: selectedPath, name: selectedPath.slice(selectedPath.lastIndexOf("/") + 1), dir: false } : null;
  const draftKey = resourceKey(resourceTarget, "editor-drafts");
  const { data: cachedDrafts } = useQuery<FileDrafts>({
    queryKey: draftKey,
    queryFn: skipToken,
    initialData: () => {
      const workspace = new FileDrafts(async (file, body) => {
        // Cleanup can drain pending edits after a denial or a session change.
        // An evicted workspace must never write through its successor.
        if (qc.getQueryData(draftKey) !== workspace) throw new DOMException("Editor closed", "AbortError");
        await Files.write(name, file, body, ns);
        void qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "files", name, parentOf(file), ns) });
      });
      return workspace;
    },
    gcTime: Infinity,
    staleTime: Infinity,
  });
  const drafts = cachedDrafts!; // Synchronous initialData, never fetched or undefined.
  useSyncExternalStore(drafts.subscribe, drafts.snapshot);
  const [confirmDelete, setConfirmDelete] = useState<FileEntry[] | null>(null);
  const [checked, setChecked] = useState<FileEntry[]>([]);
  const [opError, setOpError] = useState<{ origin: FileView; message: string } | DeleteError | null>(null);
  const failedDeletes = opError && "failures" in opError
    ? opError.failures.flatMap(failure => failure ? [failure.entry] : []) : [];
  const paths = [...new Set([...drafts.paths(), ...(selectedPath ? [selectedPath] : [])])];
  const folderAccess = useServerActionDecisions(resourceTarget, {
    list: fileRequest("list", cwd, "directory"),
    create: fileRequest("create", cwd, "browse-targets"),
    mkdir: fileRequest("mkdir", cwd, "browse-targets"),
    upload: fileRequest("upload", cwd, "browse-targets"),
  });
  // Keep each draft's read and write checks mounted across selection changes.
  // Download, deletion and other file operations have independent previews.
  const openFiles = paths.map(path => ({
    ["read" + path]: fileRequest("read", path, "file"),
    ["write" + path]: fileRequest("write", path, "file"),
  }));
  const requests: Record<string, ActionRequest> = {};
  if (selectedPath) {
    requests["download" + selectedPath] = fileRequest("download", selectedPath, "file");
    requests["delete" + selectedPath] = fileRequest("delete", selectedPath, "file");
  }
  for (const item of [...checked,...(confirmDelete ?? [])]) {
    for (const op of ["delete","archiveCreate","archiveDownload"]) requests[op+item.path]=fileRequest(op,item.path,item.dir?"directory":"file");
  }
  // A failure may outlive both the selection and its permissions. Check the
  // name and delete authority for each path while its error is displayed.
  for (const { path, dir } of failedDeletes) {
    requests["failure" + path] = dir ? fileRequest("list", path, "directory") : fileRequest("read", path, "file");
    if (!dir) requests["delete" + path] = fileRequest("delete", path, "file");
  }
  const allow=useServerActionDecisions(resourceTarget,[...openFiles, requests]);
  const reviewed = useDirectoryReviews(resourceTarget, [...checked, ...(confirmDelete ?? []), ...failedDeletes], projected);
  const allowSelection = (verb: string, item: FileEntry, fallback: boolean) =>
    item.dir && projected ? reviewed(verb, item.path) === true : allow(verb + item.path, fallback);
  const mayList = folderAccess("list", true);
  const mayRead=!!selectedPath && allow("read"+selectedPath,true);
  const mayWrite=!!selectedPath && allow("write"+selectedPath,canControl);
  const writable=JSON.stringify(projected ? paths.filter(p=>allow("write"+p)) : null);
  useEffect(() => () => drafts.flushAll(), [drafts]);
  useLayoutEffect(() => {
    const allowed = JSON.parse(writable) as string[] | null;
    drafts.setEnabled(projected || canControl, allowed === null ? undefined : new Set(allowed));
  }, [drafts, canControl, projected, writable]);
  useEffect(() => () => drafts.setEnabled(false), [drafts]);
  const mounted = useRef(true);
  useLayoutEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; };
  }, []);
  const currentLocation = useRef(location);
  const currentView = useRef(view);
  useLayoutEffect(() => {
    currentView.current = view;
    currentLocation.current = view.location;
  }, [view]);
  function isCurrent(origin: FileView) {
    return mounted.current && currentView.current === origin && currentLocation.current === origin.location;
  }
  const loadedFile = selectedPath && mayRead ? drafts.get(selectedPath) : undefined;
  const serverContent = loadedFile?.saved ?? null;
  const editorValue = loadedFile?.text ?? "";
  const [loadError, setLoadError] = useState<{ origin: FileView; error: Error } | null>(null);
  // Bumped when an upload replaces a clean open draft, so the read effect loads the new content.
  const [rereads, setRereads] = useState(0);
  const forbidden = intl.formatMessage({id:"server.forbidden",defaultMessage:"forbidden",description:"API error when the caller, or the API\u0027s service identity in Kubernetes, is not allowed to perform the operation."});
  function fileError(error: unknown) {
    if (!projected) return error instanceof Error ? error.message : String(error);
    // An agent reply can describe a path the caller can no longer inspect.
    if (error instanceof APIError) {
      if ([401, 403, 404].includes(error.status)) return forbidden;
      return intl.formatMessage({
        id: "web.lib.errors.request_failed_status", defaultMessage: "request failed ({status})",
        description: "Fallback error text for an HTTP error with an empty body; {status} is the HTTP status code",
      }, {status: String(error.status)});
    }
    return intl.formatMessage({
      id: "web.lib.errors.request_failed", defaultMessage: "request failed",
      description: "Fallback error text when a failed request has no usable message",
    });
  }
  function operationFailed(error: unknown, { origin }: { origin: FileView }) {
    if (isCurrent(origin)) setOpError({ origin, message: fileError(error) });
  }
  const errorText = !opError ? null : "message" in opError ? (opError.origin === view ? opError.message : null) : intl.formatMessage({
    id: "web.routes.tabs.files.partial_delete", defaultMessage: "Deleted {count} of {total}. {errors}",
    description: "Reports how many selected paths were deleted and which paths failed.",
  }, {
    count: opError.count, total: opError.total,
    errors: opError.failures.map(failure => failure && allow("failure" + failure.entry.path, true) &&
      allowSelection("delete", failure.entry, canControl)
      ? failure.entry.path + " — " + failure.detail : forbidden).join("; "),
  });

  async function closeFile(path: string) {
    try {
      let closed = await drafts.close(path);
      const remaining = drafts.get(path);
      if (!closed && mounted.current && remaining && !remaining.pending && !remaining.deleting &&
          remaining.text !== remaining.saved && window.confirm(intl.formatMessage({
        id: "web.routes.tabs.files.discard_unsaved_changes", defaultMessage: "You have unsaved changes. Discard them and continue?", description: "Files: confirm prompt shown before discarding unsaved file edits",
      }))) closed = drafts.discard(path);
      if (closed && currentLocation.current === path) navigateTo(parentOf(path));
    } catch (error) {
      operationFailed(error, { origin: view });
    }
  }

  const [prompt, setPrompt] = useState<{ origin: FileView; action: "archive" | "mkdir" | "create" } | null>(null);
  const openPrompt = prompt?.origin === view ? prompt.action : undefined;
  const closePrompt = (open: boolean) => { if (!open) setPrompt(null); };

  const uploadInputRef = useRef<HTMLInputElement | null>(null);
  const [uploads, setUploadState] = useState<UploadItem[]>([]);
  // uploadsRef mirrors uploads so the queue can decide its next step from
  // event handlers and upload callbacks without waiting for a render.
  const uploadsRef = useRef<UploadItem[]>([]);
  const uploadIdRef = useRef(0);
  const uploadControllers = useRef(new Map<number, AbortController>());
  const failedIntents = Object.fromEntries(uploads.filter((item) => item.status === "failed").map((item) => [
    String(item.id), fileRequest("upload", joinPath(item.dir, item.file.name), item.existingFile ? "file" : "new"),
  ]));
  const retryDecision = useServerActionDecisions(resourceTarget, failedIntents);
  const canRetry = (id: number) => retryDecision(String(id), canControl);

  const dirty = serverContent !== null && editorValue !== serverContent;

  const { data: listing, error: listError, isFetching, refetch } = useQuery({
    enabled: mayList,
    queryKey: listKey(cwd),
    queryFn: ({ signal }) => resourceClient.withSignal(signal).Files.list(name, cwd, ns),
    // The API waits up to 60 s for a file-only pod; retrying that wait only hides the timeout.
    // Other errors keep the client's default retry policy.
    retry: (failureCount, err) => {
      if (isFilesStartingError(err)) return false;
      const base = qc.getDefaultOptions().queries?.retry ?? 3;
      if (typeof base === "boolean") return base;
      if (typeof base === "number") return failureCount < base;
      return base(failureCount, err);
    },
  });
  // The files-starting state shows only for the 503 the API answers when the file-only pod is not ready in
  // time. A slow list is not a reason to show it.
  const filesStarting = mayList && isFilesStartingError(listError);
  const entries=mayList && !listError ? listing : undefined;

  // Resolve the path itself. A large directory can have a truncated listing.
  useEffect(() => {
    if (!mayRead || !selectedPath || drafts.get(selectedPath)) return;
    const controller = new AbortController();
    const release = drafts.trackRead(selectedPath, controller);
    createResourceClient(resourceTarget, controller.signal).Files.read(name, selectedPath, ns)
      .then((text) => {
        if (!controller.signal.aborted) drafts.open(selectedPath, text);
      })
      .catch((err: Error) => {
        if (!controller.signal.aborted) setLoadError({ origin: view, error: err });
      }).finally(release);
    return () => { controller.abort(); release(); };
  }, [selectedPath, mayRead, name, ns, resourceTarget, drafts, view, rereads]);

  function changeLocation(next: string) {
    if (!mounted.current) return;
    currentLocation.current = next;
    setLoadError(null);
    setOpError(null);
    setLocalPath(next);
    onNavigate?.(next);
  }

  function selectFile(entry: Pick<FileEntry, "path">) {
    changeLocation(entry.path);
  }

  function navigateTo(folder: string) {
    changeLocation(folder === ROOT ? ROOT : folder + "/");
  }

  function toggleEntry(entry: FileEntry) {
    setChecked((current) => current.some((item) => item.path === entry.path)
      ? current.filter((item) => item.path !== entry.path) : [...current, entry]);
  }

  const selectedRoots = checked.filter((item) => !checked.some((other) => other.dir && item.path.startsWith(other.path + "/")));
  const canArchive = selectedRoots.length > 0 && folderAccess("create", canControl) &&
    selectedRoots.every(entry => allowSelection("archiveCreate", entry, canControl));
  const deleteMutation = useMutation({
    mutationFn: async (items: FileEntry[]) => {
      const removed: string[] = [];
      const failures: DeleteError["failures"] = [];
      for (const entry of items) {
        try {
          await drafts.remove(entry.path, entry.dir, () => Files.remove(name, entry.path, entry.dir, ns));
          removed.push(entry.path);
        } catch (err) {
          // A refusal can arrive before the next preview, and even the
          // response body can identify the now-hidden path.
          failures.push(projected && err instanceof APIError && [401, 403, 404].includes(err.status)
            ? null : { entry, detail: (err as Error).message });
        }
      }
      return { removed, failures, total: items.length };
    },
    onSuccess: ({ removed, failures, total }) => {
      const deleted = (p: string) => removed.some((root) => p === root || p.startsWith(root + "/"));
      const current = currentLocation.current.replace(/\/$/, "");
      const root = removed.find((entry) => current === entry || current.startsWith(entry + "/"));
      if (root) navigateTo(parentOf(root));
      setChecked((items) => items.filter((entry) => !deleted(entry.path)));
      setConfirmDelete(null);
      setOpError(failures.length ? { count: removed.length, total, failures } : null);
      void qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "files") });
      void qc.invalidateQueries({ queryKey: ["fleet"] });
    },
  });

  function currentDownload(origin: FileView) {
    return isCurrent(origin) && !sessionChanged() && qc.getQueryData(draftKey) === drafts;
  }

  // Recheck the original paths at handoff, independent of the current checkboxes
  // and their polling interval. A directory needs a full descendant review.
  async function confirmDownload(origin: FileView, verb: "download" | "archiveDownload", roots: Pick<FileEntry, "path" | "dir">[]) {
    if (!currentDownload(origin) || !roots.length) return false;
    if (!projected) return true;
    if (!resourceTarget.uid || !ns) return false;
    const checks: Record<string, ActionRequest> = {};
    for (const entry of roots) {
      if (entry.dir) {
        const review = await Files.reviewDirectory(name, entry.path, undefined, ns);
        if (!currentDownload(origin)) return false;
        if (!review?.policyTag || review.actions?.[verb] !== true) throw new APIError(403, "");
      } else {
        checks[entry.path] = fileRequest(verb, entry.path, "file");
      }
    }
    const decisions = await readServerActionDecisions(resourceTarget, checks);
    if (Object.keys(checks).some(key => decisions[key] !== true)) throw new APIError(403, "");
    return true;
  }

  const archiveMutation = useMutation({
    mutationFn: async ({ origin, roots, dest }: { origin: FileView; roots: FileEntry[]; dest?: string }) => {
      if (!dest && !currentDownload(origin)) return;
      const paths = roots.map((entry) => entry.path);
      const blob = await Files.archive(name, paths, dest && joinPath(origin.cwd, dest), ns);
      if (blob && await confirmDownload(origin, "archiveDownload", roots) && currentDownload(origin)) {
        const url = URL.createObjectURL(blob);
        const link = document.createElement("a");
        link.href = url;
        link.download = "selection.zip";
        link.click();
        setTimeout(() => URL.revokeObjectURL(url), 60_000);
      }
    },
    onSuccess: (_, { origin, dest }) => {
      if (!dest && !currentDownload(origin)) return;
      void qc.invalidateQueries({ queryKey: listKey(origin.cwd) });
      if (!isCurrent(origin)) return;
      if (dest) setPrompt(null);
      setOpError(null);
    },
    onError: (error, variables) => {
      if (variables.dest || currentDownload(variables.origin)) operationFailed(error, variables);
    },
  });

  const mkdirMutation = useMutation({
    mutationFn: ({ origin, value }: FileSubmission) =>
      Files.mkdir(name, joinPath(origin.cwd, value), ns),
    onSuccess: async (_, { origin }) => {
      void qc.invalidateQueries({ queryKey: ["fleet"] });
      if (isCurrent(origin)) setPrompt(null);
      await qc.invalidateQueries({ queryKey: listKey(origin.cwd) });
      if (isCurrent(origin)) setOpError(null);
    },
    onError: operationFailed,
  });

  const newFileMutation = useMutation({
    mutationFn: async ({ origin, value }: FileSubmission) => {
      const path = joinPath(origin.cwd, value);
      await Files.create(name, path, "", ns);
      return path;
    },
    onSuccess: async (path, { origin }) => {
      void qc.invalidateQueries({ queryKey: ["fleet"] });
      if (isCurrent(origin)) setPrompt(null);
      await qc.invalidateQueries({ queryKey: listKey(origin.cwd) });
      if (isCurrent(origin)) selectFile({ path });
    },
    onError: operationFailed,
  });

  // Uploads run one at a time through the streaming route (FR-018b). Each file
  // keeps its own state so the tray can show progress, cancel and retry.
  const uploadRunning = uploads.some((item) => item.status === "uploading");
  function setUploads(update: (current: UploadItem[]) => UploadItem[]) {
    uploadsRef.current = update(uploadsRef.current);
    setUploadState(uploadsRef.current);
  }

  // pumpUploads starts the next waiting file when none is running. It runs
  // after every change to the queue: a new batch, a retry, a cancel, or an
  // upload that settles.
  function pumpUploads() {
    // Aborting the active request on unmount also calls settle(). Its callback
    // must not start a new request for the server the user just left.
    if (!mounted.current) return;
    const current = uploadsRef.current;
    if (current.some((item) => item.status === "uploading")) return;
    const next = current.find((item) => item.status === "waiting");
    if (!next) {
      // The batch is over: its done and cancelled rows go. Failed rows stay until retried or replaced.
      if (current.some((item) => item.status === "done" || item.status === "cancelled")) {
        setUploads((list) => list.filter((item) => item.status === "failed"));
      }
      return;
    }
    const id = next.id;
    const controller = new AbortController();
    uploadControllers.current.set(id, controller);
    setUploads((list) => list.map((item) => (item.id === id ? { ...item, status: "uploading", loaded: 0 } : item)));
    const settle = (patch: Partial<UploadItem>) => {
      uploadControllers.current.delete(id);
      setUploads((list) => list.map((item) => (item.id === id ? { ...item, ...patch } : item)));
      pumpRef.current();
    };
    void Files.uploadStream(name, next.dir, next.file, {
      signal: controller.signal,
      onProgress: (loaded) => setUploads((list) => list.map((item) => (item.id === id && item.status === "uploading" ? { ...item, loaded } : item))),
    }, ns)
      .then(() => {
        settle({ status: "done", loaded: next.file.size });
        void qc.invalidateQueries({ queryKey: ["fleet"] });
        void qc.invalidateQueries({ queryKey: resourceKey(resourceTarget, "files", name, next.dir, ns) });
        // The upload replaces the file on the server. A clean open editor would keep the old text and save it back over the upload.
        const uploaded = joinPath(next.dir, next.file.name);
        const draft = drafts.get(uploaded);
        if (draft && draft.text === draft.saved && drafts.discard(uploaded)) setRereads((count) => count + 1);
      })
      .catch((err: unknown) => {
        if (err instanceof DOMException && err.name === "AbortError") {
          settle({ status: "cancelled" });
          return;
        }
        // Preserve typed connection, size and capacity guidance and fixed
        // catalog hints. Free-form server details can name a remote path.
        const fixedHint = err instanceof APIError &&
          (err.messageId === "server.files.starting" || err.messageId === "server.forbidden");
        const hideDetail = projected && !fixedHint && classifyUploadError(err) === "other";
        settle({ status: "failed", error: hideDetail ? undefined : err });
      });
  }
  // A settling upload calls the latest pumpUploads, so the next file uses the current server and client.
  const pumpRef = useRef(pumpUploads);
  useLayoutEffect(() => { pumpRef.current = pumpUploads; });

  // Leaving the browser (or switching server) cancels what is still in flight.
  useEffect(() => {
    const controllers = uploadControllers.current;
    return () => { for (const controller of controllers.values()) controller.abort(); };
  }, []);

  function enqueueUploads(files: File[]) {
    const items: UploadItem[] = files.map((file) => ({
      id: ++uploadIdRef.current, file, dir: cwd, status: "waiting", loaded: 0,
      existingFile: entries?.some((entry) => entry.path === joinPath(cwd, file.name) && !entry.dir),
    }));
    // A new batch replaces the finished rows; cancelled rows stay until then.
    setUploads((current) => [...current.filter((item) => item.status !== "done" && item.status !== "cancelled"), ...items]);
    pumpUploads();
  }

  async function onUploadPicked(e: ChangeEvent<HTMLInputElement>) {
    const files=Array.from(e.target.files ?? []);
    e.target.value="";
    if (!files.length || !folderAccess("upload", canControl)) return;
    if (projected) {
      const requests: Record<string,ActionRequest>={};
      for(const file of files) {
        const path = joinPath(cwd,file.name);
        const existing = entries?.find(row => row.path===path);
        if (existing?.dir) return;
        requests[path] = fileRequest("upload",path,existing?"file":"new");
      }
      try {
        const results=await readServerActionDecisions(resourceTarget,requests);
        if (!isCurrent(view)) return;
        if (Object.keys(requests).some(key=>!results[key])) {
          setOpError({ origin: view, message: forbidden });
          return;
        }
      } catch(err) {
        operationFailed(err, { origin: view });
        return;
      }
    }
    if (isCurrent(view)) enqueueUploads(files);
  }

  function cancelUpload(id: number) {
    const controller = uploadControllers.current.get(id);
    if (controller) controller.abort();
    else {
      setUploads((current) => current.map((item) => (item.id === id && item.status === "waiting" ? { ...item, status: "cancelled" } : item)));
      pumpUploads();
    }
  }

  function cancelAllUploads() {
    for (const controller of uploadControllers.current.values()) controller.abort();
    // Cancel all clears the batch's rows at once; failed rows stay so the user can retry them.
    setUploads((current) => current.filter((item) => item.status === "failed"));
  }

  async function retryUpload(id: number) {
    if (!canRetry(id)) return;
    if (projected) {
      const item = uploads.find(row => row.id === id && row.status === "failed");
      if (!item) return;
      const request = fileRequest("upload", joinPath(item.dir, item.file.name), item.existingFile ? "file" : "new");
      try {
        const decisions = await readServerActionDecisions(resourceTarget, {retry: request});
        if (!decisions.retry) {
          await qc.invalidateQueries({queryKey: resourceKey(resourceTarget, "decisions")});
          return;
        }
      } catch (err) {
        operationFailed(err, { origin: view });
        return;
      }
      if (!isCurrent(view)) return;
    }
    setUploads((current) => current.map((item) => (item.id === id && item.status === "failed" ? { ...item, status: "waiting", loaded: 0, error: undefined } : item)));
    pumpUploads();
  }

  async function downloadSelected() {
    if (!selected || !mayRead || !allow("download" + selected.path, true)) return;
    try {
      if (await confirmDownload(view, "download", [selected]) && currentDownload(view)) {
        window.location.assign(Files.downloadURL(name, selected.path, ns));
      }
    } catch (error) {
      if (currentDownload(view)) operationFailed(error, { origin: view });
    }
  }

  return (
    <div className="flex h-full min-w-0 flex-col gap-3">
      <div className="flex min-w-0 shrink-0 flex-wrap items-center justify-between gap-3">
        <BreadcrumbsNav cwd={cwd} onNavigate={navigateTo} />
        <div className="flex min-w-0 max-w-full flex-wrap items-center gap-2">
          <Button
            variant="secondary"
            size="sm"
            isDisabled={!folderAccess("create", canControl)} onPress={() => setPrompt({ origin: view, action: "create" })}
          >
            <FilePlus className="h-4 w-4" /> {intl.formatMessage({ id: "web.routes.tabs.files.new_file", defaultMessage: "New file", description: "Files tab: button that opens the prompt to create a new file, and the title of that prompt dialog; keep it short" })}</Button>
          <Button
            variant="secondary"
            size="sm"
            isDisabled={!folderAccess("mkdir", canControl)} onPress={() => setPrompt({ origin: view, action: "mkdir" })}
          >
            <FolderPlus className="h-4 w-4" /> {intl.formatMessage({ id: "web.routes.tabs.files.new_folder", defaultMessage: "New folder", description: "Files tab: button that opens the prompt to create a new folder, and the title of that prompt dialog; keep it short" })}</Button>
          <Button
            variant="secondary"
            size="sm"
            onPress={() => uploadInputRef.current?.click()}
            isDisabled={!folderAccess("upload", canControl) || filesStarting || uploadRunning}
          >
            <Upload className="h-4 w-4" /> {intl.formatMessage({ id: "web.routes.tabs.files.upload", defaultMessage: "Upload", description: "Files tab: button that uploads a file to the current folder; shows a spinner while the upload runs; keep it short" })}</Button>
          <input
            ref={uploadInputRef}
            type="file"
            multiple
            className="hidden"
            onChange={onUploadPicked}
            data-testid="files-upload-input"
          />
          <Button
            isIconOnly
            variant="ghost"
            size="sm"
            aria-label={intl.formatMessage({ id: "web.routes.tabs.files.refresh", defaultMessage: "Refresh", description: "Files tab: icon-only button that reloads the file list; read by screen readers; keep it short" })}
            isDisabled={!mayList}
            onPress={() => {
              void refetch();
              void qc.invalidateQueries({queryKey: resourceKey(resourceTarget, "directory-review")});
            }}
          >
            <RefreshCw className={cn("h-4 w-4", isFetching && "animate-spin")} />
          </Button>
        </div>
      </div>

      {errorText && <ErrorBanner err={errorText} onDismiss={() => setOpError(null)} />}
      {loadedFile?.error && mayWrite && <ErrorBanner err={fileError(loadedFile.error)} />}
      {mayList && listError && !filesStarting && <ErrorBanner err={projected ? fileError(listError) : listError} />}
      {checked.length > 0 && (
        <div className="flex min-w-0 shrink-0 flex-wrap items-center gap-2">
          <span>{intl.formatMessage({ id: "web.routes.tabs.files.selected_count", defaultMessage: "{count} selected", description: "Number of checked file paths." }, { count: checked.length })}</span>
          <Button size="sm" isDisabled={!selectedRoots.every(e=>allowSelection("archiveDownload",e,true)) || archiveMutation.isPending} onPress={() => archiveMutation.mutate({ origin: view, roots: selectedRoots })}>{intl.formatMessage({ id: "web.routes.tabs.files.download_zip", defaultMessage: "Download ZIP", description: "Download the selected paths as one ZIP archive." })}</Button>
          <Button size="sm" isDisabled={!canArchive || archiveMutation.isPending} onPress={() => setPrompt({ origin: view, action: "archive" })}>{intl.formatMessage({ id: "web.routes.tabs.files.create_zip", defaultMessage: "Create ZIP", description: "Create a ZIP of the selected files on the server." })}</Button>
          <Button size="sm" variant="danger" isDisabled={!selectedRoots.every(e=>allowSelection("delete",e,canControl)) || deleteMutation.isPending} onPress={() => setConfirmDelete(selectedRoots)}>{intl.formatMessage({ id: "web.routes.tabs.files.delete_selected", defaultMessage: "Delete selected", description: "Delete all selected files and folders." })}</Button>
        </div>
      )}

      {drafts.paths().length > 0 && <nav aria-label={intl.formatMessage({ id: "web.routes.tabs.files.open_files", defaultMessage: "Open files", description: "Accessible name for the open file tabs." })} className="flex shrink-0 gap-1 overflow-x-auto border-b border-divider">
        {drafts.paths().filter(p=>allow("read"+p,true)).map((p) => <div key={p} className="flex items-center">
          <button type="button" aria-current={p === selectedPath ? "page" : undefined} className="px-2 py-1 text-xs aria-current:bg-default-100" onClick={() => selectFile({path: p})}>{p}{drafts.get(p)?.text !== drafts.get(p)?.saved && <Circle aria-hidden="true" className="ml-1 inline size-2 fill-current" />}</button>
          <button type="button" className="pr-2" aria-label={intl.formatMessage({ id: "web.routes.tabs.files.close_file", defaultMessage: "Close {path}", description: "Close a file tab after saving its edits." }, {path: p})} onClick={() => void closeFile(p)}><X aria-hidden="true" className="size-3" /></button>
        </div>)}
      </nav>}
      {filesStarting ? (
        <div className="flex min-h-64 flex-1 overflow-hidden rounded-lg border border-divider bg-surface md:min-h-0">
          <FilesStarting intl={intl} onRetry={() => void refetch()} />
        </div>
      ) : (
      <div className="flex min-h-64 flex-1 overflow-hidden rounded-lg border border-divider bg-surface md:min-h-0">
        <aside
          className={cn(
            "w-full shrink-0 flex-col border-r border-divider md:flex md:w-72",
            isFolder ? "flex" : "hidden",
          )}
        >
          <div className="max-h-24 overflow-y-auto wrap-anywhere border-b border-divider bg-background px-3 py-2 font-mono text-xs text-default-500">
            {cwd}
          </div>
          <ul className="flex-1 overflow-auto">
            {cwd !== ROOT && (
              <li
                className="flex cursor-pointer items-center gap-2 px-3 py-1.5 text-sm text-default-500 hover:bg-default-100"
                onClick={() => navigateTo(parentOf(cwd))}
              >
                <Folder className="h-3 w-3" /> {intl.formatMessage({ id: "web.routes.tabs.files.parent_directory", defaultMessage: "..", description: "Files: row that opens the parent folder of the current folder" })}
              </li>
            )}
            {entries?.length === 0 && (
              <li className="px-3 py-4 text-center text-xs text-default-500">{intl.formatMessage({ id: "web.routes.tabs.files.empty_folder", defaultMessage: "Empty folder", description: "Files tab: text shown in the file list when the current folder has no entries" })}</li>
            )}
            <FileTreeRows entries={entries ?? []} target={resourceTarget} checked={checked} active={selectedPath}
              formatError={projected ? fileError : undefined}
              canControl={canControl} reviewedDelete={path => reviewed("delete", path)} onToggle={toggleEntry} onOpen={(entry) => entry.dir ? navigateTo(entry.path) : selectFile(entry)}
              onDelete={(entry) => setConfirmDelete([entry])} />
          </ul>
        </aside>

        <main
          className={cn(
            "min-w-0 flex-1 flex-col overflow-y-auto md:flex",
            isFolder ? "hidden" : "flex",
          )}
        >
          <div className="flex items-center border-b border-divider bg-background px-2 py-1.5 md:hidden">
            <Button
              isIconOnly
              variant="ghost"
              size="sm"
              onPress={() => navigateTo(cwd)}
              aria-label={intl.formatMessage({ id: "web.routes.tabs.files.back_to_files", defaultMessage: "Back to files", description: "Files tab: icon-only button that returns from a file view to the file tree; read by screen readers" })}
              className="text-default-500"
            >
              <ChevronLeft className="h-4 w-4" />
            </Button>
            <span className="text-xs text-default-500 ml-1">{intl.formatMessage({ id: "web.routes.tabs.files.files", defaultMessage: "Files", description: "Files tab: label beside the back button in the file pane header, naming the files area" })}</span>
          </div>
          {selected && !selected.dir && mayRead ? (
            <>
              <div className="flex shrink-0 flex-wrap items-center justify-between gap-2 border-b border-divider bg-background px-4 py-2">
                <div className="flex min-w-0 max-w-full items-center gap-2 text-sm">
                  <FileIcon className="h-4 w-4 shrink-0 text-primary" />
                  <span className="min-w-0 wrap-anywhere font-medium text-foreground">{selected.name}</span>
                  {dirty && (
                    <span className="text-xs text-warning">{intl.formatMessage({ id: "web.routes.tabs.files.modified", defaultMessage: "· modified", description: "Files tab: warning marker shown beside the open file name when it has unsaved edits" })}</span>
                  )}
                </div>
                <div className="flex min-w-0 max-w-full flex-wrap items-center gap-2">
                  <Button
                    variant="secondary"
                    size="sm"
                    isDisabled={!allow("download"+selected.path,true)}
                    onPress={downloadSelected}
                  >
                    <Download className="h-3 w-3" /> {intl.formatMessage({ id: "web.routes.tabs.files.download", defaultMessage: "Download", description: "Files tab: button that downloads the selected file to the user's computer; keep it short" })}</Button>
                  <Button
                    variant="danger"
                    size="sm"
                    isDisabled={!allow("delete"+selected.path,canControl)} onPress={() => setConfirmDelete([{...selected, size: 0}])}
                  >
                    <Trash2 className="h-3 w-3" /> {intl.formatMessage({ id: "web.routes.tabs.files.delete", defaultMessage: "Delete", description: "Files tab: red button that deletes the selected file or folder, and the confirm button of the delete dialog; keep it short" })}</Button>
                  <Button
                    size="sm"
                    isDisabled={!mayWrite || !dirty || !!loadedFile?.pending || loadedFile?.deleting}
                    onPress={() => { if (mayWrite) void drafts.save(selected.path); }}
                    variant="primary"
                  >
                    {loadedFile?.pending ? (
                      <Loader2 className="h-3 w-3 animate-spin" />
                    ) : (
                      <Save className="h-3 w-3" />
                    )} {intl.formatMessage({ id: "web.routes.tabs.files.save", defaultMessage: "Save", description: "Files tab: button that saves edits to the open file; shows a spinner while saving; keep it short" })}</Button>
                </div>
              </div>
              <div className="min-h-32 flex-1 bg-background md:min-h-0">
                {loadError?.origin === view && !loadedFile ? (
                  <div className="grid h-full place-items-center text-sm text-danger">
                    {fileError(loadError.error)}
                  </div>
                ) : serverContent === null ? (
                  <div className="grid h-full place-items-center text-sm text-default-500">
                    <Loader2 className="h-4 w-4 animate-spin" />
                  </div>
                ) : (
                  <Editor
                    key={selected.path}
                    theme="vs-dark"
                    language={guessLang(selected.name)}
                    path={`file:///workspace/${encodeURIComponent(selected.name)}?editor=${encodeURIComponent(editorId)}&path=${encodeURIComponent(selected.path)}`}
                    saveViewState={false}
                    onMount={startFileLanguageService}
                    value={editorValue}
                    onChange={(v) => { if (mayWrite) drafts.edit(selected.path, v ?? ""); }}
                    options={{
                      readOnly: !mayWrite || loadedFile?.deleting,
                      minimap: { enabled: false },
                      fontFamily: "JetBrains Mono",
                    }}
                  />
                )}
              </div>
            </>
          ) : (
            <div className="grid h-full place-items-center text-sm text-default-500">{intl.formatMessage({ id: "web.routes.tabs.files.select_a_file_to_edit", defaultMessage: "Select a file to edit.", description: "Files tab: empty-state text in the editor pane shown when no file is selected" })}</div>
          )}
        </main>
      </div>
      )}

      {uploads.length > 0 && (
        <UploadTray
          items={uploads}
          intl={intl}
          onCancel={cancelUpload}
          onCancelAll={cancelAllUploads}
          onRetry={retryUpload}
          canRetry={canRetry}
        />
      )}

      {confirmDelete && confirmDelete.every(item=>allowSelection("delete",item,canControl)) && (
        <ConfirmDialog
          open={!!confirmDelete}
          onOpenChange={(open) => !open && setConfirmDelete(null)}
          title={confirmDelete.length > 1 ? intl.formatMessage({ id: "web.routes.tabs.files.delete_many_title", defaultMessage: "Delete {count} items?", description: "Confirmation to delete multiple selected paths." }, { count: confirmDelete.length }) : intl.formatMessage({ id: "web.routes.tabs.files.delete_entry_title", defaultMessage: "Delete {name}?", description: "Files: title of the confirm dialog for deleting a file or folder; {name} is the file or folder name" }, { name: confirmDelete[0].name })}
          description={
            confirmDelete.some((entry) => entry.dir) || confirmDelete.length > 1
              ? intl.formatMessage({ id: "web.routes.tabs.files.delete_folder_body", defaultMessage: "This permanently removes the folder and everything inside it from the server's data volume. This action cannot be undone.", description: "Files: body of the confirm dialog for deleting a folder" })
              : intl.formatMessage({ id: "web.routes.tabs.files.delete_file_body", defaultMessage: "This permanently removes the file from the server's data volume. This action cannot be undone.", description: "Files: body of the confirm dialog for deleting a file" })
          }
          destructive
          confirmLabel={intl.formatMessage({ id: "web.routes.tabs.files.delete", defaultMessage: "Delete", description: "Files tab: red button that deletes the selected file or folder, and the confirm button of the delete dialog; keep it short" })}
          busy={deleteMutation.isPending}
          onConfirm={() => deleteMutation.mutate(confirmDelete)}
        />
      )}

      <NamePromptDialog open={openPrompt === "archive"} onOpenChange={closePrompt}
        title={intl.formatMessage({ id: "web.routes.tabs.files.create_zip", defaultMessage: "Create ZIP", description: "Create a ZIP of the selected files on the server." })}
        label={intl.formatMessage({ id: "web.routes.tabs.files.zip_name", defaultMessage: "Archive filename (.zip)", description: "Label for the name of a ZIP to save on the server." })}
        confirmLabel={intl.formatMessage({ id: "web.routes.tabs.files.create", defaultMessage: "Create", description: "Files tab: confirm button of the new file and new folder prompts that creates the item; keep it short" })}
        target={resourceTarget} destination={cwd} operation="create" legacyWrite={canControl}
        canSubmit={canArchive} busy={archiveMutation.isPending} onSubmit={(dest) => archiveMutation.mutate({ origin: view, roots: selectedRoots, dest })} />
      <NamePromptDialog
        open={openPrompt === "mkdir"}
        onOpenChange={closePrompt}
        title={intl.formatMessage({ id: "web.routes.tabs.files.new_folder", defaultMessage: "New folder", description: "Files tab: button that opens the prompt to create a new folder, and the title of that prompt dialog; keep it short" })}
        label={intl.formatMessage({ id: "web.routes.tabs.files.folder_name", defaultMessage: "Folder name", description: "Files tab: field label for the name of a new folder in the new folder prompt" })}
        placeholder={intl.formatMessage({ id: "web.routes.tabs.files.my_folder", defaultMessage: "my-folder", description: "Files tab: example placeholder in the new folder name field; an example name, not a default" })}
        confirmLabel={intl.formatMessage({ id: "web.routes.tabs.files.create", defaultMessage: "Create", description: "Files tab: confirm button of the new file and new folder prompts that creates the item; keep it short" })}
        busy={mkdirMutation.isPending}
        target={resourceTarget} destination={cwd} operation="mkdir" legacyWrite={canControl}
        onSubmit={(value) => mkdirMutation.mutate({ origin: view, value })}
      />
      <NamePromptDialog
        open={openPrompt === "create"}
        onOpenChange={closePrompt}
        title={intl.formatMessage({ id: "web.routes.tabs.files.new_file", defaultMessage: "New file", description: "Files tab: button that opens the prompt to create a new file, and the title of that prompt dialog; keep it short" })}
        label={intl.formatMessage({ id: "web.routes.tabs.files.file_name", defaultMessage: "File name", description: "Files tab: field label for the name of a new file in the new file prompt" })}
        placeholder={intl.formatMessage({ id: "web.routes.tabs.files.config_yaml", defaultMessage: "config.yaml", description: "Files tab: example placeholder in the new file name field; an example name, not a default" })}
        confirmLabel={intl.formatMessage({ id: "web.routes.tabs.files.create", defaultMessage: "Create", description: "Files tab: confirm button of the new file and new folder prompts that creates the item; keep it short" })}
        busy={newFileMutation.isPending}
        target={resourceTarget} destination={cwd} operation="create" legacyWrite={canControl}
        onSubmit={(value) => newFileMutation.mutate({ origin: view, value })}
      />
    </div>
  );
}

function BreadcrumbsNav({
  cwd,
  onNavigate,
}: {
  cwd: string;
  onNavigate: (p: string) => void;
}): ReactNode {
  const intl = useOptionalIntl();
  const segments = cwd === ROOT ? [] : cwd.split("/").filter(Boolean);
  return (
    <div className="flex min-w-0 max-w-full flex-wrap items-center gap-0.5 rounded-lg border border-divider bg-background px-3 py-1.5">
      <button
        type="button"
        className="text-default-500 hover:text-foreground text-xs font-mono"
        onClick={() => onNavigate(ROOT)}
      >
        {intl.formatMessage({ id: "web.routes.tabs.files.root_crumb", defaultMessage: "/", description: "Files: breadcrumb button that jumps to the server data root, shown as a slash" })}
      </button>
      {segments.map((seg, i) => {
        const path = "/" + segments.slice(0, i + 1).join("/");
        const isLast = i === segments.length - 1;
        return (
          <span key={path} className="flex min-w-0 max-w-full items-center gap-0.5">
            <button
              type="button"
              className={cn(
                "min-w-0 wrap-anywhere text-left text-xs font-mono hover:text-foreground",
                isLast
                  ? "font-medium text-foreground"
                  : "text-default-500",
              )}
              onClick={() => onNavigate(path)}
            >
              {seg}
            </button>
            {!isLast && <span className="text-default-500">{intl.formatMessage({ id: "web.routes.tabs.files.path_separator", defaultMessage: "/", description: "Files: slash drawn between breadcrumb segments" })}</span>}
          </span>
        );
      })}
    </div>
  );
}

interface NamePromptProps {
  canSubmit?: boolean;
  target: ResourceTarget;
  destination:string;
  operation:"mkdir"|"create";
  legacyWrite:boolean;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  label: string;
  placeholder?: string;
  confirmLabel: string;
  busy?: boolean;
  onSubmit: (value: string) => void;
}

function NamePromptDialog({
  canSubmit = true,
  target, destination, operation, legacyWrite,
  open,
  onOpenChange,
  title,
  label,
  placeholder,
  confirmLabel,
  busy,
  onSubmit,
}: NamePromptProps) {
  const intl = useOptionalIntl();
  const inputId = useId();
  const [value, setValue] = useState("");
  // Clear the input whenever the dialog transitions to open. Adjusted
  // directly during render (not in an effect), gated on the previous
  // `open` value tracked in state.
  const [prevOpen, setPrevOpen] = useState(open);
  if (open !== prevOpen) {
    setPrevOpen(open);
    if (open) setValue("");
  }
  const trimmed = value.trim();
  // Reject empty, slashes, and dot-only names — keeps the prompt aligned with
  // what the agent's resolve() will accept anyway, so users get instant feedback.
  const valid = trimmed.length > 0 && !trimmed.includes("/") && trimmed !== "." && trimmed !== "..";
  // Explain a rejected name instead of only disabling Create (design oMuyw).
  const showError = trimmed.length > 0 && !valid;
  const grant = useServerActionDecisions(target, open && valid ? {destination:fileRequest(operation,joinPath(destination,trimmed),"new")} : {});
  const mayCreate = canSubmit && valid && grant("destination",legacyWrite);
  return (
    <ModalBackdrop
      isOpen={open} onOpenChange={next => { if (!busy) onOpenChange(next); }}
      isDismissable={!busy} isKeyboardDismissDisabled={busy}
    >
      <ModalContainer>
        <ModalDialog>
          <ModalHeader><ModalHeading>{title}</ModalHeading></ModalHeader>
          <ModalBody>
            <form
              onSubmit={(e) => {
                e.preventDefault();
                if (mayCreate && !busy) onSubmit(trimmed);
              }}
              className="space-y-4"
            >
              <div>
                <label htmlFor={inputId} className="block pb-2 text-xs text-default-500">{label}</label>
                <Input
                  id={inputId}
                  autoFocus
                  disabled={busy}
                  value={value}
                  placeholder={placeholder}
                  onChange={(e) => setValue(e.target.value)}
                  spellCheck={false}
                  aria-invalid={showError || undefined}
                  aria-describedby={showError ? "name-prompt-error" : undefined}
                  className={cn(showError && "border-danger")}
                />
                {showError && (
                  <p id="name-prompt-error" className="pt-1 text-xs text-danger">{intl.formatMessage({ id: "web.routes.tabs.files.names_can_t_contain_or_be_or", defaultMessage: "Names can't contain \"/\" or be \".\" or \"..\".", description: "Files tab: validation error under a file or folder name field when the name contains a slash or is a single or double dot" })}</p>
                )}
              </div>
            </form>
          </ModalBody>
          <ModalFooter>
            <Button
              variant="ghost"
              onPress={() => onOpenChange(false)}
              isDisabled={busy}
            >{intl.formatMessage({ id: "web.routes.tabs.files.cancel", defaultMessage: "Cancel", description: "Files tab: button in the name prompt dialog that closes it without creating anything; keep it short" })}</Button>
            <Button
              variant="primary"
              isDisabled={!mayCreate || busy}
              onPress={() => {
                if (mayCreate && !busy) onSubmit(trimmed);
              }}
            >
              {busy ? intl.formatMessage({ id: "web.routes.tabs.files.working", defaultMessage: "Working…", description: "Files: label of the dialog submit button while the request is running" }) : confirmLabel}
            </Button>
          </ModalFooter>
        </ModalDialog>
      </ModalContainer>
    </ModalBackdrop>
  );
}

function joinPath(dir: string, name: string): string {
  if (dir === ROOT) return ROOT + name;
  return dir.replace(/\/$/, "") + "/" + name;
}

function parentOf(p: string): string {
  if (p === ROOT || p === "") return ROOT;
  const trimmed = p.replace(/\/$/, "");
  const idx = trimmed.lastIndexOf("/");
  return idx <= 0 ? ROOT : trimmed.slice(0, idx);
}

function guessLang(name: string): string {
  if (name.endsWith(".yaml") || name.endsWith(".yml")) return "yaml";
  if (name.endsWith(".json")) return "json";
  if (name.endsWith(".properties")) return "ini";
  if (name.endsWith(".toml")) return "toml";
  if (name.endsWith(".sh")) return "shell";
  if (/\.(?:[cm]?js|jsx)$/i.test(name)) return "javascript";
  if (/\.(?:[cm]?ts|tsx)$/i.test(name)) return "typescript";
  if (name.endsWith(".md")) return "markdown";
  return "plaintext";
}
