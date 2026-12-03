import type { ReactNode } from "react";
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { expect, it, vi } from "vitest";
import { renderWithQuery } from "@/test/render";
import { server } from "@/test/server";
import { PersonAccess } from "./PersonAccess";

it("keeps an unchanged person review, discards a replaced binding and hides cached details after access is revoked", async () => {
  const scope = {
    cluster: "west",
    namespace: "games",
    registrationUid: "registration",
    namespaceUid: "original",
  };
  let denied = false,
    namespaceUid = scope.namespaceUid;
  server.use(
    http.get("/access/people/39", () =>
      denied
        ? new HttpResponse(null, { status: 403 })
        : HttpResponse.json({
            primary: { role: "viewer", source: "manual" },
            bindings: [{ ...scope, namespaceUid, kind: "workload", roleName: "match-lead" }],
            memberships: [],
          }),
    ),
    http.post("/users/39/bindings/preview", () =>
      HttpResponse.json({
        scope: { ...scope, namespaceUid },
        preview: "reviewed",
        remove: { name: "match-lead", permissions: [], serverRoles: [] },
        targets: [],
      }),
    ),
  );
  const { client } = renderWithQuery(<PersonAccess id={39} name="Alex" onClose={() => {}} />);
  const refresh = async () => {
    await act(async () => {
      await client.invalidateQueries({ queryKey: ["access", "people", 39] });
    });
  };
  const user = userEvent.setup();
  async function open() {
    await user.click(await screen.findByRole("button", { name: "Remove" }));
    await user.click(screen.getByRole("button", { name: "Preview impact" }));
    expect(await screen.findByRole("button", { name: "Confirm change" })).toBeEnabled();
  }
  await open();
  await refresh();
  expect(screen.getByRole("button", { name: "Confirm change" })).toBeEnabled();
  namespaceUid = "replacement";
  await refresh();
  expect(await screen.findByText(/registration.*replacement/)).toBeVisible();
  expect(screen.queryByRole("button", { name: "Confirm change" })).toBeNull();
  await open();
  denied = true;
  await refresh();
  expect(await screen.findByRole("alert")).toBeVisible();
  expect(screen.queryByRole("button", { name: "Confirm change" })).toBeNull();
  expect(screen.queryByRole("group", { name: "match-lead" })).toBeNull();
});

vi.mock("@tanstack/react-router", async (original) => ({
  ...(await original<typeof import("@tanstack/react-router")>()),
  Link: ({ children, search }: { children: ReactNode; search: Record<string, string> }) => (
    <a href={"?" + new URLSearchParams(search)}>{children}</a>
  ),
}));

it("removes a workload assignment from the person view while preserving panel and direct access", async () => {
  const user = userEvent.setup();
  const close = vi.fn();
  const scope = {cluster: "west", namespace: "games", registrationUid: "reg-1", namespaceUid: "ns-2"};
  const binding = {...scope, kind: "workload", roleName: "match-lead"};
  const direct = {...scope, server: "survival", serverUid: "uid-3",
    assignment: {roleIds: ["operator"], grants: [{action: "files.read", selectors: [{path: "logs", mode: "subtree"}]}]}};
  let removed = false;
  server.use(
    http.get("/access/people/39", () => HttpResponse.json({primary: {role: "viewer", source: "sso"},
      bindings: removed ? [] : [binding], memberships: [direct]})),
    http.post("/users/39/bindings/preview", async ({request}) => {
      expect(await request.json()).toEqual({cluster: "west", namespace: "games", roleName: "match-lead", kind: "workload", operation: "revoke"});
      return HttpResponse.json({scope, preview: "remove-exact", remove: {name: "match-lead", permissions: ["audit:scopedRead"], serverRoles: []},
        targets: [], future: true, partial: false});
    }),
    http.delete("/users/39/bindings/match-lead/games", ({request}) => {
      const parameters = new URL(request.url).searchParams;
      expect([...parameters.entries()].sort()).toEqual([["cluster", "west"], ["kind", "workload"], ["preview", "remove-exact"]]);
      removed = true;
      return new HttpResponse(null, {status: 204});
    }),
  );
  renderWithQuery(<PersonAccess id={39} name="Alex" onClose={close} />);
  expect(await screen.findByRole("heading", {name: "Panel access"})).toBeInTheDocument();
  expect(screen.getByText(/viewer.*sso/)).toBeInTheDocument();
  expect(screen.getByRole("heading", {name: "Cluster / namespace access"})).toBeInTheDocument();
  expect(screen.getByRole("heading", {name: "Server access"})).toBeInTheDocument();
  const directLink = () => screen.getByRole("link", {name: /west.*games.*survival/});
  expect(directLink()).toHaveAttribute("href", expect.stringContaining("uid=uid-3"));
  const remove = () => within(screen.getByRole("group", {name: "match-lead"})).getByRole("button", {name: "Remove"});
  await user.click(remove());
  await user.click(screen.getByRole("button", {name: "Cancel"}));
  await user.click(remove());
  await user.click(screen.getByRole("button", {name: "Preview impact"}));
  expect(await screen.findByText(/reg-1.*ns-2/)).toBeInTheDocument();
  expect(removed).toBe(false);
  await user.click(screen.getByRole("button", {name: "Confirm change"}));
  await waitFor(() => expect(screen.getByRole("heading", {name: "Server access"})).toBeInTheDocument());
  expect(screen.queryByRole("group", {name: "match-lead"})).toBeNull();
  expect(directLink()).toBeInTheDocument();
  expect(screen.getByText(/files.read.*logs.*subtree/)).toBeInTheDocument();
  await user.click(screen.getByRole("button", {name: "Back to users"}));
  expect(close).toHaveBeenCalledOnce();
});
