import { it, expect, vi } from "vitest";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { AccessReview } from "./AccessReview";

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
