"""Proof for hack/check-internal-tls.sh: what it finds and what it lets pass.

Also for the search of test/e2e/fixtures/wire-tap.py, which reads the recording
of the internal-tls e2e test."""
import json
import pathlib
import pickle
import shutil
import subprocess
import sys
import tempfile
import unittest

WIRE_TAP = pathlib.Path(__file__).parents[1] / "test/e2e/fixtures/wire-tap.py"
SCRIPT = pathlib.Path(__file__).with_name("check-internal-tls.sh")

GOOD = {
    "charts/gameplane/templates/api.yaml": "url: https://gameplane-api:8443\n# never http://gameplane-api\n",
    "charts/gameplane/tests/a.yaml": "url: http://gameplane-api\n",
    "deploy/standalone/compose.yaml": 'test: [curl, "http://127.0.0.1:8081/healthz"]\n',
    "web/nginx.conf.template": "server {\n  listen 8443 ssl;\n  listen 8081;\n}\n",
    "api/cmd/pki.go": "\tif err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {\n",
    "api/cmd/main.go": '\terr := srv.ListenAndServeTLS("", "")\n',
    "api/cmd/main_test.go": "\t_ = srv.Serve(ln)\n",
}


class CheckInternalTLS(unittest.TestCase):
    def check(self, **changes):
        with tempfile.TemporaryDirectory() as directory:
            root = pathlib.Path(directory)
            files = GOOD | {path: text for path, text in changes.get("files", {}).items()}
            for path, text in files.items():
                (root / path).parent.mkdir(parents=True, exist_ok=True)
                (root / path).write_text(text)
            (root / "hack").mkdir()
            shutil.copy(SCRIPT, root / "hack")
            subprocess.run(["git", "init", "-q", root], check=True)
            subprocess.run(["git", "-C", root, "add", "."], check=True)
            return subprocess.run([root / "hack" / SCRIPT.name], capture_output=True, text=True, check=False)

    def test_a_clean_tree_passes(self):
        result = self.check()
        self.assertEqual(result.returncode, 0, result.stderr)

    def test_each_plain_connection_fails(self):
        for path, text in {
            "charts/gameplane-sftp/templates/sftp.yaml": "value: http://gameplane-api:80\n",
            "charts/gameplane/values.yaml": "url: http://localhost.example.com\n",
            "deploy/standalone/compose.yaml": "API: http://gameplane-api:8000 # not http://localhost:8000\n",
            "web/nginx.conf.template": "server { listen 8081; listen 8080; }\n",
            "sentinel/main.go": "\tgo srv.ListenAndServe()\n",
            "agent/cmd/main.go": "\t_ = http.Serve(ln, mux)\n",
            "api/cmd/serve.go": "\tserve := http.Serve\n",
            "api/cmd/defaults.go": '\tconst bridge = "http://gameplane-audit-syslog-bridge:8514"\n',
            "api/cmd/formatted.go": '\turl := fmt.Sprintf("http://%s:8514", bridge)\n',
            "api/cmd/joined.go": '\turl := "http://" + "gameplane-audit-syslog-bridge:8514"\n',
            # The same call as an allowed one, in another file.
            "operator/cmd/main.go": GOOD["api/cmd/pki.go"],
        }.items():
            with self.subTest(path=path):
                result = self.check(files={path: text})
                self.assertEqual(result.returncode, 1, result.stdout)
                self.assertIn(path, result.stderr)

    def test_a_user_name_is_not_the_machine_itself(self):
        path = "charts/gameplane/values.yaml"
        for address in ("localhost@gameplane-api:8000", "localhost:password@gameplane-api", "127.0.0.1:80@gameplane-api"):
            with self.subTest(address):
                self.assertEqual(self.check(files={path: f"url: http://{address}\n"}).returncode, 1)
        for address in ("localhost", "localhost:8000", "127.0.0.1:8000/healthz", "[::1]:8000"):
            with self.subTest(address):
                result = self.check(files={path: f"url: http://{address}\n"})
                self.assertEqual(result.returncode, 0, result.stderr)

    def test_other_ways_to_write_a_listener(self):
        path = "web/nginx.conf.template"
        result = self.check(files={path: "server {\n  listen\n    8080;\n}\n"})
        self.assertEqual(result.returncode, 1, result.stdout)
        for listener in ("8443\tssl", "0.0.0.0:8443 ssl", "[::]:8443 reuseport ssl", "0.0.0.0:8081", "\n  8443\n  ssl"):
            with self.subTest(listener):
                result = self.check(files={path: f"server {{ listen {listener}; }}\n"})
                self.assertEqual(result.returncode, 0, result.stderr)

    def test_directives_without_a_space_between_them(self):
        path = "web/nginx.conf.template"
        result = self.check(files={path: "server {listen 8081;listen 8080;}\n"})
        self.assertEqual(result.returncode, 1, result.stdout)
        self.assertIn("listen 8080", result.stderr)
        self.assertNotIn("listen 8081", result.stderr)

    def test_a_failed_search_is_not_a_clean_tree(self):
        with tempfile.TemporaryDirectory() as directory:
            (pathlib.Path(directory) / "hack").mkdir()
            script = shutil.copy(SCRIPT, pathlib.Path(directory) / "hack")
            result = subprocess.run([script], capture_output=True, text=True, check=False)
        self.assertNotEqual(result.returncode, 0, result.stdout)


class WireTap(unittest.TestCase):
    def search(self, *packets, needles=None):
        with tempfile.TemporaryDirectory() as directory:
            recording = pathlib.Path(directory) / "recording"
            with open(recording, "wb") as out:
                for sequence, payload in packets:
                    pickle.dump(("10.0.0.1", 40000, "10.0.0.2", 8000, sequence % 2 ** 32, payload), out)
            question = {"pods": {"10.0.0.1": "web", "10.0.0.2": "api"}, "needles": needles or {"password": "abcdef"}}
            result = subprocess.run([sys.executable, WIRE_TAP, "search", recording], input=json.dumps(question),
                                    capture_output=True, text=True, check=True)
        return json.loads(result.stdout)["readable"]

    def test_a_text_in_pieces_is_found(self):
        found = ["password: web:40000 -> api:8000"]
        for name, packets in {
            "in order": [(1, b"xab"), (4, b"cdef")],
            "out of order": [(1, b"ab"), (5, b"ef"), (3, b"cd")],
            "sent twice": [(1, b"abc"), (1, b"abc"), (4, b"def")],
            "sent again with more": [(1, b"abc"), (1, b"abcde"), (6, b"f")],
            "around the end of the numbers": [(-2, b"abc"), (1, b"def")],
        }.items():
            with self.subTest(name):
                self.assertEqual(self.search(*packets), found)

    def test_a_gap_joins_nothing(self):
        self.assertEqual(self.search((1, b"abc"), (5, b"def")), [])

    def test_plain_http_in_pieces_is_found(self):
        self.assertEqual(self.search((3, b"T / HTTP/1.1\r\n"), (1, b"GE")), ["plain HTTP: api:8000"])
        self.assertEqual(self.search((1, b"HTT"), (4, b"P/1.1 200 OK\r\n")), ["plain HTTP: web:40000"])


if __name__ == "__main__":
    unittest.main()
