import { beforeEach, describe, it, expect, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { server } from "@/test/server";
import { makeClient, renderWithQuery as renderForm } from "@/test/render";
import { makeSchedule } from "@/test/factories";
import { type ReactElement } from "react";
import { resourceKey, ResourceTargetProvider } from "@/lib/resourceTarget";
import type { ActionRequest } from "@/lib/useServerActionDecisions";
import type { BackupSchedule } from "@/types";
import { ScheduleForm } from "./ScheduleForm";

const target = {cluster:"west",namespace:"games",name:"alpha",uid:"server-1"};
const actions = ["schedules.view","schedules.create","schedules.edit","schedules.retarget","schedules.retention","backups.create"];
const access = {canWrite:false,canControl:false,canConsole:false,canDelete:false,isOwner:false,isCollaborator:false};
function renderWithQuery(form:ReactElement, availableActions = actions) {
  return renderForm(<ResourceTargetProvider target={target} access={{...access,availableActions}}>{form}</ResourceTargetProvider>);
}

function editableSchedule(over:Partial<BackupSchedule> = {}):BackupSchedule {
  const schedule = makeSchedule(over);
  return {...schedule, accessTarget:{name:target.name,uid:target.uid}, metadata:{uid:"schedule-uid", generation:1,resourceVersion:"1", ...schedule.metadata, namespace:"games"}};
}

function preview(permit:(r:ActionRequest)=>boolean) {
  return http.post("/servers/alpha/access/preview", async ({request})=>{
    const {expectedUid,requests} = await request.json() as {expectedUid:string; requests:ActionRequest[]};
    expect(expectedUid).toBe(target.uid);
    return HttpResponse.json(requests.map(r=>({status:permit(r) ? "permitted" : "denied"})));
  });
}

async function chooseCSI() {
  const type = screen.getByRole("button",{name:/Backup type/i});
  await waitFor(()=>expect(type).toBeEnabled());
  await userEvent.click(type);
  await userEvent.click(await screen.findByRole("option",{name:/Volume snapshot \(CSI\)/i}));
}

describe("ScheduleForm", () => {
  beforeEach(() => {
    server.use(
      preview(()=>true),
      http.get("/servers/alpha/access/recovery-options",()=>HttpResponse.json([{name:"default",uid:"default-1"}])),
      http.get("/servers/alpha/access",()=>HttpResponse.json({...access,availableActions:actions,target})),
    );
  });
  it.each([{availableActions:undefined},{availableActions:[]},{availableActions:["schedules.view"]}])("does not grant forms from a broad legacy key (%j)", ({availableActions}) => {
    renderForm(<ResourceTargetProvider target={target} access={{...access,availableActions,permissions:["*"]}}>
      <ScheduleForm serverName="alpha" onClose={()=>{}} />
    </ResourceTargetProvider>);
    expect(screen.queryByRole("button",{name:"Create schedule"})).toBeNull();
  });

  it.each([
    {serverManaged:true},
    {metadata:{name:"nightly",ownerReferences:[{kind:"GameServer",name:"alpha",uid:target.uid,controller:false}]}},
  ])("never offers direct edits to an owned schedule %j", override => {
    renderWithQuery(<ScheduleForm existing={editableSchedule(override)} serverName="alpha" onClose={()=>{}} />);
    expect(screen.queryByRole("button",{name:"Save changes"})).toBeNull();
  });

  it("keeps an omitted recipient hidden on a permitted cron edit and locks the destination key", async () => {
    const existing = editableSchedule();
    let updated:unknown;
    server.use(
      http.get("/schedules/alpha-daily",()=>HttpResponse.json(existing)),
      http.put("/schedules/alpha-daily",async({request})=>{
        expect(request.headers.has("X-Gameplane-Destination-UID")).toBe(false);
        updated = await request.json();
        return HttpResponse.json(existing);
      }),
    );
    renderWithQuery(<ScheduleForm existing={existing} serverName="alpha" onClose={()=>{}} />,
      ["schedules.view","schedules.edit","backups.create"]);
    expect(screen.getByLabelText(/Repo secret/i)).toBeDisabled();
    const cron = screen.getByDisplayValue(existing.spec.schedule);
    await waitFor(()=>expect(cron).toBeEnabled());
    await userEvent.clear(cron);
    await userEvent.type(cron,"0 7 * * *");
    const save = screen.getByRole("button",{name:"Save changes"});
    await waitFor(()=>expect(save).toBeEnabled());
    await userEvent.click(save);
    await waitFor(()=>expect(updated).toBeDefined());
    expect(updated).toMatchObject({spec:{...existing.spec,schedule:"0 7 * * *"}});
    expect(updated).not.toHaveProperty("spec.repoRef");
    expect(updated).not.toHaveProperty("accessTarget");
  });

  it("omits the destructive default when an actual creation preview rejects retention", async () => {
    let body:unknown;
    server.use(
      preview(r => r.action === "schedules.create" && !(r.value as BackupSchedule).spec.retention),
      http.post("/schedules",async({request})=>{
        body = await request.json();
        return HttpResponse.json({});
      }),
    );
    renderWithQuery(<ScheduleForm serverName="alpha" onClose={()=>{}} />);
    const create = screen.getByRole("button",{name:"Create schedule"});
    await waitFor(()=>expect(create).toBeEnabled());
    expect(screen.getByLabelText("Keep last")).toBeDisabled();
    await userEvent.click(create);
    await waitFor(()=>expect(body).toBeDefined());
    expect(body).not.toHaveProperty("spec.retention");
  });

  it("holds the reviewed destination UID through refresh instead of adopting a same-name replacement", async () => {
    let uid = "old";
    server.use(http.get("/servers/alpha/access/recovery-options",()=>HttpResponse.json([{name:"default",uid}])));
    const {client} = renderWithQuery(<ScheduleForm serverName="alpha" onClose={()=>{}} />);
    const create = screen.getByRole("button",{name:"Create schedule"});
    await waitFor(()=>expect(create).toBeEnabled());
    uid = "new";
    await act(()=>client.invalidateQueries());
    await waitFor(()=>expect(create).toBeDisabled());
    expect(screen.getByLabelText("Keep last")).toHaveValue(7);
  });

  it("requires all affected operations of a mixed edit", async () => {
    const existing = editableSchedule();
    server.use(preview(r=>r.action !== "schedules.retention" ||
      (r.value as BackupSchedule).spec.schedule === existing.spec.schedule));
    renderWithQuery(<ScheduleForm existing={existing} serverName="alpha" onClose={()=>{}} />);
    const cron = screen.getByDisplayValue(existing.spec.schedule);
    const keep = screen.getByLabelText("Keep last");
    await waitFor(()=>expect(keep).toBeEnabled());
    await userEvent.clear(keep);
    await userEvent.type(keep,"9");
    const save = screen.getByRole("button",{name:"Save changes"});
    await waitFor(()=>expect(save).toBeEnabled());
    await userEvent.clear(cron);
    await userEvent.type(cron,"0 7 * * *");
    expect(await screen.findByText("This change is unavailable for the selected server.")).toBeVisible();
    expect(save).toBeDisabled();
  });
  it.each([
    { powerPolicy: "stop-copy-restart" as const },
    { volumePolicy: "all-data" as const },
  ])("explains why CSI is unavailable with %o", async (policy) => {
    const schedule = editableSchedule();
    schedule.spec = { ...schedule.spec, ...policy, repoRef: { name: "default", key: "repo" } };
    renderWithQuery(<ScheduleForm existing={schedule} serverName="alpha" permissions={["*"]} onClose={() => {}} />);
    expect(screen.getByText(/Volume snapshots require preserving server power/)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: /Backup type/i }));
    expect(await screen.findByRole("option", { name: /Volume snapshot \(CSI\)/i })).toHaveAttribute("aria-disabled", "true");
  });

  it("preserves a restic-only policy added while a switch to CSI is pending", async () => {
    const schedule = editableSchedule();
    schedule.spec.repoRef = { name: "default", key: "repo" };
    const latest = { ...schedule, spec: { ...schedule.spec, volumePolicy: "all-data" } };
    const writes = vi.fn();
    server.use(
      http.get("/schedules/alpha-daily", () => HttpResponse.json(latest)),
      http.put("/schedules/alpha-daily", () => { writes(); return HttpResponse.json(latest); }),
    );
    renderWithQuery(<ScheduleForm existing={schedule} serverName="alpha" permissions={["*"]} onClose={() => {}} />);
    await userEvent.click(screen.getByRole("button", { name: /Backup type/i }));
    await userEvent.click(await screen.findByRole("option", { name: /Volume snapshot \(CSI\)/i }));
    await waitFor(()=>expect(screen.getByRole("button",{name:"Save changes"})).toBeEnabled());
    await userEvent.click(screen.getByRole("button", { name: "Save changes" }));
    expect(await screen.findByText(/This schedule changed/)).toBeInTheDocument();
    expect(writes).not.toHaveBeenCalled();
  });

  it.each([
    ["replacement", "after", "0 3 * * *"],
    ["concurrent cron change", "before", "0 6 * * *"],
  ])("keeps the editor open after a %s", async (_case, uid, schedule) => {
    const original = editableSchedule({
      metadata: { name: "nightly", uid: "before" },
      spec: { serverRef: { name: "alpha" }, strategy: "volume-snapshot", schedule: "0 3 * * *" },
    });
    const latest = { ...original, metadata: { ...original.metadata, uid }, spec: { ...original.spec, schedule } };
    const writes = vi.fn();
    const close = vi.fn();
    server.use(
      http.get("/schedules/nightly", () => HttpResponse.json(latest)),
      http.put("/schedules/nightly", () => { writes(); return HttpResponse.json(latest); }),
    );
    renderWithQuery(<ScheduleForm existing={original} serverName="alpha" permissions={["schedules:write"]} onClose={close} />);
    const cron = screen.getByDisplayValue("0 3 * * *");
    await waitFor(()=>expect(cron).toBeEnabled());
    await userEvent.clear(cron);
    await userEvent.type(cron, "0 5 * * *");
    const save = screen.getByRole("button", { name: /Save changes/ });
    await waitFor(()=>expect(save).toBeEnabled());
    await userEvent.click(save);
    expect(await screen.findByText(/This schedule changed/)).toBeInTheDocument();
    expect(writes).not.toHaveBeenCalled();
    expect(close).not.toHaveBeenCalled();
  });

  it("keeps an existing custom repository and clears the last retention bucket when edited", async () => {
    const existing = editableSchedule({
      metadata: { name: "custom", namespace: "games", uid: "schedule-1" },
      spec: { serverRef: { name: "alpha" }, schedule: "0 11 * * *", repoRef: { name: "private-repo", key: "custom-key" }, retention: { keepWeekly: 2 } },
    });
    let updated: unknown;
    const close = vi.fn();
    server.use(
      http.get("/servers/alpha/access/recovery-options",()=>HttpResponse.json([{name:"private-repo",uid:"private-uid"}])),
      http.get("/schedules/custom", () => HttpResponse.json(existing)),
      http.put("/schedules/custom", async ({ request }) => {
        expect(request.headers.get("X-Gameplane-Destination-UID")).toBe("private-uid");
        expect(request.headers.get("X-Gameplane-Server-UID")).toBe(target.uid);
        updated = await request.json();
        return HttpResponse.json(existing);
      }),
    );
    renderWithQuery(<ScheduleForm existing={existing} serverName="alpha" permissions={["schedules:read", "schedules:write"]} onClose={close} />);
    expect(screen.getByDisplayValue("custom-key")).toBeInTheDocument();
    expect(screen.getByLabelText("Weekly")).toHaveValue(2);
    await waitFor(()=>expect(screen.getByLabelText("Weekly")).toBeEnabled());
    await userEvent.clear(screen.getByLabelText("Weekly"));
    await waitFor(()=>expect(screen.getByRole("button",{name:/Save changes/})).toBeEnabled());
    await userEvent.click(screen.getByRole("button", { name: /Save changes/ }));
    await waitFor(() => expect(close).toHaveBeenCalledOnce());
    expect(updated).toEqual({ metadata: existing.metadata, spec: { serverRef: existing.spec.serverRef, schedule: existing.spec.schedule, repoRef: existing.spec.repoRef }, status: existing.status });
  });

  it("does not query destinations when only schedule write access is granted", async () => {
    let requests = 0;
    server.use(http.get("/backup-destinations", () => {
      requests++;
      return HttpResponse.json({ items: [] });
    }));
    const { client } = renderForm(<ScheduleForm target={{ cluster: "west", namespace: "games", name: "alpha" }} permissions={["schedules:write"]} serverName="alpha" onClose={() => {}} />);
    expect(screen.queryByRole("button",{name:/Create schedule/i})).toBeNull();
    await act(() => client.invalidateQueries());
    expect(requests).toBe(0);
  });

  it("waits for fresh fleet schedule access before displaying a cached grant or querying destinations", async () => {
    const client = makeClient();
    client.setDefaultOptions({ queries: { retry: false, staleTime: Infinity } });
    const key = resourceKey(target, "access");
    client.setQueryData(key, { ...access, target, availableActions: actions });
    const destinations = vi.fn(() => HttpResponse.json([]));
    let release!: () => void;
    const pending = new Promise<void>(resolve => { release = resolve; });
    const reads: (string | null)[] = [];
    server.use(
      http.get("/servers/alpha/access/recovery-options", destinations),
      http.get("/servers/alpha/access", async ({ request }) => {
        reads.push(request.headers.get("X-Gameplane-Server-UID"));
        await pending;
        return HttpResponse.json({ ...access, target, availableActions: ["server.view"] });
      }),
    );
    renderForm(<ScheduleForm target={target} serverName="alpha" onClose={() => {}} />, { client });
    try {
      await waitFor(() => expect(reads).toEqual([target.uid]));
      expect(screen.queryByRole("button", { name: /Create schedule/i })).toBeNull();
    } finally {
      release();
    }
    await waitFor(() => expect(client.getQueryData(key)).toMatchObject({ availableActions: ["server.view"] }));
    expect(screen.queryByRole("button", { name: /Create schedule/i })).toBeNull();
    expect(destinations).not.toHaveBeenCalled();
  });

  it("uses the selected server projection outside a resource provider", async () => {
    let destinationURL: URL | undefined;
    server.use(http.get("/servers/alpha/access/recovery-options", ({ request }) => {
      destinationURL = new URL(request.url);
      return HttpResponse.json([{name:"remote-repo",uid:"remote-uid"}]);
    }));
    renderForm(<ScheduleForm target={target} permissions={["schedules:write", "destinations:read"]} serverName="alpha" onClose={() => {}} />);
    await waitFor(() => expect(screen.getByRole("button", { name: /Create schedule/i })).toBeEnabled());
    expect(destinationURL?.searchParams.get("cluster")).toBe("west");
    expect(destinationURL?.searchParams.get("expectedUid")).toBe(target.uid);
    expect(destinationURL?.searchParams.get("projection")).toBe("references");
    expect(destinationURL?.searchParams.get("namespace")).toBe("games");
  });

  it("renders the form with default schedule, retention, and the lone destination preselected", async () => {
    renderWithQuery(<ScheduleForm permissions={["*"]} serverName="alpha" onClose={() => {}} />);
    expect(screen.getByDisplayValue("0 */6 * * *")).toBeInTheDocument();
    // Retention policy defaults to keepLast: 7
    await waitFor(()=>expect(screen.getByLabelText("Keep last")).toHaveValue(7));
    // Destination select defaults to the only configured destination
    // (the MSW handler returns one named "default"). HeroUI v3's Select
    // renders the chosen value as visible text inside the trigger (the
    // mirrored native <select> used for form semantics has no text
    // content on its <option>s, so getByDisplayValue can't see it here).
    await waitFor(() => {
      expect(screen.getByLabelText("Destination")).toHaveTextContent("default");
    });
  });

  it("Cancel calls onClose", async () => {
    const onClose = vi.fn();
    renderWithQuery(<ScheduleForm permissions={["*"]} serverName="alpha" onClose={onClose} />);
    await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(onClose).toHaveBeenCalled();
  });

  it("Create button is disabled while schedule is empty", async () => {
    renderWithQuery(<ScheduleForm permissions={["*"]} serverName="alpha" onClose={() => {}} />);
    const sched = screen.getByDisplayValue("0 */6 * * *");
    await userEvent.clear(sched);
    expect(screen.getByRole("button", { name: /Create schedule/i })).toBeDisabled();
  });

  it("Create posts to /schedules and closes", async () => {
    const onClose = vi.fn();
    let captured: unknown;
    server.use(
      http.post("/schedules", async ({ request }) => {
        expect(request.headers.get("X-Gameplane-Server-UID")).toBe(target.uid);
        expect(request.headers.get("X-Gameplane-Destination-UID")).toBe("default-1");
        captured = await request.json();
        return HttpResponse.json({});
      }),
    );
    renderWithQuery(<ScheduleForm permissions={["*"]} serverName="alpha" onClose={onClose} />);
    const create = screen.getByRole("button", { name: /Create schedule/i });
    await waitFor(() => expect(create).toBeEnabled());
    await userEvent.click(create);
    await waitFor(() => expect(onClose).toHaveBeenCalled());
    expect(captured).toMatchObject({ spec: expect.objectContaining({ schedule: "0 */6 * * *" }) });
  });

  it("volume-snapshot type hides the destination and posts no repoRef", async () => {
    let postedStrategy: unknown;
    let hadRepoRef = true;
    server.use(
      http.post("/schedules", async ({ request }) => {
        const spec = ((await request.json()) as { spec?: Record<string, unknown> }).spec ?? {};
        postedStrategy = spec.strategy;
        hadRepoRef = "repoRef" in spec;
        return HttpResponse.json({});
      }),
    );
    renderWithQuery(<ScheduleForm permissions={["*"]} serverName="alpha" onClose={() => {}} />);
    await chooseCSI();
    expect(screen.queryByLabelText("Destination")).toBeNull();
    const create = screen.getByRole("button", { name: /Create schedule/i });
    await waitFor(() => expect(create).toBeEnabled());
    await userEvent.click(create);
    await waitFor(() => expect(postedStrategy).toBe("volume-snapshot"));
    expect(hadRepoRef).toBe(false);
  });

  it("renders an error banner if Create fails", async () => {
    server.use(
      http.post("/schedules", () =>
        HttpResponse.text("rejected", { status: 422 }),
      ),
    );
    renderWithQuery(<ScheduleForm permissions={["*"]} serverName="alpha" onClose={() => {}} />);
    const create = screen.getByRole("button", { name: /Create schedule/i });
    await waitFor(() => expect(create).toBeEnabled());
    await userEvent.click(create);
    await waitFor(() =>
      expect(screen.getByText(/rejected/i)).toBeInTheDocument(),
    );
  });

  it("disables Create when destination is empty for restic-snapshot", async () => {
    server.use(
      http.get("/servers/alpha/access/recovery-options", () =>
        HttpResponse.json([]),
      ),
    );
    renderWithQuery(<ScheduleForm permissions={["*"]} serverName="alpha" onClose={() => {}} />);
    const create = screen.getByRole("button", { name: /Create schedule/i });
    expect(await screen.findByText("This change is unavailable for the selected server.")).toBeVisible();
    expect(screen.getByRole("button",{name:/Destination/})).toBeDisabled();
    expect(create).toBeDisabled();
  });

  it("uses the approved destination when it follows another permitted target", async () => {
    server.use(http.get("/servers/alpha/access/recovery-options", () => HttpResponse.json([
      {name:"alternate",uid:"other-1"},{name:"preferred",uid:"preferred-1",approved:true},
    ])));
    renderWithQuery(<ScheduleForm serverName="alpha" onClose={()=>{}} />);
    await waitFor(()=>expect(screen.getByLabelText("Destination")).toHaveTextContent("preferred"));
    await waitFor(()=>expect(screen.getByRole("button",{name:/Create schedule/})).toBeEnabled());
  });

  it("shows help text for different backup types", async () => {
    renderWithQuery(<ScheduleForm permissions={["*"]} serverName="alpha" onClose={() => {}} />);
    // Initially shows restic help text
    expect(screen.getByText(/restic repository/i)).toBeInTheDocument();
    await chooseCSI();
    expect(screen.getByText(/CSI volume snapshot/i)).toBeInTheDocument();
  });

  it("hides destination and repoKey fields for volume-snapshot", async () => {
    renderWithQuery(<ScheduleForm permissions={["*"]} serverName="alpha" onClose={() => {}} />);
    // Initially visible for restic
    expect(screen.getByLabelText("Destination")).toBeInTheDocument();
    expect(screen.getByLabelText(/Repo secret/i)).toBeInTheDocument();
    await chooseCSI();
    expect(screen.queryByLabelText("Destination")).not.toBeInTheDocument();
    expect(screen.queryByLabelText(/Repo secret/i)).not.toBeInTheDocument();
  });

  it("updates cron schedule", async () => {
    renderWithQuery(<ScheduleForm permissions={["*"]} serverName="alpha" onClose={() => {}} />);
    const schedInput = screen.getByDisplayValue("0 */6 * * *");
    await userEvent.clear(schedInput);
    await userEvent.type(schedInput, "0 3 * * *");
    expect((schedInput as HTMLInputElement).value).toBe("0 3 * * *");
  });

  it("updates repoKey field", async () => {
    renderWithQuery(<ScheduleForm permissions={["*"]} serverName="alpha" onClose={() => {}} />);
    const repoKeyInput = screen.getByDisplayValue("repo") as HTMLInputElement;
    await waitFor(()=>expect(repoKeyInput).toBeEnabled());
    await userEvent.clear(repoKeyInput);
    await userEvent.type(repoKeyInput, "backup-key");
    expect(repoKeyInput.value).toBe("backup-key");
  });

  it("submits with restic strategy when selected", async () => {
    let postedStrategy: unknown;
    server.use(
      http.post("/schedules", async ({ request }) => {
        const spec = ((await request.json()) as { spec?: Record<string, unknown> }).spec ?? {};
        postedStrategy = spec.strategy;
        return HttpResponse.json({});
      }),
    );
    renderWithQuery(<ScheduleForm permissions={["*"]} serverName="alpha" onClose={() => {}} />);
    // Restic is already the default, so no need to change it
    const create = screen.getByRole("button", { name: /Create schedule/i });
    await waitFor(() => expect(create).toBeEnabled());
    await userEvent.click(create);
    await waitFor(() => expect(postedStrategy).toBe("restic-snapshot"));
  });

  it("renders retention fields", async () => {
    renderWithQuery(<ScheduleForm permissions={["*"]} serverName="alpha" onClose={() => {}} />);
    expect(screen.getByLabelText("Keep last")).toBeInTheDocument();
    expect(screen.getByText(/Retention policy/i)).toBeInTheDocument();
  });

});
