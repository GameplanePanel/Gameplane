import { afterEach, describe, expect, it, vi } from "vitest";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import { focusManager, onlineManager, QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { http, HttpResponse } from "msw";
import { server } from "@/test/server";
import { makeClient } from "@/test/render";
import { ResourceTargetProvider } from "@/lib/resourceTarget";
import userEvent from "@testing-library/user-event";
import { BackupDetailDrawer } from "@/components/backups/BackupDetailDrawer";
import { makeBackup, makeDestination, makeSchedule } from "@/test/factories";
import { fixtureActions } from "@/test/serverActions";
import { BackupsTab } from "./Backups";

import type { PropsWithChildren, ReactElement } from "react";

// Keep the same QueryClient mounted when permissions change via rerender.
function renderWithQuery(ui: ReactElement, { client = makeClient() }: { client?: QueryClient } = {}) {
  const wrapper = ({ children }: PropsWithChildren) => <QueryClientProvider client={client}>{children}</QueryClientProvider>;
  return { client, ...render(ui, { wrapper }) };
}

const readPermissions = ["backups:read", "schedules:read", "destinations:read"];
const createPermissions = [...readPermissions,"backups:write","destinations:manage"];

function view(permissions:string[],cluster="east",namespace="games",projected=true) {
  const actions = fixtureActions(key=>permissions.includes("*") || permissions.includes(key),false);
  const target = {cluster,namespace,name:"alpha",uid:[cluster,namespace,"alpha"].join("/")};
  server.use(http.post("/servers/alpha/access/preview",async({request})=>{
    const body = await request.json() as {expectedUid:string;requests:{action:string}[]};
    expect(body.expectedUid).toBe(target.uid);
    return HttpResponse.json(body.requests.map(({action})=>({status:actions.includes(action)?"permitted":"denied"})));
  }));
  return <ResourceTargetProvider target={target} access={{canWrite:false,canControl:false,canConsole:false,
    availableActions:projected ? actions : undefined,canDelete:false,isOwner:false,isCollaborator:false,permissions}}>
    <BackupsTab name="alpha" ns={namespace} />
  </ResourceTargetProvider>;
}

afterEach(() => {
  vi.useRealTimers();
  focusManager.setFocused(undefined);
  onlineManager.setOnline(true);
});

describe("BackupsTab scoped read access", () => {
  it("edits a standalone schedule in its cluster and preserves the latest untouched fields", async () => {
    const schedule = makeSchedule({
      accessTarget:{name:"alpha",uid:"west/other-games/alpha"},
      metadata: { name: "nightly", namespace: "other-games", uid: "schedule-1" },
      spec: { serverRef: { name: "alpha" }, schedule: "0 1 * * *", strategy: "volume-snapshot", retention: { keepDaily: 4 },
        suspend:true,quiesce:false,concurrencyPolicy:"Forbid",startingDeadlineSeconds:75 },
    });
    const latest = { ...schedule, metadata: { ...schedule.metadata, resourceVersion: "27" },
      status:{...schedule.status,lastSuccessfulTime:"2026-05-09T01:00:00Z"} };
    let saved: unknown;
    const requests: URL[] = [];
    server.use(
      http.get("/schedules", () => HttpResponse.json({ items: [schedule] })),
      http.get("/schedules/nightly", ({ request }) => {
        requests.push(new URL(request.url));
        return HttpResponse.json(latest);
      }),
      http.put("/schedules/nightly", async ({ request }) => {
        requests.push(new URL(request.url));
        expect(request.headers.get("X-Gameplane-Server-UID")).toBe("west/other-games/alpha");
        saved = await request.json();
        return HttpResponse.json(latest);
      }),
    );
    renderWithQuery(view(["backups:read", "backups:write", "schedules:read", "schedules:write"], "west", "other-games"));
    await userEvent.click(await screen.findByRole("button", { name: /^edit$/i }));
    const cron = screen.getByDisplayValue("0 1 * * *");
    expect(screen.getByLabelText("Daily")).toHaveValue(4);
    expect(screen.queryByLabelText("Destination")).not.toBeInTheDocument();
    await userEvent.clear(cron);
    await userEvent.type(cron, "0 2 * * *");
    const save = screen.getByRole("button",{name:/save changes/i});
    await waitFor(()=>expect(save).toBeEnabled());
    await userEvent.click(save);
    await waitFor(() => expect(saved).toEqual({ metadata:latest.metadata,status:latest.status,spec: { ...latest.spec, schedule: "0 2 * * *" } }));
    expect(requests.map(url => [url.searchParams.get("cluster"), url.searchParams.get("namespace")])).toEqual([
      ["west", "other-games"], ["west", "other-games"],
    ]);
  });

  it("requires confirmation and schedule write permission to delete in the server's cluster", async () => {
    let removed = false;
    let deleted: URL | undefined;
    server.use(
      http.get("/schedules", () => HttpResponse.json({ items: removed ? [] : [makeSchedule({ accessTarget:{name:"alpha",uid:"east/games/alpha"},metadata: { name: "alpha-daily", namespace: "games", uid: "schedule-1", resourceVersion: "27" } })] })),
      http.delete("/schedules/alpha-daily", ({ request }) => {
        deleted = new URL(request.url);
        removed = true;
        return new HttpResponse(null, { status: 204 });
      }),
    );
    const { rerender } = renderWithQuery(view(["schedules:read"]));
    expect(await screen.findByText("alpha-daily")).toBeVisible();
    expect(screen.queryByRole("button", { name: /^delete$/i })).toBeNull();
    expect(screen.queryByRole("button", { name: /^edit$/i })).toBeNull();
    rerender(view(["schedules:read", "schedules:write"]));
    await userEvent.click(await screen.findByRole("button", { name: /^delete$/i }));
    const dialog = within(await screen.findByRole("alertdialog"));
    expect(dialog.getByRole("button", { name: /^delete$/i })).toBeDisabled();
    await userEvent.type(dialog.getByRole("textbox"), "alpha-daily");
    await userEvent.click(dialog.getByRole("button", { name: /^delete$/i }));
    expect(await screen.findByText("No schedules yet.")).toBeInTheDocument();
    expect(deleted?.searchParams.get("cluster")).toBe("east");
    expect(deleted?.searchParams.get("namespace")).toBe("games");
    expect(deleted?.searchParams.get("expectedUID")).toBe("schedule-1");
    expect(deleted?.searchParams.get("expectedResourceVersion")).toBe("27");
  });

  it("requires a new confirmation after another writer changes the schedule", async () => {
    let version = "10";
    const versions: (string | null)[] = [];
    server.use(
      http.get("/schedules", () => HttpResponse.json({ items: [
        makeSchedule({ accessTarget:{name:"alpha",uid:"east/games/alpha"},metadata: { name: "alpha-daily",namespace:"games", uid: "schedule-1", resourceVersion: version } }),
      ] })),
      http.delete("/schedules/alpha-daily", ({ request }) => {
        const confirmed = new URL(request.url).searchParams.get("expectedResourceVersion");
        versions.push(confirmed);
        return confirmed === version ? new HttpResponse(null, { status: 204 }) : HttpResponse.text("conflict, retry", { status: 409 });
      }),
    );
    renderWithQuery(view(["schedules:read", "schedules:write"]));
    await userEvent.click(await screen.findByRole("button", { name: /^delete$/i }));
    const dialog = within(await screen.findByRole("alertdialog"));
    await userEvent.type(dialog.getByRole("textbox"), "alpha-daily");
    version = "11";
    await userEvent.click(dialog.getByRole("button", { name: /^delete$/i }));
    expect(await screen.findByText(/Review the current schedule before deleting/)).toBeInTheDocument();
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
    await userEvent.click(await screen.findByRole("button", { name: /^delete$/i }));
    const fresh = within(await screen.findByRole("alertdialog"));
    expect(fresh.getByRole("button", { name: /^delete$/i })).toBeDisabled();
    await userEvent.type(fresh.getByRole("textbox"), "alpha-daily");
    await userEvent.click(fresh.getByRole("button", { name: /^delete$/i }));
    await waitFor(() => expect(versions).toEqual(["10", "11"]));
  });

  it("does not request any protected lists without their permissions", async () => {
    const requests: string[] = [];
    for (const path of ["backups", "schedules", "restores", "backup-destinations", "servers/alpha/access/recovery-options"]) {
      server.use(http.get(`/${path}`, () => {
        requests.push(path);
        return HttpResponse.json({ items: [] });
      }));
    }
    const { client } = renderWithQuery(view(["servers:read"]));
    expect(screen.getByText("You do not have permission to view backups in this cluster and namespace.")).toBeInTheDocument();
    expect(screen.getByText("You do not have permission to view schedules in this cluster and namespace.")).toBeInTheDocument();
    expect(screen.getByText("You do not have permission to view restores in this cluster and namespace.")).toBeInTheDocument();
    expect(screen.queryByRole("button",{name:"New schedule"})).toBeNull();
    expect(screen.queryByTitle(/No backup destination configured/)).not.toBeInTheDocument();
    await act(() => client.invalidateQueries());
    expect(requests).toEqual([]);
    expect(screen.queryByRole("button", { name: /Back up now/i })).toBeNull();
  });

  it("fails closed on a legacy permission wildcard without an action projection",async()=>{
    const requests:string[]=[];
    for(const path of ["backups","schedules","restores","servers/alpha/access/recovery-options"]){
      server.use(http.get("/"+path,()=>{requests.push(path);return HttpResponse.json({items:[]});}));
    }
    const {client}=renderWithQuery(view(["*"],"east","games",false));
    await act(()=>client.invalidateQueries());
    expect(requests).toEqual([]);
    expect(screen.queryByRole("button",{name:/New schedule|Back up now|Upload backup/})).toBeNull();
  });

  it("keeps a schedule draft through unrelated action updates and forgets it on withdrawal",async()=>{
    const initial = [...createPermissions,"schedules:write"];
    const {rerender}=renderWithQuery(view(initial));
    await userEvent.click(await screen.findByRole("button",{name:"New schedule"}));
    const cron = screen.getByLabelText("Schedule (cron)");
    await userEvent.clear(cron);
    await userEvent.type(cron,"0 17 * * *");
    rerender(view([...initial,"servers:console"]));
    expect(screen.getByLabelText("Schedule (cron)")).toBe(cron);
    expect(cron).toHaveValue("0 17 * * *");
    rerender(view(readPermissions));
    expect(screen.queryByLabelText("Schedule (cron)")).toBeNull();
    rerender(view(initial));
    expect(await screen.findByRole("button",{name:"New schedule"})).toBeEnabled();
    expect(screen.queryByLabelText("Schedule (cron)")).toBeNull();
  });

  it("uses the schedule permission independently and keeps the exact resource scope", async () => {
    const requests: URL[] = [];
    server.use(http.get("/schedules", ({ request }) => {
      requests.push(new URL(request.url));
      return HttpResponse.json({ items: [] });
    }));
    renderWithQuery(view(["schedules:read"], "west", "other-games"));
    expect(await screen.findByText("No schedules yet.")).toBeInTheDocument();
    expect(requests).toHaveLength(1);
    expect(requests[0].searchParams.get("cluster")).toBe("west");
    expect(requests[0].searchParams.get("namespace")).toBe("other-games");
    expect(screen.queryByText("You do not have permission to view schedules in this cluster and namespace.")).not.toBeInTheDocument();
    expect(screen.getByText("You do not have permission to view restores in this cluster and namespace.")).toBeInTheDocument();
  });

  it.each([
    ["backups", 401], ["backups", 403],
    ["schedules", 401], ["schedules", 403],
    ["restores", 401], ["restores", 403],
    ["backup-destinations", 401], ["backup-destinations", 403],
  ] as const)("stops automatic requests after %s returns %i until access changes", async (kind, status) => {
    let requests = 0;
    let denied = true;
    const path = kind === "backup-destinations" ? "/servers/alpha/access/recovery-options" : "/"+kind;
    server.use(http.get(path, () => {
      requests++;
      return denied ? HttpResponse.text("Forbidden", { status }) : HttpResponse.json(kind === "backup-destinations" ? [] : { items: [] });
    }));
    const rendered = renderWithQuery(view(createPermissions), { client: new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 300000 } } }) });
    const message = `You do not have permission to view ${kind === "backup-destinations" ? "backup destinations" : kind} in this cluster and namespace.`;
    expect(await screen.findByText(message)).toBeInTheDocument();
    expect(requests).toBe(1);
    vi.useFakeTimers();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(16000);
      focusManager.setFocused(false);
      focusManager.setFocused(true);
      onlineManager.setOnline(false);
      onlineManager.setOnline(true);
      // Action previews use a short timer to coalesce reads for this UID.
      const invalidation = rendered.client.invalidateQueries();
      await vi.advanceTimersByTimeAsync(1000);
      await invalidation;
    });
    vi.useRealTimers();
    rendered.rerender(view([...createPermissions]));
    expect(requests).toBe(1);
    rendered.rerender(view([]));
    expect(requests).toBe(1);
    denied = false;
    rendered.rerender(view([...createPermissions]));
    await waitFor(() => expect(requests).toBe(2));
    await waitFor(() => expect(screen.queryByText(message)).not.toBeInTheDocument());
  });

  it("hides a previously available destination after its authorization fails", async () => {
    let denied = false;
    let requests = 0;
    server.use(http.get("/servers/alpha/access/recovery-options", () => {
      requests++;
      return denied ? HttpResponse.text("Forbidden", { status: 403 }) : HttpResponse.json([makeDestination()]);
    }));
    const { client } = renderWithQuery(view([...readPermissions, "backups:write"]));
    const button = await screen.findByRole("button", { name: /Back up now/i });
    await waitFor(() => expect(button).toBeEnabled());
    denied = true;
    await act(() => client.invalidateQueries({ queryKey: ["resource", "east", "games", "collection", "backup-destinations"] }));
    await waitFor(() => expect(button).toBeDisabled());
    expect(screen.getByText("You do not have permission to view backup destinations in this cluster and namespace.")).toBeInTheDocument();
    expect(screen.queryByTitle(/No backup destination configured/)).not.toBeInTheDocument();
    expect(requests).toBe(2);
    await act(() => client.invalidateQueries({ queryKey: ["resource", "east", "games", "collection", "backup-destinations"] }));
    expect(requests).toBe(2);
  });

  it("closes an open details drawer when backup access is revoked", async () => {
    let detailRequests = 0;
    server.use(http.get("/backups/alpha-2026-05-07", () => {
      detailRequests++;
      return HttpResponse.json(makeBackup({metadata:{name:"alpha-2026-05-07",namespace:"games"}, accessTarget:{name:"alpha",uid:"east/games/alpha"}}));
    }));
    const rendered = renderWithQuery(view(readPermissions));
    await userEvent.click(await screen.findByText("alpha-2026-05-07"));
    expect(await screen.findByText("Snapshot ID")).toBeInTheDocument();
    expect(detailRequests).toBe(1);
    rendered.rerender(view([]));
    await waitFor(() => expect(screen.queryByText("Snapshot ID")).not.toBeInTheDocument());
    vi.useFakeTimers();
    await act(async () => { await vi.advanceTimersByTimeAsync(12000); });
    expect(detailRequests).toBe(1);
  });

  it("stops a details drawer's own denied polling and hides its cached data", async () => {
    let denied = false;
    let requests = 0;
    server.use(http.get("/backups/private", () => {
      requests++;
      return denied ? HttpResponse.text("Forbidden", { status: 403 }) : HttpResponse.json(makeBackup({metadata:{name:"private"},status: { phase: "Succeeded", snapshotID: "private-snapshot-value" } }));
    }));
    const drawer = (permissions: string[]) => <BackupDetailDrawer name="private" permissions={permissions} onClose={() => {}} onRestore={() => {}} />;
    const { client, rerender } = renderWithQuery(drawer(["*"]), { client: new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 300000 } } }) });
    expect(await screen.findByText("private-snapshot-value")).toBeInTheDocument();
    denied = true;
    await act(() => client.invalidateQueries());
    expect(await screen.findByText("Forbidden")).toBeInTheDocument();
    expect(screen.queryByText("private-snapshot-value")).not.toBeInTheDocument();
    vi.useFakeTimers();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(12000);
      await client.invalidateQueries();
    });
    expect(requests).toBe(2);
    vi.useRealTimers();
    rerender(drawer([]));
    denied = false;
    rerender(drawer(["*"]));
    expect(await screen.findByText("private-snapshot-value")).toBeInTheDocument();
    expect(requests).toBe(3);
  });

  it("recovers a standalone drawer after access is restored while it is unmounted", async () => {
    let denied = true;
    let requests = 0;
    server.use(http.get("/backups/reopened", () => {
      requests++;
      return denied ? HttpResponse.text("Forbidden", { status: 403 }) : HttpResponse.json(makeBackup({metadata:{name:"reopened"},status: { phase: "Succeeded", snapshotID: "restored-snapshot" } }));
    }));
    const drawer = <BackupDetailDrawer name="reopened" permissions={["*"]} onClose={() => {}} onRestore={() => {}} />;
    const { client, rerender } = renderWithQuery(drawer, { client: new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 300000 } } }) });
    expect(await screen.findByText("Forbidden")).toBeInTheDocument();
    expect(requests).toBe(1);
    rerender(<></>);
    denied = false;
    rerender(drawer);
    expect(await screen.findByText("restored-snapshot")).toBeInTheDocument();
    expect(requests).toBe(2);
    denied = true;
    await act(() => client.invalidateQueries());
    expect(await screen.findByText("Forbidden")).toBeInTheDocument();
    await act(() => client.invalidateQueries());
    expect(requests).toBe(3);
  });

  it("shows the destination configuration hint only after a successful empty response", async () => {
    let resolve!: () => void;
    const pending = new Promise<void>((done) => { resolve = done; });
    server.use(http.get("/servers/alpha/access/recovery-options", async () => {
      await pending;
      return HttpResponse.json([]);
    }));
    renderWithQuery(view(createPermissions));
    expect(screen.queryByTitle(/No backup destination configured/)).not.toBeInTheDocument();
    resolve();
    expect(await screen.findByTitle(/No backup destination configured/)).toBeInTheDocument();
  });

  it("shows a failed destination lookup without claiming configuration is empty", async () => {
    const lookup = vi.fn(() => HttpResponse.text("Destination lookup failed", { status: 500 }));
    server.use(http.get("/servers/alpha/access/recovery-options", lookup));
    renderWithQuery(view(createPermissions), { client: new QueryClient({ defaultOptions: { queries: { retryDelay: 0 } } }) });
    expect(await screen.findByText("Destination lookup failed")).toBeInTheDocument();
    expect(lookup).toHaveBeenCalledTimes(4);
    expect(screen.queryByTitle(/No backup destination configured/)).not.toBeInTheDocument();
  });

  it("hides cached backup rows when access is revoked", async () => {
    let requests = 0;
    server.use(http.get("/backups", () => {
      requests++;
      return HttpResponse.json({ items: [makeBackup({ accessTarget:{name:"alpha",uid:"east/games/alpha"},metadata: { name: "private-backup",namespace:"games" }, spec: { serverRef: { name: "alpha" } } })] });
    }));
    const rendered = renderWithQuery(view(readPermissions));
    expect(await screen.findByText("private-backup")).toBeInTheDocument();
    rendered.rerender(view(["schedules:read"]));
    expect(screen.queryByText("private-backup")).not.toBeInTheDocument();
    await act(() => rendered.client.invalidateQueries());
    expect(requests).toBe(1);
  });
});
