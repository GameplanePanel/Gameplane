import type { Backup } from "@/types";
import { APIError } from "@/lib/api";
import { backupReady } from "@/lib/backupArchives";
import type { BackupCreate, ResourceClient } from "@/lib/endpoints";
import type { ResourceTarget } from "@/lib/resourceTarget";

export const BACKUP_POLL_MS = 2_000;
const MAX_FAILED_READS = 5;
// How often a save after a backup is tried while the server answers 409 or 412.
export const MAX_SAVE_ATTEMPTS = 3;

export class BackupFailedError extends Error {
  override name = "BackupFailedError";
}

export function isWriteConflict(error: unknown): boolean {
  return error instanceof APIError && (error.status === 409 || error.status === 412);
}

// The server is stopped for the copy (stop-copy-restart): a live copy is only
// consistent for games that can pause saving, and needs a game that is running
// properly. Only the main data volume is copied: an all-data backup is refused
// once an earlier version left a mods volume behind, and restores only onto the
// version it was taken on.
export function versionChangeBackup(serverName: string, destination: string): BackupCreate {
  return {
    serverRef: { name: serverName },
    repoRef: { name: destination, key: "repo" },
    powerPolicy: "stop-copy-restart",
    generateName: `${serverName}-version-change-`,
  };
}

function pause(ms: number, signal: AbortSignal): Promise<void> {
  return new Promise((resolve) => {
    const done = () => {
      clearTimeout(timer);
      signal.removeEventListener("abort", done);
      resolve();
    };
    const timer = setTimeout(done, ms);
    signal.addEventListener("abort", done);
  });
}

// A 4xx answer will not change by asking again, except a timeout or a rate limit.
function isFinal(error: unknown): boolean {
  return error instanceof APIError && error.status >= 400 && error.status < 500 && error.status !== 408 && error.status !== 429;
}

// backUpAndWait takes a backup and resolves only once it can be restored. It
// throws when the backup fails, cannot be followed, or the signal aborts; the
// backup itself keeps running after an abort.
export async function backUpAndWait(
  client: ResourceClient,
  { target, destination, signal, onProgress }: {
    target: ResourceTarget;
    destination: { name: string; uid: string };
    signal: AbortSignal;
    onProgress: (backup: Backup) => void;
  },
): Promise<void> {
  const { Backups } = client.withSignal(signal);
  let backup = await Backups.create(
    versionChangeBackup(target.name, destination.name), target.namespace, target.uid, destination.uid,
  );
  const name = backup.metadata.name;
  let failedReads = 0;
  for (;;) {
    signal.throwIfAborted();
    onProgress(backup);
    if (backup.status?.phase === "Failed") throw new BackupFailedError();
    // Succeeded before its snapshot is ready can still turn into Failed.
    if (backupReady(backup)) return;
    await pause(BACKUP_POLL_MS, signal);
    signal.throwIfAborted();
    try {
      backup = await Backups.get(name, target.namespace);
      failedReads = 0;
    } catch (error) {
      signal.throwIfAborted();
      failedReads++;
      if (isFinal(error) || failedReads >= MAX_FAILED_READS) throw error;
    }
  }
}
