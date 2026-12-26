#!/usr/bin/env python3
"""Unit tests for check_token_expiry.py. No test reaches the network."""

import contextlib
import io
import os
import sys
import tempfile
import unittest
from datetime import datetime, timedelta, timezone
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent))
import check_token_expiry as cte  # noqa: E402

NOW = datetime(2027, 1, 21, 6, 0, tzinfo=timezone.utc)
SECRET = "github_pat_do_not_print"
REPO = "GameplanePanel/Gameplane"
NAME = "SCREENSHOT_BOT_PAT"


def expiring(day, hour=15):
    return cte.TokenState("valid", datetime(2027, 1, day, hour, tzinfo=timezone.utc))


class FakeAPI:
    """Stands in for request(): records calls and serves the issue list."""

    def __init__(self, issues=(), token_answer=(200, {}, {})):
        self.issues = list(issues)
        self.token_answer = token_answer
        self.calls = []

    def __call__(self, method, path, token, body=None):
        self.calls.append((method, path, token, body))
        if path == f"/repos/{REPO}":
            return self.token_answer
        if method == "GET":
            page = int(path.rsplit("page=", 1)[1])
            return 200, {}, self.issues[(page - 1) * 100 : page * 100]
        if method == "PATCH":
            return 200, {}, {}
        return 201, {}, {"number": 99}

    def writes(self):
        return [(method, path) for method, path, _, _ in self.calls if method != "GET"]


class ParseExpiry(unittest.TestCase):
    def test_utc_and_offset(self):
        want = datetime(2027, 1, 24, 15, 20, tzinfo=timezone.utc)
        self.assertEqual(cte.parse_expiry("2027-01-24 15:20:00 UTC"), want)
        self.assertEqual(cte.parse_expiry("2027-01-24 16:20:00 +0100"), want)

    def test_unknown_format_is_an_error(self):
        with self.assertRaises(ValueError):
            cte.parse_expiry("soon")


class TokenState(unittest.TestCase):
    def state(self, answer, token=SECRET):
        with mock.patch.object(cte, "request", FakeAPI(token_answer=answer)):
            return cte.token_state(token, REPO)

    def test_states(self):
        header = {cte.EXPIRY_HEADER: "2027-01-24 15:00:00 UTC"}
        self.assertEqual(self.state((200, header, {})), expiring(24))
        self.assertEqual(self.state((200, {}, {})), cte.TokenState("valid"))
        self.assertEqual(self.state((401, {}, None)), cte.TokenState("refused"))
        self.assertEqual(self.state((200, {}, {}), token=""), cte.TokenState("missing"))

    def test_malformed_token_is_never_sent(self):
        for token in (f"{SECRET}\n", f"{SECRET}\r\nX: y", f" {SECRET}", f"{SECRET}\u00e9"):
            api = FakeAPI()
            with self.subTest(token=token), mock.patch.object(cte, "request", api):
                self.assertEqual(cte.token_state(token, REPO), cte.TokenState("malformed"))
                self.assertEqual(api.calls, [])

    def test_other_failures_say_nothing_about_the_token(self):
        for status in (403, 404, 502):
            with self.subTest(status=status), self.assertRaises(RuntimeError):
                self.state((status, {}, None))


class NeedsIssue(unittest.TestCase):
    def test_three_days_before(self):
        self.assertFalse(cte.needs_issue(expiring(25, hour=0), NOW))
        # More than 72 hours away, but the next daily run would be too late.
        self.assertTrue(cte.needs_issue(expiring(24, hour=23), NOW))
        self.assertTrue(cte.needs_issue(expiring(22), NOW))

    def test_broken_and_unlimited_tokens(self):
        self.assertTrue(cte.needs_issue(cte.TokenState("refused"), NOW))
        self.assertTrue(cte.needs_issue(cte.TokenState("missing"), NOW))
        self.assertFalse(cte.needs_issue(cte.TokenState("valid"), NOW))


class SyncIssue(unittest.TestCase):
    def sync(self, api, state):
        with mock.patch.object(cte, "request", api):
            return cte.sync_issue(NAME, state, NOW, REPO, "bot", "someone")

    def test_opens_one_issue(self):
        api = FakeAPI()
        self.assertEqual(self.sync(api, expiring(24)), "opened issue #99")
        _, _, _, body = api.calls[-1]
        self.assertEqual(body["title"], f"CI token {NAME} expires on 2027-01-24")
        self.assertIn(cte.marker(NAME), body["body"])
        self.assertEqual(body["assignees"], ["someone"])

    def test_no_duplicate(self):
        # On the second page, and still found after the token has expired.
        issues = [{"number": n, "body": None} for n in range(100)]
        api = FakeAPI([*issues, {"number": 200, "body": cte.marker(NAME)}])
        self.assertEqual(self.sync(api, cte.TokenState("refused")), "issue #200 is already open")
        self.assertEqual(api.writes(), [])

    def test_other_secret_and_pull_requests_do_not_count(self):
        api = FakeAPI(
            [
                {"number": 1, "body": cte.marker("OTHER")},
                {"number": 2, "body": cte.marker(NAME), "pull_request": {}},
            ]
        )
        self.assertEqual(self.sync(api, expiring(24)), "opened issue #99")

    def test_closes_after_renewal(self):
        api = FakeAPI([{"number": 7, "body": cte.marker(NAME)}])
        self.assertEqual(self.sync(api, expiring(31)), "closed issue #7")
        self.assertEqual(
            api.writes(),
            [("POST", f"/repos/{REPO}/issues/7/comments"), ("PATCH", f"/repos/{REPO}/issues/7")],
        )

    def test_healthy_token_does_nothing(self):
        api = FakeAPI()
        self.assertEqual(self.sync(api, expiring(31)), "no issue needed")
        self.assertEqual(api.writes(), [])


class Main(unittest.TestCase):
    def run_main(self, api, *argv, secret=SECRET):
        env = {
            "GITHUB_REPOSITORY": REPO,
            "GITHUB_TOKEN": "bot",
            "CHECK_TOKENS": NAME,
            NAME: secret,
        }
        out = io.StringIO()
        with (
            mock.patch.dict(os.environ, env, clear=True),
            mock.patch.object(cte, "request", api),
            contextlib.redirect_stdout(out),
        ):
            code = cte.main(argv)
        return code, out.getvalue()

    def test_token_never_leaves_the_check(self):
        soon = datetime.now(timezone.utc) + timedelta(days=1)
        api = FakeAPI(token_answer=(200, {cte.EXPIRY_HEADER: f"{soon:%Y-%m-%d %H:%M:%S} UTC"}, {}))
        code, out = self.run_main(api)
        self.assertEqual(code, 0)
        self.assertIn("opened issue #99", out)
        self.assertNotIn(SECRET, out)
        for _, path, token, body in api.calls:
            self.assertNotIn(SECRET, path + repr(body))
            self.assertEqual(token == SECRET, path == f"/repos/{REPO}")

    def test_token_with_a_line_break_is_not_printed(self):
        api = FakeAPI()
        code, out = self.run_main(api, secret=f"{SECRET}\nrest")
        self.assertEqual(code, 0)
        self.assertIn("opened issue #99", out)
        self.assertNotIn(SECRET, out + repr(api.calls))

    def test_timeout_does_not_stop_the_other_tokens(self):
        good = FakeAPI()

        def api(method, path, token, body=None):
            if token == SECRET:
                raise TimeoutError("timed out")
            return good(method, path, token, body)

        env = {
            "GITHUB_REPOSITORY": REPO,
            "CHECK_TOKENS": f"{NAME} OTHER",
            NAME: SECRET,
            "OTHER": "other-token",
        }
        out = io.StringIO()
        with (
            mock.patch.dict(os.environ, env),
            mock.patch.object(cte, "request", api),
            contextlib.redirect_stdout(out),
        ):
            code = cte.main(["--dry-run"])
        self.assertEqual(code, 1)
        self.assertIn(f"{NAME}: timed out", out.getvalue())
        self.assertIn("OTHER works", out.getvalue())

    def test_dry_run_touches_no_issue(self):
        api = FakeAPI(token_answer=(401, {}, None))
        code, out = self.run_main(api, "--dry-run")
        self.assertEqual(code, 0)
        self.assertIn("refused", out)
        self.assertEqual(len(api.calls), 1)

    def test_unclear_answer_fails_the_run(self):
        api = FakeAPI(token_answer=(503, {}, None))
        code, out = self.run_main(api)
        self.assertEqual(code, 1)
        self.assertIn("::error", out)
        self.assertEqual(api.writes(), [])


OVH_NAME = "DNS_E2E_OVH"
OVH_KEYS = ("ovh-eu", "app-key-value", "app-secret-value", "consumer-key-value")


class FakeOVH:
    """Stands in for send(): answers the two OVH calls and records them."""

    def __init__(self, status=200, credential=None, time_status=200):
        self.answer = (status, {}, credential)
        self.time_status = time_status
        self.calls = []

    def __call__(self, method, url, headers, body=None):
        self.calls.append((method, url, headers))
        if url.endswith("/auth/time"):
            return self.time_status, {}, 1800000000
        return self.answer


class OVHState(unittest.TestCase):
    def state(self, api, parts=OVH_KEYS):
        with mock.patch.object(cte, "send", api):
            return cte.ovh_state(parts)

    def test_valid_credential(self):
        api = FakeOVH(credential={"status": "validated", "expiration": "2027-01-24T16:00:00+01:00"})
        want = cte.TokenState("valid", datetime(2027, 1, 24, 15, tzinfo=timezone.utc), "OVH")
        self.assertEqual(self.state(api), want)
        api = FakeOVH(credential={"status": "validated", "expiration": None})
        self.assertEqual(self.state(api), cte.TokenState("valid", provider="OVH"))

    def test_request_is_signed_and_the_secret_stays_here(self):
        api = FakeOVH(credential={"status": "validated"})
        self.state(api)
        method, url, headers = api.calls[-1]
        self.assertEqual((method, url), ("GET", "https://api.eu.ovhcloud.com/1.0/auth/currentCredential"))
        # sha1 of "app-secret-value+consumer-key-value+GET+<url>++1800000000"
        self.assertEqual(headers["X-Ovh-Signature"], "$1$945652daaeb9184033146e93878d488889b1f365")
        self.assertEqual(headers["X-Ovh-Timestamp"], "1800000000")
        self.assertNotIn("app-secret-value", repr(api.calls))

    def test_refused_credential(self):
        refused = cte.TokenState("refused", provider="OVH")
        for status in (400, 401, 403):
            with self.subTest(status=status):
                self.assertEqual(self.state(FakeOVH(status=status)), refused)
        self.assertEqual(self.state(FakeOVH(credential={"status": "expired"})), refused)

    def test_unclear_answers_are_errors(self):
        for api in (FakeOVH(status=503), FakeOVH(status=404), FakeOVH(time_status=500)):
            with self.subTest(api=api.answer), self.assertRaises(RuntimeError):
                self.state(api)
        with self.assertRaises(RuntimeError):
            self.state(FakeOVH(), ("https://eu.api.ovh.com", *OVH_KEYS[1:]))

    def test_unset_partial_and_malformed_are_never_sent(self):
        api = FakeOVH()
        self.assertIsNone(self.state(api, ("", "", " ", "")))
        self.assertEqual(self.state(api, (*OVH_KEYS[:3], "")), cte.TokenState("missing", provider="OVH"))
        self.assertEqual(
            self.state(api, (*OVH_KEYS[:3], "a\nb")), cte.TokenState("malformed", provider="OVH")
        )
        self.assertEqual(api.calls, [])


class MainWithOVH(unittest.TestCase):
    def run_main(self, parts, ovh, *argv):
        env = {
            "GITHUB_REPOSITORY": REPO,
            "GITHUB_TOKEN": "bot",
            "CHECK_TOKENS": NAME,
            NAME: SECRET,
            "CHECK_OVH_CREDENTIALS": OVH_NAME,
        }
        env.update({f"{OVH_NAME}_{part}": value for part, value in zip(cte.OVH_PARTS, parts)})
        github = FakeAPI()
        out = io.StringIO()
        with (
            mock.patch.dict(os.environ, env, clear=True),
            mock.patch.object(cte, "request", github),
            mock.patch.object(cte, "send", ovh),
            contextlib.redirect_stdout(out),
        ):
            code = cte.main(argv)
        return code, out.getvalue(), github

    def test_skipped_when_not_set(self):
        code, out, github = self.run_main(("", "", "", ""), FakeOVH())
        self.assertEqual(code, 0)
        self.assertIn(f"{OVH_NAME}: no secret is set", out)
        self.assertEqual(github.writes(), [])

    def test_opens_an_issue_that_names_no_value(self):
        soon = datetime.now(timezone.utc) + timedelta(days=2)
        ovh = FakeOVH(credential={"status": "validated", "expiration": soon.isoformat()})
        code, out, github = self.run_main(OVH_KEYS, ovh)
        self.assertEqual(code, 0)
        body = github.calls[-1][3]
        self.assertEqual(body["title"], f"CI token {OVH_NAME} expires on {soon:%Y-%m-%d}")
        self.assertIn(cte.marker(OVH_NAME), body["body"])
        self.assertIn(f"`{OVH_NAME}_CONSUMER_KEY`", body["body"])
        self.assertIn("- `ci.yaml`", body["body"])
        for value in OVH_KEYS[1:]:
            self.assertNotIn(value, out + repr(github.calls))


class WorkflowsUsing(unittest.TestCase):
    def test_lists_only_readers(self):
        with tempfile.TemporaryDirectory() as tmp:
            for file, text in {
                "a.yaml": "token: ${{ secrets.SCREENSHOT_BOT_PAT }}",
                "b.yml": "token: ${{ secrets.SCREENSHOT_BOT_PAT_2 }}",
                "token-expiry.yaml": "x: ${{ secrets.SCREENSHOT_BOT_PAT }}",
            }.items():
                (Path(tmp) / file).write_text(text, encoding="utf-8")
            self.assertEqual(cte.workflows_using(NAME, Path(tmp)), ["a.yaml"])


if __name__ == "__main__":
    unittest.main()
