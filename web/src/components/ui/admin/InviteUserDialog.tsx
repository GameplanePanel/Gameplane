import { useState, type ReactNode } from "react";
import {
  Modal,
  ModalBackdrop,
  ModalContainer,
  ModalDialog,
  ModalHeader,
  ModalHeading,
  ModalBody,
  ModalFooter,
  Button,
  Input,
  Label,
  Description,
} from "@heroui/react";
import { useOptionalIntl } from "@/lib/i18n/format";
import { accessMessages as m } from "@/components/access/accessMessages";
import { PanelRoleSelect } from "@/components/ui/admin/PanelRoleSelect";
import type { InvitationOptions } from "@/types";
import { MIN_PASSWORD_BYTES, passwordBytes } from "@/lib/passwordLength";

function SetupHint({ options, passwordAllowed }: { options?: InvitationOptions | null; passwordAllowed: boolean }) {
  const intl = useOptionalIntl();
  if (options === null) return null;
  if (options && !options.emailInvites && options.setupLinks) {
    return intl.formatMessage({
      id: "web.access.account_setup.manual_hint",
      defaultMessage: "Without a password or email, share a one-time setup link privately. It expires in one hour.",
      description: "Explain private account setup when email delivery is unavailable.",
    });
  }
  if (options && !options.setupLinks && options.emailInvites) {
    return intl.formatMessage({
      id: "web.access.account_setup.email_hint",
      defaultMessage: "Enter an email address to send a one-time setup link. The link expires in one hour.",
      description: "Help for an inviter who can send setup links by email.",
    });
  }
  if (!passwordAllowed || options && !options.setupLinks) return null;
  return intl.formatMessage({
    id: "web.access.account_setup.invite_hint",
    defaultMessage: "Leave blank to send a one-time setup link. If you omit the email, share the link privately. The link expires in one hour.",
    description: "Help under the optional initial password. Explains delivery and expiration of an invitation.",
  });
}

export interface InviteUserDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onInvite?: (
    username: string,
    displayName: string,
    email: string,
    password: string,
    role?: string,
  ) => void;
  isLoading?: boolean;
  /**
   * Role names offered in a "Role" select. When omitted (or empty), no role
   * field is rendered and `onInvite` is called with its original 4-arg
   * signature — this keeps every pre-existing caller/test unaffected.
   */
  roles?: string[];
  canInvitePending?: boolean;
  canSetInitialPassword?: boolean;
  /** Null until the invoking page has an authorized delivery projection. */
  invitationOptions?: InvitationOptions | null;
  setupLabel?: string;
  /**
   * When true, display name/email/password are optional. The calling page
   * authorizes each delivery path, and a password is validated for
   * minimum length only when non-empty. Defaults to false, preserving the
   * dialog's original all-fields-required behavior.
   */
  contactFieldsOptional?: boolean;
  /**
   * When true, the submit button is preemptively disabled while the
   * username is empty or the password is present-but-too-short, instead of
   * relying on a click to reveal the validation error. Defaults to false,
   * preserving the original click-to-validate behavior.
   */
  disableSubmitUntilValid?: boolean;
  /** Error text from an external (API) failure, shown alongside client validation. */
  apiError?: string;
  submitLabel?: string;
  extraContent?: ReactNode;
  selectionIncomplete?: boolean;
}

export function InviteUserDialog({
  open,
  onOpenChange,
  onInvite,
  isLoading = false,
  roles,
  canInvitePending = true,
  canSetInitialPassword = true,
  invitationOptions,
  setupLabel,
  contactFieldsOptional = false,
  disableSubmitUntilValid = false,
  apiError,
  submitLabel,
  extraContent,
  selectionIncomplete = false,
}: InviteUserDialogProps) {
  const intl = useOptionalIntl();
  const hasRoles = !!roles && roles.length > 0;
  const [username, setUsername] = useState("");
  const [displayName, setDisplayName] = useState("");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [role, setRole] = useState("");
  const [error, setError] = useState<string>("");

  const bytes = passwordBytes(password);
  const passwordTooShort = bytes > 0 && bytes < MIN_PASSWORD_BYTES;
  const invalidUsername = !!username.trim() && !/^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$/.test(username.trim());
  const setup = canInvitePending && !password;
  const pending = setup && !email.trim() && invitationOptions?.setupLinks === false;
  const emailUnavailable = setup && !!email.trim() && !!invitationOptions && !invitationOptions.emailInvites;
  const liveError = disableSubmitUntilValid && passwordTooShort ? intl.formatMessage({ id: "web.components.ui.admin.invite_user_dialog.at_least_characters", defaultMessage: "At least {min} bytes in UTF-8.", description: "Invite user dialog: live validation under the password field while it is shorter than the minimum; {min} is the minimum UTF-8 byte count" }, { min: MIN_PASSWORD_BYTES }) : "";
  const submitDisabled =
    isLoading || selectionIncomplete || (hasRoles && !roles?.includes(role)) ||
    emailUnavailable || (setup && invitationOptions === null) ||
    (!canInvitePending && !password) || (!canSetInitialPassword && !!password) ||
    (disableSubmitUntilValid && (!username.trim() || invalidUsername || passwordTooShort));

  const handleInvite = () => {
    if (submitDisabled) return;
    setError("");
    if (!username.trim()) {
      setError(intl.formatMessage({ id: "web.components.ui.admin.invite_user_dialog.username_is_required", defaultMessage: "Username is required", description: "Invite user dialog: validation error when the username is empty" }));
      return;
    }
    if (!contactFieldsOptional) {
      if (!displayName.trim()) {
        setError(intl.formatMessage({ id: "web.components.ui.admin.invite_user_dialog.display_name_is_required", defaultMessage: "Display name is required", description: "Invite user dialog: validation error when the display name is empty" }));
        return;
      }
      if (!email.trim()) {
        setError(intl.formatMessage({ id: "web.components.ui.admin.invite_user_dialog.email_is_required", defaultMessage: "Email is required", description: "Invite user dialog: validation error when the email is empty" }));
        return;
      }
      if (!password.trim()) {
        setError(intl.formatMessage({ id: "web.components.ui.admin.invite_user_dialog.password_is_required", defaultMessage: "Password is required", description: "Invite user dialog: validation error when the initial password is empty" }));
        return;
      }
    }
    if (passwordTooShort) {
      setError(
        contactFieldsOptional
          ? intl.formatMessage({ id: "web.components.ui.admin.invite_user_dialog.at_least_characters", defaultMessage: "At least {min} bytes in UTF-8.", description: "Invite user dialog: live validation under the password field while it is shorter than the minimum; {min} is the minimum UTF-8 byte count" }, { min: MIN_PASSWORD_BYTES })
          : intl.formatMessage({ id: "web.components.ui.admin.invite_user_dialog.password_must_be_at_least_characters", defaultMessage: "Password must be at least {min} bytes in UTF-8", description: "Invite user dialog: validation error when the initial password is shorter than the minimum; {min} is the minimum UTF-8 byte count" }, { min: MIN_PASSWORD_BYTES }),
      );
      return;
    }
    if (hasRoles) {
      if (!roles?.includes(role)) return;
      onInvite?.(username.trim(), displayName, email.trim(), password, role);
    } else {
      onInvite?.(username.trim(), displayName, email.trim(), password);
    }
  };

  const handleClose = () => {
    if (isLoading) return;
    setUsername("");
    setDisplayName("");
    setEmail("");
    setPassword("");
    setRole("");
    setError("");
    onOpenChange(false);
  };

  const displayError = error || liveError || (disableSubmitUntilValid && invalidUsername && intl.formatMessage({
    id: "web.access.account_setup.invalid_username",
    defaultMessage: "Start with a letter or number. Use up to 64 letters, numbers, periods, underscores or hyphens.",
    description: "Validation for a new panel account name.",
  })) || (emailUnavailable && intl.formatMessage({
    id: "web.access.account_setup.email_unavailable",
    defaultMessage: "Email delivery is unavailable. Clear the email address or set an initial password if permitted.",
    description: "An email address was entered for a passwordless invitation without authorized delivery.",
  })) || apiError;
  const action = pending && setupLabel ? intl.formatMessage({
    id: "web.access.account_setup.create_pending",
    defaultMessage: "Create pending account",
    description: "Create an account awaiting a later setup link. No delivery is available now.",
  }) : setup && setupLabel ? setupLabel : submitLabel;

  return (
    <Modal isOpen={open} onOpenChange={handleClose}>
      <ModalBackdrop isDismissable={!isLoading} isKeyboardDismissDisabled={isLoading}>
        <ModalContainer>
          <ModalDialog className="w-full max-w-[480px] rounded-xl">
            <ModalHeader>
              <ModalHeading>{intl.formatMessage({ id: "web.components.ui.admin.invite_user_dialog.invite_user", defaultMessage: "Invite user", description: "Invite user dialog: heading and default submit button label" })}</ModalHeading>
            </ModalHeader>

            <ModalBody className="gap-3">

            <div className="flex flex-col gap-1.5">
              <Label htmlFor="invite-username" className="text-xs">{intl.formatMessage({ id: "web.components.ui.admin.invite_user_dialog.username", defaultMessage: "Username", description: "Invite user dialog: label above the username field" })}</Label>
              <Input
                id="invite-username"
                fullWidth
                value={username}
                onChange={(e) => setUsername(e.target.value)}
                placeholder={intl.formatMessage({ id: "web.components.ui.admin.invite_user_dialog.alice", defaultMessage: "alice", description: "Invite user dialog: example value shown inside the empty username field; a sample name, not a default value" })}
                disabled={isLoading}
              />
            </div>

            <div className="flex flex-col gap-1.5">
              <Label htmlFor="invite-display-name" className="text-xs">{intl.formatMessage({ id: "web.components.ui.admin.invite_user_dialog.display_name", defaultMessage: "Display name", description: "Invite user dialog: label above the display name field" })}</Label>
              <Input
                id="invite-display-name"
                fullWidth
                value={displayName}
                onChange={(e) => setDisplayName(e.target.value)}
                placeholder={intl.formatMessage({ id: "web.components.ui.admin.invite_user_dialog.alice_operator", defaultMessage: "Alice Operator", description: "Invite user dialog: example value shown inside the empty display name field; a sample name, not a default value" })}
                disabled={isLoading}
              />
            </div>

            <div className="flex flex-col gap-1.5">
              <Label htmlFor="invite-email" className="text-xs">{intl.formatMessage({ id: "web.components.ui.admin.invite_user_dialog.email", defaultMessage: "Email", description: "Invite user dialog: label above the email field" })}</Label>
              <Input
                id="invite-email"
                fullWidth
                value={email}
                onChange={(e) => setEmail(e.target.value)}
                placeholder={intl.formatMessage({ id: "web.components.ui.admin.invite_user_dialog.alice_example_com", defaultMessage: "alice@example.com", description: "Invite user dialog: example value shown inside the empty email field; a sample address, keep it as written" })}
                type="email"
                disabled={isLoading}
              />
            </div>

            {canSetInitialPassword && <div className="flex flex-col gap-1.5">
              <Label htmlFor="invite-password" className="text-xs">{intl.formatMessage({ id: "web.components.ui.admin.invite_user_dialog.initial_password", defaultMessage: "Initial password", description: "Invite user dialog: label above the initial password field, which can be left blank" })}</Label>
              <Input
                id="invite-password"
                fullWidth
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                placeholder={intl.formatMessage({ id: "web.components.ui.admin.invite_user_dialog.password_hint", defaultMessage: "At least {min} bytes in UTF-8", description: "Invite user dialog: password field placeholder; {min} is the minimum UTF-8 byte count" }, { min: MIN_PASSWORD_BYTES })}
                type="password"
                autoComplete="new-password"
                disabled={isLoading}
              />
            </div>}
            {contactFieldsOptional && setup && <Description className="text-sm leading-[21px] text-muted">
              <SetupHint options={invitationOptions} passwordAllowed={canSetInitialPassword} />
              {pending && <span className="block">{intl.formatMessage(m.pendingInvitation)}</span>}
            </Description>}

            {hasRoles && (
              <div>
                <PanelRoleSelect
                  id="invite-role"
                  label={intl.formatMessage({ id: "web.access.panel_access", defaultMessage: "Panel access", description: "Access supplied by a person's primary panel role" })}
                  roles={roles ?? []}
                  value={role}
                  onChange={setRole}
                  disabled={isLoading}
                  placeholder={intl.formatMessage({ id: "web.access.choose_access", defaultMessage: "Choose access", description: "Placeholder before selecting a person's access" })}
                />
              </div>
            )}

            {extraContent}
            {displayError && (<p className="text-xs text-danger" role="alert">{displayError}</p>)}
          </ModalBody>

          <ModalFooter className="flex-wrap flex items-center justify-end gap-2">
            <Button variant="ghost" size="sm" className="text-xs" onPress={handleClose} isDisabled={isLoading}>{intl.formatMessage({ id: "web.components.ui.admin.invite_user_dialog.cancel", defaultMessage: "Cancel", description: "Invite user dialog: button that closes the dialog without inviting the user; keep it short" })}</Button>
            <Button
              size="sm"
              variant="primary"
              className="text-xs"
              isDisabled={submitDisabled}
              onPress={handleInvite}
            >
              {isLoading ? intl.formatMessage({ id: "web.components.ui.admin.invite_user_dialog.inviting", defaultMessage: "Inviting…", description: "Invite user dialog: submit button label while the invite is in progress" }) : (action ?? intl.formatMessage({ id: "web.components.ui.admin.invite_user_dialog.invite_user", defaultMessage: "Invite user", description: "Invite user dialog: heading and default submit button label" }))}
            </Button>
            </ModalFooter>
          </ModalDialog>
        </ModalContainer>
      </ModalBackdrop>
    </Modal>
  );
}
