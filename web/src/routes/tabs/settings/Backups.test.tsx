import { beforeEach, describe, it, expect, vi } from "vitest";
import { act, screen, fireEvent, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { server } from "@/test/server";
import { type ReactElement, type ReactNode } from "react";
import { renderWithQuery as renderWithQueryClient } from "@/test/render";
import { ResourceTargetProvider } from "@/lib/resourceTarget";
import { BackupsSection as Form } from "./Backups";
import { useInlineBackupPolicy } from "./useInlineBackupPolicy";
import type { SectionProps } from "./types";
import { makeServer, makeUser } from "@/test/factories";

vi.mock("@tanstack/react-router", () => ({
  Link: ({ to, params, search, children }: { to: string; params: { clusterId: string }; search: Record<string, string>; children: ReactNode }) =>
    <a href={to.replace("$clusterId", params.clusterId) + "?" + new URLSearchParams(search)}>{children}</a>,
}));

const target = { cluster:"east", namespace:"games", name:"alpha", uid:"server-uid" };
const baseDraft = makeServer({ metadata: { namespace: target.namespace, uid:target.uid } });
const actions = ["schedules.view","schedules.create","schedules.edit","schedules.pause","schedules.resume",
  "schedules.retarget","schedules.retention","backups.create"];

function BackupsSection(props:SectionProps) {
  const review = useInlineBackupPolicy(target, true, props.draft, props.draft);
  return <Form {...props} review={review} />;
}

function renderWithQuery(ui: ReactElement, permissions = ["destinations:read","destinations:manage"]) {
  return renderWithQueryClient(
    <ResourceTargetProvider target={target} access={{ fullSettings:true, availableActions:permissions.length ? actions : ["schedules.view"], canWrite: true, canControl: false, canConsole: false, canDelete: false, isOwner: false, isCollaborator: false, permissions }}>
      {ui}
    </ResourceTargetProvider>,
  );
}

describe("BackupsSection", () => {
  beforeEach(() => {
    server.use(
      http.get("/servers/alpha/access/recovery-options", () => HttpResponse.json([
        {name:"approved", uid:"approved-1"}, {name:"backup-repo", uid:"backup-repo-1"},
      ])),
      http.post("/servers/alpha/access/preview", async ({request}) => {
        const {requests} = await request.json() as {requests:unknown[]};
        return HttpResponse.json(requests.map(() => ({status:"permitted"})));
      }),
    );
  });
  it.each(["destinations:manage", "destinations:replaceCredential"])("links %s holders to the destination configuration for this server", async (permission) => {
    server.use(
      http.get("/users/me", () => HttpResponse.json(makeUser({ permissionsByCluster: { east: { games: ["destinations:read", permission] } } }))),
    );
    renderWithQuery(<BackupsSection draft={baseDraft} onChange={() => {}} />);
    expect(await screen.findByRole("link", { name: "Manage destinations" })).toHaveAttribute("href", "/clusters/east?tab=configuration&ns=games");
  });
  it("keeps the management link after loading the scheduled backup's existing destination", async () => {
    server.use(
      http.get("/users/me", () => HttpResponse.json(makeUser({
        permissionsByCluster: { east: { games: ["destinations:read", "destinations:manage"] } },
      }))),
    );
    const draft = makeServer({
      metadata: { namespace: target.namespace, uid: target.uid },
      spec: { backupPolicy: { schedule: "0 0 * * *", repoRef: { name: "backup-repo", key: "repo" } } },
    });
    renderWithQuery(<BackupsSection draft={draft} onChange={() => {}} />);
    await waitFor(() => expect(screen.getByRole("button", { name: "backup-repo" })).toBeEnabled());
    expect(screen.getByRole("switch", { name: /Enable scheduled backups/i })).toBeChecked();
    expect(screen.queryByText("Configure a backup destination first.")).toBeNull();
    expect(await screen.findByRole("link", { name: "Manage destinations" })).toHaveAttribute(
      "href", "/clusters/east?tab=configuration&ns=games",
    );
  });
  it("omits the management link when access belongs only to a different cluster", async () => {
    server.use(
      http.get("/users/me", () => HttpResponse.json(makeUser({ permissionsByCluster: { west: { "*": ["*"] } } }))),
    );
    const { client } = renderWithQuery(<BackupsSection draft={baseDraft} onChange={() => {}} />);
    await waitFor(() => expect(client.getQueryState(["me"])?.status).toBe("success"));
    expect(screen.queryByRole("link", { name: "Manage destinations" })).not.toBeInTheDocument();
  });
  it("shows denied access without fetching destinations or claiming they are unconfigured", async () => {
    let requests = 0;
    server.use(...["/backup-destinations","/servers/alpha/access/recovery-options"].map(path=>http.get(path, () => {
      requests++;
      return HttpResponse.json([]);
    })));
    const { client } = renderWithQuery(<BackupsSection draft={baseDraft} onChange={() => {}} />, []);
    expect(screen.getByText("This change is unavailable for the selected server.")).toBeInTheDocument();
    expect(screen.queryByText(/Configure a backup destination first/)).not.toBeInTheDocument();
    expect(screen.getByRole("switch", { name: /Enable scheduled backups/i })).toBeDisabled();
    await act(() => client.invalidateQueries());
    expect(requests).toBe(0);
  });

  it("renders with backupPolicy disabled by default", () => {
    renderWithQuery(
      <BackupsSection draft={baseDraft} onChange={() => {}} />,
    );
    const sw = screen.getByRole("switch", { name: /Enable scheduled backups/i });
    expect(sw).not.toBeChecked();
  });

  it("shows 'Disabled' text when backupPolicy is not set", () => {
    renderWithQuery(
      <BackupsSection draft={baseDraft} onChange={() => {}} />,
    );
    expect(screen.getByText("Disabled")).toBeInTheDocument();
  });

  it("toggling Enable on creates default backupPolicy", async () => {
    const onChange = vi.fn();
    renderWithQuery(
      <BackupsSection draft={baseDraft} onChange={onChange} />,
    );
    const sw = screen.getByRole("switch", { name: /Enable scheduled backups/i });
    await waitFor(() => expect(sw).toBeEnabled());
    await userEvent.click(sw);

    expect(onChange).toHaveBeenCalledWith(
      expect.objectContaining({
        spec: expect.objectContaining({
          backupPolicy: expect.objectContaining({
            schedule: "0 */6 * * *",
            repoRef: expect.objectContaining({
              key: "repo",
            }),
          }),
        }),
      }),
    );
  });

  it("toggling Enable off clears backupPolicy", async () => {
    const draftWithPolicy = {
      ...baseDraft,
      spec: {
        ...baseDraft.spec,
        backupPolicy: {
          schedule: "0 0 * * *",
          repoRef: { name: "backup-repo", key: "repo" },
        },
      },
    };
    const onChange = vi.fn();
    renderWithQuery(
      <BackupsSection draft={draftWithPolicy} onChange={onChange} />,
    );
    const sw = screen.getByRole("switch", { name: /Enable scheduled backups/i });
    await waitFor(() => expect(sw).toBeEnabled());
    await userEvent.click(sw);

    expect(onChange).toHaveBeenCalledWith(
      expect.objectContaining({
        spec: expect.objectContaining({
          backupPolicy: undefined,
        }),
      }),
    );
  });

  it("shows policy fields when backupPolicy is set", () => {
    const draftWithPolicy = {
      ...baseDraft,
      spec: {
        ...baseDraft.spec,
        backupPolicy: {
          schedule: "0 0 * * *",
          repoRef: { name: "backup-repo", key: "repo" },
        },
      },
    };
    renderWithQuery(
      <BackupsSection draft={draftWithPolicy} onChange={() => {}} />,
    );

    expect(screen.getByDisplayValue("0 0 * * *")).toBeInTheDocument();
    expect(screen.getByText("Enabled")).toBeInTheDocument();
    expect(screen.getByText("Retention policy")).toBeInTheDocument();
  });

  it("edits the schedule cron", async () => {
    const draftWithPolicy = {
      ...baseDraft,
      spec: {
        ...baseDraft.spec,
        backupPolicy: {
          schedule: "0 0 * * *",
          repoRef: { name: "backup-repo", key: "repo" },
        },
      },
    };
    const onChange = vi.fn();
    renderWithQuery(
      <BackupsSection draft={draftWithPolicy} onChange={onChange} />,
    );

    const scheduleInput = screen.getByDisplayValue("0 0 * * *");
    await waitFor(() => expect(scheduleInput).toBeEnabled());
    fireEvent.change(scheduleInput, { target: { value: "0 12 * * *" } });

    const lastCall = onChange.mock.calls.at(-1)![0];
    expect(lastCall.spec.backupPolicy.schedule).toBe("0 12 * * *");
  });

  it("toggles suspend state", async () => {
    const draftWithPolicy = {
      ...baseDraft,
      spec: {
        ...baseDraft.spec,
        backupPolicy: {
          schedule: "0 0 * * *",
          repoRef: { name: "backup-repo", key: "repo" },
        },
      },
    };
    const onChange = vi.fn();
    renderWithQuery(
      <BackupsSection draft={draftWithPolicy} onChange={onChange} />,
    );

    const suspendSwitches = screen.getAllByRole("switch");
    const suspendSwitch = suspendSwitches[1]; // Second switch is the suspend one
    await waitFor(() => expect(suspendSwitch).toBeEnabled());
    await userEvent.click(suspendSwitch);

    const lastCall = onChange.mock.calls.at(-1)![0];
    expect(lastCall.spec.backupPolicy.suspend).toBe(true);
  });

  it("shows 'Active' when suspend is false or undefined", () => {
    const draftWithPolicy = {
      ...baseDraft,
      spec: {
        ...baseDraft.spec,
        backupPolicy: {
          schedule: "0 0 * * *",
          repoRef: { name: "backup-repo", key: "repo" },
          suspend: false,
        },
      },
    };
    renderWithQuery(
      <BackupsSection draft={draftWithPolicy} onChange={() => {}} />,
    );

    expect(screen.getByText("Active")).toBeInTheDocument();
  });

  it("shows 'Suspended' when suspend is true", () => {
    const draftWithPolicy = {
      ...baseDraft,
      spec: {
        ...baseDraft.spec,
        backupPolicy: {
          schedule: "0 0 * * *",
          repoRef: { name: "backup-repo", key: "repo" },
          suspend: true,
        },
      },
    };
    renderWithQuery(
      <BackupsSection draft={draftWithPolicy} onChange={() => {}} />,
    );

    expect(screen.getByText("Suspended")).toBeInTheDocument();
  });

  it("disables setup and shows the configuration hint only for an authorized empty configuration", async () => {
    server.use(http.get("/servers/alpha/access/recovery-options", () => HttpResponse.json([])));
    renderWithQuery(<BackupsSection draft={baseDraft} onChange={() => {}} />);
    expect(await screen.findByText("Configure a backup destination first.")).toBeInTheDocument();
    expect(screen.getByRole("switch", { name: /Enable scheduled backups/i })).toBeDisabled();
  });

  it("distinguishes no approved destination from an unconfigured cluster", async () => {
    server.use(http.get("/servers/alpha/access/recovery-options", () => HttpResponse.json([])));
    renderWithQuery(<BackupsSection draft={baseDraft} onChange={() => {}} />, ["destinations:use"]);
    expect(await screen.findByText("This change is unavailable for the selected server.")).toBeInTheDocument();
    expect(screen.queryByText("Configure a backup destination first.")).not.toBeInTheDocument();
    expect(screen.getByRole("switch", { name: /Enable scheduled backups/i })).toBeDisabled();
  });

  it("seeds default destination when enabling with available destinations", async () => {
    const onChange = vi.fn();
    renderWithQuery(
      <BackupsSection draft={baseDraft} onChange={onChange} />,
    );
    const sw = screen.getByRole("switch", { name: /Enable scheduled backups/i });
    await waitFor(() => expect(sw).toBeEnabled());
    await userEvent.click(sw);

    const lastCall = onChange.mock.calls.at(-1)![0];
    expect(lastCall.spec.backupPolicy?.repoRef.name).toBe("approved");
  });

  it("changes destination in policy", async () => {
    const draftWithPolicy = {
      ...baseDraft,
      spec: {
        ...baseDraft.spec,
        backupPolicy: {
          schedule: "0 0 * * *",
          repoRef: { name: "backup-repo", key: "repo" },
        },
      },
    };
    const onChange = vi.fn();
    renderWithQuery(
      <BackupsSection draft={draftWithPolicy} onChange={onChange} />,
    );

    const trigger = screen.getByRole("button",{name:"backup-repo"});
    await waitFor(() => expect(trigger).toBeEnabled());
    await userEvent.click(trigger);
    await userEvent.click(await screen.findByRole("option",{name:"approved"}));
    expect(onChange.mock.calls.at(-1)?.[0].spec.backupPolicy.repoRef).toEqual({name:"approved", key:"repo"});
  });

  it("toggles suspend state off", async () => {
    const draftWithPolicy = {
      ...baseDraft,
      spec: {
        ...baseDraft.spec,
        backupPolicy: {
          schedule: "0 0 * * *",
          repoRef: { name: "backup-repo", key: "repo" },
          suspend: true,
        },
      },
    };
    const onChange = vi.fn();
    renderWithQuery(
      <BackupsSection draft={draftWithPolicy} onChange={onChange} />,
    );

    const suspendSwitches = screen.getAllByRole("switch");
    const suspendSwitch = suspendSwitches[1];
    await waitFor(() => expect(suspendSwitch).toBeEnabled());
    await userEvent.click(suspendSwitch);

    const lastCall = onChange.mock.calls.at(-1)![0];
    expect(lastCall.spec.backupPolicy.suspend).toBe(false);
  });

  it("renders retention fields when policy is set", () => {
    const draftWithPolicy = {
      ...baseDraft,
      spec: {
        ...baseDraft.spec,
        backupPolicy: {
          schedule: "0 0 * * *",
          repoRef: { name: "backup-repo", key: "repo" },
        },
      },
    };
    renderWithQuery(
      <BackupsSection draft={draftWithPolicy} onChange={() => {}} />,
    );

    // RetentionFields should be rendered
    expect(screen.getByText("Retention policy")).toBeInTheDocument();
  });
});
