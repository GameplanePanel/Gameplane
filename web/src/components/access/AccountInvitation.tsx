import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Button,
  Card,
  Modal,
  ModalBackdrop,
  ModalContainer,
  ModalDialog,
  ModalBody,
  ModalHeading,
  ModalHeader,
} from "@heroui/react";
import {
  InviteUserDialog,
  type InviteUserDialogProps,
} from "@/components/ui/admin/InviteUserDialog";
import { useOptionalIntl } from "@/lib/i18n/format";
import { useFleetServers, type FleetTarget } from "@/lib/fleet";
import { api, createRequestClient } from "@/lib/api";
import { describeGrant, type Grant } from "@/lib/serverAccess";
import { GrantEffects } from "./GrantEffects";
import {
  DecisionChanges,
  groupGrants,
  type Change,
  type MemberOptions,
} from "./ServerMembers";
import { EditorFooter } from "./ScopeAccess";
import { accessMessages as m } from "./accessMessages";

interface Selection extends FleetTarget {
  roleIds: string[];
  grants: Grant[];
}
interface Account {
  username: string;
  displayName?: string;
  email?: string;
  password?: string;
  role: string;
}
interface Impact {
  preview: string;
  targets: { uid: string; decisions: Change[] }[];
}
const path = "/users/invitations";
const identity = (t: FleetTarget) =>
  JSON.stringify([t.cluster, t.namespace, t.uid]);

export function AccountInvitation(props: InviteUserDialogProps) {
  const intl = useOptionalIntl(),
    client = useQueryClient();
  const [adding, setAdding] = useState(false),
    [targets, setTargets] = useState<Selection[]>([]);
  const [review, setReview] = useState<{
    account: Account;
    targets: Selection[];
    impact: Impact;
  }>();
  const preview = useMutation({
    mutationFn: (account: Account) =>
      api<Impact>(path + "/preview", {
        cluster: "local",
        method: "POST",
        body: { account, targets },
      }),
    onSuccess: (impact, account) => setReview({ impact, account, targets }),
  });
  const save = useMutation({
    mutationFn: () =>
      api<{ id: number }>(path, {
        cluster: "local",
        method: "POST",
        body: {
          account: review!.account,
          targets: review!.targets,
          preview: review!.impact.preview,
        },
      }),
    onSuccess: async () => {
      await client.invalidateQueries({ queryKey: ["users"] });
      await client.invalidateQueries({ queryKey: ["access"] });
      props.onOpenChange(false);
    },
  });
  return (
    <>
      <InviteUserDialog
        {...props}
        open={props.open && !review}
        isLoading={props.isLoading || preview.isPending}
        selectionIncomplete={targets.some(
          (t) => t.roleIds.length + t.grants.length === 0,
        )}
        apiError={preview.error?.message ?? props.apiError}
        submitLabel={
          targets.length ? intl.formatMessage(m.preview) : props.submitLabel
        }
        extraContent={
          adding ? (
            <TargetPicker targets={targets} onChange={setTargets} />
          ) : (
            <Button size="sm" variant="outline" onPress={() => setAdding(true)}>
              {intl.formatMessage({
                id: "web.access.add_server",
                defaultMessage: "Add server access",
                description:
                  "Add optional direct server grants to the invitation",
              })}
            </Button>
          )
        }
        onInvite={(username, displayName, email, password, role) => {
          if (!targets.length || !role) {
            props.onInvite?.(username, displayName, email, password, role);
            return;
          }
          preview.mutate({
            username,
            displayName: displayName || undefined,
            email: email || undefined,
            password: password || undefined,
            role,
          });
        }}
      />
      {review && (
        <Modal
          isOpen
          onOpenChange={(open) => {
            if (!open) setReview(undefined);
          }}
        >
          <ModalBackdrop>
            <ModalContainer>
              <ModalDialog className="max-w-2xl">
                <ModalHeader>
                  <ModalHeading>{intl.formatMessage(m.preview)}</ModalHeading>
                </ModalHeader>
                <ModalBody className="space-y-3">
                  <p>
                    {intl.formatMessage(m.labelDetail, {label:review.account.username,detail:review.account.role})}
                  </p>
                  {review.targets.map((t, i) => (
                    <div key={identity(t)}>
                      <h4 className="font-mono text-sm">
                        {[t.cluster, t.namespace, t.name, t.uid].join(" / ")}
                      </h4>
                      <DecisionChanges
                        changes={review.impact.targets[i]?.decisions ?? []}
                      />
                    </div>
                  ))}
                  <EditorFooter
                    ready={!save.error}
                    busy={save.isPending || preview.isPending}
                    error={save.error ?? preview.error}
                    onPreview={() => {
                      save.reset();
                      preview.mutate(review.account);
                    }}
                    onSave={() => save.mutate()}
                    onCancel={() => {
                      save.reset();
                      setReview(undefined);
                    }}
                  />
                </ModalBody>
              </ModalDialog>
            </ModalContainer>
          </ModalBackdrop>
        </Modal>
      )}
    </>
  );
}

function TargetPicker({
  targets,
  onChange,
}: {
  targets: Selection[];
  onChange: (targets: Selection[]) => void;
}) {
  const intl = useOptionalIntl(),
    inventory = useFleetServers();
  const [selected, setSelected] = useState("");
  return (
    <fieldset className="space-y-2">
      <legend className="text-sm font-semibold">
        {intl.formatMessage(m.serverAccess)}
      </legend>
      <select
        aria-label={intl.formatMessage(m.serverAccess)}
        className="block w-full rounded border border-border bg-surface p-2"
        value={selected}
        onChange={(e) => setSelected(e.target.value)}
      >
        <option value="">
          {intl.formatMessage({
            id: "web.access.choose_server",
            defaultMessage: "Choose a server",
            description:
              "Blank option before selecting the exact server for a direct grant",
          })}
        </option>
        {inventory.data?.items
          .filter(
            (i) =>
              i.target.uid &&
              !targets.some((t) => identity(t) === identity(i.target)),
          )
          .map(({ target: t }) => (
            <option key={identity(t)} value={identity(t)}>
              {[t.cluster, t.namespace, t.name].join(" / ")}
            </option>
          ))}
      </select>
      <Button
        size="sm"
        variant="outline"
        isDisabled={!selected}
        onPress={() => {
          const item = inventory.data?.items.find(
            (i) => identity(i.target) === selected,
          );
          if (item) {
            onChange([...targets, { ...item.target, roleIds: [], grants: [] }]);
            setSelected("");
          }
        }}
      >
        {intl.formatMessage(m.add)}
      </Button>
      {inventory.error && <p role="alert">{inventory.error.message}</p>}
      {targets.map((t) => (
        <TargetAssignment
          key={identity(t)}
          target={t}
          onChange={(v) =>
            onChange(
              targets.map((existing) =>
                identity(existing) === identity(t) ? v : existing,
              ),
            )
          }
          onRemove={() =>
            onChange(
              targets.filter((existing) => identity(existing) !== identity(t)),
            )
          }
        />
      ))}
    </fieldset>
  );
}
function TargetAssignment({
  target: t,
  onChange,
  onRemove,
}: {
  target: Selection;
  onChange: (t: Selection) => void;
  onRemove: () => void;
}) {
  const intl = useOptionalIntl();
  const [mode, setMode] = useState("");
  const opts = useQuery({
    queryKey: [
      "invitation-options",
      ...[t.cluster, t.namespace, t.name, t.uid],
    ],
    queryFn: ({signal}) => createRequestClient(t, signal).api<MemberOptions>(
      "/servers/" + encodeURIComponent(t.name) + "/access/members/options",
    ),
    enabled: !!t.uid && !!t.namespace,
    retry: false,
  });
  const [custom, setCustom] = useState<Grant[]>([]);
  const canInvite = !opts.isError && opts.data?.uid === t.uid && opts.data.management?.invite;
  return (
    <Card
      role="group"
      aria-label={[t.cluster, t.namespace, t.name, t.uid].join(" / ")}
      className="space-y-2 p-3"
    >
      <div className="flex justify-between">
        <strong>{[t.cluster, t.namespace, t.name, t.uid].join(" / ")}</strong>
        <Button size="sm" variant="ghost" onPress={onRemove}>
          {intl.formatMessage(m.remove)}
        </Button>
      </div>
      {opts.isPending ? (
        <p>{intl.formatMessage(m.loading)}</p>
      ) : !canInvite ? (
        <p role="alert">{intl.formatMessage(m.denied)}</p>
      ) : (
        <>
          <div className="flex gap-3">
            {(["named", "custom"] as const).map((k) => (
              <label key={k} className="inline-flex items-center gap-2">
                <input
                  type="radio"
                  checked={mode === k}
                  onChange={() => {
                    setMode(k);
                    setCustom([]);
                    onChange({ ...t, roleIds: [], grants: [] });
                  }}
                />
                {intl.formatMessage(m[k])}
              </label>
            ))}
          </div>
          {mode === "named" &&
            opts.data?.roles.map((r) => (
              <label key={r.id} className="flex items-center gap-2 text-sm">
                <input
                  type="checkbox"
                  checked={t.roleIds.includes(r.id)}
                  onChange={(e) =>
                    onChange({
                      ...t,
                      roleIds: e.target.checked
                        ? [...t.roleIds, r.id]
                        : t.roleIds.filter((id) => id !== r.id),
                    })
                  }
                />
                {r.name}
              </label>
            ))}
          {mode === "custom" &&
            opts.data?.grants.map((g) => {
              const key = describeGrant(g);
              return (
                <label key={key} className="flex items-center gap-2 text-xs">
                  <input
                    type="checkbox"
                    checked={custom.some((v) => describeGrant(v) === key)}
                    onChange={(e) => {
                      const next = e.target.checked
                        ? [...custom, g]
                        : custom.filter((v) => describeGrant(v) !== key);
                      setCustom(next);
                      onChange({ ...t, grants: groupGrants(next) });
                    }}
                  />
                  {key}
                </label>
              );
            })}
          {mode === "custom" && <GrantEffects actions={custom.map(g => g.action)} />}
        </>
      )}
    </Card>
  );
}
