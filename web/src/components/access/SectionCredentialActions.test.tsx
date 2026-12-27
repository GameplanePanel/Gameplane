import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";

import { hasManagedRegistryReference, hasManagedSinkReference, type NotifSink, type SinkKind } from "@/lib/config";
import { makeUser } from "@/test/factories";
import { renderWithQuery } from "@/test/render";
import { SectionCredentialActions } from "./SectionCredentialActions";

type Write = { method: string; path: string; body?: unknown };
function mount(
  section: "modRegistries" | "notifications",
  duties: string[],
  kind: SinkKind = "webhook",
  reference: Pick<NotifSink, "configRef" | "credentialReferenceConfigured" | "credentialReferenceManaged"> =
    section === "notifications" ? { configRef: "gameplane-notify-ops" } : {
      credentialReferenceConfigured: true, credentialReferenceManaged: true,
    },
) {
  const writes: Write[] = [];
  let failNext = false;
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: string, init: RequestInit = {}) => {
      const path = new URL(input, "http://panel").pathname;
      if (path === "/users/me")
        return Response.json(
          makeUser({
            role: "user",
            permissions: { "*": ["read", ...duties].map((duty) => "config:" + section + ":" + duty) },
          }),
        );
      writes.push({
        method: init.method ?? "GET",
        path,
        body: init.body ? JSON.parse(String(init.body)) : undefined,
      });
      if (failNext) {
        failNext = false;
        return Response.json({ detail: "Delivery unavailable" }, { status: 502 });
      }
      return new Response(null, { status: 204 });
    }),
  );
  const sink = { name: "ops", kind, enabled: true, ...reference };
  const { client } = renderWithQuery(
    section === "notifications" ? (
      <SectionCredentialActions notifications={{ sinks: [sink] }} />
    ) : (
      <SectionCredentialActions
        registries={{ registries: [{ provider: "curseforge", ...reference }] }}
      />
    ),
  );
  return {
    writes,
    async setDuties(updated: string[]) {
      duties = updated;
      await act(async () => {
        await client.invalidateQueries({ queryKey: ["me"] });
      });
    },
    fail: () => {
      failNext = true;
    },
  };
}
afterEach(() => vi.unstubAllGlobals());

it("treats duplicate identifiers and contradictory reference flags as unmanaged", () => {
  const sink: NotifSink = {name:"ops", kind:"webhook", enabled:true, configRef:"gameplane-notify-ops"};
  const registry = {provider:"steam" as const, configRef:"gameplane-modreg-steam"};
  expect(hasManagedSinkReference(sink, [sink, {...sink, configRef:"external"}])).toBe(false);
  expect(hasManagedRegistryReference(registry, [registry, {...registry, configRef:"external"}])).toBe(false);
  expect(hasManagedSinkReference({...sink, credentialReferenceManaged:false})).toBe(false);
  expect(hasManagedRegistryReference({...registry, configRef:"external", credentialReferenceManaged:true})).toBe(false);
});

it.each([
  { configRef: "internal-reference" },
  { credentialReferenceConfigured: true, credentialReferenceManaged: false },
  { credentialReferenceConfigured: true },
])("offers delivery testing but no credential changes on external or unverified sinks", async (reference) => {
  const { writes } = mount("notifications", ["test", "replaceCredential", "removeCredential"], "webhook", reference);
  const test = await screen.findByRole("button", { name: "Test delivery" });
  expect(screen.queryByRole("button", { name: "Replace credential" })).toBeNull();
  expect(screen.queryByRole("button", { name: "Remove credential" })).toBeNull();
  await userEvent.click(test);
  await waitFor(() => expect(writes.map((w) => w.path)).toEqual(["/admin/notifications/sinks/ops/test"]));
});

it("allows both actions on a managed sink without receiving the reference name", async () => {
  mount("notifications", ["replaceCredential", "removeCredential"], "webhook", {
    credentialReferenceConfigured: true,
    credentialReferenceManaged: true,
  });
  expect(await screen.findByRole("button", { name: "Replace credential" })).toBeVisible();
  expect(screen.getByRole("button", { name: "Remove credential" })).toBeVisible();
  expect(screen.queryByText("gameplane-notify-ops")).toBeNull();
});

it.each([
  { configRef: "internal-reference" },
  { credentialReferenceConfigured: true, credentialReferenceManaged: false },
  { credentialReferenceConfigured: true },
])("hides changes to external or unverified registry keys", async (reference) => {
  const { writes, setDuties } = mount("modRegistries", ["replaceCredential", "removeCredential"], "webhook", reference);
  await setDuties(["replaceCredential", "removeCredential"]);
  expect(screen.queryByRole("button", { name: "Replace credential" })).toBeNull();
  expect(screen.queryByRole("button", { name: "Remove credential" })).toBeNull();
  expect(writes).toEqual([]);
});

it("keeps an invalid endpoint from being submitted by mouse or Enter", async () => {
  const { writes } = mount("notifications", ["replaceCredential"]);
  await userEvent.click(await screen.findByRole("button", { name: "Replace credential" }));
  const url = screen.getByLabelText("Endpoint URL");
  fireEvent.change(url, { target: { value: "http://sink.example/path" } });
  expect(screen.getByRole("button", { name: "Confirm change" })).toBeDisabled();
  fireEvent.submit(url.closest("form")!);
  expect(writes).toEqual([]);
});

it("forgets an unsubmitted credential when replacement is withdrawn while testing remains available", async () => {
  const { writes, setDuties } = mount("notifications", ["replaceCredential", "test"]);
  await userEvent.click(await screen.findByRole("button", { name: "Replace credential" }));
  fireEvent.change(screen.getByLabelText("Endpoint URL"), {
    target: { value: "https://sink.example/pending" },
  });
  await setDuties(["test"]);
  expect(await screen.findByRole("button", { name: "Test delivery" })).toBeVisible();
  expect(screen.queryByRole("button", { name: "Confirm change" })).toBeNull();
  expect(screen.queryByLabelText("Endpoint URL")).toBeNull();
  expect(writes).toHaveLength(0);
  await setDuties(["replaceCredential"]);
  await userEvent.click(await screen.findByRole("button", { name: "Replace credential" }));
  expect(screen.getByLabelText("Endpoint URL")).toHaveValue("");
  expect(screen.queryByRole("button", { name: "Test delivery" })).toBeNull();
});

it("replaces a registry key without granting removal or disclosing the saved credential reference", async () => {
  const { writes } = mount("modRegistries", ["replaceCredential"]);
  await userEvent.click(await screen.findByRole("button", { name: "Replace credential" }));
  const key = screen.getByLabelText("API key");
  expect(key).toHaveAttribute("type", "password");
  expect(key).toHaveValue("");
  expect(screen.queryByText("internal-reference")).toBeNull();
  expect(screen.queryByRole("button", { name: "Remove credential" })).toBeNull();
  fireEvent.change(key, { target: { value: "abandoned" } });
  await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
  expect(writes).toHaveLength(0);
  await userEvent.click(screen.getByRole("button", { name: "Replace credential" }));
  expect(screen.getByLabelText("API key")).toHaveValue("");
  fireEvent.change(screen.getByLabelText("API key"), { target: { value: "replacement" } });
  await userEvent.click(screen.getByRole("button", { name: "Confirm change" }));
  expect(await screen.findByRole("status")).toHaveTextContent("Operation completed");
  expect(writes).toEqual([
    { method: "PUT", path: "/admin/registries/curseforge/secret", body: { apiKey: "replacement" } },
  ]);
});

it.each(["modRegistries", "notifications"] as const)(
  "confirms removal independently on %s",
  async (section) => {
    const { writes } = mount(section, ["removeCredential"]);
    await userEvent.click(await screen.findByRole("button", { name: "Remove credential" }));
    expect(screen.queryByRole("button", { name: "Replace credential" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Test delivery" })).toBeNull();
    expect(writes).toHaveLength(0);
    await userEvent.click(screen.getByRole("button", { name: "Confirm change" }));
    await waitFor(() =>
      expect(writes).toEqual([
        {
          method: "DELETE",
          path:
            section === "modRegistries"
              ? "/admin/registries/curseforge/secret"
              : "/admin/notifications/sinks/ops/secret",
          body: undefined,
        },
      ]),
    );
  },
);

it.each([
  {
    kind: "webhook",
    fields: { "Endpoint URL": "https://sink.example/events", "Authorization header": "Bearer new" },
    expected: { url: "https://sink.example/events", authorization: "Bearer new" },
  },
  {
    kind: "ntfy",
    fields: { "Endpoint URL": "https://sink.example/topic", Token: "new-token" },
    expected: { url: "https://sink.example/topic", token: "new-token" },
  },
  {
    kind: "discord",
    fields: { "Endpoint URL": "https://sink.example/chat", "Authorization header": "Bearer new" },
    expected: { url: "https://sink.example/chat", authorization: "Bearer new" },
  },
  {
    kind: "smtp",
    fields: {
      "SMTP host": "mail.example",
      "SMTP port": "587",
      "SMTP username": "mailer",
      "SMTP password": "new-pass",
      "Sender address": "sender@example.org",
      "Recipient address": "ops@example.org",
      "TLS mode": "starttls",
    },
    expected: {
      host: "mail.example",
      port: "587",
      username: "mailer",
      password: "new-pass",
      from: "sender@example.org",
      to: "ops@example.org",
      tls: "starttls",
    },
  },
])("sends only the $kind replacement fields", async ({ kind, fields, expected }) => {
  const { writes } = mount("notifications", ["replaceCredential"], kind as SinkKind);
  await userEvent.click(await screen.findByRole("button", { name: "Replace credential" }));
  for (const [label, value] of Object.entries(fields)) {
    if (value !== undefined) fireEvent.change(screen.getByLabelText(label), { target: { value } });
  }
  await userEvent.click(screen.getByRole("button", { name: "Confirm change" }));
  await waitFor(() =>
    expect(writes).toEqual([
      { method: "PUT", path: "/admin/notifications/sinks/ops/secret", body: { kind, ...expected } },
    ]),
  );
});

it("tests a saved sink without credential mutation and can retry a delivery failure", async () => {
  const { writes, fail } = mount("notifications", ["test"]);
  const test = await screen.findByRole("button", { name: "Test delivery" });
  expect(screen.queryByRole("button", { name: "Replace credential" })).toBeNull();
  expect(screen.queryByRole("button", { name: "Remove credential" })).toBeNull();
  fail();
  await userEvent.click(test);
  expect(await screen.findByRole("alert")).toBeVisible();
  await userEvent.click(test);
  expect(await screen.findByRole("status")).toHaveTextContent("Operation completed");
  expect(writes.map((w) => [w.method, w.path])).toEqual([
    ["POST", "/admin/notifications/sinks/ops/test"],
    ["POST", "/admin/notifications/sinks/ops/test"],
  ]);
});
