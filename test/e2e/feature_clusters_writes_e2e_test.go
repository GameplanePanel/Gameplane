//go:build e2e

package e2e

import (
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// featureClustersSend sends one request with extra headers.
func featureClustersSend(t *testing.T, c *APIClient, method, path, body string, header map[string]string, want int) http.Header {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, c.BaseURL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Gameplane-CSRF", c.CSRF)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != want {
		t.Fatalf("%s %s %v: status=%d want=%d body=%s (%v)", method, path, header, resp.StatusCode, want, raw, err)
	}
	return resp.Header
}

func TestFeatureClusters_ModWrites(t *testing.T) {
	t.Parallel()
	remote := featureClustersEnvB(t)
	admin := featureAdmin(t)
	suffix := featureClustersSuffix()
	cluster, name := "fc-mods-"+suffix, "fc-mods-"+suffix
	featureClustersRegister(t, admin, cluster)

	mods := map[string]any{"capabilities": map[string]any{"mods": map[string]any{"path": "mods",
		"idList":   map[string]any{"env": "E2E_MOD_IDS"},
		"registry": map[string]any{"providers": []any{map[string]any{"provider": "modrinth", "modpacks": map[string]any{"refEnv": "E2E_MODPACK"}}}}}}}
	home := featureClustersServer(t, envInstance, name, mods)
	away := featureClustersServer(t, remote, name, mods)
	// The operator still writes to a new server, and a write that meets a
	// change of the server is refused.
	envInstance.Eventually(t, 4*time.Minute, func() (bool, string) {
		pod, err := remote.K8s.CoreV1().Pods(featureClustersNS).Get(t.Context(), name+"-0", metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		return slices.ContainsFunc(pod.Status.Conditions, func(c corev1.PodCondition) bool {
			return c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue
		}), "remote pod phase " + string(pod.Status.Phase)
	})
	staleUID, liveUID := string(home.GetUID()), string(away.GetUID())

	path := "/servers/" + name + "/mods/ids?cluster=" + cluster + "&namespace=" + featureClustersNS
	read := func(env *Env) (ids []any, pack map[string]any) {
		gs, err := env.Dyn.Resource(gameServerGVR).Namespace(featureClustersNS).Get(context.WithoutCancel(t.Context()), name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		ids, _, _ = unstructured.NestedSlice(gs.Object, "spec", "mods", "ids")
		pack, _, _ = unstructured.NestedMap(gs.Object, "spec", "modpack")
		return ids, pack
	}

	t.Run("mod id and modpack writes with another servers UID are refused", func(t *testing.T) {
		stale := map[string]string{"X-Gameplane-Server-UID": staleUID}
		featureClustersSend(t, admin, http.MethodPut, path, `[{"id":"stale-uid"}]`, stale, http.StatusConflict)
		featureClustersSend(t, admin, http.MethodPost,
			"/servers/"+name+"/modpack?cluster="+cluster+"&namespace="+featureClustersNS+"&provider=modrinth",
			`{"provider":"modrinth","project":"`+mrPackSlug+`","version":"`+mrPackVersion+`"}`, stale, http.StatusConflict)
		if ids, pack := read(remote); len(ids) != 0 || pack != nil {
			t.Fatalf("refused writes changed the remote server: ids=%v pack=%v", ids, pack)
		}
	})
	t.Run("mod id write with a stale revision is refused", func(t *testing.T) {
		live := map[string]string{"X-Gameplane-Server-UID": liveUID}
		first := featureClustersSend(t, admin, http.MethodGet, path, "", live, http.StatusOK).Get("ETag")
		if first == "" {
			t.Fatal("remote mod id list carries no revision")
		}
		live["If-Match"] = first
		featureClustersSend(t, admin, http.MethodPut, path, `[{"id":"current"}]`, live, http.StatusOK)
		featureClustersSend(t, admin, http.MethodPut, path, `[{"id":"stale-revision"}]`, live, http.StatusPreconditionFailed)
		ids, _ := read(remote)
		if len(ids) != 1 {
			t.Fatalf("remote ids = %v", ids)
		}
		if entry, _ := ids[0].(map[string]any); entry["id"] != "current" {
			t.Fatalf("remote ids = %v, want the current write only", ids)
		}
		if local, _ := read(envInstance); len(local) != 0 {
			t.Fatalf("remote write reached the local namesake: %v", local)
		}
	})
}
