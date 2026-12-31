import { beforeEach, describe, expect, it, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { sampleClusterChoices } from "@/test/clusterChoiceHandlers";
import { renderWithQuery } from "@/test/render";
import { server } from "@/test/server";
import type { AddressPoolChoices, GameServer } from "@/types";

const navigate = vi.fn();
vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => navigate,
  useSearch: () => ({}),
}));

import { CreateServerWizard } from "./CreateServer";

beforeEach(() => void navigate.mockReset());

/** Opens the wizard on its Network step and records what gets created. */
async function network(answer?: AddressPoolChoices) {
  const created: GameServer[] = [];
  server.use(
    http.post("/servers", async ({ request }) => {
      created.push(await request.json() as GameServer);
      return HttpResponse.json({ metadata: { name: "mc", namespace: "gameplane-games", uid: "new" } }, { status: 201 });
    }),
    ...(answer ? [http.get("/address-pools", () => HttpResponse.json(answer))] : sampleClusterChoices),
  );
  renderWithQuery(<CreateServerWizard />);
  fireEvent.click(await screen.findByRole("button", { name: /Minecraft \(Vanilla\)/ }));
  fireEvent.click(screen.getByRole("button", { name: /Continue to Configure/i }));
  fireEvent.change(screen.getByPlaceholderText("mc-hardcore"), { target: { value: "mc" } });
  fireEvent.click(screen.getByRole("button", { name: /Continue to Network/i }));
  const create = async () => {
    fireEvent.click(screen.getByRole("button", { name: /Continue to Review/i }));
    fireEvent.click(screen.getByRole("button", { name: /Create server/i }));
    await waitFor(() => expect(created).toHaveLength(1));
    return created[0].spec.networking;
  };
  return { user: userEvent.setup(), create };
}

const dropdown = () => screen.findByRole("button", { name: /Address pool/ });

describe("CreateServerWizard address pool", () => {
  it("offers the cluster's pools with their addresses and sends the chosen one", async () => {
    const { user, create } = await network();
    await user.click(screen.getByRole("button", { name: /LoadBalancer/ }));
    await waitFor(async () => expect(await dropdown()).toBeEnabled());
    await user.click(await dropdown());
    expect(screen.getByRole("option", { name: /pool-lan/ })).toHaveTextContent("192.168.10.0/27");
    await user.click(screen.getByRole("option", { name: /pool-us-west/ }));
    expect(await create()).toMatchObject({ expose: "LoadBalancer", addressPool: "pool-us-west" });
  });

  it("sends no pool when the address manager chooses", async () => {
    const { user, create } = await network();
    await user.click(screen.getByRole("button", { name: /LoadBalancer/ }));
    await waitFor(async () => expect(await dropdown()).toHaveTextContent("Let the address manager choose"));
    expect(await create()).not.toHaveProperty("addressPool");
  });

  it("says that a pool is never applied in a cluster without an address manager, and still takes one", async () => {
    const { user, create } = await network({ manager: "none", available: true, partial: false, items: [] });
    await user.type(await screen.findByRole("textbox", { name: "Address pool" }), "later");
    expect(screen.queryByText("No address manager configured")).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /LoadBalancer/ }));
    expect(screen.getByText("No address manager configured")).toBeInTheDocument();
    expect(await create()).toMatchObject({ addressPool: "later" });
  });
});
