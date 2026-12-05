import { describe, expect, it, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { QueryClientProvider } from "@tanstack/react-query";
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { server } from "@/test/server";
import { makeClient, renderWithQuery } from "@/test/render";
import { makeUser } from "@/test/factories";
import { BackupDestinationsPanel } from "./BackupDestinationsPanel";

describe("BackupDestinationsPanel", () => {
  it.each([undefined, "games-east"])("binds list, create and confirmed deletion to the cluster and namespace %s", async (namespace) => {
    const requests: string[] = [];
    let exists = false;
    server.use(http.all("/backup-destinations", ({ request }) => {
      requests.push(request.url);
      if (request.method === "POST") exists = true;
      return HttpResponse.json({ items: exists ? [{ name: "repo", url: "s3:example/repo", hasPassword: true }] : [] });
    }), http.delete("/backup-destinations/repo", ({ request }) => {
      requests.push(request.url);
      exists = false;
      return new HttpResponse(null, { status: 204 });
    }));
    renderWithQuery(<BackupDestinationsPanel clusterId="east" namespace={namespace} />);
    await userEvent.click(await screen.findByRole("button", { name: "Add destination" }));
    await userEvent.type(screen.getByLabelText("Name (DNS label)"), "repo");
    await userEvent.type(screen.getByLabelText("Restic URL"), "s3:example/repo");
    await userEvent.type(screen.getByLabelText("Repository password"), "password");
    await userEvent.click(screen.getByRole("button", { name: "Save destination" }));
    await userEvent.click(await screen.findByRole("button", { name: "Delete repo" }));
    expect(screen.getByRole("button", { name: "Delete" })).toBeDisabled();
    await userEvent.type(screen.getByPlaceholderText("Type to confirm"), "repo");
    await userEvent.click(screen.getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(screen.queryByRole("button", { name: "Delete repo" })).not.toBeInTheDocument());
    expect(requests.length).toBeGreaterThanOrEqual(3);
    for (const request of requests) {
      const params = new URL(request).searchParams;
      expect(params.get("cluster")).toBe("east");
      expect(params.get("namespace")).toBe(namespace ?? "gameplane-games");
    }
  });

  it("honors a namespace grant and does not borrow mutation permission from another cluster", async () => {
    server.use(http.get("/users/me", () => HttpResponse.json(makeUser({ permissions: {}, permissionsByCluster: {
      east: { "gameplane-games": ["destinations:read"] }, west: { "*": ["destinations:manage"] },
    } }))));
    renderWithQuery(<BackupDestinationsPanel clusterId="east" />);
    expect(await screen.findByText("default")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Add destination" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Delete default" })).not.toBeInTheDocument();
  });

  it("does not request destinations without read access to this cluster", async () => {
    const reads = vi.fn(() => HttpResponse.json({ items: [] }));
    server.use(http.get("/users/me", () => HttpResponse.json(makeUser({ permissions: {}, permissionsByCluster: {
      west: { "*": ["destinations:read", "destinations:manage"] },
    } }))), http.get("/backup-destinations", reads));
    renderWithQuery(<BackupDestinationsPanel clusterId="east" />);
    expect(await screen.findByText(/permission to view backup destinations/)).toBeInTheDocument();
    expect(reads).not.toHaveBeenCalled();
  });

  it.each(["create", "delete"])("exposes only the granted destination %s action", async (action) => {
    server.use(http.get("/users/me", () => HttpResponse.json(makeUser({ permissionsByCluster: {
      east: { games: ["destinations:read", "destinations:" + action] },
    } }))));
    renderWithQuery(<BackupDestinationsPanel clusterId="east" namespace="games" />);
    expect(await screen.findByText("default")).toBeInTheDocument();
    const add = screen.queryByRole("button", { name: "Add destination" });
    const remove = screen.queryByRole("button", { name: "Delete default" });
    expect(!!add).toBe(action === "create");
    expect(!!remove).toBe(action === "delete");
    expect(screen.queryByRole("button", { name: "Edit default" })).not.toBeInTheDocument();
  });

  it.each(["b2:bucket:/repo", "sftp:backup@nas:/repo", "rest:https://user:***@host/repo"])(
    "rotates only the password on %s with a namespace credential grant", async (url) => {
      let body: unknown;
      server.use(http.get("/users/me", () => HttpResponse.json(makeUser({ permissionsByCluster: {
        east: { games: ["destinations:read", "destinations:replaceCredential"] },
      } }))), http.get("/backup-destinations", () => HttpResponse.json({ items: [{ name: "repo", url, hasPassword: true }] })),
      http.post("/backup-destinations", async ({ request }) => {
        expect(new URL(request.url).searchParams.get("namespace")).toBe("games");
        body = await request.json();
        return HttpResponse.json({ name: "repo", url, hasPassword: true });
      }));
      renderWithQuery(<BackupDestinationsPanel clusterId="east" namespace="games" />);
      await userEvent.click(await screen.findByRole("button", { name: "Edit repo" }));
      expect(screen.queryByLabelText("Restic URL")).not.toBeInTheDocument();
      await userEvent.type(screen.getByLabelText("Repository password"), "new-password");
      await userEvent.click(screen.getByRole("button", { name: "Save destination" }));
      await waitFor(() => expect(body).toEqual({ name: "repo", password: "new-password" }));
    },
  );

  it("replaces only the complete provider key pair for the saved endpoint", async () => {
    let body: unknown;
    server.use(http.get("/users/me", () => HttpResponse.json(makeUser({ permissionsByCluster: {
      east: { games: ["destinations:read", "destinations:replaceCredential"] },
    } }))), http.get("/backup-destinations", () => HttpResponse.json({ items: [{ name: "repo", url: "b2:old:/repo", hasPassword: true }] })),
    http.post("/backup-destinations", async ({ request }) => { body = await request.json(); return HttpResponse.json({}); }));
    renderWithQuery(<BackupDestinationsPanel clusterId="east" namespace="games" />);
    await userEvent.click(await screen.findByRole("button", { name: "Edit repo" }));
    await userEvent.type(screen.getByLabelText("Key ID"), "new-id");
    const save = screen.getByRole("button", { name: "Save destination" });
    expect(save).toBeDisabled();
    await userEvent.type(screen.getByLabelText("Application key"), "new-key");
    await userEvent.click(save);
    await waitFor(() => expect(body).toEqual({ name: "repo", credentials: { B2_ACCOUNT_ID: "new-id", B2_ACCOUNT_KEY: "new-key" } }));
  });

  it("discards a credential draft when replacement access is withdrawn", async () => {
    const reader = makeUser({ permissionsByCluster: { east: { games: ["destinations:read"] } } });
    const manager = makeUser({ permissionsByCluster: { east: { games: ["destinations:read", "destinations:replaceCredential"] } } });
    server.use(http.get("/users/me", () => HttpResponse.json(manager)));
    const view = renderWithQuery(<BackupDestinationsPanel clusterId="east" namespace="games" />);
    await userEvent.click(await screen.findByRole("button", { name: "Edit default" }));
    await userEvent.type(screen.getByLabelText("Repository password"), "temporary-value");
    await act(async () => { view.client.setQueryData(["me"], reader); });
    await waitFor(() => expect(screen.queryByDisplayValue("temporary-value")).not.toBeInTheDocument());
    expect(screen.queryByRole("button", { name: "Edit default" })).not.toBeInTheDocument();
    await act(async () => { view.client.setQueryData(["me"], manager); });
    await userEvent.click(await screen.findByRole("button", { name: "Edit default" }));
    expect(screen.getByLabelText("Repository password")).toHaveValue("");
  });

  it("requires a fresh password and the target provider credentials before changing a saved URL", async () => {
    let body: unknown;
    server.use(http.get("/backup-destinations", () => HttpResponse.json({ items: [{ name: "repo", url: "s3:source/bucket", hasPassword: true }] })),
      http.post("/backup-destinations", async ({ request }) => { body = await request.json(); return HttpResponse.json({}); }));
    renderWithQuery(<BackupDestinationsPanel clusterId="east" />);
    await userEvent.click(await screen.findByRole("button", { name: "Edit repo" }));
    const url = screen.getByLabelText("Restic URL");
    expect(url).toHaveValue("");
    await userEvent.type(url, "azure:new:/repo");
    await userEvent.type(screen.getByLabelText("Storage account name"), "account");
    await userEvent.type(screen.getByLabelText("Account key"), "key");
    const save = screen.getByRole("button", { name: "Save destination" });
    expect(save).toBeDisabled();
    await userEvent.type(screen.getByLabelText("Repository password"), "replacement");
    await userEvent.click(save);
    await waitFor(() => expect(body).toEqual({ name: "repo", url: "azure:new:/repo", password: "replacement", credentials: { AZURE_ACCOUNT_NAME: "account", AZURE_ACCOUNT_KEY: "key" } }));
  });

  it("discards password drafts and mutation errors when the route target changes", async () => {
    const creates = vi.fn(() => HttpResponse.text("Cannot save", { status: 503 }));
    server.use(http.post("/backup-destinations", creates));
    const view = renderWithQuery(<BackupDestinationsPanel clusterId="east" />);
    await userEvent.click(await screen.findByRole("button", { name: "Add destination" }));
    await userEvent.type(screen.getByLabelText("Name (DNS label)"), "east-draft");
    await userEvent.type(screen.getByLabelText("Restic URL"), "s3:east/repo");
    await userEvent.type(screen.getByLabelText("Repository password"), "east-password");
    await userEvent.click(screen.getByRole("button", { name: "Save destination" }));
    expect(await screen.findByText(/Cannot save/)).toBeInTheDocument();
    view.rerender(<QueryClientProvider client={view.client}><BackupDestinationsPanel clusterId="west" /></QueryClientProvider>);
    expect(await screen.findByRole("button", { name: "Add destination" })).toBeInTheDocument();
    expect(screen.queryByDisplayValue("east-password")).not.toBeInTheDocument();
    expect(screen.queryByText(/Cannot save/)).not.toBeInTheDocument();
    expect(creates).toHaveBeenCalledTimes(1);
  });

  it("keeps a pending destination write on its captured target after the route changes", async () => {
    let release!: () => void;
    const pending = new Promise<void>((resolve) => { release = resolve; });
    const requests: string[] = [];
    server.use(http.post("/backup-destinations", async ({ request }) => {
      requests.push(request.url);
      await pending;
      return HttpResponse.json({ name: "repo", url: "s3:example/repo", hasPassword: true });
    }));
    const view = renderWithQuery(<BackupDestinationsPanel clusterId="east" />);
    await userEvent.click(await screen.findByRole("button", { name: "Add destination" }));
    await userEvent.type(screen.getByLabelText("Name (DNS label)"), "repo");
    await userEvent.type(screen.getByLabelText("Restic URL"), "s3:example/repo");
    await userEvent.type(screen.getByLabelText("Repository password"), "east-password");
    await userEvent.click(screen.getByRole("button", { name: "Save destination" }));
    await waitFor(() => expect(requests).toHaveLength(1));
    view.rerender(<QueryClientProvider client={view.client}><BackupDestinationsPanel clusterId="west" /></QueryClientProvider>);
    expect(await screen.findByRole("button", { name: "Add destination" })).toBeInTheDocument();
    release();
    await waitFor(() => expect(view.client.isMutating()).toBe(0));
    expect(new URL(requests[0]).searchParams.get("cluster")).toBe("east");
    expect(screen.queryByDisplayValue("east-password")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Save destination" })).not.toBeInTheDocument();
  });

  it("keeps failed deletion in its dialog and resets the error on dismissal", async () => {
    server.use(http.delete("/backup-destinations/default", () => HttpResponse.text("Deletion failed", { status: 503 })));
    renderWithQuery(<BackupDestinationsPanel clusterId="east" />);
    await userEvent.click(await screen.findByRole("button", { name: "Delete default" }));
    await userEvent.type(screen.getByPlaceholderText("Type to confirm"), "default");
    await userEvent.click(screen.getByRole("button", { name: "Delete" }));
    expect(await within(screen.getByRole("alertdialog")).findByText(/Deletion failed/)).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
    await userEvent.click(screen.getByRole("button", { name: "Delete default" }));
    expect(screen.queryByText(/Deletion failed/)).not.toBeInTheDocument();
  });
  it("lists the cluster backup destinations", async () => {
    server.use(
      http.get("/admin/config", () =>
        HttpResponse.json({}),
      ),
      // BackupDestinations.list() hits /backup-destinations, not the
      // /admin-prefixed path — that prefix is only used for the auth
      // provider / mod registry secret write endpoints.
      http.get("/backup-destinations", () =>
        HttpResponse.json({
          items: [
            {
              name: "primary-backup",
              url: "s3:s3.example.com/bucket",
              hasPassword: true,
              createdAt: "2026-01-01T00:00:00Z",
            },
          ],
        }),
      ),
    );
    renderWithQuery(<BackupDestinationsPanel clusterId="local" />);
    expect(await screen.findByText("primary-backup")).toBeInTheDocument();
  });

  it("shows error when backup destinations fail to load", async () => {
    server.use(
      http.get("/admin/config", () =>
        HttpResponse.json({}),
      ),
      http.get("/backup-destinations", () =>
        new HttpResponse("Server error", { status: 500 }),
      ),
    );
    const client = makeClient();
    client.setQueryDefaults(["backup-destinations"], { retryDelay: 0 });
    renderWithQuery(<BackupDestinationsPanel clusterId="local" />, { client });
    expect(await screen.findByText(/error/i)).toBeInTheDocument();
  });

  it("shows empty state for backup destinations", async () => {
    server.use(
      http.get("/admin/config", () =>
        HttpResponse.json({}),
      ),
      http.get("/backup-destinations", () =>
        HttpResponse.json({ items: [] }),
      ),
    );
    renderWithQuery(<BackupDestinationsPanel clusterId="local" />);
    expect(
      await screen.findByText(/No backup destinations configured/i),
    ).toBeInTheDocument();
  });

  it("lists backup destinations and opens the add form", async () => {
    renderWithQuery(<BackupDestinationsPanel clusterId="local" />);
    // The default handler returns one destination ("default").
    await userEvent.click(await screen.findByRole("button", { name: /Add destination/i }));
    const nameField = await screen.findByPlaceholderText("gameplane-backup-repo");
    await userEvent.type(nameField, "repo1");
    await userEvent.type(screen.getByPlaceholderText(/s3:s3.example.com/i), "s3:host/bucket");
    await userEvent.type(screen.getByPlaceholderText(/passphrase/i), "a-strong-passphrase");
    const save = screen.getByRole("button", { name: /Save destination/i });
    await waitFor(() => expect(save).toBeEnabled());
    await userEvent.click(save);
    // On success the form closes; the Add button returns.
    expect(await screen.findByRole("button", { name: /Add destination/i })).toBeInTheDocument();
  });

  it("prompts before deleting a backup destination", async () => {
    renderWithQuery(<BackupDestinationsPanel clusterId="local" />);
    await userEvent.click(await screen.findByRole("button", { name: /Delete default/i }));
    expect(await screen.findByText(/Delete backup destination\?/i)).toBeInTheDocument();
  });

  it("asks for an SSH key and known hosts for an sftp: URL and sends them", async () => {
    let body: unknown;
    server.use(http.post("/backup-destinations", async ({ request }) => {
      body = await request.json();
      return HttpResponse.json({ name: "nas", url: "sftp:backup@nas.lan:/srv", hasPassword: true, hasSSHKey: true });
    }));
    renderWithQuery(<BackupDestinationsPanel clusterId="local" />);
    await userEvent.click(await screen.findByRole("button", { name: /Add destination/i }));
    await userEvent.type(screen.getByLabelText("Name (DNS label)"), "nas");
    await userEvent.type(screen.getByLabelText("Restic URL"), "sftp:backup@nas.lan:/srv");
    await userEvent.type(screen.getByLabelText("Repository password"), "pw");
    const save = screen.getByRole("button", { name: /Save destination/i });
    expect(screen.getByText("SSH connection")).toBeInTheDocument();
    expect(save).toBeDisabled();
    await userEvent.type(screen.getByLabelText("Private key"), "-----BEGIN OPENSSH PRIVATE KEY-----");
    expect(save).toBeDisabled();
    await userEvent.type(screen.getByLabelText("Known hosts"), "nas.lan ssh-ed25519 AAAA");
    await waitFor(() => expect(save).toBeEnabled());
    await userEvent.click(save);
    await waitFor(() => expect(body).toEqual({
      name: "nas", url: "sftp:backup@nas.lan:/srv", password: "pw",
      sshPrivateKey: "-----BEGIN OPENSSH PRIVATE KEY-----", knownHosts: "nas.lan ssh-ed25519 AAAA",
    }));
  });

  it("hides the SSH fields and sends no SSH values for other URLs", async () => {
    let body: unknown;
    server.use(http.post("/backup-destinations", async ({ request }) => {
      body = await request.json();
      return HttpResponse.json({ name: "s3", url: "s3:host/bucket", hasPassword: true });
    }));
    renderWithQuery(<BackupDestinationsPanel clusterId="local" />);
    await userEvent.click(await screen.findByRole("button", { name: /Add destination/i }));
    await userEvent.type(screen.getByLabelText("Name (DNS label)"), "s3");
    await userEvent.type(screen.getByLabelText("Restic URL"), "s3:host/bucket");
    await userEvent.type(screen.getByLabelText("Repository password"), "pw");
    expect(screen.queryByText("SSH connection")).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: /Save destination/i }));
    await waitFor(() => expect(body).toEqual({ name: "s3", url: "s3:host/bucket", password: "pw" }));
  });

  it("shows S3 credential fields, needs both keys together and sends them", async () => {
    let body: unknown;
    server.use(http.post("/backup-destinations", async ({ request }) => {
      body = await request.json();
      return HttpResponse.json({ name: "minio", url: "s3:https://minio.lan:9000/b", hasPassword: true, hasCredentials: true });
    }));
    renderWithQuery(<BackupDestinationsPanel clusterId="local" />);
    await userEvent.click(await screen.findByRole("button", { name: /Add destination/i }));
    await userEvent.type(screen.getByLabelText("Name (DNS label)"), "minio");
    await userEvent.type(screen.getByLabelText("Restic URL"), "s3:https://minio.lan:9000/b");
    await userEvent.type(screen.getByLabelText("Repository password"), "pw");
    expect(screen.getByText("S3 credentials")).toBeInTheDocument();
    const save = screen.getByRole("button", { name: /Save destination/i });
    await userEvent.type(screen.getByLabelText("Access key ID"), "id");
    expect(save).toBeDisabled();
    await userEvent.type(screen.getByLabelText("Secret access key"), "secret");
    await waitFor(() => expect(save).toBeEnabled());
    await userEvent.click(save);
    await waitFor(() => expect(body).toEqual({
      name: "minio", url: "s3:https://minio.lan:9000/b", password: "pw",
      credentials: { AWS_ACCESS_KEY_ID: "id", AWS_SECRET_ACCESS_KEY: "secret" },
    }));
  });

  it("requires both B2 keys", async () => {
    renderWithQuery(<BackupDestinationsPanel clusterId="local" />);
    await userEvent.click(await screen.findByRole("button", { name: /Add destination/i }));
    await userEvent.type(screen.getByLabelText("Name (DNS label)"), "offsite");
    await userEvent.type(screen.getByLabelText("Restic URL"), "b2:bucket:/restic");
    await userEvent.type(screen.getByLabelText("Repository password"), "pw");
    const save = screen.getByRole("button", { name: /Save destination/i });
    expect(save).toBeDisabled();
    await userEvent.type(screen.getByLabelText("Key ID"), "id");
    expect(save).toBeDisabled();
    await userEvent.type(screen.getByLabelText("Application key"), "key");
    await waitFor(() => expect(save).toBeEnabled());
  });


});
