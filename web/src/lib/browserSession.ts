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

export function sessionChanged() {
  return boundToken !== undefined && readToken() !== boundToken;
}

export function csrfHeaders(): Record<string, string> {
  if (sessionChanged()) throw new DOMException("Session changed", "AbortError");
  return { "X-Gameplane-CSRF": boundToken ?? readToken() };
}

// Keep both ordinary queries and raw responses in the original session.
// The server independently checks the header against the authenticated cookie.
export async function sessionFetch(path: string, init?: RequestInit) {
  if (sessionChanged()) throw new DOMException("Session changed", "AbortError");
  const original = boundToken;
  const response = await fetch(path, init);
  if (boundToken !== original || sessionChanged()) {
    void response.body?.cancel().catch(() => {});
    throw new DOMException("Session changed", "AbortError");
  }
  return response;
}
