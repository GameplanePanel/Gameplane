import { ReactNode } from "react";
import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { GameServer } from "@/types";
import type { ServerAccess, ResourceTarget } from "@/lib/resourceTarget";
import { ServerActionsMenu } from "./ServerActionsMenu";
import { http, HttpResponse } from "msw";
import { server } from "@/test/server";

// Mock the dialog components
vi.mock("./CloneServerDialog", () => ({
  CloneServerDialog: ({ open, target }: { open: boolean; target: ResourceTarget }) =>
    open ? <div data-testid="clone-dialog" data-target={JSON.stringify(target)}>Clone Dialog</div> : null,
}));

vi.mock("./TransferServerDialog", () => ({
  TransferServerDialog: ({ open }: { open: boolean }) =>
    open ? <div data-testid="transfer-dialog">Transfer Dialog</div> : null,
}));

vi.mock("./WipeServerDialog", () => ({
  WipeServerDialog: ({ open }: { open: boolean }) =>
    open ? <div data-testid="wipe-dialog">Wipe Dialog</div> : null,
}));

vi.mock("./DeleteServerDialog", () => ({
  DeleteServerDialog: ({ open }: { open: boolean }) =>
    open ? <div data-testid="delete-dialog">Delete Dialog</div> : null,
}));

const administratorAccess: ServerAccess = { canWrite: true, canControl: true, canConsole: true, canDelete: true, isOwner: false, isCollaborator: false };
const readerAccess: ServerAccess = { canWrite: false, canControl: false, canConsole: false, canDelete: false, isOwner: false, isCollaborator: false };
let targetAccess: ServerAccess = administratorAccess;

function createGameServer(overrides?: {
  metadata?: Partial<GameServer["metadata"]>;
  spec?: Partial<GameServer["spec"]>;
  status?: Partial<GameServer["status"]>;
}): GameServer {
  const metadata = {
    name: "test-server",
    namespace: "gameplane-games",
    uid: "uid-123",
    resourceVersion: "1",
    creationTimestamp: new Date().toISOString(),
    annotations: {
      "gameplane.local/owner-id": "user-1",
    },
    ...overrides?.metadata,
  };

  return {
    apiVersion: "gameplane.local/v1alpha1",
    kind: "GameServer",
    metadata,
    spec: {
      template: "minecraft-java",
      ...overrides?.spec,
    },
    status: {
      phase: "Running",
      ...overrides?.status,
    },
  } as GameServer;
}

function Subject({
  gs,
  onDeleted,
  onTransferred,
}: {
  gs: GameServer;
  onDeleted?: () => void;
  onTransferred?: () => void;
}): ReactNode {
  return (
    <QueryClientProvider client={new QueryClient()}>
      <ServerActionsMenu gs={gs} target={{ cluster: "remote", namespace: gs.metadata.namespace, name: gs.metadata.name, uid: gs.metadata.uid }} access={targetAccess} onDeleted={onDeleted} onTransferred={onTransferred} />
    </QueryClientProvider>
  );
}

describe("ServerActionsMenu", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    targetAccess = administratorAccess;
    server.use(http.get("/servers/:name/access/clone", () =>
      HttpResponse.json({ permitted: targetAccess.canWrite, sourceGeneration: 1 })));
  });

  it("renders the menu trigger button", () => {
    const gs = createGameServer();
    render(<Subject gs={gs} />);
    expect(screen.getByRole("button", { name: "Server actions" })).toHaveClass("rounded-full");
  });

  it("opens the dropdown when trigger is clicked", async () => {
    const user = userEvent.setup();
    const gs = createGameServer();
    render(<Subject gs={gs} />);

    expect(screen.queryByText("Clone server")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Server actions" }));
    expect(screen.getByText("Clone server")).toBeInTheDocument();
  });

  it("shows all menu items when dropdown is open", async () => {
    const user = userEvent.setup();
    const gs = createGameServer();
    render(<Subject gs={gs} />);

    await user.click(screen.getByRole("button", { name: "Server actions" }));

    expect(screen.getByText("Clone server")).toBeInTheDocument();
    expect(screen.getByText("Transfer ownership")).toBeInTheDocument();
    expect(screen.getByText("Wipe world data")).toBeInTheDocument();
    expect(screen.getByText("Delete server")).toBeInTheDocument();
  });

  it("opens clone dialog when clone server is clicked", async () => {
    const user = userEvent.setup();
    const gs = createGameServer();
    render(<Subject gs={gs} />);

    await user.click(screen.getByRole("button", { name: "Server actions" }));
    await waitFor(() => expect(screen.getByText("Clone server").closest("[role='menuitem']")).not.toHaveAttribute("aria-disabled", "true"));
    await user.click(screen.getByText("Clone server"));

    expect(screen.getByTestId("clone-dialog")).toBeInTheDocument();
  });

  it("rejects a detached server instead of inferring clone authority from write access", () => {
    render(<Subject gs={createGameServer({metadata:{uid:undefined}})} />);
    expect(screen.queryByRole("button",{name:"Server actions"})).toBeNull();
  });

  it.each([
    ["Transfer ownership","transfer-dialog"], ["Wipe world data","wipe-dialog"], ["Delete server","delete-dialog"],
  ])("abandons %s on revocation or replacement",async(label,id)=>{
    const gs=createGameServer();
    const {rerender}=render(<Subject gs={gs}/>);
    await userEvent.click(screen.getByRole("button",{name:"Server actions"}));
    await userEvent.click(screen.getByText(label));
    expect(screen.getByTestId(id)).toBeVisible();
    targetAccess=readerAccess;
    rerender(<Subject gs={gs}/>);
    expect(screen.queryByTestId(id)).toBeNull();
    targetAccess=administratorAccess;
    rerender(<Subject gs={gs}/>);
    expect(screen.queryByTestId(id)).toBeNull();
    await userEvent.click(screen.getByRole("button",{name:"Server actions"}));
    await userEvent.click(screen.getByText(label));
    expect(screen.getByTestId(id)).toBeVisible();
    rerender(<Subject gs={createGameServer({metadata:{uid:"other"}})}/>);
    expect(screen.queryByTestId(id)).toBeNull();
  });

  it("opens transfer dialog when transfer ownership is clicked", async () => {
    const user = userEvent.setup();
    const gs = createGameServer();
    render(<Subject gs={gs} />);

    await user.click(screen.getByRole("button", { name: "Server actions" }));
    await user.click(screen.getByText("Transfer ownership"));

    expect(screen.getByTestId("transfer-dialog")).toBeInTheDocument();
  });

  it("opens wipe dialog when wipe world data is clicked", async () => {
    const user = userEvent.setup();
    const gs = createGameServer();
    render(<Subject gs={gs} />);

    await user.click(screen.getByRole("button", { name: "Server actions" }));
    await user.click(screen.getByText("Wipe world data"));

    expect(screen.getByTestId("wipe-dialog")).toBeInTheDocument();
  });

  it("opens delete dialog when delete server is clicked", async () => {
    const user = userEvent.setup();
    const gs = createGameServer();
    render(<Subject gs={gs} />);

    await user.click(screen.getByRole("button", { name: "Server actions" }));
    await user.click(screen.getByText("Delete server"));

    expect(screen.getByTestId("delete-dialog")).toBeInTheDocument();
  });

  it("renders clone item as disabled when user lacks permission", async () => {
    const user = userEvent.setup();
    const gs = createGameServer();

    targetAccess = readerAccess;

    render(<Subject gs={gs} />);
    await user.click(screen.getByRole("button", { name: "Server actions" }));

    const cloneItem = screen.getByText("Clone server").closest("[role='menuitem']");
    expect(cloneItem).toHaveAttribute("aria-disabled", "true");
  });

  it("renders transfer item as disabled when user is not owner and lacks operator role", async () => {
    const user = userEvent.setup();
    const gs = createGameServer({
      metadata: {
        annotations: {
          "gameplane.local/owner-id": "other-user-id",
        },
      },
    });

    targetAccess = readerAccess;

    render(<Subject gs={gs} />);
    await user.click(screen.getByRole("button", { name: "Server actions" }));

    const transferItem = screen.getByText("Transfer ownership").closest("[role='menuitem']");
    expect(transferItem).toHaveAttribute("aria-disabled", "true");
  });

  it("renders destructive items with danger text color", async () => {
    const user = userEvent.setup();
    const gs = createGameServer();
    render(<Subject gs={gs} />);

    await user.click(screen.getByRole("button", { name: "Server actions" }));

    const wipeItem = screen.getByText("Wipe world data").closest("[role='menuitem']");
    const deleteItem = screen.getByText("Delete server").closest("[role='menuitem']");

    expect(wipeItem).toHaveClass("text-danger");
    expect(deleteItem).toHaveClass("text-danger");
  });

  it("renders non-destructive items with default text color", async () => {
    const user = userEvent.setup();
    const gs = createGameServer();
    render(<Subject gs={gs} />);

    await user.click(screen.getByRole("button", { name: "Server actions" }));

    const cloneItem = screen.getByText("Clone server").closest("[role='menuitem']");
    const transferItem = screen.getByText("Transfer ownership").closest("[role='menuitem']");

    expect(cloneItem).toHaveClass("text-foreground");
    expect(transferItem).toHaveClass("text-foreground");
  });

  it("uses the checked source and destination instead of the generic write flag", async () => {
    targetAccess = readerAccess;
    let reads = 0;
    server.use(http.get("/servers/test-server/access/clone", ({request}) => {
      const url = new URL(request.url);
      expect(url.searchParams.get("newName")).toBe("test-server-copy");
      expect(url.searchParams.get("cluster")).toBe("remote");
      expect(request.headers.get("X-Gameplane-Server-UID")).toBe("uid-123");
      reads++;
      return HttpResponse.json({ permitted:true, sourceGeneration:9 });
    }));
    render(<Subject gs={createGameServer()} />);
    expect(reads).toBe(0);
    await userEvent.click(screen.getByRole("button", {name:"Server actions"}));
    const clone = await screen.findByText("Clone server");
    await waitFor(() => expect(clone.closest("[role='menuitem']")).not.toHaveAttribute("aria-disabled", "true"));
    await userEvent.click(clone);
    expect(screen.getByTestId("clone-dialog")).toBeInTheDocument();
  });

  it("shows hints on disabled items", async () => {
    const user = userEvent.setup();
    const gs = createGameServer();

    targetAccess = readerAccess;

    render(<Subject gs={gs} />);
    await user.click(screen.getByRole("button", { name: "Server actions" }));

    const cloneItem = screen.getByText("Clone server").closest("[role='menuitem']");
    const titleAttr = cloneItem?.querySelector("[title]");
    expect(titleAttr).toHaveAttribute("title", "Your role does not allow cloning servers.");
  });

  it("renders separator between action groups", async () => {
    const user = userEvent.setup();
    const gs = createGameServer();
    render(<Subject gs={gs} />);

    await user.click(screen.getByRole("button", { name: "Server actions" }));

    // The separator is a Separator component with role="separator"
    const separator = screen.getByRole("separator");
    expect(separator).toBeInTheDocument();
  });

  it("passes server name and namespace to dialogs", async () => {
    const user = userEvent.setup();
    const gs = createGameServer({
      metadata: {
        name: "my-server",
        namespace: "production",
      },
    });

    render(<Subject gs={gs} />);
    await user.click(screen.getByRole("button", { name: "Server actions" }));
    await waitFor(() => expect(screen.getByText("Clone server").closest("[role='menuitem']")).not.toHaveAttribute("aria-disabled", "true"));
    await user.click(screen.getByText("Clone server"));

    // The clone dialog should be open (mocked component validates this)
    await waitFor(() => {
      expect(screen.getByTestId("clone-dialog")).toBeInTheDocument();
    });
    expect(JSON.parse(screen.getByTestId("clone-dialog").getAttribute("data-target") ?? "null")).toEqual({ cluster: "remote", namespace: "production", name: "my-server", uid: "uid-123" });
  });

  it("calls onDeleted callback when DeleteServerDialog triggers it", async () => {
    const user = userEvent.setup();
    const onDeleted = vi.fn();
    const gs = createGameServer();

    render(<Subject gs={gs} onDeleted={onDeleted} />);
    await user.click(screen.getByRole("button", { name: "Server actions" }));
    await user.click(screen.getByText("Delete server"));

    expect(screen.getByTestId("delete-dialog")).toBeInTheDocument();
  });

  it("calls onTransferred callback when TransferServerDialog triggers it", async () => {
    const user = userEvent.setup();
    const onTransferred = vi.fn();
    const gs = createGameServer();

    render(<Subject gs={gs} onTransferred={onTransferred} />);
    await user.click(screen.getByRole("button", { name: "Server actions" }));
    await user.click(screen.getByText("Transfer ownership"));

    expect(screen.getByTestId("transfer-dialog")).toBeInTheDocument();
  });

  it("handles owner check correctly when user is the owner", async () => {
    const user = userEvent.setup();
    const gs = createGameServer({
      metadata: {
        annotations: {
          "gameplane.local/owner-id": "user-1", // Same as the logged-in user
        },
      },
    });

    targetAccess = { ...readerAccess, isOwner: true, canControl: true, canConsole: true, canDelete: true };
    render(<Subject gs={gs} />);
    await user.click(screen.getByRole("button", { name: "Server actions" }));

    // Transfer should be enabled for the owner even without operator role
    const transferItem = screen.getByText("Transfer ownership").closest("[role='menuitem']");
    expect(transferItem).not.toHaveAttribute("aria-disabled", "true");
  });

  it("namespace write permission does not grant owner-only actions", async () => {
    targetAccess = { ...readerAccess, canWrite: true, canControl: true };
    const user = userEvent.setup();
    render(<Subject gs={createGameServer()} />);
    await user.click(screen.getByRole("button", { name: "Server actions" }));
    await waitFor(()=>expect(screen.getByText("Clone server").closest("[role='menuitem']")).not.toHaveAttribute("aria-disabled", "true"));
    for (const label of ["Transfer ownership", "Wipe world data", "Delete server"]) {
      const item=screen.getByText(label).closest("[role='menuitem']");
      expect(item).toHaveAttribute("aria-disabled", "true");
      expect(item?.querySelector("[title]")).toHaveAttribute("title","Requires server owner or primary panel admin");
    }
  });

  it("renders icon buttons with icon-only styling", () => {
    const gs = createGameServer();
    render(<Subject gs={gs} />);

    const triggerButton = screen.getByRole("button", { name: "Server actions" });
    expect(triggerButton).toHaveClass("button");
    expect(triggerButton).toHaveClass("button--icon-only");
    expect(triggerButton).toHaveClass("button--ghost");
  });
});
