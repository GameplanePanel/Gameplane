import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, renderHook } from "@testing-library/react";
import { QueryClientProvider, onlineManager } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { makeClient } from "@/test/render";
import { CLUSTER_CHOICE_WAIT_MS, useClusterChoices, type ClusterChoiceList } from "./useClusterChoices";

const answer: ClusterChoiceList = { available: true, items: [{ name: "hdd" }] };

function setup(queryFn: (signal: AbortSignal) => Promise<ClusterChoiceList>) {
  const client = makeClient();
  const wrapper = ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>;
  return renderHook(() => useClusterChoices({ queryKey: ["names"], queryFn }), { wrapper });
}
const settle = (ms = 0) => act(() => vi.advanceTimersByTimeAsync(ms));

beforeEach(() => void vi.useFakeTimers());
afterEach(() => void vi.useRealTimers());

describe("useClusterChoices", () => {
  it("goes from loading to the list", async () => {
    const { result } = setup(() => Promise.resolve(answer));
    expect(result.current.status).toBe("loading");
    await settle();
    expect(result.current).toMatchObject({ status: "list", items: answer.items, partial: false });
  });

  it.each<[string, () => Promise<ClusterChoiceList>, string]>([
    ["no names", () => Promise.resolve({ available: true, items: [] }), "empty"],
    ["a cluster that refuses", () => Promise.resolve({ available: false, items: [] }), "unavailable"],
    ["a failed request", () => Promise.reject(new Error("offline")), "unavailable"],
  ])("reports %s", async (_, queryFn, status) => {
    const { result } = setup(queryFn);
    await settle();
    expect(result.current.status).toBe(status);
  });

  it("also gives up when the browser says it is offline", async () => {
    onlineManager.setOnline(false);
    try {
      const { result } = setup((signal) => new Promise((_, reject) => {
        signal.addEventListener("abort", () => reject(new Error("aborted")));
      }));
      await settle(CLUSTER_CHOICE_WAIT_MS + 1);
      expect(result.current.status).toBe("unavailable");
    } finally {
      onlineManager.setOnline(true);
    }
  });

  it("gives up after five seconds, ignores the late answer, and reads again on retry", async () => {
    let calls = 0;
    const { result } = setup((signal) => {
      calls += 1;
      if (calls > 1) return Promise.resolve(answer);
      return new Promise((resolve, reject) => {
        signal.addEventListener("abort", () => reject(new Error("aborted")));
        setTimeout(() => resolve(answer), CLUSTER_CHOICE_WAIT_MS + 1_000);
      });
    });
    await settle(CLUSTER_CHOICE_WAIT_MS - 1);
    expect(result.current.status).toBe("loading");
    // The query library passes a result on with a timer of its own, one tick later.
    await settle(2);
    expect(result.current.status).toBe("unavailable");
    await settle(2_000);
    expect(result.current.status).toBe("unavailable");
    act(() => result.current.retry());
    await settle();
    expect(result.current.status).toBe("list");
  });
});
