// Review 3 findings F15 and F16: a failed multi-cluster create records what its
// rollback left behind, rollback deletes are bound to the created UIDs, and a
// zone update is all or nothing.

package handlers

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	clienttesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
)

// dnsFxSendAudited serves one admin request and returns its audit target.
func dnsFxSendAudited(f *dnsFx, method, path, body string) (*httptest.ResponseRecorder, string) {
	f.t.Helper()
	ctx, holder := auth.WithActorHolder(auth.WithUser(f.t.Context(), dnsFxAdmin()))
	req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
	req.Header.Set("Accept", "application/problem+json")
	rr := httptest.NewRecorder()
	f.h.ServeHTTP(rr, req)
	return rr, holder.Target()
}

func TestDNSZonesCreateRollbackIsAudited(t *testing.T) {
	multi := `{"zone":"example.com","kind":"Provider","provider":"cloudflare","credentials":{"apiToken":"t"},"clusters":["local","edge"]}`

	t.Run("complete rollback", func(t *testing.T) {
		f := newDNSFx(t)
		edgeDyn, _ := f.addCluster("edge", "gp-edge")
		dnsFxFail(edgeDyn, "create", "dnszones", errors.New("edge apiserver down"))
		rr, target := dnsFxSendAudited(f, http.MethodPost, "/dns/zones", multi)
		dnsFxWant(t, rr, http.StatusInternalServerError, "")
		if !strings.Contains(target, "rollback=complete") || strings.Contains(target, "left=") {
			t.Fatalf("audit target = %q, want rollback=complete and no left list", target)
		}
	})

	t.Run("incomplete rollback names what is left", func(t *testing.T) {
		f := newDNSFx(t)
		edgeDyn, _ := f.addCluster("edge", "gp-edge")
		dnsFxFail(edgeDyn, "create", "dnszones", errors.New("edge apiserver down"))
		dnsFxFail(f.dyn, "delete", "dnszones", errors.New("delete denied"))
		dnsFxFail(f.typed, "delete", "secrets", errors.New("delete denied"))
		rr, target := dnsFxSendAudited(f, http.MethodPost, "/dns/zones", multi)
		dnsFxWant(t, rr, http.StatusInternalServerError, "")
		for _, want := range []string{"rollback=incomplete", "local/zone/example-com", "local/secret/" + dnsFxCloudflareNS + "/dns-example-com"} {
			if !strings.Contains(target, want) {
				t.Fatalf("audit target = %q, want it to contain %q", target, want)
			}
		}
		if strings.Contains(target, "edge/") {
			t.Fatalf("audit target = %q, the edge Secret was removed and must not be listed", target)
		}
	})

	t.Run("Secret create failure is audited", func(t *testing.T) {
		f := newDNSFx(t)
		_, edgeTyped := f.addCluster("edge", "gp-edge")
		dnsFxFail(edgeTyped, "create", "secrets", errors.New("edge apiserver down"))
		rr, target := dnsFxSendAudited(f, http.MethodPost, "/dns/zones", multi)
		dnsFxWant(t, rr, http.StatusInternalServerError, "")
		if !strings.Contains(target, "rollback=complete") {
			t.Fatalf("audit target = %q, want rollback=complete", target)
		}
	})
}

func TestDNSRollbackDeletesAreBoundToUIDs(t *testing.T) {
	if opts := uidDeleteOptions(""); opts.Preconditions != nil {
		t.Fatalf("uidDeleteOptions(\"\") = %+v, want no precondition", opts)
	}
	opts := uidDeleteOptions(types.UID("u-1"))
	if opts.Preconditions == nil || opts.Preconditions.UID == nil || *opts.Preconditions.UID != "u-1" {
		t.Fatalf("uidDeleteOptions(u-1) = %+v, want a UID precondition", opts)
	}

	// The zone delete of the rollback carries the UID the create answered with.
	f := newDNSFx(t)
	edgeDyn, _ := f.addCluster("edge", "gp-edge")
	dnsFxFail(edgeDyn, "create", "dnszones", errors.New("edge apiserver down"))
	f.dyn.PrependReactor("create", "dnszones", func(a clienttesting.Action) (bool, runtime.Object, error) {
		obj := a.(clienttesting.CreateAction).GetObject().(*unstructured.Unstructured)
		obj.SetUID("zone-uid-1")
		return false, nil, nil
	})
	var zoneUID string
	f.dyn.PrependReactor("delete", "dnszones", func(a clienttesting.Action) (bool, runtime.Object, error) {
		if p := a.(clienttesting.DeleteAction).GetDeleteOptions().Preconditions; p != nil && p.UID != nil {
			zoneUID = string(*p.UID)
		}
		return false, nil, nil
	})
	multi := `{"zone":"example.com","kind":"Provider","provider":"cloudflare","credentials":{"apiToken":"t"},"clusters":["local","edge"]}`
	dnsFxWant(t, f.admin(http.MethodPost, "/dns/zones", multi), http.StatusInternalServerError, "")
	if zoneUID != "zone-uid-1" {
		t.Fatalf("rollback zone delete precondition UID = %q, want zone-uid-1", zoneUID)
	}
}

func TestDNSRollbackGone(t *testing.T) {
	gr := schema.GroupResource{Resource: "secrets"}
	if !rollbackGone(apierrors.NewNotFound(gr, "x")) {
		t.Error("NotFound must count as removed")
	}
	if !rollbackGone(apierrors.NewConflict(gr, "x", errors.New("uid mismatch"))) {
		t.Error("a failed UID precondition (Conflict) must count as removed")
	}
	if rollbackGone(errors.New("apiserver down")) {
		t.Error("an apiserver error must not count as removed")
	}
}

// dnsFxZoneTTL reads spec.defaultTTL of the home cluster's example-com zone.
func dnsFxZoneTTL(t *testing.T, f *dnsFx) int64 {
	t.Helper()
	zone, err := f.dyn.Resource(kube.GVRDNSZone).Get(t.Context(), "example-com", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get zone: %v", err)
	}
	ttl, ok, err := unstructured.NestedInt64(zone.Object, "spec", "defaultTTL")
	if err != nil || !ok {
		t.Fatalf("spec.defaultTTL is not an int64: ok=%v err=%v", ok, err)
	}
	return ttl
}

func TestDNSZonesUpdateIsAllOrNothing(t *testing.T) {
	const body = `{"credentials":{"apiToken":"new"},"defaultTTL":600}`

	t.Run("zone fields are put back when the credentials write fails", func(t *testing.T) {
		f := newDNSFx(t, dnsFxProviderZone("example.com", "cloudflare"))
		dnsFxFail(f.typed, "create", "secrets", errors.New("quota exceeded"))
		rr, target := dnsFxSendAudited(f, http.MethodPatch, dnsFxZonePath, body)
		dnsFxWant(t, rr, http.StatusInternalServerError, "")
		if got := dnsFxZoneTTL(t, f); got != 300 {
			t.Fatalf("defaultTTL = %d, want 300 (put back)", got)
		}
		if !strings.Contains(target, "credentials=not_saved") || !strings.Contains(target, "undone=defaultTTL") {
			t.Fatalf("audit target = %q, want credentials=not_saved and undone=defaultTTL", target)
		}
	})

	t.Run("a zone that cannot be put back gets the structured error", func(t *testing.T) {
		f := newDNSFx(t, dnsFxProviderZone("example.com", "cloudflare"))
		dnsFxFail(f.typed, "create", "secrets", errors.New("quota exceeded"))
		updates := 0
		f.dyn.PrependReactor("update", "dnszones", func(clienttesting.Action) (bool, runtime.Object, error) {
			updates++
			if updates == 1 {
				return false, nil, nil // the PATCH's own zone write goes through
			}
			return true, nil, errors.New("apiserver down")
		})
		rr, target := dnsFxSendAudited(f, http.MethodPatch, dnsFxZonePath, body)
		dnsFxWant(t, rr, http.StatusInternalServerError, "server.dns.zone_saved_credentials_not_saved")
		if !strings.Contains(rr.Body.String(), "defaultTTL") {
			t.Fatalf("body = %s, want the saved field named", rr.Body.String())
		}
		if got := dnsFxZoneTTL(t, f); got != 600 {
			t.Fatalf("defaultTTL = %d, want 600 (the saved value)", got)
		}
		if !strings.Contains(target, "fields=defaultTTL") || !strings.Contains(target, "credentials=not_saved") {
			t.Fatalf("audit target = %q, want fields=defaultTTL and credentials=not_saved", target)
		}
	})

	t.Run("a credentials-only update has nothing to put back", func(t *testing.T) {
		f := newDNSFx(t, dnsFxProviderZone("example.com", "cloudflare"))
		dnsFxFail(f.typed, "create", "secrets", errors.New("quota exceeded"))
		updates := 0
		f.dyn.PrependReactor("update", "dnszones", func(clienttesting.Action) (bool, runtime.Object, error) {
			updates++
			return false, nil, nil
		})
		rr, target := dnsFxSendAudited(f, http.MethodPatch, dnsFxZonePath, `{"credentials":{"apiToken":"new"}}`)
		dnsFxWant(t, rr, http.StatusInternalServerError, "")
		if updates != 1 {
			t.Fatalf("zone updates = %d, want 1 (no undo write)", updates)
		}
		if !strings.Contains(target, "credentials=not_saved") {
			t.Fatalf("audit target = %q, want credentials=not_saved", target)
		}
	})
}
