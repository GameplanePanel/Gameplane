import { describe, it, expect, vi, beforeEach } from "vitest";
import type { ReactNode } from "react";
import { render, screen, waitFor } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import { server } from "@/test/server";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { Role, PermissionGroup } from "@/types";
import { RoleEditorModal } from "./RoleEditorModal";

// Mock the endpoints
vi.mock("@/lib/endpoints", () => ({
  Roles: {
    update: vi.fn(),
    create: vi.fn(),
  },
}));

import { Roles } from "@/lib/endpoints";
import { APIError } from "@/lib/api";

const queryClient = new QueryClient({
  defaultOptions: {
    queries: { retry: false },
    mutations: { retry: false },
  },
});

const Wrapper = ({ children }: { children: ReactNode }) => (
  <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
);

const mockRole: Role = {
  name: "operator",
  description: "Manage game servers and backups",
  builtin: false,
  permissions: ["servers:read", "servers:write", "backups:read"],
};

const mockGroups: PermissionGroup[] = [
  {
    resource: "servers",
    label: "Game Servers",
    permissions: [
      { key: "servers:read", label: "Read", namespaced: true },
      { key: "servers:write", label: "Write", namespaced: true },
      { key: "servers:console", label: "Console", namespaced: true },
    ],
  },
  {
    resource: "backups",
    label: "Backups",
    permissions: [
      { key: "backups:read", label: "Read", namespaced: true },
      { key: "backups:write", label: "Write", namespaced: true },
    ],
  },
];

describe("RoleEditorModal", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    queryClient.clear();
  });

  it("edits a whole group, then narrows it to one permission without changing another group", async () => {
    const user = userEvent.setup();
    vi.mocked(Roles.update).mockResolvedValue(mockRole);
    const keys = ["bindings:read", "bindings:assign", "bindings:revoke"];
    const duties = {resource:"bindings",label:"Scope assignments",permissions:keys.map(key => ({key, label:key, namespaced:false, broad:false}))};
    const backups = {...mockGroups[1], permissions: mockGroups[1].permissions.map(p => ({...p, broad:false}))};
    render(<RoleEditorModal open onOpenChange={() => {}} role={{...mockRole, permissions:["bindings:read","backups:read"]}}
      groups={[duties,backups]} />, {wrapper: Wrapper});
    const group = screen.getByRole("checkbox", {name: "Select all in Scope assignments"});
    expect(group).toBePartiallyChecked();
    await user.click(group);
    expect(screen.getByRole("checkbox", {name: "bindings:assign"})).toBeChecked();
    await user.click(group);
    await user.click(screen.getByRole("checkbox", {name: "bindings:read"}));
    await user.click(screen.getByRole("button", {name: "Save role"}));
    await waitFor(() => expect(Roles.update).toHaveBeenCalledWith("operator", expect.objectContaining({permissions: ["backups:read", "bindings:read"]})));
  });

  it("keeps individual choices and withholds bulk grants for a partially described catalog", () => {
    const duties = {resource:"bindings",label:"Scope assignments",permissions:[
      {key:"bindings:read",label:"View scope assignments",namespaced:false,broad:false},
    ]};
    render(<RoleEditorModal open onOpenChange={() => {}} role={{...mockRole, permissions:["bindings:read"]}}
      groups={[duties,mockGroups[1]]} />, {wrapper: Wrapper});
    expect(screen.queryByRole("checkbox", {name:/Select all in/})).toBeNull();
    expect(screen.getByRole("checkbox", {name:/bindings:read/})).toBeChecked();
    expect(screen.getByRole("checkbox", {name:/backups:write/})).toBeEnabled();
  });

  it("represents an exact parent duty once and removes its broad grant when a child is cleared", async () => {
    const user = userEvent.setup();
    vi.mocked(Roles.update).mockResolvedValue(mockRole);
    const keys = ["servers:edit", "servers:edit:settings", "servers:edit:files"];
    const group = {resource:"servers", label:"Game servers", permissions:keys.map(key => ({key, label:key, namespaced:false, broad:false}))};
    render(<RoleEditorModal open onOpenChange={() => {}} role={{...mockRole, permissions:[]}} groups={[group]} />, {wrapper:Wrapper});
    expect(screen.queryByRole("checkbox", {name:"servers:edit"})).toBeNull();
    await user.click(screen.getByRole("checkbox", {name:"Select all in servers:edit"}));
    expect(screen.getByRole("checkbox", {name:"servers:edit:settings"})).toBeChecked();
    await user.click(screen.getByRole("checkbox", {name:"servers:edit:files"}));
    await user.click(screen.getByRole("button", {name:"Save role"}));
    await waitFor(() => expect(Roles.update).toHaveBeenCalledWith("operator",expect.objectContaining({permissions:["servers:edit:settings"]})));
  });

  it("narrows a real broad capture grant without retaining it when an individual operation is cleared", async () => {
    const user = userEvent.setup();
    vi.mocked(Roles.update).mockResolvedValue(mockRole);
    const read = "captures:server:read", remove = "captures:server:delete", manage = "captures:manage";
    const permissions = [read, remove, manage].map(key => ({key, label:key, namespaced:true,
      broad:key === manage, overlaps:key === manage ? [read, remove] : []}));
    render(<RoleEditorModal open onOpenChange={() => {}} role={{...mockRole, permissions:[manage]}}
      groups={[{resource:"captures",label:"Network captures",permissions}]} />, {wrapper:Wrapper});
    const child = screen.getByRole("checkbox", {name:/captures:server:delete/});
    expect(child).toBeDisabled();
    expect(child).toHaveAccessibleDescription(/captures:manage/);
    await user.click(screen.getByRole("checkbox", {name:/captures:manage/}));
    const group = screen.getByRole("checkbox", {name:"Select all in Network captures"});
    await user.click(group);
    await user.click(child);
    expect(screen.getByRole("checkbox", {name:/captures:manage/})).not.toBeChecked();
    await user.click(screen.getByRole("button", {name:"Save role"}));
    await waitFor(() => expect(Roles.update).toHaveBeenCalledWith("operator", expect.objectContaining({permissions:[read]})));
  });

  it.each([
    ["templates:use", "approved-template-uid"],
    ["destinations:use", "approved-destination-uid"],
    ["servers:security", "runAsUser"],
    ["cluster:remove", "reviewed-registration-uid"],
  ])("requires an explicit server-approved target on creation for %s", async (key, uid) => {
    const user=userEvent.setup();
    server.use(http.get("/roles/permissions/options", ({request})=>{
      expect(new URL(request.url).searchParams.getAll("key")).toEqual([key]);
      return HttpResponse.json({[key]:[{id:uid,name:"Approved target"}]});
    }));
    vi.mocked(Roles.create).mockResolvedValue(mockRole);
    render(<RoleEditorModal open onOpenChange={()=>{}} role={null} groups={[{resource:"scope",label:"Scope",permissions:[{key,label:key,namespaced:false}]}]}/>,{wrapper:Wrapper});
    await user.type(screen.getByLabelText("Name"),"ordinary");
    await user.click(screen.getByRole("checkbox",{name:key}));
    const save=screen.getByRole("button",{name:"Create role"});
    expect(save).toBeDisabled();
    await user.click(await screen.findByRole("checkbox",{name:new RegExp(uid)}));
    expect(save).toBeEnabled();
    await user.click(save);
    await waitFor(()=>expect(Roles.create).toHaveBeenCalledWith(expect.objectContaining({name:"ordinary",permissions:[key],selections:{[key]:[uid]}})));
  });

  it("edits selected registration generations without expanding a selection into collection access", async () => {
    const user=userEvent.setup(),key="cluster:configureGateway";
    server.use(http.get("/roles/permissions/options",()=>HttpResponse.json({[key]:[{id:"east-uid",name:"East"},{id:"west-uid",name:"West"}]})));
    vi.mocked(Roles.update).mockResolvedValue(mockRole);
    const role={...mockRole,name:"gateway-helper",permissions:[key],selections:{[key]:["east-uid"]}};
    render(<RoleEditorModal open onOpenChange={()=>{}} role={role} groups={[{resource:"cluster",label:"Registrations",permissions:[{key,label:key,namespaced:false}]}]}/>, {wrapper:Wrapper});
    const old=await screen.findByRole("checkbox",{name:/East.*east-uid/});
    expect(old).toBeChecked();
    await user.click(old);
    expect(screen.getByRole("button",{name:"Save role"})).toBeDisabled();
    await user.click(screen.getByRole("checkbox",{name:/West.*west-uid/}));
    await user.click(screen.getByRole("button",{name:"Save role"}));
    await waitFor(()=>expect(Roles.update).toHaveBeenCalledWith("gateway-helper",expect.objectContaining({permissions:[key],selections:{[key]:["west-uid"]}})));
  });

  it("requires a current credential-impact preview when removing a local issuer", async () => {
    const user = userEvent.setup(), key="cluster:joinNode", uid="registered-local";
    const seen=vi.fn();
    const grant={selected:true,view:false,selections:[uid]};
    server.use(
      http.get("/roles/permissions/options",()=>HttpResponse.json({[key]:[{id:uid,name:"Local"}]})),
      http.post("/roles/permissions/issuance-preview",async({request})=>{
        seen(await request.json());
        return HttpResponse.json({preview:"reviewed-policy",credentials:[
          {duty:key,viewDuty:"cluster:registrations:read",scope:{cluster:"local",registrationUid:uid},before:grant,after:{selected:false,view:false},lifetimeHours:24},
          {duty:"cluster:issueKubeconfig",viewDuty:"cluster:registrations:read",scope:{cluster:"local",registrationUid:uid},before:{selected:false,view:false},after:{selected:false,view:false},lifetimeHours:1},
          {duty:"sftp:tokens:issue",viewDuty:"sftp:tokens:read",scope:{cluster:"local",registrationUid:uid},before:{selected:false,view:false},after:{selected:false,view:false}}
        ]});
      }),
    );
    render(<RoleEditorModal open onOpenChange={()=>{}} role={{...mockRole,name:"node-issuer",permissions:[key],selections:{[key]:[uid]}}} groups={[{resource:"cluster",label:"Registrations",permissions:[{key,label:key,namespaced:false}]}]}/>,{wrapper:Wrapper});
    await user.click(screen.getByRole("checkbox",{name:key}));
    await user.click(screen.getByRole("button",{name:"Preview impact"}));
    expect(await screen.findByText(/24 hours/)).toBeInTheDocument();
    expect(screen.getByText(/1 hour/)).toBeInTheDocument();
    expect(screen.getByText(/until separately revoked/)).toBeInTheDocument();
    expect(screen.getAllByText(/local \/ registered-local/)).toHaveLength(3);
    expect(screen.getByText(/Before.*requires cluster:registrations:read/)).toBeInTheDocument();
    expect(screen.getAllByText(/After.*Issuance unavailable/)).toHaveLength(3);
    expect(seen).toHaveBeenCalledWith(expect.objectContaining({name:"node-issuer",operation:"edit",permissions:[],selections:{}}));
    expect(Roles.update).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button",{name:"Save role"}));
    await waitFor(()=>expect(Roles.update).toHaveBeenCalledWith("node-issuer",expect.objectContaining({permissions:[],issuancePreview:"reviewed-policy"})));
  });

  it("renders when open with role and groups", () => {
    render(
      <RoleEditorModal
        open
        onOpenChange={() => {}}
        role={mockRole}
        groups={mockGroups}
      />,
      { wrapper: Wrapper },
    );
    expect(screen.getByText("Edit role: operator")).toBeInTheDocument();
    expect(
      screen.getByText("Select a group to grant all its permissions, or expand it to choose individual permissions."),
    ).toBeInTheDocument();
  });

  it("does not render when closed", () => {
    render(
      <RoleEditorModal
        open={false}
        onOpenChange={() => {}}
        role={mockRole}
        groups={mockGroups}
      />,
      { wrapper: Wrapper },
    );
    expect(screen.queryByText("Edit role: operator")).not.toBeInTheDocument();
  });

  it("populates description field with role description", () => {
    render(
      <RoleEditorModal
        open
        onOpenChange={() => {}}
        role={mockRole}
        groups={mockGroups}
      />,
      { wrapper: Wrapper },
    );
    const input = screen.getByDisplayValue("Manage game servers and backups");
    expect(input).toBeInTheDocument();
  });

  it("displays permission groups with correct labels", () => {
    render(
      <RoleEditorModal
        open
        onOpenChange={() => {}}
        role={mockRole}
        groups={mockGroups}
      />,
      { wrapper: Wrapper },
    );
    expect(screen.getByText("Game Servers")).toBeInTheDocument();
    expect(screen.getByText("Backups")).toBeInTheDocument();
  });

  it("displays all permissions for each group", () => {
    render(
      <RoleEditorModal
        open
        onOpenChange={() => {}}
        role={mockRole}
        groups={mockGroups}
      />,
      { wrapper: Wrapper },
    );
    expect(screen.getByText("servers:read")).toBeInTheDocument();
    expect(screen.getByText("servers:write")).toBeInTheDocument();
    expect(screen.getByText("servers:console")).toBeInTheDocument();
    expect(screen.getByText("backups:read")).toBeInTheDocument();
    expect(screen.getByText("backups:write")).toBeInTheDocument();
  });

  it("identifies permissions that can be scoped to a namespace", () => {
    render(
      <RoleEditorModal
        open
        onOpenChange={() => {}}
        role={mockRole}
        groups={mockGroups}
      />,
      { wrapper: Wrapper },
    );
    expect(screen.getAllByText("Namespace scoped")).toHaveLength(5);
  });

  it("renders Cancel and Save buttons", () => {
    render(
      <RoleEditorModal
        open
        onOpenChange={() => {}}
        role={mockRole}
        groups={mockGroups}
      />,
      { wrapper: Wrapper },
    );
    expect(screen.getByText("Cancel")).toBeInTheDocument();
    expect(screen.getByText("Save role")).toBeInTheDocument();
  });

  it("calls onOpenChange when Cancel button is clicked", async () => {
    const user = userEvent.setup();
    const onOpenChange = vi.fn();
    render(
      <RoleEditorModal
        open
        onOpenChange={onOpenChange}
        role={mockRole}
        groups={mockGroups}
      />,
      { wrapper: Wrapper },
    );
    await user.click(screen.getByText("Cancel"));
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });

  it("toggles permission checkbox on click", async () => {
    const user = userEvent.setup();
    render(
      <RoleEditorModal
        open
        onOpenChange={() => {}}
        role={mockRole}
        groups={mockGroups}
      />,
      { wrapper: Wrapper },
    );
    const firstCheckbox = screen.getByRole("checkbox", { name: /servers:read/ });
    // Initially should be checked (since it's in mockRole.permissions)
    expect(firstCheckbox).toBeChecked();
    // Uncheck it
    await user.click(firstCheckbox);
    expect(firstCheckbox).not.toBeChecked();
  });

  it("allows updating description", async () => {
    const user = userEvent.setup();
    render(
      <RoleEditorModal
        open
        onOpenChange={() => {}}
        role={mockRole}
        groups={mockGroups}
      />,
      { wrapper: Wrapper },
    );
    const input = screen.getByDisplayValue("Manage game servers and backups");
    await user.clear(input);
    await user.type(input, "New description");
    expect(input).toHaveValue("New description");
  });

  // F-126: creating a role with a name that already exists 409s, and the
  // save mutation had no error handler — the modal just stayed open silent.
  it("shows an error banner when saving a duplicate role name 409s", async () => {
    const user = userEvent.setup();
    vi.mocked(Roles.create).mockRejectedValueOnce(
      new APIError(409, "role \"operator\" already exists"),
    );
    render(
      <RoleEditorModal
        open
        onOpenChange={() => {}}
        role={null}
        groups={mockGroups}
      />,
      { wrapper: Wrapper },
    );
    await user.type(screen.getByLabelText("Name"), "operator");
    await user.click(screen.getByText("Create role"));
    expect(await screen.findByText(/already exists/i)).toBeInTheDocument();
  });
});
