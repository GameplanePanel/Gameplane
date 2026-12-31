//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const featureServersNS = "gameplane-games"

// featureServersLogger is a stdin game: it logs each line it reads, takes a
// while to save after "quit" and records the SIGTERM of the scale-down.
const featureServersLogger = `trap 'echo sigterm >> /data/commands.log; exit 0' TERM
touch /data/commands.log
while :; do
  if IFS= read -r line; then
    echo "$line" | tr -d '\r' >> /data/commands.log
    case "$line" in quit*) sleep 8; echo saved >> /data/commands.log ;; esac
  else
    sleep 1
  fi
done`

func featureServersName(kind string) string {
	return fmt.Sprintf("e2e-fsrv-%s-%d", kind, time.Now().UnixNano())
}

// featureServersTemplate is the busybox template with these spec keys replaced.
func featureServersTemplate(t *testing.T, name string, spec map[string]any) {
	t.Helper()
	tmpl := newBusyboxTemplate(name)
	maps.Copy(tmpl.Object["spec"].(map[string]any), spec)
	applyBusyboxResource(t, envInstance.Dyn.Resource(gameTemplateGVR), tmpl)
}

func featureServersServer(t *testing.T, ns, name, tmpl string, spec map[string]any) {
	t.Helper()
	full := map[string]any{"templateRef": map[string]any{"name": tmpl}}
	maps.Copy(full, spec)
	applyBusyboxResource(t, envInstance.Dyn.Resource(gameServerGVR).Namespace(ns), &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameServer",
		"metadata":   map[string]any{"name": name, "namespace": ns},
		"spec":       full,
	}})
}

// featureServersStart creates a template and one server of the same name and
// waits until the game container and the agent are up.
func featureServersStart(t *testing.T, kind string, tmplSpec, serverSpec map[string]any) string {
	t.Helper()
	name := featureServersName(kind)
	featureServersTemplate(t, name, tmplSpec)
	featureServersServer(t, featureServersNS, name, name, serverSpec)
	featureServersWaitUp(t, featureServersNS, name)
	return name
}

func featureServersWaitUp(t *testing.T, ns, name string) {
	t.Helper()
	waitStatefulSetReplicas(t, ns, name, 1, 2*time.Minute)
	waitGameContainerReady(t, ns, name+"-0", 4*time.Minute)
	requireAgentReady(t, ns, name)
}

// featureServersFakeGame is the template spec of testdata's fake game speaking
// one console protocol.
func featureServersFakeGame(t *testing.T, protocol string, port int, extra map[string]any) map[string]any {
	t.Helper()
	code, err := os.ReadFile("testdata/features/servers/fakegame.py")
	if err != nil {
		t.Fatal(err)
	}
	spec := map[string]any{
		"image":   "python:3.14-alpine",
		"command": []any{"python", "-u", "-c", string(code), protocol, strconv.Itoa(port)},
		"rcon":    map[string]any{"protocol": protocol, "port": int64(port), "passwordEnv": "RCON_PASSWORD"},
	}
	maps.Copy(spec, extra)
	return spec
}

func featureServersCR(t *testing.T, ns, name string) *unstructured.Unstructured {
	t.Helper()
	obj, err := envInstance.Dyn.Resource(gameServerGVR).Namespace(ns).Get(t.Context(), name, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get GameServer %s/%s: %v", ns, name, err)
	}
	return obj
}

// featureServersDo sends one request and returns the status and body.
func featureServersDo(t *testing.T, cli *APIClient, method, path string, body any) (int, []byte) {
	t.Helper()
	resp, data, err := cli.DoContext(t.Context(), method, path, body)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode, data
}

func featureServersDecode(t *testing.T, data []byte, out any) {
	t.Helper()
	if err := json.Unmarshal(data, out); err != nil {
		t.Fatalf("decode %T: %v body=%s", out, err, data)
	}
}

func featureServersGet(t *testing.T, cli *APIClient, path string, out any) {
	t.Helper()
	featureServersDecode(t, checkedWorkloadRequest(t, cli, http.MethodGet, path, nil, http.StatusOK), out)
}

// featureServersEventually retries a request until it returns want.
func featureServersEventually(t *testing.T, cli *APIClient, method, path string, body any, want int) []byte {
	t.Helper()
	var out []byte
	envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
		status, data := featureServersDo(t, cli, method, path, body)
		out = data
		return status == want, fmt.Sprintf("%s %s: status %d: %s", method, path, status, data)
	})
	return out
}

func featureServersRaw(t *testing.T, cli *APIClient, path, contentType string, body []byte) (int, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, cli.BaseURL+path, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("X-Gameplane-CSRF", cli.CSRF)
	if cli.serverUID != "" {
		req.Header.Set("X-Gameplane-Server-UID", cli.serverUID)
	}
	resp, err := cli.HTTP.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return resp.StatusCode, data
}

func featureServersFile(server, action, path string) string {
	return "/servers/" + server + "/files/" + action + "?path=" + url.QueryEscape(path)
}

func featureServersUpload(t *testing.T, cli *APIClient, server, dir, name, content string) (int, []byte) {
	t.Helper()
	var form bytes.Buffer
	writer := multipart.NewWriter(&form)
	part, err := writer.CreateFormFile("files", name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return featureServersRaw(t, cli, featureServersFile(server, "upload", dir), writer.FormDataContentType(), form.Bytes())
}

// featureServersExec runs a command in the game container.
func featureServersExec(t *testing.T, ns, server string, command ...string) string {
	t.Helper()
	args := append([]string{"exec", "-n", ns, server + "-0", "-c", "game", "--"}, command...)
	out, err := envInstance.Kubectl(t.Context(), args...)
	if err != nil {
		t.Fatalf("exec %v in %s: %v: %s", command, server, err, out)
	}
	return out
}

func featureServersLines(text string) []string {
	return strings.Fields(strings.ReplaceAll(text, "\r", ""))
}

// featureServersMember creates an account with no role bindings of its own,
// removed when the test ends.
func featureServersMember(t *testing.T, admin *APIClient, prefix string) (username, password string, id int64) {
	t.Helper()
	username, password, raw := envInstance.CreateUser(t, admin, "@assigned-servers-only", prefix)
	featureServersDropUser(t, admin, raw)
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		t.Fatalf("user id %q: %v", raw, err)
	}
	return username, password, id
}

func featureServersDropUser(t *testing.T, admin *APIClient, id string) {
	t.Helper()
	t.Cleanup(func() {
		if resp, _, err := admin.Delete("/users/" + id); err == nil {
			_ = resp.Body.Close()
		}
	})
}

// featureServersSignIn spends one login and pins the client to one server.
func featureServersSignIn(t *testing.T, username, password, server string) *APIClient {
	t.Helper()
	client := envInstance.cleanupAPIClient(t, username, password)
	client.retryMutationLimit = true
	client.serverUID = string(featureServersCR(t, featureServersNS, server).GetUID())
	return client
}

// featureServersAssign previews and commits one member change on a server.
func featureServersAssign(t *testing.T, admin *APIClient, server, operation string, user int64, grants ...any) {
	t.Helper()
	selected := *admin
	selected.serverUID = string(featureServersCR(t, featureServersNS, server).GetUID())
	changeDirectMember(t, &selected, server, featureServersNS, user, operation, nil, grants...)
}

func featureServersGrants(actions ...string) []any {
	grants := make([]any, 0, len(actions))
	for _, action := range actions {
		grants = append(grants, map[string]any{"action": action})
	}
	return grants
}
