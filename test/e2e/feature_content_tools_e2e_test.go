//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/gp-module/pkg/scaffold"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/kube-openapi/pkg/validation/spec"
	"k8s.io/kube-openapi/pkg/validation/strfmt"
	"k8s.io/kube-openapi/pkg/validation/validate"
	"sigs.k8s.io/yaml"
)

// featureContentRun runs a command in dir and returns stdout, stderr and the
// exit code. It fails the test when the command cannot run at all.
func featureContentRun(t *testing.T, dir string, env []string, name string, args ...string) (string, string, int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return stdout.String(), stderr.String(), exit.ExitCode()
	}
	if err != nil {
		t.Fatalf("run %s %v: %v", name, args, err)
	}
	return stdout.String(), stderr.String(), 0
}

// featureContentModules returns the module directories of the modules
// submodule, which the job must have checked out.
func featureContentModules(t *testing.T) (root string, names []string) {
	t.Helper()
	script, err := findRepoRel("modules/build.sh")
	if err != nil {
		t.Fatalf("modules submodule missing: run `git submodule update --init modules`: %v", err)
	}
	root = filepath.Dir(script)
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if _, err := os.Stat(filepath.Join(root, e.Name(), "module.yaml")); err == nil {
			names = append(names, e.Name())
		}
	}
	if len(names) < 35 {
		t.Fatalf("%d module directories in %s, want at least 35", len(names), root)
	}
	return root, names
}

func TestFeatureContent_GpModuleCLI(t *testing.T) {
	t.Parallel()
	source, err := findRepoRel("gp-module/cmd/gp-module/main.go")
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	bin := filepath.Join(work, "gp-module")
	if out, errOut, code := featureContentRun(t, filepath.Dir(source), nil, "go", "build", "-o", bin, "."); code != 0 {
		t.Fatalf("build gp-module: %s %s", out, errOut)
	}
	run := func(t *testing.T, args ...string) (string, string, int) {
		t.Helper()
		return featureContentRun(t, work, nil, bin, args...)
	}
	dir := filepath.Join(work, "e2e-content-cli")

	t.Run("init generates a module directory for an archetype", func(t *testing.T) {
		if out, errOut, code := run(t, "init", "e2e-content-cli", "--archetype", "java", "--output-dir", dir, "-y"); code != 0 {
			t.Fatalf("init exit %d: %s %s", code, out, errOut)
		}
		for _, name := range []string{"module.yaml", "template.yaml", "README.md"} {
			if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
				t.Errorf("init wrote no %s: %v", name, err)
			}
		}
		tmpl, err := os.ReadFile(filepath.Join(dir, "template.yaml"))
		if err != nil || !strings.Contains(string(tmpl), "autoFromMemoryLimit") {
			t.Errorf("java archetype template has no heap sizing: %v", err)
		}
	})

	type report struct {
		Clean      bool `json:"clean"`
		ErrorCount int  `json:"errorCount"`
		Modules    []struct {
			Name     string            `json:"name"`
			Findings []json.RawMessage `json:"findings"`
		} `json:"modules"`
	}
	validateJSON := func(t *testing.T, target string) (report, int) {
		t.Helper()
		out, errOut, code := run(t, "validate", target, "--json")
		var r report
		if err := json.Unmarshal([]byte(out), &r); err != nil {
			t.Fatalf("validate --json: %v\n%s\n%s", err, out, errOut)
		}
		return r, code
	}

	t.Run("validate --json reports a clean and a broken module", func(t *testing.T) {
		r, code := validateJSON(t, dir)
		if code != 0 || !r.Clean || r.ErrorCount != 0 || len(r.Modules) != 1 || r.Modules[0].Name != "e2e-content-cli" {
			t.Fatalf("clean module: exit=%d report=%+v", code, r)
		}
		broken := filepath.Join(work, "e2e-content-broken")
		if out, errOut, code := run(t, "init", "e2e-content-broken", "--output-dir", broken, "-y"); code != 0 {
			t.Fatalf("init exit %d: %s %s", code, out, errOut)
		}
		if err := os.WriteFile(filepath.Join(broken, "template.yaml"), []byte("kind: GameTemplate\nspec: {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		r, code = validateJSON(t, broken)
		if code != 1 || r.Clean || r.ErrorCount == 0 || len(r.Modules) != 1 || len(r.Modules[0].Findings) == 0 {
			t.Fatalf("broken module: exit=%d report=%+v", code, r)
		}
	})

	t.Run("preview applies a memory limit and user configuration", func(t *testing.T) {
		preview := func(args ...string) (computed, env map[string]string) {
			out, errOut, code := run(t, append([]string{"preview", dir, "--json"}, args...)...)
			var r struct {
				ComputedConfig map[string]string `json:"computedConfig"`
				EffectiveEnv   map[string]string `json:"effectiveEnv"`
			}
			if err := json.Unmarshal([]byte(out), &r); err != nil || code != 0 {
				t.Fatalf("preview %v exit %d: %v\n%s\n%s", args, code, err, out, errOut)
			}
			return r.ComputedConfig, r.EffectiveEnv
		}
		// The java preset gives the heap 75% of the memory limit.
		if computed, env := preview("--memory", "8Gi"); computed["MAX_MEMORY"] != "6144M" || env["MAX_MEMORY"] != "6144M" {
			t.Errorf("8Gi: computed=%v env=%v, want MAX_MEMORY 6144M", computed, env)
		}
		computed, env := preview("--memory", "8Gi", "--config", "MAX_MEMORY=1G", "--config", "RCON_PASSWORD=hunter2")
		if env["MAX_MEMORY"] != "1G" {
			t.Errorf("user override: MAX_MEMORY=%q want 1G", env["MAX_MEMORY"])
		}
		if computed["RCON_PASSWORD"] != "******" || strings.Contains(env["RCON_PASSWORD"], "hunter2") {
			t.Errorf("preview shows the password: computed=%q env=%q", computed["RCON_PASSWORD"], env["RCON_PASSWORD"])
		}
	})

	t.Run("package builds a tar.gz and applies size limits", func(t *testing.T) {
		for _, tc := range []struct {
			args    []string
			warning bool
		}{
			{nil, false},
			{[]string{"--max-bundle-size", "10"}, true},
		} {
			archive := filepath.Join(work, fmt.Sprintf("bundle-%t.tar.gz", tc.warning))
			out, errOut, code := run(t, append([]string{"package", dir, "--output", archive}, tc.args...)...)
			if code != 0 {
				t.Fatalf("package exit %d: %s %s", code, out, errOut)
			}
			if got := strings.Contains(errOut, "exceeds recommended"); got != tc.warning {
				t.Errorf("package %v: size warning=%v want %v: %s", tc.args, got, tc.warning, errOut)
			}
			list, errOut, code := featureContentRun(t, work, nil, "tar", "tzf", archive)
			if code != 0 || !strings.Contains(list, "module.yaml") || !strings.Contains(list, "template.yaml") {
				t.Errorf("archive content (exit %d): %s %s", code, list, errOut)
			}
		}
	})
}

// TestFeatureContent_PublishSignedBundle publishes a real module with
// modules/build.sh and installs it through a verifying source.
func TestFeatureContent_PublishSignedBundle(t *testing.T) {
	t.Parallel()
	root, _ := featureContentModules(t)
	for _, tool := range []string{"oras", "cosign"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatalf("%s is not installed on the test runner: %v", tool, err)
		}
	}
	envInstance.ApplyYAML(t, "oci-registry.yaml")
	featureContentDeploymentReady(t, "gameplane-test-registry")
	port, stop := envInstance.PortForward(t, "gameplane-system", "svc/gameplane-test-registry", 5000)
	t.Cleanup(stop)

	keys := t.TempDir()
	password := []string{"COSIGN_PASSWORD=e2e-content"}
	if out, errOut, code := featureContentRun(t, keys, password, "cosign", "generate-key-pair"); code != 0 {
		t.Fatalf("generate-key-pair: %s %s", out, errOut)
	}
	private, err := os.ReadFile(filepath.Join(keys, "cosign.key"))
	if err != nil {
		t.Fatal(err)
	}
	public, err := os.ReadFile(filepath.Join(keys, "cosign.pub"))
	if err != nil {
		t.Fatal(err)
	}
	featureContentSecret(t, "gameplane-system", &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "e2e-content-publish-key"},
		Data:       map[string][]byte{"cosign.pub": public},
	})
	const module = "terraria"
	out, errOut, code := featureContentRun(t, root, append(password, "COSIGN_PRIVATE_KEY="+string(private)),
		"bash", "build.sh", "push", "--registry", fmt.Sprintf("127.0.0.1:%d", port), "--name", module, "--plain-http", "--sign")
	if code != 0 {
		t.Fatalf("build.sh push exit %d:\n%s\n%s", code, out, errOut)
	}

	t.Run("the published bundle is indexed verified and installed", func(t *testing.T) {
		const source, cr = "e2e-content-published", "e2e-content-published-terraria"
		featureContentSource(t, source, map[string]any{
			"type": "oci",
			"oci": map[string]any{
				"url":      "gameplane-test-registry.gameplane-system.svc:5000",
				"insecure": true,
				"modules":  []any{map[string]any{"name": module}},
			},
			"verify": map[string]any{"key": map[string]any{"name": "e2e-content-publish-key"}},
		})
		featureContentIndexed(t, source, module)
		mod := featureContentInstall(t, cr, source, module, "")
		if policy, _, _ := unstructured.NestedString(mod.Object, "status", "verifyPolicy"); policy != "keyed" {
			t.Errorf("status.verifyPolicy=%q, want keyed", policy)
		}
		verified, _, _ := unstructured.NestedString(mod.Object, "status", "verifiedDigest")
		if verified == "" || !strings.Contains(out, verified) {
			t.Errorf("verifiedDigest %q is not the digest build.sh pushed:\n%s", verified, out)
		}
	})
}

// featureContentSchema loads an editor schema. The validator knows OpenAPI,
// which writes draft-07's const as a one-value enum.
func featureContentSchema(t *testing.T, path string) *validate.SchemaValidator {
	t.Helper()
	raw, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	var walk func(any)
	walk = func(node any) {
		switch n := node.(type) {
		case map[string]any:
			if c, ok := n["const"]; ok {
				n["enum"] = []any{c}
				delete(n, "const")
			}
			for _, child := range n {
				walk(child)
			}
		case []any:
			for _, child := range n {
				walk(child)
			}
		}
	}
	walk(doc)
	rewritten, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	var schema spec.Schema
	if err := json.Unmarshal(rewritten, &schema); err != nil {
		t.Fatalf("parse schema %s: %v", path, err)
	}
	return validate.NewSchemaValidator(&schema, nil, "", strfmt.Default)
}

func featureContentYAML(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	return doc
}

func TestFeatureContent_EditorSchemas(t *testing.T) {
	t.Parallel()
	root, names := featureContentModules(t)
	schemas := map[string]string{"module.yaml": "module.schema.json", "template.yaml": "gametemplate.schema.json"}
	check := func(t *testing.T, file string, docs map[string]map[string]any) {
		t.Helper()
		schema := featureContentSchema(t, filepath.Join(root, ".schema", schemas[file]))
		for name, doc := range docs {
			if res := schema.Validate(doc); !res.IsValid() {
				t.Errorf("%s/%s: %v", name, file, res.Errors)
			}
			doc["apiVersion"] = "wrong/v0"
			if schema.Validate(doc).IsValid() {
				t.Errorf("%s accepts a wrong apiVersion: the check proves nothing", schemas[file])
			}
		}
	}

	t.Run("every official module.yaml validates against its schema", func(t *testing.T) {
		docs := map[string]map[string]any{}
		for _, name := range names {
			docs[name] = featureContentYAML(t, filepath.Join(root, name, "module.yaml"))
		}
		check(t, "module.yaml", docs)
	})

	t.Run("every official file names its schema for the editor", func(t *testing.T) {
		for _, name := range names {
			for file, schema := range schemas {
				raw, err := os.ReadFile(filepath.Join(root, name, file))
				if err != nil || !strings.Contains(string(raw), "$schema=../.schema/"+schema) {
					t.Errorf("%s/%s has no editor modeline for %s: %v", name, file, schema, err)
				}
			}
		}
	})

	t.Run("scaffolded templates validate against the schema", func(t *testing.T) {
		templates := map[string]map[string]any{}
		for _, archetype := range []string{"generic", "java", "steamcmd"} {
			generated, err := scaffold.GenerateFiles(scaffold.Options{Name: "e2e-" + archetype, Archetype: archetype})
			if err != nil {
				t.Fatalf("scaffold %s: %v", archetype, err)
			}
			var doc map[string]any
			if err := yaml.Unmarshal([]byte(generated.TemplateYAML), &doc); err != nil {
				t.Fatalf("decode scaffolded %s: %v", archetype, err)
			}
			templates[archetype] = doc
		}
		check(t, "template.yaml", templates)
	})

	t.Run("the generated template schema is current", func(t *testing.T) {
		// The generator writes next to itself, so run a copy.
		work := t.TempDir()
		for _, rel := range []string{
			"hack/gen-module-schema.py",
			"charts/gameplane/charts/gameplane-crds/crds/gameplane.local_gametemplates.yaml",
		} {
			path, err := findRepoRel(rel)
			if err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Clean(path))
			if err != nil {
				t.Fatal(err)
			}
			dst := filepath.Join(work, rel)
			if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(dst, data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.MkdirAll(filepath.Join(work, "modules", ".schema"), 0o750); err != nil {
			t.Fatal(err)
		}
		if out, errOut, code := featureContentRun(t, work, nil, "python3", "hack/gen-module-schema.py"); code != 0 {
			t.Fatalf("gen-module-schema.py: %s %s", out, errOut)
		}
		generated, err := os.ReadFile(filepath.Join(work, "modules", ".schema", "gametemplate.schema.json"))
		if err != nil {
			t.Fatal(err)
		}
		committed, err := os.ReadFile(filepath.Join(root, ".schema", "gametemplate.schema.json"))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(generated, committed) {
			t.Error("modules/.schema/gametemplate.schema.json is stale: run `make module-schema`")
		}
	})
}

func TestFeatureContent_ModuleSpecs(t *testing.T) {
	t.Parallel()
	root, names := featureContentModules(t)
	t.Run("every official module carries a specs.md", func(t *testing.T) {
		for _, name := range names {
			raw, err := os.ReadFile(filepath.Join(root, name, "specs.md"))
			if err != nil || len(strings.TrimSpace(string(raw))) == 0 {
				t.Errorf("modules/%s/specs.md missing or empty: %v", name, err)
			}
		}
	})
}
