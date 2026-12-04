import { Input } from "@heroui/react";
import { ClusterField } from "@/components/clusters/ClusterSection";
import { api } from "@/lib/api";
import { can } from "@/lib/auth";
import { useOptionalIntl } from "@/lib/i18n/format";
import type { User } from "@/types";
import { accessMessages as m } from "./accessMessages";

export function canLookupAccounts(me: User | undefined) {
  return can(me, "users:lookup") || can(me, "users:read");
}

export function lookupAccount(username: string) {
  return api<{id: number; username: string}>("/users/lookup?username=" + encodeURIComponent(username.trim()), {cluster: "local"});
}

export function isValidAccount(value: string, byName: boolean) {
  return byName ? Boolean(value.trim()) : Number.isSafeInteger(Number(value)) && Number(value) > 0;
}

export function AccessAccountField({byName, value, onChange, selectedId}: {
  byName: boolean;
  value: string;
  onChange: (value: string) => void;
  selectedId?: number;
}) {
  const intl = useOptionalIntl();
  const selectedAccount = selectedId !== undefined && byName
    ? intl.formatMessage({id: "web.access.current_account", defaultMessage: "Current account: #{id}", description: "Identifies the current account on an existing Block when editing by exact username"}, {id: selectedId})
    : undefined;
  return (
    <ClusterField label={byName ? intl.formatMessage(m.username) : intl.formatMessage({
      id: "web.access.account_id", defaultMessage: "Account ID", description: "Exact account number for the selected person",
    })} hint={selectedAccount}>
      <Input type={byName ? "text" : "number"} min={byName ? undefined : 1}
        value={value} onChange={(event) => onChange(event.target.value)} />
    </ClusterField>
  );
}
