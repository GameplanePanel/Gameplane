import { useState } from "react";
import { Button, Input } from "@heroui/react";
import { useOptionalIntl } from "@/lib/i18n/format";
import {
  describeGrant,
  grantKey,
  type Grant,
  type Selector,
  type ServerAction,
} from "@/lib/serverAccess";
import { accessMessages as m } from "./accessMessages";
import { GrantEffects } from "./GrantEffects";

export function GrantList({ grants }: { grants?: Grant[] | null }) {
  const intl = useOptionalIntl();
  return grants?.length ? (
    <>
      <ul className="space-y-1 break-words font-mono text-xs">
        {grants.map((g) => <li key={grantKey(g)}>{describeGrant(g)}</li>)}
      </ul>
      <GrantEffects actions={grants.map(g => g.action)} />
    </>
  ) : (
    <span className="text-muted">{intl.formatMessage(m.none)}</span>
  );
}

export function GrantEditor({
  actions,
  grants,
  templateGrants,
  onChange,
}: {
  actions: ServerAction[];
  grants: Grant[];
  templateGrants?: Grant[];
  onChange: (grants: Grant[]) => void;
}) {
  const intl = useOptionalIntl();
  const [search, setSearch] = useState("");
  function update(item: Grant) {
    onChange(grants.map((g) => (grantKey(g) === grantKey(item) ? item : g)));
  }
  const published = new Map(templateGrants?.map(g => [grantKey(g), g]));
  const qualified = new Map(published);
  for (const selected of grants) {
    if (selected.templatePermission) qualified.set(grantKey(selected), selected);
  }
  return (
    <fieldset className="space-y-2">
      <legend className="font-medium">{intl.formatMessage(m.actions)}</legend>
      <GrantEffects actions={grants.map(g => g.action)} />
      <Input
        value={search}
        onChange={(e) => setSearch(e.target.value)}
        aria-label={intl.formatMessage(m.filter)}
        placeholder={intl.formatMessage(m.filter)}
      />
      <div className="max-h-96 overflow-auto rounded-xl border border-border p-3">
        {actions
          .filter((a) =>
            a.id.toLowerCase().includes(search.trim().toLowerCase()),
          )
          .map((a) => {
            const current = grants.find((g) => !g.templatePermission && g.action === a.id);
            const selectors = current?.selectors ?? [];
            function changeSelector(i: number, patch: Partial<Selector>) {
              if (current)
                update({
                  ...current,
                  selectors: selectors.map((s, k) =>
                    k === i ? { ...s, ...patch } : s,
                  ),
                });
            }
            return (
              <div
                key={a.id}
                className="border-b border-border py-2 last:border-b-0"
              >
                <label className="flex items-center gap-2 font-mono text-sm">
                  <input
                    type="checkbox"
                    checked={!!current}
                    onChange={(e) =>
                      onChange(
                        e.target.checked
                          ? [...grants, { action: a.id }]
                          : grants.filter((g) => g !== current),
                      )
                    }
                  />
                  {a.id}
                </label>
                {current && !!a.required?.length && (
                  <p className="ml-5 text-xs text-muted">
                    {intl.formatMessage(m.labelDetail, {label:intl.formatMessage(m.prerequisites),detail:a.required.join(", ")})}
                  </p>
                )}
                {current && a.selectorKind && (
                  <div className="ml-5 space-y-2">
                    {selectors.map((s, i) => {
                      const key =
                        a.selectorKind === "path"
                          ? "path"
                          : a.selectorKind === "field"
                            ? "field"
                            : "actionId";
                      return (
                        <div className="grid gap-2 sm:grid-cols-2" key={i}>
                          <label className="text-xs">
                            {intl.formatMessage(
                              key === "path"
                                ? m.path
                                : key === "field"
                                  ? m.field
                                  : m.command,
                            )}
                            <Input
                              fullWidth
                              value={s[key] ?? ""}
                              onChange={(e) =>
                                changeSelector(i, { [key]: e.target.value })
                              }
                            />
                          </label>
                          {key === "path" && (
                            <label className="text-xs">
                              {intl.formatMessage(m.pathMode)}
                              <select
                                className="block w-full rounded border border-border bg-surface p-2"
                                value={s.mode ?? "exact"}
                                onChange={(e) =>
                                  changeSelector(i, { mode: e.target.value })
                                }
                              >
                                <option value="exact">
                                  {intl.formatMessage(m.exact)}
                                </option>
                                <option value="subtree">
                                  {intl.formatMessage(m.subtree)}
                                </option>
                              </select>
                            </label>
                          )}
                          <label className="text-xs">
                            {intl.formatMessage(m.template)}
                            <Input
                              fullWidth
                              value={s.template ?? ""}
                              onChange={(e) =>
                                changeSelector(i, {
                                  template: e.target.value || undefined,
                                })
                              }
                            />
                          </label>
                          <label className="text-xs">
                            {intl.formatMessage(m.definition)}
                            <Input
                              fullWidth
                              value={s.definition ?? ""}
                              onChange={(e) =>
                                changeSelector(i, {
                                  definition: e.target.value || undefined,
                                })
                              }
                            />
                          </label>
                          <Button
                            size="sm"
                            variant="ghost"
                            onPress={() =>
                              update({
                                ...current,
                                selectors: selectors.filter((_, k) => k !== i),
                              })
                            }
                          >
                            {intl.formatMessage(m.remove)}
                          </Button>
                        </div>
                      );
                    })}
                    <Button
                      size="sm"
                      variant="outline"
                      onPress={() =>
                        update({
                          ...current,
                          selectors: [
                            ...selectors,
                            a.selectorKind === "path"
                              ? { path: "", mode: "exact" }
                              : {},
                          ],
                        })
                      }
                    >
                      {intl.formatMessage(m.addSelector)}
                    </Button>
                  </div>
                )}
              </div>
            );
          })}
        {templateGrants && qualified.size > 0 && (
          <fieldset className="mt-3 space-y-2">
            <legend className="font-medium">{intl.formatMessage(m.templatePermissions)}</legend>
            {[...qualified].filter(([, g]) => describeGrant(g).toLowerCase().includes(search.trim().toLowerCase())).map(([key, g]) => {
              const ref = g.templatePermission!;
              const selected = grants.some(item => grantKey(item) === key);
              return (
                <label key={key} className="flex items-start gap-2 break-words font-mono text-sm">
                  <input type="checkbox" checked={selected} onChange={e => {
                    const others = grants.filter(item => item.templatePermission?.template !== ref.template || item.templatePermission.id !== ref.id);
                    onChange(e.target.checked ? [...others, g] : others);
                  }} />
                  <span>{describeGrant(g)}{!published.has(key) && <small className="block text-muted">{intl.formatMessage(m.permissionWithdrawn)}</small>}</span>
                </label>
              );
            })}
          </fieldset>
        )}
      </div>
    </fieldset>
  );
}
