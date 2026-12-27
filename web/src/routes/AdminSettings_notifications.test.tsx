import { describe, it, expect, vi } from "vitest";
import type { ReactNode } from "react";
import { http, HttpResponse } from "msw";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { makeConfig } from "@/test/factories";
import type { NotificationsCfg } from "@/lib/config";

vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to, ...rest }: { children: ReactNode; to: string } & Record<string, unknown>) => (
    <a href={to} {...rest}>{children}</a>
  ),
}));

import { AdminSettingsPage } from "./AdminSettings";

function seedSinks(notifications: NotificationsCfg) {
  server.use(
    http.get("/admin/config", () => HttpResponse.json(makeConfig({ notifications }))),
  );
}

async function gotoNotifications() {
  await screen.findByRole("heading", { name: /Admin settings/i });
  await userEvent.click(await screen.findByRole("button", { name: /Notifications/i }));
}

async function selectSinkKind(user: ReturnType<typeof userEvent.setup>, name: string) {
  await user.click(screen.getByRole("button", { name: /Sink kind/i }));
  await user.click(await screen.findByRole("option", { name }));
}

describe("AdminSettings notifications", () => {
  it("lets a full administrator replace a managed credential independently of testing or saving the row", async () => {
    const user = userEvent.setup();
    const write = vi.fn(), save = vi.fn();
    seedSinks({sinks: [
      {name:"team-alerts", kind:"webhook", enabled:true, configRef:"gameplane-notify-team-alerts"},
      {name:"external", kind:"webhook", enabled:true, configRef:"my-own-secret"},
    ]});
    server.use(
      http.put("/admin/notifications/sinks/:name/secret", async ({request, params}) => {
        write(params.name, request.headers.get("If-None-Match"), await request.json());
        return HttpResponse.json({name:"gameplane-notify-team-alerts", keys:["url", "authorization"]});
      }),
      http.put("/admin/config/notifications", () => { save(); return new HttpResponse(null, {status:204}); }),
    );
    renderWithQuery(<AdminSettingsPage />);
    await gotoNotifications();
    const row = (await screen.findByRole("switch", {name:"Disable sink team-alerts"})).closest("li")!;
    expect(within(row).getByText("team-alerts")).toBeVisible();
    expect(within(row).getByRole("button", {name:"Send test"})).toBeVisible();
    expect(screen.queryByRole("button", {name:"Test delivery"})).toBeNull();
    const actions = within(screen.getByRole("group", {name:"team-alerts"}));
    expect(actions.getByText("team-alerts")).toBeVisible();
    expect(actions.getByRole("button", {name:"Remove credential"})).toBeVisible();
    expect(screen.queryByRole("group", {name:"external"})).toBeNull();
    await user.click(actions.getByRole("button", {name:"Replace credential"}));
    await user.type(actions.getByLabelText("Endpoint URL"), "https://example.test/hook");
    await user.type(actions.getByLabelText("Authorization header"), "Bearer replacement");
    await user.click(actions.getByRole("button", {name:"Confirm change"}));
    expect(await actions.findByRole("status")).toHaveTextContent("Operation completed");
    expect(write).toHaveBeenCalledExactlyOnceWith("team-alerts", null, {
      kind:"webhook", url:"https://example.test/hook", authorization:"Bearer replacement",
    });
    expect(screen.queryByDisplayValue("Bearer replacement")).toBeNull();
    await user.click(within(row).getByRole("switch"));
    expect(screen.queryByRole("button", {name:"Replace credential"})).toBeNull();
    expect(save).not.toHaveBeenCalled();
  });

  it("flags a legacy sink without a Secret and disables its test button", async () => {
    seedSinks({ sinks: [{ name: "old-hook", kind: "discord", enabled: true }] });
    renderWithQuery(<AdminSettingsPage />);
    await gotoNotifications();
    expect(await screen.findByText("Needs secret")).toBeInTheDocument();
    expect(screen.getByText(/no Secret configured/i)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Send test/i })).toBeDisabled();
  });

  it("test-fires a configured sink and shows the outcome", async () => {
    seedSinks({
      sinks: [{ name: "team-alerts", kind: "webhook", enabled: true, configRef: "team-hook" }],
    });
    renderWithQuery(<AdminSettingsPage />);
    await gotoNotifications();
    await userEvent.click(await screen.findByRole("button", { name: /Send test/i }));
    expect(await screen.findByText(/delivered/i)).toBeInTheDocument();
  });

  it("surfaces a failed test delivery", async () => {
    seedSinks({
      sinks: [{ name: "team-alerts", kind: "slack", enabled: true, configRef: "team-hook" }],
    });
    server.use(
      http.post("/admin/notifications/sinks/:name/test", () =>
        HttpResponse.text("deliver test to \"team-alerts\": endpoint returned 404", {
          status: 502,
        }),
      ),
    );
    renderWithQuery(<AdminSettingsPage />);
    await gotoNotifications();
    await userEvent.click(await screen.findByRole("button", { name: /Send test/i }));
    expect(await screen.findByText(/endpoint returned 404/i)).toBeInTheDocument();
  });

  it("disables test-send while the draft has unsaved changes", async () => {
    seedSinks({
      sinks: [{ name: "team-alerts", kind: "discord", enabled: true, configRef: "team-hook" }],
    });
    renderWithQuery(<AdminSettingsPage />);
    await gotoNotifications();
    const testBtn = await screen.findByRole("button", { name: /Send test/i });
    expect(testBtn).toBeEnabled();
    await userEvent.click(screen.getByRole("switch", { name: /Disable sink team-alerts/i }));
    expect(testBtn).toBeDisabled();
  });

  it("adds a sink by entering the webhook URL, storing the Secret before the config save", async () => {
    const user = userEvent.setup();
    const calls: string[] = [];
    let secretBody: Record<string, string> | undefined;
    let saved: NotificationsCfg | undefined;
    server.use(
      http.put("/admin/notifications/sinks/:name/secret", async ({ params, request }) => {
        expect(request.headers.get("If-None-Match")).toBe("*");
        calls.push("secret");
        secretBody = (await request.json()) as Record<string, string>;
        return HttpResponse.json({ name: `gameplane-notify-${String(params.name)}`, keys: ["url", "authorization"] });
      }),
      http.put("/admin/config/notifications", async ({ request }) => {
        calls.push("config");
        saved = (await request.json()) as NotificationsCfg;
        return new HttpResponse(null, { status: 204 });
      }),
    );
    renderWithQuery(<AdminSettingsPage />);
    await gotoNotifications();
    await user.click(await screen.findByRole("button", { name: /Add sink/i }));
    // There is no configRef input anymore — the value is entered directly.
    expect(screen.queryByText(/Secret name/i)).not.toBeInTheDocument();
    await user.type(screen.getByPlaceholderText("team-alerts"), "ops-alerts");
    await user.click(screen.getByRole("button", { name: /Sink kind/i }));
    await user.click(await screen.findByRole("option", { name: /slack/i }));
    await user.type(
      screen.getByPlaceholderText(/hooks\.slack\.com/i),
      "https://hooks.slack.com/services/T00/B00/xyz",
    );
    // Defaults have server.recovered checked; narrow the filter.
    await user.click(screen.getByRole("checkbox", { name: /server\.recovered/i }));
    await user.click(screen.getByRole("button", { name: /^Add sink$/i }));
    expect(await screen.findByText(/slack · Secret: gameplane-notify-ops-alerts/i)).toBeInTheDocument();
    // Nothing is stored until the section's Save changes.
    expect(calls).toEqual([]);
    await userEvent.click(screen.getByRole("button", { name: /Save changes/i }));
    await waitFor(() => expect(saved).toBeDefined());
    expect(secretBody).toEqual({
      kind: "slack",
      url: "https://hooks.slack.com/services/T00/B00/xyz",
      authorization: "",
    });
    // The Secret must exist before the config row referencing it.
    expect(calls).toEqual(["secret", "config"]);
    expect(saved?.sinks).toEqual([
      {
        name: "ops-alerts",
        kind: "slack",
        enabled: true,
        configRef: "gameplane-notify-ops-alerts",
        events: ["server.unhealthy", "backup.failed", "restore.failed"],
      },
    ]);
  });

  it.each([
    { kind: "Slack", placeholder: /hooks\.slack\.com/i },
    { kind: "Discord", placeholder: /discord\.com/i },
  ])("never sends a hidden webhook header to a replacement $kind URL", async ({ kind, placeholder }) => {
    const user = userEvent.setup();
    const write = vi.fn();
    server.use(http.put("/admin/notifications/sinks/:name/secret", async ({ params, request }) => {
      write(params.name, await request.json());
      return HttpResponse.json({ name: "gameplane-notify-oncall", keys: ["url", "authorization"] });
    }));
    renderWithQuery(<AdminSettingsPage />);
    await gotoNotifications();
    await user.click(await screen.findByRole("button", { name: /Add sink/i }));
    await user.type(screen.getByPlaceholderText("team-alerts"), "oncall");
    await selectSinkKind(user, "Webhook");
    fireEvent.change(screen.getByPlaceholderText("https://example.com/hook"), { target: { value: "https://old.test/private" } });
    fireEvent.change(screen.getByPlaceholderText("Bearer …"), { target: { value: "Bearer original" } });
    await selectSinkKind(user, kind);
    expect(screen.queryByPlaceholderText("Bearer …")).toBeNull();
    expect(screen.getByPlaceholderText(placeholder)).toHaveValue("");
    expect(screen.getByRole("button", { name: /^Add sink$/i })).toBeDisabled();
    const url = "https://replacement.test/alerts";
    fireEvent.change(screen.getByPlaceholderText(placeholder), { target: { value: url } });
    await user.click(screen.getByRole("button", { name: /^Add sink$/i }));
    await user.click(screen.getByRole("button", { name: /Save changes/i }));
    await waitFor(() => expect(write).toHaveBeenCalledExactlyOnceWith("oncall", {
      kind: kind.toLowerCase(), url, authorization: "",
    }));
  });

  it("clears credentials on switching back but preserves visible edits for the same sink kind", async () => {
    const user = userEvent.setup();
    renderWithQuery(<AdminSettingsPage />);
    await gotoNotifications();
    await user.click(await screen.findByRole("button", { name: /Add sink/i }));
    await user.type(screen.getByPlaceholderText("team-alerts"), "oncall");
    await user.click(screen.getByRole("checkbox", { name: /server\.recovered/i }));
    await selectSinkKind(user, "Webhook");
    await user.type(screen.getByPlaceholderText("Bearer …"), "Bearer draft");
    const url = screen.getByPlaceholderText("https://example.com/hook");
    fireEvent.change(url, { target: { value: "https://example.test/hook" } });
    await user.type(url, "/events");
    expect(screen.getByPlaceholderText("Bearer …")).toHaveValue("Bearer draft");
    await selectSinkKind(user, "ntfy");
    await user.type(screen.getByPlaceholderText("tk_…"), "tk_draft");
    await selectSinkKind(user, "SMTP");
    await user.type(screen.getByLabelText("Password (optional)"), "smtp-draft");
    await selectSinkKind(user, "Webhook");
    expect(screen.getByPlaceholderText("https://example.com/hook")).toHaveValue("");
    expect(screen.getByPlaceholderText("Bearer …")).toHaveValue("");
    await selectSinkKind(user, "ntfy");
    expect(screen.getByPlaceholderText("tk_…")).toHaveValue("");
    await selectSinkKind(user, "SMTP");
    expect(screen.getByLabelText("Password (optional)")).toHaveValue("");
    expect(screen.getByPlaceholderText("team-alerts")).toHaveValue("oncall");
    expect(screen.getByRole("checkbox", { name: /server\.recovered/i })).not.toBeChecked();
  });

  it("adds an ntfy sink with a topic URL and token", async () => {
    const user = userEvent.setup();
    let secretBody: Record<string, string> | undefined;
    server.use(
      http.put("/admin/notifications/sinks/:name/secret", async ({ params, request }) => {
        secretBody = (await request.json()) as Record<string, string>;
        return HttpResponse.json({ name: `gameplane-notify-${String(params.name)}`, keys: ["url", "authorization"] });
      }),
    );
    renderWithQuery(<AdminSettingsPage />);
    await gotoNotifications();
    await user.click(await screen.findByRole("button", { name: /Add sink/i }));
    await user.type(screen.getByPlaceholderText("team-alerts"), "phone");
    await user.click(screen.getByRole("button", { name: /Sink kind/i }));
    await user.click(await screen.findByRole("option", { name: /ntfy/i }));
    await user.type(screen.getByPlaceholderText(/ntfy\.sh/i), "https://ntfy.sh/gameplane-oncall");
    await user.type(screen.getByPlaceholderText("tk_…"), "tk_secret");
    await user.click(screen.getByRole("button", { name: /^Add sink$/i }));
    expect(await screen.findByText(/ntfy · Secret: gameplane-notify-phone/i)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /Save changes/i }));
    await waitFor(() =>
      expect(secretBody).toEqual({
        kind: "ntfy",
        url: "https://ntfy.sh/gameplane-oncall",
        token: "tk_secret",
      }),
    );
  });

  it("surfaces a secret-store failure on Save changes and leaves the config unsaved", async () => {
    let configSaved = false;
    server.use(
      http.put("/admin/notifications/sinks/:name/secret", () =>
        HttpResponse.text("url must be an http(s) URL", { status: 422 }),
      ),
      http.put("/admin/config/notifications", () => {
        configSaved = true;
        return new HttpResponse(null, { status: 204 });
      }),
    );
    renderWithQuery(<AdminSettingsPage />);
    await gotoNotifications();
    await userEvent.click(await screen.findByRole("button", { name: /Add sink/i }));
    await userEvent.type(screen.getByPlaceholderText("team-alerts"), "bad");
    await userEvent.type(
      screen.getByPlaceholderText(/discord\.com/i),
      "https://discord.com/api/webhooks/1/x",
    );
    await userEvent.click(screen.getByRole("button", { name: /^Add sink$/i }));
    await userEvent.click(await screen.findByRole("button", { name: /Save changes/i }));
    expect(await screen.findByText(/url must be an http\(s\) URL/i)).toBeInTheDocument();
    // The config row that would reference the Secret is never written.
    expect(configSaved).toBe(false);
  });

  it("deletes a sink from the draft and removes its managed Secret on Save changes", async () => {
    let deleted: string | null = null;
    seedSinks({
      sinks: [
        {
          name: "team-alerts",
          kind: "discord",
          enabled: true,
          configRef: "gameplane-notify-team-alerts",
        },
      ],
    });
    server.use(
      http.put("/admin/config/notifications", () => HttpResponse.json({
        section: "notifications", value: {sinks: []}, cleanupVersions: {"team-alerts": '"team-v4"'},
      })),
      http.delete("/admin/notifications/sinks/:name/secret", ({ params, request }) => {
        expect(new URL(request.url).search).toBe("?unreferenced=true");
        expect(request.headers.get("If-Match")).toBe('"team-v4"');
        deleted = String(params.name);
        return new HttpResponse(null, { status: 204 });
      }),
    );
    renderWithQuery(<AdminSettingsPage />);
    await gotoNotifications();
    await userEvent.click(await screen.findByRole("button", { name: /Delete sink team-alerts/i }));
    expect(await screen.findByText(/No notification sinks configured/i)).toBeInTheDocument();
    expect(screen.queryByText("team-alerts")).not.toBeInTheDocument();
    expect(deleted).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: /Save changes/i }));
    await waitFor(() => expect(deleted).toBe("team-alerts"));
  });

  it("does not delete a user-referenced Secret when removing the sink", async () => {
    let deleteCalled = false;
    seedSinks({
      sinks: [{ name: "team-alerts", kind: "discord", enabled: true, configRef: "my-own-secret" }],
    });
    server.use(
      http.delete("/admin/notifications/sinks/:name/secret", () => {
        deleteCalled = true;
        return new HttpResponse(null, { status: 204 });
      }),
    );
    renderWithQuery(<AdminSettingsPage />);
    await gotoNotifications();
    await screen.findByText("team-alerts");
    await userEvent.click(screen.getByRole("button", { name: /Delete sink team-alerts/i }));
    expect(await screen.findByText(/No notification sinks configured/i)).toBeInTheDocument();
    expect(deleteCalled).toBe(false);
  });

  it("sends no language key for a new sink left on Instance default", async () => {
    const user = userEvent.setup();
    let saved: NotificationsCfg | undefined;
    server.use(
      http.put("/admin/notifications/sinks/:name/secret", ({ params }) =>
        HttpResponse.json({ name: `gameplane-notify-${String(params.name)}`, keys: ["url", "authorization"] }),
      ),
      http.put("/admin/config/notifications", async ({ request }) => {
        saved = (await request.json()) as NotificationsCfg;
        return new HttpResponse(null, { status: 204 });
      }),
    );
    renderWithQuery(<AdminSettingsPage />);
    await gotoNotifications();
    await user.click(await screen.findByRole("button", { name: /Add sink/i }));
    await user.type(screen.getByPlaceholderText("team-alerts"), "ops-hook");
    await user.click(screen.getByRole("button", { name: /Sink kind/i }));
    await user.click(await screen.findByRole("option", { name: /slack/i }));
    await user.type(
      screen.getByPlaceholderText(/hooks\.slack\.com/i),
      "https://hooks.slack.com/services/T00/B00/xyz",
    );
    await user.click(screen.getByRole("button", { name: /^Add sink$/i }));
    expect(await screen.findByText(/slack · Secret: gameplane-notify-ops-hook/i)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /Save changes/i }));
    await waitFor(() => expect(saved).toBeDefined());
    expect(saved?.sinks).toHaveLength(1);
    expect(saved?.sinks[0]).not.toHaveProperty("language");
  });

  it("sets a sink's language from its row and saves it with the sink", async () => {
    const user = userEvent.setup();
    let saved: NotificationsCfg | undefined;
    seedSinks({
      sinks: [
        {
          name: "team-alerts",
          kind: "discord",
          enabled: true,
          configRef: "gameplane-notify-team-alerts",
          events: ["server.unhealthy"],
        },
      ],
    });
    server.use(
      http.put("/admin/config/notifications", async ({ request }) => {
        saved = (await request.json()) as NotificationsCfg;
        return new HttpResponse(null, { status: 204 });
      }),
    );
    renderWithQuery(<AdminSettingsPage />);
    await gotoNotifications();
    await user.click(await screen.findByRole("button", { name: /Language for team-alerts/i }));
    await user.click(await screen.findByRole("option", { name: /English/i }));
    await user.click(screen.getByRole("button", { name: /Save changes/i }));
    await waitFor(() => expect(saved).toBeDefined());
    expect(saved?.sinks[0]).toMatchObject({ name: "team-alerts", language: "en" });
  });

  it("removes a sink's language key when its row goes back to Instance default", async () => {
    const user = userEvent.setup();
    let saved: NotificationsCfg | undefined;
    seedSinks({
      sinks: [
        {
          name: "team-alerts",
          kind: "discord",
          enabled: true,
          configRef: "gameplane-notify-team-alerts",
          events: ["server.unhealthy"],
          language: "en",
        },
      ],
    });
    server.use(
      http.put("/admin/config/notifications", async ({ request }) => {
        saved = (await request.json()) as NotificationsCfg;
        return new HttpResponse(null, { status: 204 });
      }),
    );
    renderWithQuery(<AdminSettingsPage />);
    await gotoNotifications();
    await user.click(await screen.findByRole("button", { name: /Language for team-alerts/i }));
    await user.click(await screen.findByRole("option", { name: /Instance default/i }));
    await user.click(screen.getByRole("button", { name: /Save changes/i }));
    await waitFor(() => expect(saved).toBeDefined());
    expect(saved?.sinks[0]).toMatchObject({ name: "team-alerts" });
    expect(saved?.sinks[0]).not.toHaveProperty("language");
  });
});
