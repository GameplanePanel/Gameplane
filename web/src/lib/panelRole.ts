import { defineMessages, type IntlShape } from "react-intl";

export const ASSIGNED_SERVERS_ONLY = "@assigned-servers-only";

export function isPanelRoleDefinition(role: { name: string }): boolean {
  return role.name !== ASSIGNED_SERVERS_ONLY;
}

const messages = defineMessages({
  assigned: {
    id: "web.access.assigned_servers_only",
    defaultMessage: "Assigned servers only",
    description: "Explicit choice giving an account zero panel permissions",
  },
  hint: {
    id: "web.access.assigned_servers_only_hint",
    defaultMessage: "Sign in and use explicitly assigned servers.",
    description: "Explains the primary role that grants no panel-wide permissions",
  },
});

export function panelRoleLabel(intl: IntlShape, role: string): string {
  return role === ASSIGNED_SERVERS_ONLY ? intl.formatMessage(messages.assigned) : role;
}

export function assignedServersOnlyHint(intl: IntlShape): string {
  return intl.formatMessage(messages.hint);
}
