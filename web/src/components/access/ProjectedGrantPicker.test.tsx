import { useState } from "react";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "vitest";
import type { Grant } from "@/lib/serverAccess";
import { ProjectedGrantPicker } from "./ProjectedGrantPicker";
import { GrantEditor } from "./GrantEditor";

it("selects only the returned edit targets and keeps unrelated and filtered-out selections", async () => {
  const user = userEvent.setup();
  const view = {action: "settings.general.view", selectors: [{field: "description"}]};
  const edit = {action: "settings.general.edit", selectors: [{field: "description"}]};
  const cpu = {action: "settings.resources.edit", selectors: [{field: "requests.cpu"}]};
  const memory = {action: "settings.resources.edit", selectors: [{field: "requests.memory"}]};
  const unavailable = {action: "files.read", selectors: [{path: "notes", mode: "exact"}]};
  const changed = vi.fn();
  function Editor() {
    const [selected, setSelected] = useState<Grant[]>([unavailable, view, edit]);
    return <ProjectedGrantPicker options={[view, edit, cpu, memory]} selected={selected}
      onChange={grants => { changed(grants); setSelected(grants); }} />;
  }
  render(<Editor />);
  const group = screen.getByRole("checkbox", {name: "Select all in Edit settings"});
  expect(group).toBePartiallyChecked();
  await user.click(group);
  expect(changed).toHaveBeenLastCalledWith([unavailable, view, edit, cpu, memory]);
  await user.type(screen.getByRole("searchbox"), "requests.cpu");
  await user.click(screen.getByRole("checkbox", {name: "Select matching permissions in Edit settings"}));
  expect(changed).toHaveBeenLastCalledWith([unavailable, view, edit, memory]);
  await user.clear(screen.getByRole("searchbox"));
  expect(screen.getByRole("checkbox", {name: "Select all in Edit settings"})).toBePartiallyChecked();
});

it("keeps an authored selection and a template grant when changing its ordinary action group", async () => {
  const user = userEvent.setup();
  const selected = {action: "files.read", selectors: [{path: "notes", mode: "exact"}]};
  const template = {action: "files.read", templatePermission: {template: "trusted", id: "report", definition: "r1"}};
  const write = {action: "files.write"};
  const changed = vi.fn();
  function Editor() {
    const [grants, setGrants] = useState<Grant[]>([selected, template]);
    return <GrantEditor actions={[{id: selected.action, selectorKind:"path"}, {id: write.action, selectorKind:"path"}]}
      grants={grants} templateGrants={[template]} onChange={next => { changed(next); setGrants(next); }} />;
  }
  render(<Editor />);
  const group = screen.getByRole("checkbox", {name: "Select all in Files"});
  await user.click(group);
  expect(changed).toHaveBeenLastCalledWith([selected, template, write]);
  await user.click(group);
  expect(changed).toHaveBeenLastCalledWith([template]);
});

it("grants concrete catalog fields from the edit parent and removes one field independently", async () => {
  const user = userEvent.setup();
  const changed = vi.fn();
  const id = "settings.resources.edit";
  function Editor() {
    const [grants, setGrants] = useState<Grant[]>([]);
    return <GrantEditor actions={[{id, selectorKind:"field", fields:["requests.cpu","requests.memory"]}]}
      grants={grants} onChange={next => { changed(next); setGrants(next); }} />;
  }
  render(<Editor />);
  await user.click(screen.getByRole("checkbox", {name:"Select all in Edit settings"}));
  expect(changed).toHaveBeenLastCalledWith([{action:id, selectors:[{field:"requests.cpu"},{field:"requests.memory"}]}]);
  await user.click(screen.getByRole("checkbox", {name:"requests.memory"}));
  expect(changed).toHaveBeenLastCalledWith([{action:id, selectors:[{field:"requests.cpu"}]}]);
  expect(screen.getByRole("checkbox", {name:"Select all in Edit settings"})).toBePartiallyChecked();
});
