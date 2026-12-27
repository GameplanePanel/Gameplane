import type { ArchiveFormat, Backup, Restore } from "@/types";
import type { ResourceTarget } from "@/lib/resourceTarget";

// Volume-snapshot backups stay inside the storage system: they have no restic
// snapshot to export, so they are never offered as a download (spec 041 FR-002).
export function isSnapshotBackup(backup: Backup): boolean {
  return backup.spec?.strategy === "volume-snapshot";
}

// A backup can be downloaded once it finished and recorded its restic snapshot.
export function isDownloadableBackup(backup: Backup): boolean {
  return !isSnapshotBackup(backup) && backup.status?.phase === "Succeeded" && (backup.status.snapshotReady ?? Boolean(backup.status.snapshotID));
}

// A name is sufficient to display a legacy read. Every action additionally
// needs the exact backup and the source identity verified by the server.
export function boundBackup(backup: Backup, source?: ResourceTarget) {
  const {metadata:m, accessTarget:owner} = backup;
  return !!m.name && !!m.namespace && !!m.uid && !!m.generation && !!owner?.uid && !!owner.name &&
    owner.name === backup.spec?.serverRef?.name && (!source || (owner.uid === source.uid &&
      owner.name === source.name && m.namespace === source.namespace));
}

export function sameBackup(a: Backup, b: Backup) {
  return a.metadata.uid === b.metadata.uid && a.metadata.generation === b.metadata.generation &&
    a.metadata.namespace === b.metadata.namespace && a.metadata.name === b.metadata.name &&
    a.accessTarget?.name === b.accessTarget?.name && a.accessTarget?.uid === b.accessTarget?.uid &&
    a.spec?.strategy === b.spec?.strategy && a.spec?.serverRef?.name === b.spec?.serverRef?.name;
}

export function backupReady(backup:Backup) {
  // The API verifies the live CSI snapshot independently of the Restic marker.
  return isSnapshotBackup(backup) ? backup.status?.phase === "Succeeded" : isDownloadableBackup(backup);
}

// archiveFormatFromName detects the upload format from the file name; null for
// anything that is neither a .tar.gz (or .tgz) nor a .zip file.
export function archiveFormatFromName(fileName: string): ArchiveFormat | null {
  const lower = fileName.toLowerCase();
  if (lower.endsWith(".zip")) return "zip";
  if (lower.endsWith(".tar.gz") || lower.endsWith(".tgz")) return "tar.gz";
  return null;
}

// restoreSourceName is what a restore row shows as its source: the backup name,
// or the uploaded file name for an upload restore.
export function restoreSourceName(restore: Restore): string {
  return restore.spec?.backupRef?.name ?? restore.spec?.upload?.fileName ?? "";
}
