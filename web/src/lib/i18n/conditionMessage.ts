import type { IntlShape } from "react-intl";

import { useOptionalIntl } from "./format";

// Operator condition messages (spec 019 T057, contracts/server-messages.md §5).
// The operator writes an English message on each condition and, when that
// message interpolates values, the same values in status.conditionArgs[type].
// The catalog holds one condition.<type>.<reason> entry (lower-cased) per reason.

export interface ConditionLike {
  type: string;
  reason?: string;
  message?: string;
}

export type ConditionArgs = Record<string, Record<string, string>>;

// Only the detail projection supplies a current, independently authorized UID.
// A name in the operator's message alone is not a navigation target.
export function addressConflictTarget(args?: ConditionArgs) {
  const row = args?.AddressAssignment;
  if (typeof row?.serverUID !== "string" || !row.serverUID || row.serverUID.trim() !== row.serverUID ||
      typeof row.server !== "string" || typeof row.address !== "string" || !row.address) return;
  const parts = row.server.split("/");
  if (parts.length > 2 || parts.some(s => s.length > 63 || !/^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$/.test(s))) return;
  const [namespace, name] = parts.length === 1 ? [undefined, parts[0]] : parts;
  return { namespace, name, uid: row.serverUID, address: row.address };
}

export function conditionMessageId(type: string, reason: string): string {
  return `condition.${type.toLowerCase()}.${reason.toLowerCase()}`;
}

// English locales keep the operator's own message: the catalog English is a
// normalized text that can differ from what the operator wrote (it drops the
// detail of a failed backup, for example), and the English must not change.
// The pseudo-language en-XA still uses the catalog, so layout tests see it.
function keepsOperatorText(locale: string): boolean {
  const tag = locale.toLowerCase();
  return tag !== "en-xa" && (tag === "en" || tag.startsWith("en-"));
}

type CatalogMessage = IntlShape["messages"][string];

// takesArguments reports whether a catalog message has a placeholder. Compiled
// messages are AST arrays whose literal elements have type 0.
function takesArguments(message: CatalogMessage): boolean {
  if (typeof message === "string") return message.includes("{");
  return message.some((element) => element.type !== 0);
}

// conditionMessageText returns the condition's message in the active language:
// the catalog entry for its reason, formatted with the operator's arguments,
// or the operator's English message when the language is English, the catalog
// has no entry, or the entry needs arguments the operator did not record.
export function conditionMessageText(
  intl: IntlShape,
  condition: ConditionLike | undefined,
  conditionArgs?: ConditionArgs,
): string | undefined {
  if (!condition) return undefined;
  const english = condition.message;
  if (condition.type === "AddressAssignment") {
    const cause = conditionArgs?.AddressAssignment?.cause;
    if (condition.reason === "AddressInUse" && !addressConflictTarget(conditionArgs)) {
      return intl.formatMessage({
        id: "web.routes.tabs.settings.networking.address_hidden",
        defaultMessage: "The requested address is already in use.",
        description: "Load balancer conflict when no other server can be linked",
      });
    }
    if (condition.reason === "AllocationFailed" && cause === "allocation_failed") {
      return intl.formatMessage({
        id: "web.routes.tabs.settings.networking.allocation_failed",
        defaultMessage: "The address manager could not allocate an address.",
        description: "Load balancer failure when the provider diagnostic is private",
      });
    }
    if (condition.reason === "AllocationFailed" && cause === "pool_exhausted") {
      return intl.formatMessage({
        id: "web.routes.tabs.settings.networking.pool_exhausted",
        defaultMessage: "The requested pool has no available addresses.",
        description: "Load balancer allocation failed because no addresses remain in the pool",
      });
    }
    if (condition.reason === "PoolNotFound" && cause === "pool_missing") {
      return intl.formatMessage({
        id: "web.routes.tabs.settings.networking.pool_missing",
        defaultMessage: "The requested address pool was not found.",
        description: "Load balancer failure without a verified pool name",
      });
    }
  }
  if (!condition.reason || keepsOperatorText(intl.locale)) return english;
  const id = conditionMessageId(condition.type, condition.reason);
  const message: CatalogMessage | undefined = Object.hasOwn(intl.messages, id) ? intl.messages[id] : undefined;
  if (message === undefined) return english;
  const args = conditionArgs?.[condition.type];
  if (!args && takesArguments(message)) return english;
  const text: unknown = intl.formatMessage(
    { id, description: "Operator condition; text and note come from the condition.* catalog entry" },
    args,
  );
  return typeof text === "string" ? text : english;
}

// useConditionMessage is conditionMessageText bound to the active intl instance.
export function useConditionMessage(condition: ConditionLike | undefined, conditionArgs?: ConditionArgs): string | undefined {
  return conditionMessageText(useOptionalIntl(), condition, conditionArgs);
}
