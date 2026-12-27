import { expect, type APIRequestContext, type Page } from "@playwright/test";
import { ServerDetailPage } from "../../pages/ServerDetailPage";
import { seedHeaders, seedTemplate, writeWithBudget, type SeededServer } from "./_seed";

// The permission IDs, command IDs and grants follow the CS2 declaration.
// Use a PTY reader in kind so we can verify delivery without starting CS2.
// It records known inputs and never executes the text sent to stdin.
export function seedRefereeTemplate(request: APIRequestContext, tag: string) {
  return seedTemplate(request, "cs2-" + tag, {
    permissions: [
      { id: "match-status", action: "server.view" },
      { id: "pause", action: "actions.run", selector: { actionId: "pause-match" } },
      { id: "resume", action: "actions.run", selector: { actionId: "unpause-match" } },
    ],
    baseRoleAdditions: [{ baseRole: "administrator", permissions: ["pause", "resume"] }],
    baseRoleRecommendations: [{ baseRole: "power-user", permissions: ["pause", "resume"] }],
    roles: [{
      id: "match-referee",
      displayName: "Match referee " + tag,
      permissions: ["match-status", "pause", "resume"],
    }],
  }, {
    command: ["sh", "-c", [
      'while IFS= read -r line; do case "$line" in',
      'mp_pause_match) echo match-paused ;;',
      'mp_unpause_match) echo match-resumed ;;',
      'mp_swapteams) echo teams-swapped ;;',
      'esac; done',
    ].join("\n")],
    actions: [
      { id: "pause-match", displayName: "Pause match", command: "mp_pause_match", transport: "stdin" },
      { id: "unpause-match", displayName: "Unpause match", command: "mp_unpause_match", transport: "stdin" },
      { id: "swap-teams", displayName: "Swap teams", command: "mp_swapteams", transport: "stdin" },
    ],
  });
}

export interface RefereePolicy {
  roles: Record<string, { id: string; permissions: string[] }>;
  permissions: Record<string, { grant: { selectors: { actionId: string; template: string; definition: string }[] } }>;
  declared: Record<string, string[]>;
  activatedRecommendations: Record<string, string[]>;
}

export function refereeControls(admin: APIRequestContext, referee: Page, server: SeededServer) {
  const root = "/servers/" + server.name;
  const run = root + "/actions/run";
  const scope = "?namespace=gameplane-games&cluster=local";
  const pin = { "X-Gameplane-Server-UID": server.uid };
  const button = (name: string) => referee.getByRole("button", { name, exact: true });
  const pause = button("Pause match");
  const resume = button("Unpause match");
  async function preview(held: boolean) {
    const res = await writeWithBudget(async () => referee.request.post(root + "/access/preview" + scope, {
      headers: { ...await seedHeaders(referee.request), ...pin },
      data: {
        expectedUid: server.uid,
        requests: ["pause-match", "unpause-match", "swap-teams"].map(actionId => ({
          action: "actions.run",
          operation: { transport: "HTTP", name: "POST /servers/{name}/actions/run" },
          selector: { actionId },
        })),
      },
    }));
    expect(res.status(), await res.text()).toBe(200);
    const results = await res.json() as { status: string }[];
    expect(results.map(r => r.status)).toEqual([held ? "denied" : "permitted", "permitted", "unavailable"]);
    for (const decision of results) {
      // A referee can see the outcome, but only the primary admin can inspect grant and Block sources.
      expect(decision).not.toHaveProperty("blocks");
      expect(decision).not.toHaveProperty("grants");
      expect(decision).not.toHaveProperty("needed");
    }
  }
  async function refuse(id: string) {
    const res = await writeWithBudget(async () => referee.request.post(run + scope, {
      headers: { ...await seedHeaders(referee.request), ...pin },
      data: { id },
    }));
    expect(res.status(), await res.text()).toBe(403);
  }
  async function invoke(name: string, id: string, marker: string) {
    const [result] = await Promise.all([
      referee.waitForResponse(r => new URL(r.url()).pathname === run && r.request().method() === "POST"),
      button(name).click(),
    ]);
    expect(result.request().postDataJSON()).toMatchObject({ id });
    expect(await result.request().headerValue("X-Gameplane-Server-UID")).toBe(server.uid);
    expect(result.status(), await result.text()).toBe(200);
    // Only the administrator reads logs. Echoing the input would not
    // produce the marker emitted by the game container's command reader.
    await expect.poll(async () => {
      const logs = await admin.get(root + "/logs/pod/tail" + scope + "&pod=" + server.name + "-0&container=game", {
        headers: { Accept: "application/json", ...pin },
      });
      expect(logs.status()).toBe(200);
      const text = await logs.text();
      expect(text).not.toContain("teams-swapped");
      if (text.includes(marker)) expect(text.match(/match-paused/g)).toHaveLength(1);
      return text;
    }, { timeout: 30_000 }).toContain(marker);
  }
  return {
    async beforeBlock() {
      await new ServerDetailPage(referee).waitForRunning();
      await expect(pause).toBeEnabled({ timeout: 30_000 });
      await expect(resume).toBeEnabled();
      await expect(button("Swap teams")).toHaveCount(0);
      await preview(false);
      await refuse("swap-teams");
      await invoke("Pause match", "pause-match", "match-paused");
    },
    async duringBlock() {
      await expect(pause).toHaveCount(0, { timeout: 30_000 });
      await expect(resume).toBeEnabled({ timeout: 30_000 });
      await preview(true);
      await refuse("pause-match");
      await invoke("Unpause match", "unpause-match", "match-resumed");
      await expect(pause).toHaveCount(0);
    },
    async afterBlock() {
      await expect(pause).toBeEnabled({ timeout: 30_000 });
      await preview(false);
    },
  };
}
