import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it } from "vitest";
import { renderWithQuery } from "@/test/render";
import { DecisionChanges } from "./DecisionChanges";

it("identifies raw console effects and the independent source of a required view", async () => {
  const user = userEvent.setup();
  const request = {action: "console.send"};
  renderWithQuery(<DecisionChanges changes={[{
    before: {request, status: "denied", missing: ["server.view"], blocks: [{id: "maintenance"}]},
    after: {request, status: "permitted", grants: [{kind: "direct-role", id: "37", role: "custom", template: "cs2", permission: "referee", definition: "v2"}],
      needed: [{request: {action: "server.view"}, status: "permitted", grants: [{kind: "inherited-role", id: "staff", scope: "local/games"}]}]},
  }]} />);
  expect(screen.getByText(/Raw console commands/)).toBeVisible();
  expect(screen.getByText(/Blocks.*maintenance/)).toBeVisible();
  expect(screen.getByText(/Before.*Denied/)).toBeVisible();
  expect(screen.getByText(/After.*Allowed/)).toBeVisible();
  expect(screen.getByText(/direct-role.*cs2.*referee.*v2/)).not.toBeVisible();
  await user.click(screen.getByText("Permission details"));
  expect(screen.getByText(/direct-role.*cs2.*referee.*v2/)).toBeVisible();
  await user.click(screen.getByText("Required views", {exact: true}));
  expect(screen.getByText(/inherited-role.*staff.*local\/games/)).toBeVisible();
});

it("explains whole-backup exports and raw writes without implying overwrite authority", () => {
  function change(action: string, status: string) {
    return {before: {request: {action}, status: "denied"}, after: {request: {action}, status}};
  }
  renderWithQuery(<DecisionChanges changes={[
    change("backups.download", "permitted"), change("files.write", "permitted"),
    change("files.write", "permitted"), change("restores.upload", "permitted"),
    change("restores.applyExisting", "blocked"),
    change("schedules.retarget", "permitted"),
  ]} />);
  expect(screen.getByText("Change a backup schedule’s server or destination")).toBeVisible();
  expect(screen.getByText(/whole archive, including any saved passwords/)).toBeVisible();
  expect(screen.getAllByText(/Writing raw files/)).toHaveLength(1);
  expect(screen.queryByText(/Confirming a restore/)).toBeNull();
});
