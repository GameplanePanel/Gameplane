import { expect, it, vi } from "vitest";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { onlineManager } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { server } from "@/test/server";
import { makeClient, renderWithQuery } from "@/test/render";
import { SftpAccessDrawer } from "./SftpAccessDrawer";

it("withdraws key removal when refreshed metadata marks the target protected", async () => {
  const client = makeClient();
  const queryKey = ["users", 7, "sftp", "alex", "primary"];
  const createdAt = "2026-02-12T00:00:00Z";
  const metadata = {
    userId: 7, username: "alex", editable: true,
    keys: [{id:12,name:"workstation",type:"ssh-ed25519",fingerprint:"SHA256:visible",createdAt,lastUsedAt:null}],
    password: {length:24,createdAt,lastUsedAt:null},
  };
  const remove = vi.fn();
  server.use(http.delete("/users/7/sftp/keys/12", () => {
    remove();
    return new HttpResponse(null, {status:204});
  }));
  client.setQueryDefaults(queryKey, {staleTime:Infinity,gcTime:Infinity});
  client.setQueryData(queryKey, metadata);
  renderWithQuery(
    <SftpAccessDrawer authority="primary" userId={7} username="alex" canRemoveKey canRevokePassword={false} onClose={()=>{}}/>,
    {client},
  );
  const drawer = within(await screen.findByRole("dialog"));
  expect(drawer.getByText("SHA256:visible")).toBeVisible();
  const keyButton = drawer.getByRole("button",{name:"Remove"});
  expect(keyButton).toBeEnabled();
  expect(drawer.queryByRole("button",{name:"Revoke"})).toBeNull();

  act(()=>{client.setQueryData(queryKey, {...metadata,editable:false});});
  await waitFor(()=>expect(drawer.queryByRole("button",{name:"Remove"})).toBeNull());
  fireEvent.click(keyButton);
  expect(remove).not.toHaveBeenCalled();
  expect(drawer.getByText("SHA256:visible")).toBeVisible();

  act(()=>{client.setQueryData(queryKey, metadata);});
  expect(await drawer.findByRole("button",{name:"Remove"})).toBeEnabled();
  expect(drawer.queryByRole("button",{name:"Revoke"})).toBeNull();
});

it("removes an authorized SFTP key and reloads the remaining credentials",async()=>{
  const user=userEvent.setup(), removed=vi.fn();
  const createdAt="2026-02-12T00:00:00Z";
  const key={id:12,name:"laptop",type:"ssh-ed25519",fingerprint:"SHA256:laptop",createdAt,lastUsedAt:null};
  const get=vi.fn();
  let hasKey=true;
  server.use(
    http.get("/users/7/sftp",()=>{
      get();
      return HttpResponse.json({userId:7,username:"alex",editable:true,keys:hasKey?[key]:[],
        password:{length:24,createdAt,lastUsedAt:null}});
    }),
    http.delete("/users/7/sftp/keys/12",()=>{
      removed();hasKey=false;
      return new HttpResponse(null,{status:204});
    }),
  );
  renderWithQuery(<SftpAccessDrawer authority="primary" userId={7} username="alex" canRemoveKey canRevokePassword={false} onClose={()=>{}}/>);
  const drawer=within(await screen.findByRole("dialog"));
  await drawer.findByText("SHA256:laptop");
  expect(drawer.queryByRole("button",{name:"Revoke"})).toBeNull();
  await user.click(drawer.getByRole("button",{name:"Remove"}));
  await drawer.findByText("No SSH keys.");
  await waitFor(() => expect(drawer.getByRole("button", { name: "Done" })).toHaveFocus());
  expect(removed).toHaveBeenCalledOnce();
  expect(get.mock.calls.length).toBeGreaterThan(1);
  expect(drawer.queryByText("SHA256:laptop")).toBeNull();
  expect(drawer.queryByRole("button",{name:"Revoke"})).toBeNull();
});

it("keeps the credential drawer open through revocation and the metadata refresh", async () => {
  const user = userEvent.setup();
  const onClose = vi.fn(), revoked = vi.fn(), read = vi.fn();
  const createdAt = "2026-02-12T00:00:00Z";
  const key = { id: 13, name: "desk", type: "ssh-ed25519", fingerprint: "SHA256:desk", createdAt };
  let finish!: () => void;
  const refreshing = new Promise<void>(resolve => { finish = resolve; });
  server.use(
    http.get("/users/7/sftp", async () => {
      read();
      const updated = revoked.mock.calls.length > 0;
      if (updated) await refreshing;
      return HttpResponse.json({
        userId: 7, username: "alex", editable: true, keys: [key],
        password: updated ? null : { length: 24, createdAt, lastUsedAt: null },
      });
    }),
    http.delete("/users/7/sftp/password", () => {
      revoked();
      return new HttpResponse(null, { status: 204 });
    }),
  );
  renderWithQuery(<SftpAccessDrawer authority="primary" userId={7} username="alex" canRemoveKey canRevokePassword onClose={onClose} />);
  const drawer = within(screen.getByRole("dialog", { name: /SFTP access.*alex/ }));
  const revoke = await drawer.findByRole("button", { name: "Revoke" });
  const remove = drawer.getByRole("button", { name: "Remove" });
  const done = drawer.getByRole("button", { name: "Done" });
  try {
    await user.click(revoke);
    await waitFor(() => expect(read).toHaveBeenCalledTimes(2));
    await waitFor(() => expect(drawer.getByRole("heading", { name: /SFTP access.*alex/ })).toHaveFocus());
    expect(revoke).toBeDisabled();
    expect(remove).toBeDisabled();
    expect(done).toBeDisabled();
    await user.keyboard("{Escape}");
    expect(onClose).not.toHaveBeenCalled();
    expect(revoked).toHaveBeenCalledOnce();
  } finally {
    finish();
  }
  await waitFor(() => {
    expect(drawer.getByText("Not set.")).toBeVisible();
    expect(drawer.queryByRole("button", { name: "Revoke" })).toBeNull();
    expect(remove).toBeEnabled();
    expect(done).toBeEnabled();
    expect(done).toHaveFocus();
  });
  expect(onClose).not.toHaveBeenCalled();
  await user.keyboard("{Escape}");
  await waitFor(() => expect(onClose).toHaveBeenCalledOnce());
});

it("separates cached editability across operators and still supports ID-only lookups", async () => {
  const client = makeClient();
  client.setDefaultOptions({ queries: { staleTime: Infinity } });
  let editable = true;
  const read = vi.fn();
  server.use(http.get("/users/7/sftp", () => {
    read();
    return HttpResponse.json({
      userId: 7, username: "alex", editable, keys: [],
      password: { length: 24, createdAt: "2026-02-12T00:00:00Z", lastUsedAt: null },
    });
  }));
  const open = (authority: string) => renderWithQuery(
    <SftpAccessDrawer authority={authority} userId={7} username="#7" canRevokePassword onClose={() => {}} />,
    { client },
  );
  const first = open("primary");
  expect(await screen.findByRole("button", { name: "Revoke" })).toBeEnabled();
  first.unmount();
  editable = false;
  open("help-desk");
  expect(screen.queryByRole("button", { name: "Revoke" })).toBeNull();
  expect(await screen.findByText(/Set · Created/)).toBeVisible();
  expect(read).toHaveBeenCalledTimes(2);
  expect(screen.queryByRole("button", { name: "Revoke" })).toBeNull();
});

it.each(["before", "during"])("never queues a revocation if connectivity drops %s the write", async stage => {
  const wasOnline = onlineManager.isOnline();
  const user = userEvent.setup();
  const revoke = vi.fn(), read = vi.fn();
  server.use(
    http.get("/users/7/sftp", () => {
      read();
      if (!onlineManager.isOnline()) return HttpResponse.error();
      return HttpResponse.json({
        userId: 7, username: "alex", editable: revoke.mock.calls.length === 0, keys: [],
        password: { length: 24, createdAt: "2026-02-12T00:00:00Z", lastUsedAt: null },
      });
    }),
    http.delete("/users/7/sftp/password", () => {
      revoke();
      if (stage === "during") onlineManager.setOnline(false);
      return new HttpResponse(null, { status: 204 });
    }),
  );
  try {
    renderWithQuery(
      <SftpAccessDrawer authority="primary" userId={7} username="alex" canRevokePassword onClose={() => {}} />,
    );
    const drawer = within(screen.getByRole("dialog"));
    const button = await drawer.findByRole("button", { name: "Revoke" });
    if (stage === "before") act(() => onlineManager.setOnline(false));
    await user.click(button);
    expect(await drawer.findByRole("alert")).toBeVisible();
    await waitFor(() => expect(drawer.getByRole("button", { name: "Done" })).toHaveFocus());
    expect(read).toHaveBeenCalledTimes(2);
    expect(revoke).toHaveBeenCalledOnce();
    expect(drawer.queryByRole("button", { name: "Revoke" })).toBeNull();
    act(() => onlineManager.setOnline(true));
    expect(await drawer.findByText(/Set · Created/)).toBeVisible();
    expect(drawer.queryByRole("alert")).toBeNull();
    expect(drawer.queryByRole("button", { name: "Revoke" })).toBeNull();
    expect(read).toHaveBeenCalledTimes(3);
    expect(revoke).toHaveBeenCalledOnce();
  } finally {
    act(() => onlineManager.setOnline(wasOnline));
  }
});
