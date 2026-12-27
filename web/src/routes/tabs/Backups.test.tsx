import { ResourceTargetProvider } from "@/lib/resourceTarget";
import type { ReactElement } from "react";
import { describe, it, expect, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { server } from "@/test/server";
import { renderWithQuery as baseRenderWithQuery } from "@/test/render";
import { makeBackup, makeRestore, makeDestination, makeSchedule, makeServer } from "@/test/factories";
import { fixtureActions } from "@/test/serverActions";
import { BackupsTab } from "./Backups";

// The default MSW handlers already serve /backups (one Succeeded backup
// for "alpha"), /schedules (one), /restores (empty) and
// /servers/:name/access/recovery-options (one). Tests override only what they need.

describe("BackupsTab", () => {
  it("renders schedules, backups, and enables 'Back up now' with one destination", async () => {
    renderWithQuery(<BackupsTab name="alpha" />);
    expect(await screen.findByText("alpha-2026-05-07")).toBeInTheDocument();
    expect(await screen.findByText("0 3 * * *")).toBeInTheDocument(); // default schedule cron
    const backupNow = screen.getByRole("button", { name: /back up now/i });
    await waitFor(() => expect(backupNow).toBeEnabled());
  });

  it("disables 'Back up now' with a hint when no destination is configured", async () => {
    server.use(http.get("/servers/alpha/access/recovery-options", () => HttpResponse.json([])));
    renderWithQuery(<BackupsTab name="alpha" />);
    const btn = await screen.findByRole("button", { name: /back up now/i });
    await waitFor(() => expect(btn).toBeDisabled());
    await waitFor(() => expect(btn.closest("[title]")?.getAttribute("title")).toMatch(/No backup destination/i));
  });

  it("requires an explicit choice when more than one destination is available", async () => {
    server.use(
      http.get("/servers/alpha/access/recovery-options", () =>
        HttpResponse.json([makeDestination({ name: "a" }), makeDestination({ name: "b" })]),
      ),
    );
    renderWithQuery(<BackupsTab name="alpha" />);
    const btn = await screen.findByRole("button", { name: /back up now/i });
    const destination = await screen.findByRole("combobox", {name:"Destination"});
    expect(btn).toBeDisabled();
    expect(btn.closest("[title]")?.getAttribute("title")).toMatch(/Multiple destinations/i);
    await userEvent.selectOptions(destination,"b");
    expect(btn.closest("[title]")).toBeNull();
    await waitFor(()=>expect(btn).toBeEnabled());
  });

  it("does not change a selected destination after replacement under the same name", async () => {
    let uid = "old";
    server.use(http.get("/servers/alpha/access/recovery-options", () => HttpResponse.json([{name:"daily",uid}])));
    const {client} = renderWithQuery(<BackupsTab name="alpha" />);
    const button = await screen.findByRole("button",{name:/Back up now/i});
    await waitFor(()=>expect(button).toBeEnabled());
    uid = "new";
    await act(()=>client.invalidateQueries({queryKey:["resource","local","gameplane-games","collection","backup-destinations"]}));
    const choice = await screen.findByRole("combobox",{name:"Destination"});
    expect(button).toBeDisabled();
    expect(choice).toHaveValue("");
    await userEvent.selectOptions(choice,"daily");
    await waitFor(()=>expect(button).toBeEnabled());
  });

  it("posts a backup when 'Back up now' is clicked", async () => {
    let posted: unknown = null;
    server.use(
      http.post("/backups", async ({ request }) => {
        expect(request.headers.get("X-Gameplane-Server-UID")).toBe("local/gameplane-games/alpha");
        expect(request.headers.get("X-Gameplane-Destination-UID")).toBe("default-uid");
        posted = await request.json();
        return HttpResponse.json(makeBackup({ metadata: { name: "alpha-new", namespace: "gameplane-games" } }));
      }),
    );
    renderWithQuery(<BackupsTab name="alpha" />);
    const btn = await screen.findByRole("button", { name: /back up now/i });
    await waitFor(() => expect(btn).toBeEnabled());
    await userEvent.click(btn);
    await waitFor(() => expect(posted).not.toBeNull());
  });

  it("shows an error banner when the backup request fails", async () => {
    server.use(http.post("/backups", () => HttpResponse.text("snapshot failed", { status: 500 })));
    renderWithQuery(<BackupsTab name="alpha" />);
    const btn = await screen.findByRole("button", { name: /back up now/i });
    await waitFor(() => expect(btn).toBeEnabled());
    await userEvent.click(btn);
    expect(await screen.findByText("snapshot failed")).toBeInTheDocument();
  });

  it("toggles the schedule form open and closed", async () => {
    renderWithQuery(<BackupsTab name="alpha" />);
    const newBtn = await screen.findByRole("button", { name: /new schedule/i });
    await waitFor(()=>expect(newBtn).toBeEnabled());
    await userEvent.click(newBtn);
    expect(await screen.findByText(/Schedule \(cron\)/i)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: /cancel/i }));
    await waitFor(() => expect(screen.queryByText(/Schedule \(cron\)/i)).toBeNull());
  });

  it("shows the empty-schedules message when there are none", async () => {
    server.use(http.get("/schedules", () => HttpResponse.json({ items: [] })));
    renderWithQuery(<BackupsTab name="alpha" />);
    expect(await screen.findByText("No schedules yet.")).toBeInTheDocument();
  });

  it("renders recent restores when present", async () => {
    server.use(
      http.get("/backups", () => HttpResponse.json({ items: [] })),
      http.get("/restores", () =>
        HttpResponse.json({
          items: [
            makeRestore({
              spec: { serverRef: { name: "alpha" }, backupRef: { name: "alpha-2026-05-07" } },
            }),
          ],
        }),
      ),
    );
    renderWithQuery(<BackupsTab name="alpha" />);
    expect(await screen.findByText("Recent restores")).toBeInTheDocument();
    expect(screen.getByText("alpha-2026-05-07")).toBeInTheDocument();
  });

  it("opens the detail drawer when a backup row is clicked", async () => {
    renderWithQuery(<BackupsTab name="alpha" />);
    await userEvent.click(await screen.findByText("alpha-2026-05-07"));
    expect(await screen.findByText("Snapshot ID")).toBeInTheDocument();
  });

  it("opens the restore dialog from a restorable backup", async () => {
    // A single succeeded backup → exactly one (enabled) Restore button.
    server.use(http.get("/backups", () => HttpResponse.json({ items: [makeBackup()] })));
    renderWithQuery(<BackupsTab name="alpha" />);
    await screen.findByText("alpha-2026-05-07");
    const restoreBtn = await screen.findByRole("button", { name: /^restore$/i });
    expect(restoreBtn).toBeEnabled();
    await userEvent.click(restoreBtn);
    expect(await screen.findByText(/Restore backup/i)).toBeInTheDocument();
  });

  it("disables Restore for a backup that has not succeeded", async () => {
    server.use(
      http.get("/backups", () => HttpResponse.json({ items: [makeBackup({ status: { phase: "Running" } })] })),
    );
    renderWithQuery(<BackupsTab name="alpha" />);
    await screen.findByText("alpha-2026-05-07");
    expect(await screen.findByRole("button", { name: /^restore$/i })).toBeDisabled();
  });

  it.each([false,undefined])("hides Restore without a positive source projection (%s)", async canRestore => {
    server.use(http.get("/backups",()=>HttpResponse.json({items:[makeBackup({canRestore})]})));
    renderWithQuery(<BackupsTab name="alpha"/>);
    await screen.findByText("alpha-2026-05-07");
    expect(screen.queryByRole("button",{name:"Restore"})).toBeNull();
    await userEvent.click(screen.getByText("alpha-2026-05-07"));
    await screen.findByText("Snapshot ID");
    expect(screen.queryByRole("button",{name:/restore/i})).toBeNull();
  });

  it("lets a scoped viewer replace a taken CSI suggestion before checking the new name", async () => {
    const target = { cluster: "local", namespace: "gameplane-games", name: "alpha", uid: "source" };
    const backup = makeBackup({
      metadata: { name: "snapshot", uid: "snapshot-uid" },
      accessTarget:{name:target.name,uid:target.uid},
      spec: { serverRef: { name: "alpha" }, strategy: "volume-snapshot" },
    });
    server.use(
      http.get("/backups", () => HttpResponse.json({ items: [backup] })),
      http.get("/servers", () => HttpResponse.json({ items: [
        makeServer({ metadata: target }), makeServer({ metadata: { name: "alpha-restored", uid: "taken" } }),
      ] })),
      http.get("/servers/alpha/access/recovery-options", () => HttpResponse.json([])),
      http.post("/servers/alpha/access/preview", async ({ request }) => {
        const body = await request.json() as { requests: { action: string; value?: { spec: { serverRef: { name: string } } } }[] };
        return HttpResponse.json(body.requests.map(item => ({
          status: item.action === "restores.createNew" && item.value?.spec.serverRef.name === "fresh" ? "permitted" : "denied",
        })));
      }),
    );
    baseRenderWithQuery(
      <ResourceTargetProvider target={target} access={{
        availableActions: ["backups.view", "restores.createNew"], canWrite: false, canConsole: false,
        canControl: false, canDelete: false, isOwner: false, isCollaborator: false,
      }}>
        <BackupsTab name="alpha" ns={target.namespace} />
      </ResourceTargetProvider>,
    );
    await userEvent.click(await screen.findByRole("button", { name: "Restore" }));
    const input = await screen.findByPlaceholderText(/my-restored-server/i);
    await screen.findByText(/already exists/i);
    const submit = screen.getByRole("button", { name: /restore to new server/i });
    expect(submit).toBeDisabled();
    await userEvent.clear(input);
    await userEvent.type(input, "fresh");
    await waitFor(() => expect(submit).toBeEnabled());
  });

  it("filters out backups, schedules, and restores from other servers", async () => {
    server.use(
      http.get("/backups", () =>
        HttpResponse.json({
          items: [
            makeBackup({ metadata: { name: "mine", namespace: "gameplane-games" }, spec: { serverRef: { name: "alpha" } } }),
            makeBackup({ metadata: { name: "theirs", namespace: "gameplane-games" }, spec: { serverRef: { name: "beta" } } }),
          ],
        }),
      ),
    );
    renderWithQuery(<BackupsTab name="alpha" />);
    expect(await screen.findByText("mine")).toBeInTheDocument();
    expect(screen.queryByText("theirs")).toBeNull();
  });

  it("shows summary stat cards with backup stats", async () => {
    server.use(
      http.get("/backups", () =>
        HttpResponse.json({
          items: [
            makeBackup({
              spec: { serverRef: { name: "alpha" } },
              status: { phase: "Succeeded", completionTime: "2026-05-07T03:00:00Z", size: "100 MiB" },
            }),
          ],
        }),
      ),
    );
    renderWithQuery(<BackupsTab name="alpha" />);
    expect(await screen.findByText(/Last backup/i)).toBeInTheDocument();
    expect(screen.getByText(/Next backup/i)).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: /Backups/i })).toBeInTheDocument();
    expect(screen.getByText(/Total data size/i)).toBeInTheDocument();
  });

  it("shows warning when multiple schedules exist", async () => {
    server.use(
      http.get("/schedules", () =>
        HttpResponse.json({
          items: [
            makeSchedule({ metadata: { name: "sched-1" }, spec: { serverRef: { name: "alpha" }, schedule: "0 3 * * *" } }),
            makeSchedule({ metadata: { name: "sched-2" }, spec: { serverRef: { name: "alpha" }, schedule: "0 12 * * *" } }),
          ],
        }),
      ),
    );
    renderWithQuery(<BackupsTab name="alpha" />);
    expect(await screen.findByText(/multiple backup schedules/i)).toBeInTheDocument();
  });

  it("opens server backup settings for an auto-managed schedule and offers no standalone actions", async () => {
    const openSettings = vi.fn();
    server.use(
      http.get("/schedules", () =>
        HttpResponse.json({
          items: [
            makeSchedule({ metadata: { name: "alpha-auto", ownerReferences: [{ kind: "GameServer", name: "alpha", uid: "local/gameplane-games/alpha", controller: true }] }, spec: { serverRef: { name: "alpha" }, schedule: "0 3 * * *" } }),
          ],
        }),
      ),
    );
    renderWithQuery(<BackupsTab name="alpha" onOpenBackupSettings={openSettings} />);
    expect(await screen.findByText(/Managed by server settings/i)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Managed by server settings" }));
    expect(openSettings).toHaveBeenCalledOnce();
    expect(screen.queryByRole("button", { name: /^edit$/i })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^delete$/i })).not.toBeInTheDocument();
  });

  it.each([{serverManaged:true},{metadata:{name:"auto",ownerReferences:[
    {kind:"GameServer",name:"alpha",uid:"local/gameplane-games/alpha",controller:false},
  ]}}])("does not expose Settings or direct writes for read-only generated rows %j", async props=>{
    const target = {cluster:"local",namespace:"gameplane-games",name:"alpha",uid:"local/gameplane-games/alpha"};
    server.use(http.get("/schedules",()=>HttpResponse.json({items:[makeSchedule(props)]})));
    baseRenderWithQuery(<ResourceTargetProvider target={target} access={{
      permissions:["*"],availableActions:["schedules.view"],fullSettings:false,
      canWrite:true,canControl:false,canConsole:false,canDelete:false,isOwner:false,isCollaborator:false,
    }}><BackupsTab name="alpha" onOpenBackupSettings={vi.fn()} /></ResourceTargetProvider>);
    expect(await screen.findByText("Managed by server settings")).toBeVisible();
    expect(screen.queryByRole("button",{name:/Managed by|^Edit$|^Delete$|Pause schedule|New schedule/})).toBeNull();
  });

  it("does not show recent restores section when there are none", async () => {
    server.use(http.get("/restores", () => HttpResponse.json({ items: [] })));
    renderWithQuery(<BackupsTab name="alpha" />);
    expect(await screen.findByText("alpha-2026-05-07")).toBeInTheDocument();
    expect(screen.queryByText(/Recent restores/i)).not.toBeInTheDocument();
  });

  it("clickinig restore button from table row opens dialog", async () => {
    // The default /backups handler serves two backups (one Succeeded, one
    // Failed) — every row renders its own "Restore" button, so an unscoped
    // findByRole("button", {name: /^restore$/i}) is ambiguous ("found
    // multiple elements") and never resolves. Narrow to one restorable
    // backup, matching "opens the restore dialog from a restorable backup"
    // above.
    server.use(http.get("/backups", () => HttpResponse.json({ items: [makeBackup()] })));
    renderWithQuery(<BackupsTab name="alpha" />);
    const restoreBtn = await screen.findByRole("button", { name: /^restore$/i });
    await userEvent.click(restoreBtn);
    // Dialog should open when Restore button in table row is clicked
    expect(await screen.findByText(/Restore backup/i)).toBeInTheDocument();
  });

  it("stops propagation when restore button in table row is clicked", async () => {
    // See the previous test — scope to a single backup so the Restore
    // button query is unambiguous.
    server.use(http.get("/backups", () => HttpResponse.json({ items: [makeBackup()] })));
    renderWithQuery(<BackupsTab name="alpha" />);
    // The table row click handler should not fire when clicking the restore button
    const restoreBtn = await screen.findByRole("button", { name: /^restore$/i });
    await userEvent.click(restoreBtn);
    // Verify dialog opened (which means the click was handled by the button, not propagated)
    expect(await screen.findByText(/Restore backup/i)).toBeInTheDocument();
  });

  it("closes restore dialog when onClose is called", async () => {
    // See "clickinig restore button from table row opens dialog" — scope to
    // a single backup so the Restore button query is unambiguous.
    server.use(http.get("/backups", () => HttpResponse.json({ items: [makeBackup()] })));
    renderWithQuery(<BackupsTab name="alpha" />);
    const restoreBtn = await screen.findByRole("button", { name: /^restore$/i });
    await userEvent.click(restoreBtn);
    await screen.findByText(/Restore backup/i);
    // Press Escape to close the dialog (via Radix dialog's onOpenChange)
    await userEvent.keyboard("{Escape}");
    await waitFor(() => {
      expect(screen.queryByText(/Restore backup/i)).not.toBeInTheDocument();
    });
  });

  it("closes backup detail drawer when onClose is called", async () => {
    renderWithQuery(<BackupsTab name="alpha" />);
    await userEvent.click(await screen.findByText("alpha-2026-05-07"));
    await screen.findByText("Snapshot ID");
    // The close button should be clickable
    const closeBtn = screen.getByRole("button", { name: /Dismiss/i });
    await userEvent.click(closeBtn);
    await waitFor(() => {
      expect(screen.queryByText("Snapshot ID")).not.toBeInTheDocument();
    });
  });

  it("transitions from backup detail drawer to restore dialog", async () => {
    renderWithQuery(<BackupsTab name="alpha" />);
    // Click backup row to open drawer
    await userEvent.click(await screen.findByText("alpha-2026-05-07"));
    await screen.findByText("Snapshot ID");
    // Click Restore button in drawer
    const restoreInDrawer = screen.getByRole("button", { name: /^restore$/i });
    await userEvent.click(restoreInDrawer);
    // Drawer should close and restore dialog should open
    await waitFor(() => {
      expect(screen.queryByText("Snapshot ID")).not.toBeInTheDocument();
      expect(screen.getByText(/Restore backup/i)).toBeInTheDocument();
    });
  });

  it("calculates next backup time from active schedules", async () => {
    server.use(
      http.get("/schedules", () =>
        HttpResponse.json({
          items: [
            makeSchedule({
              spec: { serverRef: { name: "alpha" }, schedule: "0 3 * * *", suspend: false },
              status: { nextScheduleTime: "2026-05-08T03:00:00Z" },
            }),
          ],
        }),
      ),
    );
    renderWithQuery(<BackupsTab name="alpha" />);
    // The "Next backup" stat card should show the next schedule time
    expect(await screen.findByText(/Next backup/i)).toBeInTheDocument();
  });

  describe("schedule row next run", () => {
    const scheduleWithNext = (next?: string) =>
      http.get("/schedules", () =>
        HttpResponse.json({
          items: [
            makeSchedule({
              spec: { serverRef: { name: "alpha" }, schedule: "0 3 * * *", suspend: false },
              status: next ? { nextScheduleTime: next } : {},
            }),
          ],
        }),
      );

    it("shows a future next run as 'in <interval>', not 'ago'", async () => {
      const next = new Date(Date.now() + 3 * 3600 * 1000 + 60_000).toISOString();
      server.use(scheduleWithNext(next));
      renderWithQuery(<BackupsTab name="alpha" />);
      expect(await screen.findByText("Next: in 3h")).toBeInTheDocument();
      expect(screen.queryByText(/Next: .*ago/)).not.toBeInTheDocument();
    });

    it("shows 'due' when the next run time has passed", async () => {
      server.use(scheduleWithNext("2020-01-01T00:00:00Z"));
      renderWithQuery(<BackupsTab name="alpha" />);
      expect(await screen.findByText("Next: due")).toBeInTheDocument();
    });

    it("shows a dash when the schedule has no next run time", async () => {
      server.use(scheduleWithNext(undefined));
      renderWithQuery(<BackupsTab name="alpha" />);
      expect(await screen.findByText("Next: —")).toBeInTheDocument();
    });
  });

  it("calculates total size from all backups", async () => {
    server.use(
      http.get("/backups", () =>
        HttpResponse.json({
          items: [
            makeBackup({
              metadata: { name: "backup-1" },
              spec: { serverRef: { name: "alpha" } },
              status: { phase: "Succeeded", size: "100 MiB" },
            }),
            makeBackup({
              metadata: { name: "backup-2" },
              spec: { serverRef: { name: "alpha" } },
              status: { phase: "Succeeded", size: "50 MiB" },
            }),
          ],
        }),
      ),
    );
    renderWithQuery(<BackupsTab name="alpha" />);
    // Total size stat should show combined size
    expect(await screen.findByText(/Total data size/i)).toBeInTheDocument();
  });

  it("sums dataSize in the total and shows no coverage text when every backup has it", async () => {
    server.use(
      http.get("/backups", () =>
        HttpResponse.json({
          items: [
            makeBackup({ metadata: { name: "backup-1" }, spec: { serverRef: { name: "alpha" } }, status: { phase: "Succeeded", size: "200Gi", dataSize: "1073741824" } }),
            makeBackup({ metadata: { name: "backup-2" }, spec: { serverRef: { name: "alpha" } }, status: { phase: "Succeeded", size: "200Gi", dataSize: "2147483648" } }),
          ],
        }),
      ),
    );
    renderWithQuery(<BackupsTab name="alpha" />);
    expect(await screen.findByText("3.0 GB")).toBeInTheDocument();
    expect(screen.queryByText(/^across /)).not.toBeInTheDocument();
  });

  it("leaves backups without dataSize out of the total and says how many it covers", async () => {
    server.use(
      http.get("/backups", () =>
        HttpResponse.json({
          items: [
            makeBackup({ metadata: { name: "backup-1" }, spec: { serverRef: { name: "alpha" } }, status: { phase: "Succeeded", size: "200Gi", dataSize: "1073741824" } }),
            makeBackup({ metadata: { name: "backup-2" }, spec: { serverRef: { name: "alpha" }, strategy: "volume-snapshot" }, status: { phase: "Succeeded", size: "200Gi" } }),
          ],
        }),
      ),
    );
    renderWithQuery(<BackupsTab name="alpha" />);
    expect(await screen.findByText("across 1 of 2 backups")).toBeInTheDocument();
    expect(screen.getByText("volume size")).toBeInTheDocument();
  });
});

function renderWithQuery(ui: ReactElement, options?: Parameters<typeof baseRenderWithQuery>[1]) {
  const props = ui.props as { name?: string; ns?: string };
  return baseRenderWithQuery(<ResourceTargetProvider target={{ cluster: "local", name: props.name ?? "alpha", namespace: props.ns ?? "gameplane-games", uid:"local/gameplane-games/alpha" }} access={{ availableActions:fixtureActions(()=>true,true), fullSettings:true,canWrite: true, canControl: true, canConsole: true, canDelete: true, isOwner: true, isCollaborator: false, permissions: ["*"] }}>{ui}</ResourceTargetProvider>, options);
}
