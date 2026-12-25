//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	zomboidImage      = "sknnr/zomboid-dedicated-server:v1.1.1"
	zomboidInstallDir = "/home/steam/zomboid"
	zomboidClientPod  = "e2e-project-zomboid-join-client"
	// zomboidClientName is the name the fake client gives its first player.
	zomboidClientName = "Client1"
)

// zomboidServerScript runs the image's entrypoint with two settings it has no
// variable for: -nosteam, because the fake client has no Steam account, and
// DoLuaChecksum=false, because the server otherwise kicks the client at the
// last step of the join. It also sets the memory limit before the first start,
// which would otherwise use the game's default of 8 GB.
const zomboidServerScript = `set -e
sed -e 's|^  -servername "${SERVER_NAME}"$|& -nosteam|' \
    -e 's|^init_server$|modify_jvm_config; init_server|' \
    -e 's|^modify_server_config$|&; config_editor --config "${SERVER_CONFIG}" --key DoLuaChecksum --value false|' \
    /home/steam/entrypoint.sh > /tmp/entrypoint.sh
for want in ' -nosteam' '^modify_jvm_config; init_server' 'DoLuaChecksum'; do
  grep -q -e "$want" /tmp/entrypoint.sh || { echo "entrypoint changed: no line for $want" >&2; exit 1; }
done
exec bash /tmp/entrypoint.sh`

// zomboidClientScript waits until the test has copied the client files, then
// runs the fake client against the game Service named in $SERVER. One player
// walks in a circle, and the client retries until the server accepts it.
const zomboidClientScript = `set -e
until [ -f /tmp/client-ready ]; do sleep 1; done
cd ` + zomboidInstallDir + `
host=$(getent ahostsv4 "$SERVER" | awk 'NR==1 {print $1}')
cat > /tmp/scenario.json <<EOF
{"version": "1",
 "config": {
  "client": {
   "connection": {"serverHost": "$host", "serverPort": 16261, "interval": 1500, "timeout": 10000, "delay": 15000},
   "statistics": {"period": 10, "id": 1}},
  "player": {"fps": 10, "predict": 1000, "damage": 0.0, "voip": false},
  "movement": {"radius": 50, "motion": {
   "aim": 2, "sneak": 3, "sneakrun": 4, "walk": 5, "run": 8, "sprint": 12,
   "pedestrian": {"min": 5, "max": 12}, "vehicle": {"min": 40, "max": 80}}}},
 "movements": [
  {"id": 1, "description": "bot", "spawn": {"x": 10629, "y": 9661}, "type": "Circle", "motion": "Walk",
   "radius": 5, "speed": 5, "direction": "N", "connect": 0, "disconnect": 0, "reconnect": 0, "teleport": 0}]}
EOF
export LD_LIBRARY_PATH=linux64:.:jre64/lib
exec jre64/bin/java -Xmx1g -Dzomboid.steam=0 -Djava.library.path=linux64/ \
  --enable-native-access=ALL-UNNAMED -cp java/:java/projectzomboid.jar \
  zombie.network.FakeClientManager -scenarios=/tmp/scenario.json -id=1`

// TestGameServer_ProjectZomboidBot_Joined boots a real Project Zomboid server
// and joins it with FakeClientManager, the load-test client the developers ship
// inside the dedicated server files. The join counts only when the server
// itself lists the player.
//
// The client runs in its own pod outside the games namespace and dials the game
// Service, like a real player. The gameprobe image can't hold it, because we
// may not redistribute game files, so the test copies the three folders it needs
// (about 330 MB) from the running server. That also keeps both on one version.
//
// The server downloads about 7 GB from Steam at start, so the test needs public
// egress. Not parallel: it is one of the real-game boots.
func TestGameServer_ProjectZomboidBot_Joined(t *testing.T) {
	skipUnlessGameInScope(t, "project-zomboid")

	gsName, ns := createGameBotServer(t, envInstance, gameBotSpec{
		Game:        "project-zomboid",
		Template:    "e2e-project-zomboid-join",
		DisplayName: "E2E Project Zomboid Join",
		Image:       zomboidImage,
		Command:     []any{"/bin/bash", "-c", zomboidServerScript},
		Env: map[string]string{
			"HOME":           "/home/steam",
			"MAX_MEMORY":     "3072m",
			"ADMIN_PASSWORD": "gameplane-e2e-admin",
			"SERVER_NAME":    "e2e",
			"PUBLIC":         "false",
			"MAX_PLAYERS":    "4",
			"RCON_PORT":      "27015",
		},
		Ports: []gamePort{
			{Name: "game", Port: 16261, Protocol: "UDP"},
			{Name: "direct", Port: 16262, Protocol: "UDP"},
			{Name: "rcon", Port: 27015, Protocol: "TCP"},
		},
		StorageSize: "2Gi",
		MountPath:   "/home/steam/zomboid_data",
		Resources: gameResources{
			ReqCPU: "1",
			ReqMem: "4Gi",
			LimCPU: "4",
			LimMem: "8Gi",
		},
		ReadyTimeout: 20 * time.Minute,
		RCON: map[string]any{
			"protocol":    "source",
			"port":        int64(27015),
			"passwordEnv": "RCON_PASSWORD",
		},
		// The server opens RCON last, after the world is loaded.
		Probes: map[string]any{
			"readiness": map[string]any{
				"tcpSocket":           map[string]any{"port": "rcon"},
				"initialDelaySeconds": int64(30),
				"periodSeconds":       int64(10),
				"failureThreshold":    int64(10),
			},
		},
	})

	// The check below must be able to fail: nobody is on the server yet.
	envInstance.Eventually(t, 5*time.Minute, func() (bool, string) {
		out, err := zomboidPlayers(t, ns, gsName)
		if err != nil {
			return false, fmt.Sprintf("list players: %v: %s", err, out)
		}
		return strings.Contains(out, "Players connected"), out
	})
	if out, err := zomboidPlayers(t, ns, gsName); err != nil || strings.Contains(out, zomboidClientName) {
		t.Fatalf("players before the join: %q (err %v), want none", out, err)
	}

	startZomboidClient(t, ns, gsName)

	envInstance.Eventually(t, 4*time.Minute, func() (bool, string) {
		out, err := zomboidPlayers(t, ns, gsName)
		if err != nil {
			return false, fmt.Sprintf("list players: %v: %s", err, out)
		}
		return strings.Contains(out, "-"+zomboidClientName), "server lists: " + out
	})
}

// zomboidPlayers asks the server for its player list over RCON. It runs the
// image's own RCON client in the game container, because this server opens
// RCON on the pod address only.
func zomboidPlayers(t *testing.T, ns, gsName string) (string, error) {
	t.Helper()
	return envInstance.Kubectl(t.Context(), "exec", "-n", ns, gsName+"-0", "-c", "game", "--",
		"bash", "-c", `rcon --address "$(hostname -i):27015" --password "$RCON_PASSWORD" players`)
}

// startZomboidClient creates the client pod, copies the client files into it
// from the running server and lets the client start.
func startZomboidClient(t *testing.T, ns, gsName string) {
	t.Helper()
	pods := envInstance.K8s.CoreV1().Pods(probeNamespace)
	now := int64(0)
	remove := func() error {
		return pods.Delete(context.Background(), zomboidClientPod, metav1.DeleteOptions{GracePeriodSeconds: &now})
	}
	if err := remove(); err != nil && !apierrors.IsNotFound(err) {
		t.Fatalf("delete old client pod: %v", err)
	}
	envInstance.Eventually(t, time.Minute, func() (bool, string) {
		_, err := pods.Get(t.Context(), zomboidClientPod, metav1.GetOptions{})
		return apierrors.IsNotFound(err), fmt.Sprintf("old client pod: %v", err)
	})

	var (
		uid       = int64(10000) // the image's "steam" user
		nonRoot   = true
		noPrivEsc = false
	)
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: zomboidClientPod, Namespace: probeNamespace},
		Spec: corev1.PodSpec{
			RestartPolicy: corev1.RestartPolicyNever,
			SecurityContext: &corev1.PodSecurityContext{
				RunAsNonRoot:   &nonRoot,
				RunAsUser:      &uid,
				RunAsGroup:     &uid,
				SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
			},
			Containers: []corev1.Container{{
				Name:    "client",
				Image:   zomboidImage,
				Command: []string{"/bin/bash", "-c", zomboidClientScript},
				Env: []corev1.EnvVar{
					{Name: "HOME", Value: "/home/steam"},
					{Name: "SERVER", Value: fmt.Sprintf("%s.%s.svc.cluster.local", gsName, ns)},
				},
				SecurityContext: &corev1.SecurityContext{
					AllowPrivilegeEscalation: &noPrivEsc,
					Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
				},
			}},
		},
	}
	if _, err := pods.Create(t.Context(), pod, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create client pod: %v", err)
	}
	t.Cleanup(func() {
		out, _ := envInstance.Kubectl(context.Background(), "logs", "-n", probeNamespace, zomboidClientPod, "--tail=50")
		t.Logf("client log:\n%s", out)
		_ = remove()
	})
	envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
		ready, err := envInstance.PodIsReady(t.Context(), probeNamespace, zomboidClientPod)
		return ready, fmt.Sprintf("client pod ready=%t err=%v", ready, err)
	})

	copyZomboidClientFiles(t, ns, gsName)
	if out, err := envInstance.KubectlExec(t, probeNamespace, zomboidClientPod, "touch", "/tmp/client-ready"); err != nil {
		t.Fatalf("start client: %v: %s", err, out)
	}
}

// copyZomboidClientFiles streams the game's Java code, its Java runtime and its
// native libraries from the server's game container into the client pod.
func copyZomboidClientFiles(t *testing.T, ns, gsName string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()

	var packErrs, unpackErrs bytes.Buffer
	pack := exec.CommandContext(ctx, "kubectl", "--context", envInstance.Context,
		"exec", "-n", ns, gsName+"-0", "-c", "game", "--",
		"tar", "-C", zomboidInstallDir, "-cf", "-", "java", "jre64", "linux64")
	pack.Stderr = &packErrs
	unpack := exec.CommandContext(ctx, "kubectl", "--context", envInstance.Context,
		"exec", "-i", "-n", probeNamespace, zomboidClientPod, "--",
		"tar", "-C", zomboidInstallDir, "-xf", "-")
	unpack.Stderr = &unpackErrs

	stream, err := pack.StdoutPipe()
	if err != nil {
		t.Fatalf("pipe client files: %v", err)
	}
	unpack.Stdin = stream
	if err := pack.Start(); err != nil {
		t.Fatalf("read client files: %v", err)
	}
	unpackErr := unpack.Run()
	if unpackErr != nil {
		cancel() // the reader is gone, so stop the writer too
	}
	packErr := pack.Wait()
	if unpackErr != nil || packErr != nil {
		t.Fatalf("copy client files: read: %v %s; write: %v %s", packErr, packErrs.String(), unpackErr, unpackErrs.String())
	}
}
