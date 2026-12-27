import { Button, Input } from "@heroui/react";
import { useOptionalIntl } from "@/lib/i18n/format";
import { selectorFieldLabel } from "@/lib/settingFields";
import {
  grantKey,
  type Grant,
  type Selector,
  type ServerAction,
} from "@/lib/serverAccess";
import { accessMessages as m } from "./accessMessages";
import { GrantEffects } from "./GrantEffects";
import { actionLabel, grantLabel } from "./actionLabels";
import { AccessSelect } from "./AccessSelect";
import { AccessCheckbox } from "./AccessCheckbox";
import { PermissionPicker, toggleChoices, type PermissionChoice } from "./PermissionPicker";
import { serverPermissionGroups, templatePermissionGroups } from "./serverPermissionGroups";
import { validSelectors } from "./policySelectors";

type GrantChoice = PermissionChoice & ({action: ServerAction} | {templateGrant: Grant});

function plainField(selector: Selector) {
  return selector.template || selector.definition ? undefined : selector.field;
}

export function GrantList({ grants }: { grants?: Grant[] | null }) {
  const intl = useOptionalIntl();
  return grants?.length ? (
    <>
      <ul className="space-y-1 break-words text-sm">
        {grants.map((g) => <li key={grantKey(g)}>{grantLabel(intl, g)}</li>)}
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
  disabled,
  single = false,
  onChange,
}: {
  actions: ServerAction[];
  grants: Grant[];
  templateGrants?: Grant[];
  disabled?: boolean;
  single?: boolean;
  onChange: (grants: Grant[]) => void;
}) {
  const intl = useOptionalIntl();
  function update(item: Grant) {
    onChange(grants.map((g) => (grantKey(g) === grantKey(item) ? item : g)));
  }
  const published = new Map(templateGrants?.map(g => [grantKey(g), g]));
  const qualified = new Map(published);
  for (const selected of grants) {
    if (selected.templatePermission) qualified.set(grantKey(selected), selected);
  }
  const choices: GrantChoice[] = actions.map(action => ({
    id: action.id, action, label: actionLabel(intl, action.id), groups: serverPermissionGroups(intl, action.id),
  }));
  if (templateGrants) {
    for (const [key, grant] of qualified) {
      choices.push({id: key, label: grantLabel(intl, grant), templateGrant: grant, groups: templatePermissionGroups(intl, grant, false)});
    }
  }
  const choiceKey = (grant: Grant) => grant.templatePermission ? grantKey(grant) : grant.action;
  const selected = new Set(grants.map(choiceKey));
  const partial = new Set<string>();
  for (const action of actions) {
    if (single || !action.fields?.length || !selected.has(action.id)) continue;
    const grant = grants.find(g => choiceKey(g) === action.id);
    const fields = new Set(grant?.selectors?.map(plainField));
    if (action.fields.some(field => !fields.has(field))) {
      selected.delete(action.id);
      partial.add(action.id);
    }
  }
  function toggleActions(items: ServerAction[], checked: boolean) {
    const added: Grant[] = items.map(action => ({action: action.id}));
    const next = toggleChoices(grants, added, checked, choiceKey);
    if (!checked || single) return onChange(next);
    const fields = new Map(items.map(action => [action.id, action.fields]));
    onChange(next.map(grant => {
      const options = fields.get(choiceKey(grant));
      if (!options?.length) return grant;
      const selectors = grant.selectors ?? [];
      const existing = new Set(selectors.map(plainField));
      return {...grant, selectors: [...selectors, ...options.filter(field => !existing.has(field)).map(field => ({field}))]};
    }));
  }
  return (
    <fieldset className="space-y-2" disabled={disabled}>
      <legend className="font-medium">{intl.formatMessage(m.actions)}</legend>
      <GrantEffects actions={grants.map(g => g.action)} />
      {grants.filter(grant=>!grant.templatePermission && !actions.some(item=>item.id===grant.action)).map(grant=>
        <AccessCheckbox key={grantKey(grant)} selected disabled={disabled}
          description={intl.formatMessage(m.selectionUnavailable)}
          onChange={()=>onChange(grants.filter(existing=>existing!==grant))}>
          {grantLabel(intl,grant)}
        </AccessCheckbox>)}
      <PermissionPicker choices={choices} selected={selected} partial={partial} disabled={disabled} searchLabel={intl.formatMessage(m.filter)}
        canToggleGroup={items => items.every(item => "action" in item || published.has(item.id))}
        onToggle={single ? undefined : (items, checked) => {
          const templates = items.flatMap(item => "templateGrant" in item ? [item.templateGrant] : []);
          if (templates.length) {
            const identity = (grant: Grant) => JSON.stringify([grant.templatePermission?.template, grant.templatePermission?.id]);
            const edited = new Set(templates.map(identity));
            const others = grants.filter(grant => !grant.templatePermission || !edited.has(identity(grant)));
            onChange(checked ? [...others, ...templates] : others);
          } else {
            toggleActions(items.flatMap(item => "action" in item ? [item.action] : []), checked);
          }
        }}
        renderChoice={item => {
            if ("templateGrant" in item) {
              const g = item.templateGrant;
              const ref = g.templatePermission!;
              return <AccessCheckbox selected={selected.has(item.id)} disabled={disabled} onChange={checked => {
                const others = grants.filter(other => other.templatePermission?.template !== ref.template || other.templatePermission.id !== ref.id);
                onChange(checked ? [...others, g] : others);
              }}>
                {item.label}{!published.has(item.id) && <small className="block text-muted">{intl.formatMessage(m.permissionWithdrawn)}</small>}
              </AccessCheckbox>;
            }
            const a = item.action;
            const current = grants.find((g) => !g.templatePermission && g.action === a.id);
            const selectors = current?.selectors ?? [];
            const fields = single ? undefined : a.fields;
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
                <AccessCheckbox selected={selected.has(a.id)} mixed={partial.has(a.id)} disabled={disabled}
                    onChange={() => toggleActions([a], !selected.has(a.id))}
                  >
                  {item.label}
                </AccessCheckbox>
                {!!fields?.length && <div className="ms-6 border-s border-border ps-3">
                  {fields.map(field => {
                    const active = selectors.some(s => plainField(s) === field);
                    return <AccessCheckbox key={field} selected={active} disabled={disabled} onChange={checked => {
                      const next = checked ? [...selectors, {field}] : selectors.filter(s => plainField(s) !== field);
                      if (!next.length) toggleActions([a], false);
                      else if (current) update({...current, selectors:next});
                      else onChange([...grants, {action:a.id, selectors:next}]);
                    }}>{selectorFieldLabel(intl, a.id, field)}</AccessCheckbox>;
                  })}
                </div>}
                {current && !!a.required?.length && (
                  <p className="ml-5 text-xs text-muted">
                    {intl.formatMessage(m.labelDetail, {label:intl.formatMessage(m.prerequisites),detail:intl.formatList(a.required.map(id => actionLabel(intl, id)))})}
                  </p>
                )}
                {current && a.selectorKind && (
                  <div className="ml-5 space-y-2">
                    {!selectors.length && <p className="text-xs text-muted">{single ? intl.formatMessage({
                      id:"web.access.block_all_targets", defaultMessage:"With no selectors, this Block denies the action on every matching target.",
                      description:"An empty Block selector list denies the entire action in this scope",
                    }) : intl.formatMessage({
                      id: "web.access.picker.selector_needed",
                      defaultMessage: "Add a selector to choose what this permission covers.",
                      description: "An action with no field, path or command selected grants access to nothing",
                    })}</p>}
                    {!validSelectors(a,selectors) && <p className="text-xs text-danger">{intl.formatMessage({
                      id:"web.access.invalid_selectors",defaultMessage:"Check each selector for missing fields, invalid values or duplicates.",
                      description:"A server role or Block selector has an invalid shape",
                    })}</p>}
                    {selectors.map((s, i) => {
                      if (s.field && fields?.includes(s.field) && plainField(s)) return null;
                      const key =
                        a.selectorKind === "path"
                          ? "path"
                          : a.selectorKind === "field"
                            ? "field"
                            : "actionId";
                      return (
                        <div className="grid gap-2 sm:grid-cols-2" key={i}>
                          {key === "field" && a.fields?.length && (!s.field || a.fields.includes(s.field)) ? (
                            <AccessSelect label={intl.formatMessage(m.field)} disabled={disabled}
                              value={s.field ?? ""} onChange={(field) => changeSelector(i, { field })}
                              options={a.fields.map(id => ({ id, name: selectorFieldLabel(intl, a.id, id) }))} />
                          ) : <label className="text-xs">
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
                          </label>}
                          {key === "path" && (
                            <AccessSelect label={intl.formatMessage(m.pathMode)} disabled={disabled}
                              value={s.mode ?? "exact"} onChange={(mode) => changeSelector(i, {mode})}
                              options={["exact", "subtree"].map((id) => ({
                                id, name: intl.formatMessage(id === "exact" ? m.exact : m.subtree),
                              }))} />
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
          }} />
    </fieldset>
  );
}
