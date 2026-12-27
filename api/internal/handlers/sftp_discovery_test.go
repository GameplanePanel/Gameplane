package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// Keep real credential and policy lookups. Only inject the concurrent edit
// during the final service/session registration check, after enumeration.
type sftpDiscoveryRegistry struct {
	*kube.Registry
	probes  int
	handoff func()
}

func (reg *sftpDiscoveryRegistry) RegistrationUID(ctx context.Context, cluster string) (string, error) {
	uid, err := reg.Registry.RegistrationUID(ctx, cluster)
	reg.probes++
	if reg.probes == 2 && reg.handoff != nil {
		reg.handoff()
		reg.handoff = nil
	}
	return uid, err
}

func TestSFTPTargetUsesOnlyTheChosenNamespace(t *testing.T) {
	ctx := t.Context()
	const other = "other-games"
	withAllowedNamespaces(t, []string{scope.DefaultNamespace, other})
	env := newSFTPLoginEnv(t)
	user, id := env.seedUser(t, "x")
	pgBind(t, env.store, id, assignedServersOnly)
	pw, err := env.sessions.GenerateAndStoreSFTPPassword(ctx, id, 24)
	if err != nil {
		t.Fatal(err)
	}
	reg := bindingTestRegistry()
	k, _ := reg.Get(scope.DefaultCluster)
	env.sessions.SetWorkloadPolicy(reg, rbac.WorkloadPermissionAllowed)
	service, raw, err := env.sessions.CreateSFTPServiceToken(ctx, scope.DefaultCluster)
	if err != nil {
		t.Fatal(err)
	}
	env.svcID, env.svcRaw = service.ID, raw
	env.files = rbac.NewFileAccess(reg, reg)
	env.files.Runtime = &access.Runtime{Registry: reg, Store: env.store}
	for _, ns := range scope.AllowedNamespaces {
		srv := sftpFakeServer(ns, "same", id+100)
		srv.SetAPIVersion("gameplane.local/v1alpha1")
		srv.SetKind("GameServer")
		srv.SetUID(types.UID("same-" + ns))
		srv.SetResourceVersion("1")
		if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Create(ctx, &srv, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := env.store.DB.ExecContext(ctx, `INSERT INTO server_access_memberships(user_id,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,grants)
		VALUES(?,'local','local-generation',?,?,'same',?,?)`, id, other, "uid-"+other, "same-"+other,
		`[{"action":"server.view"},{"action":"sftp.connect"},{"action":"files.list","selectors":[{"path":"notes","mode":"subtree"}]}]`); err != nil {
		t.Fatal(err)
	}
	dyn := k.Dynamic.(*dynamicfake.FakeDynamicClient)
	h := sftpLoginRouter(env)
	var failure string
	for _, tc := range []struct {
		suffix, ns, name string
		allowed          bool
	}{
		{"same", scope.DefaultNamespace, "same", false},
		{scope.DefaultNamespace + "/same", scope.DefaultNamespace, "same", false},
		{"missing", scope.DefaultNamespace, "missing", false},
		{other + "/same", other, "same", true},
	} {
		dyn.ClearActions()
		rr := env.login(t, h, map[string]any{"username": user + "+" + tc.suffix, "password": pw})
		if tc.allowed {
			var result sftpLoginResp
			if err := json.Unmarshal(rr.Body.Bytes(), &result); err != nil || rr.Code != 200 || result.Target == nil || result.Target.UID != "same-"+tc.ns || result.Target.Namespace != tc.ns || result.Target.Server != tc.name {
				t.Fatalf("chosen namespace %q status=%d err=%v", tc.ns, rr.Code, err)
			}
		} else {
			if failure == "" {
				failure = rr.Body.String()
			}
			if rr.Code != 401 || sftpProblemID(t, rr) != "server.sftp.login_failed" || rr.Body.String() != failure {
				t.Fatalf("inaccessible or missing target: status=%d", rr.Code)
			}
		}
		actions := dyn.Actions()
		if len(actions) != 1 || !actions[0].Matches("get", "gameservers") || actions[0].GetNamespace() != tc.ns || actions[0].(ktesting.GetAction).GetName() != tc.name {
			t.Fatalf("target %q looked outside its own identity: %v", tc.suffix, actions)
		}
	}
}

func TestSFTPDiscoveryRechecksUIDPermissionsAtHandoff(t *testing.T) {
	for _, operation := range []string{"list", "target"} {
		for _, change := range []string{"stable", "revoke-during-scan", "revoke-during-scope", "revoke-at-handoff", "block-upload", "namespace", "client", "management", "epoch", "uid", "version"} {
			t.Run(operation+"/"+change, func(t *testing.T) {
				ctx := t.Context()
				const cluster, ns = scope.DefaultCluster, scope.DefaultNamespace
				env := newSFTPLoginEnv(t)
				user, id := env.seedUser(t, "x")
				pgBind(t, env.store, id, assignedServersOnly)
				pw, err := env.sessions.GenerateAndStoreSFTPPassword(ctx, id, 24)
				if err != nil {
					t.Fatal(err)
				}
				reg := &sftpDiscoveryRegistry{Registry: bindingTestRegistry()}
				k, _ := reg.Get(cluster)
				env.sessions.SetWorkloadPolicy(reg, rbac.WorkloadPermissionAllowed)
				service, raw, err := env.sessions.CreateSFTPServiceToken(ctx, cluster)
				if err != nil {
					t.Fatal(err)
				}
				env.svcID, env.svcRaw = service.ID, raw
				env.files = rbac.NewFileAccess(reg, reg)
				env.files.Runtime = &access.Runtime{Registry: reg.Registry, Store: env.store}
				exec := func(query string, args ...any) {
					t.Helper()
					result, err := env.store.DB.ExecContext(ctx, query, args...)
					if err != nil {
						t.Fatal(err)
					}
					if n, err := result.RowsAffected(); err != nil || n != 1 {
						t.Fatalf("expected one policy change, got %d, err=%v", n, err)
					}
				}
				const grants = `[{"action":"server.view"},{"action":"sftp.connect"},
					{"action":"files.list","selectors":[{"path":".","mode":"subtree"}]},
					{"action":"files.upload","selectors":[{"path":".","mode":"subtree"}]},
					{"action":"files.create","selectors":[{"path":".","mode":"subtree"}]}]`
				total := 12
				if change == "stable" {
					total = 200
				}
				expectedGets, expectedLists := total, len(scope.AllowedNamespaces)
				if operation == "target" {
					expectedGets, expectedLists = 1, 0
				}
				for i := range total {
					name := fmt.Sprintf("world-%03d", i)
					srv := sftpFakeServer(ns, name, id+100)
					srv.SetAPIVersion("gameplane.local/v1alpha1")
					srv.SetKind("GameServer")
					srv.SetUID(types.UID("uid-" + name))
					srv.SetResourceVersion("1")
					if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Create(ctx, &srv, metav1.CreateOptions{}); err != nil {
						t.Fatal(err)
					}
					exec(`INSERT INTO server_access_memberships(user_id,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,grants)
						VALUES(?,?,'local-generation',?,?,?,?,?)`, id, cluster, ns, "uid-"+ns, name, string(srv.GetUID()), grants)
				}
				var session string
				if operation == "list" {
					session = env.serverToken(t, id)
				}
				reg.probes = 0
				revoke := func() {
					exec("DELETE FROM server_access_memberships WHERE user_id=? AND server_uid='uid-world-000'", id)
				}
				switch change {
				case "revoke-at-handoff":
					reg.handoff = revoke
				case "block-upload":
					reg.handoff = func() {
						exec(`INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
							VALUES(?,?,?,'local-generation',?,?,'world-000','uid-world-000','files.upload','[]')`, user, id, cluster, ns, "uid-"+ns)
					}
				case "client":
					reg.handoff = func() {
						reg.Set(cluster, &kube.Client{Typed: k.Typed, Dynamic: k.Dynamic})
					}
				case "management":
					reg.handoff = func() { reg.SetManagement(&kube.Client{Typed: k.Typed, Dynamic: k.Dynamic}) }
				case "epoch":
					reg.handoff = func() {
						exec("UPDATE users SET session_epoch=session_epoch+1 WHERE id=?", id)
					}
				}
				dyn := k.Dynamic.(*dynamicfake.FakeDynamicClient)
				dyn.ClearActions()
				typed := k.Typed.(*kubefake.Clientset)
				typed.ClearActions()
				scopeChecks := 0
				if change == "revoke-during-scope" {
					typed.PrependReactor("get", "namespaces", func(a ktesting.Action) (bool, runtime.Object, error) {
						if a.(ktesting.GetAction).GetName() == ns {
							scopeChecks++
							if scopeChecks == 2 {
								revoke()
							}
						}
						return false, nil, nil
					})
				}
				gets := 0
				dyn.PrependReactor("get", "gameservers", func(a ktesting.Action) (bool, runtime.Object, error) {
					gets++
					if gets == 1 && a.(ktesting.GetAction).GetName() != "world-000" {
						t.Fatal("the first server must be evaluated before the concurrent edit")
					}
					if gets == 1 && (change == "uid" || change == "version") {
						replacement := sftpFakeServer(ns, "world-000", id+100)
						replacement.SetAPIVersion("gameplane.local/v1alpha1")
						replacement.SetKind("GameServer")
						replacement.SetUID("replacement")
						replacement.SetResourceVersion("1")
						if change == "version" {
							replacement.SetUID("uid-world-000")
							replacement.SetResourceVersion("2")
						}
						return true, &replacement, nil
					}
					if gets == expectedGets {
						switch change {
						case "revoke-during-scan":
							revoke()
						case "namespace":
							namespaces := k.Typed.CoreV1().Namespaces()
							obj, err := namespaces.Get(ctx, ns, metav1.GetOptions{})
							if err != nil {
								t.Fatal(err)
							}
							obj.UID = "replacement"
							if _, err := namespaces.Update(ctx, obj, metav1.UpdateOptions{}); err != nil {
								t.Fatal(err)
							}
						}
					}
					return false, nil, nil
				})
				if operation == "list" && change == "epoch" {
					rr := env.listServers(t, session)
					if rr.Code != http.StatusUnauthorized || sftpProblemID(t, rr) != "server.common.unauthenticated" || strings.Contains(rr.Body.String(), "world-") {
						t.Fatalf("stale SFTP credentials disclosed inventory, status=%d", rr.Code)
					}
				} else if operation == "list" {
					rr := env.listServers(t, session)
					var reply struct{ Items []sftpServerItem }
					if err := json.Unmarshal(rr.Body.Bytes(), &reply); err != nil || rr.Code != http.StatusOK || reply.Items == nil {
						t.Fatalf("list status=%d err=%v", rr.Code, err)
					}
					first := 1
					switch change {
					case "stable":
						first = 0
					case "namespace", "client", "management":
						first = total
					}
					if len(reply.Items) != total-first || first > 0 && strings.Contains(rr.Body.String(), "world-000") {
						t.Fatalf("unexpected visible worlds: %+v", reply.Items)
					}
					for i, item := range reply.Items {
						name := fmt.Sprintf("world-%03d", first+i)
						if item.Namespace != ns || item.Server != name || item.UID != "uid-"+name || !item.Write {
							t.Fatalf("wrong server or write projection: %+v", item)
						}
					}
				} else {
					rr := env.login(t, sftpLoginRouter(env), map[string]any{"username": user + "+world-000", "password": pw})
					want := 0
					// Direct target login uses the current version without an
					// earlier LIST. A root listing must drop a stale projection.
					if change == "stable" || change == "version" {
						want = 1
						var reply sftpLoginResp
						if err := json.Unmarshal(rr.Body.Bytes(), &reply); err != nil || rr.Code != http.StatusOK || reply.SessionToken == "" || reply.Target == nil || reply.Target.UID != "uid-world-000" {
							t.Fatalf("target login status=%d err=%v", rr.Code, err)
						}
					} else if rr.Code != http.StatusUnauthorized || sftpProblemID(t, rr) != "server.sftp.login_failed" || strings.Contains(rr.Body.String(), "world-000") {
						t.Fatalf("expected generic target refusal, status=%d", rr.Code)
					}
					var count int
					if err := env.store.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM sftp_sessions WHERE user_id=?", id).Scan(&count); err != nil || count != want {
						t.Fatalf("target login sessions=%d want=%d err=%v", count, want, err)
					}
				}
				lists := 0
				for _, action := range dyn.Actions() {
					if action.Matches("list", "gameservers") {
						lists++
					}
				}
				probes := 2
				if operation == "target" && (change == "namespace" || change == "revoke-during-scan" || change == "revoke-during-scope" || change == "uid") {
					probes = 1 // discovery refused the target before issuance
				}
				if gets != expectedGets || lists != expectedLists || reg.probes != probes || reg.handoff != nil {
					t.Fatalf("unexpected inventory or registration checks, got %d GETs, %d LISTs and %d probes", gets, lists, reg.probes)
				}
				if change == "stable" {
					var scopeGets int
					for _, action := range typed.Actions() {
						if action.Matches("get", "namespaces") && action.(ktesting.GetAction).GetName() == ns {
							scopeGets++
						}
					}
					// One scope check before and one after the live reads,
					// independent of the number of servers in this namespace.
					if scopeGets != 2 {
						t.Fatalf("namespace checks=%d, want %d", scopeGets, 2)
					}
				}
			})
		}
	}
}
