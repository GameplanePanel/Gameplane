import { describe, it, expect, vi, beforeEach } from "vitest";
import type { ReactNode } from "react";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import { server } from "@/test/server";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { CloneServerDialog } from "./CloneServerDialog";
import { APIError } from "@/lib/api";

// Mock the endpoints
vi.mock("@/lib/endpoints", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/endpoints")>();
  const Servers = { ...actual.Servers, clone: vi.fn() };
  const createResourceClient: typeof actual.createResourceClient = vi.fn((...args: Parameters<typeof actual.createResourceClient>) => ({
    ...actual.createResourceClient(...args),
    Servers: { ...actual.createResourceClient(...args).Servers, clone: Servers.clone },
    withSignal: (signal: AbortSignal) => createResourceClient(args[0], signal),
  }));
  return { ...actual, Servers, createResourceClient };
});

// Mock the router
const mockNavigate = vi.fn();
vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => mockNavigate,
}));

const queryClient = new QueryClient({
  defaultOptions: {
    queries: { retry: false },
    mutations: { retry: false },
  },
});

const Wrapper = ({ children }: { children: ReactNode }) => (
  <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
);

const local = {name:"source", cluster:"local", namespace:"team-a", uid:"source-uid"};
const submitButton = () => screen.getByRole("button", {name:"Clone server"});
async function submitPreview() {
  await waitFor(()=>expect(submitButton()).toBeEnabled());
  await userEvent.click(submitButton());
}

describe("CloneServerDialog", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockNavigate.mockClear();
    queryClient.clear();
    server.use(http.get("/servers/source/access/clone", () =>
      HttpResponse.json({permitted:true,sourceGeneration:1})));
  });

  it("renders when open", () => {
    render(
      <CloneServerDialog
        open
        onOpenChange={() => {}}
        sourceName="minecraft-server"
      />,
      { wrapper: Wrapper },
    );
    expect(screen.getByRole("heading", { name: "Clone server" })).toBeInTheDocument();
    expect(
      screen.getByText(
        "Copies configuration without world data. Network capture starts off.",
      ),
    ).toBeInTheDocument();
  });

  it("does not render when closed", () => {
    render(
      <CloneServerDialog
        open={false}
        onOpenChange={() => {}}
        sourceName="minecraft-server"
      />,
      { wrapper: Wrapper },
    );
    expect(screen.queryByText("Clone server")).not.toBeInTheDocument();
  });

  it("populates new name input with source name + '-copy' when opening", () => {
    render(
      <CloneServerDialog
        open
        onOpenChange={() => {}}
        sourceName="test-server"
      />,
      { wrapper: Wrapper },
    );
    const input = screen.getByDisplayValue("test-server-copy");
    expect(input).toBeInTheDocument();
  });

  it("truncates long source names to 52 chars when creating suggested name", () => {
    const longName = "a".repeat(70);
    render(
      <CloneServerDialog
        open
        onOpenChange={() => {}}
        sourceName={longName}
      />,
      { wrapper: Wrapper },
    );
    const input = screen.getByDisplayValue("a".repeat(52) + "-copy");
    expect(input).toBeInTheDocument();
  });

  it("updates input value when user types", async () => {
    const user = userEvent.setup();
    render(
      <CloneServerDialog
        open
        onOpenChange={() => {}}
        sourceName="source"
      />,
      { wrapper: Wrapper },
    );
    const input = screen.getByDisplayValue("source-copy") as HTMLInputElement;
    await user.clear(input);
    await user.type(input, "new-server-name");
    expect(input.value).toBe("new-server-name");
  });

  it("shows validation error for invalid name", async () => {
    const user = userEvent.setup();
    render(
      <CloneServerDialog
        open
        onOpenChange={() => {}}
        sourceName="source"
      />,
      { wrapper: Wrapper },
    );
    const input = screen.getByDisplayValue("source-copy") as HTMLInputElement;
    await user.clear(input);
    await user.type(input, "INVALID_NAME");
    expect(
      screen.getByText("Name must start with a letter and use lowercase letters, digits, dashes (max 57)"),
    ).toBeInTheDocument();
  });

  it("disables clone button when name is invalid", async () => {
    const user = userEvent.setup();
    render(
      <CloneServerDialog
        open
        onOpenChange={() => {}}
        sourceName="source"
      />,
      { wrapper: Wrapper },
    );
    const input = screen.getByDisplayValue("source-copy") as HTMLInputElement;
    await user.clear(input);
    await user.type(input, "INVALID");
    const cloneBtn = screen.getByRole("button", { name: "Clone server" });
    expect(cloneBtn).toBeDisabled();
  });

  it("requires a verified source even with a valid name", () => {
    render(
      <CloneServerDialog
        open
        onOpenChange={() => {}}
        sourceName="source"
      />,
      { wrapper: Wrapper },
    );
    const input = screen.getByDisplayValue("source-copy") as HTMLInputElement;
    expect(input).toBeInTheDocument();
    const cloneBtn = screen.getByRole("button", { name: "Clone server" });
    expect(cloneBtn).toBeDisabled();
  });

  it("calls onOpenChange(false) when Cancel is clicked", async () => {
    const user = userEvent.setup();
    const onOpenChange = vi.fn();
    render(
      <CloneServerDialog
        open
        onOpenChange={onOpenChange}
        sourceName="source"
      />,
      { wrapper: Wrapper },
    );
    const cancelBtn = screen.getByRole("button", { name: "Cancel" });
    await user.click(cancelBtn);
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });

  it("renders input with correct label", () => {
    render(
      <CloneServerDialog
        open
        onOpenChange={() => {}}
        sourceName="test"
      />,
      { wrapper: Wrapper },
    );
    expect(screen.getByText("New name")).toBeInTheDocument();
  });

  it("enables a reviewed destination and sends the displayed source generation", async () => {
    const { Servers } = await import("@/lib/endpoints");
    const target = { name: "source", uid:"source-uid", namespace:"team-a", cluster:"remote" };
    const inspected: string[] = [];
    server.use(http.get("/servers/source/access/clone", ({request}) => {
      const query = new URL(request.url).searchParams;
      expect(query.get("cluster")).toBe("remote");
      expect(query.get("namespace")).toBe("team-a");
      expect(request.headers.get("X-Gameplane-Server-UID")).toBe(target.uid);
      const name = query.get("newName") ?? "";
      inspected.push(name);
      return HttpResponse.json({ permitted: name === "reviewed", sourceGeneration: 8, destinationUid:"backup-uid" });
    }));
    vi.mocked(Servers.clone).mockResolvedValue({metadata:{name:"reviewed",namespace:"team-a",uid:"uid-reviewed"}} as never);
    render(<CloneServerDialog target={target} open sourceName="source" ns="team-a" onOpenChange={() => {}} />, {wrapper:Wrapper});
    const submit = screen.getByRole("button", {name:"Clone server"});
    await waitFor(() => expect(inspected).toContain("source-copy"));
    expect(submit).toBeDisabled();
    fireEvent.change(screen.getByRole("textbox"), {target:{value:"reviewed"}});
    await waitFor(() => expect(submit).toBeEnabled());
    await userEvent.click(submit);
    await waitFor(()=>expect(Servers.clone).toHaveBeenCalledWith("source","reviewed","team-a",8,"backup-uid"));
    await waitFor(() => expect(mockNavigate).toHaveBeenCalledWith({
      to: "/servers/$name", params: { name: "reviewed" }, search: { cluster: "remote", ns: "team-a", uid: "uid-reviewed" },
    }));
  });

  it.each([
    {sourceGeneration:9,destinationUid:"original"},
    {sourceGeneration:8,destinationUid:"replacement"},
    {sourceGeneration:8,destinationUid:undefined},
  ])("requires a new review when the clone inputs change (%j)", async change => {
    const {Servers} = await import("@/lib/endpoints");
    let result:{sourceGeneration:number;destinationUid?:string} = {sourceGeneration:8,destinationUid:"original"};
    server.use(http.get("/servers/source/access/clone",()=>HttpResponse.json({permitted:true,...result})));
    render(<CloneServerDialog target={local} open sourceName="source" onOpenChange={()=>{}}/>,{wrapper:Wrapper});
    await waitFor(()=>expect(submitButton()).toBeEnabled());
    fireEvent.change(screen.getByRole("textbox"),{target:{value:"keep-my-name"}});
    await waitFor(()=>expect(submitButton()).toBeEnabled());
    await act(()=>queryClient.invalidateQueries());
    await waitFor(()=>expect(submitButton()).toBeEnabled());
    expect(screen.getByRole("textbox")).toHaveValue("keep-my-name");
    result = change;
    await act(()=>queryClient.invalidateQueries());
    expect(await screen.findByText(/source or backup destination changed/i)).toBeVisible();
    expect(submitButton()).toBeDisabled();
    expect(Servers.clone).not.toHaveBeenCalled();
  });

  it("rechecks the source when submitting and never clones a replacement", async()=>{
    const {Servers} = await import("@/lib/endpoints");
    let generation=3;
    server.use(http.get("/servers/source/access/clone",()=>HttpResponse.json({permitted:true,sourceGeneration:generation})));
    render(<CloneServerDialog target={local} open sourceName="source" onOpenChange={()=>{}}/>,{wrapper:Wrapper});
    await waitFor(()=>expect(submitButton()).toBeEnabled());
    generation++;
    await userEvent.click(submitButton());
    expect(await screen.findByText(/source or backup destination changed/i)).toBeVisible();
    expect(Servers.clone).not.toHaveBeenCalled();
  });

  it.each([{},{sourceGeneration:0},{sourceGeneration:1,destinationUid:" "}])("denies an incomplete approval %j", async proof=>{
    server.use(http.get("/servers/source/access/clone",()=>HttpResponse.json({permitted:true,...proof})));
    render(<CloneServerDialog target={local} open sourceName="source" onOpenChange={()=>{}}/>,{wrapper:Wrapper});
    expect(await screen.findByText("Your role does not allow cloning servers.")).toBeVisible();
    expect(submitButton()).toBeDisabled();
  });

  it("accepts namespace prop", () => {
    render(
      <CloneServerDialog
        open
        onOpenChange={() => {}}
        sourceName="test"
        ns="custom-namespace"
      />,
      { wrapper: Wrapper },
    );
    expect(screen.getByRole("heading", { name: "Clone server" })).toBeInTheDocument();
  });

  it("navigates to the clone with the source's namespace after a successful clone", async () => {
    const { Servers } = await import("@/lib/endpoints");
    vi.mocked(Servers.clone).mockResolvedValue({
      metadata: { name: "source-copy", namespace: "team-a", uid: "clone-uid" },
      spec: { templateRef: { name: "minecraft-vanilla" } },
      status: {},
    } as never);

    render(
      <CloneServerDialog target={local}
        open
        onOpenChange={() => {}}
        sourceName="source"
        ns="team-a"
      />,
      { wrapper: Wrapper },
    );

    await submitPreview();

    await waitFor(()=>expect(mockNavigate).toHaveBeenCalledWith({
      to: "/servers/$name",
      params: { name: "source-copy" },
      search: { cluster: "local", ns: "team-a", uid: "clone-uid" },
    }));
  });

  it("closes and refreshes inventory once when the committed clone is no longer readable", async () => {
    const { Servers } = await import("@/lib/endpoints");
    vi.mocked(Servers.clone).mockResolvedValue(undefined);
    const close = vi.fn();
    const refresh = vi.fn();
    render(<CloneServerDialog target={local} open sourceName="source" ns="team-a" onOpenChange={close} onCloned={refresh} />, { wrapper: Wrapper });
    await submitPreview();
    await waitFor(() => expect(mockNavigate).toHaveBeenCalledWith({ to: "/servers" }));
    expect(mockNavigate).toHaveBeenCalledTimes(1);
    expect(Servers.clone).toHaveBeenCalledTimes(1);
    expect(close).toHaveBeenCalledWith(false);
    expect(refresh).toHaveBeenCalledTimes(1);
  });

  it("keeps the dialog open and shows the conflict message when the name already exists", async () => {
    const { Servers } = await import("@/lib/endpoints");
    vi.mocked(Servers.clone).mockRejectedValue(new APIError(409, "conflict"));
    const onOpenChange = vi.fn();
    render(
      <CloneServerDialog target={local}
        open
        onOpenChange={onOpenChange}
        sourceName="source"
      />,
      { wrapper: Wrapper },
    );

    await submitPreview();

    expect(await screen.findByText("A server named source-copy already exists.")).toBeInTheDocument();
    expect(onOpenChange).not.toHaveBeenCalled();
    expect(mockNavigate).not.toHaveBeenCalled();
  });

  it.each([
    { status: 409, body: "source changed", message: "The source or backup destination changed. Reopen the dialog to review it." },
    { status: 403, body: "", message: "Your role does not allow cloning servers." },
    { status: 500, body: "", message: "Clone failed (500)." },
    { status: 500, body: "disk full", message: "disk full" },
  ])("shows '$message' when the API answers $status", async ({ status, body, message }) => {
    const { Servers } = await import("@/lib/endpoints");
    vi.mocked(Servers.clone).mockRejectedValue(new APIError(status, body));
    render(
      <CloneServerDialog target={local}
        open
        onOpenChange={() => {}}
        sourceName="source"
      />,
      { wrapper: Wrapper },
    );

    await submitPreview();

    expect(await screen.findByText(message)).toBeInTheDocument();
    expect(mockNavigate).not.toHaveBeenCalled();
  });

  it("shows the error text when the request fails without an API response", async () => {
    const { Servers } = await import("@/lib/endpoints");
    vi.mocked(Servers.clone).mockRejectedValue(new Error("network down"));
    render(
      <CloneServerDialog target={local}
        open
        onOpenChange={() => {}}
        sourceName="source"
      />,
      { wrapper: Wrapper },
    );

    await submitPreview();

    expect(await screen.findByText("network down")).toBeInTheDocument();
    expect(mockNavigate).not.toHaveBeenCalled();
  });

  it("discards an edited name when the dialog is cancelled and reopened", async () => {
    const user = userEvent.setup();
    const { rerender } = render(
      <CloneServerDialog
        open
        onOpenChange={() => {}}
        sourceName="source"
      />,
      { wrapper: Wrapper },
    );
    const input = screen.getByDisplayValue("source-copy") as HTMLInputElement;
    await user.clear(input);
    await user.type(input, "edited-name");
    expect(input.value).toBe("edited-name");

    rerender(
      <CloneServerDialog
        open={false}
        onOpenChange={() => {}}
        sourceName="source"
      />,
    );
    rerender(
      <CloneServerDialog
        open
        onOpenChange={() => {}}
        sourceName="source"
      />,
    );

    expect(await screen.findByDisplayValue("source-copy")).toBeInTheDocument();
    expect(screen.queryByDisplayValue("edited-name")).not.toBeInTheDocument();
  });
});
