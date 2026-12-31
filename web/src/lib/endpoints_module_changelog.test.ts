import { describe, expect, it } from "vitest";
import { http, HttpResponse } from "msw";
import { server } from "@/test/server";
import { makeModuleUpdate, makeServerModuleNotes } from "@/test/moduleNotes";
import { APIError } from "./api";
import { Modules, Servers, moduleUpdateRefusal } from "./endpoints";

async function failure(promise: Promise<unknown>): Promise<unknown> {
  try {
    await promise;
  } catch (err) {
    return err;
  }
  throw new Error("the call did not fail");
}

describe("module release notes endpoints", () => {
  it("reads the update window and the histories on the chosen cluster", async () => {
    const seen: string[] = [];
    server.use(
      http.get("/modules/*", ({ request }) => {
        const url = new URL(request.url);
        seen.push(url.pathname + url.search);
        return HttpResponse.json(makeModuleUpdate());
      }),
    );
    expect((await Modules.updateWindow("valheim", "east")).targetVersion).toBe("2.0.0");
    await Modules.changelog("valheim", "east");
    await Modules.catalogChangelog("valheim", "my source");
    expect(seen).toEqual([
      "/modules/valheim/update?cluster=east",
      "/modules/valheim/changelog?cluster=east",
      "/modules/catalog/valheim/changelog?source=my%20source",
    ]);
  });

  it("keeps the window of a refused update", async () => {
    const update = makeModuleUpdate({ targetVersion: "2.0.1" });
    server.use(http.post("/modules/valheim/update", async ({ request }) => {
      expect(await request.json()).toEqual({ version: "2.0.0" });
      return HttpResponse.json({ code: "module_notes_changed", message: "changed", update }, { status: 409 });
    }));
    const err = await failure(Modules.update("valheim", { version: "2.0.0" }));
    expect(moduleUpdateRefusal(err)).toEqual({ code: "module_notes_changed", update });
  });

  it.each([
    new APIError(409, "module unavailable"),
    new APIError(409, "null"),
    new APIError(409, '{"code":"something_else"}'),
    new APIError(500, '{"code":"module_notes_changed"}'),
    new Error("offline"),
  ])("does not take %s for a refusal", (err) => {
    expect(moduleUpdateRefusal(err)).toBeUndefined();
  });

  it("reads and dismisses the notes of one server", async () => {
    let sent: unknown;
    server.use(
      http.get("/servers/alpha/module-notes", ({ request }) => {
        expect(new URL(request.url).searchParams.get("namespace")).toBe("games");
        return HttpResponse.json(makeServerModuleNotes());
      }),
      http.post("/servers/alpha/module-notes/dismiss", async ({ request }) => {
        sent = await request.json();
        return new HttpResponse(null, { status: 204 });
      }),
    );
    expect((await Servers.moduleNotes("alpha", "games")).module).toBe("valheim");
    await Servers.dismissModuleNotes("alpha", "2.0.0", "games");
    expect(sent).toEqual({ version: "2.0.0" });
  });
});
