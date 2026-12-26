import { expect, it } from "vitest";
import { makeBackup, makeServer } from "@/test/factories";
import { restoreEligibility } from "./fleetRecovery";

it("checks the current CSI source and the available Restic targets at the backup location", () => {
  const placement = { cluster: "west", namespace: "games" };
  const backup = (strategy: "volume-snapshot" | "restic-snapshot") => {
    const fleetTarget = { ...placement, name: "weekly", uid: "archive" };
    return {
      ...makeBackup({ metadata: { ...fleetTarget, generation: 1 }, spec: { strategy, serverRef: { name: "alpha" } } }),
      fleetTarget, fleetPermissions: [], canRestore: true, accessTarget: { name: "alpha", uid: "original" },
    };
  };
  const server = (uid: string, cluster = "west", namespace = "games") => {
    const fleetTarget = { cluster, namespace, name: "alpha", uid };
    return {
      ...makeServer({ metadata: fleetTarget }), fleetTarget, fleetPermissions: [],
      fleetAccess: { canWrite: false, canControl: false, canConsole: false, canDelete: false,
        isOwner: false, isCollaborator: false, recovery: ["restores.applyExisting"] },
    };
  };
  const csi = backup("volume-snapshot");
  const restic = backup("restic-snapshot");
  const valid = restoreEligibility([server("original"), server("original", "east")]);
  expect(valid(csi)).toBe(true);
  expect(valid(restic)).toBe(true);
  expect(valid({ ...csi, canRestore: false })).toBe(false);
  const wrongScope = restoreEligibility([server("original", "east"), server("original", "west", "other")]);
  expect(wrongScope(csi)).toBe(false);
  expect(wrongScope(restic)).toBe(false);
  const blank = restoreEligibility([server("original", " ")]);
  expect(blank({ ...restic, fleetTarget: { ...restic.fleetTarget, cluster: " " } })).toBe(false);
  const malformed = server("original ");
  expect(restoreEligibility([malformed])(restic)).toBe(false);
  expect(valid({ ...restic, fleetTarget: { ...restic.fleetTarget, uid: "replacement" } })).toBe(false);
  const replacement = restoreEligibility([server("replacement")]);
  expect(replacement(csi)).toBe(false);
  expect(replacement(restic)).toBe(true);
  const ambiguous = restoreEligibility([server("original"), server("replacement")]);
  expect(ambiguous(csi)).toBe(false);
  expect(ambiguous(restic)).toBe(false);
});
