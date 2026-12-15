import { expect, test } from "@playwright/test";
import { writeWithBudget } from "./live/_seed";

// No live resources needed. Exercise the same write policy as beforeAll and
// afterAll without draining the real API's shared mutation budget.
test.describe("Live fixture write budget", () => {
  test.skip(process.env.GAMEPLANE_E2E_TARGET === "live", "Mock-only fixture contract");

  const response = (status: number, retryAfter?: string) => ({
    status: () => status,
    headers: (): Record<string, string> => retryAfter ? { "retry-after": retryAfter } : {},
  });

  test("only replays a refused request once and observes Retry-After", async () => {
    const refused = response(429, "1");
    const originalTimeout = test.info().timeout;
    let attempts = 0;
    const result = await writeWithBudget(async () => {
      attempts++;
      return attempts === 1 ? refused : response(429, "1");
    });
    expect(attempts).toBe(2);
    expect(result).not.toBe(refused);
    expect(result.status()).toBe(429);
    expect(test.info().timeout).toBe(originalTimeout + 1_000);
  });

  test("does not replay other failures or an unbounded backoff", async () => {
    for (const result of [response(403, "1"), response(503, "1"), response(429), response(429, "0"), response(429, "31")]) {
      let attempts = 0;
      expect(await writeWithBudget(async () => { attempts++; return result; })).toBe(result);
      expect(attempts).toBe(1);
    }
    let attempts = 0;
    await expect(writeWithBudget(async () => {
      attempts++;
      throw new Error("connection closed");
    })).rejects.toThrow("connection closed");
    expect(attempts).toBe(1);
  });
});
