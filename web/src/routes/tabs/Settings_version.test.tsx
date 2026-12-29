import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient } from "@tanstack/react-query";
import { http, HttpResponse } from "msw";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { makeBackup, makeServer as serverFixture, makeTemplate } from "@/test/factories";
import { ResourceTargetProvider, type ServerAccess } from "@/lib/resourceTarget";
import type { ActionRequest } from "@/lib/useServerActionDecisions";
import type { Backup, GameServer } from "@/types";
import { SettingsTab } from "./Settings";

const TEMPLATE = makeTemplate({
  spec: {
    versions: [
      { id: "26.4.1-vanilla", displayName: "26.4.1 · Vanilla", loader: "vanilla", gameVersion: "26.4.1", default: true },
      { id: "26.5-vanilla", displayName: "26.5 · Vanilla", loader: "vanilla", gameVersion: "26.5" },
      { id: "26.3-paper", displayName: "26.3 · Paper", loader: "paper", gameVersion: "26.3" },
    ],
  },
});
const SUCCEEDED: Backup["status"] = { phase: "Succeeded", snapshotReady: true };
const target = { cluster: "local", namespace: "games", name: "alpha", uid: "alpha-uid" };
const ACTIONS = ["settings.version.view", "settings.version.edit", "settings.security.view", "settings.security.edit", "backups.create", "backups.view"];

function makeServer(over: Parameters<typeof serverFixture>[0] = {}): GameServer {
  return serverFixture({ ...over, metadata: { name: target.name, namespace: target.namespace, uid: target.uid, resourceVersion: "1" } });
}

interface Destination { name: string; uid: string; approved?: boolean }
const NAS: Destination = { name: "nas", uid: "nas-uid", approved: true };

const put = vi.fn<(body: GameServer) => void>();
const post = vi.fn<(body: Backup) => void>();
let order: string[];
// What the API answers to the backup POST; tests replace it to hold the answer.
let createdStatus: () => Promise<Backup["status"]>;
let polledStatus: Backup["status"];
let putConflicts: number;
let denied: string[];
let destinationHeader: string | null;
let revision: number;

beforeEach(() => {
  put.mockReset();
  post.mockReset();
  order = [];
  createdStatus = () => Promise.resolve(SUCCEEDED);
  polledStatus = SUCCEEDED;
  putConflicts = 0;
  denied = [];
  destinationHeader = null;
  revision = 1;
});

function serve(gs: GameServer, destinations: Destination[] = [NAS]) {
  let current = gs;
  const section = (fields: Record<string, unknown>, controls: Record<string, unknown>) =>
    HttpResponse.json({ uid: target.uid, resourceVersion: String(revision), fields, controls });
  server.use(
    http.get("/servers/alpha/template", () => HttpResponse.json(TEMPLATE)),
    http.get("/servers/alpha", () => HttpResponse.json(current)),
    http.put("/servers/alpha", async ({ request }) => {
      if (putConflicts-- > 0) return HttpResponse.json({ error: "conflict" }, { status: 409 });
      const body = (await request.json()) as GameServer;
      order.push("save");
      put(body);
      current = body;
      return HttpResponse.json(body);
    }),
    http.get("/servers/alpha/settings/version", () => section(
      { version: current.spec.version ?? null },
      { version: { kind: "string", editable: true, versionChoices: { versions: TEMPLATE.spec.versions } } },
    )),
    http.put("/servers/alpha/settings/version", async ({ request }) => {
      const body = (await request.json()) as { resourceVersion: string; fields: { version: string } };
      if (putConflicts-- > 0 || body.resourceVersion !== String(revision)) return new HttpResponse("conflict", { status: 409 });
      order.push("save");
      current = { ...current, spec: { ...current.spec, version: body.fields.version } };
      put(current);
      return section({ version: body.fields.version }, {});
    }),
    http.get("/servers/alpha/settings/security", () => {
      const id = { kind: "security-id", editable: true };
      return section({ runAsUser: null, runAsGroup: null, fsGroup: null, volumeOwnershipCheck: null },
        { runAsUser: id, runAsGroup: id, fsGroup: id, volumeOwnershipCheck: { kind: "string", editable: true } });
    }),
    http.post("/servers/alpha/access/preview", async ({ request }) => {
      const { requests } = (await request.json()) as { requests: ActionRequest[] };
      return HttpResponse.json(requests.map(({ action }) => ({ status: denied.includes(action) ? "denied" : "permitted" })));
    }),
    http.get("/servers/alpha/access/recovery-options", () => HttpResponse.json(destinations)),
    http.post("/backups", async ({ request }) => {
      destinationHeader = request.headers.get("X-Gameplane-Destination-UID");
      post((await request.json()) as Backup);
      order.push("backup");
      // A backup stops and starts the server, which changes its revision.
      revision++;
      return HttpResponse.json(makeBackup({ metadata: { name: "alpha-version-change-1" }, status: await createdStatus() }), { status: 201 });
    }),
    http.get("/backups/:name", () => HttpResponse.json(makeBackup({ metadata: { name: "alpha-version-change-1" }, status: polledStatus }))),
  );
}

function open(gs: GameServer, access: Partial<ServerAccess> = {}, client?: QueryClient) {
  return renderWithQuery(
    <ResourceTargetProvider
      target={target}
      access={{
        fullSettings: true, availableActions: ACTIONS, canWrite: true, canControl: true, canConsole: false, canDelete: false,
        isOwner: false, isCollaborator: false, permissions: ["servers:security"], ...access,
      }}
    >
      <SettingsTab gs={gs} name={target.name} ns={target.namespace} />
    </ResourceTargetProvider>,
    client ? { client } : {},
  );
}

async function pickVersion(name: RegExp) {
  await userEvent.click(await screen.findByRole("tab", { name: "Version" }));
  await userEvent.click(await screen.findByRole("radio", { name }));
}

async function save() {
  const button = screen.getByRole("button", { name: "Save changes" });
  await waitFor(() => expect(button).toBeEnabled());
  await userEvent.click(button);
}

async function backUpAndChange(dialog: HTMLElement) {
  const button = within(dialog).getByRole("button", { name: "Back up and change" });
  await waitFor(() => expect(button).toBeEnabled());
  await userEvent.click(button);
}

const versionDialog = () => screen.findByRole("dialog", { name: "Change the game version?" });
const settle = () => act(async () => { await new Promise((resolve) => setTimeout(resolve, 50)); });

describe("SettingsTab version changes", () => {
  it("saves a newer version on the same loader without asking", async () => {
    const gs = makeServer({ spec: { version: "26.4.1-vanilla" } });
    serve(gs);
    open(gs);
    await pickVersion(/26\.5 · Vanilla/);
    expect(screen.queryByText("This change can damage the world")).not.toBeInTheDocument();
    await save();
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
    expect(put.mock.calls[0]![0].spec.version).toBe("26.5-vanilla");
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(post).not.toHaveBeenCalled();
  });

  it("warns in the section, then backs up before it saves a risky change", async () => {
    const gs = makeServer();
    serve(gs, [{ name: "b2", uid: "b2-uid" }, NAS]);
    open(gs);
    await pickVersion(/26\.3 · Paper/);
    expect(await screen.findByText("This change can damage the world")).toBeInTheDocument();
    await save();

    const dialog = await versionDialog();
    expect(within(dialog).getByText("26.4.1 · Vanilla")).toBeInTheDocument();
    expect(within(dialog).getByText("26.3 · Paper")).toBeInTheDocument();
    expect(within(dialog).getByText(/older game version/)).toBeInTheDocument();
    expect(within(dialog).getByText(/The loader changes/)).toBeInTheDocument();
    expect(await within(dialog).findByText(/backs it up to nas/)).toBeInTheDocument();
    expect(within(dialog).getByRole("checkbox", { name: "Back up first" })).toBeChecked();
    expect(put).not.toHaveBeenCalled();

    await backUpAndChange(dialog);
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
    expect(order).toEqual(["backup", "save"]);
    expect(post.mock.calls[0]![0].spec).toMatchObject({ serverRef: { name: "alpha" }, repoRef: { name: "nas" }, powerPolicy: "stop-copy-restart" });
    expect(destinationHeader).toBe("nas-uid");
    expect(put.mock.calls[0]![0].spec.version).toBe("26.3-paper");
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  });

  it("keeps the form locked and the version unchanged until the backup has succeeded", async () => {
    createdStatus = () => Promise.resolve({ phase: "Running" });
    const gs = makeServer();
    serve(gs);
    open(gs);
    await pickVersion(/26\.3 · Paper/);
    await save();
    const dialog = await versionDialog();
    await backUpAndChange(dialog);
    expect(await within(dialog).findByText("Backing up the server…")).toBeInTheDocument();
    expect(within(dialog).getByRole("button", { name: "Backing up…" })).toBeDisabled();
    expect(document.querySelector("fieldset")).toBeDisabled();
    expect(put).not.toHaveBeenCalled();
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
  }, 15_000);

  it("does not change the version when the backup fails, and can try again", async () => {
    createdStatus = () => Promise.resolve({ phase: "Failed" });
    const gs = makeServer();
    serve(gs);
    open(gs);
    await pickVersion(/26\.3 · Paper/);
    await save();
    const dialog = await versionDialog();
    await backUpAndChange(dialog);
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("The backup failed, so the version was not changed.");
    expect(put).not.toHaveBeenCalled();

    createdStatus = () => Promise.resolve(SUCCEEDED);
    await userEvent.click(within(dialog).getByRole("button", { name: "Try the backup again" }));
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
    expect(order).toEqual(["backup", "backup", "save"]);
  });

  it.each(["cancelled", "unmounted"])("never saves after the wait was %s", async (how) => {
    let finish!: (status: Backup["status"]) => void;
    createdStatus = () => new Promise((resolve) => { finish = resolve; });
    const gs = makeServer();
    serve(gs);
    const view = open(gs);
    await pickVersion(/26\.3 · Paper/);
    await save();
    const dialog = await versionDialog();
    await backUpAndChange(dialog);
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1));

    if (how === "cancelled") await userEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    else view.unmount();
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    finish(SUCCEEDED);
    await settle();
    expect(put).not.toHaveBeenCalled();
    if (how === "cancelled") expect(screen.getByRole("radio", { name: /26\.3 · Paper/ })).toBeChecked();
  });

  it("stops waiting when the page is left", async () => {
    let finish!: (status: Backup["status"]) => void;
    createdStatus = () => new Promise((resolve) => { finish = resolve; });
    const gs = makeServer();
    serve(gs);
    open(gs);
    await pickVersion(/26\.3 · Paper/);
    await save();
    const dialog = await versionDialog();
    await backUpAndChange(dialog);
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
    act(() => { window.dispatchEvent(new Event("pagehide")); });
    finish(SUCCEEDED);
    await settle();
    expect(put).not.toHaveBeenCalled();
    expect(within(dialog).getByRole("button", { name: "Back up and change" })).toBeEnabled();
  });

  it.each<{ why: string; destinations?: Destination[]; actions?: string[]; deny?: string[]; text: string }>([
    { why: "there is no destination", destinations: [], text: "No backup destination is set up for this server." },
    { why: "backups are not allowed", actions: ACTIONS.filter((id) => id !== "backups.create"), text: "You don't have permission to stop and back up this server." },
    { why: "backups cannot be read", actions: ACTIONS.filter((id) => id !== "backups.view"), text: "You don't have permission to stop and back up this server." },
    { why: "stopping the server is not allowed", deny: ["backups.create"], text: "You don't have permission to stop and back up this server." },
  ])("requires the acknowledgement when $why", async ({ destinations, actions = ACTIONS, deny = [], text }) => {
    denied = deny;
    const gs = makeServer();
    serve(gs, destinations);
    open(gs, { availableActions: actions });
    await pickVersion(/26\.3 · Paper/);
    await save();
    const dialog = await versionDialog();
    expect(await within(dialog).findByText(text)).toBeInTheDocument();
    expect(within(dialog).getByRole("checkbox", { name: "Back up first" })).toBeDisabled();
    const confirm = within(dialog).getByRole("button", { name: "Change without a backup" });
    expect(confirm).toBeDisabled();
    await userEvent.click(within(dialog).getByRole("checkbox", { name: "I understand this can break the world" }));
    await userEvent.click(confirm);
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
    expect(post).not.toHaveBeenCalled();
  });

  it("requires the acknowledgement when the destinations cannot be loaded", async () => {
    const gs = makeServer();
    serve(gs);
    server.use(http.get("/servers/alpha/access/recovery-options", () => HttpResponse.json({ error: "cluster unreachable" }, { status: 502 })));
    open(gs, {}, new QueryClient({ defaultOptions: { queries: { retry: false, retryDelay: 0 }, mutations: { retry: false } } }));
    await pickVersion(/26\.3 · Paper/);
    await save();
    const dialog = await versionDialog();
    expect(await within(dialog).findByText("The backup destinations could not be loaded: cluster unreachable")).toBeInTheDocument();
    expect(within(dialog).getByRole("button", { name: "Change without a backup" })).toBeDisabled();
  });

  it("requires the acknowledgement when the backup is unticked", async () => {
    const gs = makeServer();
    serve(gs);
    open(gs);
    await pickVersion(/26\.3 · Paper/);
    await save();
    const dialog = await versionDialog();
    expect(within(dialog).queryByRole("checkbox", { name: /I understand/ })).not.toBeInTheDocument();
    await userEvent.click(within(dialog).getByRole("checkbox", { name: "Back up first" }));
    expect(within(dialog).getByRole("button", { name: "Change without a backup" })).toBeDisabled();
    await userEvent.click(within(dialog).getByRole("checkbox", { name: "I understand this can break the world" }));
    await userEvent.click(within(dialog).getByRole("button", { name: "Change without a backup" }));
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
    expect(order).toEqual(["save"]);
  });

  it("retries a write conflict after a backup, but not after a save without one", async () => {
    putConflicts = 2;
    const gs = makeServer();
    serve(gs);
    open(gs);
    await pickVersion(/26\.3 · Paper/);
    await save();
    await backUpAndChange(await versionDialog());
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1));

    putConflicts = 1;
    await waitFor(() => expect(screen.getByText("Saved.")).toBeInTheDocument());
    await pickVersion(/26\.4\.1 · Vanilla/);
    await save();
    const dialog = await versionDialog();
    await userEvent.click(within(dialog).getByRole("checkbox", { name: "Back up first" }));
    await userEvent.click(within(dialog).getByRole("checkbox", { name: /I understand/ }));
    await userEvent.click(within(dialog).getByRole("button", { name: "Change without a backup" }));
    expect(await screen.findByText(/changed since you opened this page/)).toBeInTheDocument();
    expect(put).toHaveBeenCalledTimes(1);
  });

  it("asks about the run-as user first and the version second, and saves both", async () => {
    const gs = makeServer({ status: { security: { applied: { runAsUser: { value: 1000, source: "ModuleDefault" } } } } });
    serve(gs);
    open(gs);
    await pickVersion(/26\.3 · Paper/);
    await userEvent.click(screen.getByRole("tab", { name: "Security" }));
    await userEvent.click(await screen.findByRole("button", { name: /Run-as user/ }));
    await userEvent.click(await screen.findByRole("option", { name: "Custom value" }));
    await userEvent.type(screen.getByLabelText("Run-as user value"), "2000{Enter}");
    await save();

    await userEvent.click(within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Save anyway" }));
    const dialog = await versionDialog();
    expect(put).not.toHaveBeenCalled();
    await backUpAndChange(dialog);
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
    expect(put.mock.calls[0]![0].spec).toMatchObject({ version: "26.3-paper", security: { runAsUser: { value: 2000 } } });
  });

  // People without full settings access get the per-field editor.
  describe("with limited settings access", () => {
    const limited = { fullSettings: false, canWrite: false, permissions: [] };

    it("saves a newer version on the same loader without asking", async () => {
      const gs = makeServer({ spec: { version: "26.4.1-vanilla" } });
      serve(gs);
      open(gs, limited);
      await pickVersion(/26\.5 · Vanilla/);
      await save();
      await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
      expect(put.mock.calls[0]![0].spec.version).toBe("26.5-vanilla");
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    });

    it("backs up first, then saves against the revision the backup left", async () => {
      const gs = makeServer({ spec: { version: "26.4.1-vanilla" } });
      serve(gs);
      open(gs, limited);
      await pickVersion(/26\.3 · Paper/);
      expect(await screen.findByText("This change can damage the world")).toBeInTheDocument();
      await save();
      const dialog = await versionDialog();
      expect(within(dialog).getByText(/older game version/)).toBeInTheDocument();
      expect(put).not.toHaveBeenCalled();
      putConflicts = 1;
      await backUpAndChange(dialog);
      await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
      expect(order).toEqual(["backup", "save"]);
      expect(put.mock.calls[0]![0].spec.version).toBe("26.3-paper");
    });

    it("saves without a backup after the acknowledgement", async () => {
      const gs = makeServer({ spec: { version: "26.4.1-vanilla" } });
      serve(gs, []);
      open(gs, limited);
      await pickVersion(/26\.3 · Paper/);
      await save();
      const dialog = await versionDialog();
      await userEvent.click(within(dialog).getByRole("checkbox", { name: "I understand this can break the world" }));
      await userEvent.click(within(dialog).getByRole("button", { name: "Change without a backup" }));
      await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
      expect(put.mock.calls[0]![0].spec.version).toBe("26.3-paper");
      expect(order).toEqual(["save"]);
    });

    it("does not save when someone else changed the version during the backup", async () => {
      const gs = makeServer({ spec: { version: "26.4.1-vanilla" } });
      serve(gs);
      open(gs, limited);
      await pickVersion(/26\.3 · Paper/);
      await save();
      const dialog = await versionDialog();
      createdStatus = () => {
        serve(makeServer({ spec: { version: "26.5-vanilla" } }));
        return Promise.resolve(SUCCEEDED);
      };
      await backUpAndChange(dialog);
      expect(await screen.findByRole("alert")).toHaveTextContent(/This server changed/);
      expect(put).not.toHaveBeenCalled();
    });

    it("keeps the version when the dialog is cancelled", async () => {
      const gs = makeServer({ spec: { version: "26.4.1-vanilla" } });
      serve(gs);
      open(gs, limited);
      await pickVersion(/26\.3 · Paper/);
      await save();
      await userEvent.click(within(await versionDialog()).getByRole("button", { name: "Cancel" }));
      await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
      expect(put).not.toHaveBeenCalled();
      expect(screen.getByRole("button", { name: "Save changes" })).toBeEnabled();
    });
  });
});
