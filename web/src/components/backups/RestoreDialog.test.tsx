import { beforeEach, describe, it, expect, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClientProvider } from "@tanstack/react-query";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { makeBackup as backupFixture, makeServer as serverFixture } from "@/test/factories";
import { RestoreDialog } from "./RestoreDialog";

function makeServer(input: Parameters<typeof serverFixture>[0]) {
  const server = serverFixture(input);
  return {...server, metadata: {uid: server.metadata.name + "-uid", ...server.metadata}};
}

function makeBackup(input: Parameters<typeof backupFixture>[0]) {
  const backup = backupFixture(input);
  return {...backup, accessTarget:{name:backup.spec.serverRef.name,uid:backup.spec.serverRef.name+"-uid"}};
}

describe("RestoreDialog", () => {
  beforeEach(() => {
    server.use(http.post("/servers/:name/access/preview", () => HttpResponse.json([{status: "permitted"}])));
  });
  it("does not render when backup is null", () => {
    renderWithQuery(<RestoreDialog permissions={["*"]} backup={null} onClose={() => {}} />);
    expect(screen.queryByText(/Restore backup/i)).not.toBeInTheDocument();
  });

  it("renders dialog and the backup name", async () => {
    server.use(
      http.get("/servers", () =>
        HttpResponse.json({
          items: [
            makeServer({ metadata: { name: "alpha" } }),
            makeServer({ metadata: { name: "beta" } }),
          ],
        }),
      ),
    );
    renderWithQuery(
      <RestoreDialog permissions={["*"]}
        backup={makeBackup({ metadata: { name: "alpha-1" } })}
        onClose={() => {}}
      />,
    );
    expect(await screen.findByText(/Restore backup/i)).toBeInTheDocument();
    expect(screen.getByText("alpha-1")).toBeInTheDocument();
  });

  it("submits a restore POST when target is selected", async () => {
    server.use(
      http.get("/servers", () =>
        HttpResponse.json({ items: [makeServer({ metadata: { name: "alpha" } })] }),
      ),
      http.post("/restores", () => HttpResponse.json({})),
    );
    const onClose = vi.fn();
    renderWithQuery(
      <RestoreDialog permissions={["*"]}
        backup={makeBackup({ metadata: { name: "alpha-1" } })}
        defaultServer="alpha"
        onClose={onClose}
      />,
    );
    await screen.findByText(/Restore backup/i);
    const buttons = screen.getAllByRole("button");
    const restoreBtn = buttons.find((b) => /Restore$/.test(b.textContent ?? ""));
    if (!restoreBtn) throw new Error("Restore button not found");
    await waitFor(() => expect(restoreBtn).toBeEnabled());
    await userEvent.click(restoreBtn);
    await waitFor(() => expect(onClose).toHaveBeenCalled());
  });

  it("clears an open restore target when its UID changes and requires a new selection", async () => {
    const user = userEvent.setup();
    const writes = vi.fn();
    let uid = "original";
    server.use(
      http.get("/servers", () => HttpResponse.json({items: [makeServer({metadata: {name: "alpha", uid}})]})),
      http.post("/restores", ({request}) => {
        writes(request.headers.get("X-Gameplane-Server-UID"), request.headers.get("X-Gameplane-Backup-UID"));
        return HttpResponse.json({});
      }),
    );
    const backup = makeBackup({metadata: {name: "weekly", uid: "archive"}});
    const {client} = renderWithQuery(<RestoreDialog permissions={["*"]} defaultServer="alpha" backup={backup} onClose={() => {}} />);
    const restore = await screen.findByRole("button", {name: "Restore"});
    await waitFor(() => expect(restore).toBeEnabled());
    uid = "replacement";
    await act(async () => { await client.invalidateQueries(); });
    await waitFor(() => expect(restore).toBeDisabled());
    const picker = screen.getByText("Select a server…");
    await user.click(restore);
    expect(writes).not.toHaveBeenCalled();
    await user.click(picker);
    await user.click(await screen.findByRole("option", {name: "alpha"}));
    await waitFor(() => expect(restore).toBeEnabled());
    await user.click(restore);
    await waitFor(() => expect(writes).toHaveBeenCalledWith("replacement", "archive"));
  });

  it("offers only unambiguous UIDs in this placement with effective restore permission", async()=>{
    const row=(name:string, cluster:string, namespace:string, allowed=true, uid=name+"-uid")=>{
      const target={name,namespace,cluster,uid};
      return {target,access:{recovery:allowed?["restores.applyExisting"]:[]},resource:makeServer({metadata:target}),permissions:["*"]};
    };
    const local = (name: string, uid: string, allowed = true) => row(name, "local", "gameplane-games", allowed, uid);
    server.use(http.get("/fleet/servers",()=>HttpResponse.json({items:[
      row("allowed","local","gameplane-games"),row("other-cluster","east","gameplane-games"),
      row("allowed","east","gameplane-games"), row("allowed","local","another"),
      row("other-namespace","local","another"),row("blocked","local","gameplane-games",false),
      {...row("missing","local","gameplane-games"),access:undefined},
      local("no-uid", ""), local("blank-uid", " "), local("first", "repeated"), local("second", "repeated"),
      local("replaced", "old"), local("replaced", "new", false),
      {...local("mismatch", "pinned"), resource: makeServer({metadata:{name:"mismatch",uid:"replacement"}})},
    ]})));
    renderWithQuery(<RestoreDialog backup={makeBackup({})} onClose={()=>{}} />);
    await userEvent.click(screen.getByText("Select a server…"));
    await screen.findByRole("option",{name:"allowed"});
    expect(screen.getAllByRole("option")).toHaveLength(1);
  });

  it("requires reselection after the target's approved recovery point changes", async()=>{
    let uid="before";
    const posted=vi.fn();
    server.use(http.get("/servers",()=>HttpResponse.json({items:[makeServer({metadata:{name:"alpha"}})]})),
      http.get("/servers/alpha/access/recovery-options",()=>HttpResponse.json([{name:"daily",uid,approved:true}])),
      http.post("/restores",({request})=>{posted(request.headers.get("X-Gameplane-Destination-UID"));return HttpResponse.json({});}));
    const {client}=renderWithQuery(<RestoreDialog backup={makeBackup({})} defaultServer="alpha" onClose={()=>{}} />);
    const button=await screen.findByRole("button",{name:"Restore"});
    await waitFor(()=>expect(button).toBeEnabled());
    uid="changed";
    await act(()=>client.invalidateQueries({queryKey:["resource","local","gameplane-games","collection","backup-destinations"]}));
    await waitFor(()=>expect(button).toBeDisabled());
    expect(posted).not.toHaveBeenCalled();
    await userEvent.click(screen.getByText("Select a server…"));
    await userEvent.click(await screen.findByRole("option",{name:"alpha"}));
    await waitFor(()=>expect(button).toBeEnabled());
    await userEvent.click(button);
    await waitFor(()=>expect(posted).toHaveBeenCalledWith("changed"));
  });

  it("clears an already selected target when the live fleet read fails", async()=>{
    let denied=false;
    const target={name:"alpha",namespace:"gameplane-games",cluster:"local",uid:"alpha-uid"};
    server.use(http.get("/fleet/servers",()=>denied?new HttpResponse(null,{status:403}):HttpResponse.json({items:[
      {target,resource:makeServer({metadata:target}),access:{recovery:["restores.applyExisting"]},permissions:[]},
    ]})));
    const {client}=renderWithQuery(<RestoreDialog backup={makeBackup({})} defaultServer="alpha" onClose={()=>{}} />);
    const button=await screen.findByRole("button",{name:"Restore"});
    await waitFor(()=>expect(button).toBeEnabled());
    denied=true;
    await act(()=>client.invalidateQueries({queryKey:["fleet","servers"]}));
    await waitFor(()=>expect(button).toBeDisabled());
    expect(screen.getByText("Select a server…")).toBeVisible();
    denied=false;
    await act(()=>client.invalidateQueries({queryKey:["fleet","servers"]}));
    expect(button).toBeDisabled();
  });

  it.each([true,false])("pins the approved CSI destination only when it matches the copied policy (%s)",async matches=>{
    const posted=vi.fn();
    server.use(http.get("/servers",()=>HttpResponse.json({items:[
      makeServer({metadata:{name:"alpha"},spec:{backupPolicy:{schedule:"0 3 * * *",repoRef:{name:"policy",key:"repo"}}}}),
    ]})),http.get("/servers/alpha/access/recovery-options",()=>HttpResponse.json([{name:matches?"policy":"other",uid:"repo-uid",approved:true}])),
      http.post("/restores",({request})=>{posted(request.headers.get("X-Gameplane-Destination-UID"));return HttpResponse.json({});}));
    const backup = makeBackup({spec:{serverRef:{name:"alpha"},strategy:"volume-snapshot"}});
    const {client,rerender}=renderWithQuery(<RestoreDialog backup={backup} onClose={()=>{}}/>);
    const input = await screen.findByPlaceholderText(/my-restored-server/i);
    await userEvent.clear(input);
    await userEvent.type(input,"chosen");
    rerender(<QueryClientProvider client={client}><RestoreDialog backup={{...backup}} onClose={()=>{}}/></QueryClientProvider>);
    expect(input).toHaveValue("chosen");
    const button=screen.getByRole("button",{name:"Restore to new server"});
    await waitFor(()=>expect(button).toBeEnabled());
    await userEvent.click(button);
    await waitFor(()=>expect(posted).toHaveBeenCalledWith(matches?"repo-uid":null));
  });

  it.each([false, true])("does not authorize a replaced or ambiguous CSI source (original present %s)", async originalPresent=>{
    const backup = makeBackup({spec:{serverRef:{name:"alpha"},strategy:"volume-snapshot"}});
    const preview=vi.fn(()=>HttpResponse.json([{status:"permitted"}]));
    const items = [makeServer({metadata:{name:"alpha", uid:"replacement"}})];
    if (originalPresent) items.unshift(makeServer({metadata:{name:"alpha", uid:"alpha-uid"}}));
    server.use(http.get("/fleet/servers",()=>HttpResponse.json({items:items.map(resource => ({
      resource, target:{cluster:"local",namespace:"gameplane-games",name:"alpha",uid:resource.metadata.uid},permissions:["*"],
    }))})),
      http.post("/servers/alpha/access/preview",preview));
    const {client}=renderWithQuery(<RestoreDialog backup={backup} onClose={()=>{}}/>);
    const button=await screen.findByRole("button",{name:"Restore to new server"});
    await waitFor(()=>expect(client.getQueryState(["fleet","servers","",""])?.status).toBe("success"));
    expect(button).toBeDisabled();
    expect(preview).not.toHaveBeenCalled();
  });

  it("volume-snapshot backup restores into a new server", async () => {
    type RestoreBody = { spec?: { serverRef?: { name?: string } } };
    let postedName: string | undefined;
    server.use(
      http.get("/servers", () =>
        HttpResponse.json({ items: [makeServer({ metadata: { name: "alpha" } })] }),
      ),
      http.post("/restores", async ({ request }) => {
        postedName = ((await request.json()) as RestoreBody).spec?.serverRef?.name;
        return HttpResponse.json({});
      }),
    );
    const onClose = vi.fn();
    renderWithQuery(
      <RestoreDialog permissions={["*"]}
        backup={makeBackup({
          metadata: { name: "alpha-vs" },
          spec: { serverRef: { name: "alpha" }, strategy: "volume-snapshot" },
        })}
        defaultServer="alpha"
        onClose={onClose}
      />,
    );
    expect(await screen.findByText(/provisioned from this snapshot/i)).toBeInTheDocument();
    const input = screen.getByPlaceholderText(/my-restored-server/i) as HTMLInputElement;
    await waitFor(() => expect(input.value).toBe("alpha-restored"));
    const btn = screen.getByRole("button", { name: /restore to new server/i });
    await waitFor(() => expect(btn).toBeEnabled());
    await userEvent.click(btn);
    await waitFor(() => expect(onClose).toHaveBeenCalled());
    expect(postedName).toBe("alpha-restored");
  });

  it("volume-snapshot restore blocks a name that already exists", async () => {
    server.use(
      http.get("/servers", () =>
        HttpResponse.json({
          items: [
            makeServer({ metadata: { name: "alpha" } }),
            makeServer({ metadata: { name: "taken" } }),
          ],
        }),
      ),
    );
    renderWithQuery(
      <RestoreDialog permissions={["*"]}
        backup={makeBackup({
          metadata: { name: "alpha-vs" },
          spec: { serverRef: { name: "alpha" }, strategy: "volume-snapshot" },
        })}
        onClose={() => {}}
      />,
    );
    const input = await screen.findByPlaceholderText(/my-restored-server/i);
    await userEvent.clear(input);
    await userEvent.type(input, "taken");
    expect(await screen.findByText(/already exists/i)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /restore to new server/i })).toBeDisabled();
  });

  it("surfaces error when restore POST fails", async () => {
    server.use(
      http.get("/servers", () => HttpResponse.json({items: [makeServer({metadata: {name: "alpha"}})]})),
      http.post("/restores", () => HttpResponse.text("boom", { status: 500 })),
    );
    renderWithQuery(
      <RestoreDialog permissions={["*"]}
        backup={makeBackup({ metadata: { name: "x" } })}
        defaultServer="alpha"
        onClose={() => {}}
      />,
    );
    await screen.findByText(/Restore backup/i);
    const buttons = screen.getAllByRole("button");
    const restoreBtn = buttons.find((b) => /Restore$/.test(b.textContent ?? ""));
    if (!restoreBtn) throw new Error("Restore button not found");
    await waitFor(() => expect(restoreBtn).toBeEnabled());
    await userEvent.click(restoreBtn);
    await waitFor(() => expect(screen.getByText(/boom/)).toBeInTheDocument());
  });

  it("shows restic restore warning message", async () => {
    server.use(
      http.get("/servers", () =>
        HttpResponse.json({ items: [makeServer({ metadata: { name: "alpha" } })] }),
      ),
    );
    renderWithQuery(
      <RestoreDialog permissions={["*"]}
        backup={makeBackup({
          metadata: { name: "alpha-restic" },
          spec: { serverRef: { name: "alpha" }, strategy: "restic-snapshot" },
        })}
        defaultServer="alpha"
        onClose={() => {}}
      />,
    );
    await screen.findByText(/will be suspended/i);
    expect(screen.getByText(/overwrite all data/i)).toBeInTheDocument();
  });

  it("closes dialog on Escape", async () => {
    const onClose = vi.fn();
    server.use(
      http.get("/servers", () =>
        HttpResponse.json({ items: [makeServer({ metadata: { name: "alpha" } })] }),
      ),
    );
    renderWithQuery(
      <RestoreDialog permissions={["*"]}
        backup={makeBackup({ metadata: { name: "alpha-1" } })}
        onClose={onClose}
      />,
    );
    await screen.findByText(/Restore backup/i);
    expect(screen.getByRole("dialog")).toBeInTheDocument();
    await userEvent.keyboard("{Escape}");
    await waitFor(()=>expect(onClose).toHaveBeenCalled());
  });

  it("keeps restore confirmation open until the pending request succeeds", async () => {
    const onClose = vi.fn();
    const started = vi.fn();
    let finish!: () => void;
    const pending = new Promise<void>(resolve => { finish = resolve; });
    server.use(
      http.get("/servers", () =>
        HttpResponse.json({ items: [makeServer({ metadata: { name: "alpha" } })] }),
      ),
      http.post("/restores", async () => {
        started();
        await pending;
        return HttpResponse.json({});
      }),
    );
    renderWithQuery(
      <RestoreDialog permissions={["*"]}
        backup={makeBackup({ metadata: { name: "alpha-1" } })}
        defaultServer="alpha"
        onClose={onClose}
      />,
    );
    const restoreBtn = await screen.findByRole("button", { name: /Restore$/ });
    await waitFor(() => expect(restoreBtn).toBeEnabled());
    try {
      await userEvent.click(restoreBtn);
      await waitFor(() => expect(started).toHaveBeenCalledOnce());
      expect(restoreBtn).toBeDisabled();
      expect(screen.getByRole("button", { name: "Cancel" })).toBeDisabled();
      await userEvent.keyboard("{Escape}");
      expect(screen.getByRole("dialog", { name: "Restore backup" })).toBeVisible();
      expect(onClose).not.toHaveBeenCalled();
    } finally {
      finish();
    }
    await waitFor(() => expect(onClose).toHaveBeenCalledOnce());
  });

  it("volume-snapshot prefills server name with -restored suffix", async () => {
    server.use(
      http.get("/servers", () =>
        HttpResponse.json({ items: [makeServer({ metadata: { name: "alpha" } })] }),
      ),
    );
    renderWithQuery(
      <RestoreDialog permissions={["*"]}
        backup={makeBackup({
          metadata: { name: "alpha-vs" },
          spec: { serverRef: { name: "prod-server" }, strategy: "volume-snapshot" },
        })}
        onClose={() => {}}
      />,
    );
    const input = await screen.findByPlaceholderText(/my-restored-server/i);
    await waitFor(() => {
      expect((input as HTMLInputElement).value).toBe("prod-server-restored");
    });
  });

  it("restic restore uses defaultServer when provided", async () => {
    server.use(
      http.get("/servers", () =>
        HttpResponse.json({
          items: [
            makeServer({ metadata: { name: "alpha" } }),
            makeServer({ metadata: { name: "beta" } }),
          ],
        }),
      ),
    );
    renderWithQuery(
      <RestoreDialog permissions={["*"]}
        backup={makeBackup({
          metadata: { name: "backup-1" },
          spec: { serverRef: { name: "alpha" }, strategy: "restic-snapshot" as const },
        })}
        defaultServer="beta"
        onClose={() => {}}
      />,
    );
    // Wait for dialog to render and defaultServer to populate the target
    await screen.findByText(/Restore backup/i);
    // The selected server should be displayed in the trigger once the
    // servers list has loaded and the trigger label resolves against it.
    const trigger = screen.getAllByRole("button").find(b => b.getAttribute("id") === "target-server");
    if (!trigger) throw new Error("target-server trigger not found");
    await waitFor(() => {
      expect(trigger).toHaveTextContent("beta");
    });
  });

  it("shows danger variant for restic restore button", async () => {
    server.use(
      http.get("/servers", () =>
        HttpResponse.json({ items: [makeServer({ metadata: { name: "alpha" } })] }),
      ),
    );
    renderWithQuery(
      <RestoreDialog permissions={["*"]}
        backup={makeBackup({
          metadata: { name: "alpha-1" },
          spec: { serverRef: { name: "alpha" }, strategy: "restic-snapshot" as const },
        })}
        defaultServer="alpha"
        onClose={() => {}}
      />,
    );
    const buttons = screen.getAllByRole("button");
    const restoreBtn = buttons.find((b) => /Restore$/.test(b.textContent ?? ""));
    // HeroUI danger variant should be applied for restic restore
    expect(restoreBtn?.className).toContain("button--danger");
  });

  it("shows primary variant for volume-snapshot restore button", async () => {
    server.use(
      http.get("/servers", () =>
        HttpResponse.json({ items: [makeServer({ metadata: { name: "alpha" } })] }),
      ),
    );
    renderWithQuery(
      <RestoreDialog permissions={["*"]}
        backup={makeBackup({
          metadata: { name: "alpha-vs" },
          spec: { serverRef: { name: "alpha" }, strategy: "volume-snapshot" },
        })}
        onClose={() => {}}
      />,
    );
    const restoreBtn = await screen.findByRole("button", { name: /restore to new server/i });
    // HeroUI primary variant should be applied for volume-snapshot restore
    expect(restoreBtn?.className).toContain("button--primary");
  });

  it("updates target when backup changes", async () => {
    const onClose = vi.fn();
    server.use(
      http.get("/servers", () =>
        HttpResponse.json({ items: [makeServer({ metadata: { name: "alpha" } })] }),
      ),
    );
    const { client, rerender } = renderWithQuery(
      <RestoreDialog permissions={["*"]}
        backup={makeBackup({
          metadata: { name: "backup-1" },
          spec: { serverRef: { name: "alpha" }, strategy: "restic-snapshot" },
        })}
        defaultServer="alpha"
        onClose={onClose}
      />,
    );

    // Rerender with a different backup. RTL's `rerender` replaces the whole
    // previously-rendered tree (renderWithQuery wraps the initial element
    // manually rather than via RenderOptions.wrapper), so the
    // QueryClientProvider ancestor must be reapplied here or the dialog's
    // useQueryClient() call throws.
    rerender(
      <QueryClientProvider client={client}>
        <RestoreDialog permissions={["*"]}
          backup={makeBackup({
            metadata: { name: "backup-2" },
            spec: { serverRef: { name: "beta" }, strategy: "volume-snapshot" },
          })}
          defaultServer="alpha"
          onClose={onClose}
        />
      </QueryClientProvider>,
    );

    // Target should be updated to new server name with suffix
    const input = await screen.findByPlaceholderText(/my-restored-server/i);
    await waitFor(() => {
      expect((input as HTMLInputElement).value).toBe("beta-restored");
    });
  });

  it("clears target when backup is set to null", async () => {
    const onClose = vi.fn();
    server.use(
      http.get("/servers", () =>
        HttpResponse.json({ items: [makeServer({ metadata: { name: "alpha" } })] }),
      ),
    );
    const { client, rerender } = renderWithQuery(
      <RestoreDialog permissions={["*"]}
        backup={makeBackup({
          metadata: { name: "backup-1" },
          spec: { serverRef: { name: "alpha" }, strategy: "restic-snapshot" },
        })}
        defaultServer="alpha"
        onClose={onClose}
      />,
    );

    // See "updates target when backup changes" above — rerender must
    // reapply the QueryClientProvider wrapper itself.
    rerender(
      <QueryClientProvider client={client}>
        <RestoreDialog permissions={["*"]}
          backup={null}
          defaultServer="alpha"
          onClose={onClose}
        />
      </QueryClientProvider>,
    );

    // Dialog should not be visible
    expect(screen.queryByText(/Restore backup/i)).not.toBeInTheDocument();
  });
});
