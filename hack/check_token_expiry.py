#!/usr/bin/env python3
"""check_token_expiry.py: open an issue before a CI token expires.

Run daily by .github/workflows/token-expiry.yaml. For every secret named in
CHECK_TOKENS it asks the GitHub API when the token expires (the
`github-authentication-token-expiration` response header). For every OVH API
credential named in CHECK_OVH_CREDENTIALS it asks the OVH API
(`GET /auth/currentCredential`). Then:

  - expires within WARN_DAYS days, already refused, malformed, or not set
        -> open one issue, unless one is already open for that secret;
  - valid for longer
        -> close the issue left open for that secret, so the next expiry
           gets a new one.

An OVH credential with none of its secrets set is skipped: it is optional.

A token value is only ever sent to the API it belongs to (of an OVH credential,
the application secret only signs the request and is not sent at all). It is
never printed and never part of an issue. An API failure that says nothing about the token
(network error, 5xx, rate limit) fails the run instead of opening an issue.

Environment:
  CHECK_TOKENS       space-separated secret names; each value is read from the
                     environment variable of the same name
  CHECK_OVH_CREDENTIALS
                     space-separated secret name prefixes (optional); the
                     credential is read from <prefix>_ENDPOINT,
                     <prefix>_APPLICATION_KEY, <prefix>_APPLICATION_SECRET and
                     <prefix>_CONSUMER_KEY
  GITHUB_TOKEN       token with issues: write (unused with --dry-run)
  GITHUB_REPOSITORY  owner/repo
  ISSUE_ASSIGNEE     login the issue is assigned to (optional)
Flags:
  --dry-run          report the state of each token without touching issues
"""

import hashlib
import http.client
import json
import os
import re
import sys
import time
import urllib.error
import urllib.request
from dataclasses import dataclass
from datetime import datetime, timezone
from pathlib import Path

API = "https://api.github.com"
EXPIRY_HEADER = "github-authentication-token-expiration"
WARN_DAYS = 3
ATTEMPTS = 3
OVH_APIS = {
    "ovh-eu": "https://api.eu.ovhcloud.com/1.0",
    "ovh-ca": "https://api.ca.ovhcloud.com/1.0",
    "ovh-us": "https://api.us.ovhcloud.com/1.0",
}
OVH_PARTS = ("ENDPOINT", "APPLICATION_KEY", "APPLICATION_SECRET", "CONSUMER_KEY")
BOT_LOGIN = "github-actions[bot]"
WORKFLOWS = Path(__file__).resolve().parent.parent / ".github" / "workflows"


@dataclass(frozen=True)
class TokenState:
    """What the provider says about one token."""

    status: str  # "valid", "refused", "malformed" or "missing"
    expires: datetime | None = None
    provider: str = "GitHub"


def request(method, path, token, body=None):
    """Call the GitHub API; return (status, headers, decoded JSON body)."""
    headers = {
        "Authorization": f"Bearer {token}",
        "Accept": "application/vnd.github+json",
        "X-GitHub-Api-Version": "2022-11-28",
    }
    return send(method, API + path, headers, body)


def send(method, url, headers, body=None):
    """Send one HTTP request; return (status, headers, decoded JSON body)."""
    data = None if body is None else json.dumps(body).encode()
    for attempt in range(1, ATTEMPTS + 1):
        req = urllib.request.Request(
            url,
            data=data,
            method=method,
            headers={**headers, "User-Agent": "gameplane-token-expiry"},
        )
        try:
            with urllib.request.urlopen(req, timeout=30) as resp:
                return resp.status, resp.headers, json.load(resp)
        except urllib.error.HTTPError as err:
            # Only reads are retried: a POST that failed late may have worked.
            if err.code < 500 or method != "GET" or attempt == ATTEMPTS:
                return err.code, err.headers, None
        except (OSError, http.client.HTTPException):
            if method != "GET" or attempt == ATTEMPTS:
                raise
        time.sleep(2 * attempt)
    raise AssertionError("unreachable")


def parse_expiry(value):
    """Parse the header: `2027-01-24 15:20:00 UTC` or `... +0100`."""
    value = value.strip()
    if value.endswith(" UTC"):
        value = value[: -len("UTC")] + "+0000"
    return datetime.strptime(value, "%Y-%m-%d %H:%M:%S %z").astimezone(timezone.utc)


def token_state(token, repo):
    """Ask GitHub whether the token is accepted and when it expires."""
    if not token:
        return TokenState("missing")
    # http.client would reject such a value with an error that quotes it.
    if not re.fullmatch(r"[!-~]+", token):
        return TokenState("malformed")
    status, headers, _ = request("GET", f"/repos/{repo}", token)
    if status == 401:
        return TokenState("refused")
    if status != 200:
        raise RuntimeError(f"GitHub answered HTTP {status}; cannot tell the token's state")
    expiry = headers.get(EXPIRY_HEADER)
    return TokenState("valid", parse_expiry(expiry) if expiry else None)


def ovh_state(parts):
    """Ask OVH about a credential, given its OVH_PARTS values in order.

    Returns None when none of them is set: the credential is optional.
    """
    parts = [part.strip() for part in parts]
    if not any(parts):
        return None
    if not all(parts):
        return TokenState("missing", provider="OVH")
    if not all(re.fullmatch(r"[!-~]+", part) for part in parts):
        return TokenState("malformed", provider="OVH")
    endpoint, app_key, app_secret, consumer_key = parts
    if endpoint not in OVH_APIS:
        raise RuntimeError(f"the endpoint is not one of {', '.join(OVH_APIS)}")
    base = OVH_APIS[endpoint]
    # OVH rejects a signature whose time is off, so use its own clock.
    status, _, timestamp = send("GET", f"{base}/auth/time", {})
    if status != 200:
        raise RuntimeError(f"OVH answered HTTP {status} when asked for the time")
    url = f"{base}/auth/currentCredential"
    # The scheme OVH requires; the trailing "++" holds the empty request body.
    signed = f"{app_secret}+{consumer_key}+GET+{url}++{timestamp}"
    headers = {
        "X-Ovh-Application": app_key,
        "X-Ovh-Consumer": consumer_key,
        "X-Ovh-Timestamp": str(timestamp),
        "X-Ovh-Signature": "$1$" + hashlib.sha1(signed.encode()).hexdigest(),
    }
    status, _, credential = send("GET", url, headers)
    # 400 is a wrong signature, so a wrong application secret.
    if status in (400, 401, 403):
        return TokenState("refused", provider="OVH")
    if status != 200:
        raise RuntimeError(f"OVH answered HTTP {status}; cannot tell the credential's state")
    if credential.get("status") != "validated":
        return TokenState("refused", provider="OVH")
    expiration = credential.get("expiration")
    expires = datetime.fromisoformat(expiration).astimezone(timezone.utc) if expiration else None
    return TokenState("valid", expires, "OVH")


def needs_issue(state, now):
    """Calendar days, so the warning comes at least WARN_DAYS days ahead."""
    if state.status != "valid":
        return True
    if state.expires is None:
        return False
    return (state.expires.date() - now.date()).days <= WARN_DAYS


def describe(name, state):
    """One line on the token's state, safe to print."""
    if state.status == "missing":
        if state.provider == "OVH":
            return f"{name} is incomplete: at least one of its secrets is not set"
        return f"{name} is not set"
    if state.status == "refused":
        return f"{name} is refused by {state.provider}: it expired or was revoked"
    if state.status == "malformed":
        return f"{name} is not a valid token: it holds a space, a line break or a special character"
    if state.expires is None:
        return f"{name} works and has no expiry date"
    return f"{name} works and expires on {state.expires:%Y-%m-%d %H:%M} UTC"


def marker(name):
    """Hidden text that ties an issue to its secret."""
    return f"<!-- token-expiry:{name} -->"


def workflows_using(name, directory=WORKFLOWS):
    """File names of the workflows that read the secret."""
    pattern = re.compile(rf"\bsecrets\.{re.escape(name)}\b")
    return sorted(
        path.name
        for path in directory.glob("*.y*ml")
        if path.name != "token-expiry.yaml" and pattern.search(path.read_text(encoding="utf-8"))
    )


def issue_title(name, state):
    if state.status == "missing":
        return f"CI token {name} is not set"
    if state.status in ("refused", "malformed"):
        return f"CI token {name} does not work"
    return f"CI token {name} expires on {state.expires:%Y-%m-%d}"


def renewal_steps(name, state, repo):
    settings = f"https://github.com/{repo}/settings/secrets"
    if state.provider == "OVH":
        return f"""1. Create a new token on [OVH's token page](https://eu.api.ovh.com/createToken/) (the address for `ovh-eu`), with the rights listed under OVH in [docs/dns.md](https://github.com/{repo}/blob/master/docs/dns.md#ovh).
2. Save its three values as `{name}_APPLICATION_KEY`, `{name}_APPLICATION_SECRET` and `{name}_CONSUMER_KEY` in the [Actions secrets]({settings}/actions). `{name}_ENDPOINT` stays the same."""
    return f"""1. Open [your fine-grained tokens](https://github.com/settings/personal-access-tokens), pick the token and choose **Regenerate token**.
2. Save the new value as `{name}` in the [Actions secrets]({settings}/actions).
3. Save the same value as `{name}` in the [Dependabot secrets]({settings}/dependabot), if it is set there. This check cannot read Dependabot secrets, so it does not notice when that copy is old."""


def issue_body(name, state, repo):
    secret = f"{name}_CONSUMER_KEY" if state.provider == "OVH" else name
    used_by = "\n".join(f"- `{wf}`" for wf in workflows_using(secret)) or "- none found"
    return f"""{marker(name)}
{describe(name, state)}.

These workflows use it:

{used_by}

To renew it:

{renewal_steps(name, state, repo)}

The daily `token expiry` workflow closes this issue once the new Actions secret works. To check at once, start that workflow by hand.
"""


def find_open_issue(name, repo, token):
    """Number of the open issue this workflow made for the secret, or None."""
    page = 1
    while True:
        status, _, issues = request(
            "GET",
            f"/repos/{repo}/issues?state=open&creator={BOT_LOGIN.replace('[', '%5B').replace(']', '%5D')}"
            f"&per_page=100&page={page}",
            token,
        )
        if status != 200:
            raise RuntimeError(f"listing issues failed: HTTP {status}")
        for issue in issues:
            if "pull_request" not in issue and marker(name) in (issue.get("body") or ""):
                return issue["number"]
        if len(issues) < 100:
            return None
        page += 1


def write(method, path, token, body, expected):
    status, _, result = request(method, path, token, body)
    if status != expected:
        raise RuntimeError(f"{method} {path} failed: HTTP {status}")
    return result


def sync_issue(name, state, now, repo, token, assignee):
    """Open or close the secret's issue; return what was done."""
    existing = find_open_issue(name, repo, token)
    if needs_issue(state, now):
        if existing:
            return f"issue #{existing} is already open"
        body = {"title": issue_title(name, state), "body": issue_body(name, state, repo)}
        if assignee:
            body["assignees"] = [assignee]
        created = write("POST", f"/repos/{repo}/issues", token, body, 201)
        return f"opened issue #{created['number']}"
    if existing:
        write(
            "POST",
            f"/repos/{repo}/issues/{existing}/comments",
            token,
            {"body": f"{describe(name, state)}. Closing."},
            201,
        )
        write(
            "PATCH",
            f"/repos/{repo}/issues/{existing}",
            token,
            {"state": "closed", "state_reason": "completed"},
            200,
        )
        return f"closed issue #{existing}"
    return "no issue needed"


def main(argv):
    dry_run = "--dry-run" in argv
    repo = os.environ["GITHUB_REPOSITORY"]
    now = datetime.now(timezone.utc)
    failed = False
    ovh_names = os.environ.get("CHECK_OVH_CREDENTIALS", "").split()
    for name in os.environ["CHECK_TOKENS"].split() + ovh_names:
        try:
            if name in ovh_names:
                state = ovh_state([os.environ.get(f"{name}_{part}", "") for part in OVH_PARTS])
            else:
                state = token_state(os.environ.get(name, ""), repo)
            if state is None:
                print(f"{name}: no secret is set, nothing to check")
                continue
            level = "warning" if needs_issue(state, now) else "notice"
            print(f"::{level} title=token expiry::{describe(name, state)}")
            if not dry_run:
                result = sync_issue(
                    name, state, now, repo, os.environ["GITHUB_TOKEN"], os.environ.get("ISSUE_ASSIGNEE")
                )
                print(f"{name}: {result}")
        except (RuntimeError, ValueError, OSError, http.client.HTTPException) as err:
            print(f"::error title=token expiry::{name}: {err}")
            failed = True
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
