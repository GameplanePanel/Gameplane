import { useCallback, useEffect, useId, useState } from "react";
import { Alert, Chip } from "@heroui/react";
import { ChevronDown, ChevronRight, TriangleAlert } from "lucide-react";
import type {
  GameServerSecurityStatus,
  GameServerSecuritySpec,
  GameTemplate,
  SecurityIDOverride,
  SecuritySetting,
} from "@/types";
import { ConfirmDialog } from "@/components/ui/ConfirmDialog";
import { useOptionalIntl } from "@/lib/i18n/format";
import {
  type IdSetting,
  isValidSecurityId,
  SettingRow,
  SettingStatus,
  IdControls,
  checkLabel,
  OwnershipControls,
} from "@/components/SecurityAdvancedControls";
export { isValidSecurityId } from "@/components/SecurityAdvancedControls";

const ID_SETTINGS: readonly IdSetting[] = ["runAsUser", "runAsGroup", "fsGroup"];
const SETTINGS: readonly SecuritySetting[] = ["runAsUser", "runAsGroup", "fsGroup", "volumeOwnershipCheck"];

type SettingValue = GameServerSecuritySpec[SecuritySetting];

export interface SecurityAdvancedProps {
  value: GameServerSecuritySpec | undefined;
  onChange: (next: GameServerSecuritySpec | undefined) => void;
  template?: GameTemplate;
  status?: GameServerSecurityStatus;
  heldBack?: { running: boolean; message?: string };
  readOnly?: boolean;
  editableFields?: readonly string[];
  defaultOpen?: boolean;
  onValidityChange?: (valid: boolean) => void;
}

function idOverrideValid(o: SecurityIDOverride | undefined): boolean {
  if (o === undefined) return true;
  if (o.useImageDefault === true) return o.value === undefined;
  return o.value !== undefined && isValidSecurityId(o.value);
}

export function securityOverrideCount(value?: GameServerSecuritySpec): number {
  if (!value) return 0;
  return SETTINGS.filter((s) => value[s] !== undefined).length;
}

export function securityIsValid(value?: GameServerSecuritySpec): boolean {
  if (!value) return true;
  return idOverrideValid(value.runAsUser) && idOverrideValid(value.runAsGroup) && idOverrideValid(value.fsGroup);
}

// Returns the spec with one key set (or removed); undefined when no key is left.
function withSetting<K extends SecuritySetting>(
  value: GameServerSecuritySpec | undefined,
  key: K,
  next: GameServerSecuritySpec[K] | undefined,
): GameServerSecuritySpec | undefined {
  const out: GameServerSecuritySpec = { ...value };
  if (next === undefined) delete out[key];
  else out[key] = next;
  return Object.keys(out).length > 0 ? out : undefined;
}

interface PendingRisk {
  setting: SecuritySetting;
  next: NonNullable<SettingValue>;
  reason?: string;
}

export function SecurityAdvanced({
  value,
  onChange,
  template,
  status,
  heldBack,
  readOnly = false,
  editableFields,
  defaultOpen = false,
  onValidityChange,
}: SecurityAdvancedProps) {
  const intl = useOptionalIntl();
  const panelId = useId();
  const [open, setOpen] = useState(defaultOpen);
  const [rowInvalid, setRowInvalid] = useState<Partial<Record<IdSetting, boolean>>>({});
  const [pending, setPending] = useState<PendingRisk | null>(null);
  // Bumped on cancel so the numeric rows remount and drop their unsaved text.
  const [resetCount, setResetCount] = useState(0);

  const editable = (s: SecuritySetting) => !readOnly && (editableFields === undefined || editableFields.includes(s));
  if (pending && !editable(pending.setting)) setPending(null);
  const valid = securityIsValid(value) && !ID_SETTINGS.some((s) => editable(s) && rowInvalid[s] === true);
  useEffect(() => {
    onValidityChange?.(valid);
  }, [valid, onValidityChange]);

  const reportRowValidity = useCallback((setting: IdSetting, ok: boolean) => {
    setRowInvalid((prev) => (prev[setting] === !ok ? prev : { ...prev, [setting]: !ok }));
  }, []);

  const labels: Record<SecuritySetting, string> = {
    runAsUser: intl.formatMessage({ id: "web.routes.server_settings.security_run_as_user", defaultMessage: "Run-as user", description: "Advanced security: label of the setting for the user ID the game process runs as" }),
    runAsGroup: intl.formatMessage({ id: "web.routes.server_settings.security_run_as_group", defaultMessage: "Run-as group", description: "Advanced security: label of the setting for the group ID the game process runs as" }),
    fsGroup: intl.formatMessage({ id: "web.routes.server_settings.security_fs_group", defaultMessage: "Filesystem group", description: "Advanced security: label of the setting for the group that owns the data volume" }),
    volumeOwnershipCheck: intl.formatMessage({ id: "web.routes.server_settings.security_volume_ownership_check", defaultMessage: "Volume ownership check", description: "Advanced security: label of the setting that decides when the data volume's group is fixed on start" }),
  };
  const helps: Record<SecuritySetting, string> = {
    runAsUser: intl.formatMessage({ id: "web.routes.server_settings.security_run_as_user_help", defaultMessage: "User ID the game process runs as.", description: "Advanced security: help text under the Run-as user label" }),
    runAsGroup: intl.formatMessage({ id: "web.routes.server_settings.security_run_as_group_help", defaultMessage: "Group ID the game process runs as.", description: "Advanced security: help text under the Run-as group label" }),
    fsGroup: intl.formatMessage({ id: "web.routes.server_settings.security_fs_group_help", defaultMessage: "Group that owns the data volume, so the game can write to it.", description: "Advanced security: help text under the Filesystem group label" }),
    volumeOwnershipCheck: intl.formatMessage({ id: "web.routes.server_settings.security_volume_ownership_check_help", defaultMessage: "When the data volume's group is fixed on start.", description: "Advanced security: help text under the Volume ownership check label" }),
  };

  const risky = template?.spec.security?.risky;
  const imageDefaultText = intl.formatMessage({ id: "web.routes.server_settings.security_value_image_default", defaultMessage: "image default", description: "Advanced security: value shown when a security ID is the container image's default, not a number" });

  const apply = (setting: SecuritySetting, next: SettingValue) => {
    if (editable(setting)) onChange(withSetting(value, setting, next));
  };

  // Every change goes through here so a risky setting asks first (OD-6).
  const propose = (setting: SecuritySetting, next: SettingValue) => {
    if (!editable(setting)) return;
    if (JSON.stringify(value?.[setting] ?? null) === JSON.stringify(next ?? null)) return;
    const note = next !== undefined ? risky?.[setting] : undefined;
    if (next !== undefined && note !== undefined) {
      setPending({ setting, next, reason: note.reason });
      return;
    }
    apply(setting, next);
  };

  const confirmRisk = () => {
    if (pending) apply(pending.setting, pending.next);
    setPending(null);
  };

  const cancelRisk = () => {
    setPending(null);
    setResetCount((c) => c + 1);
  };

  const count = securityOverrideCount(value);
  const applied = status?.applied;
  const desired = status?.desired;

  const idRow = (s: IdSetting) => {
    const moduleValue = template?.spec.security?.[s];
    const override = value?.[s];
    return (
      <SettingRow
        key={`${s}-${resetCount}`}
        label={labels[s]}
        help={helps[s]}
        moduleDefault={intl.formatMessage({ id: "web.routes.server_settings.security_module_default_value", defaultMessage: "Module default: {value}", description: "Advanced security: line under a setting that shows the value the game module sets; {value} is a number or the words image default" }, { value: moduleValue !== undefined ? String(moduleValue) : imageDefaultText })}
        status={status ? <SettingStatus applied={applied?.[s]} desired={desired?.[s]} /> : undefined}
        chips={risky?.[s] !== undefined && override !== undefined ? (
          <Chip size="sm" variant="soft" color="warning">
            {intl.formatMessage({ id: "web.routes.server_settings.security_risky", defaultMessage: "Risky", description: "Advanced security: warning chip on a setting the module marks as risky when the owner has overridden it" })}
          </Chip>
        ) : undefined}
      >
        <IdControls
          key={String(editable(s))}
          setting={s}
          label={labels[s]}
          override={override}
          readOnly={!editable(s)}
          onPropose={(next) => propose(s, next)}
          onValidity={reportRowValidity}
        />
      </SettingRow>
    );
  };

  const fsOverride = value?.fsGroup;
  const effectiveFsGroup = fsOverride?.value ?? (fsOverride?.useImageDefault === true ? undefined : template?.spec.security?.fsGroup);
  const noFsGroup = status?.desired !== undefined
    ? status.desired.fsGroup?.value === undefined
    : effectiveFsGroup === undefined;
  const checkOverride = value?.volumeOwnershipCheck;
  const moduleCheck = template?.spec.security?.volumeOwnershipCheck;

  const ownershipRow = (
    <SettingRow
      key={`volumeOwnershipCheck-${resetCount}`}
      label={labels.volumeOwnershipCheck}
      help={helps.volumeOwnershipCheck}
      moduleDefault={intl.formatMessage({ id: "web.routes.server_settings.security_module_default_value", defaultMessage: "Module default: {value}", description: "Advanced security: line under a setting that shows the value the game module sets; {value} is a number or the words image default" }, { value: moduleCheck !== undefined ? checkLabel(intl, moduleCheck) : intl.formatMessage({ id: "web.routes.server_settings.security_check_built_in", defaultMessage: "Only when wrong (built-in)", description: "Advanced security: module default text for the volume ownership check when the module sets none; the built-in Gameplane default is Only when wrong" }) })}
      status={status ? <SettingStatus applied={applied?.volumeOwnershipCheck} desired={desired?.volumeOwnershipCheck} /> : undefined}
      chips={
        <>
          {noFsGroup && (
            <Chip size="sm" variant="soft">
              {intl.formatMessage({ id: "web.routes.server_settings.security_no_fs_group", defaultMessage: "No effect: no filesystem group", description: "Advanced security: chip on the volume ownership check when no filesystem group applies, so the check does nothing" })}
            </Chip>
          )}
          {risky?.volumeOwnershipCheck !== undefined && checkOverride !== undefined && (
            <Chip size="sm" variant="soft" color="warning">
              {intl.formatMessage({ id: "web.routes.server_settings.security_risky", defaultMessage: "Risky", description: "Advanced security: warning chip on a setting the module marks as risky when the owner has overridden it" })}
            </Chip>
          )}
        </>
      }
    >
      <OwnershipControls
        label={labels.volumeOwnershipCheck}
        value={checkOverride}
        readOnly={!editable("volumeOwnershipCheck")}
        onPropose={(next) => propose("volumeOwnershipCheck", next)}
      />
    </SettingRow>
  );

  return (
    <div className="space-y-4 rounded-2xl border border-border bg-surface p-5">
      <div className="space-y-2">
        <button
          type="button"
          aria-expanded={open}
          aria-controls={panelId}
          onClick={() => {
            if (open) setRowInvalid({});
            setOpen(!open);
          }}
          className="flex w-full flex-wrap items-center gap-2 text-left"
        >
          {open ? <ChevronDown className="h-4 w-4 shrink-0" aria-hidden="true" /> : <ChevronRight className="h-4 w-4 shrink-0" aria-hidden="true" />}
          <span className="text-sm font-semibold">
            {intl.formatMessage({ id: "web.routes.server_settings.security_advanced_title", defaultMessage: "Advanced security", description: "Advanced security: title of the collapsible security section on the server settings and create-server pages" })}
          </span>
          {count > 0 && (
            <Chip size="sm" variant="soft" color="accent">
              {intl.formatMessage({ id: "web.routes.server_settings.security_override_count", defaultMessage: "{count, plural, one {# override} other {# overrides}}", description: "Advanced security: chip with the number of settings the owner has overridden; {count} is the number" }, { count })}
            </Chip>
          )}
          {readOnly && (
            <Chip size="sm" variant="soft">
              {intl.formatMessage({ id: "web.routes.server_settings.security_read_only", defaultMessage: "Read-only", description: "Advanced security: chip shown when the user can see the security settings but not change them" })}
            </Chip>
          )}
        </button>
        <p className="text-sm text-muted">
          {intl.formatMessage({ id: "web.routes.server_settings.security_description", defaultMessage: "Who the game runs as, and how the data volume's group is fixed. Leave a setting on Module default unless the game needs something else.", description: "Advanced security: description under the Advanced security title" })}
        </p>
      </div>

      <div id={panelId} className="space-y-4">
        {open && (
          <>
            {heldBack !== undefined && (
              <Alert status="warning" className="flex items-start gap-3">
                <Alert.Indicator className="mt-0.5 shrink-0">
                  <TriangleAlert className="h-5 w-5" aria-hidden="true" />
                </Alert.Indicator>
                <Alert.Content>
                  <Alert.Title>
                    {heldBack.running
                      ? intl.formatMessage({ id: "web.routes.server_settings.security_held_back_running_title", defaultMessage: "Keeps running, but will not start again", description: "Advanced security: warning title when a server with a root override is running but cannot start again because root overrides are off" })
                      : intl.formatMessage({ id: "web.routes.server_settings.security_held_back_stopped_title", defaultMessage: "Will not start: root override not allowed", description: "Advanced security: warning title when a stopped server has a root override that the cluster does not allow" })}
                  </Alert.Title>
                  <Alert.Description>
                    {heldBack.message ?? (heldBack.running
                      ? intl.formatMessage({ id: "web.routes.server_settings.security_held_back_running_body", defaultMessage: "A root override is set, and root overrides are off on this cluster. The server keeps running. It will not start again until the override is cleared or an administrator allows root overrides in that cluster's Configuration.", description: "Advanced security: default warning body when a running server holds a root override the cluster does not allow" })
                      : intl.formatMessage({ id: "web.routes.server_settings.security_held_back_stopped_body", defaultMessage: "A root override is set, and root overrides are off on this cluster. Clear the override, or ask an administrator to allow root overrides in that cluster's Configuration.", description: "Advanced security: default warning body when a stopped server holds a root override the cluster does not allow" }))}
                  </Alert.Description>
                </Alert.Content>
              </Alert>
            )}
            {status?.pending === true && (
              <div data-testid="security-restart-note">
                <Alert status="accent" className="flex items-start gap-3">
                  <Alert.Content>
                    <Alert.Title>
                      {intl.formatMessage({ id: "web.routes.server_settings.security_restart_title", defaultMessage: "Applies on the next restart", description: "Advanced security: accent notice title saying saved security values take effect when the server next starts" })}
                    </Alert.Title>
                    <Alert.Description>
                      {intl.formatMessage({ id: "web.routes.server_settings.security_restart_body", defaultMessage: "Saving never restarts the server. Pending values take effect the next time it starts.", description: "Advanced security: notice body saying saving does not restart the server and pending values apply on the next start" })}
                    </Alert.Description>
                  </Alert.Content>
                </Alert>
              </div>
            )}
            {readOnly && (
              <p className="text-xs text-muted">
                {intl.formatMessage({ id: "web.routes.server_settings.security_read_only_note", defaultMessage: "You can see these settings. Changing them needs the servers:security permission.", description: "Advanced security: note shown to users who can see but not change the security settings; servers:security is a permission name, keep it unchanged" })}
              </p>
            )}
            {ID_SETTINGS.map((s) => idRow(s))}
            {ownershipRow}
          </>
        )}
      </div>

      <ConfirmDialog
        open={pending !== null}
        onOpenChange={(next) => {
          if (!next) cancelRisk();
        }}
        title={pending !== null
          ? intl.formatMessage({ id: "web.routes.server_settings.security_risky_title", defaultMessage: "Keep a risky value for {setting}?", description: "Advanced security: confirmation dialog title before keeping a value the module marks as risky; {setting} is the setting name, such as Run-as user" }, { setting: labels[pending.setting] })
          : ""}
        description={pending !== null ? (
          <div className="space-y-3">
            <p>{pending.reason !== undefined
              ? intl.formatMessage({ id: "web.routes.server_settings.security_risky_intro_reason", defaultMessage: "The module marks this setting as risky. Its reason:", description: "Advanced security: confirmation dialog sentence before the module's plain-text reason for marking a setting risky" })
              : intl.formatMessage({ id: "web.routes.server_settings.security_risky_intro", defaultMessage: "The module marks this setting as risky.", description: "Advanced security: confirmation dialog sentence saying the module marks the setting as risky, used when the module gives no reason" })}
            </p>
            {pending.reason !== undefined && <p className="rounded-xl bg-surface-secondary p-3 text-sm">{pending.reason}</p>}
            <p>{intl.formatMessage({ id: "web.routes.server_settings.security_risky_outro", defaultMessage: "The server may fail to start with this value. You can clear the override later to go back to the module default.", description: "Advanced security: confirmation dialog sentence warning the server may fail to start and how to undo the override" })}</p>
          </div>
        ) : null}
        confirmLabel={intl.formatMessage({ id: "web.routes.server_settings.security_risky_confirm", defaultMessage: "Keep value", description: "Advanced security: confirm button label in the risky value dialog, keeping the value the owner entered" })}
        onConfirm={confirmRisk}
      />
    </div>
  );
}
