import { describe, it, expect, vi } from "vitest";
import type { ReactNode } from "react";
import { http, HttpResponse } from "msw";
import { render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { server } from "@/test/server";
import { renderWithQuery as renderQuery } from "@/test/render";
import { ResourceTargetProvider } from "@/lib/resourceTarget";

const navigate = vi.fn();
vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => navigate,
}));

import { DangerSection } from "./Danger";

function renderWithQuery(children: ReactNode, owner = true) {
  return renderQuery(<ResourceTargetProvider target={{ cluster: "remote", namespace: "gameplane-games", name: "alpha", uid:"verified" }} access={{ canWrite: false, canControl: owner, canConsole: owner, canDelete: owner, isOwner: owner, isCollaborator: false, permissions: [] }}>{children}</ResourceTargetProvider>);
}

describe("DangerSection", () => {
  it("keeps all destructive controls disabled without owner/admin access", () => {
    renderWithQuery(<DangerSection name="alpha" />, false);
    for (const label of ["Delete", "Wipe world…", "Transfer…"]) expect(screen.getByRole("button", { name: label })).toBeDisabled();
  });
  it("renders the three rows", () => {
    renderWithQuery(<DangerSection name="alpha" />);
    expect(screen.getByText("Wipe world data")).toBeInTheDocument();
    expect(screen.getByText("Transfer ownership")).toBeInTheDocument();
    expect(screen.getByText("After transfer, your other permissions determine your access.")).toBeVisible();
    expect(screen.getByText("Delete server")).toBeInTheDocument();
  });

  it("Delete button opens the confirm dialog", async () => {
    renderWithQuery(<DangerSection name="alpha" />);
    await userEvent.click(screen.getByRole("button", { name: "Delete" }));
    expect(await screen.findByText(/Delete alpha\?/)).toBeInTheDocument();
  });

  it.each(["uid","owner"])("abandons an open deletion confirmation after a %s change",async reason=>{
    const danger=(uid:string,canDelete:boolean)=><ResourceTargetProvider target={{cluster:"remote",namespace:"gameplane-games",name:"alpha",uid}} access={{
      canDelete,canControl:false,canConsole:false,canWrite:false,isOwner:canDelete,isCollaborator:false,
    }}><DangerSection name="alpha"/></ResourceTargetProvider>;
    const client=new QueryClient();
    const {rerender}=render(danger("original",true),{wrapper:({children})=>
      <QueryClientProvider client={client}>{children}</QueryClientProvider>});
    await userEvent.click(screen.getByRole("button",{name:"Delete"}));
    await userEvent.type(await screen.findByRole("textbox"),"alpha");
    rerender(reason==="uid"?danger("replacement",true):danger("original",false));
    await waitFor(()=>expect(screen.queryByRole("textbox")).toBeNull());
    rerender(danger("original",true));
    expect(screen.queryByRole("textbox")).toBeNull();
  });

  it("happy-path delete navigates back to /servers", async () => {
    server.use(
      http.delete("/servers/alpha", () => HttpResponse.json({})),
    );
    navigate.mockClear();
    renderWithQuery(<DangerSection name="alpha" />);
    await userEvent.click(screen.getByRole("button", { name: "Delete" }));
    // Need to type the confirm phrase first.
    const inp = await screen.findByRole("textbox");
    await userEvent.type(inp, "alpha");
    await userEvent.click(await screen.findByRole("button", { name: /Confirm|Delete/i }));
    await waitFor(() => expect(navigate).toHaveBeenCalledWith({ to: "/servers" }));
  });

  it("Wipe button confirms and posts the wipe request", async () => {
    let body: unknown;
    server.use(
      http.post("/servers/alpha:wipe-data", async ({ request }) => {
        body = await request.json();
        return new HttpResponse(null, { status: 202 });
      }),
    );
    renderWithQuery(<DangerSection name="alpha" />);
    await userEvent.click(screen.getByRole("button", { name: /Wipe world…/i }));
    expect(await screen.findByText(/This permanently deletes the world data for/i)).toBeInTheDocument();
    expect(screen.getByText("alpha", { selector: "span" })).toBeInTheDocument();
    const checkbox = await screen.findByRole("checkbox", { name: /I understand/i });
    await userEvent.click(checkbox);
    await userEvent.click(await screen.findByRole("button", { name: /^Wipe world$/i }));
    await waitFor(() => expect(body).toEqual({ confirm: "alpha" }));
  });

  it("Transfer dialog shows the owner and posts the chosen user", async () => {
    let body: unknown;
    server.use(
      http.get("/servers/alpha", () =>
        HttpResponse.json({
          metadata: { name: "alpha", uid:"verified", namespace:"gameplane-games", annotations: { "gameplane.local/owner": "root" } },
          spec: { templateRef: { name: "mc" } },
        }),
      ),
      http.get("/users/me",()=>HttpResponse.json({id:77,permissions:{"*":["users:read"]}})),
      http.get("/servers/alpha/access/transfer-options", ({request}) => {
        expect(request.headers.get("X-Gameplane-Server-UID")).toBe("verified");
        expect(new URL(request.url).searchParams.get("cluster")).toBe("remote");
        return HttpResponse.json([{id:2, username:"bob"}]);
      }),
      http.post("/servers/alpha:transfer", async ({ request }) => {
        expect(request.headers.get("X-Gameplane-Server-UID")).toBe("verified");
        expect(new URL(request.url).searchParams.get("cluster")).toBe("remote");
        body = await request.json();
        return new HttpResponse(null, { status: 204 });
      }),
    );
    renderWithQuery(<DangerSection name="alpha" />);
    await userEvent.click(screen.getByRole("button", { name: /Transfer…/i }));
    expect(await screen.findByText(/Current owner: root/i)).toBeInTheDocument();
    await userEvent.click(await screen.findByRole("button", { name: /Select a user/i }));
    const bobOption = await screen.findByRole("option", { name: /bob/i });
    await userEvent.click(bobOption);
    expect(screen.getByText("Transfer this server to bob (#2)?")).toBeVisible();
    await userEvent.click(screen.getByRole("button", { name: /^Transfer$/i }));
    await waitFor(() => expect(body).toEqual({ userId: 2 }));
  });

  // F-137: onDeleted's navigate() call returned its promise unhandled from
  // the onPress-style callback prop; a rejecting navigate used to produce
  // an "Uncaught (in promise)" instead of being silently absorbed like any
  // other post-mutation navigation in this file.
  it("does not throw when navigate rejects after a successful delete", async () => {
    navigate.mockRejectedValueOnce(new Error("navigation aborted"));
    server.use(
      http.delete("/servers/alpha", () => HttpResponse.json({})),
    );
    renderWithQuery(<DangerSection name="alpha" />);
    await userEvent.click(screen.getByRole("button", { name: "Delete" }));
    const inp = await screen.findByRole("textbox");
    await userEvent.type(inp, "alpha");
    await userEvent.click(await screen.findByRole("button", { name: /Confirm|Delete/i }));
    await waitFor(() => expect(navigate).toHaveBeenCalledWith({ to: "/servers" }));
  });

  it("delete failure surfaces the error", async () => {
    server.use(
      http.delete("/servers/alpha", () =>
        HttpResponse.text("nope", { status: 500 }),
      ),
    );
    renderWithQuery(<DangerSection name="alpha" />);
    await userEvent.click(screen.getByRole("button", { name: "Delete" }));
    const inp = await screen.findByRole("textbox");
    await userEvent.type(inp, "alpha");
    await userEvent.click(await screen.findByRole("button", { name: /Confirm|Delete/i }));
    await waitFor(() => expect(screen.getByText(/nope/)).toBeInTheDocument());
  });
});
