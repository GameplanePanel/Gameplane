import { expect, it, vi } from "vitest";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { ServerMembers } from "./ServerMembers";
import { AcceptMemberInvitation } from "./AcceptMemberInvitation";

const target = {cluster:"west", namespace:"games", name:"match", uid:"match-1"};
const base = "/servers/match/access/members";
const caps = {view:true,invite:true,edit:false,remove:false,inviteAccounts:true,setupLinks:true,emailInvites:true};

it.each(["known", "new"] as const)("previews the %s member and confirms by immutable account ID", async kind => {
  const user = userEvent.setup();
  const lookup = vi.fn();
  const preview = vi.fn();
  const save = vi.fn();
  const known = kind === "known";
  const grant = {action:"server.view"};
  server.use(
    http.get(base+"/options", () => HttpResponse.json({uid:target.uid, roles:[],grants:[grant],decisions:[],management:{...caps,listAccounts:known}})),
    http.get(base, () => HttpResponse.json([])),
    http.get("/users", ({request}) => {
      lookup(new URL(request.url).searchParams.get("usernamePrefix"));
      return HttpResponse.json([{id:4,username:"alexander"}]);
    }),
    http.post(base+"/preview", async ({request}) => {
      expect(request.headers.get("X-Gameplane-Server-UID")).toBe(target.uid);
      preview(await request.json());
      return HttpResponse.json({uid:target.uid, preview:"receipt", decisions:[], ...(known?{}:{account:{userId:4,status:"emailed"}})});
    }),
    http.post(base, async ({request}) => {save(await request.json());return new HttpResponse(null,{status:204});}),
  );
  renderWithQuery(<ServerMembers target={target} />);
  await user.click(await screen.findByRole("button",{name:"Invite member"}));
  const name = screen.getByRole(known ? "combobox" : "textbox", {name:"Exact username"});
  await user.type(name, known ? "ale" : "new-player");
  if (known) {
    await screen.findByRole("option",{name:"alexander"});
    await user.keyboard("{ArrowDown}{Enter}");
    expect(name).toHaveValue("alexander");
    expect(screen.queryByLabelText("Invitation email (optional)")).not.toBeInTheDocument();
    expect(lookup).toHaveBeenCalledWith("ale");
  } else {
    await user.type(screen.getByRole("textbox",{name:"Invitation email (optional)"}),"player@example.test");
  }
  await user.click(screen.getByRole("radio",{name:"Custom permissions"}));
  await user.click(screen.getByRole("checkbox",{name:"View server"}));
  await user.click(screen.getByRole("button",{name:"Preview impact"}));
  const confirm = await screen.findByRole("button",{name:"Confirm change"});
  const assignment = {operation:"invite", roleIds:[], grants:[grant]};
  expect(preview).toHaveBeenCalledWith({...assignment,...(known?{userId:4}:{subject:"new-player",newAccount:{email:"player@example.test"}})});
  if (!known) {
    expect(lookup).not.toHaveBeenCalled();
    expect(screen.getByRole("status")).toHaveTextContent("was emailed");
    expect(screen.queryByLabelText("Private setup link")).not.toBeInTheDocument();
  }
  expect(save).not.toHaveBeenCalled();
  await user.click(confirm);
  await waitFor(() => expect(save).toHaveBeenCalledWith({...assignment, userId:4, preview:"receipt"}));
});

it("sets a first password without opening a session or making a server assignment", async () => {
  const user = userEvent.setup();
  const accept = vi.fn();
  const signIn = vi.fn();
  server.use(http.post("/auth/accept-invitation", async ({request}) => {
    accept(await request.json());
    return new HttpResponse(null,{status:204});
  }));
  renderWithQuery(<AcceptMemberInvitation token="opaque-token" onSignIn={signIn} />);
  const submit=screen.getByRole("button",{name:"Set password"});
  expect(submit).toBeDisabled();
  await user.type(screen.getByLabelText("New password"),"player-secret-passphrase");
  await user.click(submit);
  expect(await screen.findByRole("status")).toHaveTextContent("Your password is ready");
  expect(accept).toHaveBeenCalledWith({token:"opaque-token",password:"player-secret-passphrase"});
  expect(signIn).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button",{name:"Go to sign in"}));
  expect(signIn).toHaveBeenCalledOnce();
});
