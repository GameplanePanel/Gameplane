package handlers

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestDeleteAndTransferRevokeOnlyPreviousServerShares(t *testing.T) {
	for _, mode := range []string{"delete", "transfer"} {
		t.Run(mode, func(t *testing.T) {
			owner := ownerOnlyTestOwnerID
			gs := serverWithUID("arena", owner, time.Now().Add(-time.Hour), "old")
			testObjectIdentity(gs)
			reg := clusterTestRegistry(shareTestClient(gs.DeepCopy()))
			k := shareTestClient(gs)
			reg.Set("remote", k)
			r, store := ownerOperationRoutes(t, reg)
			recipient := seedUser(t, store, "recipient", "viewer", "recipient-password")
			mint := func(ctx context.Context, cl, uid string) string {
				t.Helper()
				token, _, err := store.CreateShareLinkForServer(ctx, cl, gs.GetNamespace(), gs.GetName(), uid, owner, false, nil)
				if err != nil {
					t.Fatal(err)
				}
				return token
			}
			local := mint(t.Context(), "local", "old")
			old := mint(t.Context(), "remote", "old")
			legacy := mint(t.Context(), "remote", "")
			verb, method, path := "delete", http.MethodDelete, "/servers/arena"
			if mode == "transfer" {
				verb, method, path = "patch", http.MethodPost, "/servers/arena:transfer"
			}
			newToken := mint(t.Context(), "remote", "replacement")
			var recipientToken string
			k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor(verb, "gameservers", func(clienttesting.Action) (bool, runtime.Object, error) {
				// The client is removed while the response is in flight.
				reg.Remove("remote")
				return false, nil, nil
			})
			call := func(actor *auth.User) int {
				return doWithUser(t, r, method, path+"?cluster=remote", map[string]any{"userId": recipient}, actor).Code
			}
			status := call(serverOwnerUser())
			if mode == "transfer" {
				// The Kubernetes patch committed, but the SQL receipt must wait
				// for the original registration to be verified again.
				if status != http.StatusInternalServerError {
					t.Fatalf("transfer succeeded without a verified receipt: %d", status)
				}
				var err error
				recipientToken, _, err = store.CreateShareLinkForServer(t.Context(), "remote", gs.GetNamespace(), gs.GetName(), "old", recipient, false, nil)
				if err != nil {
					t.Fatal(err)
				}
				reg.SetWithUID("remote", "remote-generation", k)
				status = call(testAdminUser())
			}
			if status != http.StatusNoContent {
				t.Fatalf("status %d", status)
			}
			for _, token := range []string{old, legacy} {
				if _, err := store.LookupShareLink(t.Context(), token); !errors.Is(err, db.ErrShareLinkInvalid) {
					t.Fatalf("old link still resolves: %v", err)
				}
			}
			for _, token := range []string{local, newToken} {
				if _, err := store.LookupShareLink(t.Context(), token); err != nil {
					t.Fatalf("another server lost a link: %v", err)
				}
			}
			if mode == "transfer" {
				if _, err := store.LookupShareLink(t.Context(), recipientToken); err != nil {
					t.Fatalf("recipient lost a new link: %v", err)
				}
			}
		})
	}
}

func TestShareManagementRechecksOwnerAfterBody(t *testing.T) {
	for _, mode := range []string{"create", "edit", "duplicate", "trailing", "replacement", "changed-client", "revoked", "session-revoked", "transfer-back"} {
		t.Run(mode, func(t *testing.T) {
			rt, owner, k, gs := inlineTestPlacement(t, "servers:read")
			gs.SetAnnotations(newShareTestServer("arena", owner.ID).GetAnnotations())
			srv := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(gs.GetNamespace())
			if _, err := srv.Update(t.Context(), gs, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
			r := mountSharesRouter(rt.Registry, rt.Store)
			token, link, err := rt.Store.CreateShareLinkForServer(t.Context(), "local", gs.GetNamespace(), gs.GetName(), string(gs.GetUID()), owner.ID, false, nil)
			if err != nil {
				t.Fatal(err)
			}
			method, path, body := http.MethodPost, "/servers/arena:shares", `{"neverExpires":true}`
			if mode == "edit" {
				method, path, body = http.MethodPatch, "/servers/arena/shares/"+link.ID, `{"canStart":true}`
			}
			if mode == "duplicate" {
				body = `{"neverExpires":true,"canStart":false,"CANSTART":true}`
			}
			if mode == "trailing" {
				body += " {}"
			}
			stop := func() {
				switch mode {
				case "create", "edit":
					gs.SetAnnotations(newShareTestServer("arena", owner.ID+1).GetAnnotations())
				case "changed-client":
					rt.Registry.Set(scope.DefaultCluster, shareTestClient(gs.DeepCopy()))
				case "replacement":
					gs.SetUID("replacement")
				case "transfer-back":
					stampRecovery(gs, transferReceiptAnnotation, "changed")
				case "session-revoked":
					if _, err := rt.Store.DB.ExecContext(t.Context(), "DELETE FROM sessions WHERE user_id=?", owner.ID); err != nil {
						t.Fatal(err)
					}
				case "revoked":
					if err := blockContentAction(t.Context(), rt, owner.ID, "server.view"); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := srv.Update(t.Context(), gs, metav1.UpdateOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			input := &ownerRequestReader{reader: strings.NewReader(body), before: stop}
			req := httptest.NewRequestWithContext(auth.WithUser(t.Context(), owner), method, path, input)
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			want := 404
			if mode == "duplicate" || mode == "trailing" {
				want = 400
			}
			if input.before != nil || rec.Code != want {
				t.Fatalf("read %v status %d %s", input.before == nil, rec.Code, rec.Body)
			}
			links, err := rt.Store.ListShareLinks(t.Context(), "local", scope.DefaultNamespace, gs.GetName())
			if err != nil || len(links) != 1 {
				t.Fatalf("created unexpected link %d %v", len(links), err)
			}
			if current, err := rt.Store.LookupShareLink(t.Context(), token); err != nil || current.CanStart {
				t.Fatalf("changed link %v %v", current.CanStart, err)
			}
		})
	}
}

func TestPublicSharesRecheckOwnerClientAndTokenAfterServerRead(t *testing.T) {
	for _, mode := range []string{"transfer", "revoke", "changed-client", "deleting", "lost-wake"} {
		t.Run(mode, func(t *testing.T) {
			store := newTestStore(t)
			owner := insertShareTestUser(t, store, "previous-owner")
			gs := serverWithUID("arena", owner, time.Now().Add(-time.Hour), "valid-uid")
			if mode == "transfer" {
				gs.SetAnnotations(newShareTestServer("arena", owner+1).GetAnnotations())
			}
			if mode == "deleting" {
				v := metav1.Now()
				gs.SetDeletionTimestamp(&v)
			}
			token, link, err := store.CreateShareLinkForServer(t.Context(), "local", gs.GetNamespace(), gs.GetName(), string(gs.GetUID()), owner, true, nil)
			if err != nil {
				t.Fatal(err)
			}
			reg := kube.NewRegistry("local")
			k := shareTestClient(gs)
			reg.Set("local", k)
			dyn := k.Dynamic.(*dynamicfake.FakeDynamicClient)
			dyn.PrependReactor("get", "gameservers", func(clienttesting.Action) (bool, runtime.Object, error) {
				switch mode {
				case "revoke":
					if err := store.RevokeServerShare(t.Context(), "local", link.Namespace, link.ServerName, link.ID, link.ServerUID, time.Time{}); err != nil {
						t.Fatal(err)
					}
				case "changed-client":
					reg.Set("local", shareTestClient(gs.DeepCopy()))
				case "lost-wake":
					if err := store.SetShareLinkCanStart(t.Context(), "local", link.Namespace, link.ServerName, link.ID, link.ServerUID, time.Time{}, false); err != nil {
						t.Fatal(err)
					}
				}
				return false, nil, nil
			})
			h := mountSharesRouter(reg, store)
			status, body := shareReq(t, h, http.MethodPost, "/shares/"+token+"/start", nil, nil, "test-"+mode+":101")
			if status != 404 || !bytes.Equal(body, wantShareNotFoundBody) {
				t.Fatalf("wake %d %s", status, body)
			}
			for _, a := range dyn.Actions() {
				if a.GetVerb() == "patch" {
					t.Fatal("woke server after access changed")
				}
			}
			if mode == "changed-client" {
				reg.Set("local", k)
			}
			status, body = shareReq(t, h, http.MethodGet, "/shares/"+token, nil, nil, "test-"+mode+":102")
			if mode == "lost-wake" {
				if status != 200 || !strings.Contains(string(body), `"canStart":false`) {
					t.Fatalf("view %d %s", status, body)
				}
			} else if status != 404 || !bytes.Equal(body, wantShareNotFoundBody) {
				t.Fatalf("view %d %s", status, body)
			}
		})
	}
}

// A starting server writes its status several times in a row. A view must wait
// for that to settle, and still refuse a server that never does.
func TestPublicShareViewSurvivesStatusWrites(t *testing.T) {
	for _, tc := range []struct {
		name   string
		writes int64
		want   int
	}{{"settles", 6, http.StatusOK}, {"never-settles", 1000, http.StatusNotFound}} {
		t.Run(tc.name, func(t *testing.T) {
			store := newTestStore(t)
			owner := insertShareTestUser(t, store, "status-owner")
			gs := newShareTestServer("arena", owner)
			token, _, err := store.CreateShareLinkForServer(t.Context(), "local", gs.GetNamespace(), gs.GetName(), string(gs.GetUID()), owner, false, nil)
			if err != nil {
				t.Fatal(err)
			}
			reg := kube.NewRegistry("local")
			k := shareTestClient(gs)
			reg.Set("local", k)
			reads := int64(0)
			k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("get", "gameservers", func(clienttesting.Action) (bool, runtime.Object, error) {
				reads++
				written := min(reads, tc.writes)
				live := gs.DeepCopy()
				live.SetResourceVersion(strconv.FormatInt(written, 10))
				if err := unstructured.SetNestedField(live.Object, written, "status", "agent", "playersOnline"); err != nil {
					t.Error(err)
				}
				return true, live, nil
			})
			status, body := shareReq(t, mountSharesRouter(reg, store), http.MethodGet, "/shares/"+token, nil, nil, "test-status-"+tc.name+":103")
			if status != tc.want {
				t.Fatalf("view after %d reads: %d %s, want %d", reads, status, body, tc.want)
			}
			if tc.want == http.StatusOK && !strings.Contains(string(body), `"playersOnline":6`) {
				t.Fatalf("view shows old values: %s", body)
			}
		})
	}
}

func TestShareIssuerCannotCrossOwnerBoundary(t *testing.T) {
	store := newTestStore(t)
	owner := insertShareTestUser(t, store, "owner")
	prior := insertShareTestUser(t, store, "former")
	gs := newShareTestServer("arena", owner)
	reg := kube.NewRegistry("local")
	reg.Set("local", shareTestClient(gs))
	h := mountSharesRouter(reg, store)
	token, link, err := store.CreateShareLinkForServer(t.Context(), "local", gs.GetNamespace(), gs.GetName(), string(gs.GetUID()), prior, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	u := &auth.User{ID: owner}
	if status, body := shareReq(t, h, "GET", "/servers/arena:shares", nil, u, ""); status != 200 || strings.TrimSpace(string(body)) != "[]" {
		t.Fatalf("listed former owner's link %d %s", status, body)
	}
	for _, method := range []string{"PATCH", "DELETE"} {
		status, body := shareReq(t, h, method, "/servers/arena/shares/"+link.ID, map[string]bool{"canStart": true}, u, "")
		if status != 404 {
			t.Fatalf("%s: %d %s", method, status, body)
		}
	}
	if current, err := store.LookupShareLink(t.Context(), token); err != nil || current.CanStart {
		t.Fatal("edited another owner's link", err)
	}
}
