import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { renderWithQuery as baseRenderWithQuery } from "@/test/render";
import type { ReactElement } from "react";
import { ResourceTargetProvider } from "@/lib/resourceTarget";
import { ServerEvents } from "./Events";

function renderWithQuery(ui: ReactElement, availableActions: string[] = ["events.view"]) {
  return baseRenderWithQuery(<ResourceTargetProvider target={{name:"s1",cluster:"local",uid:"uid-1"}}
    access={{availableActions,canWrite:false,canControl:false,canConsole:false,canDelete:false,isOwner:false,isCollaborator:false}}>
    {ui}
  </ResourceTargetProvider>);
}

const fetchMock = vi.fn();

beforeEach(() => {
  vi.stubGlobal("fetch", fetchMock);
});

afterEach(() => {
  fetchMock.mockReset();
  vi.unstubAllGlobals();
});

function jsonRes(body: unknown): Response {
  return new Response(JSON.stringify(body), {
    status: 200,
    headers: { "Content-Type": "application/json" },
  });
}

describe("ServerEvents", () => {
  it("removes cached event messages on a failed refresh and requires a positive read",async()=>{
    let denied=false;
    fetchMock.mockImplementation(async()=> denied?new Response(null,{status:403}):jsonRes([
      {id:"e1",time:"2026-01-01T00:00:00Z",type:"Normal",reason:"Created",message:"private event"},
    ]));
    const {client,unmount}=renderWithQuery(<ServerEvents name="s1"/>);
    await screen.findByText("Created: private event");
    denied=true;
    await act(async()=>{await client.refetchQueries();});
    await waitFor(()=>expect(screen.queryByText("Created: private event")).toBeNull());
    unmount();
    fetchMock.mockClear();
    renderWithQuery(<ServerEvents name="s1"/>,[]);
    expect(screen.queryByText("Recent events")).toBeNull();
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("renders all events by default", async () => {
    fetchMock.mockImplementation((path: string) => {
      if (String(path).includes("/events")) {
        return Promise.resolve(
          jsonRes([
            {
              id: "e1",
              time: "2026-01-01T00:00:00Z",
              type: "Normal",
              reason: "Created",
              message: "created pod",
              source: "kubelet",
              object: "Pod/s1-0",
              count: 1,
            },
            {
              id: "e2",
              time: "2026-01-01T00:00:01Z",
              type: "Warning",
              reason: "Failed",
              message: "Back-off pulling image",
              source: "kubelet",
              object: "Pod/s1-0",
              count: 3,
            },
          ])
        );
      }
      return Promise.reject(new Error("unexpected fetch"));
    });

    renderWithQuery(<ServerEvents name="s1" />);
    expect(await screen.findByText("Created: created pod")).toBeInTheDocument();
    expect(await screen.findByText("Failed: Back-off pulling image")).toBeInTheDocument();
  });

  it("filters to only info events when Info button is clicked", async () => {
    fetchMock.mockImplementation((path: string) => {
      if (String(path).includes("/events")) {
        return Promise.resolve(
          jsonRes([
            {
              id: "e1",
              time: "2026-01-01T00:00:00Z",
              type: "Normal",
              reason: "Created",
              message: "created pod",
              source: "kubelet",
              object: "Pod/s1-0",
              count: 1,
            },
            {
              id: "e2",
              time: "2026-01-01T00:00:01Z",
              type: "Warning",
              reason: "Failed",
              message: "Back-off pulling image",
              source: "kubelet",
              object: "Pod/s1-0",
              count: 3,
            },
          ])
        );
      }
      return Promise.reject(new Error("unexpected fetch"));
    });

    const user = userEvent.setup();
    renderWithQuery(<ServerEvents name="s1" />);
    expect(await screen.findByText("Created: created pod")).toBeInTheDocument();

    const infoButton = screen.getByRole("button", { name: "Info" });
    await user.click(infoButton);

    // Info event should still be visible
    expect(screen.getByText("Created: created pod")).toBeInTheDocument();
    // Warning event should be hidden
    expect(screen.queryByText("Failed: Back-off pulling image")).not.toBeInTheDocument();
  });

  it("filters to only warnings when Warnings button is clicked", async () => {
    fetchMock.mockImplementation((path: string) => {
      if (String(path).includes("/events")) {
        return Promise.resolve(
          jsonRes([
            {
              id: "e1",
              time: "2026-01-01T00:00:00Z",
              type: "Normal",
              reason: "Created",
              message: "created pod",
              source: "kubelet",
              object: "Pod/s1-0",
              count: 1,
            },
            {
              id: "e2",
              time: "2026-01-01T00:00:01Z",
              type: "Warning",
              reason: "Failed",
              message: "Back-off pulling image",
              source: "kubelet",
              object: "Pod/s1-0",
              count: 3,
            },
          ])
        );
      }
      return Promise.reject(new Error("unexpected fetch"));
    });

    const user = userEvent.setup();
    renderWithQuery(<ServerEvents name="s1" />);
    expect(await screen.findByText("Created: created pod")).toBeInTheDocument();

    const warningsButton = screen.getByRole("button", { name: "Warnings" });
    await user.click(warningsButton);

    // Warning event should be visible
    expect(screen.getByText("Failed: Back-off pulling image")).toBeInTheDocument();
    // Info event should be hidden
    expect(screen.queryByText("Created: created pod")).not.toBeInTheDocument();
  });

  it("shows empty message when no events match the filter", async () => {
    fetchMock.mockImplementation((path: string) => {
      if (String(path).includes("/events")) {
        return Promise.resolve(
          jsonRes([
            {
              id: "e1",
              time: "2026-01-01T00:00:00Z",
              type: "Normal",
              reason: "Created",
              message: "created pod",
              source: "kubelet",
              object: "Pod/s1-0",
              count: 1,
            },
          ])
        );
      }
      return Promise.reject(new Error("unexpected fetch"));
    });

    const user = userEvent.setup();
    renderWithQuery(<ServerEvents name="s1" />);
    expect(await screen.findByText("Created: created pod")).toBeInTheDocument();

    const warningsButton = screen.getByRole("button", { name: "Warnings" });
    await user.click(warningsButton);

    expect(screen.getByText("No warnings or errors.")).toBeInTheDocument();
  });

  it("shows empty state when no events are returned", async () => {
    fetchMock.mockImplementation((path: string) => {
      if (String(path).includes("/events")) {
        return Promise.resolve(jsonRes([]));
      }
      return Promise.reject(new Error("unexpected fetch"));
    });

    renderWithQuery(<ServerEvents name="s1" />);
    expect(await screen.findByText(/No events yet/i)).toBeInTheDocument();
  });
});
