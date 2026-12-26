import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { server } from "@/test/server";
import { LogHistory } from "./LogHistory";

beforeEach(() => {
  vi.spyOn(HTMLElement.prototype, "scrollHeight", "get").mockImplementation(function (this: HTMLElement) {
    return (this.textContent?.split("\n").length ?? 0) * 20;
  });
});
afterEach(() => vi.restoreAllMocks());

describe("LogHistory scroll position", () => {
  it("preserves the visible position when older output arrives", async () => {
    let release!: () => void;
    const pending = new Promise<void>((resolve) => { release = resolve; });
    const latest = Array.from({ length: 30 }, (_, index) => `recent ${index}`).join("\n");
    server.use(http.get("/servers/alpha/logs/pod/history", async ({ request }) => {
      const cursor = new URL(request.url).searchParams.get("before");
      if (cursor === "oldest") return HttpResponse.json({ text: "oldest", source: "setup" });
      if (cursor) {
        await pending;
        return HttpResponse.json({ text: "older one\nolder two\n", before: "oldest", source: "setup" });
      }
      return HttpResponse.json({ text: latest, before: "older", source: "game", limited: true });
    }));
    const { container } = render(<LogHistory name="alpha" source="pod" />);
    await userEvent.click(screen.getByRole("button", { name: "Earlier output" }));
    await screen.findByText(/recent 29/);
    const output = container.querySelector("pre")!;
    expect(output.scrollTop).toBe(0);
    expect(screen.getByText("game")).toBeInTheDocument();
    expect(screen.getByRole("status")).toHaveTextContent("Some output exceeds the history window.");
    output.scrollTop = 100;
    await userEvent.click(screen.getByRole("button", { name: "Load older" }));
    // Scrolling during the request is preserved too, not just the click position.
    output.scrollTop = 60;
    release();
    await screen.findByText(/older one/);
    expect(output.textContent).toBe(`older one\nolder two\n${latest}`);
    expect(output.scrollTop).toBe(100);
    expect(screen.getByText("setup, game")).toBeInTheDocument();
    expect(screen.getByRole("status")).toHaveTextContent("Some output exceeds the history window.");
    output.scrollTop = 25;
    await userEvent.click(screen.getByRole("button", { name: "Load older" }));
    await screen.findByText(/oldest/);
    expect(output.textContent).toBe(`oldest\nolder one\nolder two\n${latest}`);
    expect(output.scrollTop).toBe(45);
    expect(screen.getByText("setup, game")).toBeInTheDocument();
    expect(screen.getByRole("status")).toHaveTextContent("Some output exceeds the history window.");
    expect(screen.queryByRole("button", { name: "Load older" })).not.toBeInTheDocument();
  });

  it.each([401, 403, 404, 409])("clears text and sources when the next history read returns %i", async (status) => {
    server.use(http.get("/servers/alpha/logs/pod/history", ({request}) =>
      new URL(request.url).searchParams.get("before") ? new HttpResponse(null, {status})
        : HttpResponse.json({ text:"protected output", source:"sensitive source", before:"next" })));
    render(<LogHistory name="alpha" source="pod" />);
    await userEvent.click(screen.getByRole("button", {name:"Earlier output"}));
    await screen.findByText("protected output");
    await userEvent.click(screen.getByRole("button", {name:"Load older"}));
    await screen.findByText(status === 409 ? /earlier output expired/ : /Could not load log history/);
    expect(screen.queryByText("protected output")).toBeNull();
    expect(screen.queryByText("sensitive source")).toBeNull();
    expect(screen.queryByRole("button", {name:"Load older"})).toBeNull();
  });

  it("resets the log scroll position after closing and reopening history", async () => {
    server.use(http.get("/servers/alpha/logs/pod/history", () => HttpResponse.json({ text: "first\nlatest" })));
    const { container } = render(<LogHistory name="alpha" source="pod" />);
    await userEvent.click(screen.getByRole("button", { name: "Earlier output" }));
    await screen.findByText(/latest/);
    container.querySelector("pre")!.scrollTop = 20;
    await userEvent.click(screen.getByRole("button", { name: "Hide history" }));
    await userEvent.click(screen.getByRole("button", { name: "Earlier output" }));
    await waitFor(() => expect(container.querySelector("pre")?.scrollTop).toBe(0));
  });

  it("keeps non-console history at the start of its first page", async () => {
    server.use(http.get("/servers/alpha/logs/pod/history", () => HttpResponse.json({ text: "first\nlatest" })));
    const { container } = render(<LogHistory name="alpha" source="pod" />);
    await userEvent.click(screen.getByRole("button", { name: "Earlier output" }));
    await screen.findByText(/latest/);
    expect(container.querySelector("pre")?.scrollTop).toBe(0);
  });
});
