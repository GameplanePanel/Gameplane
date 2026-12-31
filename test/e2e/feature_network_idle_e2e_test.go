//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/test/e2e/internal/minecraft-java/minecraftproto"
)

const (
	featureNetworkAsleep  = "gameplane.local/idle-asleep-since"
	featureNetworkWakeReq = "gameplane.local/idle-wake-requested"
)

// featureNetworkStopReader records the module stop command typed on stdin and
// keeps the game up, so the test can see it arrive before the scale-down.
const featureNetworkStopReader = `import pathlib,sys,threading
def read_stop():
    for line in sys.stdin:
        if 'save-and-stop' in line: pathlib.Path('/tmp/stopped').write_text(line)
threading.Thread(target=read_stop,daemon=True).start()
`

// featureNetworkCountedServer starts an A2S game reporting two players.
func featureNetworkCountedServer(t *testing.T, name string) {
	t.Helper()
	featureNetworkTemplate(t, name, map[string]any{
		"image": "python:3.14-alpine", "consoleMode": "pty",
		"command": []any{"python", "-u", "-c"}, "args": []any{featureNetworkStopReader + a2sFixture},
		"ports": []any{map[string]any{"name": "query", "containerPort": int64(27015), "protocol": "UDP"}},
		"capabilities": map[string]any{
			"players":   map[string]any{"query": map[string]any{"protocol": "a2s", "port": int64(27015)}},
			"lifecycle": map[string]any{"stop": []any{"save-and-stop"}},
		},
	})
	featureNetworkServer(t, name, name, nil, map[string]any{"stopGracePeriodSeconds": int64(60)})
	envInstance.Eventually(t, 5*time.Minute, func() (bool, string) {
		obj := featureNetworkGet(t, name)
		phase, _, _ := unstructured.NestedString(obj.Object, "status", "phase")
		online, found, _ := unstructured.NestedInt64(obj.Object, "status", "agent", "playersOnline")
		return phase == "Running" && found && online == 2, fmt.Sprintf("phase=%s players=%d (found=%v)", phase, online, found)
	})
	featureNetworkPatch(t, name, `{"spec":{"idle":{"enabled":true,"afterMinutes":5}}}`)
}

func featureNetworkIdle(t *testing.T, name string) (reason, emptySince string) {
	t.Helper()
	obj := featureNetworkGet(t, name)
	reason, _, _ = unstructured.NestedString(obj.Object, "status", "idle", "reason")
	emptySince, _, _ = unstructured.NestedString(obj.Object, "status", "idle", "emptySince")
	return reason, emptySince
}

func featureNetworkEmptyGame(t *testing.T, name string) time.Time {
	t.Helper()
	if out, err := envInstance.Kubectl(t.Context(), "exec", "-n", featureNetworkNS, name+"-0", "-c", "game", "--",
		"python", "-c", `import pathlib; pathlib.Path('/tmp/a2s').write_text('0 0')`); err != nil {
		t.Fatalf("empty the game: %v %s", err, out)
	}
	var since time.Time
	envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
		reason, raw := featureNetworkIdle(t, name)
		parsed, err := time.Parse(time.RFC3339, raw)
		since = parsed
		return err == nil && strings.HasPrefix(reason, "empty, sleeping in "), fmt.Sprintf("reason=%q emptySince=%q", reason, raw)
	})
	return since
}

func featureNetworkReplicas(t *testing.T, name string) int32 {
	t.Helper()
	ss, err := envInstance.K8s.AppsV1().StatefulSets(featureNetworkNS).Get(t.Context(), name, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get statefulset %s: %v", name, err)
	}
	if ss.Spec.Replicas == nil {
		return 1
	}
	return *ss.Spec.Replicas
}

// featureNetworkIdleGauge checks the operator's gauge against the servers in
// the cluster. Other tests change the fleet, so callers retry.
func featureNetworkIdleGauge(ctx context.Context, t *testing.T, port int) (bool, string) {
	t.Helper()
	list, err := envInstance.Dyn.Resource(gameServerGVR).List(ctx, metav1.ListOptions{})
	if err != nil {
		return false, err.Error()
	}
	want := map[string]int{"asleep": 0, "awake": 0}
	for _, item := range list.Items {
		if on, _, _ := unstructured.NestedBool(item.Object, "spec", "idle", "enabled"); !on {
			continue
		}
		if asleep, _, _ := unstructured.NestedBool(item.Object, "status", "idle", "asleep"); asleep {
			want["asleep"]++
		} else {
			want["awake"]++
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/metrics", port), nil)
	if err != nil {
		return false, err.Error()
	}
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return false, err.Error()
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return false, err.Error()
	}
	for state, n := range want {
		line := fmt.Sprintf("gameplane_gameservers_idle{state=%q} %d\n", state, n)
		if !bytes.Contains(body, []byte(line)) {
			return false, "metrics lack " + line
		}
	}
	return true, ""
}

// The operator itself puts an empty server to sleep after the real 5-minute
// floor: nothing here writes the sleep marker or the idle clock.
func TestFeatureNetwork_IdleSleepAndWake(t *testing.T) {
	t.Parallel()
	admin := featureAdmin(t)
	name := featureNetworkName("idle")
	featureNetworkCountedServer(t, name)
	metrics, stop := detachedPortForward(t.Context(), t, "gameplane-system", "deployment/gameplane-operator", 8080)
	t.Cleanup(stop)

	var since time.Time
	if !t.Run("reason_names_the_online_players", func(t *testing.T) {
		envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
			reason, emptySince := featureNetworkIdle(t, name)
			return reason == "2 player(s) online" && emptySince == "", fmt.Sprintf("reason=%q emptySince=%q", reason, emptySince)
		})
		since = featureNetworkEmptyGame(t, name)
		envInstance.Eventually(t, time.Minute, func() (bool, string) {
			return featureNetworkIdleGauge(t.Context(), t, metrics)
		})
	}) {
		return
	}

	if !t.Run("sleeps_only_after_afterMinutes_and_runs_the_stop_sequence_first", func(t *testing.T) {
		envInstance.Consistently(t, time.Until(since.Add(4*time.Minute+30*time.Second)), 10*time.Second, func() (bool, string) {
			return featureNetworkGet(t, name).GetAnnotations()[featureNetworkAsleep] == "", "slept before 5 empty minutes"
		})
		envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
			out, err := envInstance.Kubectl(t.Context(), "exec", "-n", featureNetworkNS, name+"-0", "-c", "game", "--", "cat", "/tmp/stopped")
			return err == nil && strings.Contains(out, "save-and-stop"), fmt.Sprintf("no stop command yet: %v %s", err, out)
		})
		if got := featureNetworkReplicas(t, name); got != 1 {
			t.Fatalf("replicas = %d when the stop command arrived, want 1", got)
		}
		envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
			obj := featureNetworkGet(t, name)
			asleep, _, _ := unstructured.NestedBool(obj.Object, "status", "idle", "asleep")
			reason, _ := featureNetworkIdle(t, name)
			replicas := featureNetworkReplicas(t, name)
			return asleep && replicas == 0 && reason == "asleep (no players)" && obj.GetAnnotations()[featureNetworkAsleep] != "",
				fmt.Sprintf("asleep=%v replicas=%d reason=%q", asleep, replicas, reason)
		})
	}) {
		return
	}

	if !t.Run("gauge_reports_the_sleeping_server", func(t *testing.T) {
		envInstance.Eventually(t, time.Minute, func() (bool, string) {
			return featureNetworkIdleGauge(t.Context(), t, metrics)
		})
	}) {
		return
	}

	t.Run("the_wake_verb_brings_it_back", func(t *testing.T) {
		// The operator may write the server between the API's read and patch; the
		// API then answers 409 "conflict, retry".
		featureServersEventually(t, admin, http.MethodPost, "/servers/"+name+":wake", nil, http.StatusAccepted)
		envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
			obj := featureNetworkGet(t, name)
			ann := obj.GetAnnotations()
			woke, _, _ := unstructured.NestedString(obj.Object, "status", "idle", "lastWakeTime")
			phase, _, _ := unstructured.NestedString(obj.Object, "status", "phase")
			return ann[featureNetworkAsleep] == "" && ann[featureNetworkWakeReq] != "" &&
					ann["gameplane.local/idle-wake-completed"] == ann[featureNetworkWakeReq] &&
					woke != "" && phase == "Running" && featureNetworkReplicas(t, name) == 1,
				fmt.Sprintf("phase=%s lastWakeTime=%q annotations=%v", phase, woke, ann)
		})
	})
}

// The idle clock freezes when the agent's heartbeat stops. Cilium's deny rule
// cuts the agent off from the API server without touching the game.
func TestFeatureNetwork_IdleStaleHeartbeat(t *testing.T) {
	t.Parallel()
	name := featureNetworkName("stale")
	featureNetworkCountedServer(t, name)
	featureNetworkEmptyGame(t, name)

	policies := envInstance.Dyn.Resource(ciliumPolicyGVR).Namespace(featureNetworkNS)
	if _, err := policies.Create(t.Context(), &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "cilium.io/v2", "kind": "CiliumNetworkPolicy", "metadata": map[string]any{"name": name},
		"spec": map[string]any{
			"endpointSelector": map[string]any{"matchLabels": map[string]any{"app.kubernetes.io/instance": name}},
			"egressDeny":       []any{map[string]any{"toEntities": []any{"kube-apiserver"}}},
		},
	}}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create the deny policy (needs the Cilium cluster): %v", err)
	}
	ctx := context.WithoutCancel(t.Context())
	t.Cleanup(func() { _ = policies.Delete(ctx, name, metav1.DeleteOptions{}) })

	frozen := func() (bool, string) {
		reason, emptySince := featureNetworkIdle(t, name)
		// The first pass says stale; later ones see the phase it caused.
		stale := reason == "agent heartbeat is stale; player count unknown" || reason == "server is Starting, not Running"
		return stale && emptySince == "", fmt.Sprintf("reason=%q emptySince=%q", reason, emptySince)
	}
	envInstance.Eventually(t, 4*time.Minute, frozen)

	past := time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339)
	if _, err := envInstance.Kubectl(t.Context(), "patch", "gameserver", name, "-n", featureNetworkNS,
		"--subresource=status", "--type=merge", "-p", `{"status":{"idle":{"emptySince":"`+past+`"}}}`); err != nil {
		t.Fatalf("backdate the idle clock: %v", err)
	}
	envInstance.Eventually(t, time.Minute, frozen)
	envInstance.Consistently(t, 30*time.Second, 3*time.Second, func() (bool, string) {
		return featureNetworkGet(t, name).GetAnnotations()[featureNetworkAsleep] == "" && featureNetworkReplicas(t, name) == 1,
			"slept with a stale heartbeat"
	})
}

func TestFeatureNetwork_WakeWindows(t *testing.T) {
	t.Parallel()
	tmpl := featureNetworkName("window-tmpl")
	featureNetworkHTTPTemplate(t, tmpl)
	// Expressions are read in UTC: the same minute an hour later must not fire.
	due := time.Now().UTC().Truncate(time.Minute).Add(2 * time.Minute)
	window := func(at time.Time) string {
		return fmt.Sprintf("%d %d %d %d *", at.Minute(), at.Hour(), at.Day(), int(at.Month()))
	}
	create := func(at time.Time) string {
		name := featureNetworkName("window")
		featureNetworkServer(t, name, tmpl,
			map[string]any{featureNetworkAsleep: time.Now().UTC().Format(time.RFC3339)},
			map[string]any{"idle": map[string]any{"enabled": true, "afterMinutes": int64(60), "wakeWindows": []any{window(at)}}})
		return name
	}
	woken, control := create(due), create(due.Add(time.Hour))
	asleep := func(name string) bool { return featureNetworkGet(t, name).GetAnnotations()[featureNetworkAsleep] != "" }

	t.Run("sleeps_until_the_tick", func(t *testing.T) {
		envInstance.Eventually(t, time.Minute, func() (bool, string) {
			reason, _ := featureNetworkIdle(t, woken)
			return reason == "asleep (no players)", "reason=" + reason
		})
		envInstance.Consistently(t, time.Until(due.Add(-5*time.Second)), 3*time.Second, func() (bool, string) {
			return asleep(woken), "woke before its window"
		})
	})
	t.Run("the_window_wakes_the_server", func(t *testing.T) {
		envInstance.Eventually(t, time.Until(due)+2*time.Minute, func() (bool, string) {
			obj := featureNetworkGet(t, woken)
			raw, _, _ := unstructured.NestedString(obj.Object, "status", "idle", "lastWakeTime")
			at, err := time.Parse(time.RFC3339, raw)
			return !asleep(woken) && err == nil && !at.Before(due) && featureNetworkReplicas(t, woken) == 1,
				fmt.Sprintf("lastWakeTime=%q annotations=%v", raw, obj.GetAnnotations())
		})
		if !asleep(control) || featureNetworkReplicas(t, control) != 0 {
			t.Fatal("the server with a window an hour later woke too")
		}
	})
}

// featureNetworkExchange sends payload to the sentinel and returns what comes
// back until it closes or want shows up.
func featureNetworkExchange(t *testing.T, waker string, port int, payload []byte, want string) string {
	t.Helper()
	local, stop := detachedPortForward(t.Context(), t, featureNetworkNS, "deployment/"+waker, port)
	defer stop()
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(local)))
	if err != nil {
		t.Fatalf("dial the sentinel: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if err := conn.SetDeadline(time.Now().Add(50 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write(payload); err != nil {
		t.Fatalf("write to the sentinel: %v", err)
	}
	var got []byte
	buf := make([]byte, 4096)
	for !bytes.Contains(got, []byte(want)) {
		n, err := conn.Read(buf)
		got = append(got, buf[:n]...)
		if err != nil {
			break
		}
	}
	return string(got)
}

func TestFeatureNetwork_WakeProtocols(t *testing.T) {
	t.Parallel()
	const mcPort, terrariaPort = 25565, 7777
	const tryAgain = "Server is waking up, try again in a moment."
	// A Minecraft login handshake (protocol 767, host "e2e") and Login Start.
	login := append([]byte{
		0x0a, 0x00, 0xff, 0x05, 0x03, 'e', '2', 'e', 0x63, 0xdd, 0x02,
		0x15, 0x00, 0x03, 'b', 'o', 't',
	}, make([]byte, 16)...)
	// A Terraria ConnectRequest: length, type 1, version string.
	terraria := append([]byte{15, 0, 1, 11}, "Terraria279"...)

	name := featureNetworkName("protocols")
	featureNetworkTemplate(t, name, map[string]any{
		"image": "busybox:1.36", "command": []any{"sleep", "100000"},
		"ports": []any{
			map[string]any{"name": "java", "containerPort": int64(mcPort), "protocol": "TCP", "advertise": true, "wakeProtocol": "minecraft"},
			map[string]any{"name": "terraria", "containerPort": int64(terrariaPort), "protocol": "TCP", "advertise": true, "wakeProtocol": "terraria"},
		},
	})
	// No node matches the selector, so the game never comes up and a held join
	// runs into the sentinel's deadline.
	featureNetworkServer(t, name, name,
		map[string]any{featureNetworkAsleep: time.Now().UTC().Format(time.RFC3339)},
		map[string]any{
			"idle":         map[string]any{"enabled": true, "afterMinutes": int64(60), "wakeOnConnect": true},
			"nodeSelector": map[string]any{"gameplane.local/e2e-nowhere": "true"},
		})
	waker := name + "-waker"
	envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
		dep, err := envInstance.K8s.AppsV1().Deployments(featureNetworkNS).Get(t.Context(), waker, metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		return dep.Status.ReadyReplicas == 1, "sentinel not ready"
	})
	notWoken := func(t *testing.T) {
		t.Helper()
		envInstance.Consistently(t, 5*time.Second, 500*time.Millisecond, func() (bool, string) {
			ann := featureNetworkGet(t, name).GetAnnotations()
			return ann[featureNetworkAsleep] != "" && ann[featureNetworkWakeReq] == "", fmt.Sprintf("woken: %v", ann)
		})
	}

	if !t.Run("each_port_parses_its_own_protocol", func(t *testing.T) {
		local, stop := detachedPortForward(t.Context(), t, featureNetworkNS, "deployment/"+waker, mcPort)
		t.Cleanup(stop)
		status, err := minecraftproto.Ping(t.Context(), net.JoinHostPort("127.0.0.1", strconv.Itoa(local)))
		if err != nil || status.Version.Name != "Asleep" {
			t.Fatalf("status ping on the Minecraft port: %+v %v", status, err)
		}
		// The same ping bytes mean nothing to the Terraria parser.
		ping := []byte{0x0a, 0x00, 0xff, 0x05, 0x03, 'e', '2', 'e', 0x63, 0xdd, 0x01, 0x01, 0x00}
		if got := featureNetworkExchange(t, waker, terrariaPort, ping, "Asleep"); got != "" {
			t.Fatalf("the Terraria port answered a Minecraft ping: %q", got)
		}
		notWoken(t)
	}) {
		return
	}

	join := func(t *testing.T, port int, payload []byte) {
		t.Helper()
		start := time.Now()
		got := featureNetworkExchange(t, waker, port, payload, tryAgain)
		if !strings.Contains(got, tryAgain) {
			t.Fatalf("join on port %d got %q after %s, want the try-again disconnect", port, got, time.Since(start))
		}
		if held := time.Since(start); held < 20*time.Second {
			t.Fatalf("join was dropped after %s, want it held to the 25 s deadline", held)
		}
	}
	if !t.Run("a_Terraria_join_wakes_and_gets_a_Terraria_disconnect", func(t *testing.T) {
		start := time.Now()
		join(t, terrariaPort, terraria)
		envInstance.Eventually(t, time.Minute, func() (bool, string) {
			ann := featureNetworkGet(t, name).GetAnnotations()
			return ann[featureNetworkAsleep] == "" && ann[featureNetworkWakeReq] != "",
				fmt.Sprintf("not woken %s after the join: %v", time.Since(start), ann)
		})
	}) {
		return
	}
	t.Run("a_held_Minecraft_login_gets_a_Minecraft_disconnect", func(t *testing.T) {
		join(t, mcPort, login)
		pod, err := envInstance.K8s.CoreV1().Pods(featureNetworkNS).Get(t.Context(), name+"-0", metav1.GetOptions{})
		if err == nil && pod.Status.Phase == corev1.PodRunning {
			t.Fatal("the game pod ran, so the deadline was not what closed the join")
		}
	})
}
