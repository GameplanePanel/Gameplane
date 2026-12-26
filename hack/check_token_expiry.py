#!/usr/bin/env python3
"""check_token_expiry.py: open an issue before a CI token expires.

Run daily by .github/workflows/token-expiry.yaml. For every secret named in
CHECK_TOKENS it asks the GitHub API when the token expires (the
`github-authentication-token-expiration` response header) and then:

  - expires within WARN_DAYS days, already refused, malformed, or not set
        -> open one issue, unless one is already open for that secret;
  - valid for longer
        -> close the issue left open for that secret, so the next expiry
           gets a new one.

A token value is only ever sent to the GitHub API. It is never printed and
never part of an issue. An API failure that says nothing about the token
(network error, 5xx, rate limit) fails the run instead of opening an issue.

Environment:
  CHECK_TOKENS       space-separated secret names; each value is read from the
                     environment variable of the same name
  GITHUB_TOKEN       token with issues: write (unused with --dry-run)
  GITHUB_REPOSITORY  owner/repo
  ISSUE_ASSIGNEE     login the issue is assigned to (optional)
Flags:
  --dry-run          report the state of each token without touching issues
"""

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
BOT_LOGIN = "github-actions[bot]"
WORKFLOWS = Path(__file__).resolve().parent.parent / ".github" / "workflows"


@dataclass(frozen=True)
class TokenState:
    """What GitHub says about one token."""

    status: str  # "valid", "refused", "malformed" or "missing"
    expires: datetime | None = None


def request(method, path, token, body=None):
    """Call the GitHub API; return (status, headers, decoded JSON body)."""
    data = None if body is None else json.dumps(body).encode()
    for attempt in range(1, ATTEMPTS + 1):
        req = urllib.request.Request(
            API + path,
            data=data,
            method=method,
            headers={
                "Authorization": f"Bearer {token}",
                "Accept": "application/vnd.github+json",
                "X-GitHub-Api-Version": "2022-11-28",
                "User-Agent": "gameplane-token-expiry",
            },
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
        return f"{name} is not set"
    if state.status == "refused":
        return f"{name} is refused by GitHub: it expired or was revoked"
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


def issue_body(name, state, repo):
    used_by = "\n".join(f"- `{wf}`" for wf in workflows_using(name)) or "- none found"
    settings = f"https://github.com/{repo}/settings/secrets"
    return f"""{marker(name)}
{describe(name, state)}.

These workflows use it:

{used_by}

To renew it:

1. Open [your fine-grained tokens](https://github.com/settings/personal-access-tokens), pick the token and choose **Regenerate token**.
2. Save the new value as `{name}` in the [Actions secrets]({settings}/actions).
3. Save the same value as `{name}` in the [Dependabot secrets]({settings}/dependabot), if it is set there. This check cannot read Dependabot secrets, so it does not notice when that copy is old.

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
    for name in os.environ["CHECK_TOKENS"].split():
        try:
            state = token_state(os.environ.get(name, ""), repo)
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
