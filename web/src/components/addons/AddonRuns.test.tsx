// Installing and upgrading add-ons from the panel (spec 058, User Story 6):
// who gets the buttons, what each form sends, and how a run is shown.
import { afterEach, describe, expect, it } from "vitest";
import { http, HttpResponse } from "msw";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { helmCommand, makeAddonList, withInstaller } from "@/test/addonFactories";
import type { AddonList as AddonListBody, AddonRun, AddonRunRequest } from "@/types";
import { AddonList } from "./AddonList";
import { ADDON_FORMS, settingsOf } from "./forms";
import { startedAgo } from "./model";

afterEach(() => server.resetHandlers());

function serve(body: AddonListBody) {
  server.use(http.get("/admin/addons", () => HttpResponse.json(body)));
  renderWithQuery(<AddonList />);
}
const row = async (name: string) => within(await screen.findByTestId(`addon-${name}`));
const run = (over: Partial<AddonRun> = {}): AddonRun =>
  ({ action: "install", state: "running", requestedBy: "admin", startedAt: new Date().toISOString(), ...over });

/** Records each request to start a run; the list then shows it as running. */
function acceptRuns(list: AddonListBody) {
  const asked: { name: string; body: AddonRunRequest }[] = [];
  let current = list;
  server.use(
    http.get("/admin/addons", () => HttpResponse.json(current)),
    http.post("/admin/addons/:name/runs", async ({ request, params }) => {
      const body = (await request.json()) as AddonRunRequest;
      asked.push({ name: String(params.name), body });
      current = { ...current, addons: current.addons.map((a) => (a.name === params.name ? { ...a, action: undefined, run: run({ action: body.action }) } : a)) };
      return new HttpResponse(null, { status: 202 });
    }),
  );
  return asked;
}

describe("AddonList with installing from the panel", () => {
  it("installs an add-on with the answers of its form and shows the run", async () => {
    const user = userEvent.setup();
    const asked = acceptRuns(withInstaller(makeAddonList()));
    renderWithQuery(<AddonList />);
    await user.click((await row("dns")).getByRole("button", { name: "Install DNS" }));
    const dialog = within(await screen.findByRole("dialog"));
    expect(dialog.getByText(/with version 0\.8\.0, in the namespace gameplane-system/)).toBeInTheDocument();
    expect(dialog.queryByText("Address of the hosted name server")).toBeNull();

    await user.click(dialog.getByRole("button", { name: "Install" }));
    expect(await dialog.findByRole("alert")).toHaveTextContent("Fill in every field that is not marked optional.");
    expect(asked).toHaveLength(0);

    await user.click(dialog.getByRole("checkbox", { name: "Hosted by Gameplane" }));
    await user.click(dialog.getByRole("checkbox", { name: "Cloudflare" }));
    await user.click(dialog.getByRole("radio", { name: "NodePort" }));
    await user.click(dialog.getByRole("button", { name: "Install" }));

    const dns = await row("dns");
    expect(await dns.findByText("Installing")).toBeInTheDocument();
    expect(asked).toEqual([{ name: "dns", body: { action: "install", settings: { providers: "cloudflare,zone", zoneServiceType: "NodePort" } } }]);
    expect(dns.getByText(/^Started by admin/)).toBeInTheDocument();
    expect(dns.queryByRole("button")).toBeNull();
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("upgrades after a confirmation and sends no settings", async () => {
    const user = userEvent.setup();
    const asked = acceptRuns(withInstaller(makeAddonList({ sftp: { version: "0.7.0", state: "behind", upgradeCommand: helmCommand("upgrade", "sftp") } })));
    renderWithQuery(<AddonList />);
    const sftp = await row("sftp");
    expect(sftp.getByText(/Upgrade it here or with this command/)).toBeInTheDocument();
    await user.click(sftp.getByRole("button", { name: "Upgrade SFTP" }));
    const dialog = within(await screen.findByRole("dialog"));
    expect(dialog.getByText("From 0.7.0 to 0.8.0, the version of this panel.")).toBeInTheDocument();
    await user.click(dialog.getByRole("button", { name: "Upgrade" }));
    expect(await sftp.findByText("Upgrading")).toBeInTheDocument();
    expect(asked).toEqual([{ name: "sftp", body: { action: "upgrade" } }]);
  });

  it("keeps the dialog open with the reason when the panel refuses", async () => {
    const user = userEvent.setup();
    server.use(http.post("/admin/addons/telemetry-receiver/runs", () =>
      HttpResponse.json({ error: 'setting "storageSize": must be a size such as 1Gi' }, { status: 400 })));
    serve(withInstaller(makeAddonList()));
    await user.click((await row("telemetry-receiver")).getByRole("button", { name: "Install Telemetry receiver" }));
    const dialog = within(await screen.findByRole("dialog"));
    await user.type(dialog.getByRole("textbox", { name: "Storage size" }), "big");
    await user.click(dialog.getByRole("button", { name: "Install" }));
    expect(await dialog.findByRole("alert")).toHaveTextContent("must be a size such as 1Gi");
    await user.click(dialog.getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("shows why a run failed and offers to try again", async () => {
    const user = userEvent.setup();
    serve(withInstaller(makeAddonList({
      "audit-syslog-bridge": { version: "", installed: false, state: "", installCommand: helmCommand("install", "audit-syslog-bridge"), run: run({ state: "failed", error: "context deadline exceeded" }) },
      sftp: { action: "upgrade", run: run({ action: "upgrade", state: "failed", error: "no" }) },
    })));
    const bridge = await row("audit-syslog-bridge");
    expect(bridge.getByText("Install failed")).toBeInTheDocument();
    expect(bridge.getByText("Helm could not finish: context deadline exceeded")).toBeInTheDocument();
    expect((await row("sftp")).getByText("Upgrade failed")).toBeInTheDocument();
    await user.click(bridge.getByRole("button", { name: "Try again: Syslog bridge" }));
    expect(await screen.findByRole("dialog")).toHaveTextContent("Install Syslog bridge");
  });

  it("leaves an add-on alone that another tool manages", async () => {
    serve(withInstaller(makeAddonList({ monitoring: { version: "0.7.0", state: "behind", manager: "argocd", upgradeCommand: helmCommand("upgrade", "monitoring") } })));
    const monitoring = await row("monitoring");
    expect(monitoring.getByText("This add-on is older than the panel (0.8.0).")).toBeInTheDocument();
    expect(monitoring.getByText("Argo CD manages this add-on. Change its version there.")).toBeInTheDocument();
    expect(monitoring.queryByRole("button")).toBeNull();
  });

  it("names the tool that manages an add-on in every state", async () => {
    serve(withInstaller(makeAddonList({
      monitoring: { version: "0.8.0", state: "ok", manager: "argocd" },
      sftp: { version: "0.9.0", state: "ahead", manager: "flux" },
      dns: { version: "", state: "unreadable", manager: "other" },
    })));
    expect((await row("monitoring")).getByText("Argo CD manages this add-on. Change its version there.")).toBeInTheDocument();
    expect((await row("sftp")).getByText("Flux manages this add-on. Change its version there.")).toBeInTheDocument();
    expect((await row("dns")).getByText("Another tool manages this add-on. Change its version there.")).toBeInTheDocument();
  });

  it("gives only the commands to an administrator who is not the main admin", async () => {
    serve({ ...makeAddonList(), install: { available: true, allowed: false, namespace: "gameplane-system" } });
    const dns = await row("dns");
    expect(dns.getAllByRole("button")).toHaveLength(1);
    expect(dns.getByText(helmCommand("install", "dns"))).toBeInTheDocument();
    expect(screen.getByText(/Run the commands with Helm/)).toBeInTheDocument();
  });

  it("says so when the installer does not answer", async () => {
    serve({ ...makeAddonList(), install: { available: false, allowed: true, namespace: "gameplane-system" } });
    expect(await screen.findByText(/the installer in the cluster does not answer/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Install DNS" })).toBeNull();
  });
});

describe("settingsOf", () => {
  it("sends the drawn defaults and leaves empty optional answers out", () => {
    expect(settingsOf(ADDON_FORMS.sftp, { publicAddress: "  " })).toEqual({ serviceType: "LoadBalancer" });
    expect(settingsOf(ADDON_FORMS["audit-syslog-bridge"], { collectorAddress: " logs.example.org:6514 " }))
      .toEqual({ collectorAddress: "logs.example.org:6514", protocol: "tls" });
    expect(settingsOf(ADDON_FORMS["mcp-server"], {})).toEqual({});
  });

  it("needs the required answers and drops one that is no longer shown", () => {
    expect(settingsOf(ADDON_FORMS.monitoring, { releaseLabel: "x" })).toBeNull();
    expect(settingsOf(ADDON_FORMS.dns, { providers: "ovh", zoneServiceType: "NodePort" })).toEqual({ providers: "ovh" });
  });
});

describe("startedAgo", () => {
  const at = "2026-12-26T15:00:00Z";
  it.each([[20_000, [-20, "second"]], [125_000, [-2, "minute"]], [-5_000, [0, "second"]]])("after %i ms", (ms, want) => {
    expect(startedAgo(at, Date.parse(at) + ms)).toEqual(want);
  });
});
