import { ResourceTargetProvider, type ResourceTarget } from "@/lib/resourceTarget";
import type { ReactElement } from "react";
import { afterEach, beforeEach, vi } from "vitest";
import { renderWithQuery as baseRenderWithQuery } from "@/test/render";

export const fetchMock = vi.fn();

beforeEach(() => {
  scopedControl = true;
  defaultPreviews = false;
  vi.stubGlobal("fetch", async (url: string, init?: RequestInit) => {
    if (defaultPreviews && url.includes("/access/preview")) {
      const { requests } = JSON.parse(String(init?.body)) as { requests: unknown[] };
      return jsonRes(requests.map(() => ({ status: "permitted" })));
    }
    const response = await fetchMock(url, init) as Response;
    if (url.includes("/mods/ids") && !response.headers.has("ETag")) response.headers.set("ETag", '"list-v1"');
    return response;
  });
});
afterEach(() => {
  fetchMock.mockReset();
  vi.unstubAllGlobals();
});

export function jsonRes(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

let scopedControl = true;
let defaultPreviews = false;
export function setControl(enabled: boolean) { scopedControl = enabled; }

export function renderWithQuery(ui: ReactElement, options?: Parameters<typeof baseRenderWithQuery>[1] & { target?: ResourceTarget }) {
  const props = ui.props as { name?: string; ns?: string };
  defaultPreviews = true;
  const { target = { cluster: "local", name: props.name ?? "s1", namespace: props.ns ?? "gameplane-games" }, ...renderOptions } = options ?? {};
  const availableActions = scopedControl
    ? ["content.view", "content.browse", "content.install", "content.installUrl", "content.update", "content.upload", "content.remove"]
    : ["content.view"];
  return baseRenderWithQuery(<ResourceTargetProvider target={{ uid: "server-uid", ...target }} access={{ availableActions, canWrite: scopedControl, canControl: scopedControl, canConsole: scopedControl, canDelete: false, isOwner: false, isCollaborator: false, permissions: scopedControl ? ["servers:read", "servers:write"] : ["servers:read"] }}>{ui}</ResourceTargetProvider>, renderOptions);
}
