import { act, renderHook, waitFor } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";
import { expect, it, vi } from "vitest";
import { makeClient } from "@/test/render";
import { useScopePreview } from "./useScopePreview";

it("discards a reviewed receipt after fifteen minutes and permits another preview", async () => {
  const client = makeClient();
  const review = vi.fn(async () => "receipt");
  const {result, unmount} = renderHook(() => useScopePreview("role", review), {
    wrapper: ({children}) => <QueryClientProvider client={client}>{children}</QueryClientProvider>,
  });
  try {
    vi.useFakeTimers();
    act(() => result.current.mutate());
    await act(async () => { await vi.advanceTimersByTimeAsync(5); });
    expect(result.current.data).toBe("receipt");
    await act(async () => { await vi.advanceTimersByTimeAsync(15 * 60_000); });
    expect(result.current.data).toBeUndefined();
    vi.useRealTimers();
    act(() => result.current.mutate());
    await waitFor(() => expect(result.current.data).toBe("receipt"));
    expect(review).toHaveBeenCalledTimes(2);
  } finally {
    unmount();
    client.clear();
    vi.useRealTimers();
  }
});
