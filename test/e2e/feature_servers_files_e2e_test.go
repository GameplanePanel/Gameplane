//go:build e2e

package e2e

import (
	"net/http"
	"strings"
	"testing"
)

func featureServersSubtree(action, path string) map[string]any {
	return map[string]any{"action": action, "selectors": []map[string]string{{"path": path, "mode": "subtree"}}}
}

func TestFeatureServers_Files(t *testing.T) {
	t.Parallel()
	admin := featureAdmin(t)
	// A game user of its own, sharing the volume group with the agent.
	name := featureServersStart(t, "files", map[string]any{"security": map[string]any{
		"runAsUser": int64(1000), "runAsGroup": int64(1000), "fsGroup": int64(1000),
	}}, nil)
	featureServersEventually(t, admin, http.MethodGet, featureServersFile(name, "list", "/"), nil, http.StatusOK)
	mkdir := func(t *testing.T, path string) {
		t.Helper()
		if status, body := featureServersDo(t, admin, http.MethodPost, featureServersFile(name, "mkdir", path), nil); status/100 != 2 {
			t.Fatalf("mkdir %s: %d %s", path, status, body)
		}
	}
	upload := func(t *testing.T, dir, file, content string) {
		t.Helper()
		if status, body := featureServersUpload(t, admin, name, dir, file, content); status/100 != 2 {
			t.Fatalf("upload %s/%s: %d %s", dir, file, status, body)
		}
	}
	shell := func(t *testing.T, script string) string {
		t.Helper()
		return featureServersExec(t, featureServersNS, name, "sh", "-c", script)
	}

	t.Run("an uploaded file is group-readable for the game", func(t *testing.T) {
		mkdir(t, "plugins")
		upload(t, "plugins", "up.cfg", "uploaded-content")
		mode := strings.TrimSpace(shell(t, "stat -c %a /data/plugins/up.cfg"))
		if len(mode) < 3 || mode[len(mode)-2]&4 == 0 {
			t.Fatalf("uploaded file mode %q is not group-readable", mode)
		}
		if got := shell(t, "cat /data/plugins/up.cfg"); got != "uploaded-content" {
			t.Fatalf("game reads %q", got)
		}
	})

	t.Run("deleting a folder removes its contents", func(t *testing.T) {
		mkdir(t, "old")
		mkdir(t, "old/nested")
		upload(t, "old/nested", "a.txt", "a")
		if status, body := featureServersDo(t, admin, http.MethodDelete, featureServersFile(name, "delete", "old")+"&recursive=true", nil); status/100 != 2 {
			t.Fatalf("recursive delete: %d %s", status, body)
		}
		if got := shell(t, "test -e /data/old && echo present || echo gone"); strings.TrimSpace(got) != "gone" {
			t.Fatalf("folder is %s", got)
		}
	})

	t.Run("a folder holding reserved entries is not removed", func(t *testing.T) {
		mkdir(t, "keep")
		upload(t, "keep", "visible", "x")
		shell(t, "echo state > /data/keep/.gameplane-state")
		remove := featureServersFile(name, "delete", "keep") + "&recursive=true"
		status, body := featureServersDo(t, admin, http.MethodDelete, remove, nil)
		if status < 400 || status >= 500 {
			t.Errorf("recursive delete over a reserved entry: %d %s, want a refusal", status, body)
		}
		if got := shell(t, "cat /data/keep/.gameplane-state /data/keep/visible"); got != "state\nx" {
			t.Fatalf("refused delete changed the folder: %q", got)
		}
		// Only the reserved entry stood in the way.
		shell(t, "rm /data/keep/.gameplane-state")
		if status, body := featureServersDo(t, admin, http.MethodDelete, remove, nil); status/100 != 2 {
			t.Fatalf("delete without the reserved entry: %d %s", status, body)
		}
	})

	t.Run("dot-dot and symlink escapes cannot be read", func(t *testing.T) {
		shell(t, "ln -s /etc /data/etclink && ln -s /etc/passwd /data/passwdlink && echo inside > /data/inside.txt")
		control := checkedWorkloadRequest(t, admin, http.MethodGet, featureServersFile(name, "read", "inside.txt"), nil, http.StatusOK)
		if string(control) != "inside\n" {
			t.Fatalf("control read %q", control)
		}
		for _, path := range []string{"../../etc/passwd", "plugins/../../etc/passwd", "etclink/passwd", "passwdlink"} {
			for _, action := range []string{"read", "download"} {
				status, body := featureServersDo(t, admin, http.MethodGet, featureServersFile(name, action, path), nil)
				if status < 400 || status >= 500 || strings.Contains(string(body), "root:") {
					t.Errorf("%s %s: %d %q, want a refusal", action, path, status, body)
				}
			}
		}
	})

	t.Run("creating missing parent folders needs permission", func(t *testing.T) {
		mkdir(t, "incoming")
		username, password, id := featureServersMember(t, admin, "e2e-fsrv-files")
		grants := []any{map[string]any{"action": "server.view"}}
		for _, action := range []string{"files.list", "files.create", "files.upload"} {
			grants = append(grants, featureServersSubtree(action, "incoming"))
		}
		featureServersAssign(t, admin, name, "invite", id, grants...)
		member := featureServersSignIn(t, username, password, name)
		if status, body := featureServersUpload(t, member, name, "incoming", "direct.txt", "ok"); status/100 != 2 {
			t.Fatalf("upload into an existing folder: %d %s", status, body)
		}
		if status, body := featureServersUpload(t, member, name, "incoming/sub/deeper", "new.txt", "no"); status < 400 || status >= 500 {
			t.Errorf("upload creating parents without files.mkdir: %d %s, want a refusal", status, body)
		}
		if got := shell(t, "test -e /data/incoming/sub && echo present || echo gone"); strings.TrimSpace(got) != "gone" {
			t.Fatalf("parent folder is %s after the refusal", got)
		}
		featureServersAssign(t, admin, name, "edit", id, append(grants, featureServersSubtree("files.mkdir", "incoming"))...)
		if status, body := featureServersUpload(t, member, name, "incoming/sub/deeper", "new.txt", "yes"); status/100 != 2 {
			t.Fatalf("upload creating parents with files.mkdir: %d %s", status, body)
		}
		if got := shell(t, "cat /data/incoming/sub/deeper/new.txt"); got != "yes" {
			t.Fatalf("uploaded file holds %q", got)
		}
	})
}
