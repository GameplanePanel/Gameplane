package themes

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/bundlefetch/oci"
	"github.com/GameplanePanel/gameplane/bundlefetch/source"
)

// endableContext is a context a test ends by hand with the error it wants, so
// no test depends on how fast the machine is.
type endableContext struct {
	context.Context
	once sync.Once
	done chan struct{}
	err  error
}

func newEndableContext(t *testing.T, err error) *endableContext {
	t.Helper()
	return &endableContext{Context: context.Background(), done: make(chan struct{}), err: err}
}

func (c *endableContext) end()                  { c.once.Do(func() { close(c.done) }) }
func (c *endableContext) Done() <-chan struct{} { return c.done }

func (c *endableContext) Err() error {
	select {
	case <-c.done:
		return c.err
	default:
		return nil
	}
}

// resolvingOCI is a fakeOCI that can also look a digest up. It counts the pulls
// per repository and runs onPull before each of them.
type resolvingOCI struct {
	*fakeOCI
	pulls  map[string]int
	onPull func(ref string)
}

// Resolve returns the digest set for ref@reference.
func (f *resolvingOCI) Resolve(_ context.Context, ref, reference string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	d, ok := f.digests[ref+"@"+reference]
	if !ok {
		return "", errors.New("manifest unknown")
	}
	return d, nil
}

// Pull counts the call, runs onPull, and fails like a real client once ctx ended.
func (f *resolvingOCI) Pull(ctx context.Context, ref, reference string) (string, map[string][]byte, error) {
	f.pulls[ref]++
	if f.onPull != nil {
		f.onPull(ref)
	}
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	return f.fakeOCI.Pull(ctx, ref, reference)
}

// useResolving makes the harness's service read from a resolvingOCI.
func (h *harness) useResolving() *resolvingOCI {
	h.t.Helper()
	r := &resolvingOCI{fakeOCI: h.oci, pulls: map[string]int{}}
	h.svc.ociFor = func(oci.CredentialFunc, bool) source.OCIClient { return r }
	return r
}

const (
	slowRepo   = "registry.test/themes/slow"
	lastRepo   = "registry.test/themes/last"
	ociSpecTri = `{"oci":{"url":"registry.test/themes","themes":["deep-ocean","slow","last"]}}`
)

func TestRefreshOutOfTimeKeepsFinishedThemesAndContinues(t *testing.T) {
	h := newHarness(t)
	reg := h.useResolving()
	for _, ref := range []string{deepOceanRepo, slowRepo, lastRepo} {
		h.oci.publish(ref, "1.2.0", "sha256:"+ref, goodFiles(t))
	}
	h.addSource("oci-src", "oci", ociSpecTri, nil)

	ctx := newEndableContext(t, context.DeadlineExceeded)
	reg.onPull = func(ref string) {
		if ref == slowRepo {
			ctx.end()
		}
	}
	if err := h.svc.refresh(ctx, h.source("oci-src"), false); err == nil {
		t.Fatal("a refresh that ran out of time reported success")
	}

	if e, ok := h.detail("oci-src", "deep-ocean"); !ok || e.Status != "valid" {
		t.Fatalf("finished theme not kept: found=%t status=%q", ok, e.Status)
	}
	src := h.source("oci-src")
	if src.LastSyncAt == nil {
		t.Fatal("last_sync_at not recorded, so the source would be refreshed again at once")
	}
	if isDue(src, h.clock.now.Add(time.Minute)) {
		t.Fatal("source is due again a minute after a refresh that ran out of time")
	}
	if src.LastError == nil || !strings.Contains(*src.LastError, "2 themes left") {
		t.Fatalf("last_error = %v, want the number of themes left", src.LastError)
	}

	// The next refresh does not download the finished theme again and gets
	// through the rest.
	reg.onPull = nil
	h.refresh("oci-src")
	for _, name := range []string{"slow", "last"} {
		if _, ok := h.detail("oci-src", name); !ok {
			t.Fatalf("theme %s not indexed by the next refresh", name)
		}
	}
	if got := reg.pulls[deepOceanRepo]; got != 1 {
		t.Fatalf("deep-ocean pulled %d times, want 1", got)
	}
	if src := h.source("oci-src"); src.LastError != nil {
		t.Fatalf("last_error after a complete refresh = %q", *src.LastError)
	}
}

func TestRefreshOutOfTimeKeepsExistingRows(t *testing.T) {
	h := newHarness(t)
	reg := h.useResolving()
	policy := `{"keyless":{"issuer":"https://issuer.test","identity":"id"}}`
	h.oci.publish(deepOceanRepo, "1.2.0", "sha256:one", goodFiles(t))
	h.oci.publish(slowRepo, "1.2.0", "sha256:slow", goodFiles(t))
	h.oci.publish(lastRepo, "1.2.0", "sha256:last", goodFiles(t))
	h.addSource("oci-src", "oci", ociSpecTri, &policy)
	h.refresh("oci-src")

	// A new version whose signature check is cut off by the deadline must not
	// replace the valid row with an unverified one, and the themes after it must
	// not be dropped from the catalog.
	files := goodFiles(t)
	files["theme.yaml"] = []byte(strings.Replace(string(files["theme.yaml"]), "1.2.0", "1.3.0", 1))
	h.oci.publish(deepOceanRepo, "1.3.0", "sha256:two", files)
	ctx := newEndableContext(t, context.DeadlineExceeded)
	entered, release := h.verifier.hold()
	go func() {
		<-entered
		ctx.end()
		close(release)
	}()
	if err := h.svc.refresh(ctx, h.source("oci-src"), false); err == nil {
		t.Fatal("a refresh that ran out of time reported success")
	}
	if e, ok := h.detail("oci-src", "deep-ocean"); !ok || e.Digest != "sha256:one" {
		t.Fatalf("row replaced by an unfinished check: found=%t digest=%q status=%q", ok, e.Digest, e.Status)
	}
	if _, ok := h.detail("oci-src", "last"); !ok {
		t.Fatal("a theme that was not reached lost its catalog row")
	}
	if got := reg.pulls[lastRepo]; got != 1 {
		t.Fatalf("last pulled %d times, want 1", got)
	}
}

func TestRefreshCancelledRecordsNothing(t *testing.T) {
	h := newHarness(t)
	reg := h.useResolving()
	h.oci.publish(deepOceanRepo, "1.2.0", "sha256:one", goodFiles(t))
	h.addSource("oci-src", "oci", ociSpecOne, nil)

	ctx := newEndableContext(t, context.Canceled)
	reg.onPull = func(string) { ctx.end() }
	if err := h.svc.refresh(ctx, h.source("oci-src"), false); !errors.Is(err, context.Canceled) {
		t.Fatalf("refresh = %v, want context.Canceled", err)
	}
	if src := h.source("oci-src"); src.LastSyncAt != nil || src.LastError != nil {
		t.Fatalf("a stopped refresh was recorded: last_sync=%v last_error=%v", src.LastSyncAt, src.LastError)
	}
}

func TestRefreshUnchangedDigestIsNotDownloaded(t *testing.T) {
	h := newHarness(t)
	reg := h.useResolving()
	h.oci.publish(deepOceanRepo, "1.2.0", "sha256:one", goodFiles(t))
	h.addSource("oci-src", "oci", ociSpecOne, nil)

	h.refresh("oci-src")
	h.refresh("oci-src")
	if got := reg.pulls[deepOceanRepo]; got != 1 {
		t.Fatalf("pulls after an unchanged refresh = %d, want 1", got)
	}

	h.oci.publish(deepOceanRepo, "1.3.0", "sha256:two", goodFiles(t))
	h.refresh("oci-src")
	if e, _ := h.detail("oci-src", "deep-ocean"); e.Digest != "sha256:two" {
		t.Fatalf("digest = %q, want the new version", e.Digest)
	}

	// A recheck downloads even an unchanged theme, to verify it again.
	if err := h.svc.refresh(context.Background(), h.source("oci-src"), true); err != nil {
		t.Fatalf("recheck: %v", err)
	}
	if got := reg.pulls[deepOceanRepo]; got != 3 {
		t.Fatalf("pulls after a recheck = %d, want 3", got)
	}
}
