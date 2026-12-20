import type { ReactNode } from "react";
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { expect, it, vi } from "vitest";
import { renderWithQuery } from "@/test/render";
import { server } from "@/test/server";
import { PersonAccess } from "./PersonAccess";
import type { PersonProfileData } from "./PersonProfile";

const profile: PersonProfileData = {
  id: 39, username: "casey", displayName: "Casey Park", givenName: "Casey", familyName: "Park",
  email: "casey@example.test", suspended: false, providers: [{kind: "oidc", label: "Homelab"}, {kind: "local"}],
  createdAt: "2025-01-01T14:00:00Z", lastSignInAt: "2025-02-06T09:00:00Z", activeSessions: 2,
};

it.each([false,true])("opens only this person's pending server review with blank choices even for a current member (%s)", async existing => {
  const user = userEvent.setup();
  const item = {id:"former",source:"collaborator",subjectId:39,cluster:"west",registrationUid:"registered",namespace:"games",
    namespaceUid:"namespace",server:"match",serverUid:"original",currentServers:1,futureServers:false,unknown:false};
  const access = "/servers/match/access/members";
  let pending = true, currentRole = "reader";
  const preview = vi.fn();
  const outside = vi.fn();
  server.use(
    http.get("/access/people/39", () => HttpResponse.json({
      primary:{role:"viewer", source:"manual"}, memberships:[], bindings:[],
      review:pending ? [item,{...item,id:"other",server:"unrelated",subjectId:41}] : [],
    })),
    http.get("/access/review", () => {outside(); return new HttpResponse(null,{status:403});}),
    http.get(access+"/options", () => HttpResponse.json({
      uid:item.serverUid,roles:[{id:"reader",name:"Reader"}],grants:[],decisions:[],
      management:{view:true,invite:true,lookupAccounts:true,edit:true,remove:true},
    })),
    http.get(access, () => HttpResponse.json(existing ? [{userId:39,username:"casey",editable:true,assignment:{roleIds:[currentRole]}}] : [])),
    http.post(access+"/preview", async ({request}) => {
      preview(request.headers.get("X-Gameplane-Server-UID"),await request.json());
      return HttpResponse.json({uid:item.serverUid,preview:"receipt",decisions:[]});
    }),
  );
  const {client} = renderWithQuery(<PersonAccess id={39} onClose={vi.fn()}/>);
  await user.click(await screen.findByRole("button",{name:"Review assignments"}));
  expect(screen.queryByText(/unrelated/)).toBeNull();
  await user.click(screen.getByRole("button",{name:"Review target"}));
  const review = await screen.findByRole("button",{name:"Preview impact"});
  expect(review).toBeDisabled();
  expect(screen.getByRole("radio",{name:"Named roles"})).not.toBeChecked();
  expect(screen.queryByLabelText("Exact username")).toBeNull();
  await user.click(screen.getByRole("radio",{name:"Named roles"}));
  await user.click(screen.getByRole("checkbox",{name:"Reader"}));
  await user.click(review);
  await screen.findByRole("button",{name:"Confirm change"});
  expect(preview).toHaveBeenCalledWith(item.serverUid,{
    userId:39,reviewId:item.id,operation:existing ? "edit" : "invite",roleIds:["reader"],grants:[],
  });
  expect(outside).not.toHaveBeenCalled();
  if (existing) {
    const refresh = () => act(async () => {
      await client.invalidateQueries({ queryKey: ["resource","west","games","match","original","members"] });
    });
    await refresh();
    expect(screen.getByRole("button", { name: "Confirm change" })).toBeEnabled();
    currentRole = "operator";
    await refresh();
    expect(await screen.findByRole("button", { name: "Preview impact" })).toBeDisabled();
    expect(screen.queryByRole("button", { name: "Confirm change" })).toBeNull();
    expect(screen.getByRole("radio", { name: "Named roles" })).not.toBeChecked();
  }
  pending = false;
  await act(async () => { await client.invalidateQueries({queryKey:["access","people",39]}); });
  await waitFor(() => expect(screen.queryByRole("button",{name:"Confirm change"})).toBeNull());
  await waitFor(() => expect(screen.queryByRole("button",{name:"Review assignments"})).toBeNull());
});

it("never offers revocation for a legacy remote binding outside the workload editor", async () => {
  server.use(http.get("/access/people/39", () => HttpResponse.json({
    primary: {role:"viewer", source:"manual"}, memberships:[],
    bindings:[{cluster:"west", namespace:"games", roleName:"legacy-remote", kind:"legacy"}],
  })));
  renderWithQuery(<PersonAccess id={39} name="Casey" onClose={vi.fn()} />);
  expect(await screen.findByRole("heading", {name:"Cluster / namespace access"})).toBeVisible();
  expect(screen.queryByRole("button", {name:"Remove"})).not.toBeInTheDocument();
});

it("shows the person's identity, linked providers and recorded activity above their access", async () => {
  server.use(http.get("/access/people/39", () => HttpResponse.json({
    profile, primary: {role: "viewer", source: "manual"}, bindings: [], memberships: [],
  })));
  renderWithQuery(<PersonAccess id={39} onClose={() => {}} />);
  const card = within(await screen.findByRole("region", {name: "Account profile"}));
  expect(card.getByRole("heading", {name: "Casey Park"})).toBeVisible();
  for (const value of ["@casey", "CP", "Casey", "Park", "casey@example.test", "Active"]) {
    expect(card.getByText(value)).toBeVisible();
  }
  expect(card.getByText(/Homelab \(OIDC\).*Local password/)).toBeVisible();
  const stats = within(screen.getByRole("region", {name: "Account activity"}));
  expect(stats.getByText("2")).toBeVisible();
  for (const timestamp of [profile.createdAt, profile.lastSignInAt]) {
    expect(document.querySelector(`time[datetime="${timestamp}"]`)).toBeVisible();
  }
});

it("shows an unconfigured account without guessing names or past sign-in activity", async () => {
  server.use(http.get("/access/people/39", () => HttpResponse.json({
    profile: {id: 39, username: "invitee", displayName: "Game Host", suspended: false, providers: [],
      createdAt: profile.createdAt, activeSessions: 0}, primary: {role: "viewer", source: "manual"}, bindings: [], memberships: [],
  })));
  renderWithQuery(<PersonAccess id={39} onClose={() => {}} />);
  const card = within(await screen.findByRole("region", {name: "Account profile"}));
  expect(card.getByText("GH")).toBeVisible();
  expect(card.getByText("Pending")).toBeVisible();
  expect(card.getByText("Awaiting setup")).toBeVisible();
  expect(card.getByText("Not provided")).toBeVisible();
  expect(card.queryByText("First name")).toBeNull();
  expect(card.queryByText("Last name")).toBeNull();
  expect(screen.getByText("No recorded sign-in")).toBeVisible();
});

it.each([false, true])("changes one exact role on the person view (inactive %s)", async stale => {
  const scope = {cluster:"west", namespace:"games", registrationUid:"reg-west", namespaceUid:"games"};
  const prior = stale ? {...scope, namespaceUid:"old-games"} : scope;
  const previous = {name:"previous",permissions:[],serverRoles:[],assignable:!stale};
  const next = {...previous,name:"new",assignable:true};
  const preview = vi.fn(), saved = vi.fn(), reads = vi.fn();
  server.use(
    http.get("/access/people/39", () => HttpResponse.json({
      profile, primary:{role:"viewer",source:"manual"}, memberships:[],
      bindings:[
        {...prior, kind:"workload",roleName:"previous",active:!stale,revocable:!stale,rebindable:stale},
        {...scope, kind:"workload",roleName:"existing",active:true,revocable:false},
      ],
    })),
    http.get("/scope-roles", ({request}) => {
      const q = new URL(request.url).searchParams;
      reads(q.get("cluster"),q.get("namespace"));
      return HttpResponse.json([previous,next,{...next,name:"existing"}]);
    }),
    http.post("/users/39/bindings/preview", async ({request}) => {
      preview(await request.json());
      return HttpResponse.json({subjectId:39, scope, priorScope:prior, remove:previous, add:next, preview:"replacement"});
    }),
    http.post("/users/39/bindings", async ({request}) => {
      saved(await request.json());
      return new HttpResponse(null, {status:201});
    }),
  );
  const user = userEvent.setup();
  renderWithQuery(<PersonAccess id={39} onClose={vi.fn()}/>);
  const button = await screen.findByRole("button",{name:stale ? "Rebind" : "Change role"});
  expect(reads).toHaveBeenCalledExactlyOnceWith("west","games");
  expect(within(screen.getByRole("listitem",{name:"existing"})).queryByRole("button")).toBeNull();
  if (stale) {
    expect(screen.getByText("Inactive")).toBeVisible();
    expect(screen.queryByRole("button",{name:"Remove"})).toBeNull();
  }
  await user.click(button);
  const review = screen.getByRole("button",{name:"Preview impact"});
  expect(review).toBeDisabled();
  await user.click(screen.getByRole("button",{name:/Role name/}));
  await user.click(await screen.findByRole("option",{name:"new"}));
  await user.click(review);
  const confirm = await screen.findByRole("button",{name:"Confirm change"});
  const change = {operation:"assign", kind:"workload",roleName:"new",replaceRole:"previous",cluster:"west",namespace:"games",
    ...(stale ? {rebind:true} : {})};
  expect(preview).toHaveBeenCalledExactlyOnceWith(change);
  expect(saved).not.toHaveBeenCalled();
  await user.click(confirm);
  await waitFor(() => expect(saved).toHaveBeenCalledExactlyOnceWith({...change,preview:"replacement"}));
});

it("keeps an unchanged person review, discards a replaced binding and hides cached details after access is revoked", async () => {
  const scope = {
    cluster: "west",
    namespace: "games",
    registrationUid: "registration",
    namespaceUid: "original",
  };
  let denied = false,
    namespaceUid = scope.namespaceUid;
  server.use(
    http.get("/scope-roles", () => HttpResponse.json([])),
    http.get("/access/people/39", () =>
      denied
        ? new HttpResponse(null, { status: 403 })
        : HttpResponse.json({
            profile,
            primary: { role: "viewer", source: "manual" },
            bindings: [{ ...scope, namespaceUid, active:true, revocable:true, kind: "workload", roleName: "match-lead" }],
            memberships: [],
          }),
    ),
    http.post("/users/39/bindings/preview", () =>
      HttpResponse.json({
        subjectId:39, scope: { ...scope, namespaceUid }, priorScope:{...scope,namespaceUid},
        preview: "reviewed",
        remove: { name: "match-lead", permissions: [], serverRoles: [] },
        targets: [],
      }),
    ),
  );
  const { client } = renderWithQuery(<PersonAccess id={39} name="Alex" onClose={() => {}} />);
  const refresh = async () => {
    await act(async () => {
      await client.invalidateQueries({ queryKey: ["access", "people", 39] });
    });
  };
  const user = userEvent.setup();
  async function open() {
    await user.click(await screen.findByRole("button", { name: "Remove" }));
    await user.click(screen.getByRole("button", { name: "Preview impact" }));
    expect(await screen.findByRole("button", { name: "Confirm change" })).toBeEnabled();
  }
  await open();
  await refresh();
  expect(screen.getByRole("button", { name: "Confirm change" })).toBeEnabled();
  namespaceUid = "replacement";
  await refresh();
  await user.click(await screen.findByText("Scope identity"));
  expect(await screen.findByText(/registration.*replacement/)).toBeVisible();
  expect(screen.queryByRole("button", { name: "Confirm change" })).toBeNull();
  await open();
  denied = true;
  await refresh();
  expect(await screen.findByRole("alert")).toBeVisible();
  expect(screen.queryByRole("region", {name: "Account profile"})).toBeNull();
  expect(screen.queryByText(profile.email!)).toBeNull();
  expect(screen.queryByRole("button", { name: "Confirm change" })).toBeNull();
  expect(screen.queryByRole("listitem", { name: "match-lead" })).toBeNull();
});

vi.mock("@tanstack/react-router", async (original) => ({
  ...(await original<typeof import("@tanstack/react-router")>()),
  Link: ({ children, search, "aria-label": label }: { children: ReactNode; search: Record<string, string>; "aria-label"?: string }) => (
    <a aria-label={label} href={"?" + new URLSearchParams(search)}>{children}</a>
  ),
}));

it("disambiguates matching role names on the person's servers", async () => {
  const serverRow = (role:string) => ({
    cluster:"west", namespace:"games", server:role, serverUid:"uid-" + role, assignment:{roleIds:[role], grants:[]},
  });
  server.use(http.get("/access/people/39", () => HttpResponse.json({
    primary:{role:"viewer", source:"manual"}, bindings:[], roleNames:{"local-a":"Operator","local-b":"Operator"},
    memberships:[serverRow("local-a"), serverRow("local-b")],
  })));
  renderWithQuery(<PersonAccess id={39} name="Alex" onClose={vi.fn()} />);
  for (const id of ["local-a", "local-b"]) {
    expect(await screen.findByRole("listitem", {name:id})).toHaveTextContent("Operator · " + id);
  }
});

it("removes a workload assignment from the person view while preserving panel and direct access", async () => {
  const user = userEvent.setup();
  const close = vi.fn();
  const scope = {cluster: "west", namespace: "games", registrationUid: "reg-1", namespaceUid: "ns-2"};
  const binding = {...scope, active:true, revocable:true, kind: "workload", roleName: "match-lead"};
  const direct = {...scope, server: "survival", serverUid: "uid-3",
    assignment: {roleIds: ["operator"], grants: [{action: "files.read", selectors: [{path: "logs", mode: "subtree"}]}]}};
  let removed = false;
  server.use(
    http.get("/scope-roles", () => HttpResponse.json([])),
    http.get("/access/people/39", () => HttpResponse.json({primary: {role: "viewer", source: "sso"},
      bindings: removed ? [] : [binding], memberships: [direct]})),
    http.post("/users/39/bindings/preview", async ({request}) => {
      expect(await request.json()).toEqual({cluster: "west", namespace: "games", roleName: "match-lead", kind: "workload", operation: "revoke"});
      return HttpResponse.json({subjectId:39,scope, priorScope:scope, preview: "remove-exact", remove: {name: "match-lead", permissions: ["audit:scopedRead"], serverRoles: []},
        targets: [], future: true, partial: false});
    }),
    http.delete("/users/39/bindings/match-lead/games", ({request}) => {
      const parameters = new URL(request.url).searchParams;
      expect([...parameters.entries()].sort()).toEqual([["cluster", "west"], ["kind", "workload"], ["preview", "remove-exact"]]);
      removed = true;
      return new HttpResponse(null, {status: 204});
    }),
  );
  renderWithQuery(<PersonAccess id={39} name="Alex" onClose={close} />);
  expect(await screen.findByRole("heading", {name: "Panel access"})).toBeInTheDocument();
  expect(screen.getByText("viewer")).toBeInTheDocument();
  expect(screen.getByText("Assigned by single sign-on")).toBeInTheDocument();
  expect(screen.getByRole("heading", {name: "Cluster / namespace access"})).toBeInTheDocument();
  expect(screen.getByRole("heading", {name: "Server access"})).toBeInTheDocument();
  const directLink = () => screen.getByRole("link", {name: /west.*games.*survival/});
  expect(directLink()).toHaveAttribute("href", expect.stringContaining("uid=uid-3"));
  const remove = () => within(screen.getByRole("listitem", {name: "match-lead"})).getByRole("button", {name: "Remove"});
  await user.click(await screen.findByRole("button", {name: "Remove"}));
  await user.click(screen.getByRole("button", {name: "Cancel"}));
  await user.click(remove());
  await user.click(screen.getByRole("button", {name: "Preview impact"}));
  expect(await screen.findByText(/reg-1.*ns-2/)).toBeInTheDocument();
  expect(removed).toBe(false);
  await user.click(screen.getByRole("button", {name: "Confirm change"}));
  await waitFor(() => expect(screen.getByRole("heading", {name: "Server access"})).toBeInTheDocument());
  expect(screen.queryByRole("listitem", {name: "match-lead"})).toBeNull();
  expect(directLink()).toBeInTheDocument();
  await user.click(screen.getByText("Custom permissions"));
  expect(await screen.findByText(/Read files.*logs.*subtree/)).toBeVisible();
  await user.click(screen.getByRole("button", {name: "Back to users"}));
  expect(close).toHaveBeenCalledOnce();
});

it.each(["people", "roles"])("retains a role choice during a %s outage only for the same binding UID", async source => {
  let unavailable = false, namespaceUid = "games-1";
  const next = {name:"next", permissions:[], serverRoles:[], assignable:true};
  const actor = {cluster:"west", namespace:"games", registrationUid:"reg-west", userId:39, kind:"workload",
    roleName:"on-call", active:true, revocable:true};
  server.use(
    http.get("/access/people/39", () => source === "people" && unavailable ? new HttpResponse("Offline", {status:503})
      : HttpResponse.json({profile, primary:{role:"viewer",source:"manual"}, memberships:[], bindings:[{...actor, namespaceUid}]})),
    http.get("/scope-roles", () => source === "roles" && unavailable ? new HttpResponse("Offline", {status:503})
      : HttpResponse.json([next])),
  );
  const user = userEvent.setup();
  const {client} = renderWithQuery(<PersonAccess id={39} onClose={vi.fn()}/>);
  const refresh = () => act(async () => {await client.invalidateQueries({queryKey: ["access"]});});
  await user.click(await screen.findByRole("button", {name: "Change role"}));
  await user.click(screen.getByRole("button", {name: /Role name/}));
  await user.click(await screen.findByRole("option", {name: next.name}));
  const outage = async () => {
    unavailable = true;
    await refresh();
    await screen.findByRole("alert");
    expect(screen.queryByText(/on-call/)).toBeNull();
    expect(screen.queryByRole("button", {name: /Preview impact|Confirm change/})).toBeNull();
    unavailable = false;
  };
  await outage();
  await user.click(screen.getByRole("button", {name: "Retry"}));
  expect(await screen.findByRole("button", {name: "Preview impact"})).toBeEnabled();

  await outage();
  namespaceUid = "games-2";
  await refresh();
  await user.click(await screen.findByRole("button", {name: "Change role"}));
  expect(screen.getByRole("button", {name: "Preview impact"})).toBeDisabled();
});
