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
