import { describe, it, expect, vi } from "vitest";
import type { ReactElement } from "react";
import { screen, within, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { server } from "@/test/server";
import { renderWithQuery as renderQuery } from "@/test/render";
import { ResourceTargetProvider, useResourceAccess } from "@/lib/resourceTarget";
import { NetworkCaptureSection as CaptureForm } from "./NetworkCapture";
import type { SectionProps } from "./types";
import { SettingsTab } from "../Settings";
import { makeServer, makeUser } from "@/test/factories";

const baseDraft = makeServer({metadata: {uid: "alpha-uid"}});

function NetworkCaptureSection(props: SectionProps) {
  const access = useResourceAccess()?.capture;
  return <CaptureForm {...props} controls={{
    canToggle: !!(props.draft.spec.capture?.enabled ? access?.disable : access?.enable),
    canRetention: !!access?.editRetention,
    defaultRetention: 86400, maxRetention: 604800, message: null,
  }} />;
}

function renderWithQuery(ui: ReactElement, permissions = ["captures:manage", "servers:write"]) {
  return renderQuery(
    <ResourceTargetProvider target={{ cluster: "remote", namespace: "gameplane-games", name: "alpha", uid: "alpha-uid" }}
      access={{ fullSettings: true, availableActions: ["schedules.view"],
        capture: {read: true, editRetention: permissions.includes("captures:manage"), enabled:false,
          enable: permissions.includes("captures:manage"), disable: permissions.includes("captures:manage"), start: false},
        canWrite: true, canControl: true, canConsole: false, canDelete: false, isOwner: false, isCollaborator: false, permissions }}>
      {ui}
    </ResourceTargetProvider>,
  );
}

describe("NetworkCaptureSection", () => {
  it("reflects spec.capture.enabled = false as an unchecked switch", async () => {
    renderWithQuery(<NetworkCaptureSection draft={baseDraft} onChange={() => {}} />);
    const sw = await screen.findByRole("switch", { name: /Enable Capture/i });
    expect(sw).not.toBeChecked();
    expect(screen.getByText("Disabled")).toBeInTheDocument();
  });

  it("reflects spec.capture.enabled = true as a checked switch", async () => {
    const draft = {
      ...baseDraft,
      spec: { ...baseDraft.spec, capture: { enabled: true } },
    };
    renderWithQuery(<NetworkCaptureSection draft={draft} onChange={() => {}} />);
    const sw = await screen.findByRole("switch", { name: /Enable Capture/i });
    expect(sw).toBeChecked();
    expect(screen.getByText("Enabled")).toBeInTheDocument();
  });

  it("toggling the switch flips spec.capture.enabled", async () => {
    const onChange = vi.fn();
    renderWithQuery(<NetworkCaptureSection draft={baseDraft} onChange={onChange} />);
    const sw = await screen.findByRole("switch", { name: /Enable Capture/i });
    await userEvent.click(sw);

    expect(onChange).toHaveBeenCalledWith(
      expect.objectContaining({
        spec: expect.objectContaining({
          capture: expect.objectContaining({ enabled: true }),
        }),
      }),
    );
  });

  it("toggling back off sets spec.capture.enabled = false, not undefined", async () => {
    const draft = {
      ...baseDraft,
      spec: { ...baseDraft.spec, capture: { enabled: true } },
    };
    const onChange = vi.fn();
    renderWithQuery(<NetworkCaptureSection draft={draft} onChange={onChange} />);
    const sw = await screen.findByRole("switch", { name: /Enable Capture/i });
    await userEvent.click(sw);

    expect(onChange).toHaveBeenCalledWith(
      expect.objectContaining({
        spec: expect.objectContaining({
          capture: expect.objectContaining({ enabled: false }),
        }),
      }),
    );
  });

  it("states plainly that disabling stops captures immediately but the sidecar stays until pod recreation", async () => {
    renderWithQuery(<NetworkCaptureSection draft={baseDraft} onChange={() => {}} />);
    await screen.findByRole("switch", { name: /Enable Capture/i });
    expect(
      screen.getByText(/stops any running capture and blocks new ones immediately/i),
    ).toBeInTheDocument();
    expect(
      screen.getByText(/capture container itself stays in the pod, idle, until the pod is next recreated/i),
    ).toBeInTheDocument();
    // Must not be softened into "removes the sidecar".
    expect(screen.queryByText(/removes the sidecar/i)).not.toBeInTheDocument();
  });

  it("explains the separate download permission and the data a capture exposes", async () => {
    renderWithQuery(<NetworkCaptureSection draft={baseDraft} onChange={() => {}} />);
    await screen.findByRole("switch", { name: /Enable Capture/i });
    expect(
      screen.getByText(/requires download permission for the capture backend/i),
    ).toBeInTheDocument();
    expect(screen.getByText(/raw player traffic, including IP addresses, chat and credentials/i)).toBeInTheDocument();
  });

  it("defaults the retention unit to days for the 86400s cluster default", async () => {
    const draft = {
      ...baseDraft,
      spec: { ...baseDraft.spec, capture: { enabled: true, retentionSeconds: 86400 } },
    };
    renderWithQuery(<NetworkCaptureSection draft={draft} onChange={() => {}} />);
    const value = await screen.findByLabelText("Retention window value");
    expect(value).toHaveValue("1");
    const unitTrigger = screen.getByRole("button", { name: /Retention window unit/i });
    expect(unitTrigger).toHaveTextContent("days");
  });

  it("converts a value entered in days to seconds on spec.capture.retentionSeconds", async () => {
    const draft = {
      ...baseDraft,
      spec: { ...baseDraft.spec, capture: { enabled: true } },
    };
    const onChange = vi.fn();
    renderWithQuery(<NetworkCaptureSection draft={draft} onChange={onChange} />);

    const unitTrigger = await screen.findByRole("button", { name: /Retention window unit/i });
    await userEvent.click(unitTrigger);
    const daysOption = await screen.findByRole("option", { name: /days/i });
    await userEvent.click(daysOption);

    const value = await screen.findByLabelText("Retention window value");
    await userEvent.clear(value);
    await userEvent.type(value, "2");

    const lastCall = onChange.mock.calls.at(-1)![0];
    expect(lastCall.spec.capture.retentionSeconds).toBe(172800);
  });

  it("retains the prior value until an edit reaches the 60 second minimum", async () => {
    const draft = makeServer({spec:{capture:{retentionSeconds:61}}});
    const onChange = vi.fn();
    renderWithQuery(<NetworkCaptureSection draft={draft} onChange={onChange} />);
    const value = screen.getByLabelText("Retention window value");
    await userEvent.clear(value);
    await userEvent.type(value, "59");
    expect(screen.getByText("Enter at least 60 seconds.")).toBeInTheDocument();
    expect(onChange).toHaveBeenCalledOnce(); // clearing the prior override
    await userEvent.clear(value);
    await userEvent.type(value, "60");
    expect(onChange.mock.calls.at(-1)![0].spec.capture.retentionSeconds).toBe(60);
  });

  it("rejects a retention value above the cluster maximum of 604800 seconds", async () => {
    const draft = {
      ...baseDraft,
      spec: { ...baseDraft.spec, capture: { enabled: true } },
    };
    const onChange = vi.fn();
    const onValidityChange = vi.fn();
    renderWithQuery(
      <NetworkCaptureSection draft={draft} onChange={onChange} onValidityChange={onValidityChange} />,
    );

    const unitTrigger = await screen.findByLabelText("Retention window unit");
    await userEvent.click(unitTrigger);
    const daysOption = await screen.findByRole("option", { name: /days/i });
    await userEvent.click(daysOption);

    const value = await screen.findByLabelText("Retention window value");
    await userEvent.clear(value);
    await userEvent.type(value, "8"); // 8 days > 7-day cluster max

    expect(
      screen.getByText(/exceeds the cluster maximum of 7 days \(604,800 seconds\)/i),
    ).toBeInTheDocument();
    expect(onValidityChange).toHaveBeenLastCalledWith(false);
    // The invalid value must not be written to the draft.
    expect(onChange).not.toHaveBeenCalledWith(
      expect.objectContaining({
        spec: expect.objectContaining({
          capture: expect.objectContaining({ retentionSeconds: 691200 }),
        }),
      }),
    );
  });

  it("clears the field back to 'use cluster default' when emptied", async () => {
    const draft = {
      ...baseDraft,
      spec: { ...baseDraft.spec, capture: { enabled: true, retentionSeconds: 3600 } },
    };
    const onChange = vi.fn();
    renderWithQuery(<NetworkCaptureSection draft={draft} onChange={onChange} />);
    const value = await screen.findByLabelText("Retention window value");
    await waitFor(() => expect(value).not.toBeDisabled());
    await userEvent.clear(value);

    const lastCall = onChange.mock.calls.at(-1)![0];
    expect(lastCall.spec.capture.retentionSeconds).toBeUndefined();
  });

  it("explains the cluster maximum as a storage-limitation default, not a legal requirement", async () => {
    renderWithQuery(<NetworkCaptureSection draft={baseDraft} onChange={() => {}} />);
    await screen.findByRole("switch", { name: /Enable Capture/i });
    expect(
      screen.getByText(/storage-limitation-informed default, not a legal requirement/i),
    ).toBeInTheDocument();
  });

  it("disables remote controls for a central admin without a target captures:manage grant", async () => {
    server.use(
      http.get("/users/me", () => HttpResponse.json(makeUser({ role: "admin" }))),
    );
    renderWithQuery(<NetworkCaptureSection draft={baseDraft} onChange={() => {}} />, ["servers:write"]);
    await screen.findByText(/don't have permission to change capture settings/i);
    const sw = screen.getByRole("switch", { name: /Enable Capture/i });
    expect(sw).toBeDisabled();
    expect(screen.getByLabelText("Retention window value")).toBeDisabled();
    const unitTrigger = screen.getByRole("button", { name: /Retention window unit/i });
    expect(unitTrigger).toBeDisabled();
  });

  it("leaves the controls enabled for an exact capture-management grant", async () => {
    renderWithQuery(<NetworkCaptureSection draft={baseDraft} onChange={() => {}} />);
    const sw = await screen.findByRole("switch", { name: /Enable Capture/i });
    await waitFor(() => expect(sw).not.toBeDisabled());
  });

  it("defaults to 'minutes' unit for a 5-minute retention (300 seconds)", async () => {
    const draft = {
      ...baseDraft,
      spec: { ...baseDraft.spec, capture: { enabled: true, retentionSeconds: 300 } },
    };
    renderWithQuery(<NetworkCaptureSection draft={draft} onChange={() => {}} />);
    const value = await screen.findByLabelText("Retention window value");
    expect(value).toHaveValue("5");
    const unitTrigger = screen.getByRole("button", { name: /Retention window unit/i });
    expect(unitTrigger).toHaveTextContent("minutes");
  });

  it("defaults to 'seconds' unit for a non-divisible-by-60 retention (61 seconds)", async () => {
    const draft = {
      ...baseDraft,
      spec: { ...baseDraft.spec, capture: { enabled: true, retentionSeconds: 61 } },
    };
    renderWithQuery(<NetworkCaptureSection draft={draft} onChange={() => {}} />);
    const value = await screen.findByLabelText("Retention window value");
    expect(value).toHaveValue("61");
    const unitTrigger = screen.getByRole("button", { name: /Retention window unit/i });
    expect(unitTrigger).toHaveTextContent("seconds");
  });

  it("rejects '0' as the retention value, shows error, and does not call onChange with invalid value", async () => {
    const draft = {
      ...baseDraft,
      spec: { ...baseDraft.spec, capture: { enabled: true } },
    };
    const onChange = vi.fn();
    const onValidityChange = vi.fn();
    renderWithQuery(
      <NetworkCaptureSection draft={draft} onChange={onChange} onValidityChange={onValidityChange} />,
    );
    const value = await screen.findByLabelText("Retention window value");
    await waitFor(() => expect(value).not.toBeDisabled());
    await userEvent.clear(value);
    await userEvent.type(value, "0");

    expect(screen.getByText(/Enter a positive number\./)).toBeInTheDocument();
    expect(onValidityChange).toHaveBeenLastCalledWith(false);
    // Ensure onChange was never called with retentionSeconds: 0
    expect(onChange).not.toHaveBeenCalledWith(
      expect.objectContaining({
        spec: expect.objectContaining({
          capture: expect.objectContaining({ retentionSeconds: 0 }),
        }),
      }),
    );
  });

  it("rejects a negative retention value, shows error, and does not call onChange with invalid value", async () => {
    const draft = {
      ...baseDraft,
      spec: { ...baseDraft.spec, capture: { enabled: true } },
    };
    const onChange = vi.fn();
    const onValidityChange = vi.fn();
    renderWithQuery(
      <NetworkCaptureSection draft={draft} onChange={onChange} onValidityChange={onValidityChange} />,
    );
    const value = await screen.findByLabelText("Retention window value");
    await waitFor(() => expect(value).not.toBeDisabled());
    await userEvent.clear(value);
    await userEvent.type(value, "-5");

    expect(screen.getByText(/Enter a positive number\./)).toBeInTheDocument();
    expect(onValidityChange).toHaveBeenLastCalledWith(false);
    // Ensure onChange was never called with a negative retentionSeconds
    expect(onChange).not.toHaveBeenCalledWith(
      expect.objectContaining({
        spec: expect.objectContaining({
          capture: expect.objectContaining({ retentionSeconds: -300 }),
        }),
      }),
    );
  });

  it("rejects a non-numeric retention value, shows error, and does not call onChange", async () => {
    const draft = {
      ...baseDraft,
      spec: { ...baseDraft.spec, capture: { enabled: true } },
    };
    const onChange = vi.fn();
    const onValidityChange = vi.fn();
    renderWithQuery(
      <NetworkCaptureSection draft={draft} onChange={onChange} onValidityChange={onValidityChange} />,
    );
    const value = await screen.findByLabelText("Retention window value");
    await waitFor(() => expect(value).not.toBeDisabled());
    await userEvent.clear(value);
    await userEvent.type(value, "not-a-number");

    expect(screen.getByText(/Enter a positive number\./)).toBeInTheDocument();
    expect(onValidityChange).toHaveBeenLastCalledWith(false);
    // onChange should not be called with any valid retentionSeconds when input is invalid
    const calls = onChange.mock.calls;
    const hasValidCall = calls.some((c) =>
      c[0]?.spec?.capture?.retentionSeconds !== undefined &&
      typeof c[0]?.spec?.capture?.retentionSeconds === "number" &&
      Number.isFinite(c[0]?.spec?.capture?.retentionSeconds),
    );
    expect(hasValidCall).toBe(false);
  });
});

describe("Settings sub-nav — Network capture position", () => {
  it("renders the 'Network capture' entry between 'Scheduled backups' and 'Placement'", async () => {
    renderWithQuery(<SettingsTab gs={baseDraft} name={baseDraft.metadata.name} />);
    const nav = await screen.findByRole("navigation");
    const labels = within(nav)
      .getAllByRole("tab")
      .map((b) => b.textContent?.trim());

    const backupsIdx = labels.indexOf("Scheduled Backups");
    const captureIdx = labels.indexOf("Network Capture");
    const placementIdx = labels.indexOf("Placement");

    expect(backupsIdx).toBeGreaterThanOrEqual(0);
    expect(captureIdx).toBe(backupsIdx + 1);
    expect(placementIdx).toBe(captureIdx + 1);
  });

  it("navigates to the Network capture section on click", async () => {
    renderWithQuery(<SettingsTab gs={baseDraft} name={baseDraft.metadata.name} />);
    const navTab = await screen.findByRole("tab", { name: /Network capture/i });
    await userEvent.click(navTab);

    expect(await screen.findByText(/Records raw network protocol traffic/i)).toBeInTheDocument();
  });

  it("offers first activation with delegated capture access before capture is enabled", async () => {
    const target = {cluster: "remote", namespace: "gameplane-games", name: "alpha", uid: "alpha-uid"};
    const enable = vi.fn(({request}: {request: Request}) => {
      expect(new URL(request.url).searchParams.get("cluster")).toBe(target.cluster);
      expect(request.headers.get("X-Gameplane-Server-UID")).toBe(target.uid);
      return HttpResponse.json({});
    });
    server.use(
      http.get("/servers/alpha/capabilities", () => HttpResponse.json({target, capture: {
        enabled: true, files: true, state: "ready", defaultRetentionSeconds: 86400, maxRetentionSeconds: 604800,
        defaultMaxDurationSeconds: 300, defaultMaxSizeBytes: 1024,
      }})),
      http.get(/\/servers\/alpha:captures$/, () => HttpResponse.json({captures: [], total: 0, limit: 100, offset: 0})),
      http.post(/\/servers\/alpha:capture-enable$/, enable),
    );
    renderQuery(<ResourceTargetProvider target={target} access={{availableActions: [],
      canWrite: false, canControl: false, canConsole: false, canDelete: false, isOwner: false, isCollaborator: false,
      capture: {read: true, enabled: false, enable: true, disable: false, start: false},
    }}><SettingsTab gs={baseDraft} name={target.name} /></ResourceTargetProvider>);
    expect(await screen.findByRole("tab", {name: "Network Capture"})).toHaveAttribute("aria-selected", "true");
    const toggle = await screen.findByRole("button", {name: "Enable Capture"});
    await waitFor(() => expect(toggle).toBeEnabled());
    await userEvent.click(toggle);
    await waitFor(() => expect(enable).toHaveBeenCalledOnce());
  });
});
