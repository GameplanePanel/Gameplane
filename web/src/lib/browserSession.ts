// The API issues a fresh CSRF token with every browser session. A tab must
// not adopt another tab's token when an old editor or queued request runs.
function readToken() {
  const match = document.cookie.match(/(?:^|;\s*)gameplane_csrf=([^;]+)/);
  if (!match) return "";
  try {
    return decodeURIComponent(match[1]);
  } catch {
    // A malformed cookie cannot authenticate a write or prevent a fresh login.
    return "";
  }
}

let boundToken: string | undefined;

// Only the initial document and an explicit successful login can bind a session.
export function bindBrowserSession() {
  boundToken = readToken();
}

let lastSignIn: Promise<unknown> = Promise.resolve();

/**
 * Runs one sign-in at a time, so a slow background sign-in cannot replace the
 * cookies of a later one. Bind the new session inside signIn. Tabs take turns
 * too where Web Locks exists; plain http only orders this tab.
 */
export function takeSignInTurn<T>(signIn: () => Promise<T>): Promise<T> {
  if ("locks" in navigator) return navigator.locks.request("gameplane-sign-in", signIn);
  const result = lastSignIn.then(signIn);
  lastSignIn = result.catch(() => {});
  return result;
}

export function sessionChanged() {
  return boundToken !== undefined && readToken() !== boundToken;
}

export function csrfHeaders(): Record<string, string> {
  if (sessionChanged()) throw new DOMException("Session changed", "AbortError");
  return { "X-Gameplane-CSRF": boundToken ?? readToken() };
}

// A successful in-tab login can rebind the document while an earlier request
// is still in flight. Compare the original binding as well as the cookie.
export function watchSession() {
  const original = boundToken;
  return () => original !== boundToken || sessionChanged();
}

const responseChanged = new WeakMap<Response, () => boolean>();

// fetch resolves at the headers. Recheck at the end of the body as well,
// including error bodies and slow archive, profile and credential downloads.
export async function sessionBody<T>(response: Response, body: Promise<T>): Promise<T> {
  const changed = responseChanged.get(response);
  const value = await body;
  if (changed?.()) throw new DOMException("Session changed", "AbortError");
  return value;
}

export function createSessionDownload() {
  const changed = watchSession();
  return (url: string) => {
    if (changed()) return false;
    const link = document.createElement("a");
    link.href = url;
    link.download = "";
    link.rel = "noopener";
    document.body.appendChild(link);
    try {
      link.click();
    } finally {
      link.remove();
    }
    return true;
  };
}

// Keep both ordinary queries and raw responses in the original session.
// The server independently checks the header against the authenticated cookie.
export async function sessionFetch(path: string, init?: RequestInit) {
  if (sessionChanged()) throw new DOMException("Session changed", "AbortError");
  const changed = watchSession();
  const response = await fetch(path, init);
  if (changed()) {
    void response.body?.cancel().catch(() => {});
    throw new DOMException("Session changed", "AbortError");
  }
  responseChanged.set(response, changed);
  return response;
}
