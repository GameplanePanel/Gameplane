import { it, expect, vi } from "vitest";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { AccessReview } from "./AccessReview";

const reviewedScope = {cluster:"west",namespace:"games",registrationUid:"reg",namespaceUid:"ns"};
const supplemental = {id:"former",source:"supplemental",subjectId:39,...reviewedScope,priorRole:"old",currentServers:1,futureServers:true,unknown:false};

it.each([
  [1,1,1,0,"1 person · 1 server assignment · 1 scope assignment · 0 unknown"],
  [1250,0,3,2,"1,250 people · 0 server assignments · 3 scope assignments · 2 unknown"],
] as const)("formats %i people and the independent server and scope counts",async (people,servers,scopes,unknown,summary) => {
  server.use(http.get("/access/review",() => HttpResponse.json({items:[supplemental],people,servers,scopes,unknown,observations:0})));
  renderWithQuery(<AccessReview/>);
  expect(await screen.findByText(summary)).toBeVisible();
});

it.each([false,true])("binds a blank replacement to the pending account and original namespace (replaced %s)", async changed => {
  const user = userEvent.setup();
  const role = {assignable:true, name:"reader",permissions:["servers:inventory"],serverRoles:[]};
  const grant = {kind:"workload",cluster:"west",namespace:"games",operation:"assign",roleName:role.name,reviewId:"former"};
  let pending = true;
  const preview = vi.fn(), save = vi.fn();
  server.use(
    http.get("/users/me", () => HttpResponse.json({id:1,role:"admin",permissionsByCluster:{"*":{"*":["*"]}}})),
    http.get("/access/review", () => HttpResponse.json({items:pending ? [supplemental] : [],people:1,servers:0,scopes:1,unknown:0,observations:0})),
    http.get("/scope-roles", () => HttpResponse.json([role])),
    http.get("/scope-bindings", () => HttpResponse.json([])),
    http.post("/users/39/bindings/preview", async ({request}) => {
      preview(await request.json());
      return HttpResponse.json({subjectId:39, reviewId:"former", scope:changed ? {...reviewedScope,namespaceUid:"replacement"} : reviewedScope,add:role,preview:"reviewed"});
    }),
    http.post("/users/39/bindings", async ({request}) => {
      save(await request.json());
      pending = false;
      return new HttpResponse(null,{status:204});
    }),
  );
  renderWithQuery(<AccessReview/>);
  await user.click(await screen.findByRole("button",{name:"Review assignments"}));
  await user.click(screen.getByRole("button",{name:"Review target"}));
  const review = await screen.findByRole("button",{name:"Preview impact"});
  expect(review).toBeDisabled();
  expect(screen.queryByRole("button",{name:/Access scope/})).toBeNull();
  expect(screen.queryByLabelText("Exact username")).toBeNull();
  await user.click(screen.getByRole("button",{name:/Role name/}));
  await user.click(await screen.findByRole("option",{name:role.name}));
  await user.click(review);
  await waitFor(() => expect(preview).toHaveBeenCalledWith(grant));
  if (changed) {
    await screen.findByRole("alert");
    expect(screen.queryByRole("button",{name:"Confirm change"})).toBeNull();
    expect(save).not.toHaveBeenCalled();
    return;
  }
  await user.click(await screen.findByRole("button",{name:"Confirm change"}));
  await waitFor(() => expect(save).toHaveBeenCalledWith({...grant,preview:"reviewed"}));
  await waitFor(() => expect(screen.queryByRole("button",{name:"Review assignments"})).toBeNull());
  expect(screen.queryByRole("button",{name:"Preview impact"})).toBeNull();
});

it("offers replacement only for a pending, fully identified server assignment", async () => {
  const user = userEvent.setup();
  const onReplace = vi.fn();
  const pending = { ...supplemental, source: "collaborator", server: "alpha", serverUid: "uid", disposition: "pending" };
  const items = [
    pending,
    { ...pending, id: "resolved", disposition: "assigned" },
    { ...pending, id: "removed", disposition: "kept-removed" },
    { ...pending, id: "ambiguous", serverUid: "" },
  ];
  renderWithQuery(<AccessReview person={{ id: pending.subjectId, items }} onReplace={onReplace} />);
  await user.click(await screen.findByRole("button", { name: "Review assignments" }));
  await user.click(screen.getByRole("button", { name: "Review target" }));
  expect(onReplace).toHaveBeenCalledExactlyOnceWith(pending);
});

it("offers no replacement for incomplete or unverified identities and refuses an inconsistent keep-removed receipt", async () => {
  const user = userEvent.setup();
  const items = [
    {...supplemental,registrationUid:""},
    {...supplemental,id:"missing-server",source:"collaborator",serverUid:"uid"},
    {...supplemental,id:"bad-person",subjectId:-1},
    {...supplemental,id:"old",unverified:"registration-changed"},
    {...supplemental,id:"observation",source:"returning-observation"},
  ];
  server.use(
    http.get("/access/review", () => HttpResponse.json({items,people:1,servers:1,scopes:3,unknown:0,observations:1})),
    http.post("/access/review/former/preview", () => HttpResponse.json({preview:"wrong",grantsAdded:1})),
  );
  renderWithQuery(<AccessReview/>);
  await user.click(await screen.findByRole("button",{name:"Review assignments"}));
  expect(screen.queryByRole("button",{name:"Review target"})).toBeNull();
  await user.click(screen.getAllByRole("button",{name:"Keep access removed"})[0]);
  await screen.findByRole("alert");
  expect(screen.queryByText("No grants will be added.")).toBeNull();
  expect(screen.queryByRole("button",{name:"Confirm change"})).toBeNull();
});

it("shows a changed registration and requires confirmation before recording a returning observation", async () => {
  const observed = vi.fn(),
    outside = {
      id: "offline",
      source: "inventory",
      cluster: "west",
      namespace: "games",
      unknown: true,
      currentServers: 0,
      futureServers: false,
    };
  const item = {
    ...outside,
    id: "observation",
    source: "membership",
    server: "survival",
    serverUid: "new-server",
    subjectId: 21,
    unverified: "relationship-unverified",
  };
  server.use(
    http.get("/access/review", () =>
      HttpResponse.json({
        items: [outside],
        people: 0,
        servers: 0,
        scopes: 0,
        unknown: 1,
        observations: 0,
      }),
    ),
    http.post("/access/review/offline/returning/preview", () =>
      HttpResponse.json({
        preview: "specific-revision",
        review: {
          items: [item],
          scopes: [
            {
              namespace: "games",
              registrationUid: "new-registration",
              namespaceUid: "new-namespace",
              status: "registration-changed",
              partial: true,
              observedServers: 1,
            },
          ],
        },
      }),
    ),
    http.put("/access/review/offline/returning", async ({ request }) => {
      observed(await request.json());
      return HttpResponse.json({ recorded: 1 });
    }),
  );
  renderWithQuery(
    <AccessReview
      onReplace={() => {
        throw Error("Recording observations must not grant access");
      }}
    />,
  );
  await userEvent.click(
    await screen.findByRole("button", { name: "Review assignments" }),
  );
  await userEvent.click(
    screen.getByRole("button", { name: "Inspect returning inventory" }),
  );
  expect(
    await screen.findByText(/Registration UID changed/),
  ).toBeInTheDocument();
  expect(
    screen.getByText(/new-registration.*new-namespace/),
  ).toBeInTheDocument();
  expect(screen.getByText(/Former assignment unverified/)).toBeInTheDocument();
  expect(observed).not.toHaveBeenCalled();
  await userEvent.click(
    screen.getByRole("button", { name: "Record observations for review" }),
  );
  await waitFor(() =>
    expect(observed).toHaveBeenCalledWith({ preview: "specific-revision" }),
  );
});
it("keeps former access removed through an explicit current review and permits another preview after a stale decision", async () => {
  const user = userEvent.setup();
  const replace = vi.fn(), saves = vi.fn();
  const item = {id:"former",source:"collaborator",subjectId:21,cluster:"west",registrationUid:"registered",namespace:"games",namespaceUid:"namespace",server:"match",serverUid:"former-server",currentServers:1,futureServers:false,unknown:false,missingViews:["users:edit on account requires users:profile:read"],retainsOwner:true};
  let revision=0, done=false;
  server.use(
    http.get("/access/review",()=>HttpResponse.json({items:done?[]:[item],people:1,servers:1,scopes:0,unknown:0,observations:0})),
    http.post("/access/review/former/preview",async({request})=>{
      expect(await request.json()).toEqual({operation:"keep-removed"});
      return HttpResponse.json({preview:"review-"+(++revision),grantsAdded:0});
    }),
    http.put("/access/review/former",async({request})=>{
      saves(await request.json());
      if(revision===1) return HttpResponse.text("Review has changed",{status:409});
      done=true;
      return HttpResponse.json({});
    }),
  );
  renderWithQuery(<AccessReview onReplace={replace}/>);
  await user.click(await screen.findByRole("button",{name:"Review assignments"}));
  expect(screen.getByText(/Required views.*users:edit on account requires users:profile:read/)).toBeInTheDocument();
  expect(screen.getByText("Former server collaborator")).toBeInTheDocument();
  await user.click(screen.getByText("Identity details"));
  expect(screen.getByText("former-server")).toBeVisible();
  expect(screen.getByText("Ownership is retained.")).toBeInTheDocument();
  expect(replace).not.toHaveBeenCalled();
  expect(revision).toBe(0);
  await user.click(screen.getByRole("button",{name:"Review target"}));
  expect(replace).toHaveBeenCalledWith(item);
  for (let n=1;n<=2;n++) {
    await user.click(screen.getByRole("button",{name:"Keep access removed"}));
    expect(await screen.findByText("No grants will be added.")).toBeInTheDocument();
    expect(saves).toHaveBeenCalledTimes(n-1);
    await user.click(screen.getByRole("button",{name:"Confirm change"}));
    await waitFor(()=>expect(saves).toHaveBeenLastCalledWith({operation:"keep-removed",preview:"review-"+n}));
    if(n===1) await screen.findByRole("alert");
  }
  await waitFor(()=>expect(screen.queryByText("Review assignments")).not.toBeInTheDocument());
});
