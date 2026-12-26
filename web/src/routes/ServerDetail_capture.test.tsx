import { describe, it, expect, vi, beforeEach } from "vitest";
import { http, HttpResponse } from "msw";
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { resourceKey } from "@/lib/resourceTarget";
import { server } from "@/test/server";
import { makeClient, renderWithQuery } from "@/test/render";
import { detailView, makeServer, ServerDetailPage } from "@/test/serverDetailFixture";

describe("ServerDetailPage capture tab", () => {
  beforeEach(() => { detailView.captureEnabled = true; });
  it("lands a legacy Events link on the Overview event section, including during startup", async () => {
    detailView.search = {ns: "gameplane-games", tab: "events"};
    server.use(http.get("/servers/alpha", () => HttpResponse.json(makeServer({status: {phase: "Starting", startedAt: undefined}}))));
    renderWithQuery(<ServerDetailPage />);
    expect(await screen.findByText("overview-tab")).toHaveAttribute("data-reveal-events", "true");
    expect(screen.getByRole("tab", {name: "Overview"})).toHaveAttribute("aria-selected", "true");
    expect(screen.queryByRole("tab", {name: "Events"})).not.toBeInTheDocument();
  });

  it("renders the Capture tab between Backups and Settings", async () => {
    server.use(http.get("/servers/alpha", () => HttpResponse.json(makeServer({spec: {capture: {enabled: true}}}))));
    renderWithQuery(<ServerDetailPage />);
    const nav = await screen.findByRole("tablist", { name: "Server detail tabs" });
    await screen.findByRole("tab", { name: "Capture" });
    const labels = within(nav)
      .getAllByRole("tab")
      .map((b) => b.textContent);
    const backupsIdx = labels.indexOf("Backups");
    const captureIdx = labels.indexOf("Capture");
    const settingsIdx = labels.indexOf("Settings");
    expect(backupsIdx).toBeGreaterThanOrEqual(0);
    expect(captureIdx).toBe(backupsIdx + 1);
    expect(settingsIdx).toBe(captureIdx + 1);
  });

  it("does not derive capture access from old broad permissions if the server projection is absent", async () => {
    server.use(
      http.get("/servers/alpha", () => HttpResponse.json(makeServer({spec:{capture:{enabled:true}}}))),
      http.get("/servers/alpha/access", () => HttpResponse.json({
        target:{cluster:"local",namespace:"gameplane-games",name:"alpha",uid:"alpha-uid"},
        permissions:["*"],canWrite:true,canControl:true,canDelete:false,isOwner:false,canConsole:false,
      })),
    );
    renderWithQuery(<ServerDetailPage/>);
    expect(await screen.findByRole("tab", {name:"Overview"})).toBeVisible();
    expect(screen.queryByRole("tab", {name:"Capture"})).toBeNull();
    expect(screen.queryByRole("tab", {name:"Settings"})).toBeNull();
  });

  it("keeps the Capture tab reachable with a retry, not a denial, when /users/me fails", async () => {
    server.use(
      http.get("/servers/alpha", () => HttpResponse.json(makeServer({spec: {capture: {enabled: true}}}))),
      http.get("/users/me", () => new HttpResponse("unavailable\n", { status: 503 })),
    );
    // useMe retries non-401 failures; drop the backoff so its retries are
    // exhausted within findBy's timeout.
    const client = makeClient();
    client.setDefaultOptions({
      ...client.getDefaultOptions(),
      queries: { ...client.getDefaultOptions().queries, retryDelay: 0 },
    });
    renderWithQuery(<ServerDetailPage />, { client });
    await userEvent.click(await screen.findByRole("tab", { name: "Capture" }));
    expect(await screen.findByText("Can't reach the control plane")).toBeInTheDocument();
    expect(screen.getByText(/HTTP 503/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Try again" })).toBeInTheDocument();
    expect(
      screen.queryByText(/You don't have access to packet capture on this server/i),
    ).not.toBeInTheDocument();
  });

  it("hides the Capture tab when the workload is not enabled and keeps Settings reachable", async () => {
    detailView.captureEnabled = false;
    server.use(http.get("/servers/alpha", () => HttpResponse.json(makeServer())));
    renderWithQuery(<ServerDetailPage />);
    await userEvent.click(await screen.findByRole("tab", {name: "Settings"}));
    expect(await screen.findByText("settings-tab")).toBeVisible();
    expect(screen.queryByRole("tab", {name: "Capture"})).not.toBeInTheDocument();
  });

  it("hides Capture for an opted-in server when its cluster disables capture", async () => {
    const capabilities = vi.fn(() => HttpResponse.json({
      target: {cluster: "local", namespace: "gameplane-games", name: "alpha", uid: "alpha-uid"},
      capture: {enabled: false, files: false, state: "unsupported"},
    }));
    server.use(
      http.get("/servers/alpha", () => HttpResponse.json(makeServer({spec: {capture: {enabled: true}}}))),
      http.get("/servers/alpha/capabilities", capabilities),
    );
    renderWithQuery(<ServerDetailPage />);
    await waitFor(() => expect(capabilities).toHaveBeenCalled());
    expect(screen.queryByRole("tab", {name: "Capture"})).not.toBeInTheDocument();
  });

  it("closes the capture tab when its read duty is revoked even if other controls survive", async () => {
    const target = {cluster:"local", namespace:"gameplane-games", name:"alpha", uid:"alpha-uid"};
    detailView.search = {ns: target.namespace, uid: target.uid};
    server.use(
      http.get("/servers/alpha", () => HttpResponse.json(makeServer({spec:{capture:{enabled:true}}}))),
      http.get(/\/servers\/alpha:captures$/, () => HttpResponse.json({captures:[], total:0, limit:100, offset:0})),
    );
    const {client} = renderWithQuery(<ServerDetailPage />);
    await userEvent.click(await screen.findByRole("tab", {name:"Capture"}));
    expect(await screen.findByText("No captures yet.")).toBeVisible();
    detailView.canReadCapture = false;
    await act(async () => {await client.invalidateQueries({queryKey:resourceKey(target, "access")});});
    expect(await screen.findByText("overview-tab")).toBeVisible();
    expect(screen.queryByRole("tab", {name:"Capture"})).toBeNull();
    expect(screen.queryByText("No captures yet.")).toBeNull();
    expect(screen.getByRole("tab", {name:"Settings"})).toBeVisible();
  });

  it("shows the empty-captures state (dBILX copy) once capture is enabled", async () => {
    server.use(
      http.get("/servers/alpha", () =>
        HttpResponse.json(
          makeServer({
            spec: { templateRef: { name: "minecraft-vanilla" }, capture: { enabled: true } },
          }),
        ),
      ),
      http.get(/\/servers\/alpha:captures$/, () =>
        HttpResponse.json({ captures: [], total: 0, limit: 100, offset: 0 }),
      ),
    );
    renderWithQuery(<ServerDetailPage />);
    const captureTab = await screen.findByRole("tab", { name: "Capture" });
    await userEvent.click(captureTab);
    expect(await screen.findByText("No captures yet.")).toBeInTheDocument();
    expect(screen.getByText("Ready")).toBeInTheDocument();
  });

  it("shows the invalid-BPF-filter error state in the start-capture modal (b4eaUf)", async () => {
    const user = userEvent.setup();
    server.use(
      http.get("/servers/alpha", () =>
        HttpResponse.json(
          makeServer({
            spec: { templateRef: { name: "minecraft-vanilla" }, capture: { enabled: true } },
          }),
        ),
      ),
      http.get(/\/servers\/alpha:captures$/, () =>
        HttpResponse.json({ captures: [], total: 0, limit: 100, offset: 0 }),
      ),
      http.post(
        /\/servers\/alpha:capture-start$/,
        () =>
          new HttpResponse(
            "invalid filter: syntax error at position 12 (invalid token 'foo')",
            { status: 400 },
          ),
      ),
    );
    renderWithQuery(<ServerDetailPage />);
    const captureTab = await screen.findByRole("tab", { name: "Capture" });
    await user.click(captureTab);

    const openBtn = await screen.findByRole("button", { name: "Start Capture" });
    await waitFor(() => expect(openBtn).toBeEnabled());
    await user.click(openBtn);

    const dialog = await screen.findByRole("dialog");
    const filterInput = within(dialog).getByLabelText("Packet Filter");
    await user.type(filterInput, "tcp prot 8080 foo");

    const submitBtn = within(dialog).getByRole("button", { name: "Start Capture" });
    await user.click(submitBtn);

    expect(
      await screen.findByText("invalid filter: syntax error at position 12 (invalid token 'foo')"),
    ).toBeInTheDocument();
    expect(filterInput).toHaveAttribute("aria-invalid", "true");
    await waitFor(() => expect(submitBtn).toBeDisabled());
  });
});
