//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	s3aFixture  = "s3-store.yaml"
	s3aStore    = "e2e-s3-store"
	s3aEndpoint = s3aStore + ".gameplane-system.svc:9000"
	s3aBucket   = "e2e-s3-audit"
	s3aPrefix   = "e2e-audit"
	s3aRegion   = "us-east-1"
	// s3aSecret, s3aAccessKey and s3aSecretKey match fixtures/s3-store.yaml.
	s3aSecret    = "e2e-s3-store-credentials"
	s3aAccessKey = "e2e-s3-access"
	s3aSecretKey = "e2e-s3-secret-0123456789"
)

// s3aKey is the object key of one delivered batch: the first row's time, then
// the first id, the last id and the number of rows.
var s3aKey = regexp.MustCompile(`^` + regexp.QuoteMeta(s3aPrefix) +
	`/\d{4}/\d{2}/\d{2}/\d{6}-(\d+)-(\d+)-(\d+)\.ndjson$`)

// s3aLine is one uploaded audit event. Every field here is always present.
type s3aLine struct {
	ID     *int64  `json:"id"`
	Hash   *string `json:"hash"`
	TS     *string `json:"ts"`
	Actor  *string `json:"actor"`
	Method *string `json:"method"`
	Path   *string `json:"path"`
	Status *int    `json:"status"`
}

// s3aObject is one uploaded batch.
type s3aObject struct {
	key         string
	first, last int64
	lines       []s3aLine
}

// s3aParse checks one object against the documented key and line format.
func s3aParse(key string, body []byte) (s3aObject, error) {
	m := s3aKey.FindStringSubmatch(key)
	if m == nil {
		return s3aObject{}, fmt.Errorf("object key %q does not match %s", key, s3aKey)
	}
	var nums [3]int64
	for i := range nums {
		n, err := strconv.ParseInt(m[i+1], 10, 64)
		if err != nil {
			return s3aObject{}, fmt.Errorf("object key %q: %w", key, err)
		}
		nums[i] = n
	}
	obj := s3aObject{key: key, first: nums[0], last: nums[1]}
	for _, raw := range bytes.Split(bytes.TrimSuffix(body, []byte("\n")), []byte("\n")) {
		var l s3aLine
		if err := json.Unmarshal(raw, &l); err != nil {
			return s3aObject{}, fmt.Errorf("object %s: line %q is not a JSON event: %w", key, raw, err)
		}
		if l.ID == nil || l.Hash == nil || l.TS == nil || l.Actor == nil || l.Method == nil || l.Path == nil || l.Status == nil {
			return s3aObject{}, fmt.Errorf("object %s: line %s lacks one of id, hash, ts, actor, method, path, status", key, raw)
		}
		if *l.Hash == "" {
			return s3aObject{}, fmt.Errorf("object %s: line %s has an empty hash", key, raw)
		}
		obj.lines = append(obj.lines, l)
	}
	if int64(len(obj.lines)) != nums[2] {
		return s3aObject{}, fmt.Errorf("object %s holds %d lines, its key says %d", key, len(obj.lines), nums[2])
	}
	if first, last := *obj.lines[0].ID, *obj.lines[len(obj.lines)-1].ID; obj.first > obj.last || first != obj.first || last != obj.last {
		return s3aObject{}, fmt.Errorf("object %s runs from id %d to %d, which its key does not say", key, first, last)
	}
	return obj, nil
}

// s3aClient opens a port-forward to the store and returns an S3 client on it.
// The forward follows one pod, so every start of the store needs a new client.
func s3aClient(ctx context.Context, t *testing.T, transport *http.Transport) (*minio.Client, func()) {
	t.Helper()
	port, stop := detachedPortForward(ctx, t, ocNS, "svc/"+s3aStore, 9000)
	client, err := minio.New(fmt.Sprintf("127.0.0.1:%d", port), &minio.Options{
		Creds:     credentials.NewStaticV4(s3aAccessKey, s3aSecretKey, ""),
		Secure:    true,
		Transport: transport,
		Region:    s3aRegion,
	})
	if err != nil {
		stop()
		t.Fatalf("s3 client: %v", err)
	}
	return client, stop
}

// s3aMakeBucket creates the audit bucket. It polls because the store answers
// its readiness probe slightly before it accepts bucket requests.
func s3aMakeBucket(ctx context.Context, t *testing.T, client *minio.Client) {
	t.Helper()
	envInstance.EventuallyNoErr(t, time.Minute, func() error {
		reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		err := client.MakeBucket(reqCtx, s3aBucket, minio.MakeBucketOptions{Region: s3aRegion})
		if err != nil && minio.ToErrorResponse(err).Code == minio.BucketAlreadyOwnedByYou {
			return nil // an earlier attempt succeeded and lost its answer
		}
		if err != nil {
			return fmt.Errorf("create bucket %s: %w", s3aBucket, err)
		}
		return nil
	})
}

// s3aRead returns every object under the prefix with its lines, in delivery
// order. An error is one of the store or the tunnel and worth another try; an
// object that breaks the format fails the test at once.
//
// Objects are ordered by first id. That is their key order too, except that
// ids with a different number of digits in one second sort as text.
func s3aRead(ctx context.Context, t *testing.T, client *minio.Client) ([]s3aObject, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var objects []s3aObject
	for info := range client.ListObjects(ctx, s3aBucket, minio.ListObjectsOptions{Recursive: true}) {
		if info.Err != nil {
			return nil, fmt.Errorf("list objects: %w", info.Err)
		}
		r, err := client.GetObject(ctx, s3aBucket, info.Key, minio.GetObjectOptions{})
		if err != nil {
			return nil, fmt.Errorf("get %s: %w", info.Key, err)
		}
		body, err := io.ReadAll(r)
		_ = r.Close()
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", info.Key, err)
		}
		obj, err := s3aParse(info.Key, body)
		if err != nil {
			t.Fatal(err)
		}
		objects = append(objects, obj)
	}
	sort.Slice(objects, func(i, j int) bool { return objects[i].first < objects[j].first })
	return objects, nil
}

// s3aAPILogs returns the audit lines at the end of the API's log.
func s3aAPILogs(ctx context.Context) string {
	out, err := envInstance.Kubectl(ctx, "logs", "-n", ocNS, "deploy/gameplane-api", "--tail=300")
	if err != nil {
		return fmt.Sprintf("api logs: %v\n%s", err, ocTail(out, 1000))
	}
	var b strings.Builder
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "audit") {
			b.WriteString(line + "\n")
		}
	}
	return b.String()
}

// s3aWaitAPILog waits until the current API pod logs a line that holds want.
func s3aWaitAPILog(ctx context.Context, t *testing.T, timeout time.Duration, want string) {
	t.Helper()
	var logs string
	for deadline := time.Now().Add(timeout); time.Now().Before(deadline); time.Sleep(2 * time.Second) {
		if logs = s3aAPILogs(ctx); strings.Contains(logs, want) {
			return
		}
	}
	t.Fatalf("the API did not log %q within %s; its audit log lines:\n%s", want, timeout, ocTail(logs, 4000))
}

// s3aWaitDelivered polls the store until every path in want arrived, checks
// that ids only grow, starting after the id after, and returns the last id.
func s3aWaitDelivered(ctx context.Context, t *testing.T, client *minio.Client, timeout time.Duration, after int64, want []string) int64 {
	t.Helper()
	var objects []s3aObject
	var missing []string
	var readErr error
	for deadline := time.Now().Add(timeout); time.Now().Before(deadline); time.Sleep(2 * time.Second) {
		var got []s3aObject
		if got, readErr = s3aRead(ctx, t, client); readErr != nil {
			continue
		}
		objects = got
		found := map[string]bool{}
		for _, o := range objects {
			for _, l := range o.lines {
				if *l.Method == http.MethodDelete && *l.Status == http.StatusUnauthorized && *l.Actor == "anonymous" {
					found[*l.Path] = true
				}
			}
		}
		missing = nil
		for _, path := range want {
			if !found[path] {
				missing = append(missing, path)
			}
		}
		if len(missing) == 0 {
			return s3aCheckOrder(t, objects, after)
		}
	}
	var keys []string
	for _, o := range objects {
		keys = append(keys, o.key)
	}
	t.Fatalf("audit events did not all reach the object store within %s\nmissing: %v\nlast store error: %v\nobjects seen: %v\nAPI audit log lines:\n%s",
		timeout, missing, readErr, keys, ocTail(s3aAPILogs(ctx), 4000))
	return 0
}

// s3aCheckOrder fails unless ids strictly increase through all objects,
// starting after the id after. It returns the last id.
func s3aCheckOrder(t *testing.T, objects []s3aObject, after int64) int64 {
	t.Helper()
	last := after
	for _, o := range objects {
		for _, l := range o.lines {
			if *l.ID <= last {
				t.Fatalf("object %s: id %d (%s %s) follows id %d; ids must strictly increase", o.key, *l.ID, *l.Method, *l.Path, last)
			}
			last = *l.ID
		}
	}
	return last
}

// s3aProduce makes n audited requests and returns their paths. A mutating
// request without a session is refused with 401 and recorded as an anonymous
// attempt, so this needs no login and never touches the login limiter.
func s3aProduce(ctx context.Context, t *testing.T, marker, phase string, n int) []string {
	t.Helper()
	port, stop := detachedPortForward(ctx, t, ocNS, "svc/gameplane-api", 80)
	defer stop()
	client := &http.Client{Timeout: 30 * time.Second}
	var paths []string
	for i := 1; i <= n; i++ {
		path := fmt.Sprintf("/roles/%s-%s-%d", marker, phase, i)
		req, err := http.NewRequestWithContext(ctx, http.MethodDelete, fmt.Sprintf("http://127.0.0.1:%d%s", port, path), nil)
		if err != nil {
			t.Fatalf("build DELETE %s: %v", path, err)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("DELETE %s: %v", path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("DELETE %s without a session: want 401, got %d", path, resp.StatusCode)
		}
		paths = append(paths, path)
	}
	return paths
}

// TestOptionalComponents_S3AuditDelivery enables the S3 audit sink against an
// in-cluster MinIO and checks that audit events reach it as documented, and
// that events recorded while the store is down, across an API restart and a
// lost bucket, all arrive once it is back.
//
// Like TestOptionalComponents_MCPScope it is non-parallel, so Go runs it before
// the parallel lifecycle test resumes, and it puts the release back to its
// default state on cleanup. It makes no logins.
func TestOptionalComponents_S3AuditDelivery(t *testing.T) {
	ctx := context.Background()
	marker := fmt.Sprintf("e2e-s3-audit-%d", time.Now().UnixNano())
	transport := fixtureTLSTransport(t)

	// Registered first so it runs last: the API stops using the store before
	// the store goes away.
	t.Cleanup(func() {
		abs, err := filepath.Abs(filepath.Join("fixtures", s3aFixture))
		if err != nil {
			t.Errorf("resolve fixture path %s: %v", s3aFixture, err)
			return
		}
		cctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if out, err := envInstance.Kubectl(cctx, "delete", "-f", abs, "--ignore-not-found"); err != nil {
			t.Errorf("delete the object store: %v\n%s", err, out)
		}
	})
	envInstance.ApplyYAML(t, s3aFixture)
	dnsRollout(t, s3aStore)
	store, stopStore := s3aClient(ctx, t, transport)
	defer stopStore()
	s3aMakeBucket(ctx, t, store)

	t.Cleanup(func() {
		helmUpgradeReuse(context.Background(), t,
			"api.audit.s3.endpoint=",
			"api.audit.s3.bucket=",
			"api.audit.s3.prefix=",
			"api.audit.s3.region=",
			"api.audit.s3.credentialsSecretRef.name=")
	})
	// The API trusts the store's certificate through api.trustedCA, which the
	// shared install already sets to the fixture CA.
	helmUpgradeReuse(ctx, t,
		"api.audit.s3.endpoint="+s3aEndpoint,
		"api.audit.s3.bucket="+s3aBucket,
		"api.audit.s3.prefix="+s3aPrefix,
		"api.audit.s3.region="+s3aRegion,
		"api.audit.s3.credentialsSecretRef.name="+s3aSecret)

	t.Log("delivery: events reach the store")
	delivered := s3aProduce(ctx, t, marker, "up", 3)
	lastID := s3aWaitDelivered(ctx, t, store, time.Minute, 0, delivered)

	t.Log("outage: the store is down while events are recorded and the API restarts")
	stopStore()
	dnsScale(t, s3aStore, 0)
	envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
		pods, err := envInstance.K8s.CoreV1().Pods(ocNS).List(ctx, metav1.ListOptions{LabelSelector: "app.kubernetes.io/name=" + s3aStore})
		if err != nil {
			return false, err.Error()
		}
		return len(pods.Items) == 0, fmt.Sprintf("%d object store pods left", len(pods.Items))
	})
	waiting := s3aProduce(ctx, t, marker, "down", 3)
	if out, err := envInstance.Kubectl(ctx, "rollout", "restart", "deploy/gameplane-api", "-n", ocNS); err != nil {
		t.Fatalf("restart the API: %v\n%s", err, out)
	}
	dnsRollout(t, "gameplane-api")
	// Nothing was recorded since the restart, so this failed upload is the new
	// process trying the rows its predecessor left in the database.
	s3aWaitAPILog(ctx, t, time.Minute, "audit s3 upload failed; keeping the events until it succeeds")
	waiting = append(waiting, s3aProduce(ctx, t, marker, "restarted", 2)...)

	t.Log("lost bucket: the store is back without its data")
	dnsScale(t, s3aStore, 1)
	// S3 answers 404 now, which must not make the API give the events up. The
	// next attempt can be a full 30 s backoff away.
	s3aWaitAPILog(ctx, t, 90*time.Second, "The specified bucket does not exist")

	t.Log("recovery: every event recorded during the outage arrives")
	recovered, stopRecovered := s3aClient(ctx, t, transport)
	defer stopRecovered()
	s3aMakeBucket(ctx, t, recovered)
	s3aWaitDelivered(ctx, t, recovered, 2*time.Minute, lastID, waiting)
}
