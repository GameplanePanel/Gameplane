import { useEffect, useId, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Button, Input } from "@heroui/react";
import { defineMessages } from "react-intl";
import { ClusterField } from "@/components/clusters/ClusterSection";
import { api } from "@/lib/api";
import { useOptionalIntl } from "@/lib/i18n/format";
import type { Enrollment } from "@/types";
import { AccessCheckbox } from "./AccessCheckbox";
import { accessMessages as m } from "./accessMessages";

export interface AccountDraft { username: string; id?: number; create?: boolean; email: string }
export type { Enrollment } from "@/types";
type Account = {id: number; username: string};

/** Verify the recipient and the delivery mode before rendering a one-time credential. */
export function matchesEnrollment(account: Enrollment, userId: number, mode: "email" | "manual") {
  if (!Number.isSafeInteger(userId) || userId <= 0 || account.userId !== userId) return false;
  if (account.status === "pending") return !account.setupUrl;
  if (mode === "email") return !account.setupUrl && ["emailed", "emailFailed", "sending"].includes(account.status);
  if (account.status !== "manual" || !account.setupUrl) return false;
  try {
    const url = new URL(account.setupUrl);
    return url.protocol === "https:" && !url.username && !url.password && !url.search &&
      url.pathname === "/login" && /^#invite=[A-Za-z0-9_-]+$/.test(url.hash);
  } catch {
    return false;
  }
}

export function AccountUsernameField({value, onChange, list, selected, hint}: {
  value: string; onChange: (username: string, id?: number) => void;
  list?: boolean; selected?: boolean; hint?: string;
}) {
  const intl = useOptionalIntl();
  const listId = useId();
  const [prefix, setPrefix] = useState("");
  const [open, setOpen] = useState(false);
  const [active, setActive] = useState(-1);
  const name = value.trim();
  useEffect(() => {
    const timer = setTimeout(() => setPrefix(name), 180);
    return () => clearTimeout(timer);
  }, [name]);
  const directory = useQuery({
    queryKey: ["users", "username-suggestions", prefix],
    queryFn: ({signal}) => api<Account[]>("/users?usernamePrefix=" + encodeURIComponent(prefix), {cluster: "local", signal}),
    enabled: !!list && open && !selected && !!prefix && name === prefix,
    retry: false, staleTime: 0, gcTime: 0,
  });
  const options = list && open && prefix === name && !directory.isError && !directory.isFetching ? directory.data ?? [] : [];
  const expanded = options.length > 0;
  const label = intl.formatMessage(m.username);
  function select(account: Account) {
    onChange(account.username, account.id);
    setActive(-1);
    setOpen(false);
  }
  return <div className="relative">
      <ClusterField label={label} hint={hint}>
        <Input fullWidth value={value} autoComplete="off" onFocus={() => setOpen(!selected)} onBlur={() => setOpen(false)}
          {...(list ? {role: "combobox", "aria-autocomplete": "list" as const, "aria-expanded": expanded,
            "aria-controls": listId, "aria-activedescendant": expanded && options[active] ? listId+"-"+options[active].id : undefined} : {})}
          onChange={event => { onChange(event.target.value); setActive(-1); setOpen(true); }}
          onKeyDown={event => {
            if (event.key === "Escape") { setOpen(false); setActive(-1); return; }
            if (!expanded) {
              if (list && name && !selected && (event.key === "ArrowDown" || event.key === "ArrowUp")) setOpen(true);
              return;
            }
            if (event.key === "ArrowDown" || event.key === "ArrowUp") {
              event.preventDefault();
              setActive(event.key === "ArrowDown" ? (active+1)%options.length : active <= 0 ? options.length-1 : active-1);
            }
            if (event.key === "Enter" && options[active]) { event.preventDefault(); select(options[active]); }
          }} />
      </ClusterField>
      {expanded && <ul role="listbox" id={listId} aria-label={label}
        className="absolute z-20 mt-1 max-h-48 w-full overflow-auto rounded-lg border border-border bg-surface p-1 shadow-lg">
        {options.map((account, i) => <li key={account.id} id={listId+"-"+account.id} role="option" aria-selected={i === active}
          onPointerDown={event => event.preventDefault()} onClick={() => select(account)}
          className="cursor-pointer rounded px-3 py-2 text-sm hover:bg-default/60 aria-selected:bg-default/60">{account.username}</li>)}
      </ul>}
    </div>;
}

export function MemberInviteAccount({value, onChange, list, invite, email, setup}: {
  value: AccountDraft; onChange: (value: AccountDraft) => void;
  list?: boolean; invite?: boolean; email?: boolean; setup?: boolean;
}) {
  const intl = useOptionalIntl();
  return <div className="space-y-2">
    <AccountUsernameField value={value.username} selected={!!value.id} list={list}
      onChange={(username, id) => onChange({username, id, email:""})} />
    {invite && !value.id && <AccessCheckbox selected={!!value.create} disabled={!value.username.trim()}
      onChange={create => onChange({...value, create, email:""})}>
      {intl.formatMessage({id:"web.access.member_invite.create_account",defaultMessage:"Create account with Assigned servers only",description:"Choose to create a new account with no panel permissions for this server invitation"})}
    </AccessCheckbox>}
    {invite && !value.id && value.create && <>
      {email && <ClusterField label={intl.formatMessage({id:"web.access.member_invite.email",defaultMessage:"Invitation email (optional)",description:"Email address for delivering a new member’s password setup link"})}>
        <Input fullWidth type="email" autoComplete="off" value={value.email} onChange={event => onChange({...value, email:event.target.value})} />
      </ClusterField>}
      {setup && <p className="text-xs text-muted">{intl.formatMessage({id:"web.access.member_invite.manual_hint",defaultMessage:"Without an email address, share the one-time setup link with the new member privately.",description:"How a new member can set their initial password without email"})}</p>}
      {!setup && !value.email.trim() && <p className="text-xs text-muted">{intl.formatMessage(m.pendingInvitation)}</p>}
    </>}
  </div>;
}

export function EnrollmentNotice({account, onRetry, busy, general}: {
  account: Enrollment; onRetry: () => void; busy?: boolean; general?: boolean;
}) {
  const intl = useOptionalIntl();
  if (account.status === "existing") return null;
  const messages = defineMessages({
    pending: {id:"web.access.member_invite.pending",defaultMessage:"The panel account is pending. An administrator can issue a setup link for this account from this server when password setup is enabled.",description:"A new account was prepared without a usable local credential"},
    manual: {id:"web.access.member_invite.manual",defaultMessage:"Share this one-time password setup link privately. It expires in one hour.",description:"Private handoff for a newly invited member"},
    emailed: {id:"web.access.member_invite.emailed",defaultMessage:"The password setup link was emailed to the new member. It expires in one hour.",description:"Confirmation of SMTP invitation delivery"},
    emailFailed: {id:"web.access.member_invite.email_failed",defaultMessage:"The panel account was created, but the invitation email could not be delivered.",description:"An account exists after an email delivery failure"},
    sending: {id:"web.access.member_invite.sending",defaultMessage:"An invitation email is being sent. Check delivery again in one minute.",description:"Delivery of the confirmed invitation is in progress"},
  });
  return <div className="space-y-2 rounded-lg border border-border p-3">
    <p role="status" className="text-sm">{general && account.status === "pending"
      ? intl.formatMessage({
          id: "web.access.account_setup.pending",
          defaultMessage: "The account is awaiting setup. An administrator can issue a link when password setup is available.",
          description: "General invitation receipt for an account without an active setup link.",
        })
      : intl.formatMessage(messages[account.status])}</p>
    {account.status === "manual" && account.setupUrl && <ClusterField label={intl.formatMessage({id:"web.access.member_invite.setup_link",defaultMessage:"Private setup link",description:"Copy this secret one-use link to the intended recipient"})}>
      <Input fullWidth readOnly value={account.setupUrl} onFocus={event => event.target.select()} />
    </ClusterField>}
    {(account.status === "emailFailed" || (!general && account.status === "sending")) && <Button variant="outline" size="sm" isDisabled={busy} onPress={onRetry}>{intl.formatMessage({id:"web.access.member_invite.retry_email",defaultMessage:"Retry invitation email",description:"Retry or confirm delivery of the pending account invitation"})}</Button>}
  </div>;
}

export function MemberSetup({renew, userId, mode}: {
  renew: () => Promise<Enrollment>; userId: number; mode: "manual" | "email";
}) {
  const intl = useOptionalIntl();
  const request = useMutation({mutationFn: async () => {
    const result = await renew();
    if (!result || !matchesEnrollment(result, userId, mode)) throw new Error(intl.formatMessage(m.denied));
    return result;
  }, gcTime:0});
  return <div className="space-y-2">
    <Button size="sm" variant="outline" isDisabled={request.isPending} onPress={() => request.mutate()}>
      {intl.formatMessage({id:"web.access.member_invite.manage_setup",defaultMessage:"Account setup",description:"Issue or check a pending member’s invitation to their original destination"})}
    </Button>
    {request.data && <EnrollmentNotice account={request.data} onRetry={() => request.mutate()} busy={request.isPending} />}
    {request.error && <p role="alert" className="text-sm text-danger">{request.error.message}</p>}
  </div>;
}
