package handlers

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
)

func systemLogRoutes(t *testing.T, k *kube.Client, ns string, actor *auth.User) (http.Handler, *access.Runtime) {
	t.Helper()
	rt := fleetTestRuntime(t, clusterTestRegistry(k))
	seedFleetActor(t, rt, actor)
	sessions := auth.NewSessionStore(rt.Store)
	sessions.SetWorkloadPolicy(rt.Registry, rbac.WorkloadPermissionAllowed)
	token, _, err := sessions.Create(t.Context(), actor.ID)
	if err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	r.Use(sessions.Authenticate, rbac.MiddlewareWithServerAccess(rt, nil),
		sessions.RevalidateStreams(rbac.IsSystemLogRequest, time.Second, rbac.StreamGrantValidator(rt.Registry)))
	MountSystemLogs(r, k, ns)
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: token})
		r.ServeHTTP(w, req)
	}), rt
}

func TestSystemLogsRequireBoundHomeAdmin(t *testing.T) {
	const ns = "gameplane-system"
	const path = "/admin/system-logs/api"
	k := fakeKubeClient()
	actor := testAdminUser()
	// The unbound call supplies even the virtual panel wildcard. Neither
	// ambient identity nor an admin role may replace stream revalidation.
	actor.Perms["*"] = map[string]map[string]struct{}{"*": {"*": {}}}
	authorized, _ := systemLogRoutes(t, k, ns, actor)
	bare := chi.NewRouter()
	MountSystemLogs(bare, k, ns)
	before := kubeClientCalls(t, k)
	if rr := doWithUser(t, bare, http.MethodGet, path, nil, actor); rr.Code != http.StatusForbidden {
		t.Fatalf("missing session and grant check: %d", rr.Code)
	}
	if rr := do(t, authorized, http.MethodGet, path+"?cluster=remote", nil); rr.Code != http.StatusNotImplemented {
		t.Fatalf("remote selector served by home cluster: %d %s", rr.Code, rr.Body)
	}
	if kubeClientCalls(t, k) != before {
		t.Fatal("unauthorized system log lookup reached Kubernetes")
	}
}

func TestSystemLogsRevalidateBeforeHandoffAndDuringFollow(t *testing.T) {
	for _, phase := range []string{"opening", "logout", "demotion"} {
		t.Run(phase, func(t *testing.T) {
			opened, resume, disconnected := make(chan struct{}), make(chan struct{}), make(chan struct{})
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/namespaces/control/pods":
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, `{"apiVersion":"v1","kind":"PodList","items":[{"metadata":{"name":"private-pod","namespace":"control","labels":{"app.kubernetes.io/name":"gameplane-operator"}},"status":{"phase":"Running"}}]}`)
				case "/api/v1/namespaces/control/pods/private-pod/log":
					close(opened)
					if phase == "opening" {
						select {
						case <-resume:
						case <-r.Context().Done():
							return
						}
					}
					_, _ = io.WriteString(w, "private line\n")
					w.(http.Flusher).Flush()
					if phase != "opening" {
						<-r.Context().Done()
						close(disconnected)
					}
				default:
					http.NotFound(w, r)
				}
			}))
			defer upstream.Close()
			typed, err := kubernetes.NewForConfig(&rest.Config{Host: upstream.URL})
			if err != nil {
				t.Fatal(err)
			}
			admin := testAdminUser()
			app, rt := systemLogRoutes(t, &kube.Client{Typed: typed}, "control", admin)
			panel := httptest.NewServer(app)
			defer panel.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, panel.URL+"/admin/system-logs/operator?follow=true", nil)
			if err != nil {
				t.Fatal(err)
			}
			if phase == "opening" {
				go func() {
					select {
					case <-opened:
						if err := auth.NewSessionStore(rt.Store).DeleteForUser(ctx, admin.ID); err != nil {
							t.Errorf("logout: %v", err)
						}
						close(resume)
					case <-ctx.Done():
					}
				}()
			}
			resp, err := panel.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if phase == "opening" {
				body, err := io.ReadAll(resp.Body)
				if err != nil || resp.StatusCode != 403 || resp.Header.Get("X-Gameplane-Pod") != "" || strings.Contains(string(body), "private") {
					t.Fatalf("revoked before handoff: status %d headers %v body %q err %v", resp.StatusCode, resp.Header, body, err)
				}
				return
			}
			buf := make([]byte, len("private line\n"))
			if _, err := io.ReadFull(resp.Body, buf); err != nil || string(buf) != "private line\n" || resp.Header.Get("Cache-Control") != "no-store" {
				t.Fatalf("initial authorized tail: status %d body %q err %v", resp.StatusCode, buf, err)
			}
			if phase == "logout" {
				if err := auth.NewSessionStore(rt.Store).DeleteForUser(ctx, admin.ID); err != nil {
					t.Fatal(err)
				}
			} else {
				pgBindContext(ctx, t, rt.Store, admin.ID, assignedServersOnly)
			}
			select {
			case <-disconnected:
			case <-time.After(5 * time.Second):
				t.Fatalf("%s did not cancel the upstream log request", phase)
			}
			if body, err := io.ReadAll(resp.Body); err != nil || len(body) != 0 {
				t.Fatalf("unexpected bytes after %s %q, %v", phase, body, err)
			}
		})
	}
}
