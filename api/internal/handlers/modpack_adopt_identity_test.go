package handlers

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/GameplanePanel/gameplane/api/internal/ws"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	k8sfake "k8s.io/client-go/kubernetes/fake"
)

func adoptionSource(t *testing.T, k *kube.Client) ws.AdoptionSource {
	t.Helper()
	k.Typed = k8sfake.NewSimpleClientset(
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: metav1.NamespaceSystem, UID: "registration"}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: scope.DefaultNamespace, UID: "workload"}},
	)
	reg := kube.NewRegistry(scope.DefaultCluster)
	reg.Set(scope.DefaultCluster, k)
	id, err := reg.ResolveWorkloadScope(t.Context(), scope.DefaultCluster, scope.DefaultNamespace)
	if err != nil {
		t.Fatal(err)
	}
	return ws.AdoptionSource{Registry: reg, Pin: reg.PinWorkloadClient(id.Cluster), Workload: id}
}

func TestAppliedPackWithoutRemovalIsStillActive(t *testing.T) {
	gs := serverWithVersion(scope.DefaultNamespace, "alpha", "game", "")
	applied := map[string]any{"provider": "old-provider", "project": "old", "version": "v1"}
	_ = unstructured.SetNestedMap(gs.Object, applied, "status", "modpack", "applied")
	k := fakeKubeClient(gs, modpackTestTemplate("game"))
	rec := modpackReq(t, mountModpackRouter(t, k, RegistryOptions{}), http.MethodGet, "/servers/alpha/modpack", nil)
	view := decodeModpackView(t, rec)
	if rec.Code != 200 || view.Active == nil || view.Active.Provider != "old-provider" || view.Active.PendingRemoval || *currentModpack(gs) != *view.Active {
		t.Fatalf("applied pack %d %s", rec.Code, rec.Body)
	}
}

func TestLegacyModpackAdoptionBindsExactSourceAndTemplate(t *testing.T) {
	const ns = scope.DefaultNamespace
	for _, change := range []string{"current", "server", "project", "version", "template", "revision", "deleting", "registration", "namespace", "client"} {
		t.Run(change, func(t *testing.T) {
			gs := serverWithVersion(ns, "alpha", "game", "1.21.1-neoforge")
			gs.SetUID("source-uid")
			gs.SetResourceVersion("7")
			_ = unstructured.SetNestedField(gs.Object, "Running", "status", "phase")
			setEnvVars(gs, []envKV{{Name: "MODRINTH_MODPACK", Value: "original"}})
			tmpl := modpackTestTemplate("game")
			tmpl.SetUID("game-uid")
			k := fakeKubeClient(gs, tmpl)
			source := adoptionSource(t, k)
			srv := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns)
			reads := 0
			files := modpackReadFunc(func(ctx context.Context, cl, server, namespace, path string, _ int64) ([]byte, error) {
				reads++
				if cl != "local" || server != "alpha" || namespace != ns || path != ".modrinth-modpack-manifest.json" {
					t.Fatal("wrong manifest target")
				}
				next := gs.DeepCopy()
				switch change {
				case "client":
					source.Registry.Set(scope.DefaultCluster, &kube.Client{Dynamic: k.Dynamic, Typed: k.Typed})
				case "registration", "namespace":
					name := ns
					if change == "registration" {
						name = metav1.NamespaceSystem
					}
					replacement := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, UID: "replacement"}}
					if _, err := k.Typed.CoreV1().Namespaces().Update(ctx, replacement, metav1.UpdateOptions{}); err != nil {
						t.Fatal(err)
					}
				case "server":
					next.SetUID("different")
				case "project":
					setEnvVars(next, []envKV{{Name: "MODRINTH_MODPACK", Value: "replacement"}})
				case "version":
					_ = unstructured.SetNestedField(next.Object, "1.12.2-forge", "spec", "version")
				case "template":
					fresh := tmpl.DeepCopy()
					fresh.SetUID("replacement-template")
					if _, err := k.Dynamic.Resource(kube.GVRs["templates"]).Update(ctx, fresh, metav1.UpdateOptions{}); err != nil {
						t.Fatal(err)
					}
				case "revision":
					next.SetAnnotations(map[string]string{kube.EffectiveTemplateRevisionAnnotation: "stale"})
				case "deleting":
					now := metav1.Now()
					next.SetDeletionTimestamp(&now)
				}
				if _, err := srv.Update(ctx, next, metav1.UpdateOptions{}); err != nil {
					t.Fatal(err)
				}
				return []byte(`{"versionId":"v1"}`), nil
			})
			_, changed, err := adoptLegacyModpack(t.Context(), source, files, gs, tmpl)
			if reads != 1 || changed != (change == "current") || changed && err != nil {
				t.Fatalf("reads %d changed %v err %v", reads, changed, err)
			}
			current, err := srv.Get(t.Context(), "alpha", metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if (strAt(current, "spec", "modpack", "version") == "v1") != changed || (current.GetAnnotations()[modpackAdoptedAnnotation] == "true") != changed {
				t.Fatalf("unexpected adoption %#v", current.Object)
			}
		})
	}
}

func TestLegacyModpackAdoptionNeverReadsCredentialAliases(t *testing.T) {
	const ref = "MODRINTH_MODPACK"
	for _, mode := range []string{"rcon", "schema", "provider", "malformed"} {
		t.Run(mode, func(t *testing.T) {
			gs := serverWithVersion(scope.DefaultNamespace, "alpha", "game", "1.21.1-neoforge")
			gs.SetUID("alpha-uid")
			setEnvVars(gs, []envKV{{Name: ref, Value: "sensitive-project-shaped-credential"}})
			tmpl := modpackTestTemplate("game")
			if _, ok := legacyModpackPlan(gs, tmpl); !ok {
				t.Fatal("ordinary legacy reference not recognized")
			}
			spec := tmpl.Object["spec"].(map[string]any)
			switch mode {
			case "rcon":
				spec["rcon"] = map[string]any{"passwordEnv": ref}
			case "schema":
				spec["configSchema"] = []any{map[string]any{"name": "PASSWORD", "type": "password", "envName": ref}}
			case "provider":
				path := []string{"spec", "capabilities", "mods", "registry", "providers"}
				providers, found, err := unstructured.NestedSlice(tmpl.Object, path...)
				if err != nil || !found {
					t.Fatalf("providers: %v", err)
				}
				providers = append(providers, map[string]any{"provider": "other", "modpacks": map[string]any{"apiKeyEnv": ref}})
				if err := unstructured.SetNestedSlice(tmpl.Object, providers, path...); err != nil {
					t.Fatal(err)
				}
			case "malformed":
				spec["configSchema"] = "invalid"
			}
			if plan, ok := legacyModpackPlan(gs, tmpl); ok || plan.project != "" || plan.versionFile != nil {
				t.Fatal("credential used as a public project or manifest reference")
			}
		})
	}
}

func (fn modpackReadFunc) ReadAdoptionManifest(ctx context.Context, source ws.AdoptionSource, server, uid, path string) ([]byte, error) {
	if uid == "" || !source.Current(ctx) {
		return nil, context.Canceled
	}
	return fn(ctx, source.Workload.Cluster, server, source.Workload.Namespace, path, ws.AdoptionManifestLimit)
}

func (f *fakeAgentFiles) ReadAdoptionManifest(ctx context.Context, source ws.AdoptionSource, server, uid, path string) ([]byte, error) {
	return modpackReadFunc(f.ReadFileForCluster).ReadAdoptionManifest(ctx, source, server, uid, path)
}

type pinnedAdoptionReader struct {
	*fakeAgentFiles
	uid string
}

func (f *pinnedAdoptionReader) ReadAdoptionManifest(_ context.Context, _ ws.AdoptionSource, _, uid, _ string) ([]byte, error) {
	f.uid = uid
	return []byte(`{"id":"pinned"}`), nil
}

func TestAdoptionManifestNeverFallsBackToName(t *testing.T) {
	gs := serverWithVersion(scope.DefaultNamespace, "alpha", "game", "")
	_ = unstructured.SetNestedField(gs.Object, "Running", "status", "phase")
	files := &pinnedAdoptionReader{fakeAgentFiles: &fakeAgentFiles{files: map[string]string{"manifest": `{"id":"wrong"}`}}}
	cfg := &adoptFileCfg{path: "manifest", field: "id"}
	source := adoptionSource(t, fakeKubeClient(gs))
	if got := readAdoptedVersion(t.Context(), files, source, gs, cfg); got != "" {
		t.Fatalf("read without UID: %q", got)
	}
	gs.SetUID("selected")
	if got := readAdoptedVersion(t.Context(), files, source, gs, cfg); got != "pinned" || files.uid != "selected" || len(files.calls) != 0 {
		t.Fatalf("version %q UID %q legacy calls %v", got, files.uid, files.calls)
	}
}

func TestAdoptedVersionIgnoresAmbiguousOrUnboundedManifests(t *testing.T) {
	gs := serverWithVersion(scope.DefaultNamespace, "alpha", "game", "")
	gs.SetUID("live")
	_ = unstructured.SetNestedField(gs.Object, "Running", "status", "phase")
	source := adoptionSource(t, fakeKubeClient(gs))
	for _, input := range []string{`{"id":"first","ID":"second","id":"third"}`, `{"id":".."}`, `{"id":"valid"}` + strings.Repeat(" ", adoptFileCap)} {
		f := modpackReadFunc(func(_ context.Context, _, _, _, _ string, n int64) ([]byte, error) {
			return []byte(input[:min(n, int64(len(input)))]), nil
		})
		if got := readAdoptedVersion(t.Context(), f, source, gs, &adoptFileCfg{path: "manifest", field: "id"}); got != "" {
			t.Fatalf("adopted %q from invalid manifest", got)
		}
	}
}
