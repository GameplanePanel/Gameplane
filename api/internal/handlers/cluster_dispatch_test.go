package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	certv1 "k8s.io/api/certificates/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

type registrationDispatch struct {
	runtime        *access.Runtime
	sessions       *auth.SessionStore
	actor          int64
	local, home    *kube.Client
	app            http.Handler
	beforeDispatch func(context.Context)
}

func mountedRegistration(t *testing.T, store *db.Store, reg *kube.Registry) *registrationDispatch {
	t.Helper()
	f := &registrationDispatch{
		runtime:  &access.Runtime{Store: store, Registry: reg},
		sessions: auth.NewSessionStore(store),
		actor:    bindingTestAdmin(t, store),
		local:    reg.Default(),
		home:     reg.Management(),
	}
	f.sessions.SetWorkloadPolicy(reg, rbac.WorkloadPermissionAllowed)
	app := chi.NewRouter()
	app.Use(f.sessions.Authenticate, f.sessions.MCPTokenGuard, rbac.MiddlewareWithServerAccess(f.runtime, nil))
	app.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if f.beforeDispatch != nil {
				f.beforeDispatch(r.Context())
			}
			next.ServeHTTP(w, r)
		})
	})
	MountClustersWithSFTP(app, reg, f.home, standaloneTestNamespace, f.local != nil, SFTPClusterMount{Sessions: f.sessions})
	MountClusterActions(app, f.local, f.local != nil, "")
	f.app = app
	return f
}

func kubernetesRegistration(t *testing.T) *registrationDispatch {
	t.Helper()
	reg := bindingTestRegistry()
	reg.Default().Config = clusterActionsClient(t).Config
	remote := newCluster("remote", map[string]any{"displayName": "Private", "kubeconfigSecret": map[string]any{"name": clusterKubeconfigSecretName("remote")}}, map[string]any{"phase": "Ready", "message": "private-state"})
	remote.SetUID("remote-generation")
	reg.SetManagement(fakeKubeClientWithClusters(remote))
	return mountedRegistration(t, newTestStore(t), reg)
}

func (f *registrationDispatch) request(t *testing.T, method, path, body string, selected ...string) *httptest.ResponseRecorder {
	t.Helper()
	ctx := t.Context()
	token, csrf, err := f.sessions.Create(ctx, f.actor)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
	req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: token})
	req.Header.Set("X-Gameplane-CSRF", csrf)
	for _, uid := range selected {
		req.Header.Add("X-Gameplane-Registration-UID", uid)
	}
	rec := httptest.NewRecorder()
	f.app.ServeHTTP(rec, req)
	return rec
}

func (f *registrationDispatch) revoke(ctx context.Context, t *testing.T) {
	t.Helper()
	if err := f.sessions.DeleteForUser(ctx, f.actor); err != nil {
		t.Fatal(err)
	}
}

func TestRegistrationSelectionBeforeDispatch(t *testing.T) {
	f := kubernetesRegistration(t)
	calls := 0
	f.beforeDispatch = func(context.Context) { calls++ }
	for _, op := range []struct{ method, path string }{
		{"POST", "/cluster/nodes:join"}, {"POST", "/cluster/kubeconfig"},
		{"PUT", "/clusters/remote/kubeconfig"}, {"DELETE", "/clusters/remote"},
		{"PUT", "/clusters/remote/gateway"}, {"DELETE", "/clusters/remote/gateway"},
	} {
		for _, tc := range []struct {
			pins []string
			want int
		}{
			{[]string{"previous"}, 409},
			{[]string{""}, 400},
			{[]string{"a", "a"}, 400},
			{[]string{"one,two"}, 400},
			{[]string{" "}, 400},
		} {
			res := f.request(t, op.method, op.path, "{}", tc.pins...)
			if res.Code != tc.want || calls != 0 {
				t.Fatalf("%s %s %q returned %d, admitted %d", op.method, op.path, tc.pins, res.Code, calls)
			}
		}
	}
	if res := f.request(t, http.MethodPost, "/clusters", "{}", "remote-generation"); res.Code != 400 || calls != 0 {
		t.Fatalf("collection accepted an object UID: %d/%d", res.Code, calls)
	}
	if res := f.request(t, http.MethodDelete, "/clusters/missing", "", "different"); res.Code != 404 || calls != 0 {
		t.Fatalf("selection check disclosed a missing registration: %d/%d", res.Code, calls)
	}
	if res := f.request(t, http.MethodPut, "/clusters/remote/kubeconfig", "{}", "remote-generation"); res.Code != 400 || calls != 1 {
		t.Fatalf("matching selection did not reach body validation: %d/%d", res.Code, calls)
	}
}

func TestCredentialIssuanceRechecksRevocationBeforeCreateAndAfterWait(t *testing.T) {
	for _, tc := range []struct {
		stage, path               string
		wantCreated, wantApproved int
	}{
		{"before-join", "/cluster/nodes:join", 0, 0},
		{"after-join", "/cluster/nodes:join", 1, 0},
		{"before-csr", "/cluster/kubeconfig", 0, 0},
		{"missing-csr-uid", "/cluster/kubeconfig", 1, 0},
		{"missing-csr-version", "/cluster/kubeconfig", 1, 0},
		{"before-approval", "/cluster/kubeconfig", 1, 0},
		{"demote-before-approval", "/cluster/kubeconfig", 1, 0},
		{"after-signing", "/cluster/kubeconfig", 1, 1},
		{"replaced-signer", "/cluster/kubeconfig", 1, 1},
		{"replaced-cluster", "/cluster/kubeconfig", 0, 0},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			f := kubernetesRegistration(t)
			cs := f.local.Typed.(*kubefake.Clientset)
			identifyTestCSR(f.local)
			reached := false
			f.beforeDispatch = func(ctx context.Context) {
				reached = true
				switch tc.stage {
				case "before-join", "before-csr":
					f.revoke(ctx, t)
				case "replaced-cluster":
					f.runtime.Registry.Set("local", bindingTestRegistry().Default())
				}
			}
			cs.PrependReactor("create", "*", func(a ktesting.Action) (bool, runtime.Object, error) {
				if tc.stage == "missing-csr-uid" || tc.stage == "missing-csr-version" {
					csr := a.(ktesting.CreateAction).GetObject().(*certv1.CertificateSigningRequest)
					if tc.stage == "missing-csr-uid" {
						csr.ResourceVersion = "1"
					} else {
						csr.UID = "issued-csr"
					}
					return true, csr, nil
				}
				if tc.stage == "after-join" || tc.stage == "before-approval" {
					f.revoke(t.Context(), t)
				}
				if tc.stage == "demote-before-approval" {
					pgBindContext(t.Context(), t, f.runtime.Store, f.actor, assignedServersOnly)
				}
				return false, nil, nil
			})
			cs.PrependReactor("get", "certificatesigningrequests", func(a ktesting.Action) (bool, runtime.Object, error) {
				if tc.stage == "after-signing" {
					f.revoke(t.Context(), t)
				}
				handled, obj, err := signedCSRReactor(a)
				if tc.stage == "replaced-signer" {
					obj.(*certv1.CertificateSigningRequest).UID = "other"
				}
				return handled, obj, err
			})
			rec := f.request(t, http.MethodPost, tc.path, "")
			if !reached || rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "token") || strings.Contains(rec.Body.String(), "client-key-data") || rec.Header().Get("Content-Disposition") != "" {
				t.Fatalf("reached=%v response %d with %d bytes", reached, rec.Code, rec.Body.Len())
			}
			created, approved := 0, 0
			for _, action := range cs.Actions() {
				if action.GetVerb() == "create" {
					created++
				}
				if action.GetSubresource() == "approval" {
					approved++
				}
			}
			if created != tc.wantCreated || approved != tc.wantApproved {
				t.Fatalf("created=%d approved=%d, want %d/%d", created, approved, tc.wantCreated, tc.wantApproved)
			}
			list, err := cs.CertificatesV1().CertificateSigningRequests().List(t.Context(), metav1.ListOptions{})
			if err != nil || len(list.Items) != 0 {
				t.Fatalf("pending CSR after denial: %v", err)
			}
		})
	}
}

func TestJoinWithInvalidCAProducesNoBootstrapCredential(t *testing.T) {
	f := kubernetesRegistration(t)
	f.local.Config.CAData = []byte("invalid CA")
	if rec := f.request(t, http.MethodPost, "/cluster/nodes:join", ""); rec.Code < 400 {
		t.Fatalf("invalid CA produced HTTP %d", rec.Code)
	}
	secrets, err := f.local.Secrets(metav1.NamespaceSystem).List(t.Context(), metav1.ListOptions{})
	if err != nil || len(secrets.Items) != 0 {
		t.Fatalf("invalid CA produced a credential: %v", err)
	}
}

func TestClusterCleanupLeavesCredentialsReusedByCurrentRegistration(t *testing.T) {
	f := kubernetesRegistration(t)
	h := clustersHandler{k: f.home, reg: f.runtime.Registry, namespace: standaloneTestNamespace}
	ctx := access.WithRuntime(t.Context(), f.runtime)
	live, err := h.k.Clusters().Get(ctx, "remote", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	gateway := gatewaySecretName("remote")
	if err := unstructured.SetNestedField(live.Object, gateway, "spec", "agentGateway", "tlsSecretRef", "name"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.k.Clusters().Update(ctx, live, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	for name, label := range map[string]string{gateway: clusterGatewayLabel, clusterKubeconfigSecretName("remote"): kube.ClusterKubeconfigLabel} {
		sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: h.namespace, UID: "credential", ResourceVersion: "9", Labels: map[string]string{label: "true", ManagedByLabel: managedByValue}}}
		created, err := h.k.Secrets(h.namespace).Create(ctx, sec, metav1.CreateOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if name == gateway {
			h.cleanupGatewayCredential(ctx, "remote", created)
		} else {
			h.cleanupKubeconfigCredential(ctx, "remote", created)
		}
		if _, err := h.k.Secrets(h.namespace).Get(ctx, name, metav1.GetOptions{}); err != nil {
			t.Fatalf("removed the live %s credential: %v", label, err)
		}
	}
}

func TestRegistrationDispatchRejectsRevocationAtStorage(t *testing.T) {
	for _, stage := range []string{"standalone", "before-secret", "after-secret", "rotate-kubeconfig", "rotate-gateway", "remove"} {
		t.Run(stage, func(t *testing.T) {
			var f *registrationDispatch
			if stage == "standalone" {
				store, _, reg, _ := standaloneHandlerStore(t)
				f = mountedRegistration(t, store, reg)
			} else {
				f = kubernetesRegistration(t)
			}
			ctx := t.Context()
			method, path := http.MethodPost, "/clusters"
			var input any = clusterCreateReq{Name: "candidate", Kubeconfig: standaloneTestKubeconfig}
			reached := false
			f.beforeDispatch = func(ctx context.Context) {
				if stage == "standalone" || stage == "before-secret" {
					reached = true
					f.revoke(ctx, t)
				}
			}
			if stage != "standalone" {
				cs := f.home.Typed.(*kubefake.Clientset)
				switch stage {
				case "rotate-gateway":
					method, path, input = http.MethodPut, "/clusters/remote/gateway", gatewayCertificateRequest(t)
				case "rotate-kubeconfig":
					method, path, input = http.MethodPut, "/clusters/remote/kubeconfig", map[string]string{"kubeconfig": standaloneTestKubeconfig}
				case "remove":
					method, path, input = http.MethodDelete, "/clusters/remote", nil
					cs.PrependReactor("get", "secrets", func(ktesting.Action) (bool, runtime.Object, error) {
						reached = true
						f.revoke(ctx, t)
						return false, nil, nil
					})
				}
				cs.PrependReactor("create", "secrets", func(ktesting.Action) (bool, runtime.Object, error) {
					if stage == "before-secret" {
						t.Fatal("credential creation after session revoke")
					}
					reached = true
					f.revoke(ctx, t)
					return false, nil, nil
				})
			}
			raw, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			rec := f.request(t, method, path, string(raw))
			if !reached || rec.Code != http.StatusNotFound {
				t.Fatalf("reached=%v response %d", reached, rec.Code)
			}
			if _, err := f.home.Clusters().Get(ctx, "candidate", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
				t.Fatalf("new registration persisted: %v", err)
			}
			if stage != "standalone" {
				live, err := f.home.Clusters().Get(ctx, "remote", metav1.GetOptions{})
				if err != nil {
					t.Fatal(err)
				}
				name, _, _ := unstructured.NestedString(live.Object, "spec", "kubeconfigSecret", "name")
				if name != clusterKubeconfigSecretName("remote") || gatewayCredentialName(live) != "" {
					t.Fatal("changed a registration after authority was withdrawn")
				}
			}
			secrets, err := f.home.Secrets(standaloneTestNamespace).List(ctx, metav1.ListOptions{})
			if err != nil || len(secrets.Items) != 0 {
				t.Fatalf("stale registration left credentials: %v", err)
			}
		})
	}
}

func TestRegistrationInputRejectsAmbiguousCredentialsAndOccupiedName(t *testing.T) {
	f := kubernetesRegistration(t)
	for _, tc := range []struct {
		method, path string
		value        any
	}{
		{http.MethodPost, "/clusters", clusterCreateReq{Name: "candidate", Kubeconfig: standaloneTestKubeconfig}},
		{http.MethodPut, "/clusters/remote/kubeconfig", map[string]string{"kubeconfig": standaloneTestKubeconfig}},
		{http.MethodPut, "/clusters/remote/gateway", gatewayCertificateRequest(t)},
	} {
		raw, err := json.Marshal(tc.value)
		if err != nil {
			t.Fatal(err)
		}
		prefix := "\"Kubeconfig\":\"conflict\","
		if strings.HasSuffix(tc.path, "gateway") {
			prefix = "\"clientKEY\":\"conflict\","
		}
		for _, body := range []string{"{" + prefix + string(raw[1:]), string(raw) + " {}", "{\"unexpected\":true," + string(raw[1:])} {
			if rec := f.request(t, tc.method, tc.path, body); rec.Code != http.StatusBadRequest {
				t.Fatalf("%s ambiguous request got %d", tc.path, rec.Code)
			}
		}
	}
	raw, err := json.Marshal(clusterCreateReq{Name: "remote", Kubeconfig: standaloneTestKubeconfig})
	if err != nil {
		t.Fatal(err)
	}
	if rec := f.request(t, http.MethodPost, "/clusters", string(raw)); rec.Code != http.StatusConflict {
		t.Fatalf("existing registration returned %d", rec.Code)
	}
	secrets, err := f.home.Secrets(standaloneTestNamespace).List(t.Context(), metav1.ListOptions{})
	if err != nil || len(secrets.Items) != 0 {
		t.Fatalf("registration activated an existing credential reference: %v", err)
	}
}

func TestRegistrationListRechecksDirectVisibilityAfterScanningOtherClusters(t *testing.T) {
	f := kubernetesRegistration(t)
	ctx := t.Context()
	pgBindContext(ctx, t, f.runtime.Store, f.actor, assignedServersOnly)
	ns := scope.DefaultNamespace
	server := fleetObject("GameServer", ns, "arena", "arena-uid")
	if _, err := f.local.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Create(ctx, server, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.runtime.Store.DB.ExecContext(ctx, `INSERT INTO server_access_memberships(user_id,cluster,namespace,server_name,registration_uid,namespace_uid,server_uid,grants)
 VALUES(?,'local',?,'arena','local-generation',?,'arena-uid','[{"action":"server.view"}]')`, f.actor, ns, "uid-"+ns); err != nil {
		t.Fatal(err)
	}
	check := func(count int) {
		t.Helper()
		rec := f.request(t, http.MethodGet, "/clusters", "")
		var out clustersListResp
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != 200 || len(out.Items) != count || count != 0 && out.Items[0].Name != "local" {
			t.Fatalf("expected %d visible clusters, got %d %s", count, rec.Code, rec.Body)
		}
	}
	check(1)
	remote, _ := f.runtime.Registry.Get("remote")
	withdrawn := false
	remote.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("list", kube.GVRs["servers"].Resource, func(ktesting.Action) (bool, runtime.Object, error) {
		if !withdrawn {
			if _, err := f.runtime.Store.DB.ExecContext(ctx, "DELETE FROM server_access_memberships WHERE user_id=?", f.actor); err != nil {
				t.Fatal(err)
			}
			withdrawn = true
		}
		return false, nil, nil
	})
	check(0)
	if !withdrawn {
		t.Fatal("never reached second workload")
	}
}

func TestRegistrationListRefreshesPolicyAfterEnumeration(t *testing.T) {
	for _, stage := range []string{"logout", "demote", "pending", "active", "mcp"} {
		t.Run(stage, func(t *testing.T) {
			f := kubernetesRegistration(t)
			ctx := t.Context()
			listed := 0
			f.home.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("list", "clusters", func(ktesting.Action) (bool, runtime.Object, error) {
				listed++
				switch stage {
				case "logout":
					f.revoke(ctx, t)
				case "demote":
					pgBindContext(ctx, t, f.runtime.Store, f.actor, assignedServersOnly)
				case "pending":
					if _, err := f.runtime.Store.DB.ExecContext(ctx, "INSERT INTO member_account_invitations(user_id,registration_uid,namespace_uid,server_uid,email,session_epoch) VALUES(?,'','','','',0)", f.actor); err != nil {
						t.Fatal(err)
					}
				}
				return false, nil, nil
			})
			var rec *httptest.ResponseRecorder
			if stage == "mcp" {
				_, token, err := f.sessions.CreateMCPToken(ctx, f.actor, "registry reader", 30)
				if err != nil {
					t.Fatal(err)
				}
				req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/clusters", nil)
				req.Header.Set("Authorization", "Bearer "+token)
				rec = httptest.NewRecorder()
				f.app.ServeHTTP(rec, req)
			} else {
				rec = f.request(t, http.MethodGet, "/clusters", "")
			}
			if listed != 1 {
				t.Fatalf("enumerated %d times, HTTP %d", listed, rec.Code)
			}
			if stage == "logout" || stage == "pending" {
				if rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "Private") {
					t.Fatalf("stale list returned %d %q", rec.Code, rec.Body)
				}
				return
			}
			var out clustersListResp
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != 200 {
				t.Fatalf("list returned %d: %v", rec.Code, err)
			}
			if stage == "demote" {
				if out.CanRegister || len(out.Items) != 0 {
					t.Fatalf("authorization removed during enumeration: %+v", out)
				}
				return
			}
			if len(out.Items) != 2 || out.Items[1].RegistrationUID != "remote-generation" || out.Items[1].Credentials == nil || !out.Items[1].Credentials.Kubeconfig || out.CanRegister != (stage == "active") {
				t.Fatalf("active list: %+v", out)
			}
			for _, row := range out.Items {
				if stage == "active" && row.Name == f.runtime.Registry.DefaultID() {
					if row.ClusterOps == nil || !*row.ClusterOps {
						t.Fatal("missing local credential capability")
					}
				} else if row.ClusterOps != nil {
					t.Fatalf("issuer capability in unrelated view: %+v", row)
				}
				if stage == "mcp" && (row.CanReadSFTP || len(row.AccessScopes) > 0 || len(row.RegistrationActions) > 0) {
					t.Fatalf("browser controls on a read-only credential: %+v", row)
				}
				if stage == "active" && (!row.CanReadSFTP || len(row.AccessScopes) == 0 || len(row.RegistrationActions) == 0) {
					t.Fatalf("missing verified management controls: %+v", row)
				}
			}
		})
	}
}
