// Form state of SourceDialog and its conversion to a ModuleSource spec.
import type { ModuleSource, ModuleSourceSpec, ModuleSourceType } from "@/types";

export type VerifyMode = "none" | "keyed" | "keyless";

// form mirrors the spec union flattened into editable strings.
export interface form {
  type: ModuleSourceType;
  url: string;
  modules: string; // comma/space separated (oci)
  secretName: string;
  insecure: boolean;
  ref: string;
  subPath: string;
  path: string;
  allow: string; // comma/space separated
  refreshInterval: string;
  // Cosign signature policy — OCI sources only (CEL-enforced on the CRD).
  verifyMode: VerifyMode;
  verifyKeySecret: string;
  verifyIssuer: string;
  verifyIdentity: string;
  requireTransparencyLog?: boolean;
}

export const emptyForm: form = {
  type: "oci",
  url: "",
  modules: "",
  secretName: "",
  insecure: false,
  ref: "",
  subPath: "",
  path: "",
  allow: "",
  refreshInterval: "",
  verifyMode: "none",
  verifyKeySecret: "",
  verifyIssuer: "",
  verifyIdentity: "",
};

export function formFrom(source: ModuleSource): form {
  const spec = source.spec;
  const verify = spec.verify;
  return {
    ...emptyForm,
    type: spec.type ?? "oci",
    url: spec.oci?.url ?? spec.git?.url ?? spec.http?.url ?? "",
    modules: (spec.oci?.modules ?? []).map((m) => m.name).join(", "),
    secretName:
      spec.oci?.pullSecretRef?.name ?? spec.git?.secretRef?.name ?? spec.http?.secretRef?.name ?? "",
    insecure: spec.oci?.insecure ?? spec.http?.insecure ?? false,
    ref: spec.git?.ref ?? "",
    subPath: spec.git?.subPath ?? "",
    path: spec.local?.path ?? "",
    allow: (spec.allow ?? []).join(", "),
    refreshInterval: spec.refreshInterval ?? "",
    verifyMode: verify?.keyless ? "keyless" : verify?.key ? "keyed" : "none",
    verifyKeySecret: verify?.key?.name ?? "",
    verifyIssuer: verify?.keyless?.issuer ?? "",
    verifyIdentity: verify?.keyless?.identity ?? "",
    requireTransparencyLog: verify?.requireTransparencyLog,
  };
}

export function validRepositoryPath(name: string) {
  return !/[\\?#%:@]/.test(name) && name.split("/").every(part => part && part !== "." && part !== "..");
}

export function splitList(raw: string): string[] {
  return raw
    .split(/[\s,]+/)
    .map((s) => s.trim())
    .filter(Boolean);
}

// specFrom renders the form back into the discriminated union the API
// expects — only the nested config matching the type is sent.
export function specFrom(f: form): ModuleSourceSpec {
  const spec: ModuleSourceSpec = { type: f.type };
  if (f.allow.trim()) spec.allow = splitList(f.allow);
  if (f.refreshInterval.trim()) spec.refreshInterval = f.refreshInterval.trim();
  const secretRef = f.secretName.trim() ? { name: f.secretName.trim() } : undefined;
  switch (f.type) {
    case "oci":
      spec.oci = {
        url: f.url.trim(),
        modules: splitList(f.modules).map((name) => ({ name })),
        ...(f.insecure ? { insecure: true } : {}),
        ...(secretRef ? { pullSecretRef: secretRef } : {}),
      };
      // verify is OCI-only (CEL-enforced); never emit it for other types.
      if (f.verifyMode === "keyed") {
        spec.verify = { key: { name: f.verifyKeySecret.trim() } };
      } else if (f.verifyMode === "keyless") {
        spec.verify = {
          keyless: { issuer: f.verifyIssuer.trim(), identity: f.verifyIdentity.trim() },
        };
      }
      if (spec.verify && f.requireTransparencyLog) spec.verify.requireTransparencyLog = true;
      break;
    case "git":
      spec.git = {
        url: f.url.trim(),
        ...(f.ref.trim() ? { ref: f.ref.trim() } : {}),
        ...(f.subPath.trim() ? { subPath: f.subPath.trim() } : {}),
        ...(secretRef ? { secretRef } : {}),
      };
      break;
    case "http":
      spec.http = {
        url: f.url.trim(),
        ...(f.insecure ? { insecure: true } : {}),
        ...(secretRef ? { secretRef } : {}),
      };
      break;
    case "local":
      spec.local = f.path.trim() ? { path: f.path.trim() } : {};
      break;
    case "upload":
      break;
  }
  return spec;
}
