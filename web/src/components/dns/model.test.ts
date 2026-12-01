// DNS screen helpers (spec 046): record names, TTL parsing, badges and the
// "DNS not enabled" check.
import { describe, expect, it } from "vitest";
import { APIError } from "@/lib/api";
import { dnsCommonMessages as C } from "./messages";
import {
  CREDENTIAL_FIELDS,
  absoluteRecordName,
  isDnsDisabled,
  parseTTL,
  recordBadge,
  relativeRecordName,
  zoneBadge,
  zoneHasProblem,
  zoneMessageClass,
} from "./model";

describe("record names", () => {
  it("shows a name relative to the zone, with @ for the zone itself", () => {
    expect(relativeRecordName("example.com", "example.com")).toBe("@");
    expect(relativeRecordName("play.example.com", "example.com")).toBe("play");
    expect(relativeRecordName("_minecraft._tcp.play.example.com", "example.com")).toBe("_minecraft._tcp.play");
    // A name outside the zone is shown as it is.
    expect(relativeRecordName("play.other.net", "example.com")).toBe("play.other.net");
    // A name that only ends with the same letters is not inside the zone.
    expect(relativeRecordName("notexample.com", "example.com")).toBe("notexample.com");
  });

  it("sends a full name, keeping @ and an already full name", () => {
    expect(absoluteRecordName("mail", "example.com")).toBe("mail.example.com");
    expect(absoluteRecordName(" Mail ", "example.com")).toBe("mail.example.com");
    expect(absoluteRecordName("@", "example.com")).toBe("@");
    expect(absoluteRecordName("", "example.com")).toBe("");
    expect(absoluteRecordName("example.com", "example.com")).toBe("example.com");
    expect(absoluteRecordName("www.example.com.", "example.com")).toBe("www.example.com");
  });
});

describe("parseTTL", () => {
  it("returns null for blank, the number in range, and NaN otherwise", () => {
    expect(parseTTL("")).toBeNull();
    expect(parseTTL("  ")).toBeNull();
    expect(parseTTL("60")).toBe(60);
    expect(parseTTL(" 86400 ")).toBe(86400);
    expect(parseTTL("59")).toBeNaN();
    expect(parseTTL("86401")).toBeNaN();
    expect(parseTTL("5m")).toBeNaN();
    expect(parseTTL("-300")).toBeNaN();
  });
});

describe("zone badge", () => {
  it("maps each state, and Paused wins over the last check", () => {
    expect(zoneBadge({ state: "Connected", paused: false })).toEqual({ label: C.stateConnected, color: "success" });
    expect(zoneBadge({ state: "ManagerUnreachable", paused: false }).color).toBe("warning");
    expect(zoneBadge({ state: "CredentialsRejected", paused: false }).color).toBe("danger");
    expect(zoneBadge({ state: "ZoneNotFound", paused: false }).label).toBe(C.stateZoneNotFound);
    expect(zoneBadge({ state: "NoWritePermission", paused: false }).label).toBe(C.stateNoWritePermission);
    expect(zoneBadge({ state: "Pending", paused: false }).label).toBe(C.statePending);
    expect(zoneBadge({ state: "CredentialsRejected", paused: true })).toEqual({ label: C.statePaused, color: "default" });
  });

  it("reports a problem line only for a failed, unpaused zone with a message", () => {
    expect(zoneHasProblem({ state: "CredentialsRejected", paused: false, message: "bad key" })).toBe(true);
    expect(zoneHasProblem({ state: "CredentialsRejected", paused: false, message: "" })).toBe(false);
    expect(zoneHasProblem({ state: "CredentialsRejected", paused: true, message: "bad key" })).toBe(false);
    expect(zoneHasProblem({ state: "Connected", paused: false, message: "ok" })).toBe(false);
    expect(zoneHasProblem({ state: "Pending", paused: false, message: "waiting" })).toBe(false);
    expect(zoneMessageClass("ManagerUnreachable")).toBe("text-warning");
    expect(zoneMessageClass("ZoneNotFound")).toBe("text-danger");
  });
});

describe("record badge", () => {
  it("maps each record state and treats a missing state as Pending", () => {
    expect(recordBadge("Published")).toEqual({ label: C.recordPublished, color: "success" });
    expect(recordBadge("Present")).toEqual({ label: C.recordPresent, color: "accent" });
    expect(recordBadge("Pending")).toEqual({ label: C.statePending, color: "warning" });
    expect(recordBadge("NotPublished")).toEqual({ label: C.recordNotPublished, color: "danger" });
    expect(recordBadge(undefined).label).toBe(C.statePending);
  });
});

describe("isDnsDisabled", () => {
  it("is true only for a 404 from the API", () => {
    expect(isDnsDisabled(new APIError(404, "not found"))).toBe(true);
    expect(isDnsDisabled(new APIError(403, "forbidden"))).toBe(false);
    expect(isDnsDisabled(new Error("offline"))).toBe(false);
  });
});

describe("credential fields", () => {
  it("uses the exact Secret keys the API expects", () => {
    expect(CREDENTIAL_FIELDS.cloudflare.map((f) => f.key)).toEqual(["apiToken"]);
    expect(CREDENTIAL_FIELDS.hetzner.map((f) => f.key)).toEqual(["apiToken"]);
    expect(CREDENTIAL_FIELDS.ovh.map((f) => f.key)).toEqual(["endpoint", "applicationKey", "applicationSecret", "consumerKey"]);
    expect(CREDENTIAL_FIELDS.rfc2136.map((f) => f.key)).toEqual(["server", "tsigName", "tsigAlgorithm", "tsigSecret"]);
  });
});
