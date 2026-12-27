import { useState, type FormEvent } from "react";
import { Button, Input } from "@heroui/react";
import { ClusterField } from "@/components/clusters/ClusterSection";
import { api, APIError } from "@/lib/api";
import { useOptionalIntl } from "@/lib/i18n/format";
import { MAX_SETUP_BYTES, MIN_PASSWORD_BYTES, passwordBytes } from "@/lib/passwordLength";

export function AcceptMemberInvitation({token, onSignIn}: {token: string; onSignIn: () => void}) {
  const intl = useOptionalIntl();
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [done, setDone] = useState(false);
  const [error, setError] = useState("");
  const bytes = passwordBytes(password);
  const tooLong = bytes > MAX_SETUP_BYTES;
  const valid = !tooLong && bytes >= MIN_PASSWORD_BYTES;
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy || !valid) return;
    setBusy(true);
    setError("");
    try {
      await api("/auth/accept-invitation", {method:"POST", body:{token,password},cluster:"local"});
      setPassword("");
      setDone(true);
    } catch (err) {
      setError(err instanceof APIError && err.status === 403
        ? intl.formatMessage({id:"web.access.member_invite.link_invalid",defaultMessage:"This setup link is unavailable or has expired. Ask the person who invited you for a new link.",description:"A setup link is invalid, used, expired, or its account no longer supports enrollment"})
        : intl.formatMessage({id:"web.access.member_invite.setup_failed",defaultMessage:"Password setup could not finish. Try again.",description:"A temporary error occurred when setting the first password"}));
    } finally { setBusy(false); }
  }
  return <main className="flex min-h-full items-center justify-center bg-background px-4 py-12">
    <section className="w-full max-w-md space-y-4 rounded-xl border border-border bg-surface p-6">
      <h1 className="text-xl font-semibold">{intl.formatMessage({id:"web.access.member_invite.accept_title",defaultMessage:"Set up your Gameplane account",description:"Title for setting the first password from a member invitation link"})}</h1>
      {done ? <>
        <p role="status">{intl.formatMessage({id:"web.access.member_invite.password_set",defaultMessage:"Your password is ready. Sign in with your invited username.",description:"Confirms that the pending member used their one-time link"})}</p>
        <Button variant="primary" onPress={onSignIn}>{intl.formatMessage({id:"web.access.member_invite.go_sign_in",defaultMessage:"Go to sign in",description:"Return to ordinary sign-in after account setup"})}</Button>
      </> : <form className="space-y-4" onSubmit={event => void submit(event)}>
        <ClusterField label={intl.formatMessage({id:"web.access.member_invite.new_password",defaultMessage:"New password",description:"New member’s initial account password"})}
          hint={intl.formatMessage({id:"web.access.member_invite.password_length",defaultMessage:"Use at least {min} bytes in UTF-8.",description:"Minimum password length for first-time setup"}, {min:MIN_PASSWORD_BYTES})}>
          <Input fullWidth type="password" autoComplete="new-password" required readOnly={busy} value={password} onChange={event => setPassword(event.target.value)} />
        </ClusterField>
        {tooLong ? <p role="alert" className="text-sm text-danger">{intl.formatMessage({
          id:"web.access.member_invite.password_limit",defaultMessage:"Use a password of at most {limit, number} bytes.",description:"The initial password exceeds the server’s UTF-8 byte limit",
        }, {limit:MAX_SETUP_BYTES})}</p> : error && <p role="alert" className="text-sm text-danger">{error}</p>}
        <Button type="submit" variant="primary" isDisabled={busy || !valid}>{intl.formatMessage({id:"web.access.member_invite.set_password",defaultMessage:"Set password",description:"Complete initial account setup"})}</Button>
      </form>}
    </section>
  </main>;
}
