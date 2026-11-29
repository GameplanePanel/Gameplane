//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

func TestColdWakeFleet_ConcurrentJoins(t *testing.T) {
	if os.Getenv("GAMEPLANE_E2E_GAME_BOT") == "" {
		t.Skip("real client drill runs in an isolated game-bot kind job")
	}
	ctx := t.Context()
	cluster := os.Getenv("GAMEPLANE_E2E_CLUSTER")
	if cluster == "" {
		t.Fatal("missing isolated kind cluster name")
	}
	if out, err := envInstance.Kubectl(ctx, "config", "current-context"); err != nil || strings.TrimSpace(out) != "kind-"+cluster {
		t.Fatalf("refusing operator restart outside the selected kind cluster: %q %v", out, err)
	}
	k := func(args ...string) string {
		t.Helper()
		out, err := envInstance.Kubectl(ctx, args...)
		if err != nil {
			t.Fatalf("kubectl %v: %s (%v)", args, out, err)
		}
		return out
	}
	// This matrix leg has its own operator, networking and node container.
	// Keep the trial on the submitted image and restore the original args.
	operator := envInstance.K8s.AppsV1().Deployments("gameplane-system")
	original, err := operator.Get(ctx, "gameplane-operator", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	restore, err := json.Marshal([]map[string]any{{"op": "replace", "path": "/spec/template/spec/containers/0/args", "value": original.Spec.Template.Spec.Containers[0].Args}})
	if err != nil {
		t.Fatal(err)
	}
	k("-n", "gameplane-system", "patch", "deployment", "gameplane-operator", "--type=json", "-p",
		`[{"op":"add","path":"/spec/template/spec/containers/0/args/-","value":"--wake-start-limit=1"}]`)
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		defer cancel()
		if _, err := operator.Patch(cleanup, original.Name, types.JSONPatchType, restore, metav1.PatchOptions{}); err != nil {
			t.Errorf("restore isolated operator: %v", err)
		}
	})
	k("-n", "gameplane-system", "rollout", "status", "deployment/gameplane-operator", "--timeout=3m")
	mc := minecraftBotSpec()
	mc.Template, mc.Expose, mc.WakeProtocol = "fleet-minecraft", "NodePort", "minecraft"
	secondMC := mc
	secondMC.Template = "fleet-minecraft-second"
	// Only the cold boots delay loading the real saved world. The first
	// exits once before opening its listeners and restarts in the same Pod.
	mc.Probes = nil
	mc.Players = map[string]any{"list": map[string]any{"command": "list"}}
	mc.Command = []any{"/bin/sh", "-ec", `if [ -e /data/.wake-cold ]; then
		if [ ! -e /data/.wake-restarted ]; then touch /data/.wake-restarted; sleep 8; exit 42; fi
		sleep 35
	fi
	exec /image/scripts/start`}
	tw := gameBotSpec{Template: "fleet-teeworlds", Game: "teeworlds", DisplayName: "Teeworlds 0.7.5", Image: "gameplane-test/wake-teeworlds:ci",
		Expose: "Hostport", WakeProtocol: "generic", ProbePort: 8303, Ports: []gamePort{{Name: "game", Port: 8303, Protocol: "UDP"}},
		MountPath: "/world", StorageSize: "64Mi", ReadyTimeout: 3 * time.Minute,
		Resources: gameResources{ReqCPU: "50m", ReqMem: "128Mi", LimCPU: "1", LimMem: "512Mi"},
		Probes: map[string]any{"readiness": map[string]any{
			"exec":          map[string]any{"command": []any{"sh", "-ec", "test -f /tmp/world-ready || { python3 /opt/teeworlds-join.py --inside -game teeworlds -addr 127.0.0.1:8303 -user readycheck -deadline 12000ms && touch /tmp/world-ready; }"}},
			"periodSeconds": int64(5), "timeoutSeconds": int64(15),
		}}}
	mcName, ns := createGameBotServer(t, envInstance, mc)
	envInstance.Eventually(t, mc.ReadyTimeout, func() (bool, string) {
		ready, err := checkFleetWorld(ctx, ns, mcName, false)
		return ready && err == nil, "waiting for Minecraft to answer its first player query"
	})
	worldRevision := waitForFleetWorldQuery(t, ns, mcName, "")
	k("-n", ns, "exec", mcName+"-0", "-c", "game", "--", "touch", "/data/.wake-cold")
	parkFleetGame(ctx, t, ns, mcName)
	secondName, _ := createGameBotServer(t, envInstance, secondMC)
	parkFleetGame(ctx, t, ns, secondName)
	twName, _ := createGameBotServer(t, envInstance, tw)
	parkFleetGame(ctx, t, ns, twName)
	nodes, err := envInstance.K8s.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil || len(nodes.Items) != 1 {
		t.Fatalf("expected one dedicated kind node: %v", err)
	}
	node := nodes.Items[0]
	nodeIP := ""
	for _, address := range node.Status.Addresses {
		if address.Type == "InternalIP" {
			nodeIP = address.Address
			break
		}
	}
	if nodeIP == "" {
		t.Fatal("kind node lacks an InternalIP")
	}
	client := filepath.Join(t.TempDir(), "join-once")
	run := exec.CommandContext(ctx, "go", "build", "-o", client, "./cmd/join-once")
	if out, err := run.CombinedOutput(); err != nil {
		t.Fatalf("build join adapter: %v %s", err, out)
	}
	adapter, err := filepath.Abs("testdata/wake-burst/teeworlds-join.py")
	if err != nil {
		t.Fatal(err)
	}
	reportDir := os.Getenv("GAMEPLANE_E2E_WAKE_REPORTS")
	if reportDir == "" {
		reportDir = t.TempDir()
	}
	if err := os.MkdirAll(reportDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for round := 1; round <= 2; round++ {
		targets := []map[string]any{}
		for _, entry := range []struct {
			name, game, exposure, protocol string
			port                           int
		}{
			{mcName, mc.Game, mc.Expose, "tcp", mc.ProbePort},
			{secondName, secondMC.Game, secondMC.Expose, "tcp", secondMC.ProbePort},
			{twName, tw.Game, tw.Expose, "udp", tw.ProbePort},
		} {
			path, port := "Hostport", entry.port
			if entry.exposure == "NodePort" {
				path = "Service"
				svc, err := envInstance.K8s.CoreV1().Services(ns).Get(ctx, entry.name, metav1.GetOptions{})
				if err != nil {
					t.Fatal(err)
				}
				port = 0
				for _, servicePort := range svc.Spec.Ports {
					if servicePort.Name == "game" {
						port = int(servicePort.NodePort)
					}
				}
				if port == 0 {
					t.Fatal("missing allocated game NodePort")
				}
			}
			target := map[string]any{"name": entry.name, "namespace": ns, "game": entry.game, "path": path, "protocol": entry.protocol,
				"addr": net.JoinHostPort(nodeIP, fmt.Sprint(port)), "clients": 2, "objectiveSeconds": 300, "deadlineSeconds": 360, "attemptSeconds": 25, "retrySeconds": 2}
			if entry.game == "teeworlds" {
				target["adapter"] = adapter
			}
			targets = append(targets, target)
		}
		plan := filepath.Join(t.TempDir(), "targets.json")
		data, err := json.Marshal(targets)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(plan, data, 0o600); err != nil {
			t.Fatal(err)
		}
		lead := mcName
		args := []string{"wake_burst.py", "--plan", plan, "--client", client, "--context", "kind-" + cluster,
			"--restart-operator", "gameplane-system/gameplane-operator", "--kind-node", node.Name}
		blocked := ""
		if round == 2 {
			lead, blocked = secondName, secondName
			// Only this sleeping game needs the missing worker label. The
			// operator, its waker, and the other two games remain placeable.
			if _, exists := node.Labels[fleetWorkerLabel]; exists {
				t.Fatal("fixture worker label already in use")
			}
			k("-n", ns, "patch", "gameserver", blocked, "--type=merge", "-p", fmt.Sprintf(`{"spec":{"nodeSelector":{%q:"available"}}}`, fleetWorkerLabel))
			t.Cleanup(func() {
				cleanup, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				if _, err := envInstance.Kubectl(cleanup, "label", "node", node.Name, fleetWorkerLabel+"-"); err != nil {
					t.Errorf("restore fixture worker label: %v", err)
				}
			})
			args = append(args, "--expect-withdrawal")
		} else {
			args = append(args, "--expect-lead-exit-code", "42")
		}
		args = append(args, "--lead-target", ns+"/"+lead)
		cmd := exec.CommandContext(ctx, "python3", args...)
		finishStarts := observeFleetStarts(ctx, ns, []string{mcName, secondName, twName}, mcName, blocked, node.Name, 1)
		out, runErr := cmd.CombinedOutput()
		starts, err := finishStarts()
		if writeErr := os.WriteFile(filepath.Join(reportDir, fmt.Sprintf("round-%d-admission.json", round)), starts, 0o600); writeErr != nil {
			t.Fatal(writeErr)
		}
		if err != nil {
			t.Errorf("fleet admission: %v", err)
		}
		if err := os.WriteFile(filepath.Join(reportDir, fmt.Sprintf("round-%d.json", round)), out, 0o600); err != nil {
			t.Fatal(err)
		}
		if runErr != nil {
			t.Fatalf("cold join burst: %v\n%s", runErr, out)
		}
		waitForFleetWorldQuery(t, ns, mcName, worldRevision)
		if round == 1 {
			parkFleetGame(ctx, t, ns, secondName)
			mc.Expose, tw.Expose = "Hostport", "NodePort"
			for name, expose := range map[string]string{mcName: mc.Expose, twName: tw.Expose} {
				k("-n", ns, "patch", "gameserver", name, "--type=merge", "-p", fmt.Sprintf(`{"spec":{"networking":{"expose":%q}}}`, expose))
				envInstance.Eventually(t, 4*time.Minute, func() (bool, string) {
					pod, err := envInstance.K8s.CoreV1().Pods(ns).Get(ctx, name+"-0", metav1.GetOptions{})
					if err != nil {
						return false, err.Error()
					}
					for _, container := range pod.Spec.Containers {
						if container.Name != "game" {
							continue
						}
						for _, port := range container.Ports {
							if port.Name == "game" && (port.HostPort > 0) == (expose == "Hostport") && pod.DeletionTimestamp.IsZero() {
								ready, err := envInstance.PodIsReady(ctx, ns, pod.Name)
								return ready && err == nil, fmt.Sprint(err)
							}
						}
					}
					return false, "awaiting exposure rollout"
				})
				parkFleetGame(ctx, t, ns, name)
			}
		}
	}
}

const fleetWorkerLabel = "e2e.gameplane.local/cold-wake-worker"

var vanillaPlayerList = regexp.MustCompile(`There are [0-9]+ of a max of [0-9]+ players online`)

// Verify what the deployed agent actually queried, including after the server
// generation changes from NodePort to Hostport between rounds.
func waitForFleetWorldQuery(t *testing.T, ns, name, expectedRevision string) string {
	t.Helper()
	var revision string
	envInstance.Eventually(t, time.Minute, func() (bool, string) {
		gs, err := envInstance.Dyn.Resource(gameServerGVR).Namespace(ns).Get(t.Context(), name, metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		revision = gs.GetAnnotations()["gameplane.local/effective-template-revision"]
		if revision == "" || (expectedRevision != "" && revision != expectedRevision) {
			return false, fmt.Sprintf("effective world template revision %q, expected %q", revision, expectedRevision)
		}
		pod, err := envInstance.K8s.CoreV1().Pods(ns).Get(t.Context(), name+"-0", metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		for _, c := range pod.Spec.Containers {
			if c.Name == "game" && c.ReadinessProbe != nil {
				return false, "slow-world fixture unexpectedly has a kubelet game readiness probe"
			}
		}
		uid, _, _ := unstructured.NestedString(gs.Object, "status", "agent", "playerQuery", "podUID")
		raw, _, _ := unstructured.NestedString(gs.Object, "status", "agent", "playerQuery", "observedAt")
		observed, err := time.Parse(time.RFC3339Nano, raw)
		for _, c := range pod.Status.ContainerStatuses {
			if c.Name == "game" && c.State.Running != nil && err == nil &&
				uid == string(pod.UID) && observed.After(c.State.Running.StartedAt.Time) {
				return true, ""
			}
		}
		return false, "no native player query from the current Minecraft process"
	})
	return revision
}

func checkFleetWorld(ctx context.Context, ns, slow string, serviceBacked bool) (bool, error) {
	// Read the selector first: a game that answers RCON during this sample
	// may legitimately take over the Service on the same reconcile.
	var selector string
	if serviceBacked {
		svc, err := envInstance.K8s.CoreV1().Services(ns).Get(ctx, slow, metav1.GetOptions{})
		if err != nil {
			return false, err
		}
		selector = svc.Spec.Selector["app.kubernetes.io/name"]
	}
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	reply, err := envInstance.Kubectl(probeCtx, "-n", ns, "exec", slow+"-0", "-c", "game", "--", "rcon-cli", "list")
	ready := err == nil && vanillaPlayerList.MatchString(reply)
	if !ready && serviceBacked && selector != "gameplane-waker" {
		return false, fmt.Errorf("public Service routed away from the waker while %s was loading", slow)
	}
	return ready, nil
}

// Use one snapshot of all desired replica counts and the games' own startup
// signals. Neither the cap nor the recovery assertion reads the reservation ledger.
func observeFleetStarts(ctx context.Context, ns string, targets []string, slow, blocked, node string, limit int) func() ([]byte, error) {
	stop := make(chan struct{})
	done := make(chan struct{})
	type sample struct {
		ElapsedMS         int64    `json:"elapsedMs"`
		Starting          []string `json:"starting"`
		ReadyWhileLoading bool     `json:"podReadyBeforeGame"`
		WorkerRecovered   bool     `json:"workerRecovered"`
		BlockedReason     string   `json:"blockedReason,omitempty"`
	}
	var samples []sample
	seen := make(map[string]bool)
	var sampleErr error
	var loaded, sawReadyLoading, sawCompetingWake, sawRestartedLoading, workerRecovered bool
	var blockedReason string
	go func() {
		defer close(done)
		began := time.Now()
		tick := time.NewTicker(500 * time.Millisecond)
		defer tick.Stop()
		for {
			sets, err := envInstance.K8s.AppsV1().StatefulSets(ns).List(ctx, metav1.ListOptions{})
			if err != nil {
				sampleErr = fmt.Errorf("sample fleet StatefulSets: %w", err)
				return
			}
			starting := []string{}
			readyLoading, blockedAtZero := false, false
			for _, set := range sets.Items {
				if !slices.Contains(targets, set.Name) || set.Spec.Replicas == nil {
					continue
				}
				if *set.Spec.Replicas == 0 {
					blockedAtZero = blockedAtZero || set.Name == blocked
					continue
				}
				if set.Name == slow && set.Status.ReadyReplicas > 0 && !loaded {
					loaded, err = checkFleetWorld(ctx, ns, slow, blocked == "")
					if err != nil {
						sampleErr = err
						return
					}
					readyLoading = !loaded
					sawReadyLoading = sawReadyLoading || readyLoading
				}
				if set.Status.ReadyReplicas == 0 || (set.Name == slow && !loaded) {
					starting = append(starting, set.Name)
					seen[set.Name] = true
				}
			}
			if readyLoading && blocked == "" {
				if !sawRestartedLoading {
					pod, err := envInstance.K8s.CoreV1().Pods(ns).Get(ctx, slow+"-0", metav1.GetOptions{})
					if err != nil {
						sampleErr = err
						return
					}
					for _, c := range pod.Status.ContainerStatuses {
						if c.Name == "game" && c.RestartCount == 1 && c.State.Running != nil {
							sawRestartedLoading = true
						}
					}
				}
				for _, name := range targets {
					if name == slow || sawCompetingWake || !sawRestartedLoading {
						continue
					}
					game, err := envInstance.Dyn.Resource(gameServerGVR).Namespace(ns).Get(ctx, name, metav1.GetOptions{})
					if err != nil {
						sampleErr = err
						return
					}
					ann := game.GetAnnotations()
					sawCompetingWake = ann["gameplane.local/idle-wake-requested"] != ann["gameplane.local/idle-wake-completed"]
				}
			}
			if blocked != "" && !workerRecovered {
				game, err := envInstance.Dyn.Resource(gameServerGVR).Namespace(ns).Get(ctx, blocked, metav1.GetOptions{})
				if err != nil {
					sampleErr = err
					return
				}
				reason, _, _ := unstructured.NestedString(game.Object, "status", "idle", "reason")
				if strings.Contains(strings.ToLower(reason), "unschedulable") {
					blockedReason = reason
				}
				if blockedAtZero && len(starting) > 0 && blockedReason != "" {
					_, err := envInstance.K8s.CoreV1().Pods(ns).Get(ctx, blocked+"-0", metav1.GetOptions{})
					if err != nil && !apierrors.IsNotFound(err) {
						sampleErr = err
						return
					}
					if apierrors.IsNotFound(err) {
						if _, err := envInstance.Kubectl(ctx, "label", "node", node, fleetWorkerLabel+"=available"); err != nil {
							sampleErr = fmt.Errorf("restore eligible worker during competing startup: %w", err)
							return
						}
						workerRecovered = true
					}
				}
			}
			slices.Sort(starting)
			next := sample{time.Since(began).Milliseconds(), starting, readyLoading, workerRecovered, blockedReason}
			if len(samples) == 0 || !slices.Equal(samples[len(samples)-1].Starting, starting) ||
				samples[len(samples)-1].ReadyWhileLoading != readyLoading || samples[len(samples)-1].WorkerRecovered != workerRecovered ||
				samples[len(samples)-1].BlockedReason != blockedReason {
				samples = append(samples, next)
			}
			if len(starting) > limit {
				sampleErr = fmt.Errorf("observed %d simultaneous starts above limit %d: %v", len(starting), limit, starting)
				return
			}
			select {
			case <-stop:
				return
			case <-ctx.Done():
				sampleErr = ctx.Err()
				return
			case <-tick.C:
			}
		}
	}()
	return func() ([]byte, error) {
		close(stop)
		<-done
		if sampleErr == nil && len(seen) != len(targets) {
			sampleErr = fmt.Errorf("observed %d of %d distinct startups", len(seen), len(targets))
		}
		if sampleErr == nil && (!sawReadyLoading || !loaded) {
			sampleErr = fmt.Errorf("missed %s startup: Pod Ready during load=%t, in-game player list answered=%t", slow, sawReadyLoading, loaded)
		}
		if sampleErr == nil && blocked == "" && !sawCompetingWake {
			sampleErr = fmt.Errorf("no competing wake token during %s restarted world load", slow)
		}
		if sampleErr == nil && blocked != "" && !workerRecovered {
			sampleErr = fmt.Errorf("%s did not drain and allow another game to start before worker recovery (reason %q)", blocked, blockedReason)
		}
		data, err := json.MarshalIndent(samples, "", "  ")
		if err != nil {
			return nil, err
		}
		return data, sampleErr
	}
}

func parkFleetGame(ctx context.Context, t *testing.T, ns, name string) {
	t.Helper()
	patch := []byte(fmt.Sprintf(`{"metadata":{"annotations":{"gameplane.local/idle-asleep-since":%q}}}`, time.Now().UTC().Format(time.RFC3339)))
	if _, err := envInstance.Dyn.Resource(gameServerGVR).Namespace(ns).Patch(ctx, name, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
		t.Fatal(err)
	}
	envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
		_, podErr := envInstance.K8s.CoreV1().Pods(ns).Get(ctx, name+"-0", metav1.GetOptions{})
		waker, err := envInstance.K8s.AppsV1().Deployments(ns).Get(ctx, name+"-waker", metav1.GetOptions{})
		return apierrors.IsNotFound(podErr) && err == nil && waker.Status.ReadyReplicas == 1, fmt.Sprint(podErr, err)
	})
}
