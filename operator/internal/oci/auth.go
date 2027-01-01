// Package oci holds the operator's Secret-based registry credentials for the
// OCI client in bundlefetch/oci.
package oci

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"oras.land/oras-go/v2/registry/remote/auth"

	bfoci "github.com/GameplanePanel/gameplane/bundlefetch/oci"
	"github.com/GameplanePanel/gameplane/operator/internal/secretscope"
)

// dockerConfigJSON is the subset of dockerconfigjson Secret payload we
// read. Mirrors what kubelet uses for image pull.
type dockerConfigJSON struct {
	Auths map[string]dockerAuthEntry `json:"auths"`
}

type dockerAuthEntry struct {
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	Auth     string `json:"auth,omitempty"` // base64("user:pass")
	Token    string `json:"identitytoken,omitempty"`
}

// CredentialFunc is bundlefetch's credential resolver: it returns the oras-go
// credential for one registry hostname (e.g. "ghcr.io"), looked up against the
// secret's auth map.
type CredentialFunc = bfoci.CredentialFunc

// CredentialFromSecret resolves dockerconfigjson credentials for one
// registry. ns/name addresses a Secret in the cluster; cli is the
// controller-runtime client. When secretRef is nil, returns
// auth.EmptyCredential (anonymous).
func CredentialFromSecret(ctx context.Context, cli client.Client, ns string, secretRef *corev1.LocalObjectReference) (CredentialFunc, error) {
	if secretRef == nil || secretRef.Name == "" {
		return func(context.Context, string) (auth.Credential, error) {
			return auth.EmptyCredential, nil
		}, nil
	}
	sec, err := secretscope.ReadModuleSecret(ctx, cli, ns, secretRef.Name)
	if err != nil {
		return nil, fmt.Errorf("get pull secret %s/%s: %w", ns, secretRef.Name, err)
	}
	raw, ok := sec.Data[corev1.DockerConfigJsonKey]
	if !ok {
		return nil, fmt.Errorf("secret %s/%s has no %q key", ns, secretRef.Name, corev1.DockerConfigJsonKey)
	}
	var cfg dockerConfigJSON
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("parse dockerconfigjson in %s/%s: %w", ns, secretRef.Name, err)
	}
	return func(_ context.Context, registry string) (auth.Credential, error) {
		entry, ok := lookupAuth(cfg.Auths, registry)
		if !ok {
			return auth.EmptyCredential, nil
		}
		cred := auth.Credential{
			Username:     entry.Username,
			Password:     entry.Password,
			RefreshToken: entry.Token,
		}
		if entry.Auth != "" && (cred.Username == "" || cred.Password == "") {
			u, p, err := parseBasicAuth(entry.Auth)
			if err != nil {
				return auth.EmptyCredential, fmt.Errorf("decode auth for %s: %w", registry, err)
			}
			cred.Username, cred.Password = u, p
		}
		return cred, nil
	}, nil
}

// registryKey drops the scheme and path of an auths key or dial host, folds its
// case, and maps the Docker Hub hosts to docker.io, so "https://index.docker.io/v1/"
// and "registry-1.docker.io" match the same registry.
func registryKey(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if _, rest, ok := strings.Cut(s, "://"); ok {
		s = rest
	}
	host, _, _ := strings.Cut(s, "/")
	if host == "index.docker.io" || host == "registry-1.docker.io" {
		return "docker.io"
	}
	return host
}

// lookupAuth finds the auths entry for a registry host. When several keys name
// the same registry, the lexically first key wins so the choice is deterministic.
func lookupAuth(auths map[string]dockerAuthEntry, registry string) (dockerAuthEntry, bool) {
	if e, ok := auths[registry]; ok {
		return e, true
	}
	want := registryKey(registry)
	for _, k := range slices.Sorted(maps.Keys(auths)) {
		if registryKey(k) == want {
			return auths[k], true
		}
	}
	return dockerAuthEntry{}, false
}

func parseBasicAuth(b64 string) (user, pass string, err error) {
	dec, err := base64Decode(b64)
	if err != nil {
		return "", "", err
	}
	for i := 0; i < len(dec); i++ {
		if dec[i] == ':' {
			return string(dec[:i]), string(dec[i+1:]), nil
		}
	}
	return "", "", fmt.Errorf("missing ':' in basic-auth payload")
}
