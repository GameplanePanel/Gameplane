package controller

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"text/template"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"

	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// configHashAnnotation is stamped on the pod template whenever the
// GameServer materializes config requiring an immediate rollout.
const configHashAnnotation = "gameplane.local/config-hash"

// materializedConfig is the result of resolving GameServer.spec.config
// against the referenced template's configSchema.
type materializedConfig struct {
	// env holds the config-derived env vars for the game container, in
	// schema order. Precedence: template env < env < GameServer.spec.env.
	// Password fields appear as SecretKeyRef entries into secretData's
	// Secret rather than carrying the value inline.
	env []corev1.EnvVar
	// secretData holds password and deferred environment values for the
	// per-server `<gs>-config` Secret, keyed by field name. Pod specs
	// are readable by anyone with pod read access, so secrets must
	// never appear there as plain env values.
	secretData map[string][]byte
	// Retain the owned Secret even while all its deferred keys are unset.
	hasDeferredEnv bool
	// files holds the rendered configFiles in declaration order. They
	// live in the per-server `<gs>-files` Secret — always a Secret,
	// never a ConfigMap, because any template may embed password-type
	// values.
	files []renderedConfigFile
	// hash fingerprints immediate values (including secret ones)
	// for configHashAnnotation, so Secret-only changes still roll the
	// StatefulSet. Empty when no config materialized.
	hash string
}

// renderedConfigFile is one configFiles entry after template execution.
type renderedConfigFile struct {
	// key is the Secret data key ("file-<i>", by declaration order).
	key string
	// path is the destination, relative to the data volume mountPath.
	path    string
	content []byte
}

// configSecretName returns the per-GameServer Secret holding
// password-type config values, referenced from the game container via
// SecretKeyRef. Owned by the GameServer so it's GC'd on delete.
func configSecretName(gs *gameplanev1alpha1.GameServer) string {
	return gs.Name + "-config"
}

// filesSecretName returns the per-GameServer Secret holding rendered
// configFiles, mounted into the config-init container. Owned by the
// GameServer so it's GC'd on delete.
func filesSecretName(gs *gameplanev1alpha1.GameServer) string {
	return gs.Name + "-files"
}

// materializeConfig validates spec.config against the template's
// configSchema and resolves it into container env vars and rendered
// configFiles (target=file values feed only the latter). Defaults are
// applied for absent keys (keeping `kubectl apply` behavior identical
// to the wizard, which pre-fills them); empty optional values are
// skipped entirely so games treat them as unset. Any violation is an
// error — the caller fails the GameServer rather than silently
// dropping user intent.
func materializeConfig(
	gs *gameplanev1alpha1.GameServer, tmpl *gameplanev1alpha1.GameTemplate,
) (*materializedConfig, error) {
	schema := tmpl.Spec.ConfigSchema
	known := make(map[string]bool, len(schema))
	names := make([]string, 0, len(schema))
	for _, f := range schema {
		known[f.Name] = true
		names = append(names, f.Name)
	}
	var unknown []string
	for k := range gs.Spec.Config {
		if !known[k] {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return nil, fmt.Errorf("unknown config keys %s: template %q accepts [%s]",
			strings.Join(unknown, ", "), tmpl.Name, strings.Join(names, ", "))
	}
	if err := checkEnvNameCollisions(schema); err != nil {
		return nil, err
	}
	_, credentials, valid := credentialAliases(tmpl)
	if !valid && len(schema) != 0 {
		return nil, fmt.Errorf("invalid credential aliases for template %q", tmpl.Name)
	}

	mc := &materializedConfig{}
	var hashParts []string
	// values feeds configFiles templates: every schema field is
	// present ("" when unset) so `{{ if .Values.X }}` guards work
	// while missingkey=error still catches typos.
	values := make(map[string]string, len(schema))
	fileFieldSet := false
	for _, f := range schema {
		values[f.Name] = ""
		// The agent reads <gs>-rcon live, so a deferred RCON password would leave
		// the game on the old one: roll the Pod for it instead (f is a copy).
		if rc := resolveRCON(gs, tmpl); f.Target != "file" && !rc.external && rc.passwordEnv != "" && rc.passwordEnv == configEnvName(f) {
			f.ApplyOnRestart = false
		}
		if f.ApplyOnRestart {
			if f.Target == "file" {
				return nil, fmt.Errorf("config field %q: applyOnRestart requires an environment field", f.Name)
			}
			if problems := validation.IsConfigMapKey(f.Name); len(problems) > 0 {
				return nil, fmt.Errorf("config field %q: applyOnRestart requires a valid Secret key: %s", f.Name, strings.Join(problems, "; "))
			}
			mc.hasDeferredEnv = true
			// Keep the same reference when an optional value is added or
			// cleared. A missing Secret/key leaves that variable unset.
			optional := true
			mc.env = append(mc.env, corev1.EnvVar{Name: configEnvName(f), ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: configSecretName(gs)},
					Key:                  f.Name, Optional: &optional,
				},
			}})
		}
		val, set := gs.Spec.Config[f.Name]
		if !set {
			val = f.Default
		}
		if val == "" && f.AutoFromMemoryLimit != nil {
			val = autoMemoryValue(gs, tmpl, f.AutoFromMemoryLimit.Percent)
		}
		if val == "" {
			if f.Required {
				return nil, fmt.Errorf("required config field %q has no value and no default", f.Name)
			}
			// Unset optional field: no env var at all, so the game
			// falls back to its own default instead of seeing "".
			continue
		}
		// Type/Target carry kubebuilder defaults ("string"/"env") that
		// only the API server applies, so treat "" as the default here.
		switch f.Type {
		case "int":
			intVal, err := strconv.ParseInt(val, 10, 64)
			if err != nil {
				return nil, fmt.Errorf("config field %q is not an integer", f.Name)
			}
			// Check numeric bounds on int fields.
			if f.Min != nil && intVal < *f.Min {
				return nil, fmt.Errorf("config field %q must be at least %d", f.Name, *f.Min)
			}
			if f.Max != nil && intVal > *f.Max {
				return nil, fmt.Errorf("config field %q must be at most %d", f.Name, *f.Max)
			}
		case "bool":
			if _, err := strconv.ParseBool(val); err != nil {
				return nil, fmt.Errorf("config field %q is not a boolean", f.Name)
			}
		case "enum":
			if !slices.Contains(f.Enum, val) {
				return nil, fmt.Errorf("config field %q is not one of the permitted choices", f.Name)
			}
		}
		// Check string length bounds on string and password fields.
		if f.Type == "string" || f.Type == "password" {
			strlen := len(val)
			if f.MinLength != nil && strlen < int(*f.MinLength) {
				return nil, fmt.Errorf("config field %q must be at least %d bytes", f.Name, *f.MinLength)
			}
			if f.MaxLength != nil && strlen > int(*f.MaxLength) {
				return nil, fmt.Errorf("config field %q must be at most %d bytes", f.Name, *f.MaxLength)
			}
		}
		values[f.Name] = val
		if f.ApplyOnRestart {
			if mc.secretData == nil {
				mc.secretData = map[string][]byte{}
			}
			mc.secretData[f.Name] = []byte(val)
			continue
		}
		hashParts = append(hashParts, f.Name+"="+val)
		if f.EnvName != "" && f.Target != "file" {
			// Only renamed fields add a part, so templates without
			// envName keep their existing hash (no restarts on upgrade).
			hashParts = append(hashParts, "env:"+f.Name+"="+f.EnvName)
		}
		if f.Target == "file" {
			// File-target values exist only inside rendered
			// configFiles — no env var, and password values reach
			// the pod via the `<gs>-files` Secret instead of
			// `<gs>-config`.
			fileFieldSet = true
			continue
		}
		if credentials[f.Name] {
			if problems := validation.IsConfigMapKey(f.Name); len(problems) > 0 {
				return nil, fmt.Errorf("config field %q requires a valid Secret key", f.Name)
			}
			if mc.secretData == nil {
				mc.secretData = map[string][]byte{}
			}
			mc.secretData[f.Name] = []byte(val)
			mc.env = append(mc.env, corev1.EnvVar{
				Name: configEnvName(f),
				ValueFrom: &corev1.EnvVarSource{
					SecretKeyRef: &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{Name: configSecretName(gs)},
						Key:                  f.Name,
					},
				},
			})
		} else {
			mc.env = append(mc.env, corev1.EnvVar{Name: configEnvName(f), Value: val})
		}
	}
	if fileFieldSet && len(tmpl.Spec.ConfigFiles) == 0 {
		return nil, fmt.Errorf("config fields target a file but template %q declares no configFiles", tmpl.Name)
	}
	files, err := renderConfigFiles(gs, tmpl, values)
	if err != nil {
		return nil, err
	}
	mc.files = files
	for i, f := range files {
		content := string(f.content)
		if mc.hasDeferredEnv {
			// File templates can interpolate deferred fields. Immediate
			// values already participate in the hash above; fingerprint the
			// recipe so edits to a deferred input alone do not roll the Pod.
			content = tmpl.Spec.ConfigFiles[i].Template
		}
		hashParts = append(hashParts, "file:"+f.path+"="+content)
	}
	if len(hashParts) > 0 {
		sum := sha256.Sum256([]byte(strings.Join(hashParts, "\n")))
		mc.hash = hex.EncodeToString(sum[:])
	}
	return mc, nil
}

// configEnvName is the env var a Target "env" config field is exported as:
// EnvName when the template sets it, otherwise the field Name.
func configEnvName(f gameplanev1alpha1.ConfigField) string {
	if f.EnvName != "" {
		return f.EnvName
	}
	return f.Name
}

// checkEnvNameCollisions refuses a schema where an envName makes two
// env-target fields export the same env var, which would let one value
// silently override the other. Schemas without envName are unaffected.
func checkEnvNameCollisions(schema []gameplanev1alpha1.ConfigField) error {
	owner := make(map[string]string, len(schema))
	renamed := make(map[string]bool)
	for _, f := range schema {
		if f.Target == "file" {
			continue
		}
		env := configEnvName(f)
		if f.EnvName != "" {
			renamed[env] = true
		}
		if prev, ok := owner[env]; ok && renamed[env] {
			return fmt.Errorf("config fields %q and %q both export env var %q", prev, f.Name, env)
		}
		owner[env] = f.Name
	}
	return nil
}

// autoMemoryValue renders percent% of the game container's effective
// memory limit as whole mebibytes ("6144M"), or "" when the resolved
// resources declare no memory limit — the field then stays unset and the
// game keeps its own default, matching an unset optional field.
func autoMemoryValue(
	gs *gameplanev1alpha1.GameServer, tmpl *gameplanev1alpha1.GameTemplate, percent int32,
) string {
	res := effectiveResources(gs, tmpl)
	mem := res.Limits.Memory()
	if mem == nil || mem.IsZero() {
		return ""
	}
	mib := mem.Value() * int64(percent) / 100 / (1 << 20)
	if mib <= 0 {
		return ""
	}
	return strconv.FormatInt(mib, 10) + "M"
}

// renderConfigFiles executes every spec.configFiles template against
// the resolved config values. All failures are errors — a bad path or
// template fails the GameServer rather than materializing a pod that
// silently misses a config file.
func renderConfigFiles(
	gs *gameplanev1alpha1.GameServer, tmpl *gameplanev1alpha1.GameTemplate, values map[string]string,
) ([]renderedConfigFile, error) {
	data := struct {
		Values map[string]string
		Server struct{ Name, Namespace string }
	}{Values: values}
	data.Server.Name = gs.Name
	data.Server.Namespace = gs.Namespace

	var files []renderedConfigFile
	seen := make(map[string]bool, len(tmpl.Spec.ConfigFiles))
	for i, cf := range tmpl.Spec.ConfigFiles {
		if err := validateConfigFilePath(cf.Path); err != nil {
			return nil, fmt.Errorf("configFiles[%d]: %w", i, err)
		}
		if seen[cf.Path] {
			return nil, fmt.Errorf("configFiles[%d]: duplicate path %q", i, cf.Path)
		}
		seen[cf.Path] = true
		t, err := template.New(cf.Path).Option("missingkey=error").Parse(cf.Template)
		if err != nil {
			return nil, fmt.Errorf("configFiles[%d] %q: cannot parse template", i, cf.Path)
		}
		var buf bytes.Buffer
		if err := t.Execute(&buf, data); err != nil {
			// Execution errors can contain an argument supplied by .Values.
			return nil, fmt.Errorf("configFiles[%d] %q: cannot render template", i, cf.Path)
		}
		files = append(files, renderedConfigFile{
			key:     fmt.Sprintf("file-%d", i),
			path:    cf.Path,
			content: buf.Bytes(),
		})
	}
	return files, nil
}

// validateConfigFilePath enforces that a configFiles path stays inside
// the data volume: relative, clean, and free of ".." segments. The CRD
// carries a matching CEL rule; this re-check keeps the operator
// authoritative and attributes errors to the GameServer.
func validateConfigFilePath(p string) error {
	switch {
	case p == "" || p == ".":
		return fmt.Errorf("path %q is empty", p)
	case strings.HasPrefix(p, "/"):
		return fmt.Errorf("path %q is absolute; paths are relative to the data mount", p)
	case strings.Contains(p, ".."):
		return fmt.Errorf("path %q must not contain '..'", p)
	case path.Clean(p) != p:
		return fmt.Errorf("path %q is not clean (use %q)", p, path.Clean(p))
	}
	return nil
}

// reconcileConfigSecret keeps the per-server `<gs>-config` Secret in
// step with password and deferred environment values.
func (r *GameServerReconciler) reconcileConfigSecret(
	ctx context.Context, gs *gameplanev1alpha1.GameServer, mc *materializedConfig,
) error {
	sec := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: configSecretName(gs), Namespace: gs.Namespace},
	}
	if len(mc.secretData) == 0 && !mc.hasDeferredEnv {
		return r.deleteIfControlledBy(ctx, gs, sec)
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, sec, func() error {
		if !r.generatedSecretAllowed(gs, sec) {
			return errCredentialPurpose
		}
		sec.Type = corev1.SecretTypeOpaque
		sec.Data = mc.secretData
		return controllerutil.SetControllerReference(gs, sec, r.Scheme)
	})
	if err != nil {
		return fmt.Errorf("reconcile config Secret %s/%s: %w", gs.Namespace, sec.Name, err)
	}
	return nil
}

// reconcileFilesSecret keeps the per-server `<gs>-files` Secret in step
// with the rendered configFiles, deleting it outright when the template
// declares none (same lifecycle as the config Secret above).
func (r *GameServerReconciler) reconcileFilesSecret(
	ctx context.Context, gs *gameplanev1alpha1.GameServer, mc *materializedConfig,
) error {
	sec := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: filesSecretName(gs), Namespace: gs.Namespace},
	}
	if len(mc.files) == 0 {
		return r.deleteIfControlledBy(ctx, gs, sec)
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, sec, func() error {
		if !r.generatedSecretAllowed(gs, sec) {
			return errCredentialPurpose
		}
		sec.Type = corev1.SecretTypeOpaque
		sec.Data = make(map[string][]byte, len(mc.files))
		for _, f := range mc.files {
			sec.Data[f.key] = f.content
		}
		return controllerutil.SetControllerReference(gs, sec, r.Scheme)
	})
	if err != nil {
		return fmt.Errorf("reconcile files Secret %s/%s: %w", gs.Namespace, sec.Name, err)
	}
	return nil
}
