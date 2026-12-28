import { bindBrowserSession, sessionChanged, takeSignInTurn } from "@/lib/browserSession";
import { APIError } from "@/lib/api";
import { Auth } from "@/lib/endpoints";

/** The proxy vouches for this person, but no role lets them in. */
export class SignInRefusedError extends APIError {}

/**
 * Signs in with the identity-aware proxy's token and binds this document to
 * the new session. Tabs take turns, and a tab that finds another one has
 * already signed in uses that session: a second sign-in would replace the
 * cookie and reset the first tab. Once signal aborts, the page no longer wants
 * this sign-in, and it must not replace one the person started since.
 */
export async function signInWithJWT(signal?: AbortSignal): Promise<void> {
  await takeSignInTurn(async () => {
    signal?.throwIfAborted();
    if (!sessionChanged()) {
      await Auth.jwt(signal).catch((error: unknown) => {
        if (error instanceof APIError && error.status === 403) throw new SignInRefusedError(403, error.body);
        throw error;
      });
    }
    bindBrowserSession();
  });
}
