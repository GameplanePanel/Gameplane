import { describe, it, expect } from "vitest";
import { http, HttpResponse } from "msw";
import { server } from "@/test/server";
import { makeTemplate } from "@/test/factories";
import { createResourceClient } from "./endpoints";
import { getServerTemplate } from "./serverTemplate";

const client = () => createResourceClient({ cluster: "local", namespace: "gameplane-games", name: "alpha", uid: "server-uid" });

describe("getServerTemplate", () => {
  it("uses the server's effective template even for actors who may read the current catalog", async () => {
    let catalog = 0;
    server.use(
      http.get("/templates/:name", () => { catalog++; return HttpResponse.json(makeTemplate()); }),
      http.get("/servers/alpha/template", ({request}) => {
        expect(request.headers.get("X-Gameplane-Server-UID")).toBe("server-uid");
        return HttpResponse.json(makeTemplate({ metadata: { name:"valheim" }}));
      }),
    );
    const tmpl = await getServerTemplate(client(), "alpha", "gameplane-games");
    expect(tmpl.metadata.name).toBe("valheim");
    expect(catalog).toBe(0);
  });

  it("uses the server-scoped template when the catalog refuses", async () => {
    let namespace: string | null = null;
    server.use(
      http.get("/templates/:name", () => HttpResponse.json({ detail: "forbidden" }, { status: 403 })),
      http.get("/servers/alpha/template", ({ request }) => {
        namespace = new URL(request.url).searchParams.get("namespace");
        return HttpResponse.json(makeTemplate({ metadata: { name: "scoped" } }));
      }),
    );
    const tmpl = await getServerTemplate(client(), "alpha", "gameplane-games");
    expect(tmpl.metadata.name).toBe("scoped");
    expect(namespace).toBe("gameplane-games");
  });

  it.each([403,404,409,500])("passes %i errors through without falling back to the catalog", async status => {
    server.use(http.get("/servers/alpha/template", () => HttpResponse.json({ detail: "boom" }, { status })));
    await expect(getServerTemplate(client(), "alpha", "gameplane-games")).rejects.toMatchObject({ status });
  });
});
