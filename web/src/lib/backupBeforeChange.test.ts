import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { makeBackup } from "@/test/factories";
import type { Backup } from "@/types";
import { APIError } from "./api";
import { BACKUP_POLL_MS, BackupFailedError, backUpAndWait } from "./backupBeforeChange";
import type { ResourceClient } from "./endpoints";

const withStatus = (status: Backup["status"]) => makeBackup({ metadata: { name: "alpha-version-change-1" }, status });

describe("backUpAndWait", () => {
  const create = vi.fn();
  const get = vi.fn();
  // Ignores the signal on purpose: the abort checks must not rely on fetch.
  const client = { withSignal: () => ({ Backups: { create, get } }) } as unknown as ResourceClient;
  let controller: AbortController;
  let settled: "waiting" | "done" | unknown;

  const start = () => {
    settled = "waiting";
    void backUpAndWait(client, {
      target: { cluster: "local", namespace: "games", name: "alpha", uid: "alpha-uid" }, destination: { name: "nas", uid: "nas-uid" }, signal: controller.signal, onProgress: () => {},
    }).then(() => { settled = "done"; }, (error: unknown) => { settled = error; });
  };
  const nextPoll = () => vi.advanceTimersByTimeAsync(BACKUP_POLL_MS);

  beforeEach(() => {
    vi.useFakeTimers();
    controller = new AbortController();
    create.mockReset().mockResolvedValue(withStatus({ phase: "Pending" }));
    get.mockReset();
  });
  afterEach(() => { vi.useRealTimers(); });

  it("asks for a stopped backup and waits until it has a snapshot", async () => {
    get.mockResolvedValueOnce(withStatus({ phase: "Running" }))
      .mockResolvedValueOnce(withStatus({ phase: "Succeeded", snapshotReady: false }))
      .mockResolvedValueOnce(withStatus({ phase: "Succeeded", snapshotReady: true }));
    start();
    await nextPoll();
    await nextPoll();
    expect(settled).toBe("waiting");
    await nextPoll();
    expect(settled).toBe("done");
    expect(create).toHaveBeenCalledTimes(1);
    expect(create).toHaveBeenCalledWith({
      serverRef: { name: "alpha" },
      repoRef: { name: "nas", key: "repo" },
      powerPolicy: "stop-copy-restart",
      generateName: "alpha-version-change-",
    }, "games", "alpha-uid", "nas-uid");
    expect(get).toHaveBeenCalledWith("alpha-version-change-1", "games");
  });

  it("rejects when the backup fails", async () => {
    get.mockResolvedValue(withStatus({ phase: "Failed" }));
    start();
    await nextPoll();
    expect(settled).toBeInstanceOf(BackupFailedError);
  });

  it("never resolves after an abort, even if the backup then succeeds", async () => {
    get.mockResolvedValue(withStatus({ phase: "Succeeded", snapshotReady: true }));
    start();
    await vi.advanceTimersByTimeAsync(0);
    controller.abort();
    await nextPoll();
    expect(settled).toHaveProperty("name", "AbortError");
    expect(get).not.toHaveBeenCalled();
  });

  it("never resolves when the abort lands while a read is on its way", async () => {
    let answer!: (backup: Backup) => void;
    get.mockReturnValue(new Promise<Backup>((resolve) => { answer = resolve; }));
    start();
    await nextPoll();
    controller.abort();
    answer(withStatus({ phase: "Succeeded", snapshotReady: true }));
    await nextPoll();
    expect(settled).toHaveProperty("name", "AbortError");
  });

  it("rides out a few failed reads, then gives up", async () => {
    const down = new APIError(502, "bad gateway");
    get.mockRejectedValueOnce(down).mockRejectedValueOnce(down)
      .mockResolvedValueOnce(withStatus({ phase: "Running" })).mockRejectedValue(down);
    start();
    for (let i = 0; i < 7; i++) await nextPoll();
    expect(settled).toBe("waiting");
    await nextPoll();
    expect(settled).toBe(down);
  });

  it("gives up at once when the backup is gone", async () => {
    const gone = new APIError(404, "not found");
    get.mockRejectedValue(gone);
    start();
    await nextPoll();
    expect(settled).toBe(gone);
  });
});
