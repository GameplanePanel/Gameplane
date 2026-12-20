import { describe, it, expect, vi, beforeEach } from "vitest";
import type { ReactNode } from "react";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { http, HttpResponse } from "msw";
import { server } from "@/test/server";
import { makeUser } from "@/test/factories";
import { ResourceTargetProvider } from "@/lib/resourceTarget";
import { TransferServerDialog } from "./TransferServerDialog";

const mockUsers = [
  { id: 1, username: "alice" },
  { id: 2, username: "bob" },
  { id: 3, username: "charlie" },
];

const mockServer = {
  metadata: {
    name: "test-server",
    namespace: "default",
    uid: "server-uid",
    annotations: {
      "gameplane.local/owner": "alice",
    },
  },
};

const { mockGetServer, mockListUsers, mockTransfer } = vi.hoisted(() => ({
  mockGetServer: vi.fn(),
  mockListUsers: vi.fn(),
  mockTransfer: vi.fn(),
}));

vi.mock("@/lib/endpoints", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/endpoints")>();
  const Servers = { ...actual.Servers, get: mockGetServer, transfer: mockTransfer };
  const createResourceClient: typeof actual.createResourceClient = vi.fn((...args: Parameters<typeof actual.createResourceClient>) => ({
    ...actual.createResourceClient(...args),
    Servers: { ...actual.createResourceClient(...args).Servers, get: mockGetServer, transfer: mockTransfer },
    withSignal: (signal: AbortSignal) => createResourceClient(args[0], signal),
  }));
  return { ...actual, Servers, createResourceClient };
});

const actor = (...permissions:string[]) => makeUser({id:77,permissions:{"*":permissions}});
const submit = () => screen.getByRole("button",{name:"Transfer"});
const openDialog = () => <TransferServerDialog name="test-server" open onOpenChange={vi.fn()} />;
const optionsPath = "/servers/test-server/access/transfer-options";
function transferParams(request: Request) {
  const params = new URL(request.url).searchParams;
  expect(params.getAll("cluster")).toEqual(["remote"]);
  expect(params.getAll("namespace")).toEqual(["default"]);
  expect(request.headers.get("X-Gameplane-Server-UID")).toBe("server-uid");
  return params;
}
function renderWithQuery(component: ReactNode, permissions = ["users:read"], fullSettings=true) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  server.use(http.get("/users/me",()=>HttpResponse.json(actor(...permissions))));
  const view = (uid="server-uid",canDelete=true) => <QueryClientProvider client={queryClient}>
    <ResourceTargetProvider target={{cluster:"remote",namespace:"default",name:"test-server",uid}} access={{
      isOwner:false,canDelete,canWrite:true,canControl:true,canConsole:false,isCollaborator:false,fullSettings,
    }}>{component}</ResourceTargetProvider>
  </QueryClientProvider>;
  return {...render(view()),view,client:queryClient};
}

describe("TransferServerDialog", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockTransfer.mockResolvedValue(undefined);
    mockGetServer.mockResolvedValue(mockServer);
    mockListUsers.mockResolvedValue(mockUsers);
    server.use(http.get(optionsPath, async ({request}) => {
      expect(transferParams(request).has("username")).toBe(false);
      try {
        return HttpResponse.json(await mockListUsers());
      } catch {
        return new HttpResponse(null, {status:403});
      }
    }));
  });

  it("uses only IDs and names for users:list without requesting exact lookup",async()=>{
    renderWithQuery(openDialog(),["users:list"]);
    await userEvent.click(await screen.findByRole("button",{name:"Select a user…"}));
    await screen.findByRole("option",{name:"bob (#2)"});
    expect(screen.queryByRole("option",{name:/alice/})).toBeNull();
    expect(screen.queryByRole("button",{name:"Look up"})).toBeNull();
  });

  it("discards a pending account even if an older projection includes it",async()=>{
    mockListUsers.mockResolvedValue([...mockUsers,{id:10,username:"pending",provider:"pending"}]);
    renderWithQuery(openDialog(),["users:read"]);
    await userEvent.click(await screen.findByRole("button",{name:"Select a user…"}));
    await screen.findByRole("option",{name:"bob (#2)"});
    expect(screen.queryByRole("option",{name:/pending/})).toBeNull();
  });

  it("looks up only the requested username, withdraws on edits, and confirms the same ID",async()=>{
    const names:string[]=[];
    server.use(http.get(optionsPath,({request})=>{
      const username=transferParams(request).get("username")!;
      names.push(username);
      return HttpResponse.json([{username,id:42}]);
    }));
    renderWithQuery(openDialog(),["users:lookup"]);
    const name=await screen.findByRole("textbox",{name:"Exact username"});
    await userEvent.type(name,"river");
    expect(names).toHaveLength(0);
    expect(submit()).toBeDisabled();
    await userEvent.click(screen.getByRole("button",{name:"Look up"}));
    expect(await screen.findByText("Transfer this server to river (#42)?")).toBeVisible();
    await userEvent.type(name,"s");
    expect(submit()).toBeDisabled();
    expect(screen.queryByText(/#42/)).toBeNull();
    await userEvent.click(screen.getByRole("button",{name:"Look up"}));
    await screen.findByText("Transfer this server to rivers (#42)?");
    await userEvent.click(submit());
    await waitFor(()=>expect(mockTransfer).toHaveBeenCalledWith("test-server",42,"default"));
    expect(mockListUsers).not.toHaveBeenCalled();
    expect(names).toEqual(["river","rivers","rivers"]);
  });

  it("refuses a replacement account returned at confirmation",async()=>{
    let id=42;
    server.use(http.get(optionsPath,()=>HttpResponse.json([{username:"river",id}])));
    renderWithQuery(openDialog(),["users:lookup"]);
    await userEvent.type(await screen.findByRole("textbox",{name:"Exact username"}),"river");
    await userEvent.click(screen.getByRole("button",{name:"Look up"}));
    await screen.findByText("Transfer this server to river (#42)?");
    id=43;
    await userEvent.click(submit());
    await waitFor(()=>expect(screen.queryByText(/Transfer this server to/)).toBeNull());
    expect(submit()).toBeDisabled();
    expect(mockTransfer).not.toHaveBeenCalled();
  });

  it("withdraws a directory selection that becomes ineligible before confirmation", async () => {
    renderWithQuery(openDialog(), ["users:list"]);
    await userEvent.click(await screen.findByRole("button", {name:"Select a user…"}));
    await userEvent.click(await screen.findByRole("option", {name:"bob (#2)"}));
    await screen.findByText("Transfer this server to bob (#2)?");
    mockListUsers.mockResolvedValue(mockUsers.filter(u => u.id !== 2));
    await userEvent.click(submit());
    await waitFor(() => expect(screen.queryByText(/Transfer this server to/)).toBeNull());
    expect(mockTransfer).not.toHaveBeenCalled();
  });

  it.each([
    { reason: "missing", rows: [] },
    { reason: "mismatched", rows: [{ username: "other", id: 44 }] },
    { reason: "ambiguous", rows: [{ username: "river", id: 44 }, { username: "river", id: 45 }] },
  ])(
    "refuses a $reason exact response", async ({ rows }) => {
      server.use(http.get(optionsPath, () => HttpResponse.json(rows)));
      renderWithQuery(openDialog(), ["users:lookup"]);
      await userEvent.type(await screen.findByRole("textbox", {name:"Exact username"}), "river");
      await userEvent.click(screen.getByRole("button", {name:"Look up"}));
      expect(await screen.findByRole("alert")).toHaveTextContent("could not be verified");
      expect(submit()).toBeDisabled();
    },
  );

  it("accepts only a positive, safe account ID without directory permissions, and omits a redacted owner",async()=>{
    mockGetServer.mockResolvedValue({...mockServer,metadata:{...mockServer.metadata,annotations:undefined}});
    renderWithQuery(openDialog(),[],false);
    const input=await screen.findByRole("textbox",{name:"User ID"});
    expect(screen.queryByText(/Current owner/)).toBeNull();
    expect(screen.queryByRole("button",{name:"Look up"})).toBeNull();
    for(const value of ["","0","-1","+2","01","5.2","1e3"," 3","9007199254740992"]){
      fireEvent.change(input,{target:{value}});
      expect(submit()).toBeDisabled();
    }
    fireEvent.change(input,{target:{value:"42"}});
    expect(screen.getByText("Transfer this server to #42?")).toBeVisible();
    await userEvent.click(submit());
    await waitFor(()=>expect(mockTransfer).toHaveBeenCalledWith("test-server",42,"default"));
    expect(mockListUsers).not.toHaveBeenCalled();
  });

  it.each(["directory","role","uid","authority","owner"])("drops the recipient after a change of %s",async reason=>{
    const {client,view,rerender}=renderWithQuery(openDialog());
    await userEvent.click(await screen.findByRole("button",{name:"Select a user…"}));
    await userEvent.click(await screen.findByRole("option",{name:"bob (#2)"}));
    expect(await screen.findByText("Transfer this server to bob (#2)?")).toBeVisible();
    if(reason==="directory") {
      mockListUsers.mockRejectedValue(new Error("Permission denied"));
      await act(()=>client.invalidateQueries());
    } else if (reason==="role") {
      act(()=>{client.setQueryData(["me"],actor("users:lookup"));});
      expect(await screen.findByRole("textbox",{name:"Exact username"})).toHaveValue("");
    } else if(reason==="owner") {
      mockGetServer.mockResolvedValue({...mockServer,metadata:{...mockServer.metadata,annotations:{"gameplane.local/owner":"charlie"}}});
      await act(()=>client.invalidateQueries());
    } else {
      rerender(reason==="uid"?view("new-uid"):view("server-uid",false));
    }
    await waitFor(()=>expect(screen.queryByText(/Transfer this server to/)).toBeNull());
    expect(screen.queryByRole("textbox",{name:"User ID"})).toBeNull();
    const button=screen.queryByRole("button",{name:"Transfer"});
    if (button) expect(button).toBeDisabled();
    expect(mockTransfer).not.toHaveBeenCalled();
  });

  it("does not render content when closed", () => {
    renderWithQuery(
      <TransferServerDialog
        name="test-server"
        open={false}
        onOpenChange={() => {}}
      />,
    );

    expect(screen.queryByText(/Transfer test-server/)).not.toBeInTheDocument();
  });

  it("renders title and current owner when open", async () => {
    renderWithQuery(
      <TransferServerDialog
        name="test-server"
        open
        onOpenChange={() => {}}
      />,
    );

    await waitFor(() => {
      expect(screen.getByText("Transfer test-server")).toBeInTheDocument();
    });
    // The owner comes from the async Servers.get() query, which resolves
    // after the (static) modal heading is already on screen — wait for it
    // rather than asserting synchronously right after the heading appears.
    await waitFor(() => {
      expect(screen.getByText(/Current owner: alice/)).toBeInTheDocument();
    });
  });

  it("displays 'unassigned' when server has no owner", async () => {
    const serverNoOwner = {
      metadata: {
        name: "test-server",
        namespace: "default",
        uid:"server-uid",
        annotations: {},
      },
    };
    mockGetServer.mockResolvedValueOnce(serverNoOwner);

    renderWithQuery(
      <TransferServerDialog
        name="test-server"
        open
        onOpenChange={() => {}}
      />,
    );

    await waitFor(() => {
      expect(screen.getByText(/Current owner: unassigned/)).toBeInTheDocument();
    });
  });

  it("renders user list in popover when trigger is clicked", async () => {
    renderWithQuery(
      <TransferServerDialog
        name="test-server"
        open
        onOpenChange={() => {}}
      />,
    );

    await waitFor(() => {
      expect(screen.getByText("Select a user…")).toBeInTheDocument();
    });

    const trigger = screen.getByText("Select a user…").closest("[role='button']");
    if (trigger) {
      await userEvent.click(trigger);
    }

    await waitFor(() => {
      const options = screen.getAllByRole("option");
      expect(options.length).toBeGreaterThan(0);
    });
  });

  it("selects a user from the list", async () => {
    renderWithQuery(
      <TransferServerDialog
        name="test-server"
        open
        onOpenChange={() => {}}
      />,
    );

    await waitFor(() => {
      expect(screen.getByText("Select a user…")).toBeInTheDocument();
    });

    const trigger = screen.getByText("Select a user…").closest("[role='button']");
    if (trigger) {
      await userEvent.click(trigger);
    }

    const bobOption = await waitFor(() => {
      const option = screen.getAllByRole("option").find((el) => el.textContent === "bob (#2)");
      if (!option) throw new Error("bob option not found");
      return option;
    });
    await userEvent.click(bobOption);

    // After selection, the trigger text should update
    await waitFor(() => {
      const trigger2 = screen.queryByText("bob (#2)");
      expect(trigger2).toBeInTheDocument();
    });
  });

  it("disables Transfer button until user is selected", async () => {
    renderWithQuery(
      <TransferServerDialog
        name="test-server"
        open
        onOpenChange={() => {}}
      />,
    );

    await waitFor(() => {
      const btn = screen.getByRole("button", { name: "Transfer" });
      expect(btn).toBeDisabled();
    });
  });

  it("enables Transfer button after user is selected", async () => {
    renderWithQuery(
      <TransferServerDialog
        name="test-server"
        open
        onOpenChange={() => {}}
      />,
    );

    await waitFor(() => {
      expect(screen.getByText("Select a user…")).toBeInTheDocument();
    });

    const trigger = screen.getByText("Select a user…").closest("[role='button']");
    if (trigger) {
      await userEvent.click(trigger);
    }

    const bobOption = await waitFor(() => {
      const option = screen.getAllByRole("option").find((el) => el.textContent === "bob (#2)");
      if (!option) throw new Error("bob option not found");
      return option;
    });
    await userEvent.click(bobOption);

    await waitFor(() => {
      const btn = screen.getByRole("button", { name: "Transfer" });
      expect(btn).not.toBeDisabled();
    });
  });

  it("calls onOpenChange when Cancel is clicked", async () => {
    const onOpenChange = vi.fn();
    let resolveSource!: (server: typeof mockServer) => void;
    mockGetServer.mockReturnValueOnce(new Promise<typeof mockServer>(resolve => { resolveSource = resolve; }));

    renderWithQuery(
      <TransferServerDialog
        name="test-server"
        open
        onOpenChange={onOpenChange}
      />,
    );

    const cancel = await screen.findByRole("button", { name: "Cancel" });
    expect(cancel).toBeEnabled();
    expect(submit()).toBeDisabled();
    await act(async () => { resolveSource(mockServer); });
    await screen.findByText("Select a user…");
    expect(screen.getByRole("button", { name: "Cancel" })).toBe(cancel);
    await userEvent.click(cancel);
    expect(onOpenChange).toHaveBeenCalledWith(false);
    expect(mockTransfer).not.toHaveBeenCalled();
  });

  it("displays error when users list fails", async () => {
    const error = new Error("Permission denied");
    mockListUsers.mockRejectedValueOnce(error);

    renderWithQuery(
      <TransferServerDialog
        name="test-server"
        open
        onOpenChange={() => {}}
      />,
    );

    await waitFor(() => {
      expect(screen.getByText(/Could not load the user list/)).toBeInTheDocument();
      expect(screen.queryByRole("textbox",{name:"User ID"})).toBeNull();
      expect(submit()).toBeDisabled();
    });
  });

  it("displays transfer error message when mutation fails", async () => {
    mockTransfer.mockRejectedValueOnce(new Error("Transfer failed"));

    const onOpenChange = vi.fn();

    renderWithQuery(
      <TransferServerDialog
        name="test-server"
        open
        onOpenChange={onOpenChange}
      />,
    );

    await waitFor(() => {
      expect(screen.getByText("Select a user…")).toBeInTheDocument();
    });

    const trigger = screen.getByText("Select a user…").closest("[role='button']");
    if (trigger) {
      await userEvent.click(trigger);
    }

    const bobOption = await waitFor(() => {
      const option = screen.getAllByRole("option").find((el) => el.textContent === "bob (#2)");
      if (!option) throw new Error("bob option not found");
      return option;
    });
    await userEvent.click(bobOption);

    const transferBtn = await screen.findByRole("button", { name: "Transfer" });
    await userEvent.click(transferBtn);

    await waitFor(() => {
      expect(screen.getByText(/Transfer failed/)).toBeInTheDocument();
    });
  });

  it("shows busy label during transfer", async () => {
    mockTransfer.mockImplementation(
      () =>
        new Promise((resolve) => {
          setTimeout(() => resolve(mockServer), 1000);
        }),
    );

    renderWithQuery(
      <TransferServerDialog
        name="test-server"
        open
        onOpenChange={() => {}}
      />,
    );

    await waitFor(() => {
      expect(screen.getByText("Select a user…")).toBeInTheDocument();
    });

    const trigger = screen.getByText("Select a user…").closest("[role='button']");
    if (trigger) {
      await userEvent.click(trigger);
    }

    const bobOption = await waitFor(() => {
      const option = screen.getAllByRole("option").find((el) => el.textContent === "bob (#2)");
      if (!option) throw new Error("bob option not found");
      return option;
    });
    await userEvent.click(bobOption);

    const transferBtn = await screen.findByRole("button", { name: "Transfer" });
    await userEvent.click(transferBtn);

    await waitFor(() => {
      expect(screen.getByRole("button", { name: /Transferring/ })).toBeInTheDocument();
    });
  });

  it("calls onTransferred callback on success", async () => {
    const onTransferred = vi.fn();
    const onOpenChange = vi.fn();

    renderWithQuery(
      <TransferServerDialog
        name="test-server"
        open
        onOpenChange={onOpenChange}
        onTransferred={onTransferred}
      />,
    );

    await waitFor(() => {
      expect(screen.getByText("Select a user…")).toBeInTheDocument();
    });

    const trigger = screen.getByText("Select a user…").closest("[role='button']");
    if (trigger) {
      await userEvent.click(trigger);
    }

    const bobOption = await waitFor(() => {
      const option = screen.getAllByRole("option").find((el) => el.textContent === "bob (#2)");
      if (!option) throw new Error("bob option not found");
      return option;
    });
    await userEvent.click(bobOption);

    const transferBtn = await screen.findByRole("button", { name: "Transfer" });
    await userEvent.click(transferBtn);

    await waitFor(() => {
      expect(onTransferred).toHaveBeenCalled();
      expect(onOpenChange).toHaveBeenCalledWith(false);
    });
  });
});
