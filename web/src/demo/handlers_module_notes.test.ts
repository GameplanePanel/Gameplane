import { expect, it } from "vitest";
import { RequestHandler, getResponse } from "msw";
import type { CatalogEntry, List, ModuleUpdate, ServerModuleNotes } from "@/types";
import { buildDemoHandlers } from "./handlers";

it("shows, confirms and dismisses an important note in the demo", async () => {
  const handlers = buildDemoHandlers("/demo/").filter((h): h is RequestHandler => h instanceof RequestHandler);
  const call = async (path: string, json?: unknown) => {
    const init = json === undefined ? {} : { method: "POST", body: JSON.stringify(json) };
    const response = await getResponse(handlers, new Request(new URL(path, location.origin), init));
    if (!response) throw new Error("no response for " + path);
    return response;
  };
  const read = async <T>(path: string) => await (await call(path)).json() as T;
  const offered = async () => (await read<List<CatalogEntry>>("/modules/catalog")).items.find((e) => e.installed)?.updateVersion;

  const update = await read<ModuleUpdate>("/modules/valheim/update");
  expect(await offered()).toBe(update.targetVersion);
  const notes = `/servers/${update.servers.items[0].name}/module-notes`;
  expect((await read<ServerModuleNotes>(notes)).ahead).toHaveLength(1);
  expect((await call("/modules/valheim/update", { version: update.targetVersion })).status).toBe(409);
  const confirm = { version: update.targetVersion, notesFingerprint: update.notesFingerprint };
  expect((await call("/modules/valheim/update", { version: update.targetVersion, confirm })).status).toBe(200);
  expect(await offered()).toBeUndefined();
  expect((await call("/modules/valheim/update")).status).toBe(409);
  expect((await read<{ version: string }>("/modules/valheim/changelog")).version).toBe(update.targetVersion);
  expect((await read<ServerModuleNotes>(notes)).done).toHaveLength(1);
  expect((await call(notes + "/dismiss", { version: update.targetVersion })).status).toBe(204);
  expect((await read<ServerModuleNotes>(notes)).done).toHaveLength(0);
});
