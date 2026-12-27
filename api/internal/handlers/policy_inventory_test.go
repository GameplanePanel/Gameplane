package handlers

import (
	"fmt"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/GameplanePanel/gameplane/bundlefetch/provenance"
)

type policyInventoryFixture struct {
	rt       *access.Runtime
	dynamic  *dynamicfake.FakeDynamicClient
	typed    *kubefake.Clientset
	template *unstructured.Unstructured
}

func newPolicyInventoryFixture(t *testing.T) policyInventoryFixture {
	t.Helper()
	withAllowedNamespaces(t, []string{scope.DefaultNamespace})
	client, tmpl := publicationClient(t, "local", "local-release")
	reg := kube.NewRegistry("local")
	reg.Set("local", client)
	return policyInventoryFixture{
		rt:       &access.Runtime{Registry: reg, OperatorNamespace: publicationOperatorNS},
		dynamic:  client.Dynamic.(*dynamicfake.FakeDynamicClient),
		typed:    client.Typed.(*kubefake.Clientset),
		template: tmpl,
	}
}

func (f policyInventoryFixture) calls() map[string]int {
	calls := map[string]int{}
	for _, a := range append(f.dynamic.Actions(), f.typed.Actions()...) {
		calls[a.GetVerb()+" "+a.GetResource().Resource]++
	}
	return calls
}

func TestPolicyInventoryBatchesAllReviewTargets(t *testing.T) {
	f := newPolicyInventoryFixture(t)
	// A role review covers every affected UID, even for a caller with no
	// server visibility. Discovery or membership filtering would require SQL.
	ctx := auth.WithUser(t.Context(), &auth.User{ID: 42})
	servers := f.dynamic.Resource(kube.GVRs["servers"]).Namespace(scope.DefaultNamespace)
	original, err := servers.Get(ctx, "arena", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"server-local": "arena"}
	for i := 1; i < 100; i++ {
		obj := original.DeepCopy()
		obj.SetName(fmt.Sprintf("arena-%03d", i))
		obj.SetUID(types.UID(fmt.Sprintf("uid-%03d", 100-i)))
		want[string(obj.GetUID())] = obj.GetName()
		if _, err := servers.Create(ctx, obj, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	for _, identity := range []string{"", publicationIdentity} {
		f.dynamic.ClearActions()
		f.typed.ClearActions()
		got, partial := policyInventory(ctx, f.rt, identity)
		if partial || len(got) != len(want) {
			t.Fatalf("identity %q returned %d of %d review targets, partial=%v", identity, len(got), len(want), partial)
		}
		for i, s := range got {
			target := s.Target
			if target.Cluster != "local" || target.RegistrationUID != "reg-local" || target.Namespace != scope.DefaultNamespace ||
				target.NamespaceUID != "ns-local" || target.Template != publicationIdentity || target.Definitions["pause"] == "" ||
				target.Name == "" || want[target.UID] != target.Name || s.Object == nil || string(s.Object.GetUID()) != target.UID ||
				i > 0 && got[i-1].Target.UID >= target.UID {
				t.Fatalf("identity %q: unverified, duplicate or unordered review target %d: %s/%s", identity, i, target.Name, target.UID)
			}
		}
		calls := f.calls()
		if calls["list gameservers"] < 1 || calls["list gameservers"] > 2 || calls["get gameservers"] != 0 ||
			calls["get gametemplates"] != 1 || calls["get configmaps"] != 1 ||
			calls["get namespaces"] < 4 || calls["get namespaces"] > 8 {
			t.Fatalf("identity %q did not batch server, template and scope reads: %v", identity, calls)
		}
	}
}

func TestMatchingInstallationsVerifiesTheListedTemplates(t *testing.T) {
	f := newPolicyInventoryFixture(t)
	ctx := t.Context()
	templates := f.dynamic.Resource(kube.GVRs["templates"])
	for i := 1; i < 100; i++ {
		manual := f.template.DeepCopy()
		manual.SetName(fmt.Sprintf("manual-%d", i))
		manual.SetUID(types.UID("uid-" + manual.GetName()))
		manual.SetOwnerReferences(nil)
		manual.SetAnnotations(nil)
		if _, err := templates.Create(ctx, manual, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	want := templateInstallation{Cluster: "local", Template: f.template.GetName(), UID: string(f.template.GetUID())}
	got, partial := matchingInstallations(ctx, f.rt, publicationIdentity)
	if partial || len(got) != 1 || got[0] != want {
		t.Fatalf("signed installations = %+v, partial=%v, want only %+v", got, partial, want)
	}
	calls := f.calls()
	if calls["list gametemplates"] < 1 || calls["list gametemplates"] > 2 || calls["get gametemplates"] != 0 ||
		calls["get configmaps"] != 1 || calls["get namespaces"] < 2 || calls["get namespaces"] > 4 {
		t.Fatalf("installation review repeated per-template lookups: %v", calls)
	}

	// The same proof name on another UID must still be checked against
	// the individual template. The authentic installation remains visible.
	forged := f.template.DeepCopy()
	forged.SetName("copied")
	forged.SetUID("copied-uid")
	if _, err := templates.Create(ctx, forged, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	f.dynamic.ClearActions()
	f.typed.ClearActions()
	got, partial = matchingInstallations(ctx, f.rt, publicationIdentity)
	if !partial || len(got) != 1 || got[0] != want {
		t.Fatalf("copied proof returned %+v, partial=%v, want only %+v and partial", got, partial, want)
	}
	if got := f.calls()["get configmaps"]; got != 1 {
		t.Fatalf("the same proof required %d reads, want one verified separately for each UID", got)
	}
}

func TestReviewInventoryDistinguishesNamespaceAbsence(t *testing.T) {
	for _, tc := range []struct {
		name    string
		missing string
		offline bool
		partial bool
		count   int
	}{
		{"optional namespace", "optional", false, false, 1},
		{"registration", metav1.NamespaceSystem, false, true, 0},
		{"transport", "optional", true, true, 1},
		{"generic 404", "optional", true, true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPolicyInventoryFixture(t)
			withAllowedNamespaces(t, []string{scope.DefaultNamespace, "optional"})
			ctx := access.WithRuntime(t.Context(), f.rt)
			if tc.offline {
				f.typed.PrependReactor("get", "namespaces", func(a ktesting.Action) (bool, runtime.Object, error) {
					if a.(ktesting.GetAction).GetName() == tc.missing {
						if tc.name == "generic 404" {
							return true, nil, &apierrors.StatusError{ErrStatus: metav1.Status{Reason: metav1.StatusReasonNotFound, Code: 404}}
						}
						return true, nil, apierrors.NewServiceUnavailable("offline")
					}
					return false, nil, nil
				})
			} else if tc.missing == metav1.NamespaceSystem {
				if err := f.typed.CoreV1().Namespaces().Delete(ctx, tc.missing, metav1.DeleteOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			got, partial := policyInventory(ctx, f.rt, publicationIdentity)
			if partial != tc.partial || len(got) != tc.count {
				t.Fatalf("template review got %d servers, partial=%v", len(got), partial)
			}
			scopeID := scope.WorkloadIdentity{Cluster: "local", RegistrationUID: "reg-local", Namespace: "*"}
			coverage := inspectScope(ctx, scopeID)
			if coverage.partial != tc.partial || len(coverage.servers) != tc.count {
				t.Fatalf("workload review got %d servers, partial=%v", len(coverage.servers), coverage.partial)
			}
			scopeID.Namespace, scopeID.NamespaceUID = "optional", "former"
			if exact := inspectScope(ctx, scopeID); !exact.partial || len(exact.servers) != 0 {
				t.Fatalf("the exact old namespace remained usable: %d servers, partial=%v", len(exact.servers), exact.partial)
			}
		})
	}
}

func TestPolicyInventoryRejectsSameNameReplacement(t *testing.T) {
	for _, size := range []int{1, 2} {
		t.Run(fmt.Sprintf("%d servers", size), func(t *testing.T) {
			f := newPolicyInventoryFixture(t)
			ctx := t.Context()
			servers := f.dynamic.Resource(kube.GVRs["servers"]).Namespace(scope.DefaultNamespace)
			arena, err := servers.Get(ctx, "arena", metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			// Only the first list predates the replacement. Either a fresh
			// list or a single-row GET will see the live arena UID.
			arena.SetUID("retired")
			first := &unstructured.UnstructuredList{Items: []unstructured.Unstructured{*arena}}
			if size == 2 {
				stable := arena.DeepCopy()
				stable.SetName("stable")
				stable.SetUID("stable-uid")
				first.Items = append(first.Items, *stable.DeepCopy())
				stable.SetResourceVersion("2")
				if _, err := servers.Create(ctx, stable, metav1.CreateOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			listed := false
			f.dynamic.PrependReactor("list", "gameservers", func(ktesting.Action) (bool, runtime.Object, error) {
				if listed {
					return false, nil, nil
				}
				listed = true
				return true, first, nil
			})
			got, partial := policyInventory(ctx, f.rt, publicationIdentity)
			if !partial || len(got) != size-1 {
				t.Fatalf("review retained a replaced UID or lost its stable sibling: %d targets, partial=%v", len(got), partial)
			}
			if len(got) == 1 && (got[0].Target.UID != "stable-uid" || got[0].Object == nil || got[0].Object.GetResourceVersion() != "2") {
				t.Fatal("review did not use the live version of the surviving UID")
			}
		})
	}
}

func TestPolicyInventoryRejectsScopeChangesDuringProofRead(t *testing.T) {
	for _, tc := range []struct {
		name          string
		namespace     string
		installations bool
	}{
		{"server namespace", scope.DefaultNamespace, false},
		{"server registration", metav1.NamespaceSystem, false},
		{"server client", "", false},
		{"installation registration", metav1.NamespaceSystem, true},
		{"installation client", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPolicyInventoryFixture(t)
			replacement, _ := publicationClient(t, "local", "local-release")
			changed := false
			f.typed.PrependReactor("get", "configmaps", func(ktesting.Action) (bool, runtime.Object, error) {
				changed = true
				if tc.namespace == "" {
					// Even identical UIDs cannot carry a read across clients.
					f.rt.Registry.Set("local", replacement)
				}
				return false, nil, nil
			})
			f.typed.PrependReactor("get", "namespaces", func(a ktesting.Action) (bool, runtime.Object, error) {
				if changed && a.(ktesting.GetAction).GetName() == tc.namespace {
					return true, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: tc.namespace, UID: "replacement"}}, nil
				}
				return false, nil, nil
			})
			if tc.installations {
				got, partial := matchingInstallations(t.Context(), f.rt, publicationIdentity)
				if !changed || !partial || len(got) != 0 {
					t.Fatalf("changed=%v returned %d installations, partial=%v", changed, len(got), partial)
				}
			} else {
				got, partial := policyInventory(t.Context(), f.rt, publicationIdentity)
				if !changed || !partial || len(got) != 0 {
					t.Fatalf("changed=%v returned %d targets, partial=%v", changed, len(got), partial)
				}
			}
		})
	}
}

func TestPolicyInventoryRequiresCompleteSnapshots(t *testing.T) {
	for _, mode := range []string{"complete", "first list changed", "second list changed", "second list repeated UID"} {
		t.Run(mode, func(t *testing.T) {
			f := newPolicyInventoryFixture(t)
			ctx := t.Context()
			row, err := f.dynamic.Resource(kube.GVRs["servers"]).Namespace(scope.DefaultNamespace).Get(ctx, "arena", metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			calls := 0
			f.dynamic.PrependReactor("list", "gameservers", func(ktesting.Action) (bool, runtime.Object, error) {
				calls++
				item := row.DeepCopy()
				page := &unstructured.UnstructuredList{}
				revision := "10"
				if calls > 2 {
					revision = "20"
				}
				if calls%2 == 1 {
					page.SetContinue("page-two")
				} else {
					item.SetName("sibling")
					if calls != 4 || mode != "second list repeated UID" {
						item.SetUID("sibling-uid")
					}
					if calls == 2 && mode == "first list changed" || calls == 4 && mode == "second list changed" {
						revision = "30"
					}
				}
				page.SetResourceVersion(revision)
				item.SetResourceVersion(revision)
				page.Items = []unstructured.Unstructured{*item}
				return true, page, nil
			})
			got, partial := policyInventory(ctx, f.rt, publicationIdentity)
			if mode == "complete" {
				if partial || calls != 4 || len(got) != 2 || got[0].Object.GetResourceVersion() != "20" || got[1].Object.GetResourceVersion() != "20" {
					t.Fatalf("fresh review used %d calls and returned %d targets, partial=%v", calls, len(got), partial)
				}
			} else if !partial || len(got) != 0 || f.calls()["get gametemplates"] != 0 {
				t.Fatalf("unverified snapshot contributed %d targets, partial=%v, reads=%v", len(got), partial, f.calls())
			}
		})
	}
}

func TestPolicyInventoryMissingOriginIsPartial(t *testing.T) {
	f := newPolicyInventoryFixture(t)
	ctx := t.Context()
	name := f.template.GetAnnotations()[provenance.ProofAnnotation]
	if err := f.typed.CoreV1().ConfigMaps(publicationOperatorNS).Delete(ctx, name, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if got, partial := policyInventory(ctx, f.rt, publicationIdentity); !partial || len(got) != 0 {
		t.Fatalf("missing proof returned %d targets, partial=%v", len(got), partial)
	}
	if got, partial := matchingInstallations(ctx, f.rt, publicationIdentity); !partial || len(got) != 0 {
		t.Fatalf("missing proof returned %d installations, partial=%v", len(got), partial)
	}
}
