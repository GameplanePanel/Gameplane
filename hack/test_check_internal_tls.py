"""Proof for hack/check-internal-tls.sh: what it finds and what it lets pass."""
import pathlib
import shutil
import subprocess
import tempfile
import unittest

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
            # The same call as an allowed one, in another file.
            "operator/cmd/main.go": GOOD["api/cmd/pki.go"],
        }.items():
            with self.subTest(path=path):
                result = self.check(files={path: text})
                self.assertEqual(result.returncode, 1, result.stdout)
                self.assertIn(path, result.stderr)

    def test_a_failed_search_is_not_a_clean_tree(self):
        with tempfile.TemporaryDirectory() as directory:
            (pathlib.Path(directory) / "hack").mkdir()
            script = shutil.copy(SCRIPT, pathlib.Path(directory) / "hack")
            result = subprocess.run([script], capture_output=True, text=True, check=False)
        self.assertNotEqual(result.returncode, 0, result.stdout)


if __name__ == "__main__":
    unittest.main()
