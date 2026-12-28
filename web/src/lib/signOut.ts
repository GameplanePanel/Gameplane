import { appURL } from "@/lib/appURL";
import { Auth } from "@/lib/endpoints";

/**
 * Ends the session and leaves the dashboard: for the login page, or for the
 * identity-aware proxy's logout page when the proxy signed this person in.
 */
export async function signOut(): Promise<void> {
  const result = await Auth.logout().catch(() => undefined);
  location.assign(result?.redirect ?? appURL("/login"));
}
