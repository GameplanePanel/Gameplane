import { QueryClient } from "@tanstack/react-query";
import { describe, it, expect, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { makeBackup } from "@/test/factories";
import { ResourceTargetProvider } from "@/lib/resourceTarget";
import type { ActionRequest } from "@/lib/useServerActionDecisions";
import { BackupDetailDrawer } from "./BackupDetailDrawer";

describe("BackupDetailDrawer", () => {
  it.each([
    { policy: "legacy/default primary", volumePolicy: undefined },
    { policy: "explicit primary-only", volumePolicy: "primary-only" as const },
  ])("shows captured and excluded claims for $policy independently of copy success", async ({ volumePolicy }) => {
    server.use(http.get("/backups/coverage", () => HttpResponse.json(makeBackup({
      metadata: { name: "coverage" },
      status: {
        phase: "Succeeded", snapshotID: "copy",
        conditions: [{ type: "Consistency", status: "False", reason: "UnsupportedRawCopy", message: "The game does not support quiesce." }],
        captureManifest: { state: "Recorded", volumePolicy, recordedAt: "2026-10-21T12:00:00Z", volumes: [
          { claimName: "game-data", claimUID: "world-uid", mountPaths: ["/world"], included: true, classification: "data", reason: "PrimaryDataClaim" },
          { claimName: "game-extra-data", mountPaths: ["/extra-data"], included: false, classification: "data", reason: "NotCovered" },
          { claimName: "game-extra-install", mountPaths: ["/serverfiles"], included: false, classification: "rebuildable", reason: "NotCovered" },
          { claimName: "game-mods", mountPaths: ["/world/mods"], included: false, classification: "unclassified", reason: "NotCovered" },
        ] },
      },
    }))));
    renderWithQuery(<BackupDetailDrawer permissions={["*"]} name="coverage" onClose={() => {}} onRestore={() => {}} />);
    expect(await screen.findByText("The game does not support quiesce.")).toBeInTheDocument();
    expect(screen.getByText("Included claims are copied at the recorded archive roots. Primary-only backups exclude extra data volumes and separate mod claims. Rebuildable volumes are excluded. Check recovery prerequisites before restarting.")).toBeInTheDocument();
    expect(screen.getByText("game-data")).toBeInTheDocument();
    expect(screen.getByText("game-extra-data")).toBeInTheDocument();
    expect(screen.getByText("/world/mods")).toBeInTheDocument();
    expect(screen.getAllByText("Not covered")).toHaveLength(3);
    expect(screen.getByText("Rebuildable")).toBeInTheDocument();
  });

  it("shows named archive roots and the saved prerequisites for missing and intact excluded claims", async () => {
    server.use(http.get("/backups/recovery", () => HttpResponse.json(makeBackup({
      metadata: { name: "recovery" },
      status: { phase: "Succeeded", snapshotID: "snapshot", captureManifest: {
        state: "Recorded", formatVersion: 2, volumePolicy: "all-data", volumes: [
          { claimName: "world", claimUID: "world-uid", logicalName: "primary", snapshotRoot: "/volumes/primary", included: true, classification: "data", reason: "IncludedData" },
          { claimName: "missing-install", included: false, classification: "rebuildable", reason: "RebuildRequired", recoveryPrerequisite: "Missing install files must be reconstructed from the module." },
          { claimName: "intact-cache", claimUID: "cache-uid", included: false, classification: "rebuildable", reason: "RebuildRequired", recoveryPrerequisite: "Keep compatible existing cache content; reconstruct only if needed." },
        ],
      } },
    }))));
    renderWithQuery(<BackupDetailDrawer permissions={["*"]} name="recovery" onClose={() => {}} onRestore={() => {}} />);
    expect(await screen.findByText("/volumes/primary")).toBeInTheDocument();
    expect(screen.getByText("Missing install files must be reconstructed from the module.")).toBeInTheDocument();
    expect(screen.getByText("Keep compatible existing cache content; reconstruct only if needed.")).toBeInTheDocument();
    expect(screen.getAllByText("Not covered")).toHaveLength(2);
    expect(screen.queryByText(/must be reconstructed before recovery can run/)).not.toBeInTheDocument();
  });

  it("shows legacy coverage as unknown without inventing a current layout", async () => {
    server.use(http.get("/backups/legacy", () => HttpResponse.json(makeBackup({ metadata: { name: "legacy" }, status: { phase: "Succeeded" } }))));
    renderWithQuery(<BackupDetailDrawer permissions={["*"]} name="legacy" onClose={() => {}} onRestore={() => {}} />);
    expect(await screen.findByText(/Capture-time volume metadata is unavailable/)).toBeInTheDocument();
    expect(screen.queryByText("Included")).not.toBeInTheDocument();
  });

  it("does not render content when name is null", () => {
    renderWithQuery(<BackupDetailDrawer permissions={["*"]} name={null} onClose={() => {}} onRestore={() => {}} />);
    expect(screen.queryByText(/Backup details/i)).not.toBeInTheDocument();
  });

  it("names the drawer and dismisses it with Escape without a hidden trigger", async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();
    server.use(
      http.get("/backups/alpha-1", () =>
        HttpResponse.json(makeBackup({ metadata: { name: "alpha-1" } })),
      ),
    );
    const warning = vi.spyOn(console, "warn");
    try {
      renderWithQuery(
        <BackupDetailDrawer permissions={["*"]} name="alpha-1" onClose={onClose} onRestore={() => {}} />,
      );
      await screen.findByText(/Backup details/i);
      expect(screen.getByRole("dialog", { name: /backup details/i })).toBeInTheDocument();
      expect(screen.getByRole("dialog", { name: /backup details/i })).toHaveAccessibleDescription("alpha-1");
      await user.keyboard("{Escape}");
      expect(onClose).toHaveBeenCalledOnce();
      expect(warning.mock.calls.flat().map(String).join(" ")).not.toContain("without a pressable child");
    } finally {
      warning.mockRestore();
    }
  });

  it("renders details when open", async () => {
    server.use(
      http.get("/backups/alpha-1", () =>
        HttpResponse.json(
          makeBackup({
            metadata: { name: "alpha-1" },
            status: {
              phase: "Succeeded",
              snapshotID: "abc123",
              completionTime: "2026-05-07T03:00:00Z",
              size: "120 MiB",
            },
          }),
        ),
      ),
    );
    renderWithQuery(
      <BackupDetailDrawer permissions={["*"]} name="alpha-1" onClose={() => {}} onRestore={() => {}} />,
    );
    expect(await screen.findByText(/Backup details/i)).toBeInTheDocument();
    await waitFor(() => expect(screen.getByText("Succeeded")).toBeInTheDocument());
  });

  it("shows the data size and the volume-size label for older backups", async () => {
    server.use(
      http.get("/backups/alpha-1", () =>
        HttpResponse.json(
          makeBackup({
            metadata: { name: "alpha-1" },
            status: { phase: "Succeeded", snapshotID: "abc123", size: "200Gi", dataSize: "15032385536" },
          }),
        ),
      ),
      http.get("/backups/alpha-old", () =>
        HttpResponse.json(
          makeBackup({
            metadata: { name: "alpha-old" },
            spec: { serverRef: { name: "alpha" }, strategy: "volume-snapshot" },
            status: { phase: "Succeeded", snapshotID: "abc123", size: "200Gi" },
          }),
        ),
      ),
    );
    const { unmount } = renderWithQuery(
      <BackupDetailDrawer permissions={["*"]} name="alpha-1" onClose={() => {}} onRestore={() => {}} />,
    );
    expect(await screen.findByText("14 GB")).toBeInTheDocument();
    expect(screen.queryByText("volume size")).not.toBeInTheDocument();
    unmount();
    renderWithQuery(
      <BackupDetailDrawer permissions={["*"]} name="alpha-old" onClose={() => {}} onRestore={() => {}} />,
    );
    expect(await screen.findByText("volume size")).toBeInTheDocument();
    expect(screen.getByText("200Gi")).toBeInTheDocument();
  });

  it("Close button calls onClose", async () => {
    server.use(
      http.get("/backups/alpha-1", () =>
        HttpResponse.json(makeBackup({ metadata: { name: "alpha-1" } })),
      ),
    );
    const onClose = vi.fn();
    renderWithQuery(
      <BackupDetailDrawer permissions={["*"]} name="alpha-1" onClose={onClose} onRestore={() => {}} />,
    );
    await screen.findByText(/Backup details/i);
    await userEvent.click(screen.getByRole("button", { name: /Dismiss/i }));
    expect(onClose).toHaveBeenCalled();
  });

  it("renders an error banner on fetch failure", async () => {
    const handler = vi.fn(() => HttpResponse.text("not found", { status: 404 }));
    server.use(http.get("/backups/x", handler));
    const client = new QueryClient({ defaultOptions: { queries: { retryDelay: 0, gcTime: 0 } } });
    renderWithQuery(<BackupDetailDrawer permissions={["*"]} name="x" onClose={() => {}} onRestore={() => {}} />, { client });
    await screen.findByText(/Backup details/i);
    await waitFor(() => expect(screen.getByText(/not found/)).toBeInTheDocument());
    expect(handler).toHaveBeenCalledTimes(4);
  });

  it("never uses a broad legacy permission as a mutation or download grant", async () => {
    renderWithQuery(<BackupDetailDrawer permissions={["*"]} name="alpha-1" onClose={()=>{}} onRestore={()=>{}} onDownload={()=>{}} />);
    await screen.findByText("Snapshot ID");
    expect(screen.queryByRole("button",{name:/restore|delete|download/i})).toBeNull();
  });

  it.each([404, 409])("hides a previously readable backup immediately on a UID-bound %i", async (status) => {
    const target = { cluster:"local", namespace:"gameplane-games", name:"alpha-1", uid:"alpha-1-uid" };
    const source = { name:"alpha", uid:"local/gameplane-games/alpha" };
    server.use(http.get("/backups/alpha-1", () => HttpResponse.json(makeBackup({metadata: target}))));
    const client = new QueryClient({ defaultOptions: { queries: { retryDelay: 0, gcTime: 0 } } });
    renderWithQuery(
      <BackupDetailDrawer source={source} target={target} name="alpha-1" onClose={()=>{}} onRestore={()=>{}} onDownload={()=>{}} />,
      { client },
    );
    expect(await screen.findByRole("button",{name:"Download"})).toBeEnabled();
    const denied = vi.fn(() => HttpResponse.text("backup unavailable", { status }));
    server.use(http.get("/backups/alpha-1", denied));
    await act(() => client.invalidateQueries({queryKey:["resource"]}));
    await waitFor(() => expect(screen.queryByText("Snapshot ID")).toBeNull());
    expect(screen.queryByRole("button", { name: /restore|delete|download/i })).toBeNull();
    expect(denied).toHaveBeenCalledOnce();
  });

  it("discards a replacement even with the same source, name, and permissions", async () => {
    const expected = {cluster:"local",namespace:"gameplane-games",name:"alpha-1",uid:"alpha-1-uid"};
    const source = {name:"alpha",uid:"local/gameplane-games/alpha"};
    let uid = expected.uid;
    server.use(http.get("/backups/alpha-1",()=>HttpResponse.json(makeBackup({metadata:{name:"alpha-1",uid}}))));
    const {client} = renderWithQuery(<BackupDetailDrawer source={source} target={expected} name="alpha-1" onClose={()=>{}} onRestore={()=>{}} onDownload={()=>{}} />);
    expect(await screen.findByRole("button",{name:"Download"})).toBeEnabled();
    uid = "replacement";
    await act(()=>client.invalidateQueries({queryKey:["resource"]}));
    await waitFor(()=>expect(screen.queryByText("Snapshot ID")).toBeNull());
    expect(screen.queryByRole("button",{name:/restore|delete|download/i})).toBeNull();
  });

  it("calls onRestore when Restore button clicked", async () => {
    const onRestore = vi.fn();
    server.use(
      http.get("/backups/alpha-1", () =>
        HttpResponse.json(
          makeBackup({
            metadata: { name: "alpha-1" },
            status: {
              phase: "Succeeded",
              snapshotID: "abc123",
            },
          }),
        ),
      ),
    );
    renderWithQuery(
      <BackupDetailDrawer target={{cluster:"local",namespace:"gameplane-games",name:"alpha-1",uid:"alpha-1-uid"}} source={{name:"alpha",uid:"local/gameplane-games/alpha"}} restoreEligible name="alpha-1" onClose={() => {}} onRestore={onRestore} />,
    );
    const restoreBtn = await screen.findByRole("button", { name: /^Restore$/i });
    await userEvent.click(restoreBtn);
    await waitFor(() => {
      expect(onRestore).toHaveBeenCalled();
    });
  });

  it("disables Restore button when backup is not Succeeded or missing snapshotID", async () => {
    server.use(
      http.get("/backups/alpha-1", () =>
        HttpResponse.json(
          makeBackup({
            metadata: { name: "alpha-1" },
            status: {
              phase: "Running",
              snapshotID: "abc123",
            },
          }),
        ),
      ),
    );
    renderWithQuery(
      <BackupDetailDrawer target={{cluster:"local",namespace:"gameplane-games",name:"alpha-1",uid:"alpha-1-uid"}} source={{name:"alpha",uid:"local/gameplane-games/alpha"}} restoreEligible name="alpha-1" onClose={() => {}} onRestore={() => {}} />,
    );
    const restoreBtn = await screen.findByRole("button", { name: /^Restore$/i });
    expect(restoreBtn).toBeDisabled();
  });

  it("disables Restore button when snapshotID is missing", async () => {
    server.use(
      http.get("/backups/alpha-1", () =>
        HttpResponse.json(
          makeBackup({
            metadata: { name: "alpha-1" },
            status: {
              phase: "Succeeded",
            },
          }),
        ),
      ),
    );
    renderWithQuery(
      <BackupDetailDrawer target={{cluster:"local",namespace:"gameplane-games",name:"alpha-1",uid:"alpha-1-uid"}} source={{name:"alpha",uid:"local/gameplane-games/alpha"}} restoreEligible name="alpha-1" onClose={() => {}} onRestore={() => {}} />,
    );
    const restoreBtn = await screen.findByRole("button", { name: /^Restore$/i });
    expect(restoreBtn).toBeDisabled();
  });

  it("deletes a backup", async () => {
    const deleteHandler = vi.fn(({request}:{request:Request}) => {
      const params = new URL(request.url).searchParams;
      expect(Object.fromEntries(params)).toEqual({namespace:"gameplane-games",expectedUID:"alpha-1-uid",expectedResourceVersion:"1"});
      return HttpResponse.json({});
    });
    const onClose = vi.fn();
    server.use(
      http.get("/backups/alpha-1", () =>
        HttpResponse.json(makeBackup({ metadata: { name: "alpha-1" } })),
      ),
      http.delete("/backups/alpha-1", deleteHandler),
    );
    renderWithQuery(
      <BackupDetailDrawer target={{cluster:"local",namespace:"gameplane-games",name:"alpha-1",uid:"alpha-1-uid"}} source={{name:"alpha",uid:"local/gameplane-games/alpha"}} restoreEligible name="alpha-1" onClose={onClose} onRestore={() => {}} />,
    );
    await screen.findByText(/Backup details/i);
    const deleteBtn = await screen.findByRole("button", { name: /Delete/i });
    await userEvent.click(deleteBtn);
    expect(deleteHandler).not.toHaveBeenCalled();
    const confirm = await screen.findByRole("alertdialog");
    expect(confirm).toHaveTextContent("Delete backup alpha-1 in local / gameplane-games? This cannot be undone.");
    expect(confirm).toHaveAccessibleDescription(/Delete backup alpha-1 in local \/ gameplane-games/);
    expect(within(confirm).queryByRole("textbox")).toBeNull();
    await userEvent.click(within(confirm).getByRole("button",{name:"Delete"}));
    await waitFor(() => {
      expect(deleteHandler).toHaveBeenCalled();
      expect(onClose).toHaveBeenCalled();
    });
  });

  it.each(["resourceVersion","uid","denied"])("dismisses an open confirmation on changed %s",async field=>{
    const name = "nightly-" + "a".repeat(54);
    const target={cluster:"some-target",namespace:"games",name,uid:"backup-uid"};
    const source={name:"alpha",uid:"server-uid"};
    const remove = vi.fn(()=>new HttpResponse(null,{status:204}));
    let changed = false;
    server.use(http.get("/backups/"+name,()=>HttpResponse.json(makeBackup({accessTarget:source,
      metadata:{...target,resourceVersion:"4",...(changed ? {[field]:"new"} : {})}}))),
      http.post("/servers/alpha/access/preview",async ({request})=>{
        const {requests} = await request.json() as {requests:ActionRequest[]};
        return HttpResponse.json(requests.map(()=>({status:changed && field==="denied" ? "denied":"permitted"})));
      }), http.delete("/backups/"+name,remove));
    const {client} = renderWithQuery(<BackupDetailDrawer target={target} source={source} name={name} onClose={()=>{}} onRestore={()=>{}} />);
    await userEvent.click(await screen.findByRole("button",{name:"Delete"}));
    const confirm = await screen.findByRole("alertdialog");
    expect(confirm).toHaveTextContent("Delete backup "+name+" in some-target / games? This cannot be undone.");
    changed = true;
    await act(()=>client.invalidateQueries({queryKey:["resource"]}));
    await waitFor(()=>expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(remove).not.toHaveBeenCalled();
  });

  it("rechecks permission before sending delete and fails closed when the server refuses",async ()=>{
    let granted = true;
    const remove = vi.fn(()=>new HttpResponse(null,{status:204}));
    const target={cluster:"local",namespace:"gameplane-games",name:"alpha-1",uid:"alpha-1-uid"};
    const source={name:"alpha",uid:"local/gameplane-games/alpha"};
    server.use(http.post("/servers/alpha/access/preview",async ({request})=>{
      const {requests} = await request.json() as {requests:ActionRequest[]};
      return HttpResponse.json(requests.map(()=>({status:granted ? "permitted":"denied"})));
    }), http.delete("/backups/alpha-1",remove));
    renderWithQuery(<BackupDetailDrawer target={target} source={source} name="alpha-1" onClose={()=>{}} onRestore={()=>{}} />);
    await userEvent.click(await screen.findByRole("button",{name:"Delete"}));
    granted = false;
    await userEvent.click(within(await screen.findByRole("alertdialog")).getByRole("button",{name:"Delete"}));
    await waitFor(()=>expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(await screen.findByText("This change is unavailable for the selected server.")).toBeVisible();
    expect(remove).not.toHaveBeenCalled();
  });

  it("shows error when delete fails", async () => {
    server.use(
      http.get("/backups/alpha-1", () =>
        HttpResponse.json(makeBackup({ metadata: { name: "alpha-1" } })),
      ),
      http.delete("/backups/alpha-1", () =>
        HttpResponse.text("delete failed", { status: 500 }),
      ),
    );
    renderWithQuery(
      <BackupDetailDrawer target={{cluster:"local",namespace:"gameplane-games",name:"alpha-1",uid:"alpha-1-uid"}} source={{name:"alpha",uid:"local/gameplane-games/alpha"}} restoreEligible name="alpha-1" onClose={() => {}} onRestore={() => {}} />,
    );
    await screen.findByText(/Backup details/i);
    const deleteBtn = await screen.findByRole("button", { name: /Delete/i });
    await userEvent.click(deleteBtn);
    await userEvent.click(within(await screen.findByRole("alertdialog")).getByRole("button",{name:"Delete"}));
    await waitFor(() => {
      expect(screen.getByText(/delete failed/)).toBeInTheDocument();
    });
  });

  it("renders backup timestamps", async () => {
    server.use(
      http.get("/backups/alpha-1", () =>
        HttpResponse.json(
          makeBackup({
            metadata: { name: "alpha-1" },
            status: {
              phase: "Succeeded",
              startTime: "2026-05-07T01:00:00Z",
              completionTime: "2026-05-07T03:00:00Z",
            },
          }),
        ),
      ),
    );
    renderWithQuery(
      <BackupDetailDrawer permissions={["*"]} name="alpha-1" onClose={() => {}} onRestore={() => {}} />,
    );
    await screen.findByText(/Backup details/i);
    await waitFor(() => {
      expect(screen.getByText(/2026-05-07T01:00:00Z/)).toBeInTheDocument();
      expect(screen.getByText(/2026-05-07T03:00:00Z/)).toBeInTheDocument();
    });
  });

  it("offers Download for a finished restic backup and calls onDownload", async () => {
    const onDownload = vi.fn();
    server.use(http.get("/backups/alpha-1", () => HttpResponse.json(makeBackup({
      metadata: { name: "alpha-1" },
      status: { phase: "Succeeded", snapshotID: "abc123" },
    }))));
    renderWithQuery(<BackupDetailDrawer target={{cluster:"local",namespace:"gameplane-games",name:"alpha-1",uid:"alpha-1-uid"}} source={{name:"alpha",uid:"local/gameplane-games/alpha"}} restoreEligible name="alpha-1" onClose={() => {}} onRestore={() => {}} onDownload={onDownload} />);
    await userEvent.click(await screen.findByRole("button", { name: /^Download$/i }));
    expect(onDownload).toHaveBeenCalledWith(expect.objectContaining({ metadata: expect.objectContaining({ name: "alpha-1" }) }));
  });

  it.each([
    { permitted: true, permissions: [] },
    { permitted: false, permissions: ["backups:read"] },
  ])("uses the scoped download decision (permitted=$permitted) for the selected backup", async ({ permitted, permissions }) => {
    const target = { cluster: "east", namespace: "games", name: "alpha", uid: "server-uid" };
    const resource = { name: "alpha-1", uid: "backup-uid", generation: 2 };
    const preview = vi.fn();
    server.use(
      http.get("/backups/alpha-1", () => HttpResponse.json(makeBackup({ metadata:{...resource,namespace:target.namespace},accessTarget:{name:target.name,uid:target.uid} }))),
      http.post("/servers/alpha/access/preview", async ({ request }) => {
        const body = await request.json() as { expectedUid: string; requests: ActionRequest[] };
        preview(body);
        return HttpResponse.json(body.requests.map(r => ({
          status: r.action === "backups.delete" || (r.action === "backups.download" && permitted) ? "permitted" : "denied",
        })));
      }),
    );
    renderWithQuery(
      <ResourceTargetProvider target={target} access={{
        availableActions: ["backups.view"], permissions, canWrite: false, canControl: false,
        canConsole: false, canDelete: false, isOwner: false, isCollaborator: false,
      }}>
        <BackupDetailDrawer target={target} backupUid={resource.uid} name={resource.name} onClose={() => {}} onRestore={() => {}} onDownload={() => {}} />
      </ResourceTargetProvider>,
    );
    await waitFor(() => expect(screen.getByRole("button", { name: /^Delete$/i })).toBeEnabled());
    expect(preview).toHaveBeenCalledWith({
      expectedUid: target.uid,
      requests: expect.arrayContaining([{ action: "backups.download", operation: { transport: "HTTP", name: "GET /backups/{name}:download" }, resource }]),
    });
    expect(Boolean(screen.queryByRole("button", { name: /^Download$/i }))).toBe(permitted);
  });

  it("shows the snapshot note instead of Download for a volume snapshot backup", async () => {
    server.use(http.get("/backups/snap-1", () => HttpResponse.json(makeBackup({
      metadata: { name: "snap-1" },
      spec: { serverRef: { name: "alpha" }, strategy: "volume-snapshot" },
      status: { phase: "Succeeded", snapshotID: "snap" },
    }))));
    renderWithQuery(<BackupDetailDrawer permissions={["*"]} name="snap-1" onClose={() => {}} onRestore={() => {}} onDownload={() => {}} />);
    expect(await screen.findByText("Snapshot backups stay inside the storage system.")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^Download$/i })).not.toBeInTheDocument();
  });

  it("offers no Download for a backup that has not finished", async () => {
    server.use(http.get("/backups/alpha-1", () => HttpResponse.json(makeBackup({
      metadata: { name: "alpha-1" },
      status: { phase: "Running" },
    }))));
    renderWithQuery(<BackupDetailDrawer permissions={["*"]} name="alpha-1" onClose={() => {}} onRestore={() => {}} onDownload={() => {}} />);
    expect(await screen.findByText("alpha")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^Download$/i })).not.toBeInTheDocument();
    expect(screen.queryByText("Snapshot backups stay inside the storage system.")).not.toBeInTheDocument();
  });
});
