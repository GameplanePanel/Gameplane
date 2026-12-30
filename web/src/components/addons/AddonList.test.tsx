// Add-ons card of Admin settings (spec 058, T094): each state of an add-on,
// the command and its copy button, and a list that cannot be loaded.
import { afterEach, describe, expect, it, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { helmCommand, makeAddonList } from "@/test/addonFactories";
import type { AddonList as AddonListBody } from "@/types";
import { AddonList } from "./AddonList";

afterEach(() => {
  server.resetHandlers();
  vi.restoreAllMocks();
});

function serve(body: AddonListBody) {
  server.use(http.get("/admin/addons", () => HttpResponse.json(body)));
  renderWithQuery(<AddonList />);
}
const row = async (name: string) => within(await screen.findByTestId(`addon-${name}`));

describe("AddonList", () => {
  it("lists the seven add-ons, each missing one with its install command", async () => {
    serve(makeAddonList());
    await row("dns");
    expect(screen.getAllByRole("listitem")).toHaveLength(7);
    expect(screen.getAllByText("Not installed")).toHaveLength(7);
    expect((await row("mcp-server")).getByText(helmCommand("install", "mcp-server"))).toBeInTheDocument();
  });

  it("shows the version of an installed add-on and no command", async () => {
    serve(makeAddonList({ sftp: {} }));
    const sftp = await row("sftp");
    expect(sftp.getByText("Installed")).toBeInTheDocument();
    expect(sftp.getByText("0.8.0")).toBeInTheDocument();
    expect(sftp.queryByRole("button")).toBeNull();
  });

  it("gives the upgrade command of an add-on that is behind the panel", async () => {
    serve(makeAddonList({ sftp: { version: "0.7.0", state: "behind", upgradeCommand: helmCommand("upgrade", "sftp") } }));
    const sftp = await row("sftp");
    expect(sftp.getByText("Needs upgrade")).toBeInTheDocument();
    expect(sftp.getByText("0.7.0")).toBeInTheDocument();
    expect(sftp.getByText(/older than the panel \(0\.8\.0\)/)).toBeInTheDocument();
    expect(sftp.getByText(helmCommand("upgrade", "sftp"))).toBeInTheDocument();
  });

  it("explains an add-on that is newer than the panel or unreadable, without a command", async () => {
    serve(makeAddonList({ dns: { version: "0.9.0", state: "ahead" }, monitoring: { version: "", state: "unreadable" } }));
    const dns = await row("dns");
    expect(dns.getByText("Newer than panel")).toBeInTheDocument();
    expect(dns.getByText(/newer than the panel \(0\.8\.0\)/)).toBeInTheDocument();
    expect(dns.queryByRole("button")).toBeNull();
    const monitoring = await row("monitoring");
    expect(monitoring.getByText("Unreadable")).toBeInTheDocument();
    expect(monitoring.getByText(/cannot read what this add-on reports/)).toBeInTheDocument();
    expect(monitoring.queryByRole("button")).toBeNull();
  });

  it("copies the command and says so", async () => {
    const user = userEvent.setup();
    const write = vi.spyOn(navigator.clipboard, "writeText").mockResolvedValue();
    serve(makeAddonList());
    const dns = await row("dns");
    await user.click(dns.getByRole("button", { name: "Copy the command for DNS" }));
    expect(write).toHaveBeenCalledWith(helmCommand("install", "dns"));
    expect(await dns.findByRole("status")).toHaveTextContent("Copied");
  });

  it("tells the admin to copy by hand when the browser refuses the clipboard", async () => {
    const user = userEvent.setup();
    vi.spyOn(navigator.clipboard, "writeText").mockRejectedValue(new Error("denied"));
    serve(makeAddonList());
    const dns = await row("dns");
    await user.click(dns.getByRole("button", { name: "Copy the command for DNS" }));
    expect(await dns.findByText(/Could not copy/)).toBeInTheDocument();
  });

  it("offers a retry when the list cannot be loaded", async () => {
    server.use(http.get("/admin/addons", () => new HttpResponse("boom", { status: 500 })));
    renderWithQuery(<AddonList />);
    expect(await screen.findByText("Could not load the add-ons.")).toBeInTheDocument();
  });
});
