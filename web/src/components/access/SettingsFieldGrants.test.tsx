import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "vitest";
import { englishIntl } from "@/lib/i18n/format";
import type { ServerAction } from "@/lib/serverAccess";
import { grantLabel } from "./actionLabels";
import { GrantEditor } from "./GrantEditor";
import { ProjectedGrantPicker } from "./ProjectedGrantPicker";

const fields = [
  ["lifecycle", "terminationGracePeriodSeconds", "Shutdown grace period"],
  ["networking", "loadBalancerClass", "Load balancer class"],
  ["networking", "tunnel.frp.caCertificate", "frp CA certificate"],
  ["networking", "dns.publicMappings", "Public DNS port mappings"],
  ["version", "templateRollout", "Template updates"],
];

it.each(fields)("retains the %s selector %s when authoring and displaying %s", async (section, field, label) => {
  const id = "settings." + section + ".edit";
  const action: ServerAction = {
    id, selectorKind: "field", fields: fields.filter(([key]) => key === section).map(([, key]) => key),
  };
  const change = vi.fn();
  const user = userEvent.setup();
  render(<GrantEditor actions={[action]} grants={[]} onChange={change} />);
  await user.click(screen.getByRole("checkbox", { name: label }));
  const selectors = [{ field }];
  expect(change).toHaveBeenCalledWith([{ action: id, selectors }]);
  expect(grantLabel(englishIntl, { action: id, selectors })).toContain(label);
  expect(grantLabel(englishIntl, { action: "settings." + section + ".view", selectors })).toContain(label);
  expect(grantLabel(englishIntl, { action: "settings.game.edit", selectors })).toContain(field);
});

it("selects public DNS mappings independently of the projected class and relay permissions", async () => {
  const action = "settings.networking.view";
  const selectors = [{ field: "loadBalancerClass" }, { field: "tunnel.frp.caCertificate" }, { field: "dns.publicMappings" }];
  const change = vi.fn();
  render(<ProjectedGrantPicker options={[{ action, selectors }]} selected={[]} onChange={change} />);
  await userEvent.click(screen.getByRole("checkbox", { name: /Public DNS port mappings/ }));
  expect(change).toHaveBeenCalledWith([{ action, selectors: [{ field: "dns.publicMappings" }] }]);
});

it("lets an account Block target the template policy without blocking the game version", async () => {
  const change = vi.fn();
  const user = userEvent.setup();
  const action = "settings.version.edit";
  render(<GrantEditor single actions={[{ id: action, selectorKind: "field", fields: ["version", "templateRollout"] }]}
    grants={[{ action, selectors: [{}] }]} onChange={change} />);
  await user.click(screen.getByRole("button", { name: /Field/ }));
  await user.click(await screen.findByRole("option", { name: "Template updates" }));
  expect(change).toHaveBeenCalledWith([{ action, selectors: [{ field: "templateRollout" }] }]);
});
