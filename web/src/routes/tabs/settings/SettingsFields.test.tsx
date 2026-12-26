import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { ResourceTargetProvider, resourceKey } from "@/lib/resourceTarget";
import { mergeDraftOntoLatest, SettingsConflictError } from "@/lib/settingsMerge";
import type { ActionRequest } from "@/lib/useServerActionDecisions";
import { renderWithQuery } from "@/test/render";
import type { GameServer } from "@/types";
import { SettingsTab } from "../Settings";
import { networkingChanges, sameTunnel } from "./useTunnelPresence";
import type { Section } from "./useTypedSettings";

const target = { cluster: "eu", namespace: "games", name: "arena", uid: "reviewed-uid" };
const revision = "a".repeat(64);
const pem = "-----BEGIN CERTIFICATE-----\nQUJD\n-----END CERTIFICATE-----\n";
const wrongPem = "-----BEGIN PRIVATE KEY-----\nQUJD\n-----END PRIVATE KEY-----\n";

function mount(
  section: "version" | "lifecycle" | "networking",
  projection: Pick<Section, "fields" | "controls">,
  full?: GameServer,
  raw = true,
) {
  const previews: ActionRequest[] = [];
  const writes: unknown[] = [];
  const reads: string[] = [];
  vi.stubGlobal("fetch", vi.fn(async (path: string, init: RequestInit = {}) => {
    const url = new URL(path, "http://panel");
    const body = init.body && JSON.parse(String(init.body));
    if (url.pathname === "/servers/arena/access/preview" && body.expectedUid === target.uid) {
      previews.push(...body.requests);
      return Response.json(body.requests.map(() => ({ status: "permitted" })));
    }
    if (url.pathname === "/servers/arena/settings/" + section && url.searchParams.get("expectedUid") === target.uid) {
      if (init.method === "PUT") writes.push(body);
      else reads.push(url.pathname);
      return Response.json({ uid: target.uid, resourceVersion: "41", ...projection });
    }
    if (url.pathname === "/servers/arena:tunnel-credentials") {
      reads.push(url.pathname);
      return Response.json({ configured: !full || !!full.spec.networking?.tunnel?.credentialsSecretRef });
    }
    if (full && url.pathname === "/servers/arena/template") {
      return Response.json({ metadata: { name: "game" }, spec: { ...(raw && { image: "image" }), game: "game", version: "1" } });
    }
    if (full && url.pathname === "/servers/arena") {
      if (init.method === "PUT") writes.push(body);
      return Response.json(body || full);
    }
    throw new Error("Unexpected request " + url.pathname);
  }));
  const { client } = renderWithQuery(
    <ResourceTargetProvider target={target} access={{
      fullSettings: !!full, canWrite: !!full, canControl: false, canDelete: false,
      canConsole: false, isOwner: false, isCollaborator: false,
      availableActions: ["settings." + section + ".view", "settings." + section + ".edit"],
    }}>
      <SettingsTab name={target.name} ns={target.namespace} initialSection={section} gs={full} />
    </ResourceTargetProvider>,
  );
  const save = () => screen.getByRole("button", { name: "Save changes" });
  async function submit() {
    await waitFor(() => expect(save()).toBeEnabled());
    fireEvent.click(save());
    await waitFor(() => expect(writes).toHaveLength(1));
  }
  return { client, previews, reads, writes, save, submit };
}

afterEach(() => vi.unstubAllGlobals());

function rollout(desiredTemplateRevision?: string) {
  return { kind: "json", editable: true, desiredTemplateRevision };
}

it("previews the rollout policy independently and requests only the explicitly selected revision", async () => {
  const { previews, submit, writes } = mount("version", {
    fields: { templateRollout: null }, controls: { templateRollout: rollout(revision) },
  });
  const policy = await screen.findByRole("combobox", { name: "Template updates" });
  expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
  fireEvent.change(policy, { target: { value: "OnRequest" } });
  await waitFor(() => expect(previews.at(-1)?.value).toEqual({ policy: "OnRequest" }));
  expect(screen.getByText(revision)).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "Request this revision" }));
  await submit();
  const value = { policy: "OnRequest", requestedRevision: revision };
  expect(previews.at(-1)).toEqual({
    action: "settings.version.edit", selector: { field: "templateRollout" }, value,
    operation: { transport: "HTTP", name: "PUT /servers/{name}/settings/version" },
  });
  expect(writes).toEqual([{ uid: target.uid, resourceVersion: "41", fields: { templateRollout: value } }]);
});

it.each([undefined, "A".repeat(64)])("allows clearing rollout without a selectable revision (%s)", async desired => {
  const { submit, writes } = mount("version", {
    fields: { templateRollout: { policy: "OnRequest" } }, controls: { templateRollout: rollout(desired) },
  });
  expect(await screen.findByText("No installed template revision is available to request.")).toBeVisible();
  expect(screen.queryByRole("button", { name: "Request this revision" })).not.toBeInTheDocument();
  fireEvent.change(screen.getByRole("combobox", { name: "Template updates" }), { target: { value: "" } });
  await submit();
  expect(writes).toEqual([{ uid: target.uid, resourceVersion: "41", fields: { templateRollout: null } }]);
});

it.each([undefined, "b".repeat(64)])("invalidates a pending revision when the advertised digest becomes %s", async next => {
  const control = rollout(revision);
  const { client, save, writes } = mount("version", {
    fields: { templateRollout: { policy: "OnRequest" } }, controls: { templateRollout: control },
  });
  fireEvent.click(await screen.findByRole("button", { name: "Request this revision" }));
  await waitFor(() => expect(save()).toBeEnabled());
  control.desiredTemplateRevision = next;
  await act(async () => {
    await client.invalidateQueries({ queryKey: resourceKey(target, "typed-settings", "version") });
  });
  expect(await screen.findByRole("alert")).toHaveTextContent("This server changed");
  expect(save()).toBeDisabled();
  expect(screen.queryByText(revision)).not.toBeInTheDocument();
  expect(writes).toHaveLength(0);
});

it.each([1, 600, null])("rejects invalid shutdown delays and submits the bounded value %s", async value => {
  const { previews, save, submit, writes } = mount("lifecycle", {
    fields: { terminationGracePeriodSeconds: 30 },
    controls: { terminationGracePeriodSeconds: { kind: "integer", editable: true } },
  });
  const input = await screen.findByRole("textbox", { name: "Shutdown grace period" });
  for (const invalid of ["0", "601", "1.5"]) {
    fireEvent.change(input, { target: { value: invalid } });
    expect(input).toHaveAttribute("aria-invalid", "true");
    expect(save()).toBeDisabled();
  }
  fireEvent.change(input, { target: { value: String(value ?? "") } });
  await submit();
  expect(previews).toEqual([expect.objectContaining({
    action: "settings.lifecycle.edit", selector: { field: "terminationGracePeriodSeconds" }, value,
  })]);
  expect(writes).toEqual([{ uid: target.uid, resourceVersion: "41", fields: { terminationGracePeriodSeconds: value } }]);
});

it("edits an unbound multiline CA without requesting credential access or touching other networking fields", async () => {
  const { client, previews, reads, save, submit, writes } = mount("networking", {
    fields: { "tunnel.frp.caCertificate": null, "dns.publicMappings": [] },
    controls: {
      "tunnel.frp.caCertificate": { kind: "string", editable: true },
      "dns.publicMappings": { kind: "json", editable: false },
    },
  });
  const input = await screen.findByRole("textbox", { name: "frp CA certificate" });
  expect(input.tagName).toBe("TEXTAREA");
  expect(screen.getByRole("textbox", { name: "Public DNS port mappings" })).toBeDisabled();
  for (const value of [wrongPem, pem + wrongPem, "not PEM", "A".repeat(16385)]) {
    fireEvent.change(input, { target: { value } });
    expect(screen.getByRole("alert")).toHaveTextContent("Enter only public PEM certificates");
    expect(save()).toBeDisabled();
    expect(client.getQueryCache().findAll({ queryKey: resourceKey(target, "decisions") })).toHaveLength(0);
  }
  fireEvent.change(input, { target: { value: pem } });
  await submit();
  expect(previews.at(-1)).toMatchObject({ selector: { field: "tunnel.frp.caCertificate" }, value: pem });
  expect(writes).toEqual([{ uid: target.uid, resourceVersion: "41", fields: { "tunnel.frp.caCertificate": pem } }]);
  expect(reads).not.toContain("/servers/arena:tunnel-credentials");
});

it.each([true, false])("respects the bound recipient lock with credential visibility %s", async visible => {
  const { reads, submit, writes } = mount("networking", {
    fields: {
      loadBalancerClass: "example.com/public", "tunnel.frp.caCertificate": pem,
      ...(visible && { "tunnel.credentials": true }),
    },
    controls: {
      loadBalancerClass: { kind: "string", editable: true },
      "tunnel.frp.caCertificate": { kind: "string", editable: visible },
      ...(visible && { "tunnel.credentials": { kind: "credentials", editable: false } }),
    },
  });
  const input = await screen.findByRole("textbox", { name: "Load balancer class" });
  if (visible) await waitFor(() => expect(reads).toContain("/servers/arena:tunnel-credentials"));
  expect(screen.getByRole("textbox", { name: "frp CA certificate" })).toBeDisabled();
  fireEvent.change(input, { target: { value: "" } });
  await submit();
  expect(writes).toEqual([{ uid: target.uid, resourceVersion: "41", fields: { loadBalancerClass: null } }]);
  if (!visible) expect(reads).not.toContain("/servers/arena:tunnel-credentials");
});

function server(): GameServer {
  return {
    metadata: { name: target.name, uid: target.uid, resourceVersion: "41" },
    spec: {
      templateRef: { name: "game" },
      templateRollout: { policy: "OnRequest" },
      networking: {
        loadBalancerClass: "example.com/public",
        tunnel: {
          provider: "frp", credentialsSecretRef: { name: "unexposed-secret" },
          frp: { serverAddr: "relay.example", remotePorts: [], caCertificate: pem },
        },
        dns: { publicMappings: [{ port: "game", address: "192.0.2.44", publicPort: 25565 }] },
      },
    },
    status: { phase: "Running", templateRevision: { desired: revision } },
  };
}

it("offers a full rollout save without a game version catalog and preserves unedited networking", async () => {
  const gs = server();
  const { previews, submit, writes } = mount("version", {
    fields: { templateRollout: gs.spec.templateRollout }, controls: { templateRollout: rollout(revision) },
  }, gs);
  fireEvent.click(await screen.findByRole("button", { name: "Request this revision" }));
  await submit();
  const value = { policy: "OnRequest", requestedRevision: revision };
  expect(previews).toContainEqual({
    action: "settings.version.edit", selector: { field: "templateRollout" }, value,
    operation: { transport: "HTTP", name: "PUT /servers/{name}" },
  });
  expect(writes[0]).toMatchObject({ spec: { templateRollout: value, networking: gs.spec.networking } });
});

it("uses the typed rollout editor when the full form receives a projected template", async () => {
  const gs = server();
  const { submit, writes } = mount("version", {
    fields: { templateRollout: gs.spec.templateRollout }, controls: { templateRollout: rollout(revision) },
  }, gs, false);
  const policy = await screen.findByRole("combobox", { name: "Template updates" });
  fireEvent.change(policy, { target: { value: "Automatic" } });
  await submit();
  expect(writes).toEqual([{
    uid: target.uid, resourceVersion: "41", fields: { templateRollout: { policy: "Automatic" } },
  }]);
});

it("uses a whole-server shutdown preview and leaves the stop command timeout unchanged", async () => {
  const gs = server();
  gs.spec.stopGracePeriodSeconds = 15;
  const { previews, save, submit, writes } = mount("lifecycle", { fields: {} }, gs);
  const input = await screen.findByRole("textbox", { name: "Shutdown grace period" });
  fireEvent.change(input, { target: { value: "601" } });
  expect(save()).toBeDisabled();
  fireEvent.change(input, { target: { value: "120" } });
  await submit();
  expect(previews).toEqual([{
    action: "settings.lifecycle.edit", operation: { transport: "HTTP", name: "PUT /servers/{name}" },
    selector: { field: "terminationGracePeriodSeconds" }, value: 120,
  }]);
  expect(writes[0]).toMatchObject({ spec: { stopGracePeriodSeconds: 15, terminationGracePeriodSeconds: 120 } });
});

it("preserves a locked CA and public mappings while saving only a full-form load balancer class change", async () => {
  const gs = server();
  const networking = gs.spec.networking!;
  networking.expose = "LoadBalancer";
  const { previews, submit, writes } = mount("networking", { fields: {} }, gs);
  const input = await screen.findByRole("textbox", { name: "Load balancer class" });
  expect(screen.getByRole("textbox", { name: "frp CA certificate" })).toBeDisabled();
  fireEvent.change(input, { target: { value: "example.com/private" } });
  await submit();
  expect(previews.filter(request => request.action === "settings.networking.edit")).toEqual([{
    action: "settings.networking.edit", operation: { transport: "HTTP", name: "PUT /servers/{name}" },
    selector: { field: "loadBalancerClass" }, value: "example.com/private",
  }]);
  expect(writes[0]).toMatchObject({ spec: { networking: { ...networking, loadBalancerClass: "example.com/private" } } });
});

it("keeps a private-key paste out of the full-form preview and accepts a replacement CA after unlinking", async () => {
  const gs = server();
  const tunnel = gs.spec.networking!.tunnel!;
  delete tunnel.credentialsSecretRef;
  tunnel.frp!.remotePorts = [{ name: "game", remotePort: 25565 }];
  const { client, previews, save, submit } = mount("networking", { fields: {} }, gs);
  const input = await screen.findByRole("textbox", { name: "frp CA certificate" });
  await waitFor(() => expect(input).toBeEnabled());
  fireEvent.change(input, { target: { value: wrongPem } });
  expect(input).toHaveAttribute("aria-invalid", "true");
  expect(save()).toBeDisabled();
  const decisions = client.getQueryCache().findAll({ queryKey: resourceKey(target, "decisions") });
  expect(JSON.stringify(decisions.map(query => query.queryKey))).not.toContain("PRIVATE KEY");
  fireEvent.change(input, { target: { value: pem + pem } });
  await submit();
  expect(previews.filter(request => request.action === "settings.networking.edit")).toEqual([{
    action: "settings.networking.edit", operation: { transport: "HTTP", name: "PUT /servers/{name}" },
    selector: { field: "tunnel.frp.caCertificate" }, value: pem + pem,
  }]);
});

it("keeps a rollout atomic on the full form and refuses a changed or withdrawn installed digest", () => {
  const baseline = server();
  const draft = server();
  draft.spec.templateRollout = { policy: "OnRequest", requestedRevision: revision };
  const latest = server();
  latest.spec.templateRollout = { policy: "Automatic" };
  expect(() => mergeDraftOntoLatest(draft, baseline, latest)).toThrow(SettingsConflictError);
  expect(mergeDraftOntoLatest(baseline, baseline, latest).spec.templateRollout).toEqual({ policy: "Automatic" });
  latest.spec.templateRollout = baseline.spec.templateRollout;
  latest.status = { phase: "Running", templateRevision: { desired: "b".repeat(64) } };
  expect(() => mergeDraftOntoLatest(draft, baseline, latest)).toThrow(SettingsConflictError);
  delete latest.status.templateRevision;
  expect(() => mergeDraftOntoLatest(draft, baseline, latest)).toThrow(SettingsConflictError);
});

it("tracks full-form class, CA and public mapping edits independently without previewing the credential reference", () => {
  const before = server().spec.networking!;
  const after = structuredClone(before);
  delete after.tunnel!.frp!.caCertificate;
  expect(sameTunnel(before.tunnel, after.tunnel)).toBe(false);
  expect(Object.keys(networkingChanges(before, after))).toEqual(["networking.tunnel.frp.caCertificate"]);
  after.loadBalancerClass = "example.com/private";
  after.dns!.publicMappings![0].publicPort++;
  const changes = networkingChanges(before, after);
  const expected = (field: string, value: unknown) => ({
    action: "settings.networking.edit", selector: { field }, value,
    operation: { transport: "HTTP", name: "PUT /servers/{name}" },
  });
  expect(changes).toEqual({
    "networking.tunnel.frp.caCertificate": expected("tunnel.frp.caCertificate", null),
    "networking.loadBalancerClass": expected("loadBalancerClass", after.loadBalancerClass),
    "networking.dns.publicMappings": expected("dns.publicMappings", after.dns!.publicMappings),
  });
});
