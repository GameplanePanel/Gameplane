import { beforeEach, describe, it, expect, vi } from "vitest";
import type { ReactNode } from "react";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { makeServer, makeTemplate } from "@/test/factories";
import type { GameServer } from "@/types";

// Mock the tabs that won't be tested
vi.mock("./tabs/Console", () => ({ ConsoleTab: () => <div>console-tab</div> }));
vi.mock("./tabs/Files", () => ({ FilesTab: () => <div>files-tab</div> }));
vi.mock("./tabs/Logs", () => ({ LogsTab: () => <div>logs-tab</div> }));
vi.mock("./tabs/Mods", () => ({ ModsTab: () => <div>mods-tab</div> }));
vi.mock("./tabs/Players", () => ({ PlayersTab: () => <div>players-tab</div> }));
vi.mock("./tabs/Backups", () => ({ BackupsTab: () => <div>backups-tab</div> }));
vi.mock("./tabs/Overview", () => ({ OverviewTab: () => <div>overview-tab</div> }));

const navigate = vi.fn();
let searchParams = {};
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to, ...rest }: { children: ReactNode; to: string } & Record<string, unknown>) => (
    <a href={to} {...rest}>{children}</a>
  ),
  useParams: () => ({ name: "tunnel-server" }),
  useSearch: () => searchParams,
  useNavigate: () => navigate,
}));

import { ServerDetailPage } from "./ServerDetail";

describe("NetworkingSection tunnel configuration", () => {
  beforeEach(() => {
    server.use(
      http.get("/servers/tunnel-server", () =>
        HttpResponse.json(makeServer({ metadata: { name: "tunnel-server" } })),
      ),
      http.get("/templates", () =>
        HttpResponse.json({ items: [makeTemplate()] }),
      ),
    );
  });

  it("shows tunnel enable toggle in networking settings", async () => {
    renderWithQuery(<ServerDetailPage />);
    const user = userEvent.setup();

    // Click Settings tab
    const settingsButton = await screen.findByRole("tab", { name: /Settings/i });
    await user.click(settingsButton);

    // Click Networking tab
    const networkingButton = await screen.findByRole("tab", { name: /Networking/i });
    await user.click(networkingButton);

    // Check for tunnel toggle
    expect(
      await screen.findByRole("switch", { name: /Enable tunnel/i }),
    ).toBeInTheDocument();
  });

  it("renders Tailscale warning when Tailscale provider is selected", async () => {
    renderWithQuery(<ServerDetailPage />);
    const user = userEvent.setup();

    // Navigate to networking settings
    const settingsButton = await screen.findByRole("tab", { name: /Settings/i });
    await user.click(settingsButton);
    const networkingButton = await screen.findByRole("tab", { name: /Networking/i });
    await user.click(networkingButton);

    // Enable tunnel
    const tunnelToggle = await screen.findByRole("switch", { name: /Enable tunnel/i });
    await user.click(tunnelToggle);

    // Select Tailscale provider
    const providerTrigger = await screen.findByRole("button", { name: /frp/ });
    await user.click(providerTrigger);
    const tailscaleOption = await screen.findByRole("option", { name: /Tailscale/ });
    await user.click(tailscaleOption);

    // Check for warning
    await waitFor(() => {
      expect(
        screen.getByText("Tailnet only — not public"),
      ).toBeInTheDocument();
      expect(
        screen.getByText(/becomes reachable only from your Tailscale network/),
      ).toBeInTheDocument();
    });
  });

  it("renders frp fields when frp provider is selected", async () => {
    renderWithQuery(<ServerDetailPage />);
    const user = userEvent.setup();

    // Navigate to networking settings
    const settingsButton = await screen.findByRole("tab", { name: /Settings/i });
    await user.click(settingsButton);
    const networkingButton = await screen.findByRole("tab", { name: /Networking/i });
    await user.click(networkingButton);

    // Enable tunnel (defaults to frp)
    const tunnelToggle = await screen.findByRole("switch", { name: /Enable tunnel/i });
    await user.click(tunnelToggle);

    // Check for frp-specific fields
    await waitFor(() => {
      expect(screen.getByPlaceholderText("relay.example.com")).toBeInTheDocument();
      expect(screen.getByDisplayValue("7000")).toBeInTheDocument();
      expect(screen.getByRole("button", { name: /Add port mapping/i })).toBeInTheDocument();
    });
  });

  it("renders playit.gg note when playit provider is selected", async () => {
    renderWithQuery(<ServerDetailPage />);
    const user = userEvent.setup();

    // Navigate to networking settings
    const settingsButton = await screen.findByRole("tab", { name: /Settings/i });
    await user.click(settingsButton);
    const networkingButton = await screen.findByRole("tab", { name: /Networking/i });
    await user.click(networkingButton);

    // Enable tunnel
    const tunnelToggle = await screen.findByRole("switch", { name: /Enable tunnel/i });
    await user.click(tunnelToggle);

    // Select playit provider
    const providerTrigger = await screen.findByRole("button", { name: /frp/ });
    await user.click(providerTrigger);
    const playitOption = await screen.findByRole("option", { name: /playit.gg/ });
    await user.click(playitOption);

    // Check for playit-specific note
    await waitFor(() => {
      expect(
        screen.getByText("Public address assigned at runtime"),
      ).toBeInTheDocument();
    });
  });

  it("shows credentials input field when tunnel is enabled", async () => {
    renderWithQuery(<ServerDetailPage />);
    const user = userEvent.setup();

    // Navigate to networking settings
    const settingsButton = await screen.findByRole("tab", { name: /Settings/i });
    await user.click(settingsButton);
    const networkingButton = await screen.findByRole("tab", { name: /Networking/i });
    await user.click(networkingButton);

    // Enable tunnel
    const tunnelToggle = await screen.findByRole("switch", { name: /Enable tunnel/i });
    await user.click(tunnelToggle);

    // Check for credentials input field
    await waitFor(() => {
      const inputs = screen.getAllByPlaceholderText(/frp token|auth key|secret key/);
      expect(inputs.length).toBeGreaterThan(0);
    });
  });

  it("blocks save when tunnel is enabled but no credentials are provided or configured", async () => {
    server.use(
      http.get("/servers/tunnel-server:tunnel-credentials", () =>
        HttpResponse.json({ configured: false, secretName: "", keys: [] }),
      ),
    );

    renderWithQuery(<ServerDetailPage />);
    const user = userEvent.setup();

    // Navigate to networking settings
    const settingsButton = await screen.findByRole("tab", { name: /Settings/i });
    await user.click(settingsButton);
    const networkingButton = await screen.findByRole("tab", { name: /Networking/i });
    await user.click(networkingButton);

    // Enable tunnel
    const tunnelToggle = await screen.findByRole("switch", { name: /Enable tunnel/i });
    await user.click(tunnelToggle);

    // Select Tailscale so we only need to worry about credentials
    const providerTrigger = await screen.findByRole("button", { name: /frp/ });
    await user.click(providerTrigger);
    const tailscaleOption = await screen.findByRole("option", { name: /Tailscale/ });
    await user.click(tailscaleOption);

    // Check that validation error is shown when no credentials are configured or entered
    await waitFor(() => {
      expect(screen.getByText("Tunnel credentials are required")).toBeInTheDocument();
    });

    // Verify Save button is disabled
    const saveButton = await screen.findByRole("button", { name: /Save changes/i });
    expect(saveButton).toBeDisabled();

    // Type a credential value to satisfy validation
    const credentialInput = screen.getByPlaceholderText("Tailscale auth key");
    await user.type(credentialInput, "tskey_test123");

    // After typing credential, error should disappear and Save should be enabled
    await waitFor(() => {
      expect(screen.queryByText("Tunnel credentials are required")).not.toBeInTheDocument();
      expect(saveButton).not.toBeDisabled();
    });
  });

  it("blocks save for frp when no port mappings are configured", async () => {
    renderWithQuery(<ServerDetailPage />);
    const user = userEvent.setup();

    // Navigate to networking settings
    const settingsButton = await screen.findByRole("tab", { name: /Settings/i });
    await user.click(settingsButton);
    const networkingButton = await screen.findByRole("tab", { name: /Networking/i });
    await user.click(networkingButton);

    // Enable tunnel (defaults to frp)
    const tunnelToggle = await screen.findByRole("switch", { name: /Enable tunnel/i });
    await user.click(tunnelToggle);

    // Fill in credentials and server address
    const secretInput = screen.getByPlaceholderText("frp token");
    await user.type(secretInput, "my-secret");
    const serverAddrInput = screen.getByPlaceholderText("relay.example.com");
    await user.type(serverAddrInput, "relay.example.com");

    // Check that error about port mappings is shown
    await waitFor(() => {
      expect(
        screen.getByText("At least one port mapping is required for frp"),
      ).toBeInTheDocument();
    });

    // Verify Save button is disabled
    const saveButton = await screen.findByRole("button", { name: /Save changes/i });
    expect(saveButton).toBeDisabled();

    // Add a port mapping
    const addPortButton = screen.getByRole("button", { name: /Add port mapping/i });
    await user.click(addPortButton);

    // Fill in the port mapping
    const portInputs = screen.getAllByPlaceholderText("8080");
    const portInput = portInputs[portInputs.length - 1];
    await user.type(portInput, "8080");

    const portNameInputs = screen.getAllByPlaceholderText("game");
    const portNameInput = portNameInputs[portNameInputs.length - 1];
    await user.type(portNameInput, "game");

    // Error should disappear and Save should be enabled
    await waitFor(() => {
      expect(
        screen.queryByText("At least one port mapping is required for frp"),
      ).not.toBeInTheDocument();
      expect(saveButton).not.toBeDisabled();
    });
  });

  it("does not allow port 0 in port mappings", async () => {
    renderWithQuery(<ServerDetailPage />);
    const user = userEvent.setup();

    // Navigate to networking settings
    const settingsButton = await screen.findByRole("tab", { name: /Settings/i });
    await user.click(settingsButton);
    const networkingButton = await screen.findByRole("tab", { name: /Networking/i });
    await user.click(networkingButton);

    // Enable tunnel
    const tunnelToggle = await screen.findByRole("switch", { name: /Enable tunnel/i });
    await user.click(tunnelToggle);

    // Fill in credentials and server address
    const secretInput = screen.getByPlaceholderText("frp token");
    await user.type(secretInput, "my-secret");
    const serverAddrInput = screen.getByPlaceholderText("relay.example.com");
    await user.type(serverAddrInput, "relay.example.com");

    // Add a port mapping with port 0
    const addPortButton = screen.getByRole("button", { name: /Add port mapping/i });
    await user.click(addPortButton);

    // Fill in port name
    const portNameInputs = screen.getAllByPlaceholderText("game");
    const portNameInput = portNameInputs[portNameInputs.length - 1];
    await user.type(portNameInput, "game");

    // Try to enter 0 in the port — it should be treated as empty
    const portInputs = screen.getAllByPlaceholderText("8080");
    const portInput = portInputs[portInputs.length - 1] as HTMLInputElement;
    await user.type(portInput, "0");
    await user.clear(portInput);

    // Check that the validation error is shown
    await waitFor(() => {
      expect(
        screen.getByText(/At least one port mapping is required for frp/),
      ).toBeInTheDocument();
    });

    // Verify Save button is disabled
    const saveButton = await screen.findByRole("button", { name: /Save changes/i });
    expect(saveButton).toBeDisabled();

    // Now enter a valid port
    await user.type(portInput, "8080");

    // Error should disappear
    await waitFor(() => {
      expect(
        screen.queryByText(/At least one port mapping is required for frp/),
      ).not.toBeInTheDocument();
      expect(saveButton).not.toBeDisabled();
    });
  });

  it("allows save when tailscale tunnel is enabled with credentials secret only", async () => {
    renderWithQuery(<ServerDetailPage />);
    const user = userEvent.setup();

    // Navigate to networking settings
    const settingsButton = await screen.findByRole("tab", { name: /Settings/i });
    await user.click(settingsButton);
    const networkingButton = await screen.findByRole("tab", { name: /Networking/i });
    await user.click(networkingButton);

    // Enable tunnel
    const tunnelToggle = await screen.findByRole("switch", { name: /Enable tunnel/i });
    await user.click(tunnelToggle);

    // Select Tailscale provider
    const providerTrigger = await screen.findByRole("button", { name: /frp/ });
    await user.click(providerTrigger);
    const tailscaleOption = await screen.findByRole("option", { name: /Tailscale/ });
    await user.click(tailscaleOption);

    // Fill in credentials secret only
    const secretInput = screen.getByPlaceholderText("Tailscale auth key");
    await user.type(secretInput, "my-secret");

    // Verify Save button is enabled (no error shown)
    const saveButton = await screen.findByRole("button", { name: /Save changes/i });
    await waitFor(() => {
      expect(saveButton).not.toBeDisabled();
    });
  });

  it("keeps the frp CA certificate when another frp setting is edited", async () => {
    const caCertificate = "-----BEGIN CERTIFICATE-----\nZm9v\n-----END CERTIFICATE-----\n";
    const base = makeServer({ metadata: { name: "tunnel-server" } });
    let saved: GameServer | undefined;
    server.use(
      http.get("/servers/tunnel-server", () =>
        HttpResponse.json({
          ...base,
          spec: {
            ...base.spec,
            networking: {
              ...base.spec.networking,
              tunnel: {
                enabled: true,
                provider: "frp",
                credentialsSecretRef: { name: "tunnel-server-tunnel-auth" },
                frp: {
                  serverAddr: "old.example.com",
                  serverPort: 7000,
                  caCertificate,
                  remotePorts: [{ name: "game", remotePort: 25565 }],
                },
              },
            },
          },
        }),
      ),
      http.put("/servers/tunnel-server", async ({ request }) => {
        saved = (await request.json()) as GameServer;
        return HttpResponse.json(saved);
      }),
    );
    renderWithQuery(<ServerDetailPage />);
    const user = userEvent.setup();

    await user.click(await screen.findByRole("tab", { name: /Settings/i }));
    await user.click(await screen.findByRole("tab", { name: /Networking/i }));

    const serverAddrInput = await screen.findByDisplayValue("old.example.com");
    await user.clear(serverAddrInput);
    await user.type(serverAddrInput, "new.example.com");
    await user.click(await screen.findByRole("button", { name: /Save changes/i }));

    await waitFor(() => {
      expect(saved?.spec.networking?.tunnel?.frp).toEqual({
        serverAddr: "new.example.com",
        serverPort: 7000,
        caCertificate,
        remotePorts: [{ name: "game", remotePort: 25565 }],
      });
    });
  });
});
