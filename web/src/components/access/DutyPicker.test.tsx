import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { IntlProvider } from "react-intl";
import { expect, it, vi } from "vitest";
import { DutyPicker } from "./DutyPicker";

it("searches translated role labels and still submits only the exact permitted key", async () => {
  const user=userEvent.setup(), selected=vi.fn();
  const key="config:notifications:replaceCredential";
  const groups=[{
    resource:"config", label:"Global settings",
    permissions:[{key, label:"Replace a notification credential", namespaced:false, broad:false}],
  }];
  render(<IntlProvider locale="fr" onError={()=>{}} messages={{
    "web.access.duty.group.config":"Paramètres globaux",
    "web.access.duty.section.notifications":"Notifications",
    "web.access.duty.option.config.notifications.replace_credential":"Remplacer un identifiant de notification",
  }}>
    <DutyPicker groups={groups} permissions={[]} onChange={selected}/>
  </IntlProvider>);
  await user.type(screen.getByRole("searchbox"),"identifiant");
  expect(screen.getByText("Paramètres globaux")).toBeVisible();
  expect(screen.getByText(key)).toBeVisible();
  await user.click(screen.getByRole("checkbox",{name:/Remplacer un identifiant de notification/}));
  expect(selected).toHaveBeenCalledWith([key]);
});

it("preserves changed or unknown API labels instead of substituting a different meaning",()=>{
  const key="cluster:health:read";
  render(<DutyPicker permissions={[]} onChange={()=>{}} groups={[{
    resource:"cluster",label:"Workload clusters",permissions:[
      {key,label:"Alternate cluster health wording",namespaced:false},
      {key:"cluster:future",label:"New cluster operation",namespaced:false},
    ],
  }]}/>);
  expect(screen.getByText("Workload clusters")).toBeVisible();
  expect(screen.getByText("Alternate cluster health wording")).toBeVisible();
  expect(screen.getByText("New cluster operation")).toBeVisible();
});
