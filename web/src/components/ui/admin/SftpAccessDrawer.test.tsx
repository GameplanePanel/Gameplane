import { expect, it, vi } from "vitest";
import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { SftpAccessDrawer } from "./SftpAccessDrawer";

it("refreshes protected-target status before offering credential removal and keeps permitted metadata visible",async()=>{
  const user=userEvent.setup(), removed=vi.fn();
  let editable=true, hasKey=true;
  const createdAt="2026-02-12T00:00:00Z";
  server.use(
    http.get("/users/7/sftp",()=>HttpResponse.json({userId:7,username:"alex",editable,
      keys:hasKey?[{id:12,name:"workstation",type:"ssh-ed25519",fingerprint:"SHA256:visible",createdAt,lastUsedAt:null}]:[],
      password:{length:24,createdAt,lastUsedAt:null},
    })),
    http.delete("/users/7/sftp/keys/12",()=>{removed();hasKey=false;return new HttpResponse(null,{status:204});}),
  );
  const {client}=renderWithQuery(<SftpAccessDrawer userId={7} username="alex" canRemoveKey canRevokePassword={false} onClose={()=>{}}/>);
  expect(await screen.findByText("SHA256:visible")).toBeVisible();
  expect(screen.getByRole("button",{name:"Remove"})).toBeEnabled();
  expect(screen.getByRole("button",{name:"Revoke"})).toBeDisabled();
  editable=false;
  await act(async()=>{await client.invalidateQueries({queryKey:["users",7,"sftp"]});});
  await waitFor(()=>expect(screen.getByRole("button",{name:"Remove"})).toBeDisabled());
  await user.click(screen.getByRole("button",{name:"Remove"}));
  expect(removed).not.toHaveBeenCalled();
  expect(screen.getByText("SHA256:visible")).toBeVisible();
  editable=true;
  await act(async()=>{await client.invalidateQueries({queryKey:["users",7,"sftp"]});});
  await waitFor(()=>expect(screen.getByRole("button",{name:"Remove"})).toBeEnabled());
  await user.click(screen.getByRole("button",{name:"Remove"}));
  await screen.findByText("No SSH keys.");
  expect(removed).toHaveBeenCalledOnce();
  expect(screen.getByRole("button",{name:"Revoke"})).toBeDisabled();
});
