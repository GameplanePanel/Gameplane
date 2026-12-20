import { useState } from "react";
import { Button, Card, Input } from "@heroui/react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { defineMessages } from "react-intl";
import { canUseConfigSection, identityDenied, useMe } from "@/lib/auth";
import {
  ModRegistries,
  Notifications,
  type SinkSecretBody,
} from "@/lib/endpoints";
import {
  hasManagedRegistryReference,
  hasManagedSinkReference,
  isCredentialURL,
  type ModRegistryEntry,
  type NotifSink,
  type NotificationsCfg,
  type ModRegistriesCfg,
} from "@/lib/config";
import { useOptionalIntl } from "@/lib/i18n/format";
import { accessMessages } from "./accessMessages";

const labels = defineMessages({
  replace: {
    id: "web.access.replace_credential",
    defaultMessage: "Replace credential",
    description:
      "Replace the write-only credential for this saved registration or sink",
  },
  remove: {
    id: "web.access.remove_credential",
    defaultMessage: "Remove credential",
    description:
      "Remove the managed credential for this saved registration or sink",
  },
  test: {
    id: "web.access.test_delivery",
    defaultMessage: "Test delivery",
    description: "Send one test notification using its saved settings",
  },
  apiKey: {
    id: "web.access.api_key",
    defaultMessage: "API key",
    description: "Write-only mod provider key",
  },
  url: {
    id: "web.access.endpoint_url",
    defaultMessage: "Endpoint URL",
    description: "Write-only notification destination URL",
  },
  authorization: {
    id: "web.access.authorization_header",
    defaultMessage: "Authorization header",
    description: "Optional authorization header for a notification endpoint",
  },
  token: {
    id: "web.access.credential_token",
    defaultMessage: "Token",
    description: "Optional notification service token",
  },
  host: {
    id: "web.access.smtp_host",
    defaultMessage: "SMTP host",
    description: "SMTP server hostname",
  },
  port: {
    id: "web.access.smtp_port",
    defaultMessage: "SMTP port",
    description: "Optional SMTP server port",
  },
  username: {
    id: "web.access.smtp_user",
    defaultMessage: "SMTP username",
    description: "Optional SMTP account username",
  },
  password: {
    id: "web.access.smtp_password",
    defaultMessage: "SMTP password",
    description: "Optional write-only SMTP password",
  },
  from: {
    id: "web.access.smtp_from",
    defaultMessage: "Sender address",
    description: "Sender email address for SMTP delivery",
  },
  to: {
    id: "web.access.smtp_to",
    defaultMessage: "Recipient address",
    description: "Recipient email address for SMTP delivery",
  },
  tls: {
    id: "web.access.smtp_tls",
    defaultMessage: "TLS mode",
    description: "Optional SMTP encryption mode",
  },
  done: {
    id: "web.access.operation_saved",
    defaultMessage: "Operation completed",
    description: "The scoped credential operation completed successfully",
  },
});
type Field = Exclude<keyof SinkSecretBody, "kind"> | "apiKey";
type Target =
  | { name: string; sink: NotifSink }
  | { name: string; registry: ModRegistryEntry };
function fields(target: Target): Field[] {
  if ("registry" in target) return ["apiKey"];
  if (target.sink.kind === "smtp")
    return ["host", "port", "username", "password", "from", "to", "tls"];
  return target.sink.kind === "ntfy" ? ["url", "token"] : ["url", "authorization"];
}

function validReplacement(target: Target, draft: Partial<Record<Field, string>>) {
  if ("registry" in target) return !!draft.apiKey?.trim();
  if (target.sink.kind !== "smtp") return isCredentialURL(draft.url ?? "");
  return !!draft.host?.trim() && !!draft.from?.trim() && !!draft.to?.trim() &&
    ["", "starttls", "implicit", "none"].includes(draft.tls ?? "");
}

export function SectionCredentialActions({
  notifications,
  registries,
  testInSection = false,
}: {
  notifications?: NotificationsCfg;
  registries?: ModRegistriesCfg;
  testInSection?: boolean;
}) {
  return (
    <>
      {notifications?.sinks.map((s) => (
        <TargetActions key={s.name} target={{ name: s.name, sink: s }}
          managed={hasManagedSinkReference(s, notifications.sinks)} testInSection={testInSection} />
      ))}
      {registries?.registries.map((r) => (
        <TargetActions
          key={r.provider}
          target={{ name: r.provider, registry: r }}
          managed={hasManagedRegistryReference(r, registries.registries)}
        />
      ))}
    </>
  );
}

function TargetActions({ target, managed, testInSection }: { target: Target; managed: boolean; testInSection?: boolean }) {
  const { data: me, error } = useMe();
  if (!me || identityDenied(error)) return null;
  const section = "sink" in target ? "notifications" : "modRegistries";
  const replace = managed && canUseConfigSection(me, section, "replaceCredential");
  const remove = managed && canUseConfigSection(me, section, "removeCredential");
  const test = !testInSection && "sink" in target && Boolean(target.sink.configRef || target.sink.credentialReferenceConfigured) &&
    canUseConfigSection(me, section, "test");
  if (!replace && !remove && !test) return null;
  const kind = "sink" in target ? target.sink.kind : target.registry.provider;
  return <CredentialForm key={[me.id, kind, replace, remove, test].join("/")} target={target} replace={replace} remove={remove} test={test} />;
}

function CredentialForm({ target, replace, remove, test }: {
  target: Target;
  replace: boolean;
  remove: boolean;
  test: boolean;
}) {
  const intl = useOptionalIntl();
  const client = useQueryClient();
  const [form, setForm] = useState<"replace" | "remove">(),
    [draft, setDraft] = useState<Partial<Record<Field, string>>>({});
  const mutation = useMutation({
    gcTime: 0,
    mutationFn: async (op: "replace" | "remove" | "test") => {
      if ("sink" in target) {
        if (op === "test") {
          await Notifications.test(target.name);
          return;
        }
        if (op === "remove") {
          await Notifications.deleteSecret(target.name);
          return;
        }
        await Notifications.putSecret(target.name, {
          kind: target.sink.kind,
          ...draft,
        });
      } else if (op === "remove")
        await ModRegistries.deleteSecret(target.registry.provider);
      else
        await ModRegistries.putSecret(
          target.registry.provider,
          draft.apiKey ?? "",
        );
    },
    onSuccess: async () => {
      setDraft({});
      setForm(undefined);
      await client.invalidateQueries({ queryKey: ["config"] });
    },
  });
  const begin = (op: "replace" | "remove" | undefined) => {
    mutation.reset();
    setDraft({});
    setForm(op);
  };
  const canConfirm = !mutation.isPending && (form === "remove" ? remove : replace && validReplacement(target, draft));
  return (
    <Card role="group" aria-label={target.name} className="space-y-2 p-4">
      <strong className="wrap-anywhere">{target.name}</strong>
      {!form && (
        <div className="flex flex-wrap gap-2">
          {test && (
            <Button
              size="sm"
              variant="outline"
              isDisabled={mutation.isPending}
              onPress={() => mutation.mutate("test")}
            >
              {intl.formatMessage(labels.test)}
            </Button>
          )}
          {replace && (
            <Button
              size="sm"
              variant="outline"
              isDisabled={mutation.isPending}
              onPress={() => begin("replace")}
            >
              {intl.formatMessage(labels.replace)}
            </Button>
          )}
          {remove && (
            <Button
              size="sm"
              variant="ghost"
              isDisabled={mutation.isPending}
              onPress={() => begin("remove")}
            >
              {intl.formatMessage(labels.remove)}
            </Button>
          )}
        </div>
      )}
      {form && (
        <form
          className="space-y-3"
          onSubmit={(e) => {
            e.preventDefault();
            if (canConfirm) mutation.mutate(form);
          }}
        >
          {form === "replace" ? (
            fields(target).map((k) => (
              <label key={k} className="block">
                {intl.formatMessage(labels[k])}
                <Input
                  type={
                    [
                      "password",
                      "url",
                      "token",
                      "apiKey",
                      "authorization",
                    ].includes(k)
                      ? "password"
                      : "text"
                  }
                  autoComplete="off"
                  disabled={mutation.isPending}
                  value={draft[k] ?? ""}
                  required={["host", "from", "to", "url", "apiKey"].includes(k)}
                  onChange={(e) => setDraft({ ...draft, [k]: e.target.value })}
                />
              </label>
            ))
          ) : (
            <p>
              {intl.formatMessage(accessMessages.labelDetail, {label:intl.formatMessage(labels.remove),detail:target.name})}
            </p>
          )}
          <div className="flex gap-2">
            <Button
              variant="ghost"
              size="sm"
              isDisabled={mutation.isPending}
              onPress={() => begin(undefined)}
            >
              {intl.formatMessage(accessMessages.cancel)}
            </Button>
            <Button type="submit" size="sm" isDisabled={!canConfirm}>
              {intl.formatMessage(accessMessages.confirm)}
            </Button>
          </div>
        </form>
      )}
      {mutation.error && <p role="alert">{mutation.error.message}</p>}
      {mutation.isSuccess && (
        <p role="status">{intl.formatMessage(labels.done)}</p>
      )}
    </Card>
  );
}
