import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { screen, fireEvent, waitFor } from "@testing-library/react";
import { renderWithQuery } from "@/test/render";
import type { GameTemplate } from "@/types";

const navigate = vi.fn();
vi.mock("@tanstack/react-router", () => ({
  useNavigate: () => navigate,
  useSearch: () => ({}),
}));

import { CreateServerWizard } from "./CreateServer";

// Spec 050: the Custom version card of the wizard's version step.

interface FetchInit {
  method?: string;
  body?: string;
}

const fetchMock = vi.fn();

beforeEach(() => {
  vi.stubGlobal("fetch", fetchMock);
});
afterEach(() => {
  fetchMock.mockReset();
  navigate.mockReset();
  vi.unstubAllGlobals();
});

function jsonRes(status: number, body: unknown): Response {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

function template(): GameTemplate {
  return {
    metadata: { name: "minecraft-java" },
    spec: {
      displayName: "Minecraft Java",
      game: "minecraft",
      version: "1.21",
      image: "itzg/minecraft-server",
      versions: [
        { id: "1.21.4-paper", displayName: "1.21.4 · Paper", loader: "paper", gameVersion: "1.21.4", default: true },
      ],
      customVersion: {
        placeholder: "1.7.10",
        pattern: "^1\\.[0-9]{1,2}(\\.[0-9]{1,2})?$",
        versionEnv: "VERSION",
        loaders: [
          { loader: "forge", displayName: "Forge" },
          { loader: "fabric", displayName: "Fabric" },
        ],
        images: [
          { below: "1.17", image: "itzg/minecraft-server:java8-multiarch@sha256:aa" },
          { image: "itzg/minecraft-server:java21@sha256:bb" },
        ],
      },
    },
  };
}

function routeFetch() {
  fetchMock.mockImplementation((url: string, init?: FetchInit) => {
    if (url.includes("/cluster")) return Promise.resolve(jsonRes(200, { nodes: [] }));
    if ((init?.method ?? "GET") === "POST") return Promise.resolve(jsonRes(201, { metadata: { name: "old-forge" } }));
    return Promise.resolve(jsonRes(200, {
      items: [{ cluster: "local", namespace: "gameplane-games", templates: [template()] }],
      partial: false, issues: [], totalReturned: 1,
    }));
  });
}

async function openVersionStep() {
  routeFetch();
  renderWithQuery(<CreateServerWizard />);
  fireEvent.click(await screen.findByRole("button", { name: /Minecraft Java/i }, { timeout: 5000 }));
  fireEvent.click(screen.getByRole("button", { name: /Continue to Version/i }));
}

describe("CreateServerWizard custom version", () => {
  it("blocks Next until a version the template accepts is typed", async () => {
    await openVersionStep();
    fireEvent.click(screen.getByRole("button", { name: /Custom version/i }));
    const next = screen.getByRole("button", { name: /Continue to Configure/i });
    expect(next).toBeDisabled();
    expect(screen.getByText("Type a version this template accepts to continue")).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText("Version"), { target: { value: "1.7.x" } });
    expect(screen.getByText("Not a version this template accepts. Use a release like 1.7.10.")).toBeInTheDocument();
    expect(next).toBeDisabled();

    fireEvent.change(screen.getByLabelText("Version"), { target: { value: "1.7.10" } });
    expect(screen.getByText(/on image java8-multiarch/)).toBeInTheDocument();
    expect(next).toBeEnabled();
  });

  it("creates the server with customVersion and no version, and shows it in Review", async () => {
    await openVersionStep();
    fireEvent.click(screen.getByRole("button", { name: /Custom version/i }));
    fireEvent.change(screen.getByLabelText("Version"), { target: { value: " 1.7.10 " } });
    expect(screen.getByText(/customVersion:/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /Continue to Configure/i }));
    fireEvent.change(screen.getByPlaceholderText("mc-hardcore"), { target: { value: "old-forge" } });
    fireEvent.click(screen.getByRole("button", { name: /Continue to Network/i }));
    fireEvent.click(screen.getByRole("button", { name: /Continue to Review/i }));
    expect(screen.getByText("1.7.10 · Forge (custom)")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /Create server/i }));

    await waitFor(() => expect(navigate).toHaveBeenCalled());
    const postCall = fetchMock.mock.calls.find((c) => (c[1] as FetchInit).method === "POST")!;
    const body = JSON.parse((postCall[1] as FetchInit).body as string);
    expect(body.spec.customVersion).toEqual({ version: "1.7.10", loader: "forge" });
    expect(body.spec.version).toBeUndefined();
  });

  it("picking a catalog card again drops the custom version", async () => {
    await openVersionStep();
    fireEvent.click(screen.getByRole("button", { name: /Custom version/i }));
    expect(screen.getByLabelText("Version")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /1\.21\.4 · Paper/ }));
    expect(screen.queryByLabelText("Version")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Continue to Configure/i })).toBeEnabled();
  });
});
