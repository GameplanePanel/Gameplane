import { afterEach, describe, expect, it, vi } from "vitest";
import { act, render, screen } from "@testing-library/react";
import { DOWNLOAD_NOTE_MS, DownloadStartedNote } from "./DownloadStartedNote";

afterEach(() => vi.restoreAllMocks());

describe("DownloadStartedNote timer", () => {
  it("is not restarted by a parent re-render and calls the latest onDismiss", () => {
    const first = vi.fn();
    const second = vi.fn();
    const timers = vi.spyOn(globalThis, "setTimeout");
    const handoffs = () => timers.mock.calls.filter(([, delay]) => delay === DOWNLOAD_NOTE_MS);

    const { rerender } = render(<DownloadStartedNote onDismiss={first} />);
    expect(screen.getByText("Download started.")).toBeInTheDocument();
    expect(screen.getByText("Your browser shows it within about 30 seconds. If it fails, the browser's download list shows the reason.")).toBeInTheDocument();
    expect(handoffs()).toHaveLength(1);

    // The index page polls and passes a new inline onDismiss each time.
    rerender(<DownloadStartedNote onDismiss={second} />);
    rerender(<DownloadStartedNote onDismiss={() => second()} />);
    expect(handoffs()).toHaveLength(1);

    act(() => { (handoffs()[0][0] as () => void)(); });
    expect(first).not.toHaveBeenCalled();
    expect(second).toHaveBeenCalledTimes(1);
  });
});
