import type { ReactElement } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { server } from "@/test/server";
import { renderWithQuery as baseRenderWithQuery } from "@/test/render";
import { makeBackup, makeRestore } from "@/test/factories";
import { fixtureActions } from "@/test/serverActions";
import { ResourceTargetProvider } from "@/lib/resourceTarget";
import { DOWNLOAD_NOTE_MS } from "@/components/backups/DownloadStartedNote";
import { BackupsTab } from "./Backups";

function renderTab(permissions: string[], props: { cluster?: string; ns?: string } = {}): ReturnType<typeof baseRenderWithQuery> {
  const namespace = props.ns ?? "gameplane-games";
  const cluster = props.cluster ?? "local";
  const ui: ReactElement = (
    <ResourceTargetProvider
      target={{ cluster, name: "alpha", namespace, uid:[cluster,namespace,"alpha"].join("/") }}
      access={{ availableActions: fixtureActions(key => permissions.includes(key), false), canWrite: true, canControl: true, canConsole: true, canDelete: true, isOwner: true, isCollaborator: false, permissions }}
    >
      <BackupsTab name="alpha" ns={namespace} />
    </ResourceTargetProvider>
  );
  return baseRenderWithQuery(ui);
}

const READ = ["backups:read", "schedules:read", "destinations:read"];

// Records the links the dialog clicks instead of letting jsdom navigate.
function captureDownloads(): string[] {
  const clicked: string[] = [];
  vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (this: HTMLAnchorElement) {
    clicked.push(`${this.getAttribute("href")}|${this.hasAttribute("download")}`);
  });
  return clicked;
}

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe("BackupsTab download action", () => {
  it("downloads a restic backup as .tar.gz by default and shows the download notice", async () => {
    const clicked = captureDownloads();
    server.use(http.get("/backups", () => HttpResponse.json({ items: [makeBackup({ status: { phase: "Succeeded", snapshotID: "s1", size: "1434Mi" } })] })));
    renderTab(READ);
    await userEvent.click(await screen.findByRole("button", { name: /^download$/i }));
    const dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveTextContent("Download backup");
    expect(dialog).toHaveTextContent("alpha-2026-05-07 · alpha");
    expect(dialog).toHaveTextContent("This archive contains every server file");
    expect(dialog).toHaveTextContent("configs that may hold passwords");
    expect(dialog).toHaveTextContent("1.4 GB");
    expect(screen.getByRole("radio", { name: /^\.tar\.gz/ })).toBeChecked();
    await userEvent.click(within(dialog).getByRole("button", { name: /^download$/i }));
    expect(clicked).toEqual(["/backups/alpha-2026-05-07:download?format=tar.gz&expectedUID=alpha-2026-05-07-uid&namespace=gameplane-games|true"]);
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(await screen.findByText("Download started.")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: /^dismiss$/i }));
    await waitFor(() => expect(screen.queryByText("Download started.")).not.toBeInTheDocument());
  });

  it("downloads a .zip when chosen, with the cluster and namespace of the server", async () => {
    const clicked = captureDownloads();
    server.use(http.get("/backups", () => HttpResponse.json({ items: [makeBackup({ metadata:{name:"alpha-2026-05-07",namespace:"games"},accessTarget:{name:"alpha",uid:"east/games/alpha"}, status: { phase: "Succeeded", snapshotID: "s1" } })] })));
    renderTab(READ, { cluster: "east", ns: "games" });
    await userEvent.click(await screen.findByRole("button", { name: /^download$/i }));
    await userEvent.click(await screen.findByRole("radio", { name: /^\.zip/ }));
    expect(screen.getByRole("radio", { name: /^\.zip/ })).toBeChecked();
    await userEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: /^download$/i }));
    expect(clicked).toEqual(["/backups/alpha-2026-05-07:download?format=zip&expectedUID=alpha-2026-05-07-uid&namespace=games&cluster=east|true"]);
  });

  it("shows a dash for the estimated size when the backup has none", async () => {
    server.use(http.get("/backups", () => HttpResponse.json({ items: [makeBackup({ status: { phase: "Succeeded", snapshotID: "s1" } })] })));
    renderTab(READ);
    await userEvent.click(await screen.findByRole("button", { name: /^download$/i }));
    expect(await screen.findByText("Estimated size")).toBeInTheDocument();
    expect(screen.getByRole("dialog")).toHaveTextContent(/Estimated size\s*—/);
  });

  it("hides the download notice by itself after 30 seconds", async () => {
    captureDownloads();
    server.use(http.get("/backups", () => HttpResponse.json({ items: [makeBackup({ status: { phase: "Succeeded", snapshotID: "s1" } })] })));
    renderTab(READ);
    const timers = vi.spyOn(globalThis, "setTimeout");
    await userEvent.click(await screen.findByRole("button", { name: /^download$/i }));
    await userEvent.click(within(await screen.findByRole("dialog")).getByRole("button", { name: /^download$/i }));
    expect(await screen.findByText("Download started.")).toBeInTheDocument();
    const handoff = timers.mock.calls.find(([, delay]) => delay === DOWNLOAD_NOTE_MS);
    expect(handoff).toBeDefined();
    act(() => { (handoff?.[0] as () => void)(); });
    await waitFor(() => expect(screen.queryByText("Download started.")).not.toBeInTheDocument());
  });

  it("starts over with the default format when the dialog is opened again", async () => {
    captureDownloads();
    server.use(http.get("/backups", () => HttpResponse.json({ items: [makeBackup({ status: { phase: "Succeeded", snapshotID: "s1" } })] })));
    renderTab(READ);
    await userEvent.click(await screen.findByRole("button", { name: /^download$/i }));
    await userEvent.click(await screen.findByRole("radio", { name: /^\.zip/ }));
    await userEvent.click(screen.getByRole("button", { name: /^cancel$/i }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    await userEvent.click(screen.getByRole("button", { name: /^download$/i }));
    expect(await screen.findByRole("radio", { name: /^\.tar\.gz/ })).toBeChecked();
  });

  it("offers no download for a volume-snapshot backup and explains why", async () => {
    server.use(http.get("/backups", () => HttpResponse.json({ items: [makeBackup({ spec: { serverRef: { name: "alpha" }, strategy: "volume-snapshot" } })] })));
    renderTab(READ);
    expect(await screen.findByText("alpha-2026-05-07")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^download$/i })).not.toBeInTheDocument();
    expect(screen.getByTitle("Snapshot backups stay inside the storage system.")).toHaveTextContent("—");
  });

  it("offers no download before the backup finished or recorded its snapshot", async () => {
    server.use(http.get("/backups", () => HttpResponse.json({ items: [
      makeBackup({ metadata: { name: "pending-1" }, status: { phase: "Running" } }),
      makeBackup({ metadata: { name: "awaiting-1" }, status: { phase: "Succeeded" } }),
    ] })));
    renderTab(READ);
    expect(await screen.findByText("pending-1")).toBeInTheDocument();
    expect(screen.getByText("awaiting-1")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^download$/i })).not.toBeInTheDocument();
  });

  it("withdraws the open dialog when a same-named backup is replaced", async () => {
    const clicked = captureDownloads();
    let uid = "original";
    server.use(http.get("/backups", () => HttpResponse.json({items:[makeBackup({metadata:{name:"nightly",uid}})]})));
    const {client} = renderTab(READ);
    await userEvent.click(await screen.findByRole("button", {name:"Download"}));
    await screen.findByRole("dialog");
    uid = "new";
    await act(() => client.invalidateQueries({queryKey:["resource","local","gameplane-games","collection","backups"]}));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(clicked).toEqual([]);
  });

  it("removes row and dialog controls after an explicit denial", async () => {
    const clicked = captureDownloads();
    let grant = true;
    server.use(http.post("/servers/alpha/access/preview",async ({request})=>{
      const {requests} = await request.json() as {requests:{action:string}[]};
      return HttpResponse.json(requests.map(r=>({status:grant && r.action==="backups.download" ? "permitted":"denied"})));
    }));
    const {client} = renderTab(READ);
    await userEvent.click(await screen.findByRole("button", {name:"Download"}));
    await screen.findByRole("dialog");
    grant = false;
    await act(() => client.invalidateQueries({queryKey:["resource","local","gameplane-games","alpha","local/gameplane-games/alpha","decisions"]}));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(screen.queryByRole("button",{name:"Download"})).toBeNull();
    expect(clicked).toEqual([]);
  });

  it("lists an upload restore by its file name", async () => {
    server.use(http.get("/restores", () => HttpResponse.json({ items: [makeRestore({
      metadata: { name: "restore-up-1" },
      spec: { serverRef: { name: "alpha" }, upload: { fileName: "survival.tar.gz", format: "tar.gz", declaredBytes: 10 } },
    })] })));
    renderTab(READ);
    expect(await screen.findByText("survival.tar.gz")).toBeInTheDocument();
  });
});
