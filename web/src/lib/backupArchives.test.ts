import { describe, expect, it } from "vitest";
import { archiveFormatFromName, backupReady, boundBackup, sameBackup, isDownloadableBackup, isSnapshotBackup, restoreSourceName } from "./backupArchives";
import { makeBackup, makeRestore } from "@/test/factories";

describe("backup archive helpers", () => {
  it("detects the upload format from the file name", () => {
    expect(archiveFormatFromName("world.tar.gz")).toBe("tar.gz");
    expect(archiveFormatFromName("WORLD.TGZ")).toBe("tar.gz");
    expect(archiveFormatFromName("world.zip")).toBe("zip");
    expect(archiveFormatFromName("world.tar")).toBeNull();
    expect(archiveFormatFromName("zip")).toBeNull();
  });

  it("classifies backups", () => {
    expect(isSnapshotBackup(makeBackup({ spec: { serverRef: { name: "a" }, strategy: "volume-snapshot" } }))).toBe(true);
    expect(isSnapshotBackup(makeBackup())).toBe(false);
    expect(isDownloadableBackup(makeBackup())).toBe(true);
    expect(isDownloadableBackup(makeBackup({ status: { phase: "Succeeded" } }))).toBe(false);
    expect(isDownloadableBackup(makeBackup({ status: undefined }))).toBe(false);
    expect(isDownloadableBackup(makeBackup({ spec: { serverRef: { name: "a" }, strategy: "volume-snapshot" } }))).toBe(false);
  });

  it("needs the exact approved source and rejects a replacement under the same name", () => {
    const original = makeBackup();
    const target = {...original.accessTarget!,cluster:"local",namespace:original.metadata.namespace};
    expect(boundBackup(original, target)).toBe(true);
    expect(boundBackup(original, {...target,uid:"other"})).toBe(false);
    expect(boundBackup(makeBackup({accessTarget:undefined}))).toBe(false);
    expect(sameBackup(original,makeBackup({metadata:{...original.metadata,resourceVersion:"new"}}))).toBe(true);
    expect(sameBackup(original,makeBackup({metadata:{...original.metadata,uid:"new"}}))).toBe(false);
    expect(sameBackup(original,makeBackup({metadata:{...original.metadata,generation:3}}))).toBe(false);
    expect(backupReady(makeBackup({spec:{serverRef:{name:"alpha"},strategy:"volume-snapshot"},status:{phase:"Succeeded",snapshotReady:false}}))).toBe(true);
    expect(backupReady(makeBackup({status:{phase:"Succeeded",snapshotReady:false}}))).toBe(false);
  });

  it("names a restore's source", () => {
    expect(restoreSourceName(makeRestore())).toBe("alpha-2026-05-07");
    expect(restoreSourceName(makeRestore({ spec: { serverRef: { name: "a" }, upload: { fileName: "x.zip", format: "zip", declaredBytes: 1 } } }))).toBe("x.zip");
    expect(restoreSourceName(makeRestore({ spec: { serverRef: { name: "a" } } }))).toBe("");
  });
});
