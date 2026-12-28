import { bindBrowserSession, sessionChanged } from "@/lib/browserSession";
import { APIError } from "@/lib/api";
import { Auth } from "@/lib/endpoints";

/** The proxy vouches for this person, but no role lets them in. */
export class SignInRefusedError extends APIError {}

/**
 * Signs in with the identity-aware proxy's token and binds this document to
 * the new session. Tabs take turns, and a tab that finds another one has
 * already signed in uses that session: a second sign-in would replace the
 * cookie and reset the first tab.
 */
export async function signInWithJWT(): Promise<void> {
  const signIn = async () => {
    if (!sessionChanged()) {
      await Auth.jwt().catch((error: unknown) => {
        if (error instanceof APIError && error.status === 403) throw new SignInRefusedError(403, error.body);
        throw error;
      });
    }
    bindBrowserSession();
  };
  // Web Locks needs a secure context; plain http falls back to no turns.
  if ("locks" in navigator) await navigator.locks.request("gameplane-jwt-sign-in", signIn);
  else await signIn();
}
