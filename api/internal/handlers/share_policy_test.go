package handlers

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

type sharePolicyFixture struct {
	store *db.Store
	reg   *kube.Registry
	game  *unstructured.Unstructured
	owner int64
	token string
}

func newSharePolicyFixture(t *testing.T, legacy, admin bool) sharePolicyFixture {
	t.Helper()
	f := sharePolicyFixture{store: newTestStore(t), reg: kube.NewRegistry(scope.DefaultCluster)}
	if admin {
		f.owner = bindingTestAdmin(t, f.store)
	} else {
		f.owner = seedUser(t, f.store, "owner", "viewer", "")
	}
	f.game = newShareTestServer("arena", f.owner)
	f.game.SetUID("server-uid")
	f.game.SetResourceVersion("11")
	annotations := f.game.GetAnnotations()
	annotations["gameplane.local/description"] = "Community server"
	f.game.SetAnnotations(annotations)
	f.reg.Set(scope.DefaultCluster, shareTestClient(f.game))
	uid := string(f.game.GetUID())
	if legacy {
		uid = ""
	}
	f.token = f.mint(t, scope.DefaultCluster, uid)
	return f
}

func (f sharePolicyFixture) mint(t *testing.T, cl, uid string) string {
	t.Helper()
	token, _, err := f.store.CreateShareLinkForServer(t.Context(), cl, f.game.GetNamespace(), f.game.GetName(), uid, f.owner, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func (f sharePolicyFixture) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := f.store.DB.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}

func (f sharePolicyFixture) block(t *testing.T, action, selectors string) {
	t.Helper()
	f.exec(t, `INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
		VALUES(?,?,'local','local-generation',?,?,'arena','server-uid',?,?)`,
		action, f.owner, f.game.GetNamespace(), "uid-"+f.game.GetNamespace(), action, selectors)
}

func (f sharePolicyFixture) call(t *testing.T, method string, want int) sharePublicResp {
	t.Helper()
	path := "/shares/" + f.token
	if method == http.MethodPost {
		path += "/start"
	}
	// Even a signed-in visitor with a wildcard must not supply any rights.
	visitor := testAdminUser()
	visitor.ID = f.owner + 1
	visitor.Perms["*"] = visitor.Perms[scope.DefaultCluster]
	req := httptest.NewRequestWithContext(auth.WithUser(t.Context(), visitor), method, path, nil)
	req.RemoteAddr = t.Name() + ":1"
	rr := httptest.NewRecorder()
	mountSharesRouter(f.reg, f.store).ServeHTTP(rr, req)
	if rr.Code != want || rr.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%s: status %d, want %d and no-store, got %v %s", method, rr.Code, want, rr.Header(), rr.Body)
	}
	if want == http.StatusNotFound && !bytes.Equal(rr.Body.Bytes(), wantShareNotFoundBody) {
		t.Fatalf("revealed the reason for denial: %s", rr.Body)
	}
	var view sharePublicResp
	if want == http.StatusOK {
		if err := json.Unmarshal(rr.Body.Bytes(), &view); err != nil || view.ServerName != "arena" || view.Status != "Running" {
			t.Fatalf("public view %s: %v", rr.Body, err)
		}
	}
	return view
}

func (f sharePolicyFixture) denied(t *testing.T) {
	t.Helper()
	f.call(t, http.MethodGet, http.StatusNotFound)
	f.call(t, http.MethodPost, http.StatusNotFound)
	link, err := f.store.LookupShareLink(t.Context(), f.token)
	if err != nil || link.LastUsed != nil || link.RevokedAt != nil {
		t.Fatalf("denial consumed or revoked a live link: %+v, %v", link, err)
	}
	for _, action := range f.reg.Default().Dynamic.(*dynamicfake.FakeDynamicClient).Actions() {
		if action.GetVerb() == "patch" {
			t.Fatal("denied link issued a wake")
		}
	}
}

func TestPublicShareRequiresCurrentOwnerAccess(t *testing.T) {
	for _, mode := range []string{"suspended", "pending", "cutover", "blocked", "role-block", "primary-admin", "legacy", "malformed-policy"} {
		t.Run(mode, func(t *testing.T) {
			f := newSharePolicyFixture(t, mode == "legacy", mode == "primary-admin")
			restore := func() { f.exec(t, "DELETE FROM access_blocks") }
			switch mode {
			case "suspended":
				f.exec(t, "UPDATE users SET suspended=1 WHERE id=?", f.owner)
				restore = func() { f.exec(t, "UPDATE users SET suspended=0 WHERE id=?", f.owner) }
			case "pending":
				f.exec(t, `INSERT INTO member_account_invitations(user_id,registration_uid,namespace_uid,server_uid,email,session_epoch)
					VALUES(?,'','','','',0)`, f.owner)
				restore = func() { f.exec(t, "DELETE FROM member_account_invitations WHERE user_id=?", f.owner) }
			case "cutover":
				f.exec(t, "UPDATE access_reset_state SET active=0")
				restore = func() { f.exec(t, "UPDATE access_reset_state SET active=1") }
			case "role-block":
				ns := f.game.GetNamespace()
				f.exec(t, `INSERT INTO server_access_memberships(user_id,cluster,namespace,server_name,registration_uid,namespace_uid,server_uid,grants)
					VALUES(?,'local',?,'arena','local-generation',?,'server-uid','[]')`, f.owner, ns, "uid-"+ns)
				f.exec(t, `INSERT INTO server_access_member_roles(user_id,registration_uid,namespace_uid,server_uid,role_id)
					VALUES(?,'local-generation',?,'server-uid','administrator')`, f.owner, "uid-"+ns)
				f.exec(t, `INSERT INTO access_blocks(id,subject_role,cluster,registration_uid,namespace,namespace_uid,action,selectors)
					VALUES('role','administrator','local','local-generation',?,?,'server.view','[]')`, ns, "uid-"+ns)
			case "malformed-policy":
				f.block(t, "server.view", "{")
			default:
				f.block(t, "server.view", "[]")
			}
			f.denied(t)
			restore()
			if got := f.call(t, http.MethodGet, http.StatusOK); !got.CanStart {
				t.Fatalf("restored permission did not revive wake: %+v", got)
			}
			f.call(t, http.MethodPost, http.StatusAccepted)
		})
	}
}

func TestPublicShareProjectsOnlyPermittedFieldsAndWake(t *testing.T) {
	for _, mode := range []string{"players", "description", "address", "suspend", "blocked-wake", "idle-disabled", "stale-agent", "unrelated"} {
		t.Run(mode, func(t *testing.T) {
			f := newSharePolicyFixture(t, false, false)
			switch mode {
			case "players":
				f.block(t, "players.count", "[]")
			case "description":
				f.block(t, "settings.general.view", `[{"field":"description"}]`)
			case "address":
				f.block(t, "settings.networking.view", `[{"field":"hostname"}]`)
			case "suspend":
				f.block(t, "settings.lifecycle.view", `[{"field":"suspend"}]`)
				if err := unstructured.SetNestedField(f.game.Object, true, "spec", "suspend"); err != nil {
					t.Fatal(err)
				}
			case "blocked-wake":
				f.block(t, "power.wake", "[]")
			case "idle-disabled":
				unstructured.RemoveNestedField(f.game.Object, "spec", "idle")
			case "stale-agent":
				unstructured.RemoveNestedField(f.game.Object, "status", "agent", "lastHeartbeat")
			case "unrelated":
				f.block(t, "power.start", "[]")
			}
			f.reg.Set(scope.DefaultCluster, shareTestClient(f.game))
			view := f.call(t, http.MethodGet, http.StatusOK)
			wake := mode != "blocked-wake" && mode != "idle-disabled" && mode != "suspend"
			if view.CanStart != wake || view.ManuallyStopped || (view.Address == nil) != (mode == "address") ||
				(view.PlayersOnline == nil) != (mode == "players" || mode == "stale-agent") || (view.Description == "") != (mode == "description") {
				t.Fatalf("incorrect public projection: %+v", view)
			}
			if wake {
				f.call(t, http.MethodPost, http.StatusAccepted)
			} else {
				f.call(t, http.MethodPost, http.StatusNotFound)
			}
		})
	}
}

func TestPublicShareRevalidatesAfterSlowServerRead(t *testing.T) {
	for _, mode := range []string{"suspend", "view-block", "owner", "version", "uid"} {
		t.Run(mode, func(t *testing.T) {
			f := newSharePolicyFixture(t, false, false)
			dyn := f.reg.Default().Dynamic.(*dynamicfake.FakeDynamicClient)
			reads := 0
			dyn.PrependReactor("get", "gameservers", func(ktesting.Action) (bool, runtime.Object, error) {
				reads++
				if reads%2 == 1 {
					return false, nil, nil
				}
				live := f.game.DeepCopy()
				switch mode {
				case "suspend":
					f.exec(t, "UPDATE users SET suspended=1 WHERE id=?", f.owner)
				case "view-block":
					if reads == 2 {
						f.block(t, "server.view", "[]")
					}
				case "owner":
					live.SetAnnotations(newShareTestServer("arena", f.owner+1).GetAnnotations())
				case "version":
					live.SetResourceVersion("12")
				case "uid":
					live.SetUID("replacement")
				}
				return true, live, nil
			})
			f.denied(t)
		})
	}
}

func TestPublicShareRetriesAHeartbeatWithFreshValues(t *testing.T) {
	f := newSharePolicyFixture(t, false, false)
	dyn := f.reg.Default().Dynamic.(*dynamicfake.FakeDynamicClient)
	reads := 0
	dyn.PrependReactor("get", "gameservers", func(ktesting.Action) (bool, runtime.Object, error) {
		reads++
		if reads == 2 {
			live := f.game.DeepCopy()
			live.SetResourceVersion("12")
			if err := unstructured.SetNestedField(live.Object, int64(6), "status", "agent", "playersOnline"); err != nil {
				t.Fatal(err)
			}
			if err := dyn.Tracker().Update(kube.GVRs["servers"], live, live.GetNamespace()); err != nil {
				t.Fatal(err)
			}
		}
		return false, nil, nil
	})
	if view := f.call(t, http.MethodGet, http.StatusOK); view.PlayersOnline == nil || *view.PlayersOnline != 6 || reads != 4 {
		t.Fatalf("expected one fresh resolution after heartbeat, got %+v with %d reads", view, reads)
	}
}

func TestPublicShareRedactsTokenOnErrorsAndRateLimit(t *testing.T) {
	f := newSharePolicyFixture(t, false, false)
	dyn := f.reg.Default().Dynamic.(*dynamicfake.FakeDynamicClient)
	dyn.PrependReactor("patch", "gameservers", func(ktesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("public wake failed")
	})
	var logs bytes.Buffer
	original := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(original)
	f.call(t, http.MethodPost, http.StatusInternalServerError)
	// Exhaust this test's limiter key without waiting for remote reads.
	for auth.ShareLimiter.AllowUser(t.Name()) {
	}
	f.call(t, http.MethodGet, http.StatusTooManyRequests)
	f.call(t, http.MethodPost, http.StatusTooManyRequests)
	if !bytes.Contains(logs.Bytes(), []byte("/shares/<token>/start")) || !bytes.Contains(logs.Bytes(), []byte("status=429")) ||
		bytes.Contains(logs.Bytes(), []byte(f.token)) {
		t.Fatal("share errors must log the redacted route and never the token")
	}
}

func TestPublicShareRelayBlockPreservesIndependentAddress(t *testing.T) {
	f := newSharePolicyFixture(t, false, false)
	status := f.game.Object["status"].(map[string]any)
	relay := map[string]any{"tunnelProvider": "frp", "host": "private-relay.example", "port": int64(31200)}
	status["endpoints"] = append([]any{relay}, status["endpoints"].([]any)...)
	f.reg.Set(scope.DefaultCluster, shareTestClient(f.game))
	if view := f.call(t, http.MethodGet, http.StatusOK); view.Address == nil || view.Address.Host != "private-relay.example" {
		t.Fatalf("expected preferred public relay, got %+v", view.Address)
	}
	f.block(t, "settings.networking.view", `[{"field":"tunnel.frp.serverAddr"}]`)
	if view := f.call(t, http.MethodGet, http.StatusOK); view.Address == nil || view.Address.Host != "play.example.com" {
		t.Fatalf("expected only the independently authorized address, got %+v", view.Address)
	}
}

func shareTestLoadBalancer(game *unstructured.Unstructured, ip string) *corev1.Service {
	controller := true
	return &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: game.GetName(), Namespace: game.GetNamespace(), OwnerReferences: []metav1.OwnerReference{{
			APIVersion: game.GetAPIVersion(), Kind: "GameServer", Name: game.GetName(), UID: game.GetUID(), Controller: &controller,
		}}},
		Spec: corev1.ServiceSpec{
			Type: corev1.ServiceTypeLoadBalancer, ClusterIP: "10.43.0.1",
			Ports: []corev1.ServicePort{{Name: "game", Port: 25565, Protocol: corev1.ProtocolTCP}},
		},
		Status: corev1.ServiceStatus{LoadBalancer: corev1.LoadBalancerStatus{Ingress: []corev1.LoadBalancerIngress{{IP: ip}}}},
	}
}

func TestPublicShareRequiresAssignedLoadBalancerIP(t *testing.T) {
	for _, mode := range []string{"private-assignment", "missing", "pending", "cluster-ip", "different-ip", "other-owner", "port", "protocol", "revoked"} {
		t.Run(mode, func(t *testing.T) {
			f := newSharePolicyFixture(t, false, false)
			ip := "10.0.8.3"
			if mode == "pending" || mode == "cluster-ip" {
				ip = "10.43.0.1"
			}
			ep := f.game.Object["status"].(map[string]any)["endpoints"].([]any)[0].(map[string]any)
			ep["host"], ep["serviceAddress"] = ip, ip
			k := shareTestClient(f.game)
			f.reg.Set(scope.DefaultCluster, k)
			svc := shareTestLoadBalancer(f.game, ip)
			switch mode {
			case "pending":
				svc.Status.LoadBalancer.Ingress = nil
			case "different-ip":
				svc.Status.LoadBalancer.Ingress[0].IP = "10.0.8.4"
			case "other-owner":
				svc.OwnerReferences[0].UID = "other-uid"
			case "port":
				svc.Spec.Ports[0].Port++
			case "protocol":
				svc.Spec.Ports[0].Protocol = corev1.ProtocolUDP
			case "revoked":
				k.Typed.(*kubefake.Clientset).PrependReactor("get", "services", func(ktesting.Action) (bool, runtime.Object, error) {
					f.block(t, "server.view", "[]")
					return false, nil, nil
				})
			}
			if mode != "missing" {
				if _, err := k.Typed.CoreV1().Services(svc.Namespace).Create(t.Context(), svc, metav1.CreateOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "revoked" {
				f.denied(t)
				return
			}
			view := f.call(t, http.MethodGet, http.StatusOK)
			if mode == "private-assignment" {
				if view.Address == nil || view.Address.Host != ip || view.Address.Port != 25565 {
					t.Fatalf("missing assigned address: %+v", view.Address)
				}
			} else if view.Address != nil {
				t.Fatalf("exposed unverified address: %+v", view.Address)
			}
		})
	}
}

func TestPublicShareLegacyCreationMustPrecedeLink(t *testing.T) {
	for _, mode := range []string{"unknown", "same-second"} {
		t.Run(mode, func(t *testing.T) {
			f := newSharePolicyFixture(t, true, false)
			link, err := f.store.LookupShareLink(t.Context(), f.token)
			if err != nil {
				t.Fatal(err)
			}
			var created time.Time
			if mode == "same-second" {
				created = link.CreatedAt
			}
			f.game.SetCreationTimestamp(metav1.NewTime(created))
			f.reg.Set(scope.DefaultCluster, shareTestClient(f.game))
			f.denied(t)
			for _, method := range []string{http.MethodPatch, http.MethodDelete} {
				status, body := shareReq(t, mountSharesRouter(f.reg, f.store), method, "/servers/arena/shares/"+link.ID, map[string]bool{"canStart": true}, &auth.User{ID: f.owner}, "")
				if status != http.StatusNotFound {
					t.Fatalf("%s ambiguous legacy link: %d %s", method, status, body)
				}
			}
		})
	}
}

func TestPublicShareSeparatesHomonymsAcrossRegistrations(t *testing.T) {
	f := newSharePolicyFixture(t, false, false)
	registration := newCluster("paired", nil, nil)
	registration.SetUID("paired-id")
	f.reg.Set(scope.DefaultCluster, shareTestClient(f.game, registration))
	f.reg.SetWithUID("paired", registration.GetUID(), shareTestClient(f.game.DeepCopy()))
	f.block(t, "server.view", "[]")
	f.denied(t)
	f.token = f.mint(t, "paired", string(f.game.GetUID()))
	f.call(t, http.MethodGet, http.StatusOK)
	f.call(t, http.MethodPost, http.StatusAccepted)
	// Replace the registration during the last server read. The watched
	// client still has the expected server and the original registration UID.
	paired, _ := f.reg.Get("paired")
	reads := 0
	paired.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("get", "gameservers", func(ktesting.Action) (bool, runtime.Object, error) {
		reads++
		if reads == 2 {
			registration.SetUID("replacement")
			if err := f.reg.Default().Dynamic.(*dynamicfake.FakeDynamicClient).Tracker().Update(kube.GVRCluster, registration, ""); err != nil {
				t.Fatal(err)
			}
		}
		return false, nil, nil
	})
	f.call(t, http.MethodGet, http.StatusNotFound)
	f.call(t, http.MethodPost, http.StatusNotFound)
	if reads != 2 {
		t.Fatalf("server reads across replaced registration: %d, want 2", reads)
	}
}
