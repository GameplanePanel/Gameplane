import { useState } from "react";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "vitest";
import { assignmentVersion, type Grant } from "@/lib/serverAccess";
import { ProjectedGrantPicker } from "./ProjectedGrantPicker";
import { GrantEditor } from "./GrantEditor";

it.each(["member", "role"])("selects just one published quick action for a %s", async surface => {
  const action = (template: string, id: string): Grant => ({
    action: "actions.run",
    selectors: [{ actionId: id, template, definition: id + "-approved" }],
    templatePermission: { template, id: "quick:" + id, definition: id + "-approved" },
  });
  const save = action("eu", "save-world");
  const options = [save, action("us", "save-world"), action("eu", "announce")];
  const change = vi.fn();
  render(surface === "member"
    ? <ProjectedGrantPicker options={options} selected={[]} onChange={change} />
    : <GrantEditor actions={[{ id: "actions.run", selectorKind: "action" }]} templateGrants={options} grants={[]} onChange={change} />);
  expect(screen.getByRole("button", {name: /Quick actions/})).toBeVisible();
  const user = userEvent.setup();
  await user.type(screen.getByRole("searchbox"), "save-world");
  expect(screen.queryByRole("checkbox", {name: /quick:announce/})).toBeNull();
  expect(screen.getByRole("checkbox", {name: /us \/ quick:save-world/})).not.toBeChecked();
  await user.click(screen.getByRole("checkbox", {name: /save-world · eu \/ quick:save-world/}));
  expect(change).toHaveBeenCalledExactlyOnceWith([save]);
});

it("keeps grouped and individual selectors equivalent and associates the matching decision", async () => {
  const cpu = {field:"requests.cpu"}, memory = {field:"requests.memory"};
  const grant = {action:"settings.resources.edit", selectors:[cpu, memory]};
  const one = {...grant, selectors:[cpu]};
  const change = vi.fn();
  const draft = {roleIds:[], grants:[one]};
  const grouped = assignmentVersion(draft, {roles:[], grants:[grant]});
  expect(grouped).toBeDefined();
  expect(grouped).toBe(assignmentVersion(draft, {roles:[], grants:[one, {...grant, selectors:[memory]}]}));
  expect(assignmentVersion(draft, {roles:[], grants:[{...grant, selectors:[memory]}]})).toBeUndefined();
  render(<ProjectedGrantPicker options={[grant]} selected={[one]}
    decisions={[{request:{action:grant.action},status:"permitted"}]} onChange={change} />);
  expect(screen.getByRole("checkbox", {name:/requests\.cpu/})).toBeChecked();
  const next = screen.getByRole("checkbox", {name:/requests\.memory/});
  expect(next).toHaveAccessibleDescription("Allowed");
  await userEvent.click(next);
  expect(change).toHaveBeenCalledWith([one, {...grant, selectors:[memory]}]);
});

it.each([
  ["template", "Requires a capability this template does not provide."],
  ["console", "Requires a configured console transport."],
  ["wake-disabled", "Automatic sleep is turned off for this server."],
  ["path", "Checked against the file or directory when used."],
  ["member", "Checked against the selected member during preview."],
  ["request", "Checked when the target and operation are known."],
  ["future-check", "Unavailable"],
])("explains the %s check on its permission without changing what can be assigned", async (hint, description) => {
  const user = userEvent.setup();
  const onChange = vi.fn();
  const view = {action:"server.view"};
  const restart = {action:"power.restart"};
  render(<ProjectedGrantPicker options={[view,restart]} decisions={[
    {request:view,status:"permitted",availabilityHint:hint},
    {request:restart,status:"unavailable",availabilityHint:hint},
  ]} selected={[]} onChange={onChange}/>);
  expect(screen.getByRole("checkbox",{name:"View server"})).toHaveAccessibleDescription("Allowed");
  const conditional = screen.getByRole("checkbox",{name:"Restart server"});
  expect(conditional).toHaveAccessibleDescription(description);
  expect(conditional).toBeEnabled();
  await user.click(screen.getByText("Restart server",{exact:true}));
  expect(onChange).toHaveBeenCalledWith([restart]);
});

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
