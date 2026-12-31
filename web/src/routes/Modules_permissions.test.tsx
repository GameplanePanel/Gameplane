import type { ReactNode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { cleanup, act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { server } from "@/test/server";
import { makeCatalog, makeModule, makeModuleSource, makeTemplate, makeUser } from "@/test/factories";
import { renderWithQuery } from "@/test/render";
import { setCurrentCluster } from "@/lib/cluster";
import { ModulesPage } from "./Modules";

vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => vi.fn(),
  Link: ({ children, to }: { children: ReactNode; to: string }) => <a href={to}>{children}</a>,
}));

const catalog = "modules:catalog:read";
const installed = "modules:installed:read";
const sources = "moduleSources:read";
const ready = makeCatalog({name:"demo", displayName:"Demo", moduleName:"test", installed:true,
  installedFrom:"upstream", phase:"Ready", installedVersion:"1.20"});

function remote(duties: string[]) {
  setCurrentCluster("east");
  const deniedRead = vi.fn(() => HttpResponse.text("not allowed", {status:403}));
  server.use(
    http.get("/admin/installation", () => HttpResponse.json({standalone:true, localCluster:false})),
    http.get("/clusters", () => HttpResponse.json({items:[{name:"east",displayName:"East"}]})),
    http.get("/users/me", () => HttpResponse.json(makeUser({
      permissions:{}, permissionsByCluster:{east:{"*":duties}, west:{"*":["modules:read","modules:manage"]}},
    }))),
    http.get("/modules/catalog", deniedRead),
    http.get("/modules", deniedRead),
    http.get("/templates", deniedRead),
    http.get("/modules/sources", deniedRead),
  );
  return deniedRead;
}

afterEach(() => {
  cleanup();
  setCurrentCluster("local");
});

describe("module workload permissions", () => {
  it("installs in the selected cluster without source, authoring, deployment or unrelated module rights", async () => {
    const user = userEvent.setup();
    const deniedRead = remote([catalog, installed, "modules:install"]);
    const save = vi.fn();
    server.use(
      http.get("/modules/catalog", () => HttpResponse.json({items:[makeCatalog(), ready]})),
      http.post("/modules", async ({request}) => {
        save(new URL(request.url).searchParams.get("cluster"), await request.json());
        return HttpResponse.json(makeModule());
      }),
    );
    renderWithQuery(<ModulesPage />);
    const install = await screen.findByRole("button",{name:"Install"});
    expect(screen.queryByRole("button",{name:/^(Upgrade|Uninstall|Deploy|Manage sources|Create module|Upload module)/})).toBeNull();
    await user.click(install);
    await user.click(within(await screen.findByRole("dialog")).getByRole("button",{name:"Install"}));
    await waitFor(() => expect(save).toHaveBeenCalledExactlyOnceWith("east",{
      source:"upstream", module:"minecraft-vanilla", name:"minecraft-vanilla", version:"1.21",
    }));
    expect(deniedRead).not.toHaveBeenCalled();
  });

  it("discards an open installation when the installation view is revoked without reusing cached installation details", async () => {
    const duties = [catalog, "modules:install", installed];
    const deniedRead = remote(duties);
    server.use(http.get("/modules/catalog", () => HttpResponse.json({items:duties.includes(installed) ? [makeCatalog(),ready] : [makeCatalog()]})));
    const {client} = renderWithQuery(<ModulesPage />);
    await userEvent.click(await screen.findByRole("button",{name:"Install"}));
    await screen.findByLabelText("Install as");
    duties.pop();
    await act(async () => { await client.invalidateQueries({queryKey:["me"]}); });
    await waitFor(() => expect(screen.queryByLabelText("Install as")).toBeNull());
    await screen.findByText("Minecraft (Vanilla)");
    expect(screen.queryByRole("button",{name:"Install"})).toBeNull();
    expect(screen.queryByText("Demo")).toBeNull();
    expect(deniedRead).not.toHaveBeenCalled();
  });

  it("renders installation status and uninstall without reading a catalog or template", async () => {
    const deniedRead = remote([installed,"modules:uninstall","modules:upgrade"]);
    const remove = vi.fn();
    server.use(
      http.get("/modules", () => HttpResponse.json({items:[makeModule({metadata:{name:"installed-copy"}})]})),
      http.delete("/modules/installed-copy", ({request}) => {
        remove(new URL(request.url).searchParams.get("cluster"));
        return new HttpResponse(null, {status:204});
      }),
    );
    renderWithQuery(<ModulesPage />);
    await screen.findByText("installed-copy");
    expect(screen.getByText("v1.21 installed")).toBeVisible();
    expect(screen.queryByRole("button",{name:/Upgrade|Deploy|Create module|Manage sources/})).toBeNull();
    await userEvent.click(screen.getByRole("button",{name:"Uninstall"}));
    await userEvent.click(within(await screen.findByRole("alertdialog")).getByRole("button",{name:"Uninstall"}));
    await waitFor(() => expect(remove).toHaveBeenCalledExactlyOnceWith("east"));
    expect(deniedRead).not.toHaveBeenCalled();
  });

  it("explains a failed installation to a reader without catalog access", async () => {
    remote([installed]);
    server.use(http.get("/modules", () => HttpResponse.json({items:[makeModule({status:{phase:"Failed", conditions:[{type:"Ready",status:"False",reason:"InUse"}]}})]})));
    renderWithQuery(<ModulesPage />);
    expect(await screen.findByText(/game server still uses this module/)).toBeVisible();
  });

  it.each(["create", "edit", "delete"])("offers standalone source %s without a catalog grant", async action => {
    const deniedRead = remote([sources,"moduleSources:"+action]);
    server.use(http.get("/modules/sources", () => HttpResponse.json({items:[makeModuleSource()]})));
    renderWithQuery(<ModulesPage />);
    await screen.findByText("upstream");
    for (const [verb,name] of Object.entries({create:"Add source", edit:"Edit upstream", delete:"Delete upstream"})) {
      const button = screen.queryByRole("button",{name});
      if (action === verb) expect(button).toBeEnabled();
      else expect(button).toBeNull();
    }
    expect(screen.queryByRole("button",{name:/^(Install|Create module|Upload module)/})).toBeNull();
    expect(deniedRead).not.toHaveBeenCalled();
  });

  it.each(["catalog", "sources"])("forgets the open %s draft after a denied refresh", async kind => {
    remote([catalog, installed, "modules:install", sources, "moduleSources:create"]);
    let allowed = true;
    function reply(which: string, items: unknown[]) {
      return allowed || kind !== which ? HttpResponse.json({items}) : HttpResponse.text("withdrawn", {status:403});
    }
    server.use(
      http.get("/modules/catalog", () => reply("catalog",[makeCatalog()])),
      http.get("/modules/sources", () => reply("sources",[makeModuleSource()])),
    );
    const {client} = renderWithQuery(<ModulesPage />);
    if (kind === "sources") await userEvent.click(await screen.findByRole("button", {name:"Manage sources"}));
    const button = kind === "sources" ? "Add source" : "Install";
    await userEvent.click(await screen.findByRole("button", {name:button}));
    await screen.findByRole("dialog");
    allowed = false;
    await act(async () => { await client.invalidateQueries({queryKey:[kind === "sources" ? "module-sources" : "modules-catalog"]}); });
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(screen.queryByRole("button", {name:button})).toBeNull();
  });

  it("lets a source uploader choose only the named upload destination without reading the catalog", async () => {
    const deniedRead = remote([sources, "moduleSources:upload"]);
    const calls: string[] = [];
    server.use(
      http.get("/modules/sources", () => HttpResponse.json({items:[
        makeModuleSource({metadata:{name:"private"},spec:{type:"upload"}}),
        makeModuleSource({metadata:{name:"shared"},spec:{type:"upload"}}),
      ]})),
      http.post("/modules/sources/shared/upload", ({request}) => {
        const params = new URL(request.url).searchParams;
        const dryRun = params.get("dryRun") === "true";
        calls.push(params.get("cluster") + (dryRun ? "-preview" : "-save"));
        return HttpResponse.json({module:{name:"test",displayName:"Test",version:"1",game:"test"},dryRun});
      }),
    );
    renderWithQuery(<ModulesPage />);
    const buttons = await screen.findAllByRole("button",{name:"Upload module"});
    expect(buttons).toHaveLength(2);
    expect(screen.queryByRole("button",{name:"Remove upload"})).toBeNull();
    await userEvent.click(buttons[1]);
    const dialog = within(await screen.findByRole("dialog"));
    expect(dialog.queryByRole("button",{name:/Upload to/})).toBeNull();
    const file = new File(["fixture"], "bundle.zip", {type:"application/zip"});
    fireEvent.change(dialog.getByTestId("bundle-file-input"), {target:{files:[file]}});
    await dialog.findByText("Test");
    await userEvent.click(dialog.getByRole("button",{name:"Upload"}));
    await waitFor(() => expect(calls).toEqual(["east-preview","east-save"]));
    expect(deniedRead).not.toHaveBeenCalled();
  });

  it("disambiguates uploaded packages by source and clears a pending removal if the package changes", async () => {
    const deniedRead = remote([sources, "moduleSources:removeUpload"]);
    let version = "1";
    const remove = vi.fn();
    server.use(
      http.get("/modules/sources", () => HttpResponse.json({items:["private","shared"].map(name =>
        makeModuleSource({metadata:{name}, spec:{type:"upload"}, status:{modules:[{name:"test",latestVersion:version}]}}))})),
      http.delete("/modules/sources/shared/upload/test", ({request}) => {
        remove(new URL(request.url).searchParams.get("cluster"));
        return new HttpResponse(null, {status:204});
      }),
    );
    const {client} = renderWithQuery(<ModulesPage />);
    const buttons = await screen.findAllByRole("button",{name:"Remove upload"});
    expect(buttons).toHaveLength(2);
    expect(screen.queryByRole("button",{name:"Upload module"})).toBeNull();
    await userEvent.click(buttons[1]);
    expect(await screen.findByRole("alertdialog")).toHaveTextContent("shared");
    version = "2";
    await act(async () => { await client.invalidateQueries({queryKey:["module-sources"]}); });
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(remove).not.toHaveBeenCalled();
    await userEvent.click(screen.getAllByRole("button",{name:"Remove upload"})[1]);
    const dialog = within(await screen.findByRole("alertdialog"));
    await userEvent.click(dialog.getByRole("button",{name:"Remove upload"}));
    await waitFor(() => expect(remove).toHaveBeenCalledExactlyOnceWith("east"));
    expect(deniedRead).not.toHaveBeenCalled();
  });

  it("checks the creation projection for the matching installation and removes Deploy on withdrawal", async () => {
    const deniedRead = remote([catalog, installed, "templates:use", "servers:create"]);
    let available = true;
    server.use(
      http.get("/modules/catalog", () => HttpResponse.json({items:[ready]})),
      http.get("/fleet/placements", () => HttpResponse.json({items:[
        {cluster:"east",namespace:"games",templates:[makeTemplate({metadata:{name:available ? "test" : "other"}})]},
        {cluster:"west",namespace:"games",templates:[makeTemplate({metadata:{name:"test"}})]},
      ]})),
    );
    const {client} = renderWithQuery(<ModulesPage />);
    await screen.findByRole("button",{name:"Deploy to East"});
    available = false;
    await act(async () => { await client.invalidateQueries({queryKey:["fleet","placements"]}); });
    await waitFor(() => expect(screen.queryByRole("button",{name:/Deploy/})).toBeNull());
    expect(deniedRead).not.toHaveBeenCalled();
  });
});
