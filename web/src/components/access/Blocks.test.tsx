import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { expect, it, vi } from "vitest";
import { renderWithQuery } from "@/test/render";
import { server } from "@/test/server";
import { Blocks } from "./Blocks";

const scope = { cluster: "west", namespace: "games", name: "survival" };
const rule = { id: "no-stop", cluster: "west", namespace: "games", namespaceUid: "ns-west",
  server: "survival", serverUid: "survival-old", subjectUser: 39, action: "power.stop" };
const actions = [{ id: "power.stop" }, { id: "files.read", selectorKind: "path", required: ["server.view", "files.list"] }];

it("creates an account Block for the exact path and target the administrator reviewed", async () => {
  const user = userEvent.setup();
  const saved = vi.fn();
  let rows: unknown[] = [];
  server.use(
    http.get("/access/blocks", () => HttpResponse.json(rows)),
    http.get("/access/roles", () => HttpResponse.json({ actions, roles: [{id: "viewer", name: "Viewer"}] })),
    http.post("/access/blocks/:id/preview", async ({ request }) => {
      const { rule: draft } = await request.json() as { rule: typeof rule };
      return HttpResponse.json({ preview: "reviewed-path", impact: { after: { ...draft, serverUid: "uid-reviewed" },
        partial: true, future: false, targets: [{uid: "uid-reviewed", userId: 39, decisions: []}] } });
    }),
    http.put("/access/blocks/:id", async ({ request }) => {
      const body = await request.json() as { rule: typeof rule };
      saved(body);
      rows = [body.rule];
      return new HttpResponse(null, {status: 204});
    }),
  );
  renderWithQuery(<Blocks />);
  await user.click(await screen.findByRole("button", {name: "Create Block"}));
  expect(screen.getByRole("button", {name: "Preview impact"})).toBeDisabled();
  await user.type(screen.getByLabelText("Cluster"), scope.cluster);
  await user.type(screen.getByLabelText("Namespace"), scope.namespace);
  await user.type(screen.getByLabelText(/Server \(leave blank/), scope.name);
  await user.selectOptions(await screen.findByLabelText("Role name"), "viewer");
  await user.type(screen.getByLabelText("Account ID"), "39");
  expect(screen.getByLabelText("Role name")).toHaveValue("");
  await user.type(screen.getByLabelText("Find an action"), "files");
  await user.click(screen.getByLabelText("files.read"));
  expect(screen.getByText(/server.view, files.list/)).toBeInTheDocument();
  await user.click(screen.getByRole("button", {name: "Add selector"}));
  await user.type(screen.getByLabelText("Path", {exact: true}), "private");
  await user.selectOptions(screen.getByLabelText("Path scope"), "subtree");
  await user.type(screen.getByLabelText("Template identity"), "trusted");
  await user.type(screen.getByLabelText("Definition"), "v3");
  await user.click(screen.getByRole("button", {name: "Add selector"}));
  await user.click(screen.getAllByRole("button", {name: "Remove"})[1]);
  await user.click(screen.getByRole("button", {name: "Preview impact"}));
  expect(await screen.findByText(/Inventory unavailable/)).toBeInTheDocument();
  expect(screen.getByText(/#39.*uid-reviewed/)).toBeInTheDocument();
  expect(saved).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button", {name: "Confirm change"}));
  await waitFor(() => expect(saved).toHaveBeenCalledWith({
    operation: "create", preview: "reviewed-path", rule: { id: expect.any(String), cluster: "west", namespace: "games", server: "survival",
      subjectUser: 39, action: "files.read", selectors: [{ path: "private", mode: "subtree", template: "trusted", definition: "v3" }] },
  }));
  expect(await screen.findByRole("heading", {name: "Blocks"})).toBeInTheDocument();
});

it.each(["Rebind", "Remove", "Edit"] as const)("requires a fresh preview to %s a Block and hides siblings", async (label) => {
  const user = userEvent.setup();
  const saved = vi.fn();
  let revision = 0;
  server.use(
    http.get("/access/blocks", () => HttpResponse.json([rule, {...rule, id: "other", server: "production"}])),
    http.get("/access/roles", () => HttpResponse.json({actions, roles: []})),
    http.post("/access/blocks/no-stop/preview", () => HttpResponse.json({preview: String(++revision),
      impact: {before: rule, after: label === "Remove" ? undefined : {...rule, serverUid: "replacement"}, future: true, targets: []}})),
    http.put("/access/blocks/no-stop", async ({request}) => {
      const body = await request.json() as {preview: string};
      saved(body);
      return body.preview === "1" ? new HttpResponse("Review changed", {status: 409}) : new HttpResponse(null, {status: 204});
    }),
  );
  renderWithQuery(<Blocks target={scope} />);
  const firstRow = (await screen.findByText(/survival-old/)).closest("article")!;
  expect(screen.queryByText(/production/)).toBeNull();
  await user.click(within(firstRow).getByRole("button", {name: label}));
  await user.click(screen.getByRole("button", {name: "Cancel"}));
  await user.click(await screen.findByRole("button", {name: label}));
  await user.click(screen.getByRole("button", {name: "Preview impact"}));
  await user.click(await screen.findByRole("button", {name: "Confirm change"}));
  expect(await screen.findByRole("alert")).toBeInTheDocument();
  expect(screen.queryByRole("button", {name: "Confirm change"})).toBeNull();
  await user.click(screen.getByRole("button", {name: "Preview impact"}));
  await user.click(await screen.findByRole("button", {name: "Confirm change"}));
  await waitFor(() => expect(saved).toHaveBeenLastCalledWith(expect.objectContaining({ operation: label.toLowerCase(), preview: "2" })));
});
