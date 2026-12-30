import { expect, it } from "vitest";
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { ServerRoleLibrary } from "./ServerRoleLibrary";

const viewer = { id: "viewer", name: "Watcher", grants: [{ action: "power.restart" }], retired: false, revision: 3 };
const custom = { id: "crew", name: "Crew", grants: [{ action: "server.view" }], retired: false, revision: 1 };
const shipped = { id: "viewer", name: "Viewer", grants: [{ action: "server.view" }, { action: "events.view" }] };
const library = {
  roles: [viewer, custom], defaultRoles: [shipped],
  actions: [{ id: "server.view" }, { id: "events.view" }, { id: "power.restart" }],
};

async function edit(name: string) {
  const user = userEvent.setup();
  renderWithQuery(<ServerRoleLibrary />);
  const heading = await screen.findByRole("heading", { name });
  await user.click(within(heading.closest("article")!).getByRole("button", { name: "Edit" }));
  return user;
}

it("previews the shipped name and grants of a permanent role", async () => {
  let proposed: unknown;
  server.use(
    http.get("/access/roles", () => HttpResponse.json(library)),
    http.post("/access/roles/viewer/preview", async ({ request }) => {
      proposed = await request.json();
      return HttpResponse.json({ preview: "reviewed", impact: {
        before: viewer, after: { ...viewer, ...shipped, revision: 4 }, references: [], targets: [],
      } });
    }),
  );
  const user = await edit("Watcher");
  await user.click(screen.getByRole("button", { name: "Reset to default" }));
  expect(screen.getByLabelText("Role name")).toHaveValue("Viewer");
  expect(screen.getByText("Defaults loaded. Preview and confirm to apply.")).toBeVisible();
  expect(screen.getByRole("button", { name: "Reset to default" })).toBeDisabled();
  expect(proposed).toBeUndefined();
  await user.click(screen.getByRole("button", { name: "Preview impact" }));
  await screen.findByRole("button", { name: "Confirm change" });
  expect(proposed).toEqual({ operation: "edit", name: "Viewer", grants: shipped.grants });
  expect(screen.queryByRole("button", { name: "Reset to default" })).toBeNull();
});

it("has no reset for a custom role", async () => {
  server.use(http.get("/access/roles", () => HttpResponse.json(library)));
  await edit("Crew");
  expect(screen.getByLabelText("Role name")).toHaveValue("Crew");
  expect(screen.queryByRole("button", { name: "Reset to default" })).toBeNull();
});
