//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// featureServersStream collects a log stream; reading with a deadline would
// close the socket.
type featureServersStream struct {
	mu   sync.Mutex
	text strings.Builder
}

func featureServersTail(t *testing.T, cli *APIClient, server string) *featureServersStream {
	t.Helper()
	conn, stop := dialAuthedWS(t, cli, "/ws/servers/"+server+"/logs")
	t.Cleanup(stop)
	stream := &featureServersStream{}
	go func() {
		for {
			_, data, err := conn.Read(context.Background())
			if err != nil {
				return
			}
			stream.mu.Lock()
			stream.text.Write(data)
			stream.text.WriteByte('\n')
			stream.mu.Unlock()
		}
	}()
	return stream
}

func (s *featureServersStream) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.text.String()
}

var featureServersTickRE = regexp.MustCompile(`tick-(\d+)`)

func featureServersLastTick(text string) int {
	last := 0
	for _, match := range featureServersTickRE.FindAllStringSubmatch(text, -1) {
		if n, err := strconv.Atoi(match[1]); err == nil && n > last {
			last = n
		}
	}
	return last
}

func TestFeatureServers_Logs(t *testing.T) {
	t.Parallel()
	admin := featureAdmin(t)
	name := featureServersStart(t, "logs", map[string]any{
		"command": []any{"sh", "-c", "echo OLD-marker >> /data/game.log; i=0; " +
			"while true; do i=$((i+1)); echo tick-$i >> /data/game.log; sleep 1; done"},
		"logPath": "/data/game.log",
	}, nil)
	username, password, id := featureServersMember(t, admin, "e2e-fsrv-logs")
	featureServersAssign(t, admin, name, "invite", id, featureServersGrants("server.view", "logs.live")...)
	member := featureServersSignIn(t, username, password, name)
	history, download := "/servers/"+name+"/logs/history", "/servers/"+name+"/logs/download"
	envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
		status, body := featureServersDo(t, admin, http.MethodGet, history, nil)
		return status == http.StatusOK && strings.Contains(string(body), "tick-3"), fmt.Sprintf("%d %s", status, body)
	})

	t.Run("live-only access starts at the end and follows rotation", func(t *testing.T) {
		live, full := featureServersTail(t, member, name), featureServersTail(t, admin, name)
		wait := func(after int) {
			envInstance.Eventually(t, time.Minute, func() (bool, string) {
				a, b := featureServersLastTick(live.String()), featureServersLastTick(full.String())
				return a > after && b > after, fmt.Sprintf("last tick live=%d full=%d, want > %d", a, b, after)
			})
		}
		wait(0)
		featureServersExec(t, featureServersNS, name, "sh", "-c",
			"mv /data/game.log /data/game.log.1; echo BACKLOG-marker > /data/next.log; mv /data/next.log /data/game.log")
		// The reader with history access replays the new file: the control
		// showing the rotation was seen.
		envInstance.Eventually(t, time.Minute, func() (bool, string) {
			return strings.Contains(full.String(), "BACKLOG-marker"), full.String()
		})
		wait(featureServersLastTick(full.String()) + 2)
		for _, marker := range []string{"OLD-marker", "BACKLOG-marker"} {
			if got := live.String(); strings.Contains(got, marker) {
				t.Errorf("live-only stream replayed %s: %q", marker, got)
			}
		}
	})

	t.Run("history and download return the stored log", func(t *testing.T) {
		var page struct {
			Text string `json:"text"`
		}
		featureServersGet(t, admin, history, &page)
		file := checkedWorkloadRequest(t, admin, http.MethodGet, download, nil, http.StatusOK)
		for label, text := range map[string]string{"history": page.Text, "download": string(file)} {
			if !strings.Contains(text, "BACKLOG-marker") || !featureServersTickRE.MatchString(text) {
				t.Errorf("%s does not hold the log file: %q", label, text)
			}
		}
	})

	t.Run("live, history and download are separate permissions", func(t *testing.T) {
		expect := func(wantHistory, wantDownload int) {
			t.Helper()
			for path, want := range map[string]int{history: wantHistory, download: wantDownload} {
				if status, body := featureServersDo(t, member, http.MethodGet, path, nil); status != want {
					t.Errorf("GET %s: %d %s, want %d", path, status, body, want)
				}
			}
		}
		expect(http.StatusForbidden, http.StatusForbidden)
		featureServersAssign(t, admin, name, "edit", id, featureServersGrants("server.view", "logs.history")...)
		expect(http.StatusOK, http.StatusForbidden)
		featureServersAssign(t, admin, name, "edit", id, featureServersGrants("server.view", "logs.download")...)
		expect(http.StatusForbidden, http.StatusOK)
	})
}
