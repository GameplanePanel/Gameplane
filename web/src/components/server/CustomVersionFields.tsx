import { useId } from "react";
import { Input } from "@heroui/react";
import { ChevronDown } from "lucide-react";
import type { IntlShape } from "react-intl";

import { cn } from "@/lib/utils";
import { imageTag, resolveCustomVersion, type CustomVersionProblem } from "@/lib/customVersion";
import { useOptionalIntl } from "@/lib/i18n/format";
import type { CustomVersionRule, CustomVersionSelection } from "@/types";

// CustomVersionFields is the body of the "Custom version" choice (spec 050),
// shared by the New Server wizard version step and Settings → Version: a typed
// version, a loader select in the template's order, and either the inline
// problem or a line naming the image the version runs on. The check mirrors
// the API (lib/customVersion.ts); the API still decides on save.

// Same look as Gameplane/Select in ConfigFields (36px, 12px corners).
const SELECT_BASE = "h-9 w-full appearance-none rounded-[12px] border border-[var(--field-border)] bg-[var(--field-background)] pl-3 pr-9 text-sm";

// customVersionLabel is the label the Review step and the modpack dialogs use
// for a custom version: "1.7.10 · Forge (custom)".
export function customVersionLabel(intl: IntlShape, rule: CustomVersionRule | undefined, sel: CustomVersionSelection): string {
  const loader = rule?.loaders.find((l) => l.loader === sel.loader);
  return intl.formatMessage(
    { id: "web.components.server.custom_version_fields.label", defaultMessage: "{version} · {loader} (custom)", description: "Label of a custom game version, e.g. in the wizard Review step and modpack dialogs; {version} is the typed version and {loader} the loader display name" },
    { version: sel.version, loader: loader?.displayName || sel.loader },
  );
}

// newCustomSelection starts a custom choice: the template's first loader and
// no version yet.
export function newCustomSelection(rule: CustomVersionRule): CustomVersionSelection {
  return { version: "", loader: rule.loaders[0]?.loader ?? "" };
}

function problemText(intl: IntlShape, problem: CustomVersionProblem, version: string, example?: string): string | undefined {
  switch (problem) {
    case "empty":
      return undefined;
    case "invalid":
      return example
        ? intl.formatMessage({ id: "web.components.server.custom_version_fields.invalid_example", defaultMessage: "Not a version this template accepts. Use a release like {example}.", description: "Custom version: error under the version field when the typed text does not match the template's version pattern; {example} is an example version such as 1.7.10" }, { example })
        : intl.formatMessage({ id: "web.components.server.custom_version_fields.invalid", defaultMessage: "Not a version this template accepts.", description: "Custom version: error under the version field when the typed text does not match the template's version pattern" });
    case "unknown_loader":
      return intl.formatMessage({ id: "web.components.server.custom_version_fields.unknown_loader", defaultMessage: "Pick a loader from the list.", description: "Custom version: error shown when the chosen loader is not one the template offers" });
    case "no_image":
      return intl.formatMessage({ id: "web.components.server.custom_version_fields.no_image", defaultMessage: "No image of this template runs {version}.", description: "Custom version: error under the version field when no image range of the template covers the typed version; {version} is the typed version" }, { version });
    case "not_supported":
      return intl.formatMessage({ id: "web.components.server.custom_version_fields.not_supported", defaultMessage: "This template does not accept custom versions.", description: "Custom version: error shown when the template has no custom version rule" });
  }
}

export function CustomVersionFields({
  rule,
  value,
  onChange,
  className,
  disabled,
}: {
  rule: CustomVersionRule;
  value: CustomVersionSelection;
  onChange: (next: CustomVersionSelection) => void;
  className?: string;
  disabled?: boolean;
}) {
  const intl = useOptionalIntl();
  const versionId = useId();
  const loaderId = useId();
  const helpId = useId();
  const result = resolveCustomVersion(rule, value);
  const error = result.ok ? undefined : problemText(intl, result.problem, value.version.trim(), rule.placeholder);
  const versionError = !result.ok && (result.problem === "invalid" || result.problem === "no_image");
  const loader = rule.loaders.find((l) => l.loader === value.loader);
  const helper = rule.placeholder
    ? (rule.snapshotImages?.length
      ? intl.formatMessage({ id: "web.components.server.custom_version_fields.helper_snapshots", defaultMessage: "A release like {example} or a snapshot like 24w14a", description: "Custom version: hint under the version field when the template also runs weekly snapshots; {example} is an example release such as 1.7.10" }, { example: rule.placeholder })
      : intl.formatMessage({ id: "web.components.server.custom_version_fields.helper", defaultMessage: "A release like {example}", description: "Custom version: hint under the version field; {example} is an example release such as 1.7.10" }, { example: rule.placeholder }))
    : intl.formatMessage({ id: "web.components.server.custom_version_fields.helper_plain", defaultMessage: "The game version to run", description: "Custom version: hint under the version field when the template gives no example" });

  return (
    <div className={cn("space-y-3", className)}>
      <div className="grid gap-3 sm:grid-cols-2">
        <div className="space-y-1.5">
          <label htmlFor={versionId} className="block text-xs">{intl.formatMessage({ id: "web.components.server.custom_version_fields.version", defaultMessage: "Version", description: "Custom version: label of the typed game version field" })}</label>
          <Input
            id={versionId}
            disabled={disabled}
            value={value.version}
            placeholder={rule.placeholder}
            aria-invalid={versionError || undefined}
            aria-describedby={helpId}
            className={versionError ? "border-danger" : undefined}
            // Versions hold no spaces; trimming here keeps the stored value the
            // one the API checks (gameversion.Resolve does not trim).
            onChange={(e) => onChange({ ...value, version: e.target.value.trim() })}
          />
          <p id={helpId} className={cn("text-xs", versionError ? "text-danger" : "text-muted")}>{versionError ? error : helper}</p>
        </div>
        <div className="space-y-1.5">
          <label htmlFor={loaderId} className="block text-xs">{intl.formatMessage({ id: "web.components.server.custom_version_fields.loader", defaultMessage: "Loader", description: "Custom version: label of the loader select" })}</label>
          <div className="relative">
            <select
              id={loaderId}
              disabled={disabled}
              className={cn(SELECT_BASE, !loader && "border-danger")}
              value={value.loader}
              onChange={(e) => onChange({ ...value, loader: e.target.value })}
            >
              {!loader && <option value={value.loader}>{value.loader}</option>}
              {rule.loaders.map((l) => (
                <option key={l.loader} value={l.loader}>{l.displayName || l.loader}</option>
              ))}
            </select>
            <ChevronDown aria-hidden="true" className="pointer-events-none absolute right-3 top-1/2 h-4 w-4 -translate-y-1/2 text-muted" />
          </div>
          <p className={cn("text-xs", !loader ? "text-danger" : "text-muted")}>{!loader ? error : intl.formatMessage({ id: "web.components.server.custom_version_fields.loader_helper", defaultMessage: "Loaders this template offers", description: "Custom version: hint under the loader select" })}</p>
        </div>
      </div>
      {result.ok && result.runtimeTag !== "" && (
        <p className="text-xs text-muted">{intl.formatMessage(
          { id: "web.components.server.custom_version_fields.runs_on", defaultMessage: "Starts as if {version} · {loader} were in the list, on image {tag}. Gameplane does not check that the version exists.", description: "Custom version: note under the fields once the typed version is accepted; {version} is the version, {loader} the loader name and {tag} the image tag it runs on" },
          { version: value.version.trim(), loader: loader?.displayName || value.loader, tag: result.runtimeTag ?? imageTag(result.image) },
        )}</p>
      )}
      {!result.ok && result.problem === "not_supported" && <p className="text-xs text-danger">{error}</p>}
    </div>
  );
}
