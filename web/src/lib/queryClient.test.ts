import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { APIError } from "./api";
import { createDashboardQueryClient } from "./queryClient";

function throttled(after: string | null = "1") {
  return new APIError(429, "too many requests", undefined, undefined, after);
}

describe("fleet read retries", () => {
  let client: ReturnType<typeof createDashboardQueryClient>;

  beforeEach(() => {
    vi.useFakeTimers();
    client = createDashboardQueryClient();
  });

  afterEach(() => {
    client.clear();
    vi.useRealTimers();
  });

  it("recovers a Servers page sharing one refill per second without retrying early", async () => {
    const started = Date.now();
    const reads: number[] = [];
    let last = started;
    const load = (kind: string) => client.fetchQuery({
      queryKey: ["fleet", kind, ""],
      queryFn: async () => {
        const now = Date.now();
        reads.push(now - started);
        if (now - last < 1_000) throw throttled();
        last = now;
        return kind;
      },
    });

    const result = Promise.all(["placements", "servers", "inventory"].map(load));
    await vi.advanceTimersByTimeAsync(999);
    expect(reads).toEqual([0, 0, 0]);
    await vi.advanceTimersByTimeAsync(2_001);
    expect(reads).toEqual([0, 0, 0, 1_000, 2_000, 3_000]);
    await expect(result).resolves.toEqual(["placements", "servers", "inventory"]);
  });

  it("releases a cancelled wait and does not retry a subsequent denial", async () => {
    const key = ["fleet", "placements"];
    const first = client.fetchQuery({ queryKey: key, queryFn: async () => { throw throttled("30"); } })
      .catch((err: unknown) => err);
    await vi.advanceTimersByTimeAsync(0);
    expect(client.getQueryState(key)?.fetchFailureCount).toBe(1);
    await client.cancelQueries({ queryKey: key });
    await first;

    const denied = new APIError(403, "denied");
    const read = vi.fn<() => Promise<string>>().mockRejectedValueOnce(throttled()).mockRejectedValue(denied);
    const result = client.fetchQuery({ queryKey: ["fleet", "servers"], queryFn: read })
      .catch((err: unknown) => err);
    await vi.advanceTimersByTimeAsync(1_000);
    expect(read).toHaveBeenCalledTimes(2);
    await expect(result).resolves.toBe(denied);
    await vi.advanceTimersByTimeAsync(30_000);
    expect(read).toHaveBeenCalledTimes(2);
  });

  it.each([
    [null, 1_000],
    ["invalid", 1_000],
    ["3", 3_000],
    ["Wed, 01 Jan 2025 00:00:07 GMT", 7_000],
  ] as const)("respects Retry-After %s and stops after one retry", async (after, delay) => {
    vi.setSystemTime(new Date("2025-01-01T00:00:00Z"));
    const read = vi.fn<() => Promise<string>>().mockRejectedValue(throttled(after));
    const result = client.fetchQuery({ queryKey: ["fleet", "backups"], queryFn: read })
      .catch((err: unknown) => err);
    await vi.advanceTimersByTimeAsync(delay - 1);
    expect(read).toHaveBeenCalledOnce();
    await vi.advanceTimersByTimeAsync(1);
    expect(read).toHaveBeenCalledTimes(2);
    await expect(result).resolves.toMatchObject({ status: 429 });
  });
});
