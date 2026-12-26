import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { server } from "@/test/server";
import { renderWithQuery } from "@/test/render";
import { makeUser } from "@/test/factories";
import { bindBrowserSession } from "@/lib/browserSession";
import { setCurrentCluster } from "@/lib/cluster";

const navigate = vi.hoisted(() => vi.fn());
vi.mock("@tanstack/react-router", () => ({ useNavigate: () => navigate }));
import { ClustersPage } from "./Clusters";

// 43 base64 characters after SHA256:, the shape the API accepts (sftpFingerprintPattern).
const FINGERPRINT = `SHA256:${"A".repeat(43)}`;
const TOKEN = "gpsftps_7Kq2mX9vT4wR1sL8pN3dB6hY0cF5jA";

const allDuties = { viewEndpoint: true, editEndpoint: true, viewTokens: true, issueToken: true, revokeToken: true };
const noDuties = { viewEndpoint: false, editEndpoint: false, viewTokens: false, issueToken: false, revokeToken: false };
const registrations = [
  { name: "local", displayName: "Central", phase: "Healthy", canViewInventory: true, canReadSftp: true },
  { name: "remote-lab", displayName: "remote-lab", phase: "Healthy", canViewInventory: false, canReadSftp: true },
];

const tokenA = { id: 12, cluster: "remote-lab", prefix: "gpsftps_ab12…", createdAt: "2026-10-03T10:00:00Z", lastUsedAt: null, revokedAt: null };
const tokenB = { id: 13, cluster: "remote-lab", prefix: TOKEN.slice(0, 12), createdAt: "2026-11-21T10:00:00Z", lastUsedAt: null, revokedAt: null };

function remoteView(tokens: unknown[] = [tokenA]) {
  return { cluster: "remote-lab", registrationVersion:"registration-a", endpointVersion:"endpoint-a",
    local: false, address: "sftp.lab.example:2222", hostKeyFingerprint: FINGERPRINT, tokens, capabilities: allDuties };
}

async function openRemoteDrawer() {
  await userEvent.click(await screen.findByRole("button", { name: "SFTP for remote-lab" }));
}

describe("ClustersPage SFTP drawer", () => {
  beforeEach(() => {
    setCurrentCluster("local");
    navigate.mockReset();
    server.use(
      http.get("/users/me", () => HttpResponse.json(makeUser({ role: "admin" }))),
      http.get("/clusters", () => HttpResponse.json({ items: registrations })),
    );
  });
  afterEach(() => setCurrentCluster("local"));

  it("shows the endpoint, the active token count and token labels for a remote cluster", async () => {
    server.use(http.get("/clusters/remote-lab/sftp", () => HttpResponse.json(remoteView([tokenA, tokenB]))));
    renderWithQuery(<ClustersPage />);
    await openRemoteDrawer();
    expect(await screen.findByRole("heading", { name: "SFTP · remote-lab" })).toBeInTheDocument();
    expect(screen.getByLabelText("Address")).toHaveValue("sftp.lab.example:2222");
    expect(screen.getByLabelText(/Host key fingerprint/)).toHaveValue(FINGERPRINT);
    expect(screen.getByText("Endpoint tokens · 2 of 2 in use")).toBeInTheDocument();
    expect(screen.getByText("gpsftps_ab12…")).toBeInTheDocument();
    expect(screen.getByText(tokenB.prefix)).toBeInTheDocument();
  });

  it("saves the endpoint with the trimmed address and fingerprint", async () => {
    let body: unknown = null;
    server.use(
      http.get("/clusters/remote-lab/sftp", () => HttpResponse.json(remoteView())),
      http.put("/clusters/remote-lab/sftp", async ({ request }) => {
        expect(request.headers.get("X-Gameplane-Registration-Version")).toBe("registration-a");
        expect(request.headers.get("X-Gameplane-Endpoint-Version")).toBe("endpoint-a");
        body = await request.json();
        return HttpResponse.json({ cluster: "remote-lab", address: "edge.lab.example", hostKeyFingerprint: FINGERPRINT, updatedAt: "2026-11-23T10:00:00Z" });
      }),
    );
    renderWithQuery(<ClustersPage />);
    await openRemoteDrawer();
    const address = await screen.findByLabelText("Address");
    const save = screen.getByRole("button", { name: "Save endpoint" });
    expect(save).toBeEnabled();
    await userEvent.clear(address);
    await userEvent.type(address, "  edge.lab.example  ");
    await userEvent.click(save);
    await waitFor(() => expect(body).toEqual({ address: "edge.lab.example", hostKeyFingerprint: FINGERPRINT }));
  });

  it("keeps Save endpoint disabled until the fingerprint has the SHA256 form", async () => {
    server.use(http.get("/clusters/remote-lab/sftp", () => HttpResponse.json(remoteView())));
    renderWithQuery(<ClustersPage />);
    await openRemoteDrawer();
    const fingerprint = await screen.findByLabelText(/Host key fingerprint/);
    await userEvent.clear(fingerprint);
    await userEvent.type(fingerprint, "MD5:abcd");
    expect(screen.getByRole("button", { name: "Save endpoint" })).toBeDisabled();
    fireEvent.change(fingerprint, {target:{value:"SHA256:"+"C".repeat(43)}});
    expect(screen.getByRole("button", { name: "Save endpoint" })).toBeDisabled();
    fireEvent.change(fingerprint, {target:{value:FINGERPRINT}});
    fireEvent.change(screen.getByLabelText("Address"), {target:{value:"[not-an-address]:2022"}});
    expect(screen.getByRole("button", { name: "Save endpoint" })).toBeDisabled();
    fireEvent.change(screen.getByLabelText("Address"), {target:{value:"[2001:db8::1]:2022"}});
    expect(screen.getByRole("button", { name: "Save endpoint" })).toBeEnabled();
  });

  it("shows the server message when the endpoint cannot be saved", async () => {
    server.use(
      http.get("/clusters/remote-lab/sftp", () => HttpResponse.json(remoteView())),
      http.put("/clusters/remote-lab/sftp", () => HttpResponse.json({ error: "bad" }, { status: 400 })),
    );
    renderWithQuery(<ClustersPage />);
    await openRemoteDrawer();
    await userEvent.click(await screen.findByRole("button", { name: "Save endpoint" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(/./);
  });

  it("shows the token once after creation and then closes it", async () => {
    const user = userEvent.setup();
    const copy = vi.spyOn(navigator.clipboard, "writeText").mockResolvedValue();
    let created = false;
    server.use(
      http.get("/clusters/remote-lab/sftp", () => HttpResponse.json(remoteView(created ? [tokenA,tokenB] : [tokenA]))),
      http.post("/clusters/remote-lab/sftp-token", ({request}) => {
        expect(request.headers.get("X-Gameplane-Registration-Version")).toBe("registration-a");
        expect(request.headers.has("X-Gameplane-Endpoint-Version")).toBe(false);
        created = true;
        return HttpResponse.json({ ...tokenB, token: TOKEN }, { status: 201 });
      }),
    );
    const {client} = renderWithQuery(<ClustersPage />);
    await openRemoteDrawer();
    await userEvent.click(await screen.findByRole("button", { name: "Create token" }));
    expect(await screen.findByRole("heading", { name: "Endpoint token created" })).toBeInTheDocument();
    expect(screen.getByTestId("cluster-sftp-token-value")).toHaveTextContent(TOKEN);
    await user.click(screen.getByRole("button",{name:"Copy"}));
    expect(await screen.findByRole("button",{name:"Copied"})).toBeVisible();
    expect(copy).toHaveBeenCalledWith(TOKEN);
    await userEvent.click(screen.getByRole("button", { name: "Done" }));
    await waitFor(() => expect(screen.queryByRole("heading", { name: "Endpoint token created" })).not.toBeInTheDocument());
    expect(JSON.stringify(client.getMutationCache().getAll().map(mutation => mutation.state))).not.toContain(TOKEN);
  });

  it("disables token creation at the two-token limit and explains how to free a slot", async () => {
    server.use(http.get("/clusters/remote-lab/sftp", () => HttpResponse.json(remoteView([tokenA, tokenB]))));
    renderWithQuery(<ClustersPage />);
    await openRemoteDrawer();
    expect(await screen.findByRole("button", { name: "Create token" })).toBeDisabled();
    const alert = await screen.findByRole("alert");
    expect(within(alert).getByText(/Revoke one token before you can create another/)).toBeInTheDocument();
  });

  it("revokes one token and refreshes the list", async () => {
    let revoked = false;
    server.use(
      http.get("/clusters/remote-lab/sftp", () => HttpResponse.json(remoteView(revoked ? [] : [tokenA]))),
      http.delete("/clusters/remote-lab/sftp-token/12", ({request}) => {
        expect(request.headers.get("X-Gameplane-Registration-Version")).toBe("registration-a");
        revoked = true;
        return new HttpResponse(null, { status: 204 });
      }),
    );
    renderWithQuery(<ClustersPage />);
    await openRemoteDrawer();
    await userEvent.click(await screen.findByRole("button", { name: "Revoke" }));
    expect(await screen.findByText("No active tokens.")).toBeInTheDocument();
    expect(screen.getByText("Endpoint tokens · 0 of 2 in use")).toBeInTheDocument();
  });

  it("shows the panel's own cluster endpoint read-only with no save action", async () => {
    server.use(
      http.get("/clusters/local/sftp", () =>
        HttpResponse.json({ cluster: "local", local: true, address: "sftp.home.example:2222", hostKeyFingerprint: FINGERPRINT, tokens: [], capabilities: { ...allDuties, editEndpoint: false } }),
      ),
    );
    renderWithQuery(<ClustersPage />);
    await userEvent.click(await screen.findByRole("button", { name: "SFTP for Central" }));
    expect(await screen.findByText("sftp.home.example:2222")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Save endpoint" })).not.toBeInTheDocument();
    expect(screen.queryByLabelText("Address")).not.toBeInTheDocument();
  });

  it("shows a read-only remote endpoint without token metadata or controls", async () => {
    server.use(
      http.get("/users/me", () => HttpResponse.json(makeUser({ role: "user", permissions: {} }))),
      http.get("/clusters", () => HttpResponse.json({ items: registrations.map(c => ({ ...c, canReadSftp: c.name === "remote-lab" })) })),
      http.get("/clusters/remote-lab/sftp", () => HttpResponse.json({
        cluster: "remote-lab", local: false, address: "endpoint-only.example:2222", hostKeyFingerprint: FINGERPRINT,
        capabilities: { ...noDuties, viewEndpoint: true },
      })),
    );
    renderWithQuery(<ClustersPage />);
    await openRemoteDrawer();
    expect(await screen.findByText("endpoint-only.example:2222")).toBeInTheDocument();
    expect(screen.queryByText(/Endpoint tokens ·/)).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Save endpoint|Create token|SFTP for Central/ })).not.toBeInTheDocument();
  });

  it.each([
    [false, false],
    [true, false],
    [false, true],
  ])("separates token metadata, issuance (%s) and revocation (%s)", async (issueToken, revokeToken) => {
    server.use(http.get("/clusters/remote-lab/sftp", () => HttpResponse.json({
      cluster: "remote-lab", registrationVersion:"registration-a", local: false, tokens: [tokenA], capabilities: { ...noDuties, viewTokens: true, issueToken, revokeToken },
    })));
    renderWithQuery(<ClustersPage />);
    await openRemoteDrawer();
    expect(await screen.findByText(tokenA.prefix)).toBeInTheDocument();
    expect(Boolean(screen.queryByRole("button", { name: "Create token" }))).toBe(issueToken);
    expect(Boolean(screen.queryByRole("button", { name: "Revoke" }))).toBe(revokeToken);
    expect(screen.queryByLabelText("Address")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Save endpoint" })).not.toBeInTheDocument();
  });

  it("does not offer the drawer on registrations without a verified SFTP read", async () => {
    server.use(http.get("/clusters", () => HttpResponse.json({ items: registrations.map(c => ({ ...c, canReadSftp: false })) })));
    renderWithQuery(<ClustersPage />);
    expect(await screen.findByRole("heading", { name: "remote-lab" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "SFTP for remote-lab" })).not.toBeInTheDocument();
  });

  it("requires a current positive register hint and withdraws the open SFTP drawer on loss of registration access", async () => {
    server.use(http.get("/clusters/remote-lab/sftp", () => HttpResponse.json(remoteView())));
    const {client} = renderWithQuery(<ClustersPage />);
    await openRemoteDrawer();
    expect(await screen.findByLabelText("Address")).toBeVisible();
    expect(screen.queryByRole("button",{name:"Register cluster"})).toBeNull();
    server.use(http.get("/clusters", () => HttpResponse.json({items:[], canRegister:true}), {once:true}));
    await act(async () => { await client.invalidateQueries({queryKey:["clusters"],exact:true}); });
    expect(await screen.findByRole("button",{name:"Register cluster"})).toBeEnabled();
    expect(screen.queryByLabelText("Address")).toBeNull();
    await act(async () => { await client.invalidateQueries({queryKey:["clusters"],exact:true}); });
    await screen.findByRole("button",{name:"SFTP for remote-lab"});
    expect(screen.queryByRole("button",{name:"Register cluster"})).toBeNull();
    expect(screen.queryByLabelText("Address")).toBeNull();
  });

  it.each([undefined,"a,b"])("displays a legacy endpoint without allowing writes using version %s", async registrationVersion => {
    const legacy = "SHA256:"+"C".repeat(43);
    server.use(http.get("/clusters/remote-lab/sftp", () => HttpResponse.json({
      ...remoteView(),registrationVersion,endpointVersion:undefined,hostKeyFingerprint:legacy,
    })));
    renderWithQuery(<ClustersPage />);
    await openRemoteDrawer();
    expect(await screen.findByText(legacy)).toBeVisible();
    expect(screen.getByText(tokenA.prefix)).toBeVisible();
    expect(screen.queryByRole("button",{name:/Save endpoint|Create token|Revoke/})).toBeNull();
  });

  it("does not combine an address draft with a changed host key, or reuse the draft on a replacement registration", async () => {
    let view = remoteView();
    const write = vi.fn();
    server.use(http.get("/clusters/remote-lab/sftp", () => HttpResponse.json(view)),
      http.put("/clusters/remote-lab/sftp", () => { write(); return new HttpResponse(null,{status:204}); }));
    const {client} = renderWithQuery(<ClustersPage />);
    await openRemoteDrawer();
    const refetch = () => act(async () => { await client.invalidateQueries({queryKey:["clusters","remote-lab","sftp"]}); });
    fireEvent.change(await screen.findByLabelText("Address"), {target:{value:"edited.example"}});
    view = {...view, endpointVersion:"endpoint-b", hostKeyFingerprint:"SHA256:"+"I".repeat(43)};
    await refetch();
    expect(await screen.findByText(/Configuration changed/)).toBeVisible();
    expect(screen.getByLabelText("Address")).toHaveValue("edited.example");
    expect(screen.getByLabelText(/Host key fingerprint/)).toHaveValue(FINGERPRINT);
    const save = screen.getByRole("button",{name:"Save endpoint"});
    expect(save).toBeDisabled();
    await userEvent.click(save);
    expect(write).not.toHaveBeenCalled();
    view = {...view, registrationVersion:"registration-b", address:"replacement.example"};
    await refetch();
    await waitFor(() => expect(screen.getByLabelText("Address")).toHaveValue("replacement.example"));
    expect(screen.queryByText(/Configuration changed/)).toBeNull();
  });

  it.each(["issueToken", "viewTokens"])("abandons issuance on loss of %s before the secret arrives", async duty => {
    let issued = false;
    let permitted = true;
    let deliver!: () => void;
    const pending = new Promise<void>(resolve => { deliver = resolve; });
    const started = vi.fn();
    server.use(
      http.get("/clusters/remote-lab/sftp", () => HttpResponse.json({
        ...remoteView(issued ? [tokenB] : []), capabilities:{...allDuties, [duty]:permitted},
      })),
      http.post("/clusters/remote-lab/sftp-token", async () => {
        started();
        await pending;
        issued = true;
        return HttpResponse.json({...tokenB, token:TOKEN}, {status:201});
      }),
    );
    const {client} = renderWithQuery(<ClustersPage />);
    await openRemoteDrawer();
    await userEvent.click(await screen.findByRole("button",{name:"Create token"}));
    await waitFor(() => expect(started).toHaveBeenCalledOnce());
    expect(screen.getByRole("button", {name:"Cancel"})).toBeDisabled();
    await userEvent.keyboard("{Escape}");
    expect(screen.getByRole("dialog")).toBeVisible();
    const refresh = () => act(async () => { await client.invalidateQueries({queryKey:["clusters","remote-lab","sftp"]}); });
    permitted = false;
    await refresh();
    await waitFor(() => expect(screen.queryByRole("button",{name:"Create token"})).toBeNull());
    permitted = true;
    await refresh();
    expect(await screen.findByRole("button",{name:"Create token"})).toBeDisabled();
    deliver();
    expect(await screen.findByText(tokenB.prefix)).toBeVisible();
    await waitFor(() => expect(screen.getByRole("button",{name:"Create token"})).toBeEnabled());
    expect(screen.queryByText(TOKEN)).toBeNull();
    expect(JSON.stringify(client.getMutationCache().getAll().map(m => m.state))).not.toContain(TOKEN);
    expect(JSON.stringify(client.getQueriesData({queryKey:["clusters","remote-lab","sftp"]}))).not.toContain(TOKEN);
  });

  it.each(["issue","read","registration","error","revoked","replaced","session"])("drops a revealed token on %s change without restoring it", async change => {
    let issued = false;
    let denied = false;
    server.use(
      http.get("/clusters/remote-lab/sftp", () => {
        if (denied && change === "error") return new HttpResponse(null,{status:403});
        return HttpResponse.json({
          ...remoteView(issued && !(denied && change === "revoked") ?
            [denied && change === "replaced" ? {...tokenB, createdAt:"2026-11-22T10:00:00Z"} : tokenB] : []),
          registrationVersion:denied && change === "registration" ? "registration-b" : "registration-a",
          capabilities:{...allDuties,viewTokens:!denied || change!=="read",issueToken:!denied || change!=="issue"},
        });
      }),
      http.post("/clusters/remote-lab/sftp-token", () => {
        issued = true;
        return HttpResponse.json({...tokenB, token:TOKEN},{status:201});
      }),
    );
    const {client} = renderWithQuery(<ClustersPage />);
    await openRemoteDrawer();
    await userEvent.click(await screen.findByRole("button",{name:"Create token"}));
    expect(await screen.findByTestId("cluster-sftp-token-value")).toHaveTextContent(TOKEN);
    const refetch = () => act(async () => { await client.invalidateQueries({queryKey:["clusters","remote-lab","sftp"]}); });
    denied = true;
    if (change === "session") {
      const user = userEvent.setup();
      const copy = vi.spyOn(navigator.clipboard, "writeText").mockResolvedValue();
      bindBrowserSession();
      try {
        document.cookie = "gameplane_csrf=other-session; path=/";
        await user.click(screen.getByRole("button", {name:"Copy"}));
        expect(copy).not.toHaveBeenCalled();
      } finally {
        document.cookie = "gameplane_csrf=; max-age=0; path=/";
        bindBrowserSession();
      }
    } else {
      await refetch();
    }
    await waitFor(() => expect(screen.queryByText(TOKEN)).toBeNull());
    denied = false;
    await refetch();
    expect(await screen.findByText(tokenB.prefix)).toBeVisible();
    expect(screen.queryByText(TOKEN)).toBeNull();
  });
});
