import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { defineMessage } from "react-intl";
import {
  Button, Modal, ModalBackdrop, ModalBody, ModalContainer, ModalDialog,
  ModalFooter, ModalHeader, ModalHeading,
} from "@heroui/react";
import { api } from "@/lib/api";
import { can } from "@/lib/auth";
import { errorTextIntl } from "@/lib/errors";
import { useOptionalIntl } from "@/lib/i18n/format";
import type { Enrollment, User } from "@/types";
import { accessMessages as m } from "./accessMessages";
import { EnrollmentNotice, matchesEnrollment } from "./MemberInviteAccount";

export const accountSetupLabel = defineMessage({
  id: "web.access.account_setup.title",
  defaultMessage: "Account setup",
  description: "Action and dialog for issuing a pending account’s first password setup link.",
});

type SetupMode = NonNullable<User["enrollment"]>;
type Candidate = Pick<User, "id" | "username" | "enrollment" | "provider"> & {
  suspended?: boolean;
  localCredential?: boolean;
};
export interface SetupTarget { id: number; username: string; mode: SetupMode }

/** The API withholds enrollment for a different issuer or a changed account. */
export function renewalTarget(actor: User | undefined, person: Candidate | undefined): SetupTarget | undefined {
  if (!actor || !person || actor.id === person.id || person.suspended || person.localCredential ||
      (person.provider && person.provider !== "pending")) return;
  const manages = can(actor, "users:manage");
  if (!(can(actor, "users:lookup") || can(actor, "users:read")) || !(manages || can(actor, "users:invite"))) return;
  const mode = person.enrollment;
  if (mode === "email" || (mode === "manual" && (manages || can(actor, "users:create")))) {
    return {id: person.id, username: person.username, mode};
  }
}

interface Renewal {
  target: SetupTarget;
  /** Server membership invitations must renew through their original server UID. */
  renewMember?: () => Promise<Enrollment>;
}

export function AccountSetupDialog({ target, renewMember, initial, onClose }: Renewal & {
  /** No initial receipt for a renewal. Null means a malformed creation response. */
  initial?: Enrollment | null;
  onClose: () => void;
}) {
  const intl = useOptionalIntl();
  const client = useQueryClient();
  const [replacement, setReplacement] = useState<Enrollment | null>();
  const receipt = initial === null || replacement === undefined ? initial : replacement;
  const renew = useMutation({
    gcTime: 0,
    mutationFn: renewMember ?? (() => api<Enrollment>("/users/" + target.id + "/invitation", {method: "POST"})),
    onSuccess: account => {
      setReplacement(account ?? null);
      renew.reset();
      void client.invalidateQueries({queryKey: ["users"]});
    },
  });
  const issue = () => {
    if (!renew.isPending) renew.mutate();
  };
  const email = target.mode === "email";
  const confirm = receipt === undefined;
  return (
    <Modal isOpen onOpenChange={open => { if (!open && !renew.isPending) onClose(); }}>
      <ModalBackdrop isDismissable={!renew.isPending} isKeyboardDismissDisabled={renew.isPending}>
        <ModalContainer>
          <ModalDialog className="w-full max-w-md">
            <ModalHeader><ModalHeading>{intl.formatMessage(accountSetupLabel)}</ModalHeading></ModalHeader>
            <ModalBody className="space-y-3">
              {confirm ? (
                <p className="text-sm wrap-anywhere">{email
                  ? intl.formatMessage({
                      id: "web.access.account_setup.resend_hint",
                      defaultMessage: "Review {username}’s current access before sending a new setup link to the original email address. The new link expires in one hour. The previous link will stop working.",
                      description: "Ask before issuing a replacement link for {username} to the account’s original invitation email.",
                    }, {username: target.username})
                  : intl.formatMessage({
                      id: "web.access.account_setup.renew_hint",
                      defaultMessage: "Review {username}’s current access before sharing a new one-time link privately. The previous link will stop working.",
                      description: "Ask before creating a replacement private link for {username}.",
                    }, {username: target.username})}</p>
              ) : receipt && matchesEnrollment(receipt, target.id, target.mode) ? (
                <EnrollmentNotice general={!renewMember} account={receipt} busy={renew.isPending} onRetry={issue} />
              ) : (
                <p role="alert">{intl.formatMessage({
                  id: "web.access.account_setup.invalid_receipt",
                  defaultMessage: "The setup response could not be verified. Check the account before requesting another link.",
                  description: "A setup receipt is missing or does not match the intended account or delivery method.",
                })}</p>
              )}
              {renew.error && <p role="alert" className="text-sm text-danger">{errorTextIntl(intl, renew.error)}</p>}
            </ModalBody>
            <ModalFooter>
              {confirm ? <>
                <Button variant="ghost" isDisabled={renew.isPending} onPress={onClose}>{intl.formatMessage(m.cancel)}</Button>
                <Button variant="primary" isDisabled={renew.isPending} onPress={issue}>{email
                  ? intl.formatMessage({id:"web.access.account_setup.resend", defaultMessage:"Resend invitation", description:"Send the account’s setup link again by email."})
                  : intl.formatMessage({id:"web.access.account_setup.create_link", defaultMessage:"Create setup link", description:"Create a replacement private account setup link."})}</Button>
              </> : (
                <Button variant="primary" isDisabled={renew.isPending} onPress={onClose}>{intl.formatMessage({
                  id:"web.access.account_setup.done", defaultMessage:"Done", description:"Close the account setup receipt and discard any displayed private link.",
                })}</Button>
              )}
            </ModalFooter>
          </ModalDialog>
        </ModalContainer>
      </ModalBackdrop>
    </Modal>
  );
}

export function AccountSetupButton({ target, renewMember }: Renewal) {
  const intl = useOptionalIntl();
  const [open, setOpen] = useState(false);
  return <>
    <Button size="sm" variant={renewMember ? "outline" : "primary"} onPress={() => setOpen(true)}>{intl.formatMessage(accountSetupLabel)}</Button>
    {open && <AccountSetupDialog target={target} renewMember={renewMember} onClose={() => setOpen(false)} />}
  </>;
}
