package oci

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"time"

	"github.com/GameplanePanel/gameplane/netguard"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"golang.org/x/mod/semver"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/registry/remote"
	"oras.land/oras-go/v2/registry/remote/auth"
	"oras.land/oras-go/v2/registry/remote/retry"
)

// CredentialFunc returns the oras-go credential resolver to attach to a
// remote.Repository's Client. registry is the registry hostname (e.g.
// "ghcr.io"). Callers build it from whatever holds their credentials: the
// operator reads a Kubernetes Secret, the API reads its database.
type CredentialFunc = func(ctx context.Context, registry string) (auth.Credential, error)

// Client is a thin wrapper around oras-go that knows how to enumerate
// tags and pull Gameplane bundles.
type Client struct {
	credentials CredentialFunc
	insecure    bool
	httpClient  *http.Client
	// authCache keeps registry tokens between requests. Without it every request
	// is refused once and fetches a new token.
	authCache auth.Cache
	// artifactType is the manifest artifactType Pull accepts. Empty manifests
	// are always accepted. Defaults to ArtifactType (module bundles).
	artifactType string
	// maxLayerBytes caps the size of each non-locale layer Pull reads; zero
	// means no cap. The cap is checked against the manifest's declared size
	// before any byte is fetched.
	maxLayerBytes int64
	// maxTotalBytes caps the sum of the declared sizes of the layers Pull reads;
	// zero means no cap. It bounds the memory a manifest with many layers can
	// make the caller hold.
	maxTotalBytes int64
}

// WithMaxTotalBytes caps the total declared size of the layers Pull reads and
// returns c. A manifest whose layers would exceed the cap makes Pull fail
// before the next blob is read, so a hostile registry cannot force the caller
// to hold N layers of the per-layer cap each. Zero (the default) disables it.
func (c *Client) WithMaxTotalBytes(n int64) *Client {
	c.maxTotalBytes = n
	return c
}

// WithArtifactType sets the manifest artifactType that Pull accepts and returns
// c. Theme packages use their own artifact type; module bundles keep the
// default.
func (c *Client) WithArtifactType(artifactType string) *Client {
	c.artifactType = artifactType
	return c
}

// WithMaxLayerBytes caps the declared size of each non-locale layer Pull reads
// and returns c. A layer over the cap makes Pull fail before the blob is read,
// so a hostile registry cannot make the caller allocate arbitrary memory. Zero
// (the default) disables the cap.
func (c *Client) WithMaxLayerBytes(n int64) *Client {
	c.maxLayerBytes = n
	return c
}

// New constructs a Client. credentials may be nil — anonymous pulls are
// then attempted. Pass insecure=true to use plain HTTP — intended for
// local kind/k3d registries that aren't behind TLS at all. Real
// registries with self-signed TLS should mount the CA bundle into the
// operator pod's trust store; this client deliberately does not skip
// TLS verification.
func New(credentials CredentialFunc, insecure bool) *Client {
	c := &Client{
		credentials:  credentials,
		insecure:     insecure,
		artifactType: ArtifactType,
		authCache:    auth.NewCache(),
	}
	// Registry dials go through the same guard as the git and http module
	// sources: cloud-metadata, link-local and other reserved addresses are
	// refused at dial time, so a ModuleSource URL can't be aimed at them.
	// Local and in-cluster registries stay reachable.
	c.httpClient = &http.Client{Transport: retry.NewTransport(&http.Transport{
		DialContext: netguard.Dialer(30*time.Second, netguard.IsAllowed).DialContext,
	})}
	return c
}

// repo builds an authenticated *remote.Repository pointing at ref. ref
// must include the registry hostname and repository path; tag/digest is
// optional (caller passes those to subsequent calls).
func (c *Client) repo(ref string) (*remote.Repository, error) {
	r, err := remote.NewRepository(ref)
	if err != nil {
		return nil, fmt.Errorf("parse reference %q: %w", ref, err)
	}
	r.PlainHTTP = c.insecure
	authClient := &auth.Client{
		Client: c.httpClient,
		Cache:  c.authCache,
		Header: http.Header{"User-Agent": []string{"gameplane-operator/oci"}},
	}
	if c.credentials != nil {
		authClient.Credential = func(ctx context.Context, registry string) (auth.Credential, error) {
			return c.credentials(ctx, registry)
		}
	}
	r.Client = authClient
	return r, nil
}

// ListTags returns every tag under ref, semver-filtered and sorted in
// descending order. Non-semver tags (e.g. "latest", branch names) are
// dropped — modules are versioned, not pinned by mutable references.
func (c *Client) ListTags(ctx context.Context, ref string) ([]string, error) {
	r, err := c.repo(ref)
	if err != nil {
		return nil, err
	}
	var tags []string
	if err := r.Tags(ctx, "", func(page []string) error {
		tags = append(tags, page...)
		return nil
	}); err != nil {
		return nil, fmt.Errorf("list tags %q: %w", ref, err)
	}
	versions := make([]string, 0, len(tags))
	for _, t := range tags {
		if semver.IsValid("v" + t) {
			versions = append(versions, t)
		}
	}
	sort.Slice(versions, func(i, j int) bool {
		return semver.Compare("v"+versions[i], "v"+versions[j]) > 0
	})
	return versions, nil
}

// Resolve returns the manifest digest of ref:reference without downloading the
// artifact.
func (c *Client) Resolve(ctx context.Context, ref, reference string) (string, error) {
	r, err := c.repo(ref)
	if err != nil {
		return "", err
	}
	desc, err := r.Resolve(ctx, reference)
	if err != nil {
		return "", fmt.Errorf("resolve %s@%s: %w", ref, reference, err)
	}
	return desc.Digest.String(), nil
}

// Pull fetches the artifact at ref (which must include a tag or
// digest) and returns its manifest digest plus the layer blobs keyed
// by their title annotation. Untitled layers are skipped. Parsing the
// layers into a module bundle is the caller's job (modsrc.FromFiles).
//
// Every byte Pull returns is checked against a digest: the manifest
// body against the returned manifest digest, and each layer body
// against the digest the manifest lists for it. A signature check on
// the returned digest therefore covers all of the returned content.
func (c *Client) Pull(ctx context.Context, ref, reference string) (string, map[string][]byte, error) {
	r, err := c.repo(ref)
	if err != nil {
		return "", nil, err
	}
	manifestDesc, manifestRC, err := r.FetchReference(ctx, reference)
	if err != nil {
		return "", nil, fmt.Errorf("fetch %s@%s: %w", ref, reference, err)
	}
	defer func() { _ = manifestRC.Close() }()

	// content.ReadAll checks the body's size and digest against
	// manifestDesc, the descriptor whose digest Pull returns.
	manifestBytes, err := content.ReadAll(manifestRC, manifestDesc)
	if err != nil {
		return "", nil, fmt.Errorf("read manifest %s@%s: %w", ref, reference, err)
	}

	var manifest ocispec.Manifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		return "", nil, fmt.Errorf("parse manifest %s@%s: %w", ref, reference, err)
	}
	if manifest.ArtifactType != "" && manifest.ArtifactType != c.artifactType {
		return "", nil, fmt.Errorf("unexpected artifactType %q at %s@%s; want %q",
			manifest.ArtifactType, ref, reference, c.artifactType)
	}

	files := map[string][]byte{}
	// Locale layers are budgeted in title order so the languages that fit do
	// not depend on the manifest's layer order.
	layers := append([]ocispec.Descriptor(nil), manifest.Layers...)
	sort.SliceStable(layers, func(i, j int) bool {
		return layers[i].Annotations[AnnotationTitle] < layers[j].Annotations[AnnotationTitle]
	})
	var budget LocaleBudget
	// The per-title caps and MaxBundleSize describe module bundles. Other
	// artifact types (theme packages) define their own files and are bounded
	// by WithMaxLayerBytes and WithMaxTotalBytes instead.
	moduleBundle := c.artifactType == ArtifactType
	var total int64
	var totalBytes int64
	for _, layer := range layers {
		title := layer.Annotations[AnnotationTitle]
		if title == "" {
			continue
		}
		if _, isLocale := LocaleTag(title); isLocale {
			// A locale layer with another media type is ignored, not
			// trusted. One over the size bound, or one that would exceed the
			// bundle's total locale budget, is never read (memory cap); the
			// marker records its language so the reconciler can report it.
			if layer.MediaType != MediaTypeLocale {
				continue
			}
			if layer.Size > MaxLocaleLayerSize || !budget.Take(layer.Size) {
				files[title] = OversizedLocale
				continue
			}
		} else if moduleBundle {
			// Only the layers the module bundle format defines are read; each
			// is size-checked before any byte is fetched.
			limit, known := layerSizeLimit(title)
			if !known {
				continue
			}
			if title == LayerNameChangelog && layer.Size > limit {
				files[title] = OversizedChangelog
				continue
			}
			if layer.Size > limit {
				return "", nil, fmt.Errorf("layer %s is %d bytes, over the %d-byte limit", title, layer.Size, limit)
			}
		}
		if layer.Size < 0 {
			return "", nil, fmt.Errorf("layer %s declares a negative size", title)
		}
		if moduleBundle {
			if total += layer.Size; total > MaxBundleSize {
				return "", nil, fmt.Errorf("bundle layers exceed the %d-byte limit", int64(MaxBundleSize))
			}
		}
		if c.maxLayerBytes > 0 && layer.Size > c.maxLayerBytes {
			return "", nil, fmt.Errorf("layer %s is %d bytes; limit is %d", title, layer.Size, c.maxLayerBytes)
		}
		if c.maxTotalBytes > 0 {
			if layer.Size > c.maxTotalBytes-totalBytes {
				return "", nil, fmt.Errorf("layers exceed the %d byte total limit at %s", c.maxTotalBytes, title)
			}
			totalBytes += layer.Size
		}
		blob, err := readBlob(ctx, r, layer)
		if err != nil {
			return "", nil, fmt.Errorf("read layer %s: %w", title, err)
		}
		files[title] = blob
	}
	return manifestDesc.Digest.String(), files, nil
}

// readBlob fetches the blob desc names and returns its bytes only when
// they match desc's size and digest.
func readBlob(ctx context.Context, r *remote.Repository, desc ocispec.Descriptor) ([]byte, error) {
	rc, err := r.Blobs().Fetch(ctx, desc)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	// The declared size was bounded by the caller; the LimitReader keeps a
	// server that sends more than it declared from growing the read.
	data, err := content.ReadAll(io.LimitReader(rc, desc.Size+1), desc)
	if err != nil {
		return nil, fmt.Errorf("check blob %s: %w", desc.Digest, err)
	}
	return data, nil
}
