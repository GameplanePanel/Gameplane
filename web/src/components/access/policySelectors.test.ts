import { expect, it } from "vitest";
import type { ServerAction } from "@/lib/serverAccess";
import { validSelectors } from "./policySelectors";

const path: ServerAction = {id:"files.write", selectorKind:"path"};
const action: ServerAction = {id:"actions.run", selectorKind:"action"};
const field: ServerAction = {id:"settings.general.view", selectorKind:"field",fields:["description","name"]};
const metric: ServerAction = {id:"metrics.view",selectorKind:"field"};
const qualified = {template:"cs2",definition:"generation-1"};

it("allows explicitly empty lists and refuses malformed selector types",()=>{
  expect(validSelectors(path,[])).toBe(true);
  expect(validSelectors({id:"power.stop"},[{path:"a",mode:"exact"}])).toBe(false);
  expect(validSelectors(action,[{actionId:"pause"}])).toBe(false);
  expect(validSelectors(action,[{actionId:"pause",template:"cs2"}])).toBe(false);
  expect(validSelectors(action,[{actionId:"pause",...qualified}])).toBe(true);
  expect(validSelectors(action,[{actionId:"PAUSE",...qualified}])).toBe(false);
  expect(validSelectors(action,[{actionId:"a".repeat(64),...qualified}])).toBe(false);
  expect(validSelectors(action,[{actionId:"pause",field:"foreign",...qualified}])).toBe(false);
  expect(validSelectors(field,[{field:"description"}])).toBe(true);
  expect(validSelectors(field,[{field:"image"}])).toBe(false);
  expect(validSelectors(field,[{field:"description"},{field:"description"}])).toBe(false);
  expect(validSelectors(metric,[{field:"online"}])).toBe(false);
  expect(validSelectors(metric,[{field:"online",...qualified}])).toBe(true);
  expect(validSelectors(metric,[{field:"*",...qualified}])).toBe(false);
});

it.each(["","/","a/","/a","..","../a","a//b","a/./b","a/%2e./b","a/%252E/b","a%252fb","a\nb"])(
  "rejects noncanonical paths %j", value=>{
    expect(validSelectors(path,[{path:value,mode:"exact"}])).toBe(false);
  },
);

it("requires explicit path mode, preserves literal punctuation and only allows the whole root as a subtree",()=>{
  expect(validSelectors(path,[{path:"." ,mode:"exact"}])).toBe(false);
  expect(validSelectors(path,[{path:"." ,mode:"subtree"}])).toBe(true);
  expect(validSelectors(path,[{path:"config"}])).toBe(false);
  expect(validSelectors(path,[{path:"config/[world]%2e?*.ini",mode:"exact"}])).toBe(true);
  expect(validSelectors(path,[{path:"config",mode:"exact",...qualified},{mode:"exact",path:"config",...qualified}])).toBe(false);
});
