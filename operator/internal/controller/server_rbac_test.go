package controller

import (
	"reflect"
	"testing"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	gp "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func TestServerRBACRefusesForeignObjectsBeforeGrantingAccess(t *testing.T) {
	scheme := testScheme(t)
	if err := rbacv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	gs := &gp.GameServer{ObjectMeta: metav1.ObjectMeta{Name: "demo", Namespace: "games", UID: "original"}}
	ctx := t.Context()
	for _, tc := range []struct {
		account, role, binding, resource string
		verbs                            []string
		reconcile                        func(*GameServerReconciler) error
	}{
		{"demo-agent", "demo-agent-heartbeat", "demo-agent-heartbeat", "gameservers/status", []string{"get", "patch"}, func(r *GameServerReconciler) error { return r.reconcileAgentRBAC(ctx, gs) }},
		{"demo-waker-sa", "demo-waker-role", "demo-waker-rb", "gameservers", []string{"get", "patch"}, func(r *GameServerReconciler) error { return r.reconcileSentinelRBAC(ctx, gs) }},
		{"demo-tunnel", "demo-tunnel-tunnel", "demo-tunnel-tunnel", "gameservers/status", []string{"patch"}, func(r *GameServerReconciler) error { return r.reconcileTunnelRBAC(ctx, gs, true) }},
	} {
		t.Run(tc.account, func(t *testing.T) {
			objects := func() []client.Object {
				meta := func(name string) metav1.ObjectMeta { return metav1.ObjectMeta{Name: name, Namespace: gs.Namespace} }
				return []client.Object{&corev1.ServiceAccount{ObjectMeta: meta(tc.account)}, &rbacv1.Role{ObjectMeta: meta(tc.role)}, &rbacv1.RoleBinding{ObjectMeta: meta(tc.binding)}}
			}
			for index, obstacle := range objects() {
				for _, retired := range []bool{false, true} {
					if retired {
						owner := metav1.NewControllerRef(gs, gp.GroupVersion.WithKind("GameServer"))
						owner.UID = "prior"
						obstacle.SetOwnerReferences([]metav1.OwnerReference{*owner})
					}
					r := &GameServerReconciler{Scheme: scheme, Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(obstacle).Build()}
					if err := tc.reconcile(r); err == nil {
						t.Fatalf("adopted %T, retired=%t", obstacle, retired)
					}
					if tc.account == "demo-tunnel" {
						if err := r.reconcileTunnelRBAC(ctx, gs, false); err != nil {
							t.Fatal(err)
						}
					}
					for i, o := range objects() {
						err := r.Get(ctx, client.ObjectKeyFromObject(o), o)
						if i == index {
							if err != nil || o.GetResourceVersion() != obstacle.GetResourceVersion() || !reflect.DeepEqual(o.GetOwnerReferences(), obstacle.GetOwnerReferences()) {
								t.Fatalf("foreign %T changed: %+v %v", o, o, err)
							}
						} else if !apierrors.IsNotFound(err) {
							t.Fatalf("unexpected partial grant for %T: %+v %v", obstacle, o, err)
						}
					}
				}
			}
			r := &GameServerReconciler{Scheme: scheme, Client: fake.NewClientBuilder().WithScheme(scheme).Build()}
			var prior []string
			for run := 0; run < 2; run++ {
				if err := tc.reconcile(r); err != nil {
					t.Fatal(err)
				}
				var versions []string
				resources := objects()
				for _, o := range resources {
					if err := r.Get(ctx, client.ObjectKeyFromObject(o), o); err != nil || !metav1.IsControlledBy(o, gs) {
						t.Fatalf("missing owned %T: %v", o, err)
					}
					versions = append(versions, o.GetResourceVersion())
				}
				if run > 0 && !reflect.DeepEqual(prior, versions) {
					t.Fatalf("repeated reconciliation wrote unchanged RBAC: %v -> %v", prior, versions)
				}
				prior = versions
				role := resources[1].(*rbacv1.Role)
				expected := []rbacv1.PolicyRule{{APIGroups: []string{"gameplane.local"}, Resources: []string{tc.resource}, ResourceNames: []string{gs.Name}, Verbs: tc.verbs}}
				binding := resources[2].(*rbacv1.RoleBinding)
				if !reflect.DeepEqual(role.Rules, expected) || binding.RoleRef != (rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: tc.role}) ||
					!reflect.DeepEqual(binding.Subjects, []rbacv1.Subject{{Kind: "ServiceAccount", Name: tc.account, Namespace: gs.Namespace}}) {
					t.Fatalf("unexpected permissions: %+v %+v", role, binding)
				}
			}
			if tc.account == "demo-tunnel" {
				if err := r.reconcileTunnelRBAC(ctx, gs, false); err != nil {
					t.Fatal(err)
				}
				for _, o := range objects() {
					if err := r.Get(ctx, client.ObjectKeyFromObject(o), o); !apierrors.IsNotFound(err) {
						t.Fatalf("retained owned %T: %v", o, err)
					}
				}
			}
		})
	}
}

func TestTunnelCredentialConditionCannotCrossServerReplacement(t *testing.T) {
	for _, clearing := range []bool{false, true} {
		old := &gp.GameServer{ObjectMeta: metav1.ObjectMeta{Name: "game", Namespace: "games", UID: "old", ResourceVersion: "1"}}
		live := old.DeepCopy()
		live.UID = "new"
		live.ResourceVersion = "2"
		if clearing {
			old.Status.Conditions = []metav1.Condition{{Type: "TunnelReady", Reason: "TunnelCredentialRefused", Status: metav1.ConditionFalse}}
			live.Status.Conditions = []metav1.Condition{{Type: "TunnelReady", Reason: "Ready", Status: metav1.ConditionTrue}}
		}
		before := old.DeepCopy()
		r := &GameServerReconciler{Client: fake.NewClientBuilder().WithScheme(testScheme(t)).WithStatusSubresource(live).WithObjects(live).Build()}
		var err error
		if clearing {
			err = r.clearTunnelCredentialRefused(t.Context(), old)
		} else {
			err = r.setTunnelCredentialRefused(t.Context(), old, "token")
		}
		if !apierrors.IsConflict(err) || !reflect.DeepEqual(before.Status, old.Status) {
			t.Fatalf("stale condition clearing=%t: %+v %v", clearing, old.Status, err)
		}
		var current gp.GameServer
		if err := r.Get(t.Context(), client.ObjectKeyFromObject(live), &current); err != nil || !reflect.DeepEqual(current.Status.Conditions, live.Status.Conditions) {
			t.Fatalf("replacement condition changed: %+v, %v", current.Status, err)
		}
	}
}
