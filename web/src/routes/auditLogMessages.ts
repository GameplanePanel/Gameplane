import { defineMessages, type MessageDescriptor } from "react-intl";

const descriptors = defineMessages({
  audit_log: { id: "web.routes.audit_log.audit_log", defaultMessage: "Audit log", description: "Audit log: page title at the top of the audit log screen; keep it short" },
  time: { id: "web.routes.audit_log.time", defaultMessage: "Time", description: "Audit log: column heading for when each event happened; keep it short" },
  action: { id: "web.routes.audit_log.action", defaultMessage: "Action", description: "Audit log: column heading for the action performed in each event; keep it short" },
  method: { id: "web.routes.audit_log.method", defaultMessage: "Method", description: "Audit log: column heading for the HTTP method of each request; keep it short" },
  access: { id: "web.routes.audit_log.access", defaultMessage: "Access", description: "Audit log: column heading for the access column of each event; keep it short" },
  refresh: { id: "web.routes.audit_log.refresh", defaultMessage: "Refresh", description: "Audit log: button that reloads the audit events; keep it short" },
  no_audit_events_yet: { id: "web.routes.audit_log.no_audit_events_yet", defaultMessage: "No audit events yet.", description: "Audit log: empty state when no events have been recorded" },
  scope: {
    id: "web.routes.audit_log.scope.scope",
    defaultMessage: "Audit scope",
    description: "Picker for the audit duties granted to this account",
  },
  panel: {
    id: "web.routes.audit_log.scope.panel",
    defaultMessage: "Entire panel",
    description: "Panel-wide audit trail in the audit scope picker",
  },
  description: {
    id: "web.routes.audit_log.scope.description",
    defaultMessage: "Events in the selected cluster or namespace, newest first.",
    description: "Summary of the redacted audit log for a workload scope",
  },
  total: {
    id: "web.routes.audit_log.scope.total",
    defaultMessage: "{count, plural, one {# event in this scope} other {# events in this scope}}",
    description: "Total number of events attributed to the selected scope across all pages",
  },
  subject: {
    id: "web.routes.audit_log.scope.subject",
    defaultMessage: "Subject",
    description: "Server or other resource affected by the operation in a scoped audit event",
  },
  newer: {
    id: "web.routes.audit_log.scope.newer",
    defaultMessage: "Newer",
    description: "Button to see the previous page of more recent audit events",
  },
  older: {
    id: "web.routes.audit_log.scope.older",
    defaultMessage: "Older",
    description: "Button to see the next page of older audit events",
  },
  outcome: {
    id: "web.routes.audit_log.scope.outcome",
    defaultMessage: "{outcome} · {status}",
    description: "Audit event result and HTTP status code in the scoped audit log",
  },
  unavailable: {
    id: "web.routes.audit_log.scope.unavailable",
    defaultMessage: "Audit events are unavailable for this scope.",
    description: "The selected audit scope was removed or its events could not be read",
  },
});

export const auditMessages: Record<keyof typeof descriptors, MessageDescriptor> = descriptors;
