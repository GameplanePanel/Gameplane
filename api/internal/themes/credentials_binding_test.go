package themes

import (
	"context"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// bindTestSecret is a token Secret carrying annotations.
func bindTestSecret(name string, annotations map[string]string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: name, Annotations: annotations},
		Data:       map[string][]byte{"token": []byte("tok")},
	}
}

// TestSourceCredentialNeedsURLAnnotation covers the rule that keeps a user with
// themes:manage from sending any Secret of the credentials namespace to a host
// of their choice: a git or http credential is only used when the Secret itself
// names the exact URL of the source.
func TestSourceCredentialNeedsURLAnnotation(t *testing.T) {
	const (
		gitURL  = "https://git.example/org/themes.git"
		httpURL = "https://files.example/themes.tar.gz"
	)
	svc := credTestService(t,
		bindTestSecret("unbound", nil),
		bindTestSecret("for-git", map[string]string{gitSourceURLAnnotation: gitURL}),
		bindTestSecret("for-http", map[string]string{httpSourceURLAnnotation: httpURL}),
		bindTestSecret("empty-annotation", map[string]string{httpSourceURLAnnotation: "", gitSourceURLAnnotation: ""}),
	)
	git := func(url string) sourceSpec { return sourceSpec{Git: &gitSpec{URL: url}} }
	web := func(url string) sourceSpec { return sourceSpec{HTTP: &httpSpec{URL: url}} }
	cases := []struct {
		name, typ, ref string
		sp             sourceSpec
		wantAnnotation string // "" means the credential is returned
	}{
		{"git bound to this url", "git", "for-git", git(gitURL), ""},
		{"http bound to this url", "http", "for-http", web(httpURL), ""},
		{"http secret without annotation", "http", "unbound", web("https://evil.example/x.tar.gz"), httpSourceURLAnnotation},
		{"git secret without annotation", "git", "unbound", git("https://evil.example/x.git"), gitSourceURLAnnotation},
		{"http secret bound to another url", "http", "for-http", web("https://evil.example/x.tar.gz"), httpSourceURLAnnotation},
		{"git secret bound to another url", "git", "for-git", git("https://evil.example/x.git"), gitSourceURLAnnotation},
		{"url differs by a suffix", "git", "for-git", git(strings.TrimSuffix(gitURL, ".git")), gitSourceURLAnnotation},
		{"url differs by case", "http", "for-http", web(strings.ToUpper(httpURL)), httpSourceURLAnnotation},
		{"git annotation does not allow http", "http", "for-git", web(gitURL), httpSourceURLAnnotation},
		{"http annotation does not allow git", "git", "for-http", git(httpURL), gitSourceURLAnnotation},
		{"empty annotation and empty url", "http", "empty-annotation", web(""), httpSourceURLAnnotation},
		{"empty annotation and missing settings", "git", "empty-annotation", sourceSpec{}, gitSourceURLAnnotation},
	}
	ctx := context.Background()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			data, err := svc.sourceCredential(ctx, credTestSource(c.typ, c.ref), c.sp)
			if c.wantAnnotation == "" {
				if err != nil || string(data["token"]) != "tok" {
					t.Fatalf("credential = %v, %v; want the Secret's token", data, err)
				}
				return
			}
			if data != nil {
				t.Fatalf("a Secret not bound to the source URL was returned")
			}
			if err == nil || !strings.Contains(err.Error(), c.wantAnnotation) || !strings.Contains(err.Error(), c.ref) {
				t.Fatalf("err = %v, want it to name Secret %s and annotation %s", err, c.ref, c.wantAnnotation)
			}
			if strings.Contains(err.Error(), "tok") {
				t.Fatalf("error carries the credential value: %v", err)
			}
		})
	}
}

// TestSourceCredentialOtherCases covers what the URL rule leaves alone: a source
// without a Secret, an oci docker config (bound to its registries by its own
// content) and the errors of readCredential.
func TestSourceCredentialOtherCases(t *testing.T) {
	svc := credTestService(t,
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: "pull"},
			Data:       map[string][]byte{corev1.DockerConfigJsonKey: []byte(`{"auths":{"registry.test":{"username":"u","password":"p"}}}`)},
		},
	)
	ctx := context.Background()
	if data, err := svc.sourceCredential(ctx, credTestSource("git", ""), sourceSpec{Git: &gitSpec{URL: "https://git.example/x.git"}}); data != nil || err != nil {
		t.Fatalf("source without a Secret: %v, %v; want nil, nil", data, err)
	}
	data, err := svc.sourceCredential(ctx, credTestSource("oci", "pull"), sourceSpec{OCI: &ociSpec{URL: "registry.test/themes"}})
	if err != nil || len(data[corev1.DockerConfigJsonKey]) == 0 {
		t.Fatalf("oci credential = %v, %v; want the docker config", data, err)
	}
	if _, err := svc.sourceCredential(ctx, credTestSource("http", "missing"), sourceSpec{HTTP: &httpSpec{URL: "https://files.example/x"}}); err == nil {
		t.Fatalf("a missing Secret gave a credential")
	}
}
