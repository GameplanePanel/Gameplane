import { expect, it } from "vitest";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { createDashboardQueryClient } from "@/lib/queryClient";
import { makeAudit, makeUser } from "@/test/factories";
import { renderWithQuery } from "@/test/render";
import { server } from "@/test/server";
import { AuditLogRoute } from "./ScopedAudit";

const duty = ["audit:scope:read"];
const auditor = makeUser({ role: "reviewer", permissionsByCluster: {
  east: { staging: duty, production: ["servers:inventory"] }, west: { staging: duty },
} });

function event(id: number, subject: string, operation = "power.restart", status = 200) {
  return { id, subject, operation, method: "POST", status, ts: "2026-05-03T14:00:00Z" };
}

function openAudit(user = auditor) {
  const panel: string[] = [];
  server.use(
    http.get("/users/me", () => HttpResponse.json(user)),
    http.get("/admin/audit*", ({ request }) => {
      const path = new URL(request.url).pathname;
      panel.push(path);
      if (path === "/admin/audit/verify") return HttpResponse.json({ok: true, checked: 1});
      return HttpResponse.json([makeAudit({ actor: "panel-only" })]);
    }),
  );
  const { client } = renderWithQuery(<AuditLogRoute />, { client: createDashboardQueryClient() });
  return { client, panel };
}

async function choose(name: string) {
  const user = userEvent.setup();
  await user.click(screen.getByRole("button", { name: /Audit scope/ }));
  expect(screen.queryByRole("option", {name: /production/i})).toBeNull();
  await user.click(await screen.findByRole("option", {name}));
}

it("pages the redacted projection and discards the cursor between same-named namespaces", async () => {
  const reads: string[][] = [];
  server.use(http.get("/scope-audit", ({ request }) => {
    const params = new URL(request.url).searchParams;
    reads.push(["cluster", "namespace", "limit", "before"].map(k => params.get(k) ?? ""));
    if (params.get("cluster") === "west") return HttpResponse.json({
      total: 1, items: [event(2, "match-crew", "scopeRoles:edit", 403)],
    });
    if (params.has("before")) return HttpResponse.json({ total: 51, items: [event(1, "boundary-event")] });
    return HttpResponse.json({ total: 51, items: Array.from({length: 51}, (_, i) =>
      event(51-i, i === 50 ? "boundary-event" : "server-" + (51-i))) });
  }));
  const { panel } = openAudit();
  expect(await screen.findByText("server-51")).toBeVisible();
  expect(screen.getByText("51 events in this scope")).toBeVisible();
  expect(screen.getAllByRole("listitem")).toHaveLength(50);
  expect(screen.queryByText("boundary-event")).toBeNull();
  expect(screen.getByRole("button", {name:"Newer"})).toBeDisabled();
  fireEvent.click(screen.getByRole("button", {name:"Older"}));
  expect(await screen.findByText("boundary-event")).toBeVisible();
  expect(screen.queryByText("server-51")).toBeNull();
  expect(screen.getByRole("button", {name:"Older"})).toBeDisabled();
  fireEvent.click(screen.getByRole("button", {name:"Newer"}));
  await screen.findByText("server-51");
  fireEvent.click(screen.getByRole("button", {name:"Older"}));
  await screen.findByText("boundary-event");
  await choose("west / staging");
  expect(await screen.findByText("match-crew")).toBeVisible();
  expect(screen.getByText("Edit a scoped role")).toBeVisible();
  expect(screen.getByText("scopeRoles:edit")).toBeVisible();
  expect(screen.getByText("Denied · 403")).toBeVisible();
  expect(screen.getByText("1 event in this scope")).toBeVisible();
  expect(screen.queryByText("boundary-event")).toBeNull();
  expect(screen.queryByText("Export CSV")).toBeNull();
  expect(screen.queryByText("Re-check")).toBeNull();
  expect(screen.queryByText("Actor")).toBeNull();
  const start = ["east", "staging", "51", ""];
  const older = ["east", "staging", "51", "2"];
  expect(reads).toEqual([start, older, start, older, ["west", "staging", "51", ""]]);
  expect(panel).toEqual([]);
});

it("withdraws events and totals on the first denial without falling back to another scope", async () => {
  let reads = 0;
  server.use(http.get("/scope-audit", () => ++reads === 1
    ? HttpResponse.json({total: 1, items: [event(17, "private-name")]})
    : new HttpResponse(null, {status: 403})));
  const {panel} = openAudit();
  await screen.findByText("private-name");
  fireEvent.click(screen.getByRole("button", {name:"Refresh"}));
  expect(await screen.findByText(/Audit events are unavailable/)).toBeVisible();
  expect(screen.queryByText("private-name")).toBeNull();
  expect(screen.queryByText(/event in this scope/)).toBeNull();
  expect(screen.queryByRole("button", {name:"Older"})).toBeNull();
  expect(reads).toBe(2);
  expect(panel).toEqual([]);
});

it("cancels a removed scope and requires a new choice before reading the remaining registration", async () => {
  const clusters: string[] = [];
  let cancelled = false;
  server.use(http.get("/scope-audit", async ({request}) => {
    const cluster = new URL(request.url).searchParams.get("cluster") ?? "";
    clusters.push(cluster);
    if (cluster === "east") {
      await new Promise<void>(resolve => {
        request.signal.addEventListener("abort", () => { cancelled = true; resolve(); }, {once: true});
      });
      return HttpResponse.json({total: 1, items: [event(20, "late-event")]});
    }
    return HttpResponse.json({total: 0, items: []});
  }));
  const {client, panel} = openAudit();
  await waitFor(() => expect(clusters).toEqual(["east"]));
  act(() => { client.setQueryData(["me"], {...auditor, permissionsByCluster: {west: {staging: duty}}}); });
  await screen.findByText(/Audit events are unavailable/);
  await waitFor(() => expect(cancelled).toBe(true));
  expect(clusters).toEqual(["east"]);
  await choose("west / staging");
  expect(await screen.findByText("No audit events yet.")).toBeVisible();
  expect(screen.queryByText("late-event")).toBeNull();
  expect(clusters).toEqual(["east", "west"]);
  expect(panel).toEqual([]);
});

it("keeps panel export and chain verification separate from whole-cluster review", async () => {
  const reads: string[] = [];
  server.use(http.get("/scope-audit", ({request}) => {
    const params = new URL(request.url).searchParams;
    reads.push(params.get("cluster") + "/" + params.get("namespace"));
    return HttpResponse.json({total:1, items:[event(1, "limited", "extension.future")]});
  }));
  const {panel} = openAudit(makeUser({role: "both", permissionsByCluster: {
    local: {"*": ["audit:read"]}, west: {"*": duty},
  }}));
  await screen.findByText("panel-only");
  expect(screen.getByText("Export CSV")).toBeVisible();
  expect(reads).toEqual([]);
  await choose("west / Whole cluster");
  await screen.findByText("limited");
  expect(screen.getByText("extension.future")).toBeVisible();
  expect(screen.queryByText("Export CSV")).toBeNull();
  expect(screen.queryByText("panel-only")).toBeNull();
  expect(screen.queryByText("Re-check")).toBeNull();
  expect(reads).toEqual(["west/*"]);
  expect(panel.sort()).toEqual(["/admin/audit", "/admin/audit/verify"]);
  await choose("Entire panel");
  expect(await screen.findByText("panel-only")).toBeVisible();
  expect(screen.queryByText("limited")).toBeNull();
});

it("pairs each localized outcome with its original HTTP status", async () => {
  const items = [204, 403, 409, 503].map(status => event(status, "match", "power.restart", status));
  server.use(http.get("/scope-audit", () => HttpResponse.json({ total: items.length, items })));
  openAudit();
  expect(await screen.findByText("Allowed · 204")).toBeVisible();
  expect(screen.getByText("Denied · 403")).toBeVisible();
  expect(screen.getByText("Failed · 409")).toBeVisible();
  expect(screen.getByText("Error · 503")).toBeVisible();
});
