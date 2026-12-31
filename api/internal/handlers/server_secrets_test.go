package handlers

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	kubefake "k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

const serverSecretsPath = "/servers/arena/secrets"

// addServerSecret creates a Secret only the server owns, then lets edit
// change it.
func addServerSecret(t *testing.T, k *kube.Client, gs *unstructured.Unstructured, name string, edit func(*corev1.Secret)) {
	t.Helper()
	sec := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: gs.GetNamespace(), OwnerReferences: []metav1.OwnerReference{
			{APIVersion: gameServerAPIVersion, Kind: "GameServer", Name: gs.GetName(), UID: gs.GetUID()},
		}},
		Data: map[string][]byte{"token": []byte("hidden-value"), "api-key": []byte("hidden-value")},
	}
	if edit != nil {
		edit(sec)
	}
	if _, err := k.Typed.CoreV1().Secrets(sec.Namespace).Create(t.Context(), sec, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
}

func TestServerSecretsListOnlyWhatASaveAccepts(t *testing.T) {
	rt, writer, k, gs := inlineTestPlacement(t, "servers:read", "servers:write")
	addServerSecret(t, k, gs, "settings", nil)
	addServerSecret(t, k, gs, "empty", func(s *corev1.Secret) { s.Data = nil })
	for name, edit := range map[string]func(*corev1.Secret){
		"unowned":      func(s *corev1.Secret) { s.OwnerReferences = nil },
		"other-server": func(s *corev1.Secret) { s.OwnerReferences[0].Name, s.OwnerReferences[0].UID = "other", "other" },
		"recreated":    func(s *corev1.Secret) { s.OwnerReferences[0].UID = "earlier" },
		"shared": func(s *corev1.Secret) {
			s.OwnerReferences = append(s.OwnerReferences, metav1.OwnerReference{APIVersion: gameServerAPIVersion, Kind: "GameServer", Name: "other", UID: "other"})
		},
		"backup-place":      func(s *corev1.Secret) { s.Labels = map[string]string{destinationLabel: "true"} },
		"arena-tunnel-auth": nil,
	} {
		addServerSecret(t, k, gs, name, edit)
	}
	got, body := getChoices(t, choiceRouter(rt, writer), serverSecretsPath, http.StatusOK)
	if !got.Available || got.Partial || !slices.Equal(choiceNames(got.clusterChoices), []string{"empty", "settings"}) {
		t.Fatalf("secrets = %s", body)
	}
	if len(got.Items[0].Keys) != 0 || !slices.Equal(got.Items[1].Keys, []string{"api-key", "token"}) {
		t.Fatalf("keys = %s", body)
	}
	if strings.Contains(body, "hidden-value") || strings.Contains(body, "aGlkZGVu") {
		t.Fatal("a Secret value left the API")
	}
}

func TestServerSecretsNeedTheEnvironmentPermission(t *testing.T) {
	rt, _, k, gs := inlineTestPlacement(t, "servers:read")
	addServerSecret(t, k, gs, "settings", nil)
	seedRole(t, rt.Store, "choice-writer", "servers:read", "servers:write")
	writer := workloadTestActor(t, rt.Store, "choice-writer", "choice-writer")
	getChoices(t, choiceRouter(rt, writer), serverSecretsPath, http.StatusOK)
	member := choiceMember(t, rt, "env-member", sa.Grant{Action: "console.view"})
	rr := rawBindingRequest(t, choiceRouter(rt, member), http.MethodGet, serverSecretsPath, nil)
	if rr.Code != http.StatusForbidden && rr.Code != http.StatusNotFound || strings.Contains(rr.Body.String(), "settings") {
		t.Fatalf("member = %d %s", rr.Code, rr.Body)
	}
	getChoices(t, choiceRouter(rt, writer), "/servers/absent/secrets", http.StatusNotFound)
}

func TestServerSecretsReadEveryPageAndSurviveARefusal(t *testing.T) {
	rt, writer, k, gs := inlineTestPlacement(t, "servers:read", "servers:write")
	owned := func(name string) corev1.Secret {
		return corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: gs.GetNamespace(), OwnerReferences: []metav1.OwnerReference{
			{APIVersion: gameServerAPIVersion, Kind: "GameServer", Name: gs.GetName(), UID: gs.GetUID()},
		}}}
	}
	var fail error
	typed := k.Typed.(*kubefake.Clientset)
	typed.PrependReactor("list", "secrets", func(action clienttesting.Action) (bool, runtime.Object, error) {
		if fail != nil {
			return true, nil, fail
		}
		opts := action.(clienttesting.ListActionImpl).GetListOptions()
		if opts.Continue == "" {
			return true, &corev1.SecretList{ListMeta: metav1.ListMeta{Continue: "next"}, Items: []corev1.Secret{owned("first")}}, nil
		}
		return true, &corev1.SecretList{Items: []corev1.Secret{owned("second")}}, nil
	})
	got, _ := getChoices(t, choiceRouter(rt, writer), serverSecretsPath, http.StatusOK)
	if got.Partial || !slices.Equal(choiceNames(got.clusterChoices), []string{"first", "second"}) {
		t.Fatalf("pages = %+v", got)
	}
	fail = apierrors.NewForbidden(corev1.Resource("secrets"), "private-name", nil)
	got, body := getChoices(t, choiceRouter(rt, writer), serverSecretsPath, http.StatusOK)
	if got.Available || len(got.Items) != 0 || strings.Contains(body, "private-name") {
		t.Fatalf("refused list = %s", body)
	}
}
