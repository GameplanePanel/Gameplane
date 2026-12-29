import { expect, it, vi, beforeEach } from "vitest";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { renderWithQuery } from "@/test/render";
import type { PermissionGroup, Role } from "@/types";
import { RoleEditorModal } from "./RoleEditorModal";

vi.mock("@/lib/endpoints", () => ({ Roles: { update: vi.fn(), create: vi.fn() } }));

import { Roles } from "@/lib/endpoints";

const groups: PermissionGroup[] = [{
  resource: "servers", label: "Game servers", permissions: [
    { key: "servers:read", label: "View servers", namespaced: true },
    { key: "servers:write", label: "Manage servers", namespaced: true },
  ],
}];
const edited: Role = {
  name: "viewer", description: "Edited", builtin: true, permissions: ["servers:read", "servers:write"],
  defaults: { description: "Read-only access.", permissions: ["servers:read"] },
};
const reset = () => screen.queryByRole("button", { name: "Reset to default" });

beforeEach(() => vi.clearAllMocks());

it("loads the shipped definition and applies it only on save", async () => {
  const user = userEvent.setup();
  vi.mocked(Roles.update).mockResolvedValue(edited);
  renderWithQuery(<RoleEditorModal open onOpenChange={() => {}} role={edited} groups={groups} />);
  await user.click(screen.getByRole("button", { name: "Reset to default" }));
  expect(screen.getByLabelText("Description")).toHaveValue("Read-only access.");
  expect(screen.getByText("Defaults loaded. Save to apply.")).toBeVisible();
  expect(reset()).toBeDisabled();
  expect(Roles.update).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button", { name: "Save role" }));
  await waitFor(() => expect(Roles.update).toHaveBeenCalledWith("viewer",
    { description: "Read-only access.", permissions: ["servers:read"] }));
});

it("offers the reset again after a further edit", async () => {
  const user = userEvent.setup();
  renderWithQuery(<RoleEditorModal open onOpenChange={() => {}} role={edited} groups={groups} />);
  await user.click(screen.getByRole("button", { name: "Reset to default" }));
  await user.type(screen.getByLabelText("Description"), " More");
  expect(reset()).toBeEnabled();
  expect(screen.queryByText("Defaults loaded. Save to apply.")).toBeNull();
});

it("disables the reset while the role still has its shipped definition", () => {
  renderWithQuery(<RoleEditorModal open onOpenChange={() => {}} groups={groups}
    role={{ ...edited, description: "Read-only access.", permissions: ["servers:read"] }} />);
  expect(reset()).toBeDisabled();
  expect(screen.queryByText("Defaults loaded. Save to apply.")).toBeNull();
});

it("has no reset for a role without a shipped definition", () => {
  renderWithQuery(<RoleEditorModal open onOpenChange={() => {}} role={{ ...edited, builtin: false, defaults: undefined }} groups={groups} />);
  expect(reset()).toBeNull();
});
