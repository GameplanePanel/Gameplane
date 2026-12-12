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
const caps = {view:true,invite:true,lookupAccounts:true,edit:false,remove:false,inviteAccounts:true,setupLinks:true,emailInvites:true};

it.each(["known", "new", "manual"] as const)("confirms the reviewed %s member before issuing a setup link", async kind => {
  const user = userEvent.setup();
  const lookup = vi.fn();
  const preview = vi.fn();
  const save = vi.fn();
  const known = kind === "known";
  const manual = kind === "manual";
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
      return HttpResponse.json({uid:target.uid, preview:"receipt", decisions:[], ...(known?{}:{account:{status:"new"}})});
    }),
    http.post(base, async ({request}) => {
      save(await request.json());
      if (known) return new HttpResponse(null,{status:204});
      return HttpResponse.json({account: manual ? {userId:4,status:"manual",setupUrl:"https://panel.test/#invite=secret"} : {userId:4,status:"emailed"}});
    }),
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
  } else if (!manual) {
    await user.type(screen.getByRole("textbox",{name:"Invitation email (optional)"}),"player@example.test");
  }
  await user.click(screen.getByRole("radio",{name:"Custom permissions"}));
  await user.click(screen.getByRole("checkbox",{name:"View server"}));
  await user.click(screen.getByRole("button",{name:"Preview impact"}));
  const confirm = await screen.findByRole("button",{name:"Confirm change"});
  const assignment = {operation:"invite", roleIds:[], grants:[grant]};
  const reviewed = {...assignment,...(known?{userId:4}:{subject:"new-player",newAccount:manual?{}:{email:"player@example.test"}})};
  expect(preview).toHaveBeenCalledWith(reviewed);
  if (!known) {
    expect(lookup).not.toHaveBeenCalled();
    expect(screen.queryByText(/was emailed/)).not.toBeInTheDocument();
    expect(screen.queryByLabelText("Private setup link")).not.toBeInTheDocument();
  }
  expect(save).not.toHaveBeenCalled();
  await user.click(confirm);
  await waitFor(() => expect(save).toHaveBeenCalledWith({...reviewed, preview:"receipt"}));
  if (!known) {
    if (manual) expect(await screen.findByLabelText("Private setup link")).toHaveValue("https://panel.test/#invite=secret");
    else expect(await screen.findByRole("status")).toHaveTextContent("was emailed");
    await user.click(screen.getByRole("button",{name:"Done"}));
    await screen.findByRole("button",{name:"Invite member"});
    expect(screen.queryByLabelText("Private setup link")).not.toBeInTheDocument();
  }
});

it("requires account lookup before displaying an invitation editor", async () => {
  server.use(
    http.get(base+"/options", () => HttpResponse.json({uid:target.uid, roles:[],grants:[],decisions:[],management:{...caps,lookupAccounts:false}})),
    http.get(base, () => HttpResponse.json([])),
  );
  renderWithQuery(<ServerMembers target={target}/>);
  await screen.findByRole("region",{name:"Direct memberships"});
  expect(screen.queryByRole("button",{name:"Invite member"})).toBeNull();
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
