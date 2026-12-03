import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Button, Card } from "@heroui/react";
import { Link } from "@tanstack/react-router";
import { api } from "@/lib/api";
import { useOptionalIntl } from "@/lib/i18n/format";
import type { Grant } from "@/lib/serverAccess";
import { accessMessages as m } from "./accessMessages";
import { GrantList } from "./GrantEditor";
import { BindingForm } from "./ScopeAccess";
import { ASSIGNED_SERVERS_ONLY } from "@/components/ui/admin/InviteUserDialog";

interface Binding {
  roleName: string;
  cluster: string;
  namespace: string;
  registrationUid: string;
  namespaceUid?: string;
  kind: string;
}
interface Member {
  cluster: string;
  namespace: string;
  server: string;
  serverUid: string;
  assignment: { roleIds: string[]; grants: Grant[] };
}
interface Person {
  primary: { role: string; source: string };
  bindings: Binding[];
  memberships: Member[];
}
export function PersonAccess({
  id,
  name,
  onClose,
}: {
  id: number;
  name?: string;
  onClose: () => void;
}) {
  const intl = useOptionalIntl();
  const queryClient = useQueryClient();
  const [revoking, setRevoking] = useState<Binding>();
  const query = useQuery({
    queryKey: ["access", "people", id],
    queryFn: () => api<Person>(`/access/people/${id}`, { cluster: "local" }),
    refetchInterval: 10_000,
    retry: false,
  });
  const person = query.isError ? undefined : query.data;
  const bindingCurrent =
    !!revoking &&
    person?.bindings.some(
      (b) =>
        b.kind === "workload" &&
        b.roleName === revoking.roleName &&
        b.cluster === revoking.cluster &&
        b.namespace === revoking.namespace &&
        b.registrationUid === revoking.registrationUid &&
        b.namespaceUid === revoking.namespaceUid,
    );
  useEffect(() => {
    if (revoking && !bindingCurrent) setRevoking(undefined);
  }, [revoking, bindingCurrent]);
  if (revoking && bindingCurrent) {
    return (
      <BindingForm
        operation="revoke"
        cluster={revoking.cluster}
        namespace={revoking.namespace}
        userId={id}
        role={revoking.roleName}
        roles={[]}
        onCancel={() => setRevoking(undefined)}
        onSave={async () => {
          await queryClient.invalidateQueries({ queryKey: ["access"] });
          setRevoking(undefined);
        }}
      />
    );
  }
  return (
    <div className="space-y-4">
      <div className="flex items-center justify-between">
        <h2 className="text-lg font-semibold">
          {intl.formatMessage(m.labelDetail, {label:name ?? intl.formatMessage(m.accountNumber,{id}),detail:intl.formatMessage(m.personAccess)})}
        </h2>
        <Button size="sm" variant="ghost" onPress={onClose}>
          {intl.formatMessage({
            id: "web.access.back_people",
            defaultMessage: "Back to users",
            description: "Return to the account directory",
          })}
        </Button>
      </div>
      {query.isError ? (
        <p role="alert">{query.error.message}</p>
      ) : !person ? (
        <p>{intl.formatMessage(m.loading)}</p>
      ) : (
        <>
          <Card className="space-y-2 p-4">
            <h3 className="font-semibold">{intl.formatMessage(m.panel)}</h3>
            <span>
              {intl.formatMessage(m.labelDetail, {label:person.primary.role === ASSIGNED_SERVERS_ONLY
                ? intl.formatMessage({
                    id: "web.access.assigned_servers_only",
                    defaultMessage: "Assigned servers only",
                    description:
                      "Explicit choice giving an account zero panel permissions",
                  })
                : person.primary.role,detail:person.primary.source})}
            </span>
          </Card>
          <Card className="space-y-2 p-4">
            <h3 className="font-semibold">{intl.formatMessage(m.scopes)}</h3>
            {person.bindings
              .filter((b) => b.kind === "workload")
              .map((b) => (
                <div
                  role="group"
                  aria-label={b.roleName}
                  key={[b.cluster, b.namespace, b.roleName].join("/")}
                  className="flex items-center justify-between gap-2"
                >
                  <div>
                    <Link
                      to="/clusters/$clusterId"
                      params={{ clusterId: b.cluster }}
                      search={{
                        tab: "access",
                        ns: b.namespace === "*" ? undefined : b.namespace,
                      }}
                      className="text-accent"
                    >
                      {intl.formatMessage(m.labelDetail, {label:[b.cluster,b.namespace].join(" / "),detail:b.roleName})}
                    </Link>
                    <p className="font-mono text-xs text-muted">
                      {[b.registrationUid, b.namespaceUid]
                        .filter(Boolean)
                        .join(" / ")}
                    </p>
                  </div>
                  <Button
                    size="sm"
                    variant="ghost"
                    onPress={() => setRevoking(b)}
                  >
                    {intl.formatMessage(m.remove)}
                  </Button>
                </div>
              ))}
            {!person.bindings.some((b) => b.kind === "workload") && (
              <span>{intl.formatMessage(m.none)}</span>
            )}
          </Card>
          <Card className="divide-y divide-border p-4">
            <h3 className="pb-2 font-semibold">
              {intl.formatMessage(m.serverAccess)}
            </h3>
            {person.memberships.map((member) => (
              <div className="py-2" key={member.serverUid}>
                <Link
                  className="text-accent"
                  to="/servers/$name"
                  params={{ name: member.server }}
                  search={{
                    cluster: member.cluster,
                    ns: member.namespace,
                    access: "members",
                    uid: member.serverUid,
                  }}
                >
                  {[member.cluster,member.namespace,member.server].join(" / ")}
                </Link>
                <p className="font-mono text-xs text-muted">
                  {member.serverUid}
                </p>
                {!!member.assignment.roleIds?.length && (
                  <p>{member.assignment.roleIds.join(", ")}</p>
                )}
                {!!member.assignment.grants?.length && (
                  <GrantList grants={member.assignment.grants} />
                )}
              </div>
            ))}
            {!person.memberships.length && (
              <span>{intl.formatMessage(m.none)}</span>
            )}
          </Card>
        </>
      )}
    </div>
  );
}
