import { expect, it, vi } from "vitest";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { ServerMembers } from "./ServerMembers";
import { AcceptMemberInvitation } from "./AcceptMemberInvitation";

const target = {cluster:"west", namespace:"games", name:"match", uid:"match-1"};
const base = "/servers/match/access/members";
const caps = {view:true,invite:true,lookupAccounts:true,edit:false,remove:false,inviteAccounts:true,setupLinks:true,emailInvites:true};

const create = "Create account with Assigned servers only";

it.each(["known", "existing", "new", "manual"] as const)("confirms the reviewed %s member before issuing a setup link", async kind => {
  const user = userEvent.setup();
  const lookup = vi.fn();
  const preview = vi.fn();
  const save = vi.fn();
  const known = kind === "known";
  const manual = kind === "manual";
  const creating = kind === "new" || manual;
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
      return HttpResponse.json({uid:target.uid, preview:"receipt", decisions:[], ...(creating ? {account:{status:"new"}} : {})});
    }),
    http.post(base, async ({request}) => {
      save(await request.json());
      if (!creating) return new HttpResponse(null,{status:204});
      return HttpResponse.json({account: manual ? {userId:4,status:"manual",setupUrl:"https://panel.test/login#invite=secret"} : {userId:4,status:"emailed"}});
    }),
  );
  renderWithQuery(<ServerMembers target={target} />);
  await user.click(await screen.findByRole("button",{name:"Invite member"}));
  const name = screen.getByRole(known ? "combobox" : "textbox", {name:"Exact username"});
  await user.type(name, known ? "ale" : "new-player");
  const createAccount = screen.getByRole("checkbox", {name:create});
  expect(createAccount).not.toBeChecked();
  expect(screen.queryByLabelText("Invitation email (optional)")).toBeNull();
  expect(screen.queryByText(/Without an email address/)).toBeNull();
  if (known) {
    await screen.findByRole("option",{name:"alexander"});
    await user.keyboard("{ArrowDown}{Enter}");
    expect(name).toHaveValue("alexander");
    expect(screen.queryByRole("checkbox",{name:create})).toBeNull();
    expect(screen.queryByLabelText("Invitation email (optional)")).not.toBeInTheDocument();
    expect(lookup).toHaveBeenCalledWith("ale");
  } else if (creating) {
    await user.click(createAccount);
    expect(screen.getByText(/Without an email address/)).toBeVisible();
    if (!manual) await user.type(screen.getByRole("textbox",{name:"Invitation email (optional)"}),"player@example.test");
  }
  await user.click(screen.getByRole("radio",{name:"Custom permissions"}));
  await user.click(screen.getByRole("checkbox",{name:"View server"}));
  await user.click(screen.getByRole("button",{name:"Preview impact"}));
  const confirm = await screen.findByRole("button",{name:"Confirm change"});
  const assignment = {operation:"invite", roleIds:[], grants:[grant]};
  const reviewed = {
    ...assignment, ...(known ? {userId:4} : {subject:"new-player"}),
    ...(creating ? {newAccount:{role:"@assigned-servers-only", ...(manual ? {} : {email:"player@example.test"})}} : {}),
  };
  expect(preview).toHaveBeenCalledWith(reviewed);
  if (creating) expect(screen.getByText("Assigned servers only")).toBeVisible();
  else expect(screen.queryByText("Assigned servers only")).toBeNull();
  if (!known) {
    expect(lookup).not.toHaveBeenCalled();
    expect(screen.queryByText(/was emailed/)).not.toBeInTheDocument();
    expect(screen.queryByLabelText("Private setup link")).not.toBeInTheDocument();
  }
  expect(save).not.toHaveBeenCalled();
  await user.click(confirm);
  await waitFor(() => expect(save).toHaveBeenCalledWith({...reviewed, preview:"receipt"}));
  if (creating) {
    if (manual) expect(await screen.findByLabelText("Private setup link")).toHaveValue("https://panel.test/login#invite=secret");
    else expect(await screen.findByRole("status")).toHaveTextContent("was emailed");
    await user.click(screen.getByRole("button",{name:"Done"}));
    await screen.findByRole("button",{name:"Invite member"});
    expect(screen.queryByLabelText("Private setup link")).not.toBeInTheDocument();
  }
});

it("previews a pending new account and permits renewal after private setup becomes available", async () => {
  const user = userEvent.setup();
  const grant = {action:"server.view"};
  const member = {userId:4, username:"player", assignment:{roleIds:[], grants:[grant]}};
  const setupUrl = "https://panel.test/login#invite=after-enabling";
  const save = vi.fn();
  const issue = vi.fn();
  let enabled = false;
  server.use(
    http.get(base+"/options", () => HttpResponse.json({uid:target.uid, roles:[], grants:[grant], decisions:[],
      management:{...caps, setupLinks:enabled, emailInvites:false}})),
    http.get(base, () => HttpResponse.json(save.mock.calls.length ? [{...member, enrollment:enabled ? "manual" : undefined}] : [])),
    http.post(base+"/preview", () => HttpResponse.json({uid:target.uid, preview:"receipt", decisions:[], account:{status:"new"}})),
    http.post(base, async ({request}) => {
      save(await request.json());
      return HttpResponse.json({account:{status:"pending",userId:member.userId}});
    }),
    http.post(base+"/4/invitation", () => {
      issue();
      return HttpResponse.json({status:"manual", userId:member.userId, setupUrl});
    }),
  );
  const {client} = renderWithQuery(<ServerMembers target={target}/>);
  await user.click(await screen.findByRole("button",{name:"Invite member"}));
  await user.type(screen.getByRole("textbox",{name:"Exact username"}),member.username);
  await user.click(screen.getByRole("checkbox",{name:create}));
  expect(screen.queryByLabelText("Invitation email (optional)")).toBeNull();
  expect(screen.getByText(/No setup link will be sent/)).toBeVisible();
  await user.click(screen.getByRole("radio",{name:"Custom permissions"}));
  await user.click(screen.getByRole("checkbox",{name:"View server"}));
  await user.click(screen.getByRole("button",{name:"Preview impact"}));
  const confirm = await screen.findByRole("button",{name:"Confirm change"});
  expect(screen.getByText(/No setup link will be sent/)).toBeVisible();
  await user.click(confirm);
  expect(await screen.findByRole("status")).toHaveTextContent("The panel account is pending");
  expect(screen.queryByLabelText("Private setup link")).toBeNull();
  await user.click(screen.getByRole("button",{name:"Done"}));
  await screen.findByRole("button",{name:"Invite member"});
  expect(screen.getByText(member.username)).toBeVisible();
  expect(screen.queryByRole("button",{name:"Account setup"})).toBeNull();
  expect(issue).not.toHaveBeenCalled();
  enabled = true;
  await act(async () => { await client.invalidateQueries(); });
  await user.click(await screen.findByRole("button",{name:"Account setup"}));
  expect(await screen.findByText(/Review player’s current access/)).toBeVisible();
  expect(issue).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button",{name:"Create setup link"}));
  expect(await screen.findByLabelText("Private setup link")).toHaveValue(setupUrl);
  expect(issue).toHaveBeenCalledOnce();
  expect(save).toHaveBeenCalledExactlyOnceWith({
    operation:"invite", subject:member.username, newAccount:{role:"@assigned-servers-only"},
    ...member.assignment, preview:"receipt",
  });
});

it("clears account creation and delivery choices on username changes and authority loss", async () => {
  const user = userEvent.setup();
  let canCreate = true;
  const save = vi.fn();
  server.use(
    http.get(base+"/options", () => HttpResponse.json({uid:target.uid, roles:[], grants:[{action:"server.view"}], decisions:[],
      management:{...caps, inviteAccounts:canCreate, emailInvites:canCreate, setupLinks:canCreate}})),
    http.get(base, () => HttpResponse.json([])),
    http.post(base+"/preview", () => HttpResponse.json({uid:target.uid, preview:"receipt", decisions:[], account:{status:"new"}})),
    http.post(base, () => {save(); return new HttpResponse(null,{status:204});}),
  );
  const {client} = renderWithQuery(<ServerMembers target={target}/>);
  await user.click(await screen.findByRole("button",{name:"Invite member"}));
  const name = screen.getByRole("textbox",{name:"Exact username"});
  const createAccount = screen.getByRole("checkbox",{name:create});
  await user.type(name,"one");
  await user.click(createAccount);
  await user.type(screen.getByLabelText("Invitation email (optional)"),"one@example.test");
  await user.type(name,"-two");
  expect(createAccount).not.toBeChecked();
  expect(screen.queryByLabelText("Invitation email (optional)")).toBeNull();
  await user.click(createAccount);
  expect(screen.getByLabelText("Invitation email (optional)")).toHaveValue("");
  await user.click(screen.getByRole("radio",{name:"Custom permissions"}));
  await user.click(screen.getByRole("checkbox",{name:"View server"}));
  await user.click(screen.getByRole("button",{name:"Preview impact"}));
  await screen.findByRole("button",{name:"Confirm change"});
  canCreate = false;
  await client.invalidateQueries();
  await waitFor(() => expect(screen.queryByRole("button",{name:"Confirm change"})).toBeNull());
  expect(screen.queryByRole("checkbox",{name:create})).toBeNull();
  expect(screen.queryByLabelText("Invitation email (optional)")).toBeNull();
  expect(save).not.toHaveBeenCalled();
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

it.each(["account", "delivery", "url", "withdrawal"])("checks %s before showing a renewed member link", async kind => {
  let enrollment = kind === "delivery" ? "email" : "manual";
  server.use(
    http.get(base+"/options", () => HttpResponse.json({uid:target.uid, roles:[], grants:[], decisions:[], management:caps})),
    http.get(base, () => HttpResponse.json([{userId:4, username:"alex", assignment:{roleIds:["viewer"]}, enrollment}])),
    http.post(base+"/4/invitation", () => HttpResponse.json({
      userId:kind === "account" ? 5 : 4, status:"manual",
      setupUrl:kind === "url" ? "http://panel.test/login#invite=unsafe" : "https://panel.test/login#invite=secret",
    })),
  );
  const {client} = renderWithQuery(<ServerMembers target={target}/>);
  await userEvent.click(await screen.findByRole("button", {name:"Account setup"}));
  expect(await screen.findByText(/Review alex’s current access/)).toBeVisible();
  await userEvent.click(screen.getByRole("button", {name: enrollment === "email" ? "Resend invitation" : "Create setup link"}));
  if (kind === "withdrawal") {
    await screen.findByLabelText("Private setup link");
    enrollment = "email";
    await act(async () => { await client.invalidateQueries(); });
    await waitFor(() => expect(screen.queryByLabelText("Private setup link")).toBeNull());
  } else expect(await screen.findByRole("alert")).toBeVisible();
  expect(screen.queryByLabelText("Private setup link")).toBeNull();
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
  const password = screen.getByLabelText("New password");
  expect(password).not.toHaveAttribute("minlength");
  fireEvent.change(password, {target:{value:"é".repeat(5) + "x"}});
  expect(submit).toBeDisabled();
  fireEvent.change(password, {target:{value:"é".repeat(6)}});
  expect(submit).toBeEnabled();
  fireEvent.change(password, {target:{value:"é".repeat(512)}});
  expect(submit).toBeEnabled();
  fireEvent.change(password, {target:{value:"é".repeat(512) + "x"}});
  expect(submit).toBeDisabled();
  expect(screen.getByRole("alert")).toHaveTextContent("1,024");
  await user.clear(password);
  await user.type(screen.getByLabelText("New password"),"player-secret-passphrase");
  await user.click(submit);
  expect(await screen.findByRole("status")).toHaveTextContent("Your password is ready");
  expect(accept).toHaveBeenCalledWith({token:"opaque-token",password:"player-secret-passphrase"});
  expect(signIn).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button",{name:"Go to sign in"}));
  expect(signIn).toHaveBeenCalledOnce();
});
