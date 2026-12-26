package ws

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

type metricFixture struct {
	ctx       context.Context
	rt        *access.Runtime
	k         *kube.Client
	tps, seed sa.StatusMetric
}

func newMetricFixture(t *testing.T, ids ...string) metricFixture {
	t.Helper()
	tps := sa.StatusMetric{ID: "tps", DisplayName: "Server TPS", Unit: "Hz", Command: "tps", Regex: "TPS: (?P<value>[0-9]+)"}
	seed := sa.StatusMetric{ID: "seed", DisplayName: "World seed", Command: "seed", Regex: "Seed: (?P<value>[0-9]+)"}
	f := newStatusFixture(t, "test-game", "source", tps, seed)
	f.tps, f.seed = tps, seed
	if err := f.grant(f.ctx, ids...); err != nil {
		t.Fatal(err)
	}
	return f
}

func newStatusFixture(t *testing.T, game, protocol string, metrics ...sa.StatusMetric) metricFixture {
	t.Helper()
	data, err := json.Marshal(metrics)
	if err != nil {
		t.Fatal(err)
	}
	var rows []any
	if err := json.Unmarshal(data, &rows); err != nil {
		t.Fatal(err)
	}
	ctx, store, k, reg := newGameRouteFixture(t, map[string]any{
		"game": game, "image": "image", "rcon": map[string]any{"protocol": protocol},
		"capabilities": map[string]any{"status": map[string]any{"metrics": rows}},
	}, `[{"action":"server.view"}]`)
	return metricFixture{ctx: ctx, rt: &access.Runtime{Registry: reg, Store: store}, k: k}
}

func (f metricFixture) grant(ctx context.Context, ids ...string) error {
	return f.grantMetrics(ctx, false, ids...)
}

func (f metricFixture) grantMetrics(ctx context.Context, counts bool, ids ...string) error {
	srv, err := f.rt.Resolve(ctx, "local", scope.DefaultNamespace, "alpha")
	if err != nil {
		return err
	}
	var selectors []sa.Selector
	for _, id := range ids {
		sel := srv.Request("metrics.view", sa.Selector{Field: id}, access.Projection("metrics.view")).Selector
		if sel.Definition == "" {
			return fmt.Errorf("missing metric selector for %q", id)
		}
		selectors = append(selectors, sel)
	}
	permissions := []sa.Grant{{Action: "server.view"}, {Action: "metrics.view", Selectors: selectors}}
	if counts {
		permissions = append(permissions, sa.Grant{Action: "players.count"})
	}
	grants, err := json.Marshal(permissions)
	if err != nil {
		return err
	}
	_, err = f.rt.Store.DB.ExecContext(ctx, "UPDATE server_access_memberships SET grants=? WHERE user_id=42", string(grants))
	return err
}

func (f metricFixture) router(t *testing.T, agent http.HandlerFunc) http.Handler {
	t.Helper()
	srv := httptest.NewTLSServer(agent)
	t.Cleanup(srv.Close)
	p := &proxy{k: f.k, transport: testDirectTransport(srv)}
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(f.rt, nil))
	r.Get("/servers/{name}/status", p.gameHTTP("/status"))
	return r
}

func statusCall(ctx context.Context, t *testing.T, router http.Handler, token string, code int, want string) {
	t.Helper()
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/servers/alpha/status?metric=caller-supplied&expectedUID=gs-uid", nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if body := strings.TrimSpace(rec.Body.String()); rec.Code != code || body != want {
		t.Fatalf("got %d %q, want %d %q", rec.Code, body, code, want)
	}
}

const visibleTPS = `[{"id":"tps","displayName":"Server TPS","value":"18","unit":"Hz"}]`

func TestStatusNeverUsesAnUnboundAgentRoute(t *testing.T) {
	f := newMetricFixture(t, "tps")
	agent := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		t.Errorf("unexpected unbound agent request: %s", req.URL)
		http.NotFound(w, req)
	}))
	defer agent.Close()
	p := &proxy{k: f.k, transport: testDirectTransport(agent)}
	r := chi.NewRouter()
	r.Get("/servers/{name}/status", p.gameHTTP("/status"))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(f.ctx, http.MethodGet, "/servers/alpha/status", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unbound status: %d %s", rec.Code, rec.Body)
	}
}

func TestScopedMetricCannotDispatchMutationEvenWithExactDirectGrant(t *testing.T) {
	f := newMetricFixture(t, "tps")
	templates := f.k.Dynamic.Resource(kube.GVRs["templates"])
	tmpl, err := templates.Get(f.ctx, "tmplx", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	caps := tmpl.Object["spec"].(map[string]any)["capabilities"].(map[string]any)
	rows := caps["status"].(map[string]any)["metrics"].([]any)
	rows[0].(map[string]any)["command"] = "stats; #kick Alex"
	if _, err := templates.Update(f.ctx, tmpl, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := f.grant(f.ctx, "tps"); err != nil {
		t.Fatal(err)
	}
	router := f.router(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("protected operation sent as a metric: %s", r.URL)
		http.NotFound(w, r)
	})
	statusCall(f.ctx, t, router, "", 403, "no visible readouts")
}

func TestScopedMetricsCannotProbeKnownActionsOrPlayerData(t *testing.T) {
	for _, tc := range []struct {
		game, protocol string
		commands       []string
	}{
		{"minecraft-java", "source", []string{"difficulty hard", "list", "seed; time set noon"}},
		{"vintage-story", "source", []string{"stats", "list clients"}},
		{"palworld", "palworld", []string{"save", "announce hey", "players", "settings"}},
		{"conan-exiles", "source", []string{"ListPlayers", "listbans"}},
	} {
		t.Run(tc.game, func(t *testing.T) {
			var ids []string
			var metrics []sa.StatusMetric
			for i, cmd := range tc.commands {
				id := fmt.Sprintf("alias-%d", i)
				ids = append(ids, id)
				metrics = append(metrics, sa.StatusMetric{ID: id, Command: cmd, Regex: "(?P<value>.*)"})
			}
			f := newStatusFixture(t, tc.game, tc.protocol, metrics...)
			if err := f.grantMetrics(f.ctx, true, ids...); err != nil {
				t.Fatal(err)
			}
			router := f.router(t, func(w http.ResponseWriter, r *http.Request) {
				t.Errorf("protected command reached the agent: %s", r.URL)
				http.NotFound(w, r)
			})
			statusCall(f.ctx, t, router, "", 403, "no visible readouts")
		})
	}
}

func TestScopedMetricCountBlockPreventsDispatchAndDisclosure(t *testing.T) {
	for _, tc := range []struct {
		game, protocol        string
		count, other          sa.StatusMetric
		otherValue, otherBody string
	}{
		{"minecraft-java", "source",
			sa.StatusMetric{ID: "online", DisplayName: "Online", Command: "list", Regex: `There are (?P<value>\d+) of a max`},
			sa.StatusMetric{ID: "difficulty", DisplayName: "Difficulty", Command: "difficulty", Regex: `The difficulty is (?P<value>\w+)`},
			"normal", `[{"id":"difficulty","displayName":"Difficulty","value":"normal"}]`},
		{"palworld", "palworld",
			sa.StatusMetric{ID: "online", DisplayName: "Online", Command: "metrics", Regex: `"currentplayernum":(?P<value>\d+)`},
			sa.StatusMetric{ID: "server-fps", DisplayName: "Server frame rate", Command: "metrics", Regex: `"serverfps"\s*:\s*(?P<value>[0-9]+)\s*[,}]`, Unit: "FPS", Performance: &sa.PerformanceMetric{Signal: "frame_rate", Unit: "per_second"}},
			"30", `[{"id":"server-fps","displayName":"Server frame rate","value":"30","unit":"FPS"}]`},
	} {
		t.Run(tc.game, func(t *testing.T) {
			f := newStatusFixture(t, tc.game, tc.protocol, tc.count, tc.other)
			if err := f.grant(f.ctx, tc.count.ID); err != nil {
				t.Fatal(err)
			}
			var calls atomic.Int32
			router := f.router(t, func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				m, value := tc.count, "2"
				if n == 3 {
					m, value = tc.other, tc.otherValue
				}
				proof := m.Definition(tc.game, tc.protocol)
				if proof == "" || !slices.Equal(r.URL.Query()["metric"], []string{m.ID + ":" + proof}) {
					t.Errorf("wrong metric selection at call %d: %v", n, r.URL)
				}
				if n == 2 {
					_, err := f.rt.Store.DB.ExecContext(r.Context(), `INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
						VALUES('count-hold',42,'local','registration',?,'ns','alpha','gs-uid','players.count','[]')`, scope.DefaultNamespace)
					if err != nil {
						t.Error(err)
					}
				}
				_ = json.NewEncoder(w).Encode([]sa.MetricReading{{ID: m.ID, Definition: proof, Value: value}})
			})
			statusCall(f.ctx, t, router, "", 403, "no visible readouts")
			if calls.Load() != 0 {
				t.Fatal("queried count without players.count")
			}
			if err := f.grantMetrics(f.ctx, true, tc.count.ID); err != nil {
				t.Fatal(err)
			}
			statusCall(f.ctx, t, router, "", 200, `[{"id":"online","displayName":"Online","value":"2"}]`)
			// The second request gains a Block in flight. The next request
			// must honor the same Block without contacting the agent.
			statusCall(f.ctx, t, router, "", 403, "no visible readouts")
			statusCall(f.ctx, t, router, "", 403, "no visible readouts")
			if calls.Load() != 2 {
				t.Fatalf("blocked request reached the agent: %d calls", calls.Load())
			}
			if err := f.grantMetrics(f.ctx, true, tc.count.ID, tc.other.ID); err != nil {
				t.Fatal(err)
			}
			statusCall(f.ctx, t, router, "", 200, tc.otherBody)
			if calls.Load() != 3 {
				t.Fatal("independent metric was not queried exactly once")
			}
		})
	}
}

func TestScopedMetricsDiscardUnverifiedResponsesAndNeverRequestHiddenCommands(t *testing.T) {
	f := newMetricFixture(t, "tps")
	proof := f.tps.Definition("test-game", "source")
	const unavailable = "readouts unavailable"
	cases := []struct {
		agent  int
		body   string
		status int
		want   string
	}{
		{200, `[{"id":"tps","definition":"` + proof + `","value":"18"}]`, 200, visibleTPS},
		{204, "", 200, "[]"},
		{404, "private old agent", 502, unavailable},
		{409, "private stale implementation", 502, unavailable},
		{200, `[{"id":"tps","value":"private"}]`, 502, unavailable},
		{200, `[{"id":"tps","definition":"different","value":"private"}]`, 502, unavailable},
		{200, `[{"id":"seed","definition":"` + proof + `","value":"private"}]`, 502, unavailable},
		{200, `[{"id":"tps","definition":"` + proof + `","value":"18","raw":"private"}]`, 502, unavailable},
		{200, `[{"id":"tps","definition":"` + proof + `","value":"18","Value":"private"}]`, 502, unavailable},
		{200, "[]", 502, unavailable},
	}
	var calls atomic.Int32
	router := f.router(t, func(w http.ResponseWriter, r *http.Request) {
		i := int(calls.Add(1)) - 1
		if i >= len(cases) || r.Method != "GET" || r.URL.Path != "/v1/targets/gs-uid/scoped/status/v1" ||
			!slices.Equal(r.URL.Query()["metric"], []string{"tps:" + proof}) {
			t.Errorf("unexpected metric request: %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(cases[i].agent)
		_, _ = io.WriteString(w, cases[i].body)
	})
	for _, tc := range cases {
		statusCall(f.ctx, t, router, "", tc.status, tc.want)
	}
	if int(calls.Load()) != len(cases) {
		t.Fatalf("unexpected number of upstream calls: %d", calls.Load())
	}
}

func TestScopedMetricsIntersectGrantsAndCurrentDefinitionsAfterFetch(t *testing.T) {
	for _, change := range []string{"duplicate", "partial", "definition", "block", "server", "session"} {
		t.Run(change, func(t *testing.T) {
			f := newMetricFixture(t, "tps", "seed")
			first := sa.MetricReading{ID: "tps", Definition: f.tps.Definition("test-game", "source"), Value: "18"}
			second := sa.MetricReading{ID: "seed", Definition: f.seed.Definition("test-game", "source"), Value: "private"}
			router := f.router(t, func(w http.ResponseWriter, r *http.Request) {
				ctx := r.Context()
				if !slices.Equal(r.URL.Query()["metric"], []string{"tps:" + first.Definition, "seed:" + second.Definition}) {
					t.Errorf("wrong selected metrics: %s", r.URL)
				}
				var err error
				switch change {
				case "duplicate":
					second.ID, second.Definition = first.ID, first.Definition
				case "partial":
					err = f.grant(ctx, "tps")
				case "definition":
					templates := f.k.Dynamic.Resource(kube.GVRs["templates"])
					tmpl, getErr := templates.Get(ctx, "tmplx", metav1.GetOptions{})
					if getErr != nil {
						t.Error(getErr)
						return
					}
					tmpl.Object["spec"].(map[string]any)["image"] = "new-image"
					if _, err = templates.Update(ctx, tmpl, metav1.UpdateOptions{}); err == nil {
						// Both IDs remain permitted under the *new* implementation.
						err = f.grant(ctx, "tps", "seed")
					}
				case "block":
					_, err = f.rt.Store.DB.ExecContext(ctx, `INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
						VALUES('hold',42,'local','registration',?,'ns','alpha','gs-uid','metrics.view','[]')`, scope.DefaultNamespace)
				case "server":
					obj, getErr := f.k.GetServer(ctx, scope.DefaultNamespace, "alpha")
					if getErr != nil {
						t.Error(getErr)
						return
					}
					obj.SetUID("replacement")
					_, err = f.k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(scope.DefaultNamespace).Update(ctx, obj, metav1.UpdateOptions{})
				case "session":
					_, err = f.rt.Store.DB.ExecContext(ctx, "UPDATE users SET session_epoch=session_epoch+1 WHERE id=42")
				}
				if err != nil {
					t.Error(err)
				}
				_ = json.NewEncoder(w).Encode([]sa.MetricReading{second, first})
			})
			switch change {
			case "duplicate":
				statusCall(f.ctx, t, router, "", 502, "readouts unavailable")
			case "partial":
				statusCall(f.ctx, t, router, "", 200, visibleTPS)
			default:
				statusCall(f.ctx, t, router, "", 403, "no visible readouts")
			}
		})
	}
}

func TestScopedMetricsRecheckOriginalMCPTokenBeforeDisclosure(t *testing.T) {
	f := newMetricFixture(t, "tps")
	sessions := auth.NewSessionStore(f.rt.Store)
	sessions.SetWorkloadPolicy(f.rt.Registry, rbac.WorkloadPermissionAllowed)
	tok, token, err := sessions.CreateMCPToken(f.ctx, 42, "metrics", 7)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	router := f.router(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("MCP bearer reached agent")
		}
		if calls.Add(1) == 2 {
			if err := sessions.RevokeMCPToken(r.Context(), 42, tok.ID); err != nil {
				t.Error(err)
			}
		}
		_ = json.NewEncoder(w).Encode([]sa.MetricReading{{ID: "tps", Definition: f.tps.Definition("test-game", "source"), Value: "18"}})
	})
	guard := sessions.Authenticate(sessions.MCPTokenGuard(router))
	statusCall(t.Context(), t, guard, token, 200, visibleTPS)
	statusCall(t.Context(), t, guard, token, 403, "no visible readouts")
	if calls.Load() != 2 {
		t.Fatalf("MCP reads did not both reach the agent: %d", calls.Load())
	}
}
