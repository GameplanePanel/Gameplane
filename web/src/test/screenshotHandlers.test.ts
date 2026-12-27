import { beforeEach, describe, expect, it } from "vitest";
import { Fleet } from "@/lib/fleet";
import { createRequestClient } from "@/lib/api";
import { server } from "./server";
import { buildScreenshotHandlers } from "./handlers";
import { getScreenshotData } from "./screenshotData";

describe("screenshot dataset fleet adapters", () => {
  beforeEach(() => {
    // Browser screenshot mode uses this handler set exclusively. Keep defaults
    // out of this test so a missing adapter cannot silently use ordinary data.
    server.resetHandlers(...buildScreenshotHandlers());
  });

  it("accepts only the declared broadcast input on the selected running server", async () => {
    const target = {
      cluster: "local", namespace: "gameplane-games", name: "mc-survival", uid: "c61f171c-6304-4e0c-a2aa-20983fb2bfe2",
    };
    const call = (body: unknown, change: Partial<typeof target> = {}) => {
      const selected = { ...target, ...change };
      return createRequestClient(selected).api("/servers/" + selected.name + "/actions/run", { method: "POST", body });
    };
    const broadcast = { id: "broadcast", params: { message: "Welcome to the server" } };
    await expect(call(broadcast)).resolves.toEqual({ ok: true });
    for (const change of [{ cluster: "remote" }, { namespace: "other" }, { uid: "replacement" }, { uid: "" }]) {
      await expect(call(broadcast, change)).rejects.toMatchObject({ status: 409 });
    }
    await expect(call(broadcast, { name: "another-server" })).rejects.toMatchObject({ status: 404 });
    await expect(call({ ...broadcast, id: "save-world" })).rejects.toMatchObject({ status: 403 });
    for (const params of [undefined, {}, { message: "  " }, { message: 1 }, { message: "one\ntwo" },
      { message: "one;two" }, { message: "x".repeat(513) }, { message: "welcome", extra: "unexpected" }]) {
      await expect(call({ id: "broadcast", params })).rejects.toMatchObject({ status: 400 });
    }
    const data = getScreenshotData();
    const stopped = data.servers.find(row => row.metadata.name === target.name)!;
    stopped.status = { ...stopped.status, phase: "Stopped" };
    server.resetHandlers(...buildScreenshotHandlers(data));
    await expect(call(broadcast)).rejects.toMatchObject({ status: 409 });
  });

  it("confirms screenshot shares only on their server and never lists the token", async () => {
    const name = "mc-survival";
    const target = {cluster:"local", namespace:"gameplane-games", name, uid:"original"};
    const shares = createRequestClient(target).Shares;
    const {token, ...row} = await shares.create(name, {canStart:false, neverExpires:true});
    expect(token).toHaveLength(37);
    expect(row).toMatchObject({canStart:false, expiresAt:null});
    const list = await shares.list(name);
    expect(list).toContainEqual(row);
    expect(list.every(link => !("token" in link))).toBe(true);
    for (const change of [{cluster:"other"}, {namespace:"staging"}, {uid:"replacement"}]) {
      const other = createRequestClient({...target, ...change}).Shares;
      expect((await other.list(name)).some(link => link.id === row.id)).toBe(false);
    }
    await shares.setCanStart(name, row.id, true);
    expect(await shares.list(name)).toContainEqual({...row, canStart:true});
    await shares.revoke(name, row.id);
    expect((await shares.list(name)).some(link => link.id === row.id)).toBe(false);
  });

  it("returns the enriched screenshot resources through every fleet list", async () => {
    const data = getScreenshotData();
    const [servers, backups, schedules, restores] = await Promise.all([
      Fleet.servers(), Fleet.backups(), Fleet.schedules(), Fleet.restores(),
    ]);
    const results = [servers, backups, schedules, restores];
    const expected = [
      data.servers.map((item) => item.metadata.name),
      ["mc-survival-nightly-0713", "mc-survival-nightly-0712"],
      data.schedules.map((item) => item.metadata.name),
      data.restores.map((item) => item.metadata.name),
    ];
    for (const [index, result] of results.entries()) {
      expect(result.partial).toBe(false);
      expect(result.items.map((item) => item.target.name)).toEqual(expected[index]);
      for (const item of result.items) {
        expect(item.target.cluster).toBe("local");
        expect(item.target.namespace).toBe(item.resource.metadata.namespace);
        expect(item.target.uid).toBeTruthy();
        expect(item.permissions).toContain("*");
      }
    }
  });

  it("binds backup and schedule actions to each screenshot server's actual namespace and UID", async () => {
    const primary = { name: "mc-survival", uid: "c61f171c-6304-4e0c-a2aa-20983fb2bfe2" };
    const [backups, schedules] = await Promise.all([Fleet.backups(), Fleet.schedules()]);
    expect(backups.items[0]).toMatchObject({
      target: { namespace: "gameplane-games", name: "mc-survival-nightly-0713", uid: "mc-survival-nightly-0713-uid" },
      resource: { accessTarget: primary, canDownload: true, canRestore: true },
    });
    expect(schedules.items).toMatchObject([
      { target: { namespace: "gameplane-games" }, resource: { accessTarget: primary } },
      { target: { namespace: "default" }, resource: { accessTarget: { name: "test-server-02", uid: "test-server-02-uid" } } },
    ]);

    // MSW's Node interceptor reads the request header. It does not always
    // forward jsdom's document.cookie to the fetch request.
    const response = await fetch("/schedules?namespace=gameplane-games", {
      headers: { cookie: "e2e_server_schedule_actions=1" },
    });
    expect(response.ok).toBe(true);
    expect((await response.json()).items).toMatchObject([
      { metadata: { namespace: "gameplane-games", uid: "daily-schedule", generation: 1, resourceVersion: "1" }, accessTarget: primary },
      { metadata: { namespace: "gameplane-games", ownerReferences: [{ kind: "GameServer", ...primary }] }, accessTarget: primary, serverManaged: true },
    ]);
  });

  it("registers inventory discovery, placement and exact server access", async () => {
    const data = getScreenshotData();
    const [inventory, placements, accessResponse] = await Promise.all([
      Fleet.inventory(), Fleet.placements(),
      fetch("/servers/mc-survival/access?namespace=gameplane-games"),
    ]);
    expect(inventory.partial).toBe(false);
    expect(inventory.items).toHaveLength(1);
    expect(inventory.items[0].view.nodes?.map((node) => node.name)).toEqual(data.clusterView().nodes?.map((node) => node.name));
    expect(placements.items).toHaveLength(1);
    expect(placements.items[0].cluster).toBe("local");
    expect(placements.items[0].namespace).toBe("gameplane-games");
    expect(placements.items[0].templates.map((item) => item.metadata.name)).toEqual(data.templates.map((item) => item.metadata.name));
    expect(accessResponse.ok).toBe(true);
    const access = await accessResponse.json();
    expect(access.target).toMatchObject({ cluster: "local", namespace: "gameplane-games", name: "mc-survival" });
    expect(access.isOwner).toBe(true);
    expect(access.canWrite).toBe(true);
  });
});
