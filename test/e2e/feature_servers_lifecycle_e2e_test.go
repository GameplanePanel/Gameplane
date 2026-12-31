//go:build e2e

package e2e

import (
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

type featureServersEvent struct {
	Time    string `json:"time"`
	Reason  string `json:"reason"`
	Message string `json:"message"`
	Object  string `json:"object"`
}

func featureServersEvents(t *testing.T, cli *APIClient, server string) []featureServersEvent {
	t.Helper()
	var events []featureServersEvent
	featureServersGet(t, cli, "/servers/"+server+"/events", &events)
	return events
}

func TestFeatureServers_EventsAndPhase(t *testing.T) {
	t.Parallel()
	admin := featureAdmin(t)
	name := featureServersStart(t, "phase", nil, nil)

	t.Run("events return pod and parent events", func(t *testing.T) {
		envInstance.Eventually(t, time.Minute, func() (bool, string) {
			seen := map[string]bool{}
			for _, event := range featureServersEvents(t, admin, name) {
				seen[event.Object] = event.Reason != "" && event.Message != ""
			}
			return seen["Pod/"+name+"-0"] && seen["StatefulSet/"+name], fmt.Sprintf("event objects: %v", seen)
		})
	})

	t.Run("events are capped at the newest 50", func(t *testing.T) {
		events := envInstance.K8s.CoreV1().Events(featureServersNS)
		uid := featureServersCR(t, featureServersNS, name).GetUID()
		base := time.Now().Add(time.Hour)
		for i := range 60 {
			event := &corev1.Event{
				ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("%s.cap-%02d", name, i), Namespace: featureServersNS},
				InvolvedObject: corev1.ObjectReference{
					APIVersion: "gameplane.local/v1alpha1", Kind: "GameServer",
					Namespace: featureServersNS, Name: name, UID: uid,
				},
				Reason: "E2ECap", Message: fmt.Sprintf("cap-%02d", i), Type: corev1.EventTypeNormal,
				LastTimestamp: metav1.NewTime(base.Add(time.Duration(i) * time.Second)),
			}
			if _, err := events.Create(t.Context(), event, metav1.CreateOptions{}); err != nil {
				t.Fatalf("create event %d: %v", i, err)
			}
		}
		got := featureServersEvents(t, admin, name)
		if len(got) != 50 {
			t.Fatalf("%d events, want 50", len(got))
		}
		for i, event := range got {
			if want := fmt.Sprintf("cap-%02d", 59-i); event.Message != want {
				t.Fatalf("event %d is %q, want %q (newest first)", i, event.Message, want)
			}
		}
	})

	t.Run("Suspended phase and condition reasons", func(t *testing.T) {
		type status struct {
			Status struct {
				Phase      string             `json:"phase"`
				Conditions []metav1.Condition `json:"conditions"`
			} `json:"status"`
		}
		read := func() (string, map[string]metav1.Condition) {
			var server status
			featureServersGet(t, admin, "/servers/"+name, &server)
			conditions := map[string]metav1.Condition{}
			for _, c := range server.Status.Conditions {
				conditions[c.Type] = c
			}
			return server.Status.Phase, conditions
		}
		envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
			phase, conditions := read()
			return phase == "Running" && conditions["Ready"].Status == metav1.ConditionTrue, fmt.Sprintf("%s %v", phase, conditions)
		})
		featureServersEventually(t, admin, http.MethodPost, "/servers/"+name+":stop", nil, http.StatusAccepted)
		envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
			phase, conditions := read()
			ok := phase == "Suspended"
			for _, kind := range []string{"Ready", "Progressing", "Healthy"} {
				ok = ok && conditions[kind].Status == metav1.ConditionFalse && conditions[kind].Reason == "Suspended"
			}
			return ok, fmt.Sprintf("%s %v", phase, conditions)
		})
	})
}

func TestFeatureServers_Clone(t *testing.T) {
	t.Parallel()
	admin := featureAdmin(t)
	source := featureServersName("clone")
	featureServersTemplate(t, source, map[string]any{
		"configSchema": []any{map[string]any{"name": "MOTD", "type": "string"}},
	})
	featureServersServer(t, featureServersNS, source, source, map[string]any{
		"env":                    []any{map[string]any{"name": "E2E_COPIED", "value": "yes"}},
		"config":                 map[string]any{"MOTD": "copied motd"},
		"resources":              map[string]any{"requests": map[string]any{"cpu": "30m", "memory": "48Mi"}},
		"stopGracePeriodSeconds": int64(17),
	})

	t.Run("clone copies the source spec", func(t *testing.T) {
		clone := source + "-c"
		t.Cleanup(func() {
			if resp, _, err := admin.Delete("/servers/" + clone); err == nil {
				_ = resp.Body.Close()
			}
		})
		featureServersEventually(t, admin, http.MethodPost, "/servers/"+source+":clone", map[string]any{"newName": clone}, http.StatusOK)
		from := featureServersCR(t, featureServersNS, source)
		to := featureServersCR(t, featureServersNS, clone)
		if to.GetUID() == from.GetUID() {
			t.Fatal("clone is the source object")
		}
		for _, field := range []string{"templateRef", "env", "config", "resources", "stopGracePeriodSeconds"} {
			want, found, err := unstructured.NestedFieldCopy(from.Object, "spec", field)
			if err != nil || !found {
				t.Fatalf("source has no spec.%s: %v", field, err)
			}
			got, _, _ := unstructured.NestedFieldCopy(to.Object, "spec", field)
			if !reflect.DeepEqual(got, want) {
				t.Errorf("clone spec.%s = %v, want %v", field, got, want)
			}
		}
	})
}

func TestFeatureServers_Wipe(t *testing.T) {
	t.Parallel()
	admin := featureAdmin(t)
	name := featureServersStart(t, "wipe", nil, nil)
	read := featureServersFile(name, "read", "world.dat")
	wipe := "/servers/" + name + ":wipe-data"
	list := featureServersFile(name, "list", "/")
	featureServersEventually(t, admin, http.MethodGet, list, nil, http.StatusOK)
	if status, body := featureServersRaw(t, admin, featureServersFile(name, "write", "world.dat"), "application/octet-stream", []byte("world")); status/100 != 2 {
		t.Fatalf("write world file: %d %s", status, body)
	}

	if !t.Run("a wrong or missing confirmation is refused", func(t *testing.T) {
		for _, body := range []map[string]any{{"confirm": name + "x"}, {"confirm": ""}, {}} {
			checkedWorkloadRequest(t, admin, http.MethodPost, wipe, body, http.StatusBadRequest)
		}
		obj := featureServersCR(t, featureServersNS, name)
		if suspended, _, _ := unstructured.NestedBool(obj.Object, "spec", "suspend"); suspended {
			t.Fatal("a refused wipe suspended the server")
		}
		if requested := obj.GetAnnotations()["gameplane.local/wipe-data-requested"]; requested != "" {
			t.Fatalf("a refused wipe was requested: %s", requested)
		}
		checkedWorkloadRequest(t, admin, http.MethodGet, read, nil, http.StatusOK)
	}) {
		return
	}

	t.Run("confirmed wipe suspends, empties the data and resumes", func(t *testing.T) {
		featureServersEventually(t, admin, http.MethodPost, wipe, map[string]any{"confirm": name}, http.StatusAccepted)
		obj := featureServersCR(t, featureServersNS, name)
		token := obj.GetAnnotations()["gameplane.local/wipe-data-requested"]
		if suspended, _, _ := unstructured.NestedBool(obj.Object, "spec", "suspend"); !suspended || token == "" {
			t.Fatalf("after the request suspend=%v token=%q", suspended, token)
		}
		envInstance.Eventually(t, 4*time.Minute, func() (bool, string) {
			obj := featureServersCR(t, featureServersNS, name)
			done := obj.GetAnnotations()["gameplane.local/wipe-data-completed"]
			suspended, _, _ := unstructured.NestedBool(obj.Object, "spec", "suspend")
			return done == token && !suspended, fmt.Sprintf("completed=%q suspend=%v", done, suspended)
		})
		featureServersWaitUp(t, featureServersNS, name)
		if listing := featureServersEventually(t, admin, http.MethodGet, list, nil, http.StatusOK); strings.Contains(string(listing), "world.dat") {
			t.Fatalf("world file survived the wipe: %s", listing)
		}
	})
}
