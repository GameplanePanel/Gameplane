import { Avatar, Card, Chip } from "@heroui/react";
import { Activity, CalendarDays, LogIn, Monitor } from "lucide-react";
import { defineMessages, type MessageDescriptor } from "react-intl";
import { useOptionalIntl } from "@/lib/i18n/format";

export interface PersonProfileData {
  id: number;
  username: string;
  displayName?: string;
  givenName?: string;
  familyName?: string;
  email?: string;
  avatarUrl?: string;
  suspended: boolean;
  providers: {kind: "local" | "oidc"; label?: string}[];
  createdAt: string;
  lastSignInAt?: string;
  activeSessions: number;
}

const descriptors = defineMessages({
  profile: {id:"web.access.profile.heading", defaultMessage:"Account profile", description:"Identity card on the person permissions page"},
  activity: {id:"web.access.profile.activity", defaultMessage:"Account activity", description:"Account creation, sign-in and session statistics"},
  username: {id:"web.access.profile.username", defaultMessage:"@{username}", description:"Account handle shown below the display name, with the sign-in username"},
  status: {id:"web.access.profile.status", defaultMessage:"{state, select, suspended {Suspended} pending {Pending} other {Active}}", description:"Account status on its profile"},
  givenName: {id:"web.access.profile.given_name", defaultMessage:"First name", description:"Given name explicitly provided by an identity provider"},
  familyName: {id:"web.access.profile.family_name", defaultMessage:"Last name", description:"Family name explicitly provided by an identity provider"},
  email: {id:"web.access.profile.email", defaultMessage:"Email", description:"Email address on an account profile"},
  method: {id:"web.access.profile.sign_in_method", defaultMessage:"Sign-in method", description:"Sign-in providers linked to this account"},
  local: {id:"web.access.profile.local_password", defaultMessage:"Local password", description:"A local password is available for this account"},
  oidc: {id:"web.access.profile.oidc", defaultMessage:"Single sign-on (OIDC)", description:"A linked OpenID Connect provider without a display name"},
  namedOidc: {id:"web.access.profile.named_oidc", defaultMessage:"{provider} (OIDC)", description:"Name of a linked OpenID Connect provider"},
  noMethod: {id:"web.access.profile.no_sign_in_method", defaultMessage:"Awaiting setup", description:"Account has no sign-in method yet"},
  missing: {id:"web.access.profile.not_provided", defaultMessage:"Not provided", description:"No email address is available for this account"},
  sessions: {id:"web.access.profile.active_sessions", defaultMessage:"Active sessions", description:"Number of currently valid browser sessions for this account"},
  created: {id:"web.access.profile.created", defaultMessage:"Created", description:"Time this user account was created"},
  lastSignIn: {id:"web.access.profile.last_sign_in", defaultMessage:"Last sign-in", description:"Most recent recorded successful sign-in for this account"},
  noSignIn: {id:"web.access.profile.no_recorded_sign_in", defaultMessage:"No recorded sign-in", description:"No successful sign-in is recorded for this account"},
});
const labels: Record<keyof typeof descriptors, MessageDescriptor> = descriptors;

function ProfileTime({value, fallback}: {value?: string; fallback: string}) {
  const intl = useOptionalIntl();
  const timestamp = value ? Date.parse(value) : NaN;
  if (!Number.isFinite(timestamp)) return <span className="font-normal text-muted">{fallback}</span>;
  return <time dateTime={value} title={intl.formatDate(timestamp, {dateStyle:"full", timeStyle:"long"})}>
    {intl.formatDate(timestamp, {dateStyle:"medium", timeStyle:"short"})}
  </time>;
}

export function PersonProfile({profile}: {profile: PersonProfileData}) {
  const intl = useOptionalIntl();
  const name = profile.displayName?.trim() || [profile.givenName, profile.familyName].filter(Boolean).join(" ") || profile.username;
  const words = name.trim().split(/\s+/u);
  const initials = (Array.from(words[0])[0] ?? "") + (words.length > 1 ? Array.from(words[words.length - 1])[0] : "");
  const state = profile.suspended ? "suspended" : profile.providers.length ? "active" : "pending";
  const methods = profile.providers.map(provider => provider.kind === "local" ? intl.formatMessage(labels.local) :
    provider.label ? intl.formatMessage(labels.namedOidc, {provider:provider.label}) : intl.formatMessage(labels.oidc));
  return <div className="grid min-w-0 gap-4 lg:grid-cols-[minmax(0,3fr)_minmax(0,2fr)]">
    <Card role="region" aria-label={intl.formatMessage(labels.profile)} className="min-w-0 gap-0 overflow-hidden rounded-xl border border-border bg-background p-0">
      <div className="flex items-center gap-3 border-b border-border bg-accent/5 p-4 sm:px-5">
        <Avatar aria-hidden="true" className="size-14 shrink-0 rounded-2xl sm:size-16">
          {profile.avatarUrl && <Avatar.Image src={profile.avatarUrl} alt="" referrerPolicy="no-referrer" crossOrigin="anonymous" className="object-cover" />}
          <Avatar.Fallback className="bg-accent/15 text-lg font-semibold text-accent">{initials.toLocaleUpperCase(intl.locale)}</Avatar.Fallback>
        </Avatar>
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1">
            <h3 className="wrap-anywhere text-lg font-semibold">{name}</h3>
            <Chip size="sm" variant="soft" color={state === "active" ? "success" : state === "suspended" ? "danger" : "default"}>
              {intl.formatMessage(labels.status, {state})}
            </Chip>
          </div>
          {name !== profile.username && <p className="mt-0.5 wrap-anywhere text-sm text-muted">{intl.formatMessage(labels.username, {username: profile.username})}</p>}
        </div>
      </div>
      <dl className="grid min-w-0 gap-x-4 gap-y-3 p-4 text-sm sm:grid-cols-2 sm:px-5">
        {profile.givenName && <div><dt className="text-xs text-muted">{intl.formatMessage(labels.givenName)}</dt><dd className="mt-1 wrap-anywhere">{profile.givenName}</dd></div>}
        {profile.familyName && <div><dt className="text-xs text-muted">{intl.formatMessage(labels.familyName)}</dt><dd className="mt-1 wrap-anywhere">{profile.familyName}</dd></div>}
        <div><dt className="text-xs text-muted">{intl.formatMessage(labels.email)}</dt><dd className="mt-1 wrap-anywhere">{profile.email || <span className="text-muted">{intl.formatMessage(labels.missing)}</span>}</dd></div>
        <div><dt className="text-xs text-muted">{intl.formatMessage(labels.method)}</dt><dd className="mt-1 wrap-anywhere">{methods.length ? intl.formatList(methods) : intl.formatMessage(labels.noMethod)}</dd></div>
      </dl>
    </Card>
    <Card role="region" aria-labelledby="person-activity-heading" className="min-w-0 gap-0 rounded-xl border border-border bg-background p-4 sm:px-5">
      <h3 id="person-activity-heading" className="flex items-center gap-2 text-base font-semibold"><Activity aria-hidden size={17} className="text-accent"/>{intl.formatMessage(labels.activity)}</h3>
      <dl className="mt-2 divide-y divide-border text-sm">
        <div className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1 py-2">
          <dt className="flex items-center gap-2 text-muted"><Monitor aria-hidden size={14}/>{intl.formatMessage(labels.sessions)}</dt>
          <dd className="font-semibold tabular-nums">{intl.formatNumber(profile.activeSessions)}</dd>
        </div>
        <div className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1 py-2">
          <dt className="flex items-center gap-2 text-muted"><CalendarDays aria-hidden size={14}/>{intl.formatMessage(labels.created)}</dt>
          <dd className="tabular-nums"><ProfileTime value={profile.createdAt} fallback={intl.formatMessage(labels.missing)} /></dd>
        </div>
        <div className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1 pt-2">
          <dt className="flex items-center gap-2 text-muted"><LogIn aria-hidden size={14}/>{intl.formatMessage(labels.lastSignIn)}</dt>
          <dd className="tabular-nums"><ProfileTime value={profile.lastSignInAt} fallback={intl.formatMessage(labels.noSignIn)} /></dd>
        </div>
      </dl>
    </Card>
  </div>;
}
