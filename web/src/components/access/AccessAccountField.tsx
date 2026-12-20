import { Input } from "@heroui/react";
import { ClusterField } from "@/components/clusters/ClusterSection";
import { api } from "@/lib/api";
import { can, identityDenied, useMe } from "@/lib/auth";
import { useOptionalIntl } from "@/lib/i18n/format";
import type { User } from "@/types";
import { AccountUsernameField } from "./MemberInviteAccount";

export function canLookupAccounts(me: User | undefined) {
  return can(me, "users:lookup") || can(me, "users:read");
}

export function lookupAccount(username: string) {
  return api<{id: number; username: string}>("/users/lookup?username=" + encodeURIComponent(username.trim()), {cluster: "local"});
}

export function isValidAccount(value: string, byName: boolean) {
  return byName ? /^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$/.test(value.trim()) :
    /^[1-9]\d*$/.test(value) && Number.isSafeInteger(Number(value));
}

export function AccessAccountField({byName, value, onChange, selectedId}: {
  byName: boolean;
  value: string;
  onChange: (value: string) => void;
  selectedId?: number;
}) {
  const intl = useOptionalIntl();
  const principal = useMe();
  const selectedAccount = selectedId !== undefined && byName
    ? intl.formatMessage({id: "web.access.current_account", defaultMessage: "Current account: #{id}", description: "Identifies the current account on an existing Block when editing by exact username"}, {id: selectedId})
    : undefined;
  if (byName) return <AccountUsernameField value={value} onChange={onChange} hint={selectedAccount}
    list={!identityDenied(principal.error) && (can(principal.data,"users:list") || can(principal.data,"users:read"))} />;
  return (
    <ClusterField label={intl.formatMessage({
      id: "web.access.account_id", defaultMessage: "Account ID", description: "Exact account number for the selected person",
    })} hint={selectedAccount}>
      <Input type="number" min={1}
        value={value} onChange={(event) => onChange(event.target.value)} />
    </ClusterField>
  );
}
