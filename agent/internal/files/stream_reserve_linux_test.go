package files

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// startSignal closes started on its first Read, so a test knows the upload has
// reserved its bytes and reached its body.
type startSignal struct {
	r       io.Reader
	once    sync.Once
	started chan struct{}
}

func (s *startSignal) Read(p []byte) (int, error) {
	s.once.Do(func() { close(s.started) })
	return s.r.Read(p)
}

// A chunked body (no Content-Length) on a volume below the headroom floor is
// refused before anything is written. io.MultiReader is not a sized reader, so
// httptest marks the request as chunked, the way every SFTP write arrives.
func TestStream_ChunkedRefusedBelowHeadroom(t *testing.T) {
	h, root, _ := raceHandler(t)
	h.maxUploadBytes = DefaultMaxUploadBytes
	h.freeBytes = func(int) (uint64, error) { return 10, nil }
	resp := streamTo(t, h, "/files/stream?path=/new.txt", io.MultiReader(strings.NewReader("0123456789")))
	if resp.Code != http.StatusInsufficientStorage {
		t.Fatalf("status=%d, want 507", resp.Code)
	}
	if _, err := os.Lstat(filepath.Join(root, "new.txt")); !os.IsNotExist(err) {
		t.Fatalf("file created despite refusal: err=%v", err)
	}
	assertNoStreamTemp(t, root)
}

// A chunked upload that passes the initial check is aborted mid-copy once the
// free space falls below the floor. The first statfs reports plenty of space;
// every later one reports 10 bytes. The 9 MiB body crosses the 8 MiB re-check.
func TestStream_ChunkedAbortsWhenFloorBreached(t *testing.T) {
	h, root, _ := raceHandler(t)
	h.maxUploadBytes = DefaultMaxUploadBytes
	calls := 0
	h.freeBytes = func(int) (uint64, error) {
		calls++
		if calls == 1 {
			return 1 << 30, nil
		}
		return 10, nil
	}
	body := io.MultiReader(bytes.NewReader(make([]byte, 9<<20)))
	resp := streamTo(t, h, "/files/stream?path=/big.bin", body)
	if resp.Code != http.StatusInsufficientStorage {
		t.Fatalf("status=%d, want 507", resp.Code)
	}
	if _, err := os.Lstat(filepath.Join(root, "big.bin")); !os.IsNotExist(err) {
		t.Fatalf("file committed after the floor was breached: err=%v", err)
	}
	assertNoStreamTemp(t, root)
}

// Two known-length uploads that each fit the free space alone but not together:
// the first holds its 6 bytes of the 10 bytes above the headroom floor while its
// body is open, so the second (also 6 bytes) is refused. Once the first
// finishes, its file is intact.
func TestStream_ConcurrentKnownLengthReservesSpace(t *testing.T) {
	h, root, _ := raceHandler(t)
	h.maxUploadBytes = DefaultMaxUploadBytes
	h.freeBytes = func(int) (uint64, error) { return streamHeadroomBytes + 10, nil }

	pr, pw := io.Pipe()
	started := make(chan struct{})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPut,
		"/files/stream?path=/a.txt", &startSignal{r: pr, started: started})
	req.ContentLength = 6
	firstRR := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.stream(firstRR, req)
	}()
	<-started

	second := streamTo(t, h, "/files/stream?path=/b.txt", strings.NewReader("abcdef"))
	if second.Code != http.StatusInsufficientStorage {
		t.Fatalf("second status=%d, want 507 while the first upload reserves 6 of 10 bytes", second.Code)
	}
	if _, err := pw.Write([]byte("123456")); err != nil {
		t.Fatalf("write first body: %v", err)
	}
	if err := pw.Close(); err != nil {
		t.Fatalf("close first body: %v", err)
	}
	<-done
	if firstRR.Code != http.StatusNoContent {
		t.Fatalf("first status=%d, want 204", firstRR.Code)
	}
	if _, err := os.Lstat(filepath.Join(root, "b.txt")); !os.IsNotExist(err) {
		t.Fatalf("refused upload left a file: err=%v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "a.txt")); string(got) != "123456" {
		t.Fatalf("a.txt = %q, want 123456", got)
	}
	assertNoStreamTemp(t, root)
}

// A chunked resume must count its offset: the first 10 bytes are copied onto the
// volume before the body, so the floor applies on top of them. Free space is the
// floor plus the first 8 MiB chunk plus 4 bytes, which is short by the 10-byte
// offset.
func TestStream_ChunkedResumeCountsOffset(t *testing.T) {
	h, root, _ := raceHandler(t)
	h.maxUploadBytes = DefaultMaxUploadBytes
	put(t, filepath.Join(root, "f.txt"), "0123456789")
	h.freeBytes = func(int) (uint64, error) { return streamHeadroomBytes + streamRecheckBytes + 4, nil }
	resp := streamTo(t, h, "/files/stream?path=/f.txt&offset=10", io.MultiReader(strings.NewReader("x")))
	if resp.Code != http.StatusInsufficientStorage {
		t.Fatalf("status=%d, want 507", resp.Code)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "f.txt")); string(got) != "0123456789" {
		t.Fatalf("existing file changed: %q", got)
	}
	assertNoStreamTemp(t, root)
}

// waitReserved waits until the handler's reserved total equals want.
func waitReserved(t *testing.T, h *handler, want uint64) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		h.reserveMu.Lock()
		got := h.reserved
		h.reserveMu.Unlock()
		if got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("reserved = %d, want %d", got, want)
		}
		time.Sleep(time.Millisecond)
	}
}

// A known-length upload gives up its reservation as its bytes reach the temp
// file: free already counts them, so they must not also hold space against a
// second upload. With 10 bytes above the headroom floor, the first upload has
// written 6 of its 8 bytes, so 2 stay reserved and an 8-byte upload fits beside it.
func TestStream_KnownLengthConsumesReservationAsWritten(t *testing.T) {
	h, root, _ := raceHandler(t)
	h.maxUploadBytes = DefaultMaxUploadBytes
	h.freeBytes = func(int) (uint64, error) { return streamHeadroomBytes + 10, nil }

	pr, pw := io.Pipe()
	started := make(chan struct{})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPut,
		"/files/stream?path=/a.txt", &startSignal{r: pr, started: started})
	req.ContentLength = 8
	firstRR := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.stream(firstRR, req)
	}()
	<-started
	if _, err := pw.Write([]byte("123456")); err != nil {
		t.Fatalf("write first part: %v", err)
	}
	waitReserved(t, h, 2)

	second := streamTo(t, h, "/files/stream?path=/b.txt", strings.NewReader("abcdefgh"))
	if second.Code != http.StatusNoContent {
		t.Fatalf("second status=%d, want 204 while only 2 of 10 bytes stay reserved", second.Code)
	}
	if _, err := pw.Write([]byte("78")); err != nil {
		t.Fatalf("write rest of first body: %v", err)
	}
	if err := pw.Close(); err != nil {
		t.Fatalf("close first body: %v", err)
	}
	<-done
	if firstRR.Code != http.StatusNoContent {
		t.Fatalf("first status=%d, want 204", firstRR.Code)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "a.txt")); string(got) != "12345678" {
		t.Fatalf("a.txt = %q, want 12345678", got)
	}
	waitReserved(t, h, 0)
	assertNoStreamTemp(t, root)
}
