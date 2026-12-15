package ws

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/coder/websocket"
	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// gameContainer is the StatefulSet's main game container name (set by the
// operator). Init containers run before it.
const gameContainer = "game"

// podLogPollInterval is how often we re-check pod status while waiting for
// the next container in the startup sequence to begin emitting logs.
const podLogPollInterval = time.Second

// mountPodLogs streams a server's startup-through-runtime output over a
// WebSocket via the Kubernetes pod-log API. It uses the selected cluster's
// kubeconfig, so it works even when agent mTLS isn't configured.
//
// Live-only access follows new game output. With history, from=start
// (the default) stitches the permitted startup timeline in pod order,
// and from=end tails the running game container's recent lines.
//
// Each log line is delivered as a text WS frame, matching the agent
// /logs/tail protocol so the dashboard's Logs tab renders both sources
// identically.
func mountPodLogs(r chi.Router, reg *kube.Registry) {
	mountPodHistory(r, reg)
	r.Get("/ws/servers/{name}/logs/pod", func(w http.ResponseWriter, req *http.Request) {
		k, ok := streamClient(w, req, reg)
		if !ok {
			return
		}
		(&podLogProxy{k: k}).handle(w, req)
	})
}

type podLogProxy struct {
	k      *kube.Client
	podUID types.UID
}

func (h *podLogProxy) handle(w http.ResponseWriter, req *http.Request) {
	name := chi.URLParam(req, "name")
	ns, err := scope.Resolve(req)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	// StatefulSet replica naming — the operator pins replicas=1, so -0 is
	// the only pod that ever exists for a given GameServer.
	if len(validation.IsDNS1123Subdomain(name)) != 0 {
		httperr.WriteMessage(w, req, messages.New("server.ws.invalid_server_name", nil))
		return
	}
	podName := name + "-0"
	fromEnd := req.URL.Query().Get("from") == "end"

	conn, err := websocket.Accept(w, req, nil)
	if err != nil {
		return
	}
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()

	ctx, cancel := context.WithCancel(req.Context())
	defer cancel()
	go keepWebSocketAlive(ctx, conn, webSocketPingInterval)

	// Drain the read side so a client-initiated close cancels ctx and tears
	// the log stream(s) down promptly.
	go func() {
		for {
			if _, _, rerr := conn.Read(ctx); rerr != nil {
				cancel()
				return
			}
		}
	}()

	// Preserve the provisioning retry protocol: a pod not yet created
	// accepts the WS, then closes with TryAgainLater instead of an HTTP error.
	pod, err := serverPod(ctx, h.k, ns, name)
	if err != nil {
		_ = conn.Close(websocket.StatusTryAgainLater, "pod unavailable")
		return
	}
	h.podUID = pod.UID

	replay := rbac.LogReplayAllowed(ctx)
	if fromEnd || !replay {
		// A nil TailLines reads the entire log. Live-only streams must
		// explicitly request zero lines before following the game.
		var tail int64
		if replay {
			tail = 200
		}
		if serr := h.streamContainer(ctx, conn, ns, podName, gameContainer, &tail, false); serr != nil && ctx.Err() == nil {
			_ = conn.Close(websocket.StatusTryAgainLater, "pod logs unavailable")
		}
		return
	}

	h.streamTimeline(ctx, conn, ns, podName)
}

// Match the pod tail endpoint's container restriction for both live and paged logs.
func canReadSetupLogs(ctx context.Context) bool {
	b, bound := access.ServerFrom(ctx)
	if !bound {
		return access.RuntimeFrom(ctx) == nil
	}
	return b.Snapshot.FullBaselineRead()
}

// streamTimeline streams permitted init/setup containers' logs in pod order,
// then the game container, over the one connection.
func (h *podLogProxy) streamTimeline(ctx context.Context, conn *websocket.Conn, ns, podName string) {
	pod, err := h.readPod(ctx, ns, podName)
	if err != nil {
		// Pod not created yet / transient API error. The dashboard
		// reconnects, so close cleanly rather than erroring.
		_ = conn.Close(websocket.StatusTryAgainLater, "pod unavailable")
		return
	}

	type step struct {
		name   string
		isInit bool
	}
	steps := make([]step, 0, len(pod.Spec.InitContainers)+1)
	if canReadSetupLogs(ctx) {
		for i := range pod.Spec.InitContainers {
			steps = append(steps, step{name: pod.Spec.InitContainers[i].Name, isInit: true})
		}
	}
	steps = append(steps, step{name: gameContainer})
	// Phase markers only help when there's more than one phase to label.
	multi := len(steps) > 1

	for _, s := range steps {
		if !h.waitForStart(ctx, ns, podName, s.name, s.isInit) {
			return // ctx cancelled or pod vanished
		}
		// Follow to EOF: an init container's stream ends when it terminates;
		// the game container's follows until exit or client disconnect.
		if serr := h.streamContainer(ctx, conn, ns, podName, s.name, nil, multi); serr != nil {
			return
		}
		if s.isInit && h.containerFailed(ctx, ns, podName, s.name) {
			// A setup step failed → the game container will never start, so
			// stop here. The user sees the failing setup output, not a hang.
			return
		}
	}
}

// streamContainer copies one container's log lines to the WebSocket. A nil
// tail streams from the start; a non-nil tail limits to the recent lines
// before following.
func (h *podLogProxy) streamContainer(ctx context.Context, conn *websocket.Conn, ns, podName, container string, tail *int64, marker bool) error {
	if _, err := h.readPod(ctx, ns, podName); err != nil {
		return err
	}
	opts := &corev1.PodLogOptions{Container: container, Follow: true, TailLines: tail}
	stream, err := h.k.Typed.CoreV1().Pods(ns).GetLogs(podName, opts).Stream(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = stream.Close() }()

	// Kubernetes addresses the pod log subresource by name, without UID
	// preconditions. Verify the actual pod again after opening the stream
	// and before publishing even the setup container's name.
	if _, err := h.readPod(ctx, ns, podName); err != nil {
		return err
	}
	if !StreamAuthorized(ctx) {
		_ = conn.Close(websocket.StatusPolicyViolation, "stream access changed")
		return rbac.ErrServerIdentityChanged
	}
	if marker {
		h.writeMarker(ctx, conn, container)
	}
	sc := bufio.NewScanner(stream)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Copy the scanner's buffer — it's reused on the next Scan — and
		// re-add the newline streamFile preserves, so the web client's line
		// splitter behaves the same for both sources.
		line := append([]byte(nil), sc.Bytes()...)
		line = append(line, '\n')
		if werr := conn.Write(ctx, websocket.MessageText, line); werr != nil {
			return werr
		}
	}
	return sc.Err()
}

// waitForStart blocks until the named container has begun emitting logs
// (Running or Terminated), polling pod status. It returns false when ctx
// is cancelled or the pod can't be read.
func (h *podLogProxy) waitForStart(ctx context.Context, ns, podName, container string, isInit bool) bool {
	for {
		if ctx.Err() != nil {
			return false
		}
		pod, err := h.readPod(ctx, ns, podName)
		if err != nil {
			return false
		}
		if started, _ := containerLogState(pod, container, isInit); started {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(podLogPollInterval):
		}
	}
}

// containerFailed reports whether the named container has terminated with a
// non-zero exit code (best-effort; false on read error).
func (h *podLogProxy) containerFailed(ctx context.Context, ns, podName, container string) bool {
	pod, err := h.readPod(ctx, ns, podName)
	if err != nil {
		return false
	}
	_, failed := containerLogState(pod, container, true)
	return failed
}

// readPod stops a timeline when the pod is replaced or no longer belongs
// to the selected GameServer. Log subrequests are addressed only by name.
func (h *podLogProxy) readPod(ctx context.Context, ns, name string) (*corev1.Pod, error) {
	var pod *corev1.Pod
	var err error
	if b, bound := access.ServerFrom(ctx); bound {
		t := b.Server.Target
		if t.Namespace != ns || t.Name+"-0" != name {
			return nil, apierrors.NewNotFound(schema.GroupResource{Resource: "pods"}, name)
		}
		pod, err = h.k.ServerPod(ctx, ns, t.Name, types.UID(t.UID))
	} else {
		pod, err = h.k.Typed.CoreV1().Pods(ns).Get(ctx, name, metav1.GetOptions{})
	}
	if err != nil {
		return nil, err
	}
	if pod.UID != h.podUID || pod.DeletionTimestamp != nil {
		return nil, apierrors.NewNotFound(schema.GroupResource{Resource: "pods"}, name)
	}
	return pod, nil
}

// writeMarker emits a thin section header so the user can tell the setup
// phases apart in the stitched stream.
func (h *podLogProxy) writeMarker(ctx context.Context, conn *websocket.Conn, name string) {
	_ = conn.Write(ctx, websocket.MessageText, []byte(fmt.Sprintf("── %s ──\n", name)))
}

// containerLogState reports whether the named container's logs are
// available (it has started) and whether it already terminated non-zero.
func containerLogState(pod *corev1.Pod, name string, isInit bool) (started, failed bool) {
	statuses := pod.Status.ContainerStatuses
	if isInit {
		statuses = pod.Status.InitContainerStatuses
	}
	for i := range statuses {
		if statuses[i].Name != name {
			continue
		}
		switch st := statuses[i].State; {
		case st.Running != nil:
			return true, false
		case st.Terminated != nil:
			return true, st.Terminated.ExitCode != 0
		default:
			return false, false // waiting to start
		}
	}
	return false, false
}
