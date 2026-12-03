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
  expect(screen.getByText(/direct-role.*cs2.*referee.*v2/)).toBeVisible();
  await user.click(screen.getByText("Required views", {exact: true}));
  expect(screen.getByText(/inherited-role.*staff.*local\/games/)).toBeVisible();
});
