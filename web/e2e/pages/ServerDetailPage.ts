import { expect, type Locator, type Page } from "@playwright/test";

// Page Object for /servers/$name. Encapsulates common interactions on the
// ServerDetail page: navigating tabs, accessing lifecycle actions, etc.
export class ServerDetailPage {
  readonly page: Page;
  readonly tablist: Locator;
  readonly restartButton: Locator;
  readonly stopButton: Locator;
  readonly startButton: Locator;
  readonly wakeButton: Locator;
  readonly openConsoleButton: Locator;

  constructor(page: Page) {
    this.page = page;
    // Tab navigation uses Tabs component with aria-label="Server detail tabs"
    // Individual tabs are accessed via getByRole("tab", { name: ... })
    this.tablist = page.getByRole("tablist", { name: /Server detail tabs/i });

    // Header buttons for lifecycle actions (first occurrence of each)
    this.restartButton = page.getByRole("button", { name: /^restart$/i }).first();
    this.stopButton = page.getByRole("button", { name: /^stop$/i }).first();
    this.startButton = page.getByRole("button", { name: /^start$/i }).first();
    this.wakeButton = page.getByRole("button", { name: /^wake$/i }).first();
    this.openConsoleButton = page.getByRole("button", { name: /open console/i }).first();
  }

  async goto(serverName: string, ns?: string): Promise<void> {
    const url = ns ? `/servers/${serverName}?ns=${ns}` : `/servers/${serverName}`;
    await this.page.goto(url);
  }

  async waitForRunning(): Promise<void> {
    await expect(this.page.locator("header").getByText(/^running$/i).first()).toBeVisible({ timeout: 150_000 });
  }

  async openStream(server: { name: string; uid: string }, tab: "Console" | "Logs"): Promise<URL> {
    const path = `/ws/servers/${server.name}/${tab === "Console" ? "console-pty" : "logs/pod"}`;
    const [socket] = await Promise.all([
      this.page.waitForEvent("websocket", {
        predicate: ws => new URL(ws.url()).pathname === path,
        timeout: 30_000,
      }),
      this.clickTab(tab),
    ]);
    const url = new URL(socket.url());
    expect(url.searchParams.get("expectedUID")).toBe(server.uid);
    expect(url.searchParams.get("namespace")).toBe("gameplane-games");
    expect(url.searchParams.get("cluster") ?? "local").toBe("local");
    return url;
  }

  // An empty view can also mean the agent is restarting. Assert that the
  // browser actually read the root of the reviewed server.
  async refreshRootFiles(server: { name: string; uid: string }): Promise<string[]> {
    const [listing] = await Promise.all([
      this.page.waitForResponse(response => {
        const url = new URL(response.url());
        return response.request().method() === "GET" &&
          url.pathname === `/servers/${server.name}/files/list` && url.searchParams.get("path") === "/";
      }, { timeout: 10_000 }),
      this.page.getByRole("button", { name: "Refresh", exact: true }).click({ timeout: 10_000 }),
    ]);
    expect(listing.status()).toBe(200);
    expect(listing.request().headers()["x-gameplane-server-uid"]).toBe(server.uid);
    const entries = await listing.json() as Array<{ name: string }>;
    expect(Array.isArray(entries)).toBe(true);
    return entries.map(entry => entry.name);
  }

  // Navigate to a visible tab by label.
  async clickTab(label: string): Promise<void> {
    await this.tablist.getByRole("tab", { name: new RegExp(`^${label}$`, "i") }).click();
  }

  // Lifecycle action helpers
  async clickRestart(): Promise<void> {
    await this.restartButton.click();
  }

  async clickStop(): Promise<void> {
    await this.stopButton.click();
  }

  async clickStart(): Promise<void> {
    await this.startButton.click();
  }

  async clickWake(): Promise<void> {
    await this.wakeButton.click();
  }

  async clickOpenConsole(): Promise<void> {
    await this.openConsoleButton.click();
  }
}
